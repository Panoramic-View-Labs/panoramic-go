package otlpproject

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/pgingest"
	"github.com/panoramicviewlabs/panoramic-go/semconv"
)

func TestProjectOTLPCollectorSpansAndFilterNonPanoramic(t *testing.T) {
	sample := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"showcase-go"}},{"key":"service.namespace","value":{"stringValue":"panoramicviewlabs"}}]},"scopeSpans":[{"spans":[{"traceId":"0123456789abcdef0123456789abcdef","spanId":"1111111111111111","name":"noise.span","startTimeUnixNano":"1766435000000000000","endTimeUnixNano":"1766435000010000000","attributes":[]},{"traceId":"0123456789abcdef0123456789abcdef","spanId":"2222222222222222","name":"checkout.authorize","startTimeUnixNano":"1766435000000000000","endTimeUnixNano":"1766435000125000000","status":{"code":1},"attributes":[{"key":"panoramic.journey.id","value":{"stringValue":"j-otlp-1"}},{"key":"panoramic.run.id","value":{"stringValue":"r-otlp-1"}},{"key":"panoramic.workflow.id","value":{"stringValue":"polyglot.checkout"}},{"key":"panoramic.cohort","value":{"stringValue":"operational"}},{"key":"panoramic.boundary.role","value":{"stringValue":"ingress"}},{"key":"panoramic.boundary.pair_id","value":{"stringValue":"pair-1"}},{"key":"panoramic.gate.id","value":{"stringValue":"z3_contract"}},{"key":"panoramic.gate.disposition","value":{"stringValue":"continued"}}]}]}]}]}` + "\n" +
		`{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"showcase-py"}}]},"scopeSpans":[{"spans":[{"traceId":"fedcba9876543210fedcba9876543210","spanId":"3333333333333333","name":"recommend.fallback","startTimeUnixNano":"1766435001000000000","endTimeUnixNano":"1766435001250000000","status":{"code":2},"attributes":[{"key":"panoramic.journey.id","value":{"stringValue":"j-otlp-ctrl"}},{"key":"panoramic.cohort","value":{"stringValue":"control"}},{"key":"panoramic.fixture.key","value":{"stringValue":"chaos-payment"}}]}]}]}]}`

	now := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	events, err := Project(strings.NewReader(sample), now)
	if err != nil {
		t.Fatalf("Project returned error: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 projected events (ignoring noise.span), got %d", len(events))
	}

	op := events[0]
	if op.JourneyID != "j-otlp-1" || op.Cohort != semconv.PanoramicCohortOperational {
		t.Fatalf("unexpected operational event identity/cohort: %+v", op)
	}
	if op.Timing == nil || op.Timing.DurationMs == nil || *op.Timing.DurationMs != 125.0 {
		t.Fatalf("expected computed duration_ms=125.0, got %+v", op.Timing)
	}
	if op.Boundary == nil || op.Boundary.Role != "ingress" || op.Gate == nil || op.Gate.GateID != "z3_contract" {
		t.Fatalf("expected boundary and gate metadata, got boundary=%+v gate=%+v", op.Boundary, op.Gate)
	}
	if op.OTel == nil || op.OTel.Traceparent == nil || *op.OTel.Traceparent != "00-0123456789abcdef0123456789abcdef-2222222222222222-01" {
		t.Fatalf("unexpected OTel traceparent bridge: %+v", op.OTel)
	}

	ctrl := events[1]
	if ctrl.Cohort != semconv.PanoramicCohortControl || ctrl.Outcome != "error" || ctrl.RunID != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("unexpected control fault event: %+v", ctrl)
	}

	var jsonl bytes.Buffer
	n, err := WriteJSONL(strings.NewReader(sample), &jsonl, now)
	if err != nil || n != 2 {
		t.Fatalf("WriteJSONL failed n=%d err=%v", n, err)
	}
	sqlText, sqlCount, err := pgingest.BuildSQL(&jsonl)
	if err != nil || sqlCount != 2 || !strings.Contains(sqlText, "panoramic.observations") {
		t.Fatalf("pgingest.BuildSQL roundtrip failed count=%d err=%v", sqlCount, err)
	}
}

func TestProjectSynthesizesErrorAndPairsIngressSpans(t *testing.T) {
	sample := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"media-pipeline"}}]},"scopeSpans":[{"spans":[{"traceId":"e02cfa2581a0d1fa32c2924bf2ed2641","spanId":"e13937a17094a832","name":"GET /api/status","startTimeUnixNano":"1797979362372407000","endTimeUnixNano":"1797979362529905000","attributes":[{"key":"http.request.method","value":{"stringValue":"GET"}},{"key":"http.route","value":{"stringValue":"/api/status"}},{"key":"panoramic.boundary.role","value":{"stringValue":"ingress"}}]},{"traceId":"72a7abe6bc6f6b44d3711f797da0dce7","spanId":"25bcafce7636c29d","name":"ScanIntakeQueuesJob","startTimeUnixNano":"1797979381700439000","endTimeUnixNano":"1797979381720240000","status":{"code":2,"message":"cannot load such file -- panoramic_view/active_record_append_only"},"attributes":[{"key":"code.namespace","value":{"stringValue":"ScanIntakeQueuesJob"}}]}]}]}]}`

	now := time.Date(2026, 12, 22, 22, 0, 0, 0, time.UTC)
	events, err := ProjectWithOptions(strings.NewReader(sample), now, Options{
		SynthesizeJourney:  true,
		PairCompletedSpans: true,
	})
	if err != nil {
		t.Fatalf("ProjectWithOptions returned error: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 events (paired ingress+egress + stock error span), got %d", len(events))
	}
	if events[0].Boundary == nil || events[0].Boundary.Role != semconv.PanoramicBoundaryRoleIngress {
		t.Fatalf("expected ingress first event, got %+v", events[0].Boundary)
	}
	if events[1].Boundary == nil || events[1].Boundary.Role != semconv.PanoramicBoundaryRoleEgress {
		t.Fatalf("expected closing egress event, got %+v", events[1].Boundary)
	}
	if *events[0].Boundary.PairID != *events[1].Boundary.PairID {
		t.Fatalf("pair mismatch: %q vs %q", *events[0].Boundary.PairID, *events[1].Boundary.PairID)
	}
	if events[0].Surface == nil || *events[0].Surface != "http" || events[0].Boundary.URI == nil || *events[0].Boundary.URI != "http://GET/api/status" {
		t.Fatalf("expected derived http surface and URI, got surface=%v uri=%v", events[0].Surface, events[0].Boundary.URI)
	}
	errEv := events[2]
	if !strings.HasPrefix(errEv.JourneyID, "otel:media-pipeline:") || errEv.Exception == nil || errEv.Exception.Signature == nil {
		t.Fatalf("expected synthesized journey + exception metadata for stock error span, got %+v", errEv)
	}
}
