package sweeper

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic"
)

// OpenPair represents an unclosed ingress boundary pair whose TTL can expire.
type OpenPair struct {
	PairID          string
	JourneyID       string
	RunID           string
	WorkflowID      string
	FlowID          string
	Cohort          string
	ServiceName     string
	FirstObservedAt time.Time
}

// FindExpired inspects open pairs and emits schema-valid timeout interrupt events
// for any pair whose elapsed time meets or exceeds ttl.
func FindExpired(pairs []OpenPair, now time.Time, ttl time.Duration) []panoramic.Event {
	var expired []panoramic.Event
	nowUTC := now.UTC()
	for _, p := range pairs {
		age := nowUTC.Sub(p.FirstObservedAt)
		if age < ttl {
			continue
		}
		durMs := float64(age.Microseconds()) / 1000.0
		if durMs < 0 {
			durMs = 0
		}
		pairID := p.PairID
		reason := fmt.Sprintf("dead_man_ttl_exceeded (%s)", ttl)
		surface := "sweeper"
		actor := "sweeper"
		trigger := "timer"
		component := "dead_man_sweeper"
		uri := panoramic.StrPtr("sweeper://dead-man")
		runID := p.RunID
		if runID == "" {
			runID = "sweep-" + p.PairID
		}
		ev := panoramic.Event{
			SchemaVersion: panoramic.SchemaVersionV1,
			ObservationID: panoramic.NewUUIDv7(nowUTC),
			ObservedAt:    nowUTC.Format(time.RFC3339Nano),
			JourneyID:     p.JourneyID,
			RunID:         runID,
			WorkflowID:    p.WorkflowID,
			FlowID:        p.FlowID,
			Cohort:        p.Cohort,
			CheckpointID:  "boundary.dead_man_timeout",
			Component:     &component,
			Surface:       &surface,
			Trigger:       &trigger,
			ActorKind:     &actor,
			Attempt:       1,
			Outcome:       "failed",
			Boundary: &panoramic.Boundary{
				PairID: &pairID,
				Role:   "interrupt",
				URI:    uri,
			},
			Interrupt: &panoramic.Interrupt{
				Kind:   "timeout",
				Reason: &reason,
			},
			Timing: &panoramic.Timing{
				DurationMs: &durMs,
			},
			Service: panoramic.Service{
				Name: p.ServiceName,
			},
		}
		ev.Normalize(nowUTC)
		expired = append(expired, ev)
	}
	return expired
}

// SweepReader scans a panoramic.event.v1 JSONL stream for ingress pairs lacking a
// matching egress, error, or interrupt closure and emits timeout interrupts past ttl.
func SweepReader(r io.Reader, now time.Time, ttl time.Duration) ([]panoramic.Event, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	openByPair := make(map[string]OpenPair)
	closedPairs := make(map[string]bool)
	var order []string

	lineNo := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lineNo++
		var ev panoramic.Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if ev.Boundary == nil || ev.Boundary.PairID == nil || *ev.Boundary.PairID == "" {
			continue
		}
		pid := *ev.Boundary.PairID
		switch ev.Boundary.Role {
		case "egress", "error", "interrupt":
			closedPairs[pid] = true
			delete(openByPair, pid)
		case "ingress":
			if closedPairs[pid] {
				continue
			}
			ts, err := time.Parse(time.RFC3339Nano, ev.ObservedAt)
			if err != nil {
				return nil, fmt.Errorf("line %d: bad observed_at: %w", lineNo, err)
			}
			if _, exists := openByPair[pid]; !exists {
				order = append(order, pid)
				openByPair[pid] = OpenPair{
					PairID:          pid,
					JourneyID:       ev.JourneyID,
					RunID:           ev.RunID,
					WorkflowID:      ev.WorkflowID,
					FlowID:          ev.FlowID,
					Cohort:          ev.Cohort,
					ServiceName:     ev.Service.Name,
					FirstObservedAt: ts,
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	var pairs []OpenPair
	for _, pid := range order {
		if p, ok := openByPair[pid]; ok {
			pairs = append(pairs, p)
		}
	}
	return FindExpired(pairs, now, ttl), nil
}

// QueryPGOpenPairs reads unclosed pairs from panoramic.v_open_pairs via psql.
func QueryPGOpenPairs(dbConn string) ([]OpenPair, error) {
	query := "SELECT boundary_pair_id, journey_id, COALESCE(run_id, ''), COALESCE(workflow_id, 'unknown'), COALESCE(flow_id, 'unknown.v1'), COALESCE(cohort, 'operational'), COALESCE(service_name, 'sweeper'), to_char(first_observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"') FROM panoramic.v_open_pairs ORDER BY first_observed_at;"
	cmd := exec.Command("psql", "-At", "-F", "\t", "-v", "ON_ERROR_STOP=1", dbConn, "-c", query)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("psql v_open_pairs failed: %w (%s)", err, strings.TrimSpace(errBuf.String()))
	}

	var pairs []OpenPair
	scanner := bufio.NewScanner(&outBuf)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 8 {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, cols[7])
		if err != nil {
			return nil, fmt.Errorf("parse first_observed_at %q: %w", cols[7], err)
		}
		pairs = append(pairs, OpenPair{
			PairID:          cols[0],
			JourneyID:       cols[1],
			RunID:           cols[2],
			WorkflowID:      cols[3],
			FlowID:          cols[4],
			Cohort:          cols[5],
			ServiceName:     cols[6],
			FirstObservedAt: ts,
		})
	}
	return pairs, scanner.Err()
}
