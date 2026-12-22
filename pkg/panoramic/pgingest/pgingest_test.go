package pgingest_test

import (
	"strings"
	"testing"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/pgingest"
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

func TestBuildSQLUpdatesTerminalRunAndInterruptFields(t *testing.T) {
	jsonl := `{"schema_version":"panoramic.event.v1","observation_id":"obs-int-1","observed_at":"2026-12-22T17:01:00Z","journey_id":"j-1","run_id":"r-int","workflow_id":"wf","flow_id":"wf.v1","cohort":"operational","checkpoint_id":"worker.stop","outcome":"held","boundary":{"pair_id":"pair-int","role":"interrupt","uri":"job://worker/stop"},"interrupt":{"kind":"signal","signal":"SIGTERM"},"exception":{"type":"ActiveJob::Interrupted","signature":"Worker:SIGTERM"},"timing":{"duration_ms":42.5},"service":{"name":"svc"}}` + "\n"

	sql, count, err := pgingest.BuildSQL(strings.NewReader(jsonl))
	if err != nil || count != 1 {
		t.Fatalf("BuildSQL failed count=%d err=%v", count, err)
	}
	for _, want := range []string{
		"ON CONFLICT (run_id) DO UPDATE SET status = EXCLUDED.status",
		"'interrupted'",
		"'ActiveJob::Interrupted'",
		"'Worker:SIGTERM'",
		"'signal'",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("expected %q in SQL:\n%s", want, sql)
		}
	}
}
