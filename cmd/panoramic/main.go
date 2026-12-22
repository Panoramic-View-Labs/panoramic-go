package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Panoramic-View-Labs/panoramic-go/pkg/panoramic"
	"github.com/Panoramic-View-Labs/panoramic-go/pkg/panoramic/verify"
	"github.com/Panoramic-View-Labs/panoramic-go/semconv"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "emit":
		if err := runEmit(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "verify":
		if err := runVerify(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "env":
		runEnv(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "panoramic: unknown subcommand %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage: panoramic <command> [options]

Commands:
  emit     Validate and emit a panoramic.event.v1 record (flags or JSON stdin)
  verify   Verify Z3 SMT proofs, D2 diagrams, or catalog source-line anchors
  env      Print active Panoramic carrier context from environment variables`)
}

func runEmit(args []string) error {
	fs := flag.NewFlagSet("emit", flag.ContinueOnError)
	journey := fs.String("journey", "", "panoramic.journey.id")
	runID := fs.String("run", "", "panoramic.run.id")
	corrID := fs.String("correlation", "", "panoramic.correlation.id")
	workflow := fs.String("workflow", "", "panoramic.workflow.id")
	flow := fs.String("flow", "", "panoramic.flow.id")
	cohort := fs.String("cohort", semconv.PanoramicCohortOperational, "operational|control")
	checkpoint := fs.String("checkpoint", "", "panoramic.checkpoint.id")
	outcome := fs.String("outcome", "ok", "panoramic.outcome")
	service := fs.String("service", "", "service.name")
	sinkPath := fs.String("sink", "", "JSONL file path (defaults to PANORAMIC_SINK / ZDOTS_APP_LOG / stdout)")
	fromStdin := fs.Bool("stdin", false, "Read panoramic.event.v1 JSON from stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var ev panoramic.Event
	if *fromStdin {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
	}

	if *journey != "" {
		ev.JourneyID = *journey
	}
	if *runID != "" {
		ev.RunID = *runID
	}
	if *corrID != "" {
		ev.CorrelationID = panoramic.StrPtr(*corrID)
	}
	if *workflow != "" {
		ev.WorkflowID = *workflow
	}
	if *flow != "" {
		ev.FlowID = *flow
	}
	if *cohort != "" && ev.Cohort == "" {
		ev.Cohort = *cohort
	}
	if *checkpoint != "" {
		ev.CheckpointID = *checkpoint
	}
	if *outcome != "" && ev.Outcome == "" {
		ev.Outcome = *outcome
	}
	if *service != "" {
		ev.Service.Name = *service
	}

	ctx := panoramic.WithCarrier(context.Background(), panoramic.CarrierFromEnv(os.Getenv))
	var sink panoramic.Sink
	switch {
	case *sinkPath != "":
		sink = panoramic.NewFileSink(*sinkPath)
	case os.Getenv("PANORAMIC_SINK") != "" || os.Getenv("ZDOTS_APP_LOG") != "":
		sink = panoramic.SinkFromEnv(os.Getenv)
	default:
		sink = panoramic.NewWriterSink(os.Stdout)
	}
	return sink.Emit(ctx, ev)
}

func runVerify(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: panoramic verify <z3|diagrams|catalog> [options]")
	}
	switch args[0] {
	case "z3":
		fs := flag.NewFlagSet("verify z3", flag.ContinueOnError)
		root := fs.String("root", ".", "repository root")
		dir := fs.String("dir", "", "proofs directory (default <root>/docs/proofs)")
		out := fs.String("out", "", "optional proof_certificate.json output path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		proofDir := *dir
		if proofDir == "" {
			proofDir = filepath.Join(*root, "docs", "proofs")
		}
		cert, err := verify.VerifyZ3(verify.Z3Options{RootDir: *root, ProofDir: proofDir})
		if err != nil {
			return err
		}
		encoded, err := json.MarshalIndent(cert, "", "  ")
		if err != nil {
			return err
		}
		encoded = append(encoded, '\n')
		if *out != "" {
			if err := os.WriteFile(*out, encoded, 0o644); err != nil {
				return err
			}
		} else {
			_, _ = os.Stdout.Write(encoded)
		}
		if cert.Status != "PROVED" {
			return fmt.Errorf("z3 verification failed: %d/%d proved", cert.ProvedCount, cert.TotalCount)
		}
		return nil

	case "diagrams":
		fs := flag.NewFlagSet("verify diagrams", flag.ContinueOnError)
		dir := fs.String("dir", "docs/diagrams", "D2 source directory")
		outDir := fs.String("out", "", "SVG output directory (default <dir>/svg)")
		check := fs.Bool("check", false, "fail on SVG drift instead of writing")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		rep, err := verify.VerifyDiagrams(*dir, *outDir, *check)
		if err != nil {
			return err
		}
		fmt.Printf("diagrams: checked=%d built=%d stale=%d\n", rep.Checked, len(rep.Built), len(rep.Stale))
		return nil

	case "catalog":
		fs := flag.NewFlagSet("verify catalog", flag.ContinueOnError)
		file := fs.String("file", "panoramic/catalog.json", "catalog JSON file")
		root := fs.String("root", ".", "repository root for source anchors")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		n, err := verify.VerifyCatalog(*file, *root)
		if err != nil {
			return err
		}
		fmt.Printf("catalog: verified %d source anchor(s)\n", n)
		return nil

	default:
		return fmt.Errorf("unknown verify target %q (expected z3, diagrams, or catalog)", args[0])
	}
}

func runEnv(args []string) {
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emit JSON")
	_ = fs.Parse(args)
	c := panoramic.CarrierFromEnv(os.Getenv)
	if *asJSON {
		enc, _ := json.MarshalIndent(c, "", "  ")
		fmt.Println(string(enc))
		return
	}
	for _, line := range c.Environ() {
		parts := strings.SplitN(line, "=", 2)
		fmt.Printf("export %s=%q\n", parts[0], parts[1])
	}
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "panoramic: %v\n", err)
	os.Exit(1)
}
