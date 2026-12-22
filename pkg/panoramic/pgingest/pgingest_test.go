package pgingest_test

import (
	"strings"
	"testing"

	"github.com/Panoramic-View-Labs/panoramic-go/pkg/panoramic/pgingest"
)

func TestBuildSQLFromJSONL(t *testing.T) {
	jsonl := `{"schema_version":"panoramic.event.v1","observation_id":"obs-1","observed_at":"2026-12-22T17:00:00Z","journey_id":"j-1","run_id":"r-1","workflow_id":"wf","flow_id":"wf.v1","cohort":"operational","checkpoint_id":"cp-1","outcome":"ok","boundary":{"pair_id":"pair-1","role":"ingress","uri":"http://POST/test"},"service":{"name":"svc"},"extensions":{"note":"it's fine"}}` + "\n"

	sql, count, err := pgingest.BuildSQL(strings.NewReader(jsonl))
	if err != nil {
		t.Fatalf("BuildSQL failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected count=1, got %d", count)
	}
	for _, want := range []string{
		"INSERT INTO panoramic.runs",
		"INSERT INTO panoramic.observations",
		"INSERT INTO panoramic.boundary_events",
		"ON CONFLICT (observation_id) DO NOTHING",
		`'{"note":"it''s fine"}'::jsonb`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("expected %q in generated SQL", want)
		}
	}
}
