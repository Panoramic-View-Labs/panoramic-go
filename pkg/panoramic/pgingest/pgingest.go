package pgingest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/gates"
)

// BuildSQL converts a stream of panoramic.event.v1 and panoramic.gate.v1 JSON lines
// into idempotent PostgreSQL statements targeting panoramic-pg.
func BuildSQL(r io.Reader) (string, int, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var sb strings.Builder
	sb.WriteString("BEGIN;\n")
	count := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var header struct {
			SchemaVersion string `json:"schema_version"`
		}
		if err := json.Unmarshal([]byte(line), &header); err != nil {
			return "", count, fmt.Errorf("line %d: invalid JSON: %w", count+1, err)
		}
		if header.SchemaVersion == gates.GateSchemaVersionV1 {
			var stamp gates.Stamp
			if err := json.Unmarshal([]byte(line), &stamp); err != nil {
				return "", count, fmt.Errorf("line %d: invalid gate JSON: %w", count+1, err)
			}
			if err := stamp.Validate(); err != nil {
				return "", count, fmt.Errorf("line %d: invalid gate stamp: %w", count+1, err)
			}
			count++
			spanKind := stamp.SpanKind
			if spanKind == "" {
				spanKind = "gate_work"
			}
			sb.WriteString(fmt.Sprintf(
				"INSERT INTO panoramic.gate_stamps (work_item_id, gate_id, owner_role, stamped_at, source_kind, source_ref, run_id, span_kind, duration_ms, wait_ms) "+
					"SELECT %s, %s, %s, %s::timestamptz, %s, %s, %s, %s, %s, %s "+
					"WHERE NOT EXISTS (SELECT 1 FROM panoramic.gate_stamps WHERE work_item_id = %s AND gate_id = %s AND source_kind = %s AND source_ref = %s);\n",
				sqlText(stamp.WorkItemID),
				sqlText(stamp.GateID),
				sqlText(stamp.OwnerRole),
				sqlText(stamp.StampedAt),
				sqlText(stamp.SourceKind),
				sqlText(stamp.SourceRef),
				sqlNullText(stamp.RunID),
				sqlText(spanKind),
				sqlNullFloat(stamp.DurationMs),
				sqlNullFloat(stamp.WaitMs),
				sqlText(stamp.WorkItemID),
				sqlText(stamp.GateID),
				sqlText(stamp.SourceKind),
				sqlText(stamp.SourceRef),
			))
			continue
		}

		var ev panoramic.Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return "", count, fmt.Errorf("line %d: invalid JSON: %w", count+1, err)
		}
		if err := ev.Validate(); err != nil {
			return "", count, fmt.Errorf("line %d: invalid event: %w", count+1, err)
		}
		count++

		extJSON := marshalMap(ev.Extensions)
		wfCtxJSON := marshalMap(ev.WorkflowContext)
		locJSON := marshalAny(ev.CodeLocation)

		// Ensure parent run exists and transition terminal status on exit boundaries.
		runStatus, completedAt := deriveRunTerminalState(ev)
		var pathDur *float64
		if completedAt != nil && ev.Timing != nil {
			pathDur = ev.Timing.DurationMs
		}
		if completedAt != nil {
			sb.WriteString(fmt.Sprintf(
				"INSERT INTO panoramic.runs (run_id, journey_id, correlation_id, parent_run_id, baseline_run_id, workflow_id, flow_id, surface_flow_id, cohort, intent_id, actor_kind, trigger, fixture_key, service_name, code_revision, status, started_at, completed_at, path_duration_ms) "+
					"VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s::timestamptz, %s::timestamptz, %s) "+
					"ON CONFLICT (run_id) DO UPDATE SET status = EXCLUDED.status, completed_at = COALESCE(panoramic.runs.completed_at, EXCLUDED.completed_at), path_duration_ms = COALESCE(panoramic.runs.path_duration_ms, EXCLUDED.path_duration_ms);\n",
				sqlText(ev.RunID),
				sqlText(ev.JourneyID),
				sqlNullText(ev.CorrelationID),
				sqlNullText(ev.ParentRunID),
				sqlNullText(ev.BaselineRunID),
				sqlText(ev.WorkflowID),
				sqlText(ev.FlowID),
				sqlNullText(ev.SurfaceFlowID),
				sqlText(ev.Cohort),
				sqlNullText(ev.IntentID),
				sqlNullText(ev.ActorKind),
				sqlNullText(ev.Trigger),
				sqlNullText(ev.FixtureKey),
				sqlText(ev.Service.Name),
				sqlNullText(ev.Service.Revision),
				sqlText(runStatus),
				sqlText(ev.ObservedAt),
				sqlNullText(completedAt),
				sqlNullFloat(pathDur),
			))
		} else {
			sb.WriteString(fmt.Sprintf(
				"INSERT INTO panoramic.runs (run_id, journey_id, correlation_id, parent_run_id, baseline_run_id, workflow_id, flow_id, surface_flow_id, cohort, intent_id, actor_kind, trigger, fixture_key, service_name, code_revision, started_at) "+
					"VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s::timestamptz) "+
					"ON CONFLICT (run_id) DO NOTHING;\n",
				sqlText(ev.RunID),
				sqlText(ev.JourneyID),
				sqlNullText(ev.CorrelationID),
				sqlNullText(ev.ParentRunID),
				sqlNullText(ev.BaselineRunID),
				sqlText(ev.WorkflowID),
				sqlText(ev.FlowID),
				sqlNullText(ev.SurfaceFlowID),
				sqlText(ev.Cohort),
				sqlNullText(ev.IntentID),
				sqlNullText(ev.ActorKind),
				sqlNullText(ev.Trigger),
				sqlNullText(ev.FixtureKey),
				sqlText(ev.Service.Name),
				sqlNullText(ev.Service.Revision),
				sqlText(ev.ObservedAt),
			))
		}

		var bPair, bRole, bURI *string
		if ev.Boundary != nil {
			bPair = ev.Boundary.PairID
			bRole = &ev.Boundary.Role
			bURI = ev.Boundary.URI
		}
		var interruptKind *string
		if ev.Interrupt != nil {
			interruptKind = &ev.Interrupt.Kind
		}
		var exceptionType, exceptionSig *string
		if ev.Exception != nil {
			exceptionType = &ev.Exception.Type
			exceptionSig = ev.Exception.Signature
		}
		var gID, gRoute, gDec, gDisp, gReason, gOwner *string
		if ev.Gate != nil {
			gID = &ev.Gate.GateID
			gRoute = ev.Gate.RouteID
			gDec = ev.Gate.Decision
			gDisp = &ev.Gate.Disposition
			gReason = ev.Gate.ReasonCode
			gOwner = ev.Gate.Owner
		}
		var durMs, qWaitMs, prevMs, handoffMs *float64
		if ev.Timing != nil {
			durMs = ev.Timing.DurationMs
			qWaitMs = ev.Timing.QueueWaitMs
			prevMs = ev.Timing.TimeSincePreviousMs
			handoffMs = ev.Timing.HandoffLatencyMs
		}
		var traceID, spanID, traceparent *string
		if ev.OTel != nil {
			traceID = ev.OTel.TraceID
			spanID = ev.OTel.SpanID
			traceparent = ev.OTel.Traceparent
		}
		attempt := ev.Attempt
		if attempt <= 0 {
			attempt = 1
		}

		sb.WriteString(fmt.Sprintf(
			"INSERT INTO panoramic.observations ("+
				"observation_id, observed_at, journey_id, run_id, correlation_id, workflow_id, flow_id, cohort, "+
		"checkpoint_id, stage, component, surface, attempt, causal_seq, outcome, error_code, " +
				"exception_type, exception_signature, interrupt_kind, "+
				"boundary_pair_id, boundary_role, boundary_uri, "+
				"gate_id, gate_route_id, gate_decision, gate_disposition, gate_reason_code, gate_owner, "+
				"duration_ms, queue_wait_ms, time_since_previous_ms, handoff_latency_ms, "+
				"otel_trace_id, otel_span_id, otel_traceparent, code_location, workflow_context, extensions"+
				") VALUES (%s, %s::timestamptz, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %d, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s::jsonb, %s::jsonb, %s::jsonb) "+
				"ON CONFLICT (observation_id) DO NOTHING;\n",
			sqlText(ev.ObservationID),
			sqlText(ev.ObservedAt),
			sqlText(ev.JourneyID),
			sqlText(ev.RunID),
			sqlNullText(ev.CorrelationID),
			sqlText(ev.WorkflowID),
			sqlText(ev.FlowID),
			sqlText(ev.Cohort),
			sqlText(ev.CheckpointID),
			sqlNullText(ev.Stage),
			sqlNullText(ev.Component),
			sqlNullText(ev.Surface),
			attempt,
			sqlNullInt(ev.CausalSeq),
			sqlText(ev.Outcome),
			sqlNullText(ev.ErrorCode),
			sqlNullText(exceptionType),
			sqlNullText(exceptionSig),
			sqlNullText(interruptKind),
			sqlNullText(bPair),
			sqlNullText(bRole),
			sqlNullText(bURI),
			sqlNullText(gID),
			sqlNullText(gRoute),
			sqlNullText(gDec),
			sqlNullText(gDisp),
			sqlNullText(gReason),
			sqlNullText(gOwner),
			sqlNullFloat(durMs),
			sqlNullFloat(qWaitMs),
			sqlNullFloat(prevMs),
			sqlNullFloat(handoffMs),
			sqlNullText(traceID),
			sqlNullText(spanID),
			sqlNullText(traceparent),
			locJSON,
			wfCtxJSON,
			extJSON,
		))

		if ev.Boundary != nil && ev.Boundary.PairID != nil && *ev.Boundary.PairID != "" {
			surface := derefOr(ev.Surface, "unknown")
			uri := derefOr(ev.Boundary.URI, "unknown://")
			trigger := derefOr(ev.Trigger, "stream")
			actor := derefOr(ev.ActorKind, "service")
			sb.WriteString(fmt.Sprintf(
				"INSERT INTO panoramic.boundary_events (event_id, observed_at, run_id, journey_id, boundary_pair_id, boundary_role, surface, boundary_uri, trigger, actor_kind, outcome, interrupt_kind, exception_type, extensions) "+
					"VALUES (%s, %s::timestamptz, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s::jsonb) "+
					"ON CONFLICT (event_id) DO NOTHING;\n",
				sqlText(ev.ObservationID),
				sqlText(ev.ObservedAt),
				sqlText(ev.RunID),
				sqlText(ev.JourneyID),
				sqlText(*ev.Boundary.PairID),
				sqlText(ev.Boundary.Role),
				sqlText(surface),
				sqlText(uri),
				sqlText(trigger),
				sqlText(actor),
				sqlText(ev.Outcome),
				sqlNullText(interruptKind),
				sqlNullText(exceptionType),
				extJSON,
			))
		}
	}
	if err := scanner.Err(); err != nil {
		return "", count, err
	}
	sb.WriteString("COMMIT;\n")
	return sb.String(), count, nil
}

// ExecuteSQL pipes generated SQL to psql targeting dbConn (database name or URL).
func ExecuteSQL(dbConn, sqlText string) error {
	cmd := exec.Command("psql", "-v", "ON_ERROR_STOP=1", "-q", dbConn)
	cmd.Stdin = strings.NewReader(sqlText)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("psql failed: %w (%s)", err, strings.TrimSpace(errBuf.String()))
	}
	return nil
}

func sqlText(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func sqlNullText(s *string) string {
	if s == nil {
		return "NULL"
	}
	return sqlText(*s)
}

func sqlNullFloat(f *float64) string {
	if f == nil {
		return "NULL"
	}
	return fmt.Sprintf("%g", *f)
}

func sqlNullInt(n *int) string {
	if n == nil {
		return "NULL"
	}
	return fmt.Sprintf("%d", *n)
}

func marshalMap(m map[string]any) string {
	if len(m) == 0 {
		return "'{}'"
	}
	b, _ := json.Marshal(m)
	return sqlText(string(b))
}

func marshalAny(v any) string {
	if v == nil {
		return "NULL"
	}
	b, _ := json.Marshal(v)
	if string(b) == "null" {
		return "NULL"
	}
	return sqlText(string(b))
}

func derefOr(s *string, fallback string) string {
	if s == nil || *s == "" {
		return fallback
	}
	return *s
}

func deriveRunTerminalState(ev panoramic.Event) (string, *string) {
	ts := ev.ObservedAt
	if ev.Boundary != nil {
		switch ev.Boundary.Role {
		case "egress":
			if ev.Outcome == "error" || ev.Outcome == "failed" {
				return "failed", &ts
			}
			return "completed", &ts
		case "error":
			return "failed", &ts
		case "interrupt":
			if ev.Interrupt != nil {
				switch ev.Interrupt.Kind {
				case "gate_hold":
					return "held", &ts
				case "human_cancel":
					return "canceled", &ts
				}
			}
			return "interrupted", &ts
		}
	}
	if ev.Outcome == "error" || ev.Outcome == "failed" {
		return "failed", &ts
	}
	return "running", nil
}
