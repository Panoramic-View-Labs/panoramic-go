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
    {"id": "workflow/turn-action", "parent_asset_id": "workflow/match-lifecycle", "composes": ["workflow/combat-resolution", "gate/validate-action"]},
    {"id": "gate/validate-action", "parent_asset_id": "workflow/turn-action", "narrative": {"narrative_id": "narrative/phalanx-validate-action"}},
    {"id": "workflow/combat-resolution", "parent_asset_id": "workflow/turn-action"},
    {"id": "workflow/unused-spectate", "parent_asset_id": "workflow/match-lifecycle"}
  ]
}`
	events := `{"match_id":"m1","qa_run_id":"q1","workflow_id":"match.lifecycle","node_id":"bootstrap","pair_id":"p-boot","role":"ingress"}
{"match_id":"m1","qa_run_id":"q1","workflow_id":"turn.action","node_id":"bot.decision","pair_id":"p-turn","role":"ingress"}
{"match_id":"m1","qa_run_id":"q1","workflow_id":"turn.action","node_id":"err.action_rejected","extensions":{"narrative_ref":"narrative/phalanx-validate-action"},"pair_id":"p-gate","role":"error","error_code":"http_500","exception":{"type":"ActionView::Template::Error"},"code_location":{"filepath":"app/views/schedules/printable.html.haml","lineno":1}}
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
	if rep.EventsProcessed != 5 {
		t.Fatalf("expected 5 events, got %d", rep.EventsProcessed)
	}
	if len(rep.DeadBranches) != 1 || rep.DeadBranches[0] != "unused-spectate" {
		t.Fatalf("expected dead branch unused-spectate only (validate-action matched via narrative_ref), got %#v", rep.DeadBranches)
	}
	if len(rep.ShadowPaths) != 1 || rep.ShadowPaths[0] != "shadow.backfill" {
		t.Fatalf("expected shadow path shadow.backfill, got %#v", rep.ShadowPaths)
	}
	if len(rep.OpenPairs) != 2 {
		t.Fatalf("expected 2 open pairs (p-boot, p-shadow), got %#v", rep.OpenPairs)
	}
	if rep.FlowVariety.ClosedPairs != 2 || rep.FlowVariety.OpenWIP != 2 {
		t.Fatalf("expected FlowVariety closed=2 open_wip=2, got %#v", rep.FlowVariety)
	}
	if len(rep.FlowVariety.BoundaryRolesObserved) != 3 {
		t.Fatalf("expected 3 distinct boundary roles (egress, error, ingress), got %#v", rep.FlowVariety.BoundaryRolesObserved)
	}
	if len(rep.FaultHotspots) != 1 || rep.FaultHotspots[0].Filepath != "app/views/schedules/printable.html.haml" || rep.FaultHotspots[0].Lineno != 1 {
		t.Fatalf("expected FaultHotspots with code_location, got %#v", rep.FaultHotspots)
	}
	hints := RemediationHints(rep)
	if len(hints) != 4 {
		t.Fatalf("expected 4 actionable hints (open_pairs, hyrum_drift, dead_branches, fault_hotspot), got %#v", hints)
	}
}

func TestComputeComparesControlVsOperationalCohorts(t *testing.T) {
	dir := t.TempDir()
	eventsPath := filepath.Join(dir, "events.jsonl")
	events := `{"workflow_id":"sesjas","cohort":"control","pair_id":"c1","role":"ingress"}
{"workflow_id":"sesjas","cohort":"control","pair_id":"c1","role":"egress"}
{"workflow_id":"admin-backoffice","cohort":"operational","pair_id":"o1","role":"ingress"}
{"workflow_id":"admin-backoffice","cohort":"operational","pair_id":"o1","role":"egress"}
{"workflow_id":"feature-flag-switch","cohort":"operational","pair_id":"o2","role":"gate"}
`
	if err := os.WriteFile(eventsPath, []byte(events), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := Compute(Options{
		EventsPath:     eventsPath,
		Cohort:         "all",
		CompareCohorts: "control:operational",
	})
	if err != nil {
		t.Fatalf("Compute with CompareCohorts failed: %v", err)
	}
	if rep.CohortComparison == nil {
		t.Fatalf("expected CohortComparison, got nil")
	}
	if len(rep.CohortComparison.OnlyInLeft) != 1 || rep.CohortComparison.OnlyInLeft[0] != "sesjas" {
		t.Fatalf("expected OnlyInLeft [sesjas], got %#v", rep.CohortComparison.OnlyInLeft)
	}
	if len(rep.CohortComparison.OnlyInRight) != 2 {
		t.Fatalf("expected OnlyInRight [admin-backoffice feature-flag-switch], got %#v", rep.CohortComparison.OnlyInRight)
	}
}
