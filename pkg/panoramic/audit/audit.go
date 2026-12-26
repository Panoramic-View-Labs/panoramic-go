package audit

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Options controls deterministic legacy-hazard and oracle pre-flight auditing.
type Options struct {
	RootDir   string
	Preflight bool
}

// Finding records a single deterministic code, test-suite, or environment hazard.
type Finding struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"` // "high" | "medium" | "info"
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail,omitempty"`
}

// TestSuiteStat captures active vs commented behavioral test/spec density.
type TestSuiteStat struct {
	Files          int `json:"files"`
	ActiveCases    int `json:"active_cases"`
	CommentedCases int `json:"commented_cases"`
}

// Report aggregates deterministic cold-repo hazard checks and pre-flight status.
type Report struct {
	RootDir    string        `json:"root_dir"`
	TestHealth TestSuiteStat `json:"test_health"`
	Findings   []Finding     `json:"findings"`
}

var (
	bangMethodRe      = regexp.MustCompile(`\.(?:flatten|compact|uniq|sort|map|collect|select|reject|reverse)!`)
	activeScenarioRe  = regexp.MustCompile(`^\s*Scenario(?:\s+Outline)?:`)
	commentScenarioRe = regexp.MustCompile(`^\s*#\s*Scenario(?:\s+Outline)?:`)
	activeSpecRe      = regexp.MustCompile(`^\s*(?:it|specify|scenario)\s+["']`)
	commentSpecRe     = regexp.MustCompile(`^\s*#\s*(?:it|specify|scenario)\s+["']`)
	beforeSaveRe      = regexp.MustCompile(`^\s*before_(?:save|validation)\s+:([a-zA-Z0-9_]+)`)
	defMethodRe       = regexp.MustCompile(`^\s*def\s+([a-zA-Z0-9_?!]+)`)
	debuggerRe        = regexp.MustCompile(`(?:require\s+['"]ruby-debug['"]|\bdebugger\b|\bbinding\.(?:pry|irb)\b|\braise\s+TODO\b)`)
	composePortRe     = regexp.MustCompile(`^\s*-\s*["']?(?:\d+\.\d+\.\d+\.\d+:)?(\d+):(\d+)["']?`)
	guardRe           = regexp.MustCompile(`(?:\buser_signed_in\?|\bcurrent_user\.nil\?|\bunless\s+current_user\b|\bif\s+current_user(?:\s|$|\&\&|\b))`)
	currentUserCallRe = regexp.MustCompile(`\bcurrent_user\.[a-zA-Z_][a-zA-Z0-9_?!]*`)
	safeCurrentUserRe = regexp.MustCompile(`\bcurrent_user\.(?:try\(|nil\?)`)
)

// Run executes deterministic legacy hazard checks and optional oracle pre-flight checks on RootDir.
func Run(opts Options) (Report, error) {
	if strings.TrimSpace(opts.RootDir) == "" {
		opts.RootDir = "."
	}
	rootAbs, err := filepath.Abs(opts.RootDir)
	if err != nil {
		return Report{}, err
	}
	rep := Report{RootDir: rootAbs}

	err = filepath.WalkDir(rootAbs, func(path string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			switch name {
			case ".git", "node_modules", "vendor", "tmp", "log", "_site", ".venv":
				return filepath.SkipDir
			}
			return nil
		}

		rel, _ := filepath.Rel(rootAbs, path)
		rel = filepath.ToSlash(rel)
		ext := strings.ToLower(filepath.Ext(name))

		switch {
		case ext == ".feature":
			scanTestIllusion(path, rel, true, &rep)
		case strings.HasSuffix(name, "_spec.rb"):
			scanTestIllusion(path, rel, false, &rep)
		case ext == ".haml" || ext == ".erb" || ext == ".rb":
			bodyBytes, rErr := os.ReadFile(path)
			if rErr != nil {
				return nil
			}
			text := string(bodyBytes)
			scanChainedBang(rel, text, &rep)
			if ext == ".haml" && strings.HasPrefix(rel, "app/views/") {
				scanPartialAuthGuardHaml(rel, text, &rep)
			}
			if ext == ".rb" {
				if strings.HasPrefix(rel, "app/models/") {
					scanNoopCallback(rel, text, &rep)
				}
				if strings.HasPrefix(rel, "app/") || strings.HasPrefix(rel, "lib/") {
					scanLeftoverDebuggers(rel, text, &rep)
				}
			}
		case opts.Preflight && (name == "docker-compose.yml" || name == "docker-compose.yaml"):
			scanComposePorts(path, rel, &rep)
		}
		return nil
	})
	if err != nil {
		return Report{}, err
	}

	if opts.Preflight {
		scanColimaPreflight(&rep)
	}

	sort.Slice(rep.Findings, func(i, j int) bool {
		if rep.Findings[i].Severity != rep.Findings[j].Severity {
			return sevRank(rep.Findings[i].Severity) < sevRank(rep.Findings[j].Severity)
		}
		if rep.Findings[i].Rule != rep.Findings[j].Rule {
			return rep.Findings[i].Rule < rep.Findings[j].Rule
		}
		if rep.Findings[i].Path != rep.Findings[j].Path {
			return rep.Findings[i].Path < rep.Findings[j].Path
		}
		return rep.Findings[i].Line < rep.Findings[j].Line
	})
	return rep, nil
}

func sevRank(s string) int {
	switch s {
	case "high":
		return 0
	case "medium":
		return 1
	default:
		return 2
	}
}

func scanChainedBang(rel, text string, rep *Report) {
	lines := strings.Split(text, "\n")
	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "-#") {
			continue
		}
		matches := bangMethodRe.FindAllString(raw, -1)
		if len(matches) >= 2 {
			rep.Findings = append(rep.Findings, Finding{
				Rule:     "chained_bang_mutator",
				Severity: "high",
				Path:     rel,
				Line:     idx + 1,
				Summary:  fmt.Sprintf("Chained Ruby bang mutators (%s) crash on nil when any step makes zero changes", strings.Join(matches, "")),
				Detail:   trimmed,
			})
		}
	}
}

func scanPartialAuthGuardHaml(rel, text string, rep *Report) {
	lines := strings.Split(text, "\n")
	hasGuardInFile := guardRe.MatchString(text)
	if !hasGuardInFile {
		return
	}

	guardIndent := -1
	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "-#") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if guardIndent >= 0 && indent <= guardIndent {
			guardIndent = -1
		}
		if guardRe.MatchString(trimmed) {
			guardIndent = indent
			continue
		}
		if guardIndent >= 0 && indent > guardIndent {
			continue
		}
		if currentUserCallRe.MatchString(trimmed) && !safeCurrentUserRe.MatchString(trimmed) {
			rep.Findings = append(rep.Findings, Finding{
				Rule:     "partial_auth_guard",
				Severity: "high",
				Path:     rel,
				Line:     idx + 1,
				Summary:  "Dereferences current_user outside auth guard in template using user_signed_in?",
				Detail:   trimmed,
			})
		}
	}
}

func scanNoopCallback(rel, text string, rep *Report) {
	lines := strings.Split(text, "\n")
	callbacks := make(map[string]int)
	for idx, raw := range lines {
		if m := beforeSaveRe.FindStringSubmatch(raw); m != nil {
			callbacks[m[1]] = idx + 1
		}
	}
	if len(callbacks) == 0 {
		return
	}

	eigenIndent := -1
	for i := 0; i < len(lines); i++ {
		trimmedLine := strings.TrimSpace(lines[i])
		curLineIndent := len(lines[i]) - len(strings.TrimLeft(lines[i], " \t"))
		if trimmedLine == "class << self" {
			eigenIndent = curLineIndent
			continue
		}
		if eigenIndent >= 0 {
			if trimmedLine == "end" && curLineIndent <= eigenIndent {
				eigenIndent = -1
			}
			continue
		}
		if strings.Contains(lines[i], "def self.") {
			continue
		}
		m := defMethodRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		name := m[1]
		if _, isCB := callbacks[name]; !isCB {
			continue
		}
		defIndent := len(lines[i]) - len(strings.TrimLeft(lines[i], " \t"))
		var body []string
		for j := i + 1; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			curIndent := len(lines[j]) - len(strings.TrimLeft(lines[j], " \t"))
			if trimmed == "end" && curIndent <= defIndent {
				break
			}
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				body = append(body, trimmed)
			}
		}
		if len(body) == 0 {
			continue
		}
		joined := strings.Join(body, "\n")
		mutatesSelf := strings.Contains(joined, "self.") && (strings.Contains(joined, "=") || strings.Contains(joined, "!") || strings.Contains(joined, "<<"))
		assigns := strings.Contains(joined, "=") || strings.Contains(joined, "update_") || strings.Contains(joined, "write_attribute")
		if !mutatesSelf && !assigns {
			rep.Findings = append(rep.Findings, Finding{
				Rule:     "noop_callback_transform",
				Severity: "medium",
				Path:     rel,
				Line:     i + 1,
				Summary:  fmt.Sprintf("Callback #%s executes without assigning self.<attr> or persisting state", name),
				Detail:   body[0],
			})
		}
	}
}

func scanLeftoverDebuggers(rel, text string, rep *Report) {
	lines := strings.Split(text, "\n")
	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := debuggerRe.FindString(trimmed); m != "" {
			rep.Findings = append(rep.Findings, Finding{
				Rule:     "leftover_debugger_or_todo",
				Severity: "high",
				Path:     rel,
				Line:     idx + 1,
				Summary:  fmt.Sprintf("Active runtime blocker %q inside executable code", strings.TrimSpace(m)),
				Detail:   trimmed,
			})
		}
	}
}

func scanTestIllusion(path, rel string, isFeature bool, rep *Report) {
	bodyBytes, err := os.ReadFile(path)
	if err != nil {
		return
	}
	rep.TestHealth.Files++
	active, commented := 0, 0
	for _, raw := range strings.Split(string(bodyBytes), "\n") {
		if isFeature {
			if activeScenarioRe.MatchString(raw) {
				active++
			} else if commentScenarioRe.MatchString(raw) {
				commented++
			}
		} else {
			if activeSpecRe.MatchString(raw) {
				active++
			} else if commentSpecRe.MatchString(raw) {
				commented++
			}
		}
	}
	rep.TestHealth.ActiveCases += active
	rep.TestHealth.CommentedCases += commented

	if commented > 0 && (active == 0 || commented > active) {
		sev := "medium"
		if active == 0 {
			sev = "high"
		}
		rep.Findings = append(rep.Findings, Finding{
			Rule:     "commented_test_suite_illusion",
			Severity: sev,
			Path:     rel,
			Line:     1,
			Summary:  fmt.Sprintf("Test file has %d active case(s) vs %d commented-out case(s)", active, commented),
		})
	}
}

func scanComposePorts(path, rel string, rep *Report) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for idx, raw := range strings.Split(string(rawBytes), "\n") {
		m := composePortRe.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		hostPort := m[1]
		conn, dErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", hostPort), 150*time.Millisecond)
		if dErr == nil {
			_ = conn.Close()
			rep.Findings = append(rep.Findings, Finding{
				Rule:     "preflight_port_collision",
				Severity: "medium",
				Path:     rel,
				Line:     idx + 1,
				Summary:  fmt.Sprintf("Compose host port :%s already has an active listener on 127.0.0.1:%s", hostPort, hostPort),
				Detail:   strings.TrimSpace(raw),
			})
		}
	}
}

func scanColimaPreflight(rep *Report) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	diskDir := filepath.Join(home, ".colima", "_lima", "_disks", "colima")
	if info, sErr := os.Stat(diskDir); sErr == nil && info.IsDir() {
		dataDisk := filepath.Join(diskDir, "datadisk")
		if _, dErr := os.Stat(dataDisk); os.IsNotExist(dErr) {
			rep.Findings = append(rep.Findings, Finding{
				Rule:     "preflight_orphan_lima_disk",
				Severity: "info",
				Path:     diskDir,
				Summary:  "Orphan empty Lima disk directory lacks datadisk and will block `colima start` until removed",
			})
		}
	}
	if _, lErr := exec.LookPath("colima-status"); lErr == nil {
		out, err := exec.Command("colima-status", "--json").Output()
		if err == nil || len(out) > 0 {
			var status struct {
				Healthy bool `json:"healthy"`
			}
			if json.Unmarshal(out, &status) == nil && !status.Healthy {
				rep.Findings = append(rep.Findings, Finding{
					Rule:     "preflight_colima_stopped",
					Severity: "info",
					Path:     "colima",
					Summary:  "Colima Docker runtime is unhealthy/stopped; container-backed specs cannot run live yet",
				})
			}
		}
	}
}
