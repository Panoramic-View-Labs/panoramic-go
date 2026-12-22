package panoramic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panoramic-View-Labs/panoramic-go/pkg/panoramic"
	"github.com/Panoramic-View-Labs/panoramic-go/semconv"
)

func TestEventNormalizeValidateAndMetricLabels(t *testing.T) {
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	ev := panoramic.Event{
		JourneyID:     "journey-123",
		RunID:         "run-456",
		CorrelationID: panoramic.StrPtr("corr-789"),
		WorkflowID:    "media-publication",
		FlowID:        "media-enrichment.v1",
		Cohort:        semconv.PanoramicCohortOperational,
		CheckpointID:  "transcribe",
		Stage:         panoramic.StrPtr("enrichment"),
		Outcome:       "ok",
		Boundary: &panoramic.Boundary{
			PairID: panoramic.StrPtr("pair-1"),
			Role:   semconv.PanoramicBoundaryRoleCheckpoint,
		},
		Gate: &panoramic.Gate{
			GateID:      "confidence_gate",
			Disposition: semconv.PanoramicGateDispositionContinued,
		},
		Service: panoramic.Service{Name: "media-pipeline"},
	}

	ev.Normalize(now)
	if err := ev.Validate(); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if ev.Attempt != 1 {
		t.Fatalf("expected default attempt=1, got %d", ev.Attempt)
	}

	labels := ev.MetricLabels()
	for _, forbidden := range []string{
		semconv.PanoramicJourneyID,
		semconv.PanoramicRunID,
		semconv.PanoramicCorrelationID,
		semconv.PanoramicBoundaryPairID,
	} {
		if _, exists := labels[forbidden]; exists {
			t.Fatalf("high-cardinality attribute %q leaked into MetricLabels()", forbidden)
		}
	}
	if labels[semconv.PanoramicCohort] != "operational" || labels[semconv.PanoramicGateID] != "confidence_gate" {
		t.Fatalf("unexpected metric labels: %#v", labels)
	}
}

func TestEventValidationRejectsInvalidFields(t *testing.T) {
	neg := -1.0
	ev := panoramic.Event{
		SchemaVersion: panoramic.SchemaVersionV1,
		ObservationID: "obs-1",
		ObservedAt:    "2026-12-22T17:00:00Z",
		JourneyID:     "j",
		RunID:         "r",
		WorkflowID:    "wf",
		FlowID:        "wf.v1",
		Cohort:        "bogus",
		CheckpointID:  "cp",
		Outcome:       "ok",
		Boundary:      &panoramic.Boundary{Role: "sideways"},
		Gate:          &panoramic.Gate{GateID: "g", Disposition: "nope"},
		Timing:        &panoramic.Timing{DurationMs: &neg},
		Service:       panoramic.Service{Name: "svc"},
	}
	err := ev.Validate()
	if err == nil {
		t.Fatal("expected validation failure")
	}
	for _, want := range []string{"cohort", "boundary.role", "gate.disposition", "timing.duration_ms"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q in error %q", want, err.Error())
		}
	}
}

func TestContextHTTPAndEnvironPropagation(t *testing.T) {
	c := panoramic.Carrier{
		JourneyID:     "j-1",
		RunID:         "r-2",
		CorrelationID: "c-3",
		WorkflowID:    "turn.action",
		FlowID:        "combat.v1",
		Cohort:        semconv.PanoramicCohortControl,
		Traceparent:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}

	hdr := make(http.Header)
	panoramic.InjectHTTPHeaders(c, hdr)
	gotHTTP := panoramic.ExtractHTTPHeaders(hdr)
	if gotHTTP != c {
		t.Fatalf("HTTP carrier mismatch: got %#v want %#v", gotHTTP, c)
	}

	envMap := make(map[string]string)
	for _, entry := range c.Environ() {
		k, v, _ := strings.Cut(entry, "=")
		envMap[k] = v
	}
	gotEnv := panoramic.CarrierFromEnv(func(k string) string { return envMap[k] })
	if gotEnv != c {
		t.Fatalf("env carrier mismatch: got %#v want %#v", gotEnv, c)
	}
}

func TestWriterAndFileSinkWithSlog(t *testing.T) {
	ctx := panoramic.WithCarrier(context.Background(), panoramic.Carrier{
		JourneyID:  "j-10",
		RunID:      "r-20",
		WorkflowID: "cli",
		FlowID:     "cli.v1",
		Cohort:     semconv.PanoramicCohortOperational,
	})

	var buf bytes.Buffer
	sink := panoramic.NewWriterSink(&buf)
	if err := sink.Emit(ctx, panoramic.Event{
		CheckpointID: "start",
		Outcome:      "ok",
		Service:      panoramic.Service{Name: "duel-cli"},
	}); err != nil {
		t.Fatalf("WriterSink.Emit failed: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &decoded); err != nil {
		t.Fatalf("invalid emitted JSON: %v", err)
	}
	if decoded["schema_version"] != panoramic.SchemaVersionV1 || decoded["journey_id"] != "j-10" {
		t.Fatalf("unexpected decoded event: %#v", decoded)
	}

	// Cross-validate emitted JSON against spec schema when sibling spec repo is present.
	schemaPath := filepath.Join("..", "..", "..", "spec", "schemas", "panoramic.event.v1.schema.json")
	if _, err := os.Stat(schemaPath); err == nil {
		if uvPath, lookErr := exec.LookPath("uv"); lookErr == nil {
			specDir := filepath.Join("..", "..", "..", "spec")
			cmd := exec.Command(uvPath, "run", "--project", specDir, "--quiet", "python", "-c",
				"import json,sys,jsonschema; s=json.load(open(sys.argv[1])); jsonschema.Draft202012Validator(s, format_checker=jsonschema.FormatChecker()).validate(json.loads(sys.stdin.read()))",
				schemaPath)
			cmd.Stdin = bytes.NewReader(bytes.TrimSpace(buf.Bytes()))
			if out, valErr := cmd.CombinedOutput(); valErr != nil {
				t.Fatalf("spec JSON schema validation failed: %v: %s", valErr, out)
			}
		}
	}

	tmpFile := filepath.Join(t.TempDir(), "nested", "panoramic.jsonl")
	fileSink := panoramic.NewFileSink(tmpFile)
	if err := fileSink.Emit(ctx, panoramic.Event{
		CheckpointID: "done",
		Outcome:      "ok",
		Service:      panoramic.Service{Name: "duel-cli"},
	}); err != nil {
		t.Fatalf("FileSink.Emit failed: %v", err)
	}
	if _, err := os.Stat(tmpFile); err != nil {
		t.Fatalf("expected JSONL file to exist: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(panoramic.NewSlogHandler(slog.NewJSONHandler(&logBuf, nil)))
	logger.InfoContext(ctx, "checkpoint")
	if !strings.Contains(logBuf.String(), `"panoramic.journey.id":"j-10"`) {
		t.Fatalf("expected panoramic.journey.id in slog output, got %s", logBuf.String())
	}
}
