package dfgdiff

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Edge represents a directed transition between two process or checkpoint nodes.
type Edge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count,omitempty"`
}

// OpenPairSummary summarizes an ingress boundary lacking terminal closure in the runtime stream.
type OpenPairSummary struct {
	PairID     string `json:"pair_id"`
	JourneyID  string `json:"journey_id"`
	WorkflowID string `json:"workflow_id"`
	Checkpoint string `json:"checkpoint"`
}

// FaultHotspot records an observed runtime error or exception grouped by code location.
type FaultHotspot struct {
	WorkflowID    string `json:"workflow_id"`
	ErrorCode     string `json:"error_code,omitempty"`
	ExceptionType string `json:"exception_type,omitempty"`
	Filepath      string `json:"filepath,omitempty"`
	Lineno        int    `json:"lineno,omitempty"`
	Count         int    `json:"count"`
}

// FlowVarietyMetrics summarizes Ashby Requisite Variety, Little's Law WIP, and Hyrum edge coupling.
type FlowVarietyMetrics struct {
	ClosedPairs           int      `json:"closed_pairs"`
	OpenWIP               int      `json:"open_wip"`
	BoundaryRolesObserved []string `json:"boundary_roles_observed"`
	CohortsObserved       []string `json:"cohorts_observed"`
	TraceContextLinked    int      `json:"trace_context_linked"`
	UncatalogedEdges      int      `json:"uncataloged_edges"`
}

// CohortComparison contrasts two cohorts in one event stream (e.g. control tests vs operational traffic).
type CohortComparison struct {
	LeftCohort  string   `json:"left_cohort"`
	RightCohort string   `json:"right_cohort"`
	SharedNodes []string `json:"shared_nodes"`
	OnlyInLeft  []string `json:"only_in_left"`
	OnlyInRight []string `json:"only_in_right"`
}

// Report captures static-vs-runtime DFG conformance between authored contracts and telemetry.
type Report struct {
	CohortFilter     string             `json:"cohort_filter"`
	EventsProcessed  int                `json:"events_processed"`
	StaticNodes      []string           `json:"static_nodes"`
	RuntimeNodes     []string           `json:"runtime_nodes"`
	StaticEdges      []Edge             `json:"static_edges"`
	RuntimeEdges     []Edge             `json:"runtime_edges"`
	MatchedNodes     []string           `json:"matched_nodes"`
	MatchedEdges     []Edge             `json:"matched_edges"`
	DeadBranches     []string           `json:"dead_branches"`
	DeadEdges        []Edge             `json:"dead_edges"`
	ShadowPaths      []string           `json:"shadow_paths"`
	ShadowEdges      []Edge             `json:"shadow_edges"`
	OpenPairs        []OpenPairSummary  `json:"open_pairs"`
	Interrupts       map[string]int     `json:"interrupts"`
	FaultHotspots    []FaultHotspot     `json:"fault_hotspots,omitempty"`
	CohortComparison *CohortComparison  `json:"cohort_comparison,omitempty"`
	FlowVariety      FlowVarietyMetrics `json:"flow_variety"`
}

// Options configures a static-vs-runtime conformance diff run.
type Options struct {
	CatalogPath    string
	EventsPath     string
	RootDir        string
	Cohort         string
	CompareCohorts string // optional "<left>:<right>", e.g. "control:operational"
}

type catalogDoc struct {
	Assets []catalogAsset `json:"assets"`
}

type catalogAsset struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	ParentAssetID *string  `json:"parent_asset_id"`
	Composes      []string `json:"composes"`
	Narrative     *struct {
		NarrativeID string `json:"narrative_id"`
	} `json:"narrative"`
}

type rawEvent struct {
	JourneyID     string `json:"journey_id"`
	MatchID       string `json:"match_id"`
	RunID         string `json:"run_id"`
	ParentRunID   string `json:"parent_run_id"`
	CorrelationID string `json:"correlation_id"`
	TraceID       string `json:"trace_id"`
	TraceParent   string `json:"traceparent"`
	QARunID       string `json:"qa_run_id"`
	WorkflowID    string `json:"workflow_id"`
	Cohort        string `json:"cohort"`
	CheckpointID  string `json:"checkpoint_id"`
	NodeID        string `json:"node_id"`
	Kind          string `json:"kind"`
	Role          string `json:"role"`
	PairID        string `json:"pair_id"`
	NarrativeRef  string `json:"narrative_ref"`
	Extensions   *struct {
		NarrativeRef string `json:"narrative_ref"`
	} `json:"extensions"`
	Boundary *struct {
		PairID string `json:"pair_id"`
		Role   string `json:"role"`
	} `json:"boundary"`
	Interrupt *struct {
		Kind string `json:"kind"`
	} `json:"interrupt"`
	Exception *struct {
		Type string `json:"type"`
	} `json:"exception"`
	CodeLocation *struct {
		Filepath string `json:"filepath"`
		Lineno   int    `json:"lineno"`
	} `json:"code_location"`
	ErrorCode string `json:"error_code"`
}

var gromaFlowRe = regexp.MustCompile(`([A-Za-z0-9_./-]+)\s*(?:->|→)\s*([A-Za-z0-9_./-]+)`)

func normalizeID(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "workflow/")
	s = strings.TrimPrefix(s, "gate/")
	s = strings.TrimPrefix(s, "system/")
	s = strings.TrimPrefix(s, "narrative/")
	return strings.ToLower(s)
}

func aliasVariants(s string) []string {
	n := normalizeID(s)
	out := []string{n}
	if strings.Contains(n, "-") {
		out = append(out, strings.ReplaceAll(n, "-", "."))
	}
	if strings.Contains(n, ".") {
		out = append(out, strings.ReplaceAll(n, ".", "-"))
	}
	return out
}

func canonicalNode(ev rawEvent) string {
	wf := strings.TrimSpace(ev.WorkflowID)
	cp := strings.TrimSpace(ev.CheckpointID)
	if cp == "" {
		cp = strings.TrimSpace(ev.NodeID)
	}
	if cp == "" {
		cp = strings.TrimSpace(ev.Kind)
	}
	if wf != "" {
		return normalizeID(wf)
	}
	return normalizeID(cp)
}

// Compute builds a static-vs-runtime Directly-Follows Graph conformance Report.
func Compute(opts Options) (Report, error) {
	cohort := strings.TrimSpace(opts.Cohort)
	if cohort == "" {
		cohort = "all"
	}

	staticNodeSet := make(map[string]bool)
	staticEdgeSet := make(map[[2]string]bool)
	narrativeToAsset := make(map[string]string)

	if strings.TrimSpace(opts.CatalogPath) != "" {
		raw, err := os.ReadFile(opts.CatalogPath)
		if err != nil {
			return Report{}, fmt.Errorf("read catalog %s: %w", opts.CatalogPath, err)
		}
		var doc catalogDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			return Report{}, fmt.Errorf("parse catalog %s: %w", opts.CatalogPath, err)
		}
		for _, a := range doc.Assets {
			id := normalizeID(a.ID)
			if id != "" {
				staticNodeSet[id] = true
				if a.Narrative != nil && strings.TrimSpace(a.Narrative.NarrativeID) != "" {
					narrativeToAsset[normalizeID(a.Narrative.NarrativeID)] = id
				}
			}
			if a.ParentAssetID != nil && strings.TrimSpace(*a.ParentAssetID) != "" {
				p := normalizeID(*a.ParentAssetID)
				staticNodeSet[p] = true
				if id != "" {
					staticEdgeSet[[2]string{p, id}] = true
				}
			}
			for _, child := range a.Composes {
				c := normalizeID(child)
				if c != "" && id != "" {
					staticNodeSet[c] = true
					staticEdgeSet[[2]string{id, c}] = true
				}
			}
		}
	}

	if strings.TrimSpace(opts.RootDir) != "" {
		gromaDir := filepath.Join(opts.RootDir, "groma", "systems")
		if info, err := os.Stat(gromaDir); err == nil && info.IsDir() {
			_ = filepath.WalkDir(gromaDir, func(p string, d os.DirEntry, wErr error) error {
				if wErr != nil || d.IsDir() || filepath.Ext(p) != ".md" {
					return nil
				}
				body, rErr := os.ReadFile(p)
				if rErr != nil {
					return nil
				}
				for _, m := range gromaFlowRe.FindAllStringSubmatch(string(body), -1) {
					from, to := normalizeID(m[1]), normalizeID(m[2])
					if from != "" && to != "" && from != to {
						staticNodeSet[from] = true
						staticNodeSet[to] = true
						staticEdgeSet[[2]string{from, to}] = true
					}
				}
				return nil
			})
		}
	}

	var reader io.Reader
	if strings.TrimSpace(opts.EventsPath) != "" {
		f, err := os.Open(opts.EventsPath)
		if err != nil {
			return Report{}, fmt.Errorf("open events %s: %w", opts.EventsPath, err)
		}
		defer f.Close()
		reader = f
	} else {
		reader = os.Stdin
	}

	runtimeNodeSet := make(map[string]bool)
	runtimeObservedSignals := make(map[string]bool)
	runtimeEdgeCounts := make(map[[2]string]int)
	lastNodeByRun := make(map[string]string)
	openPairs := make(map[string]OpenPairSummary)
	closedPairs := make(map[string]bool)
	interrupts := make(map[string]int)
	type hotspotKey struct {
		workflowID, errorCode, excType, filepath string
		lineno                                   int
	}
	hotspotCounts := make(map[hotspotKey]int)
	nodesByCohort := make(map[string]map[string]bool)
	rolesObserved := make(map[string]bool)
	cohortsObserved := make(map[string]bool)
	traceContextLinked := 0
	eventsProcessed := 0

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev rawEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		evCohort := strings.TrimSpace(ev.Cohort)
		if evCohort == "" {
			if strings.TrimSpace(ev.QARunID) != "" {
				evCohort = "control"
			} else {
				evCohort = "operational"
			}
		}
		if n := canonicalNode(ev); n != "" {
			if nodesByCohort[evCohort] == nil {
				nodesByCohort[evCohort] = make(map[string]bool)
			}
			nodesByCohort[evCohort][n] = true
		}
		if cohort != "all" && evCohort != cohort {
			continue
		}

		eventsProcessed++
		cohortsObserved[evCohort] = true
		if firstNonEmpty(ev.CorrelationID, ev.TraceParent, ev.TraceID, ev.ParentRunID) != "" {
			traceContextLinked++
		}
		node := canonicalNode(ev)
		if node != "" {
			runtimeNodeSet[node] = true
			runtimeObservedSignals[node] = true
			if nRef := firstNonEmpty(ev.NarrativeRef, func() string {
				if ev.Extensions != nil {
					return ev.Extensions.NarrativeRef
				}
				return ""
			}()); nRef != "" {
				normRef := normalizeID(nRef)
				if mapped, ok := narrativeToAsset[normRef]; ok {
					runtimeObservedSignals[mapped] = true
				}
			}
			for _, candidate := range []string{ev.CheckpointID, ev.NodeID, ev.Kind} {
				if norm := normalizeID(candidate); norm != "" {
					runtimeObservedSignals[norm] = true
				}
			}
			runKey := ev.RunID
			if runKey == "" {
				runKey = ev.QARunID
			}
			if runKey == "" {
				runKey = ev.JourneyID
			}
			if runKey == "" {
				runKey = ev.MatchID
			}
			if prev, ok := lastNodeByRun[runKey]; ok && prev != "" && prev != node {
				runtimeEdgeCounts[[2]string{prev, node}]++
			}
			lastNodeByRun[runKey] = node
		}

		pairID := strings.TrimSpace(ev.PairID)
		role := strings.TrimSpace(ev.Role)
		if ev.Boundary != nil {
			if pairID == "" {
				pairID = strings.TrimSpace(ev.Boundary.PairID)
			}
			if role == "" {
				role = strings.TrimSpace(ev.Boundary.Role)
			}
		}
		if role != "" {
			rolesObserved[role] = true
		}
		if pairID != "" {
			switch role {
			case "ingress":
				if !closedPairs[pairID] {
					jID := ev.JourneyID
					if jID == "" {
						jID = ev.MatchID
					}
					openPairs[pairID] = OpenPairSummary{
						PairID:     pairID,
						JourneyID:  jID,
						WorkflowID: node,
						Checkpoint: firstNonEmpty(ev.CheckpointID, ev.NodeID, ev.Kind),
					}
				}
			case "egress", "error", "interrupt", "exception":
				closedPairs[pairID] = true
				delete(openPairs, pairID)
			}
		}

		if ev.Interrupt != nil && strings.TrimSpace(ev.Interrupt.Kind) != "" {
			interrupts[strings.TrimSpace(ev.Interrupt.Kind)]++
		} else if role == "interrupt" || role == "exception" || role == "error" {
			key := firstNonEmpty(ev.ErrorCode, role)
			interrupts[key]++
		}
		if role == "error" || role == "exception" || ev.Exception != nil || ev.CodeLocation != nil {
			var excType, fpath string
			var lineno int
			if ev.Exception != nil {
				excType = strings.TrimSpace(ev.Exception.Type)
			}
			if ev.CodeLocation != nil {
				fpath = strings.TrimSpace(ev.CodeLocation.Filepath)
				lineno = ev.CodeLocation.Lineno
			}
			if role == "error" || role == "exception" || excType != "" || fpath != "" {
				hk := hotspotKey{
					workflowID: node,
					errorCode:  strings.TrimSpace(ev.ErrorCode),
					excType:    excType,
					filepath:   fpath,
					lineno:     lineno,
				}
				hotspotCounts[hk]++
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return Report{}, err
	}

	// Build normalized lookup including dot/hyphen aliases so workflow/turn-action matches turn.action.
	hasStaticMatch := func(node string) bool {
		for _, v := range aliasVariants(node) {
			if staticNodeSet[v] {
				return true
			}
		}
		return false
	}
	hasRuntimeMatch := func(node string) bool {
		for _, v := range aliasVariants(node) {
			if runtimeObservedSignals[v] {
				return true
			}
		}
		return false
	}
	hasStaticEdgeMatch := func(from, to string) bool {
		for _, fv := range aliasVariants(from) {
			for _, tv := range aliasVariants(to) {
				if staticEdgeSet[[2]string{fv, tv}] {
					return true
				}
			}
		}
		return false
	}
	hasRuntimeEdgeMatch := func(from, to string) bool {
		for _, fv := range aliasVariants(from) {
			for _, tv := range aliasVariants(to) {
				if runtimeEdgeCounts[[2]string{fv, tv}] > 0 {
					return true
				}
			}
		}
		return false
	}

	rep := Report{
		CohortFilter:    cohort,
		EventsProcessed: eventsProcessed,
		StaticNodes:     sortedKeys(staticNodeSet),
		RuntimeNodes:    sortedKeys(runtimeNodeSet),
		Interrupts:      interrupts,
	}

	for _, n := range rep.StaticNodes {
		if hasRuntimeMatch(n) {
			rep.MatchedNodes = append(rep.MatchedNodes, n)
		} else {
			rep.DeadBranches = append(rep.DeadBranches, n)
		}
	}
	for _, n := range rep.RuntimeNodes {
		if !hasStaticMatch(n) {
			rep.ShadowPaths = append(rep.ShadowPaths, n)
		}
	}
	for k := range staticEdgeSet {
		e := Edge{From: k[0], To: k[1]}
		rep.StaticEdges = append(rep.StaticEdges, e)
		if hasRuntimeEdgeMatch(k[0], k[1]) {
			rep.MatchedEdges = append(rep.MatchedEdges, e)
		} else {
			rep.DeadEdges = append(rep.DeadEdges, e)
		}
	}
	for k, cnt := range runtimeEdgeCounts {
		e := Edge{From: k[0], To: k[1], Count: cnt}
		rep.RuntimeEdges = append(rep.RuntimeEdges, e)
		if !hasStaticEdgeMatch(k[0], k[1]) {
			rep.ShadowEdges = append(rep.ShadowEdges, e)
		}
	}
	for _, p := range openPairs {
		rep.OpenPairs = append(rep.OpenPairs, p)
	}

	sortEdges(rep.StaticEdges)
	sortEdges(rep.RuntimeEdges)
	sortEdges(rep.MatchedEdges)
	sortEdges(rep.DeadEdges)
	sortEdges(rep.ShadowEdges)
	sort.Slice(rep.OpenPairs, func(i, j int) bool {
		return rep.OpenPairs[i].PairID < rep.OpenPairs[j].PairID
	})
	for hk, cnt := range hotspotCounts {
		rep.FaultHotspots = append(rep.FaultHotspots, FaultHotspot{
			WorkflowID:    hk.workflowID,
			ErrorCode:     hk.errorCode,
			ExceptionType: hk.excType,
			Filepath:      hk.filepath,
			Lineno:        hk.lineno,
			Count:         cnt,
		})
	}
	sort.Slice(rep.FaultHotspots, func(i, j int) bool {
		if rep.FaultHotspots[i].Count != rep.FaultHotspots[j].Count {
			return rep.FaultHotspots[i].Count > rep.FaultHotspots[j].Count
		}
		if rep.FaultHotspots[i].WorkflowID != rep.FaultHotspots[j].WorkflowID {
			return rep.FaultHotspots[i].WorkflowID < rep.FaultHotspots[j].WorkflowID
		}
		if rep.FaultHotspots[i].Filepath != rep.FaultHotspots[j].Filepath {
			return rep.FaultHotspots[i].Filepath < rep.FaultHotspots[j].Filepath
		}
		return rep.FaultHotspots[i].Lineno < rep.FaultHotspots[j].Lineno
	})
	if pair := strings.TrimSpace(opts.CompareCohorts); pair != "" {
		parts := strings.SplitN(pair, ":", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return Report{}, fmt.Errorf("invalid -compare %q (expected <left>:<right>, e.g. control:operational)", opts.CompareCohorts)
		}
		leftName, rightName := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		leftSet, rightSet := nodesByCohort[leftName], nodesByCohort[rightName]
		cmp := &CohortComparison{LeftCohort: leftName, RightCohort: rightName}
		for _, n := range sortedKeys(leftSet) {
			if rightSet[n] {
				cmp.SharedNodes = append(cmp.SharedNodes, n)
			} else {
				cmp.OnlyInLeft = append(cmp.OnlyInLeft, n)
			}
		}
		for _, n := range sortedKeys(rightSet) {
			if !leftSet[n] {
				cmp.OnlyInRight = append(cmp.OnlyInRight, n)
			}
		}
		rep.CohortComparison = cmp
	}
	rep.FlowVariety = FlowVarietyMetrics{
		ClosedPairs:           len(closedPairs),
		OpenWIP:               len(openPairs),
		BoundaryRolesObserved: sortedKeys(rolesObserved),
		CohortsObserved:       sortedKeys(cohortsObserved),
		TraceContextLinked:    traceContextLinked,
		UncatalogedEdges:      len(rep.ShadowEdges),
	}
	return rep, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortEdges(edges []Edge) {
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
}

// RemediationHints returns actionable fix hints aligned with concrete diff findings.
func RemediationHints(rep Report) []string {
	var hints []string
	if len(rep.OpenPairs) > 0 {
		hints = append(hints, "open_pairs: close each hanging ingress pair with egress/error/interrupt or a timeout sweeper")
	}
	if rep.CohortComparison != nil && len(rep.CohortComparison.OnlyInRight) > 0 {
		hints = append(hints, fmt.Sprintf("untested_ops_paths: %s observed in %s with 0 coverage in %s",
			strings.Join(rep.CohortComparison.OnlyInRight, ", "), rep.CohortComparison.RightCohort, rep.CohortComparison.LeftCohort))
	}
	if rep.FlowVariety.UncatalogedEdges > 0 || len(rep.ShadowPaths) > 0 {
		hints = append(hints, "hyrum_drift: register observed runtime paths in panoramic.catalog.v1 or isolate behind an ACL seam")
	}
	if len(rep.DeadBranches) > 0 {
		hints = append(hints, "dead_branches: confirm cohort/flag activation or prune obsolete nodes from panoramic.catalog.v1")
	}
	for _, h := range rep.FaultHotspots {
		loc := h.Filepath
		if loc != "" && h.Lineno > 0 {
			loc = fmt.Sprintf("%s:%d", loc, h.Lineno)
		}
		detail := firstNonEmpty(h.ErrorCode, "error")
		if h.ExceptionType != "" {
			detail += " (" + h.ExceptionType + ")"
		}
		if loc != "" {
			detail += " at " + loc
		}
		hints = append(hints, fmt.Sprintf("fault_hotspot: %s %s (%dx)", h.WorkflowID, detail, h.Count))
	}
	return hints
}
