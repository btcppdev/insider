package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/btcppdev/insider/internal/insider"
)

func TestDryRunReportsBlockersWithoutChangingSource(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "subscribers.csv")
	data := []byte("Email,Type,Start date\nprivate-reader@example.test,Free,2026-09-01T10:00:00Z\n")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(root, "report.json")
	var out, errOut bytes.Buffer
	t.Setenv("INSIDER_DATABASE_URL", "this-command-must-not-open-a-database")
	if code := run([]string{"-source", source, "-report", reportPath, "-as-of", "2026-12-16T00:00:00Z"}, &out, &errOut); code != 2 {
		t.Fatal(code, out.String(), errOut.String())
	}
	reportData, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var report insider.SubstackImportReport
	if err := json.Unmarshal(reportData, &report); err != nil {
		t.Fatal(err)
	}
	if report.Mode != "dry-run" || report.Applied != nil || !report.Blocking || report.Summary.SubscribersSeen != 1 || report.GeneratedAt.Format("2006-01-02") != "2026-12-16" {
		t.Fatal(report)
	}
	if bytes.Contains(reportData, []byte("private-reader@example.test")) || strings.Contains(out.String(), "private-reader") {
		t.Fatal("report exposed subscriber email")
	}
	info, _ := os.Stat(reportPath)
	if info.Mode().Perm() != 0600 {
		t.Fatal("report is not private", info.Mode())
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(data, after) {
		t.Fatal("dry run changed the export")
	}
	if code := run([]string{"-source", source, "-report", source}, &out, &errOut); code != 1 {
		t.Fatal("allowed overwriting source")
	}
	after, _ = os.ReadFile(source)
	if !bytes.Equal(data, after) {
		t.Fatal("report overwrote source")
	}
	if code := run([]string{"-source", source, "-dry-run=false"}, &out, &errOut); code != 1 {
		t.Fatal("allowed an apply mode")
	}
	if code := run([]string{"-source", root, "-report", source}, &out, &errOut); code != 1 {
		t.Fatal("allowed overwriting a file inside the source directory")
	}
	alias := filepath.Join(t.TempDir(), "export")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"-source", root, "-report", filepath.Join(alias, "new", "report.json")}, &out, &errOut); code != 1 {
		t.Fatal("allowed a report inside the source through a symlink")
	}
	after, _ = os.ReadFile(source)
	if !bytes.Equal(data, after) {
		t.Fatal("report overwrote an extracted source file")
	}
}
