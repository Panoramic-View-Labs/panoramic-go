package panoramic

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Panoramic-View-Labs/panoramic-go/semconv"
)

// Sink consumes validated panoramic.event.v1 records.
type Sink interface {
	Emit(ctx context.Context, e Event) error
}

// NopSink drops events without error.
type NopSink struct{}

func (NopSink) Emit(context.Context, Event) error { return nil }

// WriterSink serializes events as compact JSON lines to an io.Writer.
type WriterSink struct {
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time
}

// NewWriterSink creates a thread-safe JSONL sink targeting w.
func NewWriterSink(w io.Writer) *WriterSink {
	return &WriterSink{w: w, now: time.Now}
}

// FileSink appends JSONL events to a filesystem path, creating parent directories on demand.
type FileSink struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
}

// NewFileSink creates an append-only JSONL sink for path.
func NewFileSink(path string) *FileSink {
	return &FileSink{path: path, now: time.Now}
}

// SinkFromEnv returns a FileSink targeting PANORAMIC_SINK or ZDOTS_APP_LOG, or NopSink if unset.
func SinkFromEnv(lookup func(string) string) Sink {
	if lookup == nil {
		lookup = os.Getenv
	}
	for _, key := range []string{"PANORAMIC_SINK", "ZDOTS_APP_LOG"} {
		if path := lookup(key); path != "" {
			return NewFileSink(path)
		}
	}
	return NopSink{}
}

func (s *WriterSink) Emit(ctx context.Context, e Event) error {
	if c, ok := FromContext(ctx); ok {
		c.ApplyToEvent(&e)
	}
	e.Normalize(s.now())
	if err := e.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.w.Write(payload)
	return err
}

func (s *FileSink) Emit(ctx context.Context, e Event) error {
	if c, ok := FromContext(ctx); ok {
		c.ApplyToEvent(&e)
	}
	e.Normalize(s.now())
	if err := e.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(payload)
	return err
}

// SlogHandler wraps an slog.Handler and attaches panoramic.* attributes found in ctx.
type SlogHandler struct {
	inner slog.Handler
}

// NewSlogHandler wraps inner with automatic Panoramic context injection.
func NewSlogHandler(inner slog.Handler) *SlogHandler {
	return &SlogHandler{inner: inner}
}

func (h *SlogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *SlogHandler) Handle(ctx context.Context, rec slog.Record) error {
	if c, ok := FromContext(ctx); ok {
		if c.JourneyID != "" {
			rec.AddAttrs(slog.String(semconv.PanoramicJourneyID, c.JourneyID))
		}
		if c.RunID != "" {
			rec.AddAttrs(slog.String(semconv.PanoramicRunID, c.RunID))
		}
		if c.CorrelationID != "" {
			rec.AddAttrs(slog.String(semconv.PanoramicCorrelationID, c.CorrelationID))
		}
		if c.WorkflowID != "" {
			rec.AddAttrs(slog.String(semconv.PanoramicWorkflowID, c.WorkflowID))
		}
		if c.FlowID != "" {
			rec.AddAttrs(slog.String(semconv.PanoramicFlowID, c.FlowID))
		}
		if c.Cohort != "" {
			rec.AddAttrs(slog.String(semconv.PanoramicCohort, c.Cohort))
		}
	}
	return h.inner.Handle(ctx, rec)
}

func (h *SlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &SlogHandler{inner: h.inner.WithAttrs(attrs)}
}

func (h *SlogHandler) WithGroup(name string) slog.Handler {
	return &SlogHandler{inner: h.inner.WithGroup(name)}
}
