package logproject

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic"
)

// Options configures zero-SDK projection from legacy application/access logs to panoramic.event.v1.
type Options struct {
	Profile     string            // "rails" (default) or "clf"
	ServiceName string            // defaults to "app"
	Namespace   string
	Environment string
	Revision    string
	Cohort      string            // "control" (default) or "operational"
	JourneyID   string            // defaults to "log-oracle"
	WorkflowMap map[string]string // optional prefix/controller -> workflow_id override
}

var (
	railsStartedRe   = regexp.MustCompile(`(?m)^Started (GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) "([^"]+)" for \S+ at (\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} [+-]\d{4})`)
	railsProcessRe   = regexp.MustCompile(`Processing by ([A-Za-z0-9_:]+#[A-Za-z0-9_]+)`)
	railsCompleteRe  = regexp.MustCompile(`Completed (\d{3}) [^\n]*? in ([0-9.]+)ms`)
	railsFeatureRe   = regexp.MustCompile(`"features"\."name"\s*=\s*'([^']+)'`)
	railsExceptionRe = regexp.MustCompile(`((?:[A-Z][A-Za-z0-9_]*::)*(?:[A-Z][A-Za-z0-9_]*(?:Error|Exception)|Error|Exception))\s*\(`)
	railsFrameRe     = regexp.MustCompile(`(?m)^\s*((?:app|lib|config|spec|features)/[^:\s]+\.[a-z0-9_.]+):(\d+)(?::in\s+` + "`" + `([^'` + "`" + `]+)')?`)
	clfLineRe        = regexp.MustCompile(`^\S+\s+\S+\s+\S+\s+\[([^\]]+)\]\s+"(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+([^\s"]+)[^"]*"\s+(\d{3})`)
	numericSegRe     = regexp.MustCompile(`/\d+(?:/|$)`)
	slugCleanRe      = regexp.MustCompile(`[^a-z0-9]+`)
)

// Project parses raw log streams into validated panoramic.event.v1 records.
func Project(r io.Reader, opts Options) ([]panoramic.Event, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	opts = applyDefaults(opts)
	switch opts.Profile {
	case "rails":
		return projectRails(string(raw), opts)
	case "clf":
		return projectCLF(string(raw), opts)
	default:
		return nil, fmt.Errorf("unsupported log-project profile %q (expected rails or clf)", opts.Profile)
	}
}

func applyDefaults(opts Options) Options {
	if opts.Profile == "" {
		opts.Profile = "rails"
	}
	if opts.ServiceName == "" {
		opts.ServiceName = "app"
	}
	if opts.Cohort == "" {
		opts.Cohort = "control"
	}
	if opts.JourneyID == "" {
		opts.JourneyID = "log-oracle"
	}
	return opts
}

func projectRails(text string, opts Options) ([]panoramic.Event, error) {
	idxs := railsStartedRe.FindAllStringIndex(text, -1)
	if len(idxs) == 0 {
		return nil, nil
	}
	svc := buildService(opts)
	var out []panoramic.Event
	seq := 0

	for i, loc := range idxs {
		end := len(text)
		if i+1 < len(idxs) {
			end = idxs[i+1][0]
		}
		block := text[loc[0]:end]
		sm := railsStartedRe.FindStringSubmatch(block)
		if sm == nil {
			continue
		}
		method, rawPath, tsStr := sm[1], sm[2], sm[3]
		ts, err := time.Parse("2006-01-02 15:04:05 -0700", tsStr)
		if err != nil {
			ts = time.Now().UTC()
		}
		observedAt := ts.UTC().Format(time.RFC3339)

		proc := "UnknownController#unknown"
		if pm := railsProcessRe.FindStringSubmatch(block); pm != nil {
			proc = pm[1]
		}
		ctrl, act := splitControllerAction(proc)
		wf := resolveWorkflow(proc, ctrl, rawPath, opts.WorkflowMap)
		routeURI := method + " " + normalizePath(rawPath)
		cpBase := slug(ctrl) + "." + slug(act)
		pairID := fmt.Sprintf("log-req-%04d", i+1)

		status := 500
		var durMs float64
		hasComp := false
		if cm := railsCompleteRe.FindStringSubmatch(block); cm != nil {
			hasComp = true
			if parsed, perr := strconv.Atoi(cm[1]); perr == nil {
				status = parsed
			}
			if parsedF, ferr := strconv.ParseFloat(cm[2], 64); ferr == nil {
				durMs = parsedF
			}
		}

		seq++
		trig := strings.ToLower(method)
		stageIn := "http_request"
		actor := "http_client"
		inEv := panoramic.Event{
			SchemaVersion: panoramic.SchemaVersionV1,
			ObservationID: pairID + "-in",
			ObservedAt:    observedAt,
			JourneyID:     opts.JourneyID,
			RunID:         opts.JourneyID,
			WorkflowID:    wf,
			FlowID:        wf,
			Cohort:        opts.Cohort,
			CheckpointID:  cpBase + ".ingress",
			ActorKind:     &actor,
			Trigger:       &trig,
			Stage:         &stageIn,
			Component:     &ctrl,
			Attempt:       1,
			CausalSeq:     intPtr(seq),
			Outcome:       "ok",
			Boundary:      &panoramic.Boundary{PairID: &pairID, Role: "ingress", URI: &routeURI},
			Service:       svc,
		}
		if err := inEv.Validate(); err != nil {
			return nil, err
		}
		out = append(out, inEv)

		// Extract DB feature-flag checks observed inside the request block.
		for fIdx, fm := range railsFeatureRe.FindAllStringSubmatch(block, -1) {
			seq++
			fname := slug(fm[1])
			featPair := fmt.Sprintf("%s-feat-%d", pairID, fIdx+1)
			featURI := fmt.Sprintf("Feature.ok?(:%s)", fm[1])
			featStage := "view_feature_check"
			featComp := "Feature"
			rc := "feature_lookup"
			gateEv := panoramic.Event{
				SchemaVersion: panoramic.SchemaVersionV1,
				ObservationID: featPair,
				ObservedAt:    observedAt,
				JourneyID:     opts.JourneyID,
				RunID:         opts.JourneyID,
				WorkflowID:    "feature-flag-switch",
				FlowID:        wf,
				Cohort:        opts.Cohort,
				CheckpointID:  "feature." + fname,
				Stage:         &featStage,
				Component:     &featComp,
				Attempt:       1,
				CausalSeq:     intPtr(seq),
				Outcome:       "ok",
				Boundary:      &panoramic.Boundary{PairID: &featPair, Role: "gate", URI: &featURI},
				Gate:          &panoramic.Gate{GateID: "feature/" + fname, Disposition: "continued", ReasonCode: &rc},
				Service:       svc,
			}
			if err := gateEv.Validate(); err != nil {
				return nil, err
			}
			out = append(out, gateEv)
		}

		seq++
		stageOut := "http_response"
		var timing *panoramic.Timing
		if hasComp {
			timing = &panoramic.Timing{DurationMs: &durMs}
		}
		endEv := panoramic.Event{
			SchemaVersion: panoramic.SchemaVersionV1,
			ObservationID: pairID + "-out",
			ObservedAt:    observedAt,
			JourneyID:     opts.JourneyID,
			RunID:         opts.JourneyID,
			WorkflowID:    wf,
			FlowID:        wf,
			Cohort:        opts.Cohort,
			Stage:         &stageOut,
			Component:     &ctrl,
			Attempt:       1,
			CausalSeq:     intPtr(seq),
			Timing:        timing,
			Service:       svc,
		}

		switch {
		case status >= 500 || !hasComp:
			code := fmt.Sprintf("http_%d", status)
			excType := "RuntimeError"
			if em := railsExceptionRe.FindStringSubmatch(block); em != nil {
				excType = em[1]
			}
			cat := "unexpected_exception"
			endEv.CheckpointID = cpBase + ".error_500"
			endEv.Outcome = "error"
			endEv.ErrorCode = &code
			endEv.Boundary = &panoramic.Boundary{PairID: &pairID, Role: "error", URI: &routeURI}
			endEv.Exception = &panoramic.Exception{Type: excType, Category: &cat}
			if fm := railsFrameRe.FindStringSubmatch(block); fm != nil {
				lineno, _ := strconv.Atoi(fm[2])
				cl := &panoramic.CodeLocation{Filepath: fm[1]}
				if lineno > 0 {
					cl.Lineno = &lineno
				}
				if fm[3] != "" {
					fn := fm[3]
					cl.Function = &fn
				}
				endEv.CodeLocation = cl
			}
		case status == 401 || status == 403:
			code := fmt.Sprintf("http_%d", status)
			authStage := "auth_gate"
			endEv.Stage = &authStage
			endEv.CheckpointID = cpBase + fmt.Sprintf(".unauthorized_%d", status)
			endEv.Outcome = "rejected"
			endEv.ErrorCode = &code
			endEv.Boundary = &panoramic.Boundary{PairID: &pairID, Role: "egress", URI: &routeURI}
			endEv.Gate = &panoramic.Gate{GateID: "auth/gate", Disposition: "rejected", ReasonCode: &code}
		default:
			endEv.CheckpointID = fmt.Sprintf("%s.http_%d", cpBase, status)
			if status >= 300 {
				endEv.Outcome = "redirected"
			} else {
				endEv.Outcome = "ok"
			}
			endEv.Boundary = &panoramic.Boundary{PairID: &pairID, Role: "egress", URI: &routeURI}
		}

		if err := endEv.Validate(); err != nil {
			return nil, err
		}
		out = append(out, endEv)
	}
	return out, nil
}

func projectCLF(text string, opts Options) ([]panoramic.Event, error) {
	svc := buildService(opts)
	var out []panoramic.Event
	seq := 0
	reqIdx := 0

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		m := clfLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		reqIdx++
		tsStr, method, rawPath, codeStr := m[1], m[2], m[3], m[4]
		ts, err := time.Parse("02/Jan/2006:15:04:05 -0700", tsStr)
		if err != nil {
			ts = time.Now().UTC()
		}
		observedAt := ts.UTC().Format(time.RFC3339)
		status, _ := strconv.Atoi(codeStr)

		norm := normalizePath(rawPath)
		wf := resolveWorkflow("", "", norm, opts.WorkflowMap)
		if wf == "unknown" {
			wf = clfWorkflow(norm)
		}
		pairID := fmt.Sprintf("clf-req-%04d", reqIdx)
		routeURI := method + " " + norm
		trig := strings.ToLower(method)

		seq++
		inEv := panoramic.Event{
			SchemaVersion: panoramic.SchemaVersionV1,
			ObservationID: pairID + "-in",
			ObservedAt:    observedAt,
			JourneyID:     opts.JourneyID,
			RunID:         opts.JourneyID,
			WorkflowID:    wf,
			FlowID:        wf,
			Cohort:        opts.Cohort,
			CheckpointID:  wf + ".ingress",
			Trigger:       &trig,
			Attempt:       1,
			CausalSeq:     intPtr(seq),
			Outcome:       "ok",
			Boundary:      &panoramic.Boundary{PairID: &pairID, Role: "ingress", URI: &routeURI},
			Service:       svc,
		}
		if err := inEv.Validate(); err != nil {
			return nil, err
		}
		out = append(out, inEv)

		seq++
		role := "egress"
		outcome := "ok"
		var errCode *string
		if status >= 500 {
			role = "error"
			outcome = "error"
			c := codeStr
			errCode = &c
		} else if status >= 300 {
			outcome = "redirected"
		}
		outEv := panoramic.Event{
			SchemaVersion: panoramic.SchemaVersionV1,
			ObservationID: pairID + "-out",
			ObservedAt:    observedAt,
			JourneyID:     opts.JourneyID,
			RunID:         opts.JourneyID,
			WorkflowID:    wf,
			FlowID:        wf,
			Cohort:        opts.Cohort,
			CheckpointID:  fmt.Sprintf("%s.http_%d", wf, status),
			Attempt:       1,
			CausalSeq:     intPtr(seq),
			Outcome:       outcome,
			ErrorCode:     errCode,
			Boundary:      &panoramic.Boundary{PairID: &pairID, Role: role, URI: &routeURI},
			Service:       svc,
		}
		if err := outEv.Validate(); err != nil {
			return nil, err
		}
		out = append(out, outEv)
	}
	return out, nil
}

func buildService(opts Options) panoramic.Service {
	svc := panoramic.Service{Name: opts.ServiceName}
	if opts.Namespace != "" {
		svc.Namespace = &opts.Namespace
	}
	if opts.Environment != "" {
		svc.Environment = &opts.Environment
	}
	if opts.Revision != "" {
		svc.Revision = &opts.Revision
	}
	return svc
}

func splitControllerAction(proc string) (string, string) {
	parts := strings.SplitN(proc, "#", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return proc, "index"
}

func resolveWorkflow(proc, ctrl, rawPath string, wfMap map[string]string) string {
	bestKey := ""
	bestVal := ""
	for k, v := range wfMap {
		if (strings.HasPrefix(proc, k) || strings.HasPrefix(ctrl, k) || strings.HasPrefix(rawPath, k)) && len(k) > len(bestKey) {
			bestKey = k
			bestVal = v
		}
	}
	if bestVal != "" {
		return bestVal
	}
	if ctrl == "" {
		return "unknown"
	}
	trimmed := strings.TrimSuffix(ctrl, "Controller")
	return slug(trimmed)
}

func clfWorkflow(norm string) string {
	trimmed := strings.Trim(norm, "/")
	if trimmed == "" {
		return "root"
	}
	seg := strings.SplitN(trimmed, "/", 2)[0]
	s := slug(seg)
	if s == "" {
		return "root"
	}
	return s
}

func normalizePath(raw string) string {
	p := strings.SplitN(raw, "?", 2)[0]
	p = numericSegRe.ReplaceAllString(p, "/:id/")
	if len(p) > 1 && strings.HasSuffix(p, "/") && !strings.HasSuffix(raw, "/") {
		p = strings.TrimSuffix(p, "/")
	}
	return p
}

func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugCleanRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func intPtr(v int) *int { return &v }
