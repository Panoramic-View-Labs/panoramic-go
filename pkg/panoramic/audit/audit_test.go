package audit_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/audit"
)

func TestAuditDetectsLegacyRailsHazardsAndCommentedSpecs(t *testing.T) {
	root := t.TempDir()

	files := map[string]string{
		"app/views/schedules/printable.html.haml": "- rooms = @schedules.values.flatten!.compact!.uniq!\n",
		"app/views/submissions/index.html.haml":     "- if user_signed_in? && current_user.admin?\n  %p= current_user.email\n%p= current_user.id\n",
		"app/views/shared/_auth.html.haml":          "- if user_signed_in?\n  %p= current_user.email\n",
		"app/models/feature.rb":                     "class Feature\n  before_save :format_name\n  def format_name\n    Feature.format_name(name) if name.present?\n  end\nend\n",
		"app/controllers/submissions_controller.rb": "class SubmissionsController\n  def accept\n    require 'ruby-debug'; debugger\n  end\n  def reject\n    raise TODO\n  end\nend\n",
		"features/submissions.feature":              "Feature: CFP\n  # Scenario: Disabled legacy test\n",
		"spec/models/sesja_spec.rb":                 "describe Sesja do\n  it \"works\" do\n  end\nend\n",
	}

	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := audit.Run(audit.Options{RootDir: root, Preflight: false})
	if err != nil {
		t.Fatalf("audit.Run failed: %v", err)
	}

	gotRules := map[string]int{}
	for _, f := range rep.Findings {
		gotRules[f.Rule]++
		if f.Path == "app/views/shared/_auth.html.haml" {
			t.Fatalf("false positive on properly guarded view: %+v", f)
		}
	}

	want := map[string]int{
		"chained_bang_mutator":          1,
		"partial_auth_guard":            1,
		"noop_callback_transform":       1,
		"leftover_debugger_or_todo":     2,
		"commented_test_suite_illusion": 1,
	}
	for rule, wantCount := range want {
		if gotRules[rule] != wantCount {
			t.Fatalf("rule %s count=%d, want %d; findings=%+v", rule, gotRules[rule], wantCount, rep.Findings)
		}
	}
	if rep.TestHealth.ActiveCases != 1 || rep.TestHealth.CommentedCases != 1 {
		t.Fatalf("unexpected test health: %+v", rep.TestHealth)
	}
}
