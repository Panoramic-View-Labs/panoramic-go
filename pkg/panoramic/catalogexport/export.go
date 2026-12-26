package catalogexport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Options controls Groma C4 + Graphify AST candidate catalog export.
type Options struct {
	RootDir  string
	SystemID string
	RepoName string
}

// NarrativeContract records why a workflow or asset exists and what outcome it promises.
type NarrativeContract struct {
	NarrativeID          *string  `json:"narrative_id,omitempty"`
	StatedPurpose        string   `json:"stated_purpose"`
	Promise              string   `json:"promise"`
	ConsequenceIfBroken  *string  `json:"consequence_if_broken,omitempty"`
	Assumptions          []string `json:"assumptions,omitempty"`
	NonGoals             []string `json:"non_goals,omitempty"`
	AcceptableInterrupts []string `json:"acceptable_interrupts,omitempty"`
	DialoguePrompt       *string  `json:"dialogue_prompt,omitempty"`
	OwnerRole            *string  `json:"owner_role,omitempty"`
	ReviewedAt           *string  `json:"reviewed_at,omitempty"`
}

// Catalog matches spec/schemas/panoramic.catalog.v1.schema.json.
type Catalog struct {
	SchemaVersion          int                `json:"schema_version"`
	RegistryID             string             `json:"registry_id"`
	SourceSystemID         string             `json:"source_system_id"`
	ReviewedSourceRevision string             `json:"reviewed_source_revision"`
	SourceRevisionState    string             `json:"source_revision_state"`
	Description            string             `json:"description,omitempty"`
	Narrative              *NarrativeContract `json:"narrative,omitempty"`
	Communities            []Community        `json:"communities"`
	Domains                []Domain           `json:"domains"`
	Assets                 []Asset            `json:"assets"`
}

type Community struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Lifecycle   string `json:"lifecycle"`
}

type Domain struct {
	ID          string             `json:"id"`
	CommunityID string             `json:"community_id"`
	Name        string             `json:"name"`
	DomainType  string             `json:"domain_type"`
	Lifecycle   string             `json:"lifecycle"`
	Narrative   *NarrativeContract `json:"narrative,omitempty"`
}

type Asset struct {
	ID            string             `json:"id"`
	Type          string             `json:"type"`
	Name          string             `json:"name"`
	DomainID      string             `json:"domain_id"`
	Lifecycle     string             `json:"lifecycle"`
	Narrative     *NarrativeContract `json:"narrative,omitempty"`
	ParentAssetID *string            `json:"parent_asset_id,omitempty"`
	Composes      []string           `json:"composes,omitempty"`
	Sources       []Source           `json:"sources"`
}

type Source struct {
	Repo      string `json:"repo"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type graphDoc struct {
	Nodes []graphNode `json:"nodes"`
	Links []graphLink `json:"links"`
}

type graphNode struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Origin         string `json:"_origin"`
	SourceFile     string `json:"source_file"`
	SourceLocation string `json:"source_location"`
}

type graphLink struct {
	Source         string `json:"source"`
	Target         string `json:"target"`
	Confidence     string `json:"confidence"`
	SourceFile     string `json:"source_file"`
	SourceLocation string `json:"source_location"`
}

var locRe = regexp.MustCompile(`^L(\d+)(?:-L?(\d+))?$`)

type gromaComponent struct {
	ID     string
	Title  string
	Parent string
	Files  []string
}

// ExportCandidateCatalog intersects Groma C4 containers/components with
// Graphify EXTRACTED AST paths to emit panoramic.catalog.v1 (lifecycle=candidate).
func ExportCandidateCatalog(opts Options) (Catalog, error) {
	if opts.RootDir == "" {
		opts.RootDir = "."
	}
	rootAbs, err := filepath.Abs(opts.RootDir)
	if err != nil {
		return Catalog{}, err
	}

	gromaRoot := filepath.Join(rootAbs, "groma", "systems")
	graphPath := filepath.Join(rootAbs, "graphify-out", "graph.json")
	graphBytes, err := os.ReadFile(graphPath)
	if err != nil {
		return Catalog{}, fmt.Errorf("read %s: %w", graphPath, err)
	}
	var graph graphDoc
	if err := json.Unmarshal(graphBytes, &graph); err != nil {
		return Catalog{}, fmt.Errorf("parse %s: %w", graphPath, err)
	}

	// Collect line anchors per file from EXTRACTED links and AST nodes.
	extractedLines := make(map[string][]int)
	for _, n := range graph.Nodes {
		if n.SourceFile == "" || !strings.HasPrefix(n.Origin, "ast") {
			continue
		}
		if s, _, ok := parseLineLoc(n.SourceLocation); ok {
			extractedLines[filepath.ToSlash(n.SourceFile)] = append(extractedLines[filepath.ToSlash(n.SourceFile)], s)
		}
	}
	for _, l := range graph.Links {
		if l.Confidence != "EXTRACTED" || l.SourceFile == "" {
			continue
		}
		if s, _, ok := parseLineLoc(l.SourceLocation); ok {
			extractedLines[filepath.ToSlash(l.SourceFile)] = append(extractedLines[filepath.ToSlash(l.SourceFile)], s)
		}
	}

	systemID := opts.SystemID
	if systemID == "" {
		systemID = discoverSystemID(gromaRoot, filepath.Base(rootAbs))
	}
	repoName := opts.RepoName
	if repoName == "" {
		repoName = systemID
	}

	sysDir := filepath.Join(gromaRoot, systemID)
	communities := []Community{{
		ID:          systemID,
		Name:        titleCase(systemID),
		Description: "Candidate system derived from Groma C4 and Graphify EXTRACTED AST paths",
		Lifecycle:   "candidate",
	}}
	domainSeen := map[string]bool{}
	var domains []Domain
	var comps []gromaComponent

	if info, err := os.Stat(sysDir); err == nil && info.IsDir() {
		_ = filepath.WalkDir(sysDir, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil || d.IsDir() || filepath.Ext(p) != ".md" {
				return nil
			}
			raw, rErr := os.ReadFile(p)
			if rErr != nil {
				return nil
			}
			typ, id, title, parent, files := parseGromaMarkdown(string(raw))
			switch typ {
			case "C4 System":
				if title != "" {
					communities[0].Name = title
				}
			case "C4 Container":
				if id != "" && !domainSeen[id] {
					domainSeen[id] = true
					if title == "" {
						title = id
					}
					domains = append(domains, Domain{
						ID:          id,
						CommunityID: systemID,
						Name:        title,
						DomainType:  "c4_container",
						Lifecycle:   "candidate",
					})
				}
			case "C4 Component":
				if id == "" {
					return nil
				}
				if parent == "" {
					parent = systemID + "-core"
				}
				comps = append(comps, gromaComponent{ID: id, Title: firstNonEmpty(title, id), Parent: parent, Files: files})
			}
			return nil
		})
	}

	ensureDomain := func(domID, domainType string) {
		if domID == "" {
			domID = systemID + "-core"
		}
		if domainType == "" {
			domainType = "c4_container"
		}
		if !domainSeen[domID] {
			domainSeen[domID] = true
			domains = append(domains, Domain{
				ID:          domID,
				CommunityID: systemID,
				Name:        titleCase(domID),
				DomainType:  domainType,
				Lifecycle:   "candidate",
			})
		}
	}

	var assets []Asset
	for _, c := range comps {
		var sources []Source
		for _, f := range c.Files {
			norm := filepath.ToSlash(f)
			lines := extractedLines[norm]
			if len(lines) == 0 {
				continue
			}
			maxLines, ok := fileLineCount(filepath.Join(rootAbs, filepath.FromSlash(norm)))
			if !ok || maxLines < 1 {
				continue
			}
			startL, endL := boundsClamped(lines, maxLines)
			sources = append(sources, Source{
				Repo:      repoName,
				Path:      norm,
				StartLine: startL,
				EndLine:   endL,
			})
		}
		if len(sources) == 0 {
			continue
		}
		ensureDomain(c.Parent, "c4_container")
		dialogue := fmt.Sprintf("Compare runtime boundary pairs and queue waits for %s against this candidate purpose before promoting to approved.", c.Title)
		nid := "narrative/" + c.ID
		assets = append(assets, Asset{
			ID:        c.ID,
			Type:      "technology_asset",
			Name:      c.Title,
			DomainID:  c.Parent,
			Lifecycle: "candidate",
			Narrative: &NarrativeContract{
				NarrativeID:    &nid,
				StatedPurpose:  fmt.Sprintf("Execute %s cleanly inside %s.", c.Title, systemID),
				Promise:        fmt.Sprintf("Every ingress to %s resolves 1:1 to a verified egress or explicit interrupt/error.", c.ID),
				DialoguePrompt: &dialogue,
			},
			Sources: sources,
		})
	}

	desc := "Auto-exported Groma C4 + Graphify EXTRACTED candidate catalog"
	if len(assets) == 0 && len(extractedLines) > 0 {
		assets = buildGraphifyFallbackAssets(rootAbs, repoName, systemID, extractedLines, ensureDomain)
		if len(assets) > 0 {
			desc = "Auto-exported Graphify EXTRACTED candidate catalog (cold-repo fallback without Groma C4)"
		}
	}

	sort.Slice(domains, func(i, j int) bool { return domains[i].ID < domains[j].ID })
	sort.Slice(assets, func(i, j int) bool { return assets[i].ID < assets[j].ID })

	rev := gitShortHead(rootAbs)
	return Catalog{
		SchemaVersion:          1,
		RegistryID:             systemID + ".candidates.v1",
		SourceSystemID:         systemID,
		ReviewedSourceRevision: rev,
		SourceRevisionState:    "reviewed",
		Description:            desc,
		Communities:            communities,
		Domains:                domains,
		Assets:                 assets,
	}, nil
}

func buildGraphifyFallbackAssets(rootAbs, repoName, systemID string, extractedLines map[string][]int, ensureDomain func(string, string)) []Asset {
	paths := make([]string, 0, len(extractedLines))
	for p := range extractedLines {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var assets []Asset
	seenIDs := make(map[string]bool, len(paths))
	for _, norm := range paths {
		lines := extractedLines[norm]
		if len(lines) == 0 {
			continue
		}
		maxLines, ok := fileLineCount(filepath.Join(rootAbs, filepath.FromSlash(norm)))
		if !ok || maxLines < 1 {
			continue
		}
		domID := graphifyDomainID(systemID, norm)
		ensureDomain(domID, "graphify_directory")

		assetID := sanitizeSlug(strings.TrimSuffix(norm, filepath.Ext(norm)))
		if assetID == "" {
			assetID = "asset"
		}
		for seenIDs[assetID] {
			assetID += "-alt"
		}
		seenIDs[assetID] = true

		startL, endL := boundsClamped(lines, maxLines)
		nid := "narrative/" + assetID
		dialogue := fmt.Sprintf("Cold-repo candidate from Graphify AST bounds (%s:%d-%d); confirm whether this file represents a workflow ingress, transition, gate, or helper before promoting.", norm, startL, endL)
		assets = append(assets, Asset{
			ID:        assetID,
			Type:      "technology_asset",
			Name:      norm,
			DomainID:  domID,
			Lifecycle: "candidate",
			Narrative: &NarrativeContract{
				NarrativeID:    &nid,
				StatedPurpose:  fmt.Sprintf("Inspect and classify AST-grounded module %s inside %s.", norm, systemID),
				Promise:        fmt.Sprintf("Source anchor %s:%d-%d holds real code symbols pending workflow narrative confirmation.", norm, startL, endL),
				DialoguePrompt: &dialogue,
			},
			Sources: []Source{{
				Repo:      repoName,
				Path:      norm,
				StartLine: startL,
				EndLine:   endL,
			}},
		})
	}
	return assets
}

func graphifyDomainID(systemID, norm string) string {
	dir := filepath.ToSlash(filepath.Dir(norm))
	if dir == "." || dir == "" {
		return systemID + "-root"
	}
	parts := strings.Split(dir, "/")
	if len(parts) > 2 {
		parts = parts[:2]
	}
	slug := sanitizeSlug(strings.Join(parts, "-"))
	if slug == "" {
		return systemID + "-core"
	}
	return slug
}

var slugNonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

func sanitizeSlug(s string) string {
	s = strings.ToLower(s)
	s = slugNonAlnumRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func discoverSystemID(gromaSystemsDir, fallback string) string {
	entries, err := os.ReadDir(gromaSystemsDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				return e.Name()
			}
		}
	}
	return fallback
}

func parseGromaMarkdown(text string) (typ, id, title, parent string, files []string) {
	if !strings.HasPrefix(text, "---\n") {
		return
	}
	parts := strings.SplitN(text[4:], "\n---", 2)
	if len(parts) < 1 {
		return
	}
	for _, rawLine := range strings.Split(parts[0], "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "type:"):
			typ = trimYAMLVal(strings.TrimPrefix(line, "type:"))
		case strings.HasPrefix(line, "title:"):
			title = trimYAMLVal(strings.TrimPrefix(line, "title:"))
		case strings.HasPrefix(line, "id:"):
			id = trimYAMLVal(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "parent:"):
			parent = trimYAMLVal(strings.TrimPrefix(line, "parent:"))
		case strings.HasPrefix(line, "file:"):
			f := trimYAMLVal(strings.TrimPrefix(line, "file:"))
			if f != "" {
				files = append(files, f)
			}
		case strings.HasPrefix(line, "- file:"):
			f := trimYAMLVal(strings.TrimPrefix(line, "- file:"))
			if f != "" {
				files = append(files, f)
			}
		}
	}
	return
}

func trimYAMLVal(s string) string {
	return strings.Trim(strings.TrimSpace(s), `"'`)
}

func parseLineLoc(loc string) (int, int, bool) {
	m := locRe.FindStringSubmatch(strings.TrimSpace(loc))
	if m == nil {
		return 0, 0, false
	}
	s, err1 := strconv.Atoi(m[1])
	if err1 != nil || s < 1 {
		return 0, 0, false
	}
	e := s
	if m[2] != "" {
		if parsed, err2 := strconv.Atoi(m[2]); err2 == nil && parsed >= s {
			e = parsed
		}
	}
	return s, e, true
}

func fileLineCount(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return 0, false
	}
	n := bytes.Count(b, []byte{'\n'})
	if b[len(b)-1] != '\n' {
		n++
	}
	return n, true
}

func boundsClamped(lines []int, maxLine int) (int, int) {
	minL, maxL := lines[0], lines[0]
	for _, l := range lines[1:] {
		if l < minL {
			minL = l
		}
		if l > maxL {
			maxL = l
		}
	}
	if minL < 1 {
		minL = 1
	}
	if maxL > maxLine {
		maxL = maxLine
	}
	if maxL < minL {
		minL = maxL
	}
	return minL, maxL
}

func gitShortHead(root string) string {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "working-tree"
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return "working-tree"
	}
	return s
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
