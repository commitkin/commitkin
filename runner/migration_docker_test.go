package main

import (
	"bytes"
	"context"
	"maps"
	"os"
	"slices"
	"testing"
)

func TestMigrationJobSync(t *testing.T) {
	root := os.Getenv("COMMITKIN_JOBSYNC")
	if root == "" {
		t.Skip("set COMMITKIN_JOBSYNC to a clone containing both pinned revisions")
	}
	ctx := localOutput(context.Background(), true)
	var s migrationScenario
	if err := loadJSON("testdata/migration/jobsync/scenario.json", &s); err != nil {
		t.Fatal(err)
	}
	probe, err := os.ReadFile("testdata/migration/jobsync/chat.spec.ts")
	if err != nil {
		t.Fatal(err)
	}
	s.Typecheck = true
	run := migrationRun{Scenario: s}
	if err := run.resolveImage(ctx); err != nil {
		t.Fatal(err)
	}
	lab := migrationLab{s, run.Image, run.Platform, probe, t.TempDir()}
	for _, rev := range []string{s.Revision, s.Target} {
		source, err := readMigrationSource(ctx, root, rev)
		if err != nil {
			t.Fatal(err)
		}
		d, err := lab.prepare(ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		defer d.close()
		m := lab.measure(ctx, source, d, nil, nil)
		if m.Verdict != "verified" || m.Types == nil {
			t.Fatalf("%s %s %v %v", m.Verdict, m.Reason, m.Failures, m.Observed)
		}
		t.Log(rev, len(m.Passed), m.Observed)
		if rev == s.Revision {
			// Deliberately lose the first step's usage. This is a harness control only.
			const route = "src/app/api/ai/chat/route.ts"
			mutant := maps.Clone(source)
			b := bytes.Replace(source[route].data, []byte("onFinish: ({ totalUsage, finishReason })"), []byte("onFinish: ({ totalUsage, finishReason, steps })"), 1)
			mutant[route] = regularFile(bytes.Replace(b, []byte("turnUsage = totalUsage;"), []byte("turnUsage = steps?.at(-1)?.usage ?? totalUsage;"), 1))
			bad := lab.measure(ctx, mutant, d, &m, nil)
			if bad.Verdict != "behavior_changed" || !slices.Equal(bad.Changed, []string{"Multi-step tool call"}) || !slices.Equal(m.Passed, bad.Passed) || len(bad.Passed) != 50 || len(bad.Failures) > 0 {
				t.Fatalf("negative control: %s %s %v %v", bad.Verdict, bad.Reason, bad.Failures, bad.Observed)
			}
			t.Log("negative control", len(bad.Passed), bad.Observed)
		}
	}
}
