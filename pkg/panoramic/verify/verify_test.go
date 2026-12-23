package verify_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/verify"
)

func TestVerifyZ3WithMockRunner(t *testing.T) {
	dir := t.TempDir()
	proofDir := filepath.Join(dir, "docs", "proofs")
	if err := os.MkdirAll(proofDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proofDir, "01_model.smt2"), []byte("; Expected verdict: sat\n(check-sat)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proofDir, "02_safety.smt2"), []byte("; expecting unsat\n(check-sat)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proofDir, "03_seq.smt2"), []byte("; Expected results: sat, then two unsat queries.\n(check-sat)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ticks := 0
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	cert, err := verify.VerifyZ3(verify.Z3Options{
		RootDir:  dir,
		ProofDir: proofDir,
		Now: func() time.Time {
			ticks++
			return base.Add(time.Duration(ticks) * 5 * time.Millisecond)
		},
		RunCmd: func(name string, args ...string) (string, string, error) {
			switch name {
			case "z3":
				if args[0] == "--version" {
					return "Z3 version 4.13.0", "", nil
				}
				switch filepath.Base(args[len(args)-1]) {
				case "01_model.smt2":
					return "sat\n", "", nil
				case "03_seq.smt2":
					return "sat\nunsat\nunsat\n", "", nil
				default:
					return "unsat\n", "", nil
				}
			case "git":
				return "abc1234\n", "", nil
			default:
				return "", "", fmt.Errorf("unexpected cmd %s", name)
			}
		},
	})
	if err != nil {
		t.Fatalf("VerifyZ3 failed: %v", err)
	}
	if cert.Status != "PROVED" || cert.ProvedCount != 3 || cert.TotalCount != 3 {
		t.Fatalf("unexpected cert: %#v", cert)
	}
}

func TestVerifyZ3RealBinaryIfInstalled(t *testing.T) {
	if _, err := exec.LookPath("z3"); err != nil {
		t.Skip("z3 not installed")
	}
	dir := t.TempDir()
	proofDir := filepath.Join(dir, "docs", "proofs")
	if err := os.MkdirAll(proofDir, 0o755); err != nil {
		t.Fatal(err)
	}
	smt := "; expecting unsat\n(declare-const x Int)\n(assert (> x 0))\n(assert (< x 0))\n(check-sat)\n"
	if err := os.WriteFile(filepath.Join(proofDir, "contradiction.smt2"), []byte(smt), 0o644); err != nil {
		t.Fatal(err)
	}
	cert, err := verify.VerifyZ3(verify.Z3Options{RootDir: dir, ProofDir: proofDir})
	if err != nil {
		t.Fatalf("real z3 verify failed: %v", err)
	}
	if cert.Status != "PROVED" || cert.ProvedCount != 1 {
		t.Fatalf("expected PROVED, got %#v", cert)
	}
}

func TestVerifyCatalogAnchors(t *testing.T) {
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "app", "flow.rb")
	if err := os.MkdirAll(filepath.Dir(srcFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcFile, []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	okCatalog := filepath.Join(dir, "catalog.json")
	if err := os.WriteFile(okCatalog, []byte(`{"source_system_id":"s","reviewed_source_revision":"abc","assets":[{"id":"a1","sources":[{"path":"app/flow.rb","start_line":1,"end_line":3}]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := verify.VerifyCatalog(okCatalog, dir)
	if err != nil || n != 1 {
		t.Fatalf("expected valid catalog (1 anchor), got n=%d err=%v", n, err)
	}

	badCatalog := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badCatalog, []byte(`{"source_system_id":"s","reviewed_source_revision":"abc","assets":[{"id":"a1","sources":[{"path":"app/flow.rb","start_line":2,"end_line":10}]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := verify.VerifyCatalog(badCatalog, dir); err == nil {
		t.Fatal("expected out-of-bounds catalog check to fail")
	}

	badNarrative := filepath.Join(dir, "bad_narrative.json")
	if err := os.WriteFile(badNarrative, []byte(`{"source_system_id":"s","reviewed_source_revision":"abc","assets":[{"id":"a1","narrative":{"stated_purpose":"Serve users"},"sources":[{"path":"app/flow.rb","start_line":1,"end_line":2}]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := verify.VerifyCatalog(badNarrative, dir); err == nil {
		t.Fatal("expected narrative missing promise to fail VerifyCatalog")
	}
}
