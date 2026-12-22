package panoramic

import (
	"context"
	"net/http"
	"os"
	"strings"
)

const (
	EnvJourneyID     = "PANORAMIC_JOURNEY_ID"
	EnvRunID         = "PANORAMIC_RUN_ID"
	EnvCorrelationID = "PANORAMIC_CORRELATION_ID"
	EnvWorkflowID    = "PANORAMIC_WORKFLOW_ID"
	EnvFlowID        = "PANORAMIC_FLOW_ID"
	EnvCohort        = "PANORAMIC_COHORT"
	EnvTraceparent   = "TRACEPARENT"

	HeaderJourneyID     = "X-Panoramic-Journey-ID"
	HeaderRunID         = "X-Panoramic-Run-ID"
	HeaderCorrelationID = "X-Panoramic-Correlation-ID"
	HeaderWorkflowID    = "X-Panoramic-Workflow-ID"
	HeaderFlowID        = "X-Panoramic-Flow-ID"
	HeaderCohort        = "X-Panoramic-Cohort"
	HeaderTraceparent   = "traceparent"
)

// Carrier holds Panoramic correlation identities propagated across contexts, HTTP, and subprocesses.
type Carrier struct {
	JourneyID     string
	RunID         string
	CorrelationID string
	WorkflowID    string
	FlowID        string
	Cohort        string
	Traceparent   string
}

type carrierContextKey struct{}

// WithCarrier attaches a Carrier to ctx.
func WithCarrier(ctx context.Context, c Carrier) context.Context {
	return context.WithValue(ctx, carrierContextKey{}, c)
}

// FromContext retrieves the Carrier from ctx, returning zero Carrier and false if absent.
func FromContext(ctx context.Context) (Carrier, bool) {
	if ctx == nil {
		return Carrier{}, false
	}
	c, ok := ctx.Value(carrierContextKey{}).(Carrier)
	return c, ok
}

// ApplyToEvent populates missing identity/workflow fields on e from c.
func (c Carrier) ApplyToEvent(e *Event) {
	if e.JourneyID == "" {
		e.JourneyID = c.JourneyID
	}
	if e.RunID == "" {
		e.RunID = c.RunID
	}
	if e.CorrelationID == nil && c.CorrelationID != "" {
		e.CorrelationID = StrPtr(c.CorrelationID)
	}
	if e.WorkflowID == "" {
		e.WorkflowID = c.WorkflowID
	}
	if e.FlowID == "" {
		e.FlowID = c.FlowID
	}
	if e.Cohort == "" {
		e.Cohort = c.Cohort
	}
	if c.Traceparent != "" {
		if e.OTel == nil {
			e.OTel = &OTelBridge{}
		}
		if e.OTel.Traceparent == nil {
			e.OTel.Traceparent = StrPtr(c.Traceparent)
		}
	}
}

// Environ returns KEY=VALUE entries for non-empty Carrier fields for child subprocesses.
func (c Carrier) Environ() []string {
	pairs := [][2]string{
		{EnvJourneyID, c.JourneyID},
		{EnvRunID, c.RunID},
		{EnvCorrelationID, c.CorrelationID},
		{EnvWorkflowID, c.WorkflowID},
		{EnvFlowID, c.FlowID},
		{EnvCohort, c.Cohort},
		{EnvTraceparent, c.Traceparent},
	}
	var out []string
	for _, p := range pairs {
		if strings.TrimSpace(p[1]) != "" {
			out = append(out, p[0]+"="+p[1])
		}
	}
	return out
}

// CarrierFromEnv reads Panoramic identity fields using lookup (defaults to os.Getenv).
func CarrierFromEnv(lookup func(string) string) Carrier {
	if lookup == nil {
		lookup = os.Getenv
	}
	tp := strings.TrimSpace(lookup(EnvTraceparent))
	if tp == "" {
		tp = strings.TrimSpace(lookup("traceparent"))
	}
	return Carrier{
		JourneyID:     strings.TrimSpace(lookup(EnvJourneyID)),
		RunID:         strings.TrimSpace(lookup(EnvRunID)),
		CorrelationID: strings.TrimSpace(lookup(EnvCorrelationID)),
		WorkflowID:    strings.TrimSpace(lookup(EnvWorkflowID)),
		FlowID:        strings.TrimSpace(lookup(EnvFlowID)),
		Cohort:        strings.TrimSpace(lookup(EnvCohort)),
		Traceparent:   tp,
	}
}

// InjectHTTPHeaders writes non-empty Carrier fields onto h.
func InjectHTTPHeaders(c Carrier, h http.Header) {
	if h == nil {
		return
	}
	setIfPresent(h, HeaderJourneyID, c.JourneyID)
	setIfPresent(h, HeaderRunID, c.RunID)
	setIfPresent(h, HeaderCorrelationID, c.CorrelationID)
	setIfPresent(h, HeaderWorkflowID, c.WorkflowID)
	setIfPresent(h, HeaderFlowID, c.FlowID)
	setIfPresent(h, HeaderCohort, c.Cohort)
	setIfPresent(h, HeaderTraceparent, c.Traceparent)
}

// ExtractHTTPHeaders reads Panoramic Carrier fields from h.
func ExtractHTTPHeaders(h http.Header) Carrier {
	if h == nil {
		return Carrier{}
	}
	return Carrier{
		JourneyID:     strings.TrimSpace(h.Get(HeaderJourneyID)),
		RunID:         strings.TrimSpace(h.Get(HeaderRunID)),
		CorrelationID: strings.TrimSpace(h.Get(HeaderCorrelationID)),
		WorkflowID:    strings.TrimSpace(h.Get(HeaderWorkflowID)),
		FlowID:        strings.TrimSpace(h.Get(HeaderFlowID)),
		Cohort:        strings.TrimSpace(h.Get(HeaderCohort)),
		Traceparent:   strings.TrimSpace(h.Get(HeaderTraceparent)),
	}
}

func setIfPresent(h http.Header, key, val string) {
	if strings.TrimSpace(val) != "" {
		h.Set(key, val)
	}
}
