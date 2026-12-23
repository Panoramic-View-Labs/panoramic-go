package panoramic

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/semconv"
)

const SchemaVersionV1 = "panoramic.event.v1"

// Service identifies the emitting runtime.
type Service struct {
	Name        string  `json:"name"`
	Namespace   *string `json:"namespace,omitempty"`
	Environment *string `json:"environment,omitempty"`
	Revision    *string `json:"revision,omitempty"`
}

// Boundary describes a paired ingress/egress/handoff/gate/checkpoint/interrupt/error seam.
type Boundary struct {
	PairID *string `json:"pair_id,omitempty"`
	Role   string  `json:"role"`
	URI    *string `json:"uri,omitempty"`
}

// Interrupt captures controlled pause/yield/cancellation without labeling as a fault.
type Interrupt struct {
	Kind   string  `json:"kind"`
	Signal *string `json:"signal,omitempty"`
	Reason *string `json:"reason,omitempty"`
}

// Exception captures an unexpected error/panic class and normalized signature.
type Exception struct {
	Type      string  `json:"type"`
	Signature *string `json:"signature,omitempty"`
	Category  *string `json:"category,omitempty"`
}

// Gate captures a decision gate and its disposition.
type Gate struct {
	GateID      string  `json:"gate_id"`
	RouteID     *string `json:"route_id,omitempty"`
	Decision    *string `json:"decision,omitempty"`
	Disposition string  `json:"disposition"`
	ReasonCode  *string `json:"reason_code,omitempty"`
	Owner       *string `json:"owner,omitempty"`
}

// Timing captures non-additive timing intervals in milliseconds.
type Timing struct {
	DurationMs          *float64 `json:"duration_ms,omitempty"`
	QueueWaitMs         *float64 `json:"queue_wait_ms,omitempty"`
	TimeSincePreviousMs *float64 `json:"time_since_previous_ms,omitempty"`
	HandoffLatencyMs    *float64 `json:"handoff_latency_ms,omitempty"`
}

// OTelBridge links durable Panoramic evidence to an ephemeral OTel trace/span.
type OTelBridge struct {
	TraceID     *string `json:"trace_id,omitempty"`
	SpanID      *string `json:"span_id,omitempty"`
	Traceparent *string `json:"traceparent,omitempty"`
}

// CodeLocation records the repository-relative call site emitting a marker.
type CodeLocation struct {
	Filepath string  `json:"filepath"`
	Lineno   *int    `json:"lineno,omitempty"`
	Function *string `json:"function,omitempty"`
}

// Event matches panoramic.event.v1.schema.json.
type Event struct {
	SchemaVersion   string         `json:"schema_version"`
	ObservationID   string         `json:"observation_id"`
	ObservedAt      string         `json:"observed_at"`
	JourneyID       string         `json:"journey_id"`
	RunID           string         `json:"run_id"`
	CorrelationID   *string        `json:"correlation_id,omitempty"`
	ParentRunID     *string        `json:"parent_run_id,omitempty"`
	BaselineRunID   *string        `json:"baseline_run_id,omitempty"`
	WorkflowID      string         `json:"workflow_id"`
	FlowID          string         `json:"flow_id"`
	SurfaceFlowID   *string        `json:"surface_flow_id,omitempty"`
	Cohort          string         `json:"cohort"`
	FixtureKey      *string        `json:"fixture_key,omitempty"`
	IntentID        *string        `json:"intent_id,omitempty"`
	NarrativeRef    *string        `json:"narrative_ref,omitempty"`
	ActorKind       *string        `json:"actor_kind,omitempty"`
	Trigger         *string        `json:"trigger,omitempty"`
	CheckpointID    string         `json:"checkpoint_id"`
	Stage           *string        `json:"stage,omitempty"`
	Component       *string        `json:"component,omitempty"`
	Surface         *string        `json:"surface,omitempty"`
	Attempt         int            `json:"attempt,omitempty"`
	CausalSeq       *int           `json:"causal_seq,omitempty"`
	Outcome         string         `json:"outcome"`
	ErrorCode       *string        `json:"error_code,omitempty"`
	Boundary        *Boundary      `json:"boundary,omitempty"`
	Interrupt       *Interrupt     `json:"interrupt,omitempty"`
	Exception       *Exception     `json:"exception,omitempty"`
	Gate            *Gate          `json:"gate,omitempty"`
	Timing          *Timing        `json:"timing,omitempty"`
	Service         Service        `json:"service"`
	OTel            *OTelBridge    `json:"otel,omitempty"`
	CodeLocation    *CodeLocation  `json:"code_location,omitempty"`
	WorkflowContext map[string]any `json:"workflow_context,omitempty"`
	Extensions      map[string]any `json:"extensions,omitempty"`
}

// Normalize fills schema defaults (SchemaVersion, ObservationID, ObservedAt, Attempt).
func (e *Event) Normalize(now time.Time) {
	if e.SchemaVersion == "" {
		e.SchemaVersion = SchemaVersionV1
	}
	if e.ObservationID == "" {
		e.ObservationID = NewUUIDv7(now)
	}
	if e.ObservedAt == "" {
		e.ObservedAt = now.UTC().Format(time.RFC3339Nano)
	}
	if e.Attempt <= 0 {
		e.Attempt = 1
	}
}

// Validate enforces panoramic.event.v1 invariants before emission.
func (e Event) Validate() error {
	var errs []string
	if e.SchemaVersion != SchemaVersionV1 {
		errs = append(errs, fmt.Sprintf("schema_version must be %q", SchemaVersionV1))
	}
	for name, val := range map[string]string{
		"observation_id": e.ObservationID,
		"observed_at":    e.ObservedAt,
		"journey_id":     e.JourneyID,
		"run_id":         e.RunID,
		"workflow_id":    e.WorkflowID,
		"flow_id":        e.FlowID,
		"checkpoint_id":  e.CheckpointID,
		"outcome":        e.Outcome,
		"service.name":   e.Service.Name,
	} {
		if strings.TrimSpace(val) == "" {
			errs = append(errs, name+" is required")
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, e.ObservedAt); err != nil && e.ObservedAt != "" {
		errs = append(errs, "observed_at must be RFC3339 date-time")
	}
	switch e.Cohort {
	case semconv.PanoramicCohortOperational, semconv.PanoramicCohortControl:
	default:
		errs = append(errs, "cohort must be operational or control")
	}
	if e.Boundary != nil {
		switch e.Boundary.Role {
		case semconv.PanoramicBoundaryRoleIngress,
			semconv.PanoramicBoundaryRoleEgress,
			semconv.PanoramicBoundaryRoleHandoff,
			semconv.PanoramicBoundaryRoleGate,
			semconv.PanoramicBoundaryRoleCheckpoint,
			semconv.PanoramicBoundaryRoleInterrupt,
			semconv.PanoramicBoundaryRoleError:
		default:
			errs = append(errs, "boundary.role is invalid")
		}
	}
	if e.Interrupt != nil {
		switch e.Interrupt.Kind {
		case semconv.PanoramicInterruptKindSignal,
			semconv.PanoramicInterruptKindTimeout,
			semconv.PanoramicInterruptKindBackpressure,
			semconv.PanoramicInterruptKindHumanCancel,
			semconv.PanoramicInterruptKindGateHold:
		default:
			errs = append(errs, "interrupt.kind is invalid")
		}
	}
	if e.Exception != nil && strings.TrimSpace(e.Exception.Type) == "" {
		errs = append(errs, "exception.type is required when exception is present")
	}
	if e.Gate != nil {
		if strings.TrimSpace(e.Gate.GateID) == "" {
			errs = append(errs, "gate.gate_id is required when gate is present")
		}
		switch e.Gate.Disposition {
		case semconv.PanoramicGateDispositionContinued,
			semconv.PanoramicGateDispositionHeld,
			semconv.PanoramicGateDispositionDeferred,
			semconv.PanoramicGateDispositionRejected,
			semconv.PanoramicGateDispositionFailed:
		default:
			errs = append(errs, "gate.disposition is invalid")
		}
	}
	if e.Timing != nil {
		for field, v := range map[string]*float64{
			"timing.duration_ms":            e.Timing.DurationMs,
			"timing.queue_wait_ms":          e.Timing.QueueWaitMs,
			"timing.time_since_previous_ms": e.Timing.TimeSincePreviousMs,
			"timing.handoff_latency_ms":     e.Timing.HandoffLatencyMs,
		} {
			if v != nil && *v < 0 {
				errs = append(errs, field+" must be non-negative")
			}
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// MetricLabels returns only low-cardinality attributes marked safe in semconv.MetricSafeAttributes.
// High-cardinality identity attributes (journey_id, run_id, correlation_id) are never included.
func (e Event) MetricLabels() map[string]string {
	candidates := map[string]string{
		semconv.PanoramicWorkflowID:   e.WorkflowID,
		semconv.PanoramicFlowID:       e.FlowID,
		semconv.PanoramicCohort:       e.Cohort,
		semconv.PanoramicCheckpointID: e.CheckpointID,
		semconv.PanoramicOutcome:      e.Outcome,
	}
	if e.Stage != nil && *e.Stage != "" {
		candidates[semconv.PanoramicStage] = *e.Stage
	}
	if e.Component != nil && *e.Component != "" {
		candidates[semconv.PanoramicComponent] = *e.Component
	}
	if e.Surface != nil && *e.Surface != "" {
		candidates[semconv.PanoramicSurface] = *e.Surface
	}
	if e.Boundary != nil && e.Boundary.Role != "" {
		candidates[semconv.PanoramicBoundaryRole] = e.Boundary.Role
	}
	if e.Gate != nil {
		if e.Gate.GateID != "" {
			candidates[semconv.PanoramicGateID] = e.Gate.GateID
		}
		if e.Gate.Disposition != "" {
			candidates[semconv.PanoramicGateDisposition] = e.Gate.Disposition
		}
	}

	out := make(map[string]string, len(candidates))
	for k, v := range candidates {
		if semconv.MetricSafeAttributes[k] && v != "" {
			out[k] = v
		}
	}
	return out
}

// NewUUIDv7 generates an RFC 9562 UUIDv7 string using the provided timestamp.
func NewUUIDv7(now time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	ms := uint64(now.UTC().UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		binary.BigEndian.Uint32(b[0:4]),
		binary.BigEndian.Uint16(b[4:6]),
		binary.BigEndian.Uint16(b[6:8]),
		binary.BigEndian.Uint16(b[8:10]),
		b[10:16],
	)
}

// StrPtr returns a pointer to s when non-empty, or nil otherwise.
func StrPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
