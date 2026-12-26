package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/audit"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/catalogexport"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/dfgdiff"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/gates"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/logproject"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/otlpproject"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/pgingest"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/sweeper"
	"github.com/panoramicviewlabs/panoramic-go/pkg/panoramic/verify"
	"github.com/panoramicviewlabs/panoramic-go/semconv"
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
	case "gates":
		if err := runGates(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "ingest-pg":
		if err := runIngestPG(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "otel-project":
		if err := runOTelProject(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "log-project":
		if err := runLogProject(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "sweep":
		if err := runSweep(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "catalog-export":
		if err := runCatalogExport(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "diff":
		if err := runDiff(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "audit":
		if err := runAudit(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "verify":
		if err := runVerify(os.Args[2:]); err != nil {
			fatal(err)
		}
	case "env":
		if err := runEnv(os.Args[2:]); err != nil {
			fatal(err)
		}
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
  emit            Validate and emit a panoramic.event.v1 record (flags or JSON stdin)
  gates           Emit Gates and Waits stamps (panoramic.gate.v1) from git/tool evidence
  ingest-pg       Load panoramic.event.v1 / panoramic.gate.v1 (or -otlp) into panoramic-pg
  otel-project    Project OTLP resourceSpans JSON/JSONL carrying panoramic.* to panoramic.event.v1
  log-project     Project Rails or CLF access logs into validated panoramic.event.v1 JSONL
  sweep           Emit dead-man timeout interrupts for open ingress pairs older than -ttl
  catalog-export  Synthesize candidate panoramic.catalog.v1 from Groma C4 + Graphify AST
  diff            Diff static catalog / Groma flows against runtime JSONL DFG
  audit           Scan legacy codebase + runtime pre-flight hazards deterministically
  verify          Verify Z3 SMT proofs, D2/DOT diagrams, or catalog source-line anchors
  env             Print active Panoramic carrier context from environment variables`)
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

func runGates(args []string) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Println("usage: panoramic gates stamp --work-item <id> --gate <id> --owner <role> [--git-rev HEAD]")
		return nil
	}
	if len(args) == 0 || args[0] != "stamp" {
		return fmt.Errorf("usage: panoramic gates stamp --work-item <id> --gate <id> --owner <role> [--git-rev HEAD]")
	}
	fs := flag.NewFlagSet("gates stamp", flag.ContinueOnError)
	repo := fs.String("repo", ".", "git repository path when using --git-rev")
	gitRev := fs.String("git-rev", "", "git revision to stamp from committer timestamp")
	workItem := fs.String("work-item", "", "work_item_id")
	gateID := fs.String("gate", "", "gate_id")
	owner := fs.String("owner", "", "owner_role")
	sourceKind := fs.String("source-kind", "", "source_kind")
	sourceRef := fs.String("source-ref", "", "source_ref")
	stampedAt := fs.String("stamped-at", "", "RFC3339 timestamp")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	var stamp gates.Stamp
	var err error
	if *gitRev != "" {
		stamp, err = gates.StampFromGitCommit(*repo, *gitRev, *workItem, *gateID, *owner)
		if err != nil {
			return err
		}
	} else {
		stamp = gates.Stamp{
			SchemaVersion: gates.GateSchemaVersionV1,
			WorkItemID:    *workItem,
			GateID:        *gateID,
			OwnerRole:     *owner,
			StampedAt:     *stampedAt,
			SourceKind:    *sourceKind,
			SourceRef:     *sourceRef,
			SpanKind:      "gate_work",
		}
	}
	line, err := gates.MarshalLine(stamp)
	if err != nil {
		return err
	}
	fmt.Println(string(line))
	return nil
}

func runIngestPG(args []string) error {
	fs := flag.NewFlagSet("ingest-pg", flag.ContinueOnError)
	file := fs.String("file", "", "JSONL input file (defaults to stdin)")
	db := fs.String("db", "", "PostgreSQL connection string or database name")
	dryRun := fs.Bool("dry-run", false, "Print generated SQL instead of executing via psql")
	otlpMode := fs.Bool("otlp", false, "Project OTLP resourceSpans JSON/JSONL into panoramic.event.v1 before ingesting")
	pairSpans := fs.Bool("pair-spans", true, "Pair completed ingress OTLP spans into matching egress/error/interrupt exit events when -otlp is set")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var r io.Reader = os.Stdin
	if *file != "" {
		f, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	if *otlpMode {
		var buf bytes.Buffer
		opts := otlpproject.Options{
			SynthesizeJourney:  true,
			PairCompletedSpans: *pairSpans,
		}
		if _, err := otlpproject.WriteJSONLWithOptions(r, &buf, time.Now().UTC(), opts); err != nil {
			return err
		}
		r = &buf
	}
	sqlText, count, err := pgingest.BuildSQL(r)
	if err != nil {
		return err
	}
	if count == 0 {
		fmt.Println("ingest-pg: 0 events")
		return nil
	}
	if *dryRun {
		_, err = os.Stdout.WriteString(sqlText)
		return err
	}
	if strings.TrimSpace(*db) == "" {
		return fmt.Errorf("--db is required unless --dry-run is set")
	}
	if err := pgingest.ExecuteSQL(*db, sqlText); err != nil {
		return err
	}
	fmt.Printf("ingest-pg: loaded %d event(s)\n", count)
	return nil
}

func runOTelProject(args []string) error {
	fs := flag.NewFlagSet("otel-project", flag.ContinueOnError)
	file := fs.String("file", "", "OTLP resourceSpans JSON/JSONL input file (defaults to stdin)")
	out := fs.String("out", "", "panoramic.event.v1 JSONL output path (defaults to stdout)")
	pairSpans := fs.Bool("pair-spans", false, "Pair completed ingress spans into ingress + egress/error/interrupt boundary events")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var r io.Reader = os.Stdin
	if *file != "" {
		f, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}

	var w io.Writer = os.Stdout
	if *out != "" {
		if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
			return err
		}
		f, err := os.Create(*out)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}

	_, err := otlpproject.WriteJSONLWithOptions(r, w, time.Now().UTC(), otlpproject.Options{
		SynthesizeJourney:  true,
		PairCompletedSpans: *pairSpans,
	})
	return err
}

func runVerify(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: panoramic verify <z3|diagrams|catalog> [options]")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Println("usage: panoramic verify <z3|diagrams|catalog> [options]")
		return nil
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
		dir := fs.String("dir", "docs/diagrams", "D2/DOT source directory")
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

func runSweep(args []string) error {
	fs := flag.NewFlagSet("sweep", flag.ContinueOnError)
	file := fs.String("file", "", "panoramic.event.v1 JSONL input file")
	db := fs.String("db", "", "PostgreSQL connection string or database name (reads panoramic.v_open_pairs)")
	ttl := fs.Duration("ttl", 15*time.Minute, "dead-man expiration threshold")
	nowStr := fs.String("now", "", "override reference RFC3339 timestamp")
	ingest := fs.Bool("ingest", false, "also ingest timeout interrupt closures directly back into -db")
	if err := fs.Parse(args); err != nil {
		return err
	}
	now := time.Now().UTC()
	if strings.TrimSpace(*nowStr) != "" {
		parsed, err := time.Parse(time.RFC3339Nano, *nowStr)
		if err != nil {
			return fmt.Errorf("invalid -now timestamp: %w", err)
		}
		now = parsed.UTC()
	}

	var expired []panoramic.Event
	switch {
	case *db != "":
		pairs, err := sweeper.QueryPGOpenPairs(*db)
		if err != nil {
			return err
		}
		expired = sweeper.FindExpired(pairs, now, *ttl)
	case *file != "":
		f, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer f.Close()
		expired, err = sweeper.SweepReader(f, now, *ttl)
		if err != nil {
			return err
		}
	default:
		var err error
		expired, err = sweeper.SweepReader(os.Stdin, now, *ttl)
		if err != nil {
			return err
		}
	}

	var buf bytes.Buffer
	for _, ev := range expired {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if *ingest {
		if strings.TrimSpace(*db) == "" {
			return fmt.Errorf("-ingest requires -db")
		}
		if len(expired) > 0 {
			sqlText, count, err := pgingest.BuildSQL(bytes.NewReader(buf.Bytes()))
			if err != nil {
				return err
			}
			if err := pgingest.ExecuteSQL(*db, sqlText); err != nil {
				return err
			}
			fmt.Printf("sweep: closed %d expired pair(s) in %s\n", count, *db)
			return nil
		}
		fmt.Println("sweep: 0 expired pairs")
		return nil
	}
	_, err := os.Stdout.Write(buf.Bytes())
	return err
}

func runCatalogExport(args []string) error {
	fs := flag.NewFlagSet("catalog-export", flag.ContinueOnError)
	root := fs.String("root", ".", "repository root containing groma/ and graphify-out/")
	systemID := fs.String("system", "", "system identifier override")
	repoName := fs.String("repo", "", "source repository identifier")
	out := fs.String("out", "", "catalog.v1 JSON output path (defaults to stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cat, err := catalogexport.ExportCandidateCatalog(catalogexport.Options{
		RootDir:  *root,
		SystemID: *systemID,
		RepoName: *repoName,
	})
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if *out != "" {
		if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(*out, raw, 0o644)
	}
	_, err = os.Stdout.Write(raw)
	return err
}

func runDiff(args []string) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	catalogPath := fs.String("catalog", "", "panoramic.catalog.v1 JSON file")
	eventsPath := fs.String("events", "", "runtime panoramic.event.v1 JSONL file (defaults to stdin)")
	root := fs.String("root", "", "optional repository root containing groma/ flows")
	cohort := fs.String("cohort", "all", "cohort filter (all, operational, or control)")
	compare := fs.String("compare", "", "optional dual-cohort parity comparison (<left>:<right>, e.g. control:operational)")
	asJSON := fs.Bool("json", false, "emit JSON diff report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rep, err := dfgdiff.Compute(dfgdiff.Options{
		CatalogPath:    *catalogPath,
		EventsPath:     *eventsPath,
		RootDir:        *root,
		Cohort:         *cohort,
		CompareCohorts: *compare,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		enc, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(enc))
		return nil
	}
	fmt.Printf("panoramic diff: cohort=%s events=%d matched_nodes=%d dead_branches=%d shadow_paths=%d open_pairs=%d\n",
		rep.CohortFilter, rep.EventsProcessed, len(rep.MatchedNodes), len(rep.DeadBranches), len(rep.ShadowPaths), len(rep.OpenPairs))
	fmt.Printf("  flow_variety:  closed_pairs=%d open_wip=%d roles=%d [%s] trace_links=%d uncataloged_edges=%d\n",
		rep.FlowVariety.ClosedPairs, rep.FlowVariety.OpenWIP, len(rep.FlowVariety.BoundaryRolesObserved),
		strings.Join(rep.FlowVariety.BoundaryRolesObserved, ","), rep.FlowVariety.TraceContextLinked, rep.FlowVariety.UncatalogedEdges)
	if len(rep.DeadBranches) > 0 {
		fmt.Printf("  dead_branches: %s\n", strings.Join(rep.DeadBranches, ", "))
	}
	if len(rep.ShadowPaths) > 0 {
		fmt.Printf("  shadow_paths:  %s\n", strings.Join(rep.ShadowPaths, ", "))
	}
	if len(rep.OpenPairs) > 0 {
		for _, p := range rep.OpenPairs {
			fmt.Printf("  open_pair:     %s (workflow=%s checkpoint=%s)\n", p.PairID, p.WorkflowID, p.Checkpoint)
		}
	}
	if len(rep.FaultHotspots) > 0 {
		for _, h := range rep.FaultHotspots {
			loc := h.Filepath
			if loc != "" && h.Lineno > 0 {
				loc = fmt.Sprintf("%s:%d", loc, h.Lineno)
			}
			fmt.Printf("  fault_hotspot: %s code=%s exc=%s loc=%s (%dx)\n",
				h.WorkflowID, h.ErrorCode, h.ExceptionType, loc, h.Count)
		}
	}
	if rep.CohortComparison != nil {
		fmt.Printf("  compare(%s vs %s): shared=%d only_%s=%d only_%s=%d\n",
			rep.CohortComparison.LeftCohort, rep.CohortComparison.RightCohort,
			len(rep.CohortComparison.SharedNodes),
			rep.CohortComparison.LeftCohort, len(rep.CohortComparison.OnlyInLeft),
			rep.CohortComparison.RightCohort, len(rep.CohortComparison.OnlyInRight))
		if len(rep.CohortComparison.OnlyInRight) > 0 {
			fmt.Printf("  only_%s:      %s\n", rep.CohortComparison.RightCohort, strings.Join(rep.CohortComparison.OnlyInRight, ", "))
		}
	}
	for _, h := range dfgdiff.RemediationHints(rep) {
		fmt.Printf("  fix_hint:      %s\n", h)
	}
	return nil
}

func runAudit(args []string) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	root := fs.String("root", ".", "repository root to audit")
	preflight := fs.Bool("preflight", true, "include Docker Compose port and Colima pre-flight checks")
	asJSON := fs.Bool("json", false, "emit JSON audit report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rep, err := audit.Run(audit.Options{
		RootDir:   *root,
		Preflight: *preflight,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		enc, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(enc))
		return nil
	}
	fmt.Printf("panoramic audit: root=%s findings=%d test_cases(active=%d commented=%d files=%d)\n",
		rep.RootDir, len(rep.Findings), rep.TestHealth.ActiveCases, rep.TestHealth.CommentedCases, rep.TestHealth.Files)
	for _, f := range rep.Findings {
		loc := f.Path
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.Path, f.Line)
		}
		fmt.Printf("  [%s] %s (%s): %s\n", strings.ToUpper(f.Severity), f.Rule, loc, f.Summary)
	}
	return nil
}

func runLogProject(args []string) error {
	fs := flag.NewFlagSet("log-project", flag.ContinueOnError)
	profile := fs.String("profile", "rails", "log parser profile (rails or clf)")
	inPath := fs.String("in", "", "input log file (defaults to stdin)")
	outPath := fs.String("out", "", "panoramic.event.v1 JSONL output path (defaults to stdout)")
	service := fs.String("service", "app", "service.name field")
	namespace := fs.String("namespace", "", "optional service.namespace")
	env := fs.String("env", "", "optional service.environment")
	rev := fs.String("revision", "", "optional service.revision")
	cohort := fs.String("cohort", "control", "cohort (control or operational)")
	journey := fs.String("journey", "log-oracle", "journey_id / run_id for projected batch")
	mapPath := fs.String("map", "", "optional JSON file mapping controller/path prefixes to workflow_id")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var wfMap map[string]string
	if strings.TrimSpace(*mapPath) != "" {
		rawMap, err := os.ReadFile(*mapPath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(rawMap, &wfMap); err != nil {
			return fmt.Errorf("parse -map %s: %w", *mapPath, err)
		}
	}

	var reader io.Reader = os.Stdin
	if strings.TrimSpace(*inPath) != "" {
		f, err := os.Open(*inPath)
		if err != nil {
			return err
		}
		defer f.Close()
		reader = f
	}

	evs, err := logproject.Project(reader, logproject.Options{
		Profile:     *profile,
		ServiceName: *service,
		Namespace:   *namespace,
		Environment: *env,
		Revision:    *rev,
		Cohort:      *cohort,
		JourneyID:   *journey,
		WorkflowMap: wfMap,
	})
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	for _, ev := range evs {
		line, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if strings.TrimSpace(*outPath) != "" {
		if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(*outPath, buf.Bytes(), 0o644)
	}
	_, err = os.Stdout.Write(buf.Bytes())
	return err
}

func runEnv(args []string) error {
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c := panoramic.CarrierFromEnv(os.Getenv)
	if *asJSON {
		enc, _ := json.MarshalIndent(c, "", "  ")
		fmt.Println(string(enc))
		return nil
	}
	for _, line := range c.Environ() {
		parts := strings.SplitN(line, "=", 2)
		fmt.Printf("export %s=%q\n", parts[0], parts[1])
	}
	return nil
}

func fatal(err error) {
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	fmt.Fprintf(os.Stderr, "panoramic: %v\n", err)
	os.Exit(1)
}
