package dfgdiff

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComputeDetectsMatchedDeadShadowAndOpenPairs(t *testing.T) {
	dir := t.TempDir()
	catalogPath := filepath.Join(dir, "catalog.json")
	eventsPath := filepath.Join(dir, "events.jsonl")

	catalog := `{
  "assets": [
    {"id": "workflow/match-lifecycle", "composes": ["workflow/turn-action", "workflow/unused-spectate"]},
    {"id": "workflow/turn-action", "parent_asset_id": "workflow/match-lifecycle", "composes": ["workflow/combat-resolution"]},
    {"id": "workflow/combat-resolution", "parent_asset_id": "workflow/turn-action"},
    {"id": "workflow/unused-spectate", "parent_asset_id": "workflow/match-lifecycle"}
  ]
}`
	events := `{"match_id":"m1","qa_run_id":"q1","workflow_id":"match.lifecycle","node_id":"bootstrap","pair_id":"p-boot","role":"ingress"}
{"match_id":"m1","qa_run_id":"q1","workflow_id":"turn.action","node_id":"bot.decision","pair_id":"p-turn","role":"ingress"}
{"match_id":"m1","qa_run_id":"q1","workflow_id":"combat.resolution","node_id":"engine.event","pair_id":"p-turn","role":"egress"}
{"match_id":"m1","qa_run_id":"q1","workflow_id":"shadow.backfill","node_id":"backfill","pair_id":"p-shadow","role":"ingress"}
`
	if err := os.WriteFile(catalogPath, []byte(catalog), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, []byte(events), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := Compute(Options{
		CatalogPath: catalogPath,
		EventsPath:  eventsPath,
		Cohort:      "control",
	})
	if err != nil {
		t.Fatalf("Compute failed: %v", err)
	}
	if rep.EventsProcessed != 4 {
		t.Fatalf("expected 4 events, got %d", rep.EventsProcessed)
	}
	if len(rep.DeadBranches) != 1 || rep.DeadBranches[0] != "unused-spectate" {
		t.Fatalf("expected dead branch unused-spectate, got %#v", rep.DeadBranches)
	}
	if len(rep.ShadowPaths) != 1 || rep.ShadowPaths[0] != "shadow.backfill" {
		t.Fatalf("expected shadow path shadow.backfill, got %#v", rep.ShadowPaths)
	}
	if len(rep.OpenPairs) != 2 {
		t.Fatalf("expected 2 open pairs (p-boot, p-shadow), got %#v", rep.OpenPairs)
	}
}
