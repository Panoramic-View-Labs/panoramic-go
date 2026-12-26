package catalogexport_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/catalogexport"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/verify"
)

func TestExportCandidateCatalogIntersectsGromaAndGraphify(t *testing.T) {
	root := t.TempDir()

	// Real source file on disk (5 lines)
	srcPath := filepath.Join(root, "cmd", "worker", "main.go")
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, []byte("package main\nfunc run() {}\nfunc stop() {}\nfunc helper() {}\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Groma C4 files
	compFile := filepath.Join(root, "groma", "systems", "demo", "containers", "core", "components", "worker.md")
	contFile := filepath.Join(root, "groma", "systems", "demo", "containers", "core", "container.md")
	for _, dir := range []string{filepath.Dir(compFile), filepath.Dir(contFile)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(contFile, []byte("---\ntype: C4 Container\ntitle: Core Runtime\ngroma:\n  id: core\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(compFile, []byte("---\ntype: C4 Component\ntitle: Worker Runner\ngroma:\n  id: worker\n  parent: core\n  code:\n    - scanner: go\n      file: cmd/worker/main.go\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Graphify AST graph (1 EXTRACTED link + 1 INFERRED ignored file)
	graphFile := filepath.Join(root, "graphify-out", "graph.json")
	if err := os.MkdirAll(filepath.Dir(graphFile), 0o755); err != nil {
		t.Fatal(err)
	}
	graphJSON := `{
		"nodes": [{"id":"n1","label":"run","_origin":"ast","source_file":"cmd/worker/main.go","source_location":"L2"}],
		"links": [
			{"source":"n1","target":"n2","confidence":"EXTRACTED","source_file":"cmd/worker/main.go","source_location":"L3"},
			{"source":"n1","target":"n3","confidence":"INFERRED","source_file":"cmd/worker/missing.go","source_location":"L9"}
		]
	}`
	if err := os.WriteFile(graphFile, []byte(graphJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	cat, err := catalogexport.ExportCandidateCatalog(catalogexport.Options{RootDir: root, SystemID: "demo", RepoName: "demo"})
	if err != nil {
		t.Fatalf("ExportCandidateCatalog failed: %v", err)
	}
	if len(cat.Assets) != 1 || cat.Assets[0].ID != "worker" || cat.Assets[0].Lifecycle != "candidate" {
		t.Fatalf("unexpected assets: %+v", cat.Assets)
	}
	src := cat.Assets[0].Sources[0]
	if src.Path != "cmd/worker/main.go" || src.StartLine != 2 || src.EndLine != 3 {
		t.Fatalf("unexpected source bounds: %+v", src)
	}

	outFile := filepath.Join(root, "catalog.json")
	raw, _ := json.MarshalIndent(cat, "", "  ")
	if err := os.WriteFile(outFile, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	checked, err := verify.VerifyCatalog(outFile, root)
	if err != nil || checked != 1 {
		t.Fatalf("VerifyCatalog failed checked=%d err=%v", checked, err)
	}
}

func TestExportCandidateCatalogFallsBackToGraphifyWithoutGroma(t *testing.T) {
	root := t.TempDir()

	ctrlPath := filepath.Join(root, "app", "controllers", "submissions_controller.rb")
	if err := os.MkdirAll(filepath.Dir(ctrlPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctrlPath, []byte("class SubmissionsController\n  def create\n  end\nend\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	graphFile := filepath.Join(root, "graphify-out", "graph.json")
	if err := os.MkdirAll(filepath.Dir(graphFile), 0o755); err != nil {
		t.Fatal(err)
	}
	graphJSON := `{
		"nodes": [{"id":"n1","label":"create","_origin":"ast","source_file":"app/controllers/submissions_controller.rb","source_location":"L2"}],
		"links": [{"source":"n1","target":"n2","confidence":"EXTRACTED","source_file":"app/controllers/submissions_controller.rb","source_location":"L3"}]
	}`
	if err := os.WriteFile(graphFile, []byte(graphJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	cat, err := catalogexport.ExportCandidateCatalog(catalogexport.Options{RootDir: root, SystemID: "ccs", RepoName: "just3ws/ccs"})
	if err != nil {
		t.Fatalf("ExportCandidateCatalog fallback failed: %v", err)
	}
	if len(cat.Domains) != 1 || cat.Domains[0].ID != "app-controllers" || cat.Domains[0].DomainType != "graphify_directory" {
		t.Fatalf("unexpected fallback domains: %+v", cat.Domains)
	}
	if len(cat.Assets) != 1 || cat.Assets[0].ID != "app-controllers-submissions-controller" {
		t.Fatalf("unexpected fallback assets: %+v", cat.Assets)
	}

	outFile := filepath.Join(root, "catalog.json")
	raw, _ := json.MarshalIndent(cat, "", "  ")
	if err := os.WriteFile(outFile, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	checked, err := verify.VerifyCatalog(outFile, root)
	if err != nil || checked != 1 {
		t.Fatalf("VerifyCatalog fallback failed checked=%d err=%v", checked, err)
	}
}
