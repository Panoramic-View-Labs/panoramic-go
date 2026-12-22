// Package otlpproject converts standard OpenTelemetry OTLP trace JSON
// (ExportTraceServiceRequest / collector file exporter JSONL) carrying
// panoramic.* span/resource attributes into panoramic.event.v1 JSONL records.
package otlpproject

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic"
	"github.com/panoramicviewlabs/panoramic-go/semconv"
)

type tracePayload struct {
	ResourceSpans []resourceSpan `json:"resourceSpans"`
}

type resourceSpan struct {
	Resource   otlpResource `json:"resource"`
	ScopeSpans []scopeSpan  `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []kv `json:"attributes"`
}

type scopeSpan struct {
	Spans []otlpSpan `json:"spans"`
}

type otlpSpan struct {
	TraceID           string     `json:"traceId"`
	SpanID            string     `json:"spanId"`
	ParentSpanID      string     `json:"parentSpanId"`
	Name              string     `json:"name"`
	StartTimeUnixNano any        `json:"startTimeUnixNano"`
	EndTimeUnixNano   any        `json:"endTimeUnixNano"`
	Attributes        []kv       `json:"attributes"`
	Status            otlpStatus `json:"status"`
}

type otlpStatus struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
}

type kv struct {
	Key   string   `json:"key"`
	Value anyValue `json:"value"`
}

type anyValue struct {
	StringValue *string  `json:"stringValue"`
	IntValue    any      `json:"intValue"`
	DoubleValue *float64 `json:"doubleValue"`
	BoolValue   *bool    `json:"boolValue"`
}

// Project reads OTLP ExportTraceServiceRequest JSON (either a single JSON object
// or newline-delimited objects as produced by OTel Collector's file exporter)
// and emits canonical panoramic.event.v1 records for spans carrying
// panoramic.journey.id.
func Project(r io.Reader, now time.Time) ([]panoramic.Event, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}

	var events []panoramic.Event
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	for {
		var payload tracePayload
		if err := dec.Decode(&payload); err == io.EOF {
			break
		} else if err != nil {
			// Fall back to strict line-by-line decoding so partial trailing newlines or
			// mixed JSON lines give accurate line errors.
			return projectLines(trimmed, now)
		}
		events = append(events, projectPayload(payload, now)...)
	}
	for _, ev := range events {
		if err := ev.Validate(); err != nil {
			return nil, fmt.Errorf("projected event %s (%s): %w", ev.CheckpointID, ev.JourneyID, err)
		}
	}
	return events, nil
}

// WriteJSONL converts OTLP input from r and writes compact panoramic.event.v1 JSONL lines to w.
func WriteJSONL(r io.Reader, w io.Writer, now time.Time) (int, error) {
	events, err := Project(r, now)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriter(w)
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			return 0, err
		}
		if _, err := bw.Write(b); err != nil {
			return 0, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return 0, err
		}
	}
	if err := bw.Flush(); err != nil {
		return 0, err
	}
	return len(events), nil
}

func projectLines(data []byte, now time.Time) ([]panoramic.Event, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var events []panoramic.Event
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var payload tracePayload
		if err := json.Unmarshal([]byte(line), &payload); err != nil {
			return nil, fmt.Errorf("line %d: invalid OTLP JSON: %w", lineNo, err)
		}
		events = append(events, projectPayload(payload, now)...)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for _, ev := range events {
		if err := ev.Validate(); err != nil {
			return nil, err
		}
	}
	return events, nil
}

func projectPayload(payload tracePayload, now time.Time) []panoramic.Event {
	var out []panoramic.Event
	for _, rs := range payload.ResourceSpans {
		resAttrs := attrMap(rs.Resource.Attributes)
		for _, ss := range rs.ScopeSpans {
			for _, sp := range ss.Spans {
				merged := make(map[string]anyValue, len(resAttrs)+len(sp.Attributes))
				for k, v := range resAttrs {
					merged[k] = v
				}
				for k, v := range attrMap(sp.Attributes) {
					merged[k] = v
				}
				journeyID := strAttr(merged, semconv.PanoramicJourneyID)
				if journeyID == "" {
					continue
				}
				ev := buildEventFromSpan(journeyID, sp, merged, now)
				out = append(out, ev)
			}
		}
	}
	return out
}

func buildEventFromSpan(journeyID string, sp otlpSpan, attrs map[string]anyValue, now time.Time) panoramic.Event {
	svcName := strAttr(attrs, "service.name")
	if svcName == "" {
		svcName = "unknown"
	}
	runID := strAttr(attrs, semconv.PanoramicRunID)
	if runID == "" {
		runID = strings.TrimSpace(sp.TraceID)
	}
	workflowID := strAttr(attrs, semconv.PanoramicWorkflowID)
	if workflowID == "" {
		workflowID = svcName
	}
	flowID := strAttr(attrs, semconv.PanoramicFlowID)
	if flowID == "" {
		flowID = workflowID + ".v1"
	}
	cohort := strAttr(attrs, semconv.PanoramicCohort)
	if cohort != semconv.PanoramicCohortControl {
		cohort = semconv.PanoramicCohortOperational
	}
	checkpointID := strAttr(attrs, semconv.PanoramicCheckpointID)
	if checkpointID == "" {
		checkpointID = strings.TrimSpace(sp.Name)
	}
	outcome := strAttr(attrs, semconv.PanoramicOutcome)
	if outcome == "" {
		if isErrorStatus(sp.Status.Code) {
			outcome = "error"
		} else {
			outcome = "ok"
		}
	}

	startNs := parseUnixNano(sp.StartTimeUnixNano)
	endNs := parseUnixNano(sp.EndTimeUnixNano)
	observedAt := now.UTC().Format(time.RFC3339Nano)
	if tsNs := endNs; tsNs > 0 {
		observedAt = time.Unix(0, tsNs).UTC().Format(time.RFC3339Nano)
	} else if startNs > 0 {
		observedAt = time.Unix(0, startNs).UTC().Format(time.RFC3339Nano)
	}

	ev := panoramic.Event{
		SchemaVersion: panoramic.SchemaVersionV1,
		ObservationID: strAttr(attrs, semconv.PanoramicObservationID),
		ObservedAt:    observedAt,
		JourneyID:     journeyID,
		RunID:         runID,
		CorrelationID: optStr(attrs, semconv.PanoramicCorrelationID),
		ParentRunID:   optStr(attrs, semconv.PanoramicParentRunID),
		BaselineRunID: optStr(attrs, semconv.PanoramicBaselineRunID),
		WorkflowID:    workflowID,
		FlowID:        flowID,
		SurfaceFlowID: optStr(attrs, semconv.PanoramicSurfaceFlowID),
		Cohort:        cohort,
		FixtureKey:    optStr(attrs, semconv.PanoramicFixtureKey),
		IntentID:      optStr(attrs, semconv.PanoramicIntentID),
		ActorKind:     optStr(attrs, semconv.PanoramicActorKind),
		Trigger:       optStr(attrs, semconv.PanoramicTrigger),
		CheckpointID:  checkpointID,
		Stage:         optStr(attrs, semconv.PanoramicStage),
		Component:     optStr(attrs, semconv.PanoramicComponent),
		Surface:       optStr(attrs, semconv.PanoramicSurface),
		Attempt:       int(intAttr(attrs, semconv.PanoramicAttempt, 1)),
		Outcome:       outcome,
		ErrorCode:     firstOptStr(attrs, "panoramic.error_code", "error.type"),
		Service: panoramic.Service{
			Name:        svcName,
			Namespace:   optStr(attrs, "service.namespace"),
			Environment: firstOptStr(attrs, "deployment.environment.name", "deployment.environment"),
			Revision:    firstOptStr(attrs, semconv.PanoramicCodeRevision, "service.version"),
		},
	}

	if role := strAttr(attrs, semconv.PanoramicBoundaryRole); role != "" {
		ev.Boundary = &panoramic.Boundary{
			PairID: optStr(attrs, semconv.PanoramicBoundaryPairID),
			Role:   role,
			URI:    optStr(attrs, semconv.PanoramicBoundaryURI),
		}
	}

	if gateID := strAttr(attrs, semconv.PanoramicGateID); gateID != "" {
		disp := strAttr(attrs, semconv.PanoramicGateDisposition)
		if disp == "" {
			disp = semconv.PanoramicGateDispositionContinued
		}
		ev.Gate = &panoramic.Gate{
			GateID:      gateID,
			RouteID:     optStr(attrs, semconv.PanoramicGateRouteID),
			Decision:    optStr(attrs, semconv.PanoramicGateDecision),
			Disposition: disp,
			ReasonCode:  optStr(attrs, semconv.PanoramicGateReasonCode),
			Owner:       optStr(attrs, semconv.PanoramicGateOwner),
		}
	}

	dur := floatAttr(attrs, semconv.PanoramicDurationMs)
	if dur == nil && endNs >= startNs && startNs > 0 {
		computed := float64(endNs-startNs) / 1e6
		dur = &computed
	}
	qWait := floatAttr(attrs, semconv.PanoramicQueueWaitMs)
	prevMs := floatAttr(attrs, semconv.PanoramicTimeSincePreviousMs)
	handoffMs := floatAttr(attrs, semconv.PanoramicHandoffLatencyMs)
	if dur != nil || qWait != nil || prevMs != nil || handoffMs != nil {
		ev.Timing = &panoramic.Timing{
			DurationMs:          dur,
			QueueWaitMs:         qWait,
			TimeSincePreviousMs: prevMs,
			HandoffLatencyMs:    handoffMs,
		}
	}

	tid := strings.TrimSpace(sp.TraceID)
	sid := strings.TrimSpace(sp.SpanID)
	tp := strAttr(attrs, semconv.PanoramicOTelTraceparent)
	if tp == "" && len(tid) == 32 && len(sid) == 16 {
		tp = fmt.Sprintf("00-%s-%s-01", strings.ToLower(tid), strings.ToLower(sid))
	}
	if tid != "" || sid != "" || tp != "" {
		ev.OTel = &panoramic.OTelBridge{
			TraceID:     nonEmptyPtr(tid),
			SpanID:      nonEmptyPtr(sid),
			Traceparent: nonEmptyPtr(tp),
		}
	}

	if fp := firstOptStr(attrs, semconv.PanoramicCodeFilepath, "code.filepath"); fp != nil {
		var lineno *int
		if n := intAttr(attrs, semconv.PanoramicCodeLineno, int64(intAttr(attrs, "code.lineno", 0))); n > 0 {
			ln := int(n)
			lineno = &ln
		}
		ev.CodeLocation = &panoramic.CodeLocation{
			Filepath: *fp,
			Lineno:   lineno,
			Function: firstOptStr(attrs, semconv.PanoramicCodeFunction, "code.function"),
		}
	}

	ev.Normalize(now)
	return ev
}

func attrMap(items []kv) map[string]anyValue {
	m := make(map[string]anyValue, len(items))
	for _, item := range items {
		m[item.Key] = item.Value
	}
	return m
}

func strAttr(m map[string]anyValue, key string) string {
	v, ok := m[key]
	if !ok {
		return ""
	}
	if v.StringValue != nil {
		return strings.TrimSpace(*v.StringValue)
	}
	if v.IntValue != nil {
		return fmt.Sprintf("%v", v.IntValue)
	}
	if v.DoubleValue != nil {
		return strconv.FormatFloat(*v.DoubleValue, 'f', -1, 64)
	}
	if v.BoolValue != nil {
		return strconv.FormatBool(*v.BoolValue)
	}
	return ""
}

func optStr(m map[string]anyValue, key string) *string {
	s := strAttr(m, key)
	if s == "" {
		return nil
	}
	return &s
}

func firstOptStr(m map[string]anyValue, keys ...string) *string {
	for _, k := range keys {
		if ptr := optStr(m, k); ptr != nil {
			return ptr
		}
	}
	return nil
}

func intAttr(m map[string]anyValue, key string, fallback int64) int64 {
	v, ok := m[key]
	if !ok {
		return fallback
	}
	if v.IntValue != nil {
		if n := parseUnixNano(v.IntValue); n != 0 {
			return n
		}
	}
	if v.StringValue != nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(*v.StringValue), 10, 64); err == nil {
			return n
		}
	}
	return fallback
}

func floatAttr(m map[string]anyValue, key string) *float64 {
	v, ok := m[key]
	if !ok {
		return nil
	}
	if v.DoubleValue != nil {
		f := *v.DoubleValue
		return &f
	}
	if v.IntValue != nil {
		f := float64(parseUnixNano(v.IntValue))
		return &f
	}
	if v.StringValue != nil {
		if f, err := strconv.ParseFloat(strings.TrimSpace(*v.StringValue), 64); err == nil {
			return &f
		}
	}
	return nil
}

func parseUnixNano(raw any) int64 {
	switch val := raw.(type) {
	case nil:
		return 0
	case float64:
		return int64(val)
	case int64:
		return val
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		if err != nil {
			return 0
		}
		return n
	default:
		n, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprintf("%v", val)), 10, 64)
		if err != nil {
			return 0
		}
		return n
	}
}

func isErrorStatus(code any) bool {
	switch val := code.(type) {
	case float64:
		return int(val) == 2
	case int:
		return val == 2
	case string:
		s := strings.TrimSpace(val)
		return s == "2" || s == "STATUS_CODE_ERROR"
	default:
		return false
	}
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
