package verify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ProofCertificate matches panoramic.proof.v1.schema.json.
type ProofCertificate struct {
	SchemaVersion      string            `json:"schema_version"`
	GeneratedAt        string            `json:"generated_at"`
	Status             string            `json:"status"`
	Reason             *string           `json:"reason"`
	Z3Version          string            `json:"z3_version"`
	GitHeadSHA         string            `json:"git_head_sha"`
	ProofSourcesSHA256 map[string]string `json:"proof_sources_sha256,omitempty"`
	ProvedCount        int               `json:"proved_count"`
	TotalCount         int               `json:"total_count"`
	TotalElapsedMs     float64           `json:"total_elapsed_ms"`
	Theorems           []TheoremResult   `json:"theorems"`
}

// TheoremResult records the verification result of one .smt2 proof file.
type TheoremResult struct {
	File          string   `json:"file"`
	Path          string   `json:"path"`
	Expected      string   `json:"expected"`
	Verdicts      []string `json:"verdicts"`
	Passed        bool     `json:"passed"`
	SourceSHA256  string   `json:"source_sha256"`
	ElapsedMs     float64  `json:"elapsed_ms"`
	OutputPreview string   `json:"output_preview,omitempty"`
	Stderr        string   `json:"stderr,omitempty"`
}

// Z3Options configures Z3 verification.
type Z3Options struct {
	RootDir  string
	ProofDir string
	Now      func() time.Time
	RunCmd   func(name string, args ...string) (stdout, stderr string, err error)
}

var verdictLineRe = regexp.MustCompile(`^(sat|unsat|unknown)$`)
var expectRe = regexp.MustCompile(`(?im)^\s*;.*expect(?:ing)?:\s*(sat|unsat)\b`)

// VerifyZ3 executes Z3 against all *.smt2 files in ProofDir and produces a panoramic.proof.v1 certificate.
func VerifyZ3(opts Z3Options) (ProofCertificate, error) {
	if opts.RootDir == "" {
		opts.RootDir = "."
	}
	if opts.ProofDir == "" {
		opts.ProofDir = filepath.Join(opts.RootDir, "docs", "proofs")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.RunCmd == nil {
		opts.RunCmd = defaultRunCmd
	}

	files, err := filepath.Glob(filepath.Join(opts.ProofDir, "*.smt2"))
	if err != nil {
		return ProofCertificate{}, err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return ProofCertificate{}, fmt.Errorf("no .smt2 proof files found in %s", opts.ProofDir)
	}

	z3VerOut, _, err := opts.RunCmd("z3", "--version")
	if err != nil {
		return ProofCertificate{}, fmt.Errorf("z3 invocation failed: %w", err)
	}
	z3Version := strings.TrimSpace(z3VerOut)
	if z3Version == "" {
		z3Version = "z3"
	}

	headOut, _, headErr := opts.RunCmd("git", "-C", opts.RootDir, "rev-parse", "--short", "HEAD")
	gitSHA := strings.TrimSpace(headOut)
	if headErr != nil || gitSHA == "" {
		gitSHA = "unknown"
	}

	cert := ProofCertificate{
		SchemaVersion:      "panoramic.proof.v1",
		GeneratedAt:        opts.Now().UTC().Format(time.RFC3339),
		Z3Version:          z3Version,
		GitHeadSHA:         gitSHA,
		ProofSourcesSHA256: make(map[string]string, len(files)),
		TotalCount:         len(files),
	}

	var totalMs float64
	allPassed := true
	for _, f := range files {
		raw, readErr := os.ReadFile(f)
		if readErr != nil {
			return ProofCertificate{}, readErr
		}
		sum := sha256.Sum256(raw)
		hexSum := hex.EncodeToString(sum[:])
		base := filepath.Base(f)
		rel, relErr := filepath.Rel(opts.RootDir, f)
		if relErr != nil {
			rel = f
		}
		cert.ProofSourcesSHA256[base] = hexSum

		expected := parseExpectedVerdict(string(raw))
		start := opts.Now()
		stdout, stderr, runErr := opts.RunCmd("z3", f)
		elapsedMs := float64(opts.Now().Sub(start).Microseconds()) / 1000.0
		if elapsedMs < 0 {
			elapsedMs = 0
		}
		totalMs += elapsedMs

		verdicts := extractVerdicts(stdout)
		if len(verdicts) == 0 {
			verdicts = []string{"unknown"}
		}
		passed := runErr == nil && allMatch(verdicts, expected)
		if passed {
			cert.ProvedCount++
		} else {
			allPassed = false
		}

		cert.Theorems = append(cert.Theorems, TheoremResult{
			File:          base,
			Path:          filepath.ToSlash(rel),
			Expected:      expected,
			Verdicts:      verdicts,
			Passed:        passed,
			SourceSHA256:  hexSum,
			ElapsedMs:     elapsedMs,
			OutputPreview: strings.TrimSpace(stdout),
			Stderr:        strings.TrimSpace(stderr),
		})
	}

	cert.TotalElapsedMs = totalMs
	if allPassed {
		cert.Status = "PROVED"
	} else {
		cert.Status = "FAILED"
		msg := fmt.Sprintf("%d/%d theorems failed", cert.TotalCount-cert.ProvedCount, cert.TotalCount)
		cert.Reason = &msg
	}
	return cert, nil
}

func parseExpectedVerdict(src string) string {
	if m := expectRe.FindStringSubmatch(src); len(m) == 2 {
		return strings.ToLower(m[1])
	}
	return "unsat"
}

func extractVerdicts(stdout string) []string {
	var out []string
	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if verdictLineRe.MatchString(trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

func allMatch(verdicts []string, expected string) bool {
	if len(verdicts) == 0 {
		return false
	}
	for _, v := range verdicts {
		if v != expected {
			return false
		}
	}
	return true
}

// DiagramReport summarizes D2 diagram compilation or drift checking.
type DiagramReport struct {
	Checked int      `json:"checked"`
	Stale   []string `json:"stale,omitempty"`
	Built   []string `json:"built,omitempty"`
}

// VerifyDiagrams checks or builds *.d2 diagrams using the converged layout flags.
func VerifyDiagrams(dir, outDir string, checkOnly bool) (DiagramReport, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.d2"))
	if err != nil {
		return DiagramReport{}, err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return DiagramReport{}, fmt.Errorf("no .d2 files found in %s", dir)
	}
	if outDir == "" {
		outDir = filepath.Join(dir, "svg")
	}
	if !checkOnly {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return DiagramReport{}, err
		}
	}

	var report DiagramReport
	for _, src := range files {
		report.Checked++
		name := strings.TrimSuffix(filepath.Base(src), ".d2") + ".svg"
		target := filepath.Join(outDir, name)
		if checkOnly {
			tmpDir, tmpErr := os.MkdirTemp("", "panoramic-d2-*")
			if tmpErr != nil {
				return report, tmpErr
			}
			tmpOut := filepath.Join(tmpDir, name)
			_, stderr, runErr := defaultRunCmd("d2", "--layout=elk", "--theme=0", "--dark-theme=200", "--pad=24", src, tmpOut)
			if runErr != nil {
				_ = os.RemoveAll(tmpDir)
				return report, fmt.Errorf("d2 %s: %w (%s)", src, runErr, strings.TrimSpace(stderr))
			}
			want, wErr := os.ReadFile(tmpOut)
			_ = os.RemoveAll(tmpDir)
			if wErr != nil {
				return report, wErr
			}
			got, gErr := os.ReadFile(target)
			if gErr != nil || !bytes.Equal(want, got) {
				report.Stale = append(report.Stale, target)
			}
			continue
		}

		_, stderr, runErr := defaultRunCmd("d2", "--layout=elk", "--theme=0", "--dark-theme=200", "--pad=24", src, target)
		if runErr != nil {
			return report, fmt.Errorf("d2 %s: %w (%s)", src, runErr, strings.TrimSpace(stderr))
		}
		report.Built = append(report.Built, target)
	}

	if checkOnly && len(report.Stale) > 0 {
		return report, fmt.Errorf("stale diagram artifacts: %s", strings.Join(report.Stale, ", "))
	}
	return report, nil
}

type catalogDoc struct {
	SourceSystemID         string         `json:"source_system_id"`
	ReviewedSourceRevision string         `json:"reviewed_source_revision"`
	Assets                 []catalogAsset `json:"assets"`
}

type catalogAsset struct {
	ID      string          `json:"id"`
	Sources []catalogSource `json:"sources"`
}

type catalogSource struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// VerifyCatalog checks that every source-line anchor in a panoramic.catalog.v1 file exists within file bounds.
func VerifyCatalog(catalogPath, rootDir string) (int, error) {
	raw, err := os.ReadFile(catalogPath)
	if err != nil {
		return 0, err
	}
	var doc catalogDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, err
	}
	if strings.TrimSpace(doc.SourceSystemID) == "" || strings.TrimSpace(doc.ReviewedSourceRevision) == "" {
		return 0, errors.New("catalog missing source_system_id or reviewed_source_revision")
	}

	var checked int
	var errs []string
	for _, asset := range doc.Assets {
		for _, src := range asset.Sources {
			checked++
			full := filepath.Join(rootDir, filepath.FromSlash(src.Path))
			body, rErr := os.ReadFile(full)
			if rErr != nil {
				errs = append(errs, fmt.Sprintf("%s: missing %s", asset.ID, src.Path))
				continue
			}
			lineCount := countLines(body)
			if src.StartLine < 1 || src.EndLine < src.StartLine || src.EndLine > lineCount {
				errs = append(errs, fmt.Sprintf("%s: %s:%d-%d out of bounds (lines=%d)", asset.ID, src.Path, src.StartLine, src.EndLine, lineCount))
			}
		}
	}
	if len(errs) > 0 {
		return checked, errors.New(strings.Join(errs, "; "))
	}
	return checked, nil
}

func countLines(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	n := bytes.Count(b, []byte{'\n'})
	if b[len(b)-1] != '\n' {
		n++
	}
	return n
}

func defaultRunCmd(name string, args ...string) (string, string, error) {
	cmd := exec.Command(name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}
