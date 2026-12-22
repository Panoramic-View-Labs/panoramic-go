package gates_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Panoramic-View-Labs/panoramic-go/pkg/panoramic/gates"
)

func TestStampFromGitCommitAndSchemaValidation(t *testing.T) {
	repo := filepath.Join("..", "..", "..")
	stamp, err := gates.StampFromGitCommit(repo, "HEAD", "PVL-008", "commit_signed", "maintainer")
	if err != nil {
		t.Fatalf("StampFromGitCommit failed: %v", err)
	}
	line, err := gates.MarshalLine(stamp)
	if err != nil {
		t.Fatalf("MarshalLine failed: %v", err)
	}

	schemaPath := filepath.Join("..", "..", "..", "..", "spec", "schemas", "panoramic.gate.v1.schema.json")
	specDir := filepath.Join("..", "..", "..", "..", "spec")
	if _, statErr := os.Stat(schemaPath); statErr == nil {
		if uvPath, lookErr := exec.LookPath("uv"); lookErr == nil {
			cmd := exec.Command(uvPath, "run", "--project", specDir, "--quiet", "python", "-c",
				"import json,sys,jsonschema; s=json.load(open(sys.argv[1])); jsonschema.Draft202012Validator(s, format_checker=jsonschema.FormatChecker()).validate(json.loads(sys.stdin.read()))",
				schemaPath)
			cmd.Stdin = bytes.NewReader(line)
			if out, valErr := cmd.CombinedOutput(); valErr != nil {
				t.Fatalf("gate schema validation failed: %v: %s", valErr, out)
			}
		}
	}
}
