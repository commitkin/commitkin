package main

import (
	"os"
	"strings"
	"testing"
)

func TestGoPackageRemovalInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_GO_DOCKER") != "1" {
		t.Skip("set COMMITKIN_GO_DOCKER=1 to run Go module comparisons")
	}
	const manifest = "module go.yaml.in/yaml/v4\ngo 1.26\n"
	const api = "package api\nconst Value=1\n"
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		t.Fatal(err)
	}
	consumer := sourceArchive(t, map[string]string{
		"go.mod":       "module example.org/shop\ngo 1.26\nrequire go.yaml.in/yaml/v4 v4.0.0\n",
		"go.sum":       string(sum),
		"shop.go":      "package shop\nimport \"go.yaml.in/yaml/v4/api\"\nconst Value=api.Value\n",
		"shop_test.go": "package shop\nimport \"testing\"\nfunc TestValue(t *testing.T){if Value!=1{t.Fail()}}\n",
	})
	base := sourceArchive(t, map[string]string{"go.mod": manifest, "api/api.go": api})
	removed := sourceArchive(t, map[string]string{"go.mod": manifest})
	nested := sourceArchive(t, map[string]string{"go.mod": manifest, "api/api.go": api, "api/go.mod": "module go.yaml.in/yaml/v4/api\ngo 1.26\n"})
	c := inputs{packageFields: packageFields{Ecosystem: "go", Package: "go.yaml.in/yaml/v4", Manifest: "go.mod"}, Lockfile: "go.mod", Command: []string{"go", "test", "."}}
	image := settings{Image: "golang:1.27.5-bookworm"}
	report, err := compare(t.Context(), c, image, sources{base, removed, consumer})
	if verdict, _ := report.verdict(); err != nil || verdict != "regression" || len(report.Retries) != 0 || report.Base[0].Tests != 1 || report.Candidate[0].Tests != 0 || !strings.Contains(report.Candidate[0].Failure, "shop.go:2:8: cannot find module providing package go.yaml.in/yaml/v4/api") {
		t.Fatalf("unexpected removal result: %+v, %v", report, err)
	}
	// The ZIP is identical, but the directory still exists in the producer.
	report, err = compare(t.Context(), c, image, sources{base, nested, consumer})
	if errorCode(err) != "setup_failed" || len(report.Candidate) != 0 || len(report.Retries) != 0 {
		t.Fatalf("nested module exclusion: %+v, %v", report, err)
	}
}
