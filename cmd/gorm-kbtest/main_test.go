package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRunTargetWithoutDSN proves a missing DSN is reported as skipped cases, not
// as a pass.
func TestRunTargetWithoutDSN(t *testing.T) {
	const env = "KINGBASE_ABSENT_DSN"
	t.Setenv(env, "")

	report := runTarget("pg", env)
	if report.DSNConfigured {
		t.Fatal("reported a configured DSN")
	}
	if report.Counts.Pass != 0 || report.Counts.Fail != 0 {
		t.Fatalf("counts = %+v, want only skips", report.Counts)
	}
	if report.Counts.Skip != len(cases()) {
		t.Fatalf("skip = %d, want %d", report.Counts.Skip, len(cases()))
	}
	for _, c := range report.Cases {
		if c.Status != statusSkip {
			t.Fatalf("case %s status = %s, want skip", c.Name, c.Status)
		}
	}
}

// TestWriteReport proves the JSON document carries the mode and case outcomes.
func TestWriteReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	report := Report{
		GeneratedAt: time.Unix(0, 0).UTC(),
		Targets: []TargetReport{{
			Mode:          "pg",
			DSNEnv:        "KINGBASE_PG_DSN",
			DSNConfigured: true,
			Cases:         []CaseResult{{Name: "crud", Status: statusPass}},
			Counts:        Counts{Pass: 1},
		}},
		Summary: Counts{Pass: 1},
	}
	if err := writeReport(path, report); err != nil {
		t.Fatalf("writeReport: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(decoded.Targets) != 1 || decoded.Targets[0].Cases[0].Status != statusPass {
		t.Fatalf("decoded report = %+v", decoded)
	}
	if decoded.Summary.Pass != 1 {
		t.Fatalf("summary = %+v, want one pass", decoded.Summary)
	}
}
