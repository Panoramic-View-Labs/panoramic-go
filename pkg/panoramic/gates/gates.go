package gates

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const GateSchemaVersionV1 = "panoramic.gate.v1"

// Stamp matches spec/schemas/panoramic.gate.v1.schema.json.
type Stamp struct {
	SchemaVersion string   `json:"schema_version"`
	WorkItemID    string   `json:"work_item_id"`
	GateID        string   `json:"gate_id"`
	OwnerRole     string   `json:"owner_role"`
	StampedAt     string   `json:"stamped_at"`
	SourceKind    string   `json:"source_kind"`
	SourceRef     string   `json:"source_ref"`
	RunID         *string  `json:"run_id,omitempty"`
	SpanKind      string   `json:"span_kind,omitempty"`
	DurationMs    *float64 `json:"duration_ms,omitempty"`
	WaitMs        *float64 `json:"wait_ms,omitempty"`
}

var validSourceKinds = map[string]bool{
	"git_commit":     true,
	"pull_request":   true,
	"ci_run":         true,
	"backlog_ticket": true,
	"panoramic_run":  true,
	"tool_log":       true,
	"clock":          true,
}

var validSpanKinds = map[string]bool{
	"gate_work":  true,
	"nested_run": true,
	"grey_wait":  true,
}

// Validate checks panoramic.gate.v1 invariants.
func (s Stamp) Validate() error {
	var errs []string
	if s.SchemaVersion != GateSchemaVersionV1 {
		errs = append(errs, fmt.Sprintf("schema_version must be %q", GateSchemaVersionV1))
	}
	for k, v := range map[string]string{
		"work_item_id": s.WorkItemID,
		"gate_id":      s.GateID,
		"owner_role":   s.OwnerRole,
		"stamped_at":   s.StampedAt,
		"source_ref":   s.SourceRef,
	} {
		if strings.TrimSpace(v) == "" {
			errs = append(errs, k+" is required")
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, s.StampedAt); err != nil && s.StampedAt != "" {
		errs = append(errs, "stamped_at must be RFC3339 date-time")
	}
	if !validSourceKinds[s.SourceKind] {
		errs = append(errs, "source_kind is invalid")
	}
	if s.SpanKind != "" && !validSpanKinds[s.SpanKind] {
		errs = append(errs, "span_kind is invalid")
	}
	if s.DurationMs != nil && *s.DurationMs < 0 {
		errs = append(errs, "duration_ms must be non-negative")
	}
	if s.WaitMs != nil && *s.WaitMs < 0 {
		errs = append(errs, "wait_ms must be non-negative")
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// StampFromGitCommit derives a gate stamp directly from a real git commit's committer timestamp.
func StampFromGitCommit(repoDir, rev, workItemID, gateID, ownerRole string) (Stamp, error) {
	if rev == "" {
		rev = "HEAD"
	}
	out, err := exec.Command("git", "-C", repoDir, "show", "-s", "--format=%H%n%cI", rev).Output()
	if err != nil {
		return Stamp{}, fmt.Errorf("git show %s: %w", rev, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		return Stamp{}, fmt.Errorf("unexpected git show output: %q", string(out))
	}
	s := Stamp{
		SchemaVersion: GateSchemaVersionV1,
		WorkItemID:    workItemID,
		GateID:        gateID,
		OwnerRole:     ownerRole,
		StampedAt:     strings.TrimSpace(lines[1]),
		SourceKind:    "git_commit",
		SourceRef:     strings.TrimSpace(lines[0]),
		SpanKind:      "gate_work",
	}
	return s, s.Validate()
}

// MarshalLine validates and serializes s as a single JSON line.
func MarshalLine(s Stamp) ([]byte, error) {
	if s.SchemaVersion == "" {
		s.SchemaVersion = GateSchemaVersionV1
	}
	if s.SpanKind == "" {
		s.SpanKind = "gate_work"
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(s)
}
