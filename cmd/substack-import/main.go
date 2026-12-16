// substack-import validates exports, reconciles them transactionally, and applies
// an explicitly reviewed plan. It never starts workers or contacts providers.
package main

import (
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

	"github.com/btcppdev/insider/internal/insider"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("substack-import", flag.ContinueOnError)
	flags.SetOutput(errOut)
	source := flags.String("source", "", "export ZIP, extracted directory, or subscriber CSV")
	configPath := flags.String("config", "", "optional JSON author, episode, and newsletter mappings")
	reportPath := flags.String("report", "", "write a private JSON report to this path")
	asOf := flags.String("as-of", "", "evaluate paid-through dates at this RFC3339 time (default: now)")
	dryRun := flags.Bool("dry-run", true, "read-only validation by default; use -reconcile or -apply explicitly")
	reconcile := flags.Bool("reconcile", false, "check against INSIDER_DATABASE_URL; roll back all writes")
	apply := flags.Bool("apply", false, "commit a reviewed import to INSIDER_DATABASE_URL")
	actor := flags.String("actor", "", "operator identity for import evidence")
	reviewed := flags.String("reviewed-plan", "", "exact plan digest from the reviewed reconciliation report")
	migrate := flags.Bool("migrate", false, "explicitly apply schema migrations before database reconciliation")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if *source == "" || flags.NArg() != 0 || !*dryRun || (*apply && *reconcile) || (*migrate && !*apply && !*reconcile) {
		fmt.Fprintln(errOut, "Use -source PATH and at most one of -reconcile or -apply. Validation is the default.")
		return 1
	}
	now := time.Now().UTC()
	if *asOf != "" {
		var err error
		now, err = time.Parse(time.RFC3339, *asOf)
		if err != nil {
			fmt.Fprintln(errOut, "Invalid -as-of: use an RFC3339 timestamp.")
			return 1
		}
	}
	var config insider.SubstackImportConfig
	if *configPath != "" {
		file, err := os.Open(*configPath)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
		decoder.DisallowUnknownFields()
		err = decoder.Decode(&config)
		if err == nil {
			var extra any
			if decoder.Decode(&extra) != io.EOF {
				err = errors.New("config must contain exactly one JSON object")
			}
		}
		file.Close()
		if err != nil {
			fmt.Fprintln(errOut, "Invalid import config:", err)
			return 1
		}
	}
	plan, err := insider.BuildSubstackImportPlan(context.Background(), *source, config, now.UTC())
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	report := plan.Report("dry-run", nil)
	if (*reconcile || *apply) && !report.Blocking {
		if *actor == "" || *reportPath == "" || os.Getenv("INSIDER_DATABASE_URL") == "" {
			fmt.Fprintln(errOut, "Database modes require -actor, -report, and INSIDER_DATABASE_URL.")
			return 1
		}
		if *apply && *reviewed != plan.Digest() {
			fmt.Fprintln(errOut, "Reviewed plan digest does not match; reconcile this plan first.")
			return 1
		}
		// Validate the output destination before any database mutation.
		if err := writeReport(*reportPath, report, *source, *configPath); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		ctx := context.Background()
		store, err := insider.OpenPostgres(ctx, os.Getenv("INSIDER_DATABASE_URL"))
		if err != nil {
			fmt.Fprintln(errOut, "Unable to connect to the import database.")
			return 1
		}
		defer store.Close()
		if *migrate {
			if err = store.Migrate(ctx); err != nil {
				fmt.Fprintln(errOut, "Schema migration failed:", err)
				return 1
			}
		}
		result, err := store.ImportSubstack(ctx, plan, *actor, *reviewed, *apply)
		if err != nil {
			fmt.Fprintln(errOut, "Import failed; check the import receipts before retrying if the connection failed during commit:", err)
			return 1
		}
		mode := "reconcile-rolled-back"
		if *apply {
			mode = "applied"
		}
		report = plan.Report(mode, result)
	}
	if *reportPath == "" {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
	} else {
		if err := writeReport(*reportPath, report, *source, *configPath); err != nil {
			if report.Mode == "applied" {
				fmt.Fprintln(errOut, "The import committed, but its final report could not be written. Import receipts are in the database.")
			}
			fmt.Fprintln(errOut, err)
			return 1
		}
		errors, warnings := 0, 0
		for _, issue := range report.Issues {
			if issue.Severity == "error" {
				errors++
			} else {
				warnings++
			}
		}
		fmt.Fprintf(out, "%s. Posts validated: %d/%d (%d deferred); subscriber rows validated: %d/%d.\n", report.Mode, report.Summary.PostsReady, report.Summary.PostsSeen, report.Summary.PostsDeferred, report.Summary.SubscribersReady, report.Summary.SubscribersSeen)
		fmt.Fprintf(out, "Blocking issues: %d; warnings: %d. Report: %s\n", errors, warnings, *reportPath)
		fmt.Fprintf(out, "Plan digest: %s\n", report.PlanDigest)
	}
	if report.Blocking {
		return 2
	}
	return 0
}

func writeReport(path string, report insider.SubstackImportReport, inputs ...string) error {
	output, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	resolvedOutput, err := resolveReportPath(output)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		if input == "" {
			continue
		}
		absolute, err := filepath.Abs(input)
		if err != nil {
			return err
		}
		if absolute == output {
			return errors.New("report cannot overwrite an input file")
		}
		inputInfo, inputErr := os.Stat(input)
		outputInfo, outputErr := os.Stat(path)
		if inputErr == nil && outputErr == nil && os.SameFile(inputInfo, outputInfo) {
			return errors.New("report cannot overwrite an input file")
		}
		if inputErr == nil && inputInfo.IsDir() {
			resolvedInput, err := filepath.EvalSymlinks(absolute)
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(resolvedInput, resolvedOutput)
			if err != nil {
				return err
			}
			if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				return errors.New("report must be outside the source export directory")
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(output), ".substack-report-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	encodeErr := encoder.Encode(report)
	closeErr := file.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), output)
}

// Resolve existing ancestors too, so a report cannot enter an extracted export
// through a symlink, even when its destination directory does not exist yet.
func resolveReportPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	parent, err := resolveReportPath(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}
