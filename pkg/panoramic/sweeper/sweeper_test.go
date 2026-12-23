package sweeper_test

import (
	"strings"
	"testing"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/sweeper"
)

func TestSweepReaderClosesExpiredPairsOnly(t *testing.T) {
	stream := strings.Join([]string{
		`{"schema_version":"panoramic.event.v1","observation_id":"obs-1","observed_at":"2026-12-22T17:00:00Z","journey_id":"j-closed","run_id":"r-closed","workflow_id":"wf","flow_id":"wf.v1","cohort":"operational","checkpoint_id":"in","outcome":"ok","boundary":{"pair_id":"pair-closed","role":"ingress"},"service":{"name":"api"}}`,
		`{"schema_version":"panoramic.event.v1","observation_id":"obs-2","observed_at":"2026-12-22T17:00:05Z","journey_id":"j-closed","run_id":"r-closed","workflow_id":"wf","flow_id":"wf.v1","cohort":"operational","checkpoint_id":"out","outcome":"ok","boundary":{"pair_id":"pair-closed","role":"egress"},"service":{"name":"worker"}}`,
		`{"schema_version":"panoramic.event.v1","observation_id":"obs-3","observed_at":"2026-12-22T17:00:00Z","journey_id":"j-stale","run_id":"r-stale","workflow_id":"wf","flow_id":"wf.v1","cohort":"operational","checkpoint_id":"in","outcome":"ok","boundary":{"pair_id":"pair-stale","role":"ingress"},"service":{"name":"api"}}`,
		`{"schema_version":"panoramic.event.v1","observation_id":"obs-4","observed_at":"2026-12-22T17:25:00Z","journey_id":"j-fresh","run_id":"r-fresh","workflow_id":"wf","flow_id":"wf.v1","cohort":"control","checkpoint_id":"in","outcome":"ok","boundary":{"pair_id":"pair-fresh","role":"ingress"},"service":{"name":"api"}}`,
	}, "\n")

	now := time.Date(2026, 12, 22, 17, 30, 0, 0, time.UTC)
	out, err := sweeper.SweepReader(strings.NewReader(stream), now, 15*time.Minute)
	if err != nil {
		t.Fatalf("SweepReader failed: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("expected 1 expired pair, got %d", len(out))
	}
	ev := out[0]
	if err := ev.Validate(); err != nil {
		t.Fatalf("emitted timeout event failed validation: %v", err)
	}
	if ev.Boundary == nil || ev.Boundary.PairID == nil || *ev.Boundary.PairID != "pair-stale" {
		t.Fatalf("expected pair-stale, got %+v", ev.Boundary)
	}
	if ev.Boundary.Role != "interrupt" || ev.Interrupt == nil || ev.Interrupt.Kind != "timeout" {
		t.Fatalf("expected interrupt/timeout, got boundary=%+v interrupt=%+v", ev.Boundary, ev.Interrupt)
	}
}
