package logproject_test

import (
	"strings"
	"testing"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/logproject"
)

func TestProjectRailsExtractsPairsGatesAndCodeLocation(t *testing.T) {
	sample := `Started GET "/schedules?printable=true" for 127.0.0.1 at 2026-11-19 03:16:07 +0000
  Processing by SchedulesController#index as 
  Feature Load (0.3ms)  SELECT "features".* FROM "features" WHERE "features"."name" = 'image_logo' LIMIT 1
Completed 500 Internal Server Error in 13ms

ActionView::Template::Error (nil.compact!):
    1: - rooms = @schedules
  app/views/schedules/printable.html.haml:1:in ` + "`_app_views_schedules_printable'" + `
`
	evs, err := logproject.Project(strings.NewReader(sample), logproject.Options{
		Profile:     "rails",
		ServiceName: "ccs",
		WorkflowMap: map[string]string{"SchedulesController": "schedule-publication"},
	})
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}
	if len(evs) != 3 {
		t.Fatalf("expected 3 events (ingress + feature gate + error), got %d", len(evs))
	}
	if evs[0].WorkflowID != "schedule-publication" || evs[0].Boundary == nil || evs[0].Boundary.Role != "ingress" {
		t.Fatalf("unexpected ingress: %+v", evs[0])
	}
	if evs[1].WorkflowID != "feature-flag-switch" || evs[1].Gate == nil || evs[1].Gate.GateID != "feature/image-logo" {
		t.Fatalf("unexpected gate: %+v", evs[1])
	}
	if evs[2].Boundary == nil || evs[2].Boundary.Role != "error" || evs[2].CodeLocation == nil {
		t.Fatalf("expected error with CodeLocation, got %+v", evs[2])
	}
	if evs[2].CodeLocation.Filepath != "app/views/schedules/printable.html.haml" || evs[2].CodeLocation.Lineno == nil || *evs[2].CodeLocation.Lineno != 1 {
		t.Fatalf("unexpected code_location: %+v", evs[2].CodeLocation)
	}
	if evs[2].Exception == nil || evs[2].Exception.Type != "ActionView::Template::Error" {
		t.Fatalf("unexpected exception: %+v", evs[2].Exception)
	}
}

func TestProjectCLFExtractsHTTPPairs(t *testing.T) {
	sample := `127.0.0.1 - - [19/Nov/2026:03:16:07 +0000] "GET /sessions/42 HTTP/1.1" 200 1024
127.0.0.1 - - [19/Nov/2026:03:16:08 +0000] "POST /submissions HTTP/1.1" 500 512
`
	evs, err := logproject.Project(strings.NewReader(sample), logproject.Options{
		Profile:     "clf",
		ServiceName: "edge",
	})
	if err != nil {
		t.Fatalf("Project CLF failed: %v", err)
	}
	if len(evs) != 4 {
		t.Fatalf("expected 4 events, got %d", len(evs))
	}
	if evs[0].Boundary.URI == nil || *evs[0].Boundary.URI != "GET /sessions/:id" {
		t.Fatalf("expected normalized path URI, got %+v", evs[0].Boundary)
	}
	if evs[3].Boundary.Role != "error" || evs[3].ErrorCode == nil || *evs[3].ErrorCode != "500" {
		t.Fatalf("expected 500 error egress, got %+v", evs[3])
	}
}
