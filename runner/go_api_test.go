package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCompareGoPublicAPI(t *testing.T) {
	t.Run("strips comments and whitespace semantically", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"lib.go": "package lib\n\n// Old doc comment.\nfunc Greet(name string) string {\n\treturn \"hi \" + name\n}\n",
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"lib.go": "package lib\n\n// Brand new comment\n// across two lines.\nfunc Greet(  name   string )   string {\n\n\t// inline comment\n\treturn \"hi \" + name\n}\n",
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		if len(diff.Changes) != 0 || len(diff.ChangedPackages) != 0 {
			t.Fatalf("expected zero changes for comment/whitespace-only edit, got %+v", diff)
		}
	})

	t.Run("detects structural API changes, interface requirements, and reachable unexported helpers", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"screen.go": `package lib

type Screen interface {
	Init() error
	Show()
}

type Config struct {
	Width int
}

const (
	ModeFast = iota
	ModeSafe
)

func Format(v int) string { return formatHelper(v) }
func formatHelper(v int) string { return internalStep(v) }
func Removed() {}
func Unchanged(a int) int { return 1 }
`,
			"internal/core/core.go": `package core
func Step(v int) string { return "v1" }
`,
			"bridge.go": `package lib
import "example.com/lib/internal/core"
func internalStep(v int) string { return core.Step(v) }
`,
			"gone/gone.go":   "package gone\nfunc Old() {}\n",
			"_demos/demo.go": "package main\nfunc main() {}\n",
		})

		cand := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"screen.go": `package lib

type Screen interface {
	Init() error
	Show()
	SetPointerShape(shape int)
}

type Config struct {
	Width  int
	Height int
}

const (
	ModeExtra = iota
	ModeFast
	ModeSafe
)

func Format(v int) string { return formatHelper(v) }
func formatHelper(v int) string { return internalStep(v) }
// Parameter rename only must not trigger a signature change.
func Unchanged(renamed int) int { return 1 }
func PureAddition() {}
`,
			"internal/core/core.go": `package core
func Step(v int) string { return "v2" }
`,
			"bridge.go": `package lib
import "example.com/lib/internal/core"
func internalStep(v int) string { return core.Step(v) }
`,
			"_demos/demo.go": "package main\nfunc main() { println(1) }\n",
		})

		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}

		byKey := map[string]goAPIChange{}
		for _, ch := range diff.Changes {
			byKey[ch.Action+":"+ch.Kind+":"+ch.Symbol] = ch
		}

		if ch, ok := byKey["added:requirement:example.com/lib.Screen.SetPointerShape"]; !ok || !ch.Breaking || ch.Owner != "Screen" {
			t.Fatalf("missing breaking interface requirement addition: %+v", diff.Changes)
		}
		if ch, ok := byKey["added:field:example.com/lib.Config.Height"]; !ok || !ch.Breaking {
			t.Fatalf("missing struct field addition: %+v", diff.Changes)
		}
		if ch, ok := byKey["removed:function:example.com/lib.Removed"]; !ok || !ch.Breaking {
			t.Fatalf("missing removed function: %+v", diff.Changes)
		}
		if ch, ok := byKey["removed:package:example.com/lib/gone"]; !ok || !ch.Breaking {
			t.Fatalf("missing removed package: %+v", diff.Changes)
		}
		if ch, ok := byKey["changed:const:example.com/lib.ModeFast"]; !ok || !ch.Breaking {
			t.Fatalf("missing iota-shifted const change: %+v", diff.Changes)
		}
		if ch, ok := byKey["behavior_changed:function:example.com/lib.Format"]; !ok || ch.Breaking || ch.Via == "" {
			t.Fatalf("expected reachable internal helper change to map to example.com/lib.Format, got %+v", diff.Changes)
		}
		if ch, ok := byKey["added:function:example.com/lib.PureAddition"]; !ok || ch.Breaking {
			t.Fatalf("expected pure addition to be non-breaking, got %+v", diff.Changes)
		}
		for _, ch := range diff.Changes {
			if strings.Contains(ch.Symbol, "Unchanged") {
				t.Fatalf("parameter rename in Unchanged triggered false change: %+v", ch)
			}
			if strings.Contains(ch.Package, "_demos") {
				t.Fatalf("_demos directory was not skipped: %+v", ch)
			}
		}
	})

	t.Run("preserves negated platform build constraints while skipping ignore files", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"unix.go": `//go:build !windows && !cgo

package lib

func Open(path string) error { return nil }
`,
			"gen.go": `//go:build ignore

package main

func main() {}
`,
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"unix.go": `//go:build !windows && !cgo

package lib

func Open(path string, mode int) error { return nil }
`,
			"gen.go": `//go:build ignore

package main

func main() { println("changed") }
`,
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		if len(diff.Changes) != 1 || diff.Changes[0].Symbol != "example.com/lib.Open" || diff.Changes[0].Action != "changed" || !diff.Changes[0].Breaking {
			t.Fatalf("expected breaking signature change in !windows && !cgo file, got %+v", diff.Changes)
		}
		consumer := &goModuleSource{
			Module: "example.com/app",
			Files: map[string]string{
				"app.go": `//go:build !windows

package app

import "example.com/lib"

func Run() error { return lib.Open("x") }
`,
				"app_test.go": `//go:build !cgo

package app

import "testing"

func TestRun(t *testing.T) { _ = Run() }
`,
			},
		}
		match := matchGoConsumerSource(diff, consumer, []string{"go", "test", "."})
		if match.Risk.Level != "high" || !slices.Contains(match.Risk.MatchedChanges, "example.com/lib.Open") || match.LinkedTests != 1 {
			t.Fatalf("expected negated-constraint consumer files to match example.com/lib.Open, got %+v", match)
		}
	})

	t.Run("detects adding go:build ignore and private-state init changes", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"api.go": "package lib\nfunc Exported() {}\n",
			"state.go": `package lib
var value int
func init() { value = 1 }
func Value() int { return value }
`,
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"api.go": "//go:build ignore\n\npackage lib\nfunc Exported() {}\n",
			"state.go": `package lib
var value int
func init() { value = 2 }
func Value() int { return value }
`,
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		byKey := map[string]goAPIChange{}
		for _, ch := range diff.Changes {
			byKey[ch.Action+":"+ch.Kind+":"+ch.Symbol] = ch
		}
		if ch, ok := byKey["removed:function:example.com/lib.Exported"]; !ok || !ch.Breaking {
			t.Fatalf("expected adding //go:build ignore to report removed Exported, got %+v", diff.Changes)
		}
		if _, ok := byKey["behavior_changed:package:example.com/lib"]; !ok {
			t.Fatalf("expected private-state init() change to emit package behavior_changed, got %+v", diff.Changes)
		}
	})

	t.Run("detects reordered struct fields and go:embed directive edits", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"config.go": `package lib
import _ "embed"

type Config struct {
	Name  string
	Count int
}

//go:embed old.txt
var Template string
`,
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"config.go": `package lib
import _ "embed"

type Config struct {
	Count int
	Name  string
}

//go:embed new.txt
var Template string
`,
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		byKey := map[string]goAPIChange{}
		for _, ch := range diff.Changes {
			byKey[ch.Action+":"+ch.Kind+":"+ch.Symbol] = ch
		}
		if ch, ok := byKey["changed:struct_layout:example.com/lib.Config.$layout"]; !ok || !ch.Breaking {
			t.Fatalf("expected breaking struct_layout change on reordered fields, got %+v", diff.Changes)
		}
		if ch, ok := byKey["changed:var:example.com/lib.Template"]; !ok || !ch.Breaking {
			t.Fatalf("expected changed var on //go:embed directive edit, got %+v", diff.Changes)
		}

		positionalConsumer := &goModuleSource{
			Module: "example.com/app",
			Files: map[string]string{
				"app.go":      "package app\nimport \"example.com/lib\"\nfunc Make() lib.Config { return lib.Config{\"x\", 1} }\n",
				"app_test.go": "package app\nimport \"testing\"\nfunc TestMake(t *testing.T) { _ = Make() }\n",
			},
		}
		match := matchGoConsumerSource(diff, positionalConsumer, []string{"go", "test", "."})
		if match.Risk.Level != "high" || !slices.Contains(match.Risk.MatchedChanges, "example.com/lib.Config") {
			t.Fatalf("expected positional literal consumer to match reordered struct as high risk, got %+v", match.Risk)
		}

		// Also verify private //go:embed-only edits still trigger changed package detection.
		embedBase := sourceArchive(t, map[string]string{
			"go.mod":   "module example.com/lib\n\ngo 1.26\n",
			"embed.go": "package lib\nimport _ \"embed\"\n//go:embed a.txt\nvar data string\nfunc Data() string { return data }\n",
		})
		embedCand := sourceArchive(t, map[string]string{
			"go.mod":   "module example.com/lib\n\ngo 1.26\n",
			"embed.go": "package lib\nimport _ \"embed\"\n//go:embed b.txt\nvar data string\nfunc Data() string { return data }\n",
		})
		embedDiff, err := compareGoPublicAPI(embedBase, embedCand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(embedDiff.ChangedPackages, "example.com/lib") {
			t.Fatalf("expected private //go:embed edit to mark package changed, got %+v", embedDiff)
		}
	})

	t.Run("digests repeated var initializers and propagates custom build tags to producer declarations", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"vars.go": `package lib
func helper(v int) int { return v }
var a = helper(1)
var b = helper(2)
func B() int { return b }
`,
			"tagged.go": `//go:build customtag

package lib

func TaggedAPI() {}
`,
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod": "module example.com/lib\n\ngo 1.26\n",
			"vars.go": `package lib
func helper(v int) int { return v }
var a = helper(1)
var b = helper(3)
func B() int { return b }
`,
			"tagged.go": `//go:build customtag

package lib

func TaggedAPI(x int) {}
`,
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		byKey := map[string]goAPIChange{}
		for _, ch := range diff.Changes {
			byKey[ch.Action+":"+ch.Kind+":"+ch.Symbol] = ch
		}
		if _, ok := byKey["behavior_changed:package:example.com/lib"]; !ok {
			t.Fatalf("expected second var initializer change to emit package behavior_changed, got %+v", diff.Changes)
		}
		if ch, ok := byKey["changed:function:example.com/lib.TaggedAPI"]; !ok || !ch.Breaking {
			t.Fatalf("expected TaggedAPI signature change, got %+v", diff.Changes)
		}

		consumer := &goModuleSource{
			Module: "example.com/app",
			Files: map[string]string{
				"app.go": `//go:build customtag

package app

import "example.com/lib"

func Call() { lib.TaggedAPI() }
`,
				"app_test.go": `//go:build customtag

package app

import "testing"

func TestCall(t *testing.T) { Call() }
`,
			},
		}
		match := matchGoConsumerSource(diff, consumer, []string{"go", "test", "-tags=customtag", "."})
		if match.Risk.Level != "high" || !slices.Contains(match.Risk.MatchedChanges, "example.com/lib.TaggedAPI") {
			t.Fatalf("expected consumer with -tags=customtag to resolve and match TaggedAPI, got %+v", match.Risk)
		}
	})

	t.Run("propagates internal helper changes into package init and analyzes tagged producer bodies", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod":                "module example.com/lib\n\ngo 1.26\n",
			"internal/core/core.go": "package core\nfunc Compute() int { return 1 }\n",
			"init.go":               "package lib\nimport \"example.com/lib/internal/core\"\nvar cached = core.Compute()\nfunc Cached() int { return cached }\n",
			"tagged.go":             "//go:build customtag\n\npackage lib\nfunc TaggedBody() int { return 1 }\n",
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod":                "module example.com/lib\n\ngo 1.26\n",
			"internal/core/core.go": "package core\nfunc Compute() int { return 2 }\n",
			"init.go":               "package lib\nimport \"example.com/lib/internal/core\"\nvar cached = core.Compute()\nfunc Cached() int { return cached }\n",
			"tagged.go":             "//go:build customtag\n\npackage lib\nfunc TaggedBody() int { return 2 }\n",
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		foundInit := false
		for _, ch := range diff.Changes {
			if ch.Kind == "package" && ch.Action == "behavior_changed" && ch.Package == "example.com/lib" {
				foundInit = true
			}
		}
		if !foundInit {
			t.Fatalf("expected internal helper change called by var init to emit package behavior_changed, got %+v", diff.Changes)
		}

		consumer := &goModuleSource{
			Module: "example.com/app",
			Files: map[string]string{
				"app.go":      "//go:build customtag\n\npackage app\nimport \"example.com/lib\"\nfunc Run() int { return lib.TaggedBody() }\n",
				"app_test.go": "//go:build customtag\n\npackage app\nimport \"testing\"\nfunc TestRun(t *testing.T) { _ = Run() }\n",
			},
		}
		match := matchGoConsumerSource(diff, consumer, []string{"go", "test", "-tags=customtag", "."})
		if match.Risk.Level != "medium" || !slices.Contains(match.Risk.MatchedChanges, "example.com/lib.TaggedBody") {
			t.Fatalf("expected consumer with -tags=customtag to match tagged producer body change, got %+v", match.Risk)
		}
	})

	t.Run("propagates internal data changes to exported readers and qualifies aliased import types", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod":                "module example.com/lib\n\ngo 1.26\n",
			"internal/core/core.go": "package core\nconst Value = 1\n",
			"reader.go":             "package lib\nimport \"example.com/lib/internal/core\"\nfunc ReadValue() int { return core.Value }\n",
			"v1/v1.go":              "package v1\ntype T struct{}\n",
			"v2/v2.go":              "package v2\ntype T struct{}\n",
			"alias.go":              "package lib\nimport dep \"example.com/lib/v1\"\nfunc NewDep() dep.T { return dep.T{} }\n",
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod":                "module example.com/lib\n\ngo 1.26\n",
			"internal/core/core.go": "package core\nconst Value = 2\n",
			"reader.go":             "package lib\nimport \"example.com/lib/internal/core\"\nfunc ReadValue() int { return core.Value }\n",
			"v1/v1.go":              "package v1\ntype T struct{}\n",
			"v2/v2.go":              "package v2\ntype T struct{}\n",
			"alias.go":              "package lib\nimport dep \"example.com/lib/v2\"\nfunc NewDep() dep.T { return dep.T{} }\n",
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		byKey := map[string]goAPIChange{}
		for _, ch := range diff.Changes {
			byKey[ch.Action+":"+ch.Kind+":"+ch.Symbol] = ch
		}
		if ch, ok := byKey["behavior_changed:function:example.com/lib.ReadValue"]; !ok || ch.Via != "example.com/lib/internal/core.Value" {
			t.Fatalf("expected internal const change to propagate to ReadValue, got %+v", diff.Changes)
		}
		if ch, ok := byKey["changed:function:example.com/lib.NewDep"]; !ok || !ch.Breaking {
			t.Fatalf("expected aliased import path switch to flag NewDep as breaking signature change, got %+v", diff.Changes)
		}
	})

	t.Run("detects underlying internal type changes through public aliases and embedded asset content edits", func(t *testing.T) {
		base := sourceArchive(t, map[string]string{
			"go.mod":                "module example.com/lib\n\ngo 1.26\n",
			"internal/core/core.go": "package core\ntype Config struct{ Value int }\n",
			"alias.go":              "package lib\nimport \"example.com/lib/internal/core\"\ntype Config = core.Config\n",
			"data.txt":              "v1\n",
			"embed.go":              "package lib\nimport _ \"embed\"\n//go:embed data.txt\nvar Data string\n",
		})
		cand := sourceArchive(t, map[string]string{
			"go.mod":                "module example.com/lib\n\ngo 1.26\n",
			"internal/core/core.go": "package core\ntype Config struct{ Value string }\n",
			"alias.go":              "package lib\nimport \"example.com/lib/internal/core\"\ntype Config = core.Config\n",
			"data.txt":              "v2\n",
			"embed.go":              "package lib\nimport _ \"embed\"\n//go:embed data.txt\nvar Data string\n",
		})
		diff, err := compareGoPublicAPI(base, cand, "example.com/lib", "go.mod")
		if err != nil {
			t.Fatal(err)
		}
		byKey := map[string]goAPIChange{}
		for _, ch := range diff.Changes {
			byKey[ch.Action+":"+ch.Kind+":"+ch.Symbol] = ch
		}
		if ch, ok := byKey["changed:type:example.com/lib.Config"]; !ok || !ch.Breaking {
			t.Fatalf("expected public alias to internal type change to emit breaking type change, got %+v", diff.Changes)
		}
		if ch, ok := byKey["changed:var:example.com/lib.Data"]; !ok || !ch.Breaking {
			t.Fatalf("expected embedded asset content edit to emit changed var Data, got %+v", diff.Changes)
		}

		consumer := &goModuleSource{
			Module: "example.com/app",
			Files: map[string]string{
				"app.go":      "package app\nimport \"example.com/lib\"\nfunc Read() (lib.Config, string) { return lib.Config{Value: 1}, lib.Data }\n",
				"app_test.go": "package app\nimport \"testing\"\nfunc TestRead(t *testing.T) { _, _ = Read() }\n",
			},
		}
		match := matchGoConsumerSource(diff, consumer, []string{"go", "test", "."})
		if match.Risk.Level != "high" ||
			!slices.Contains(match.Risk.MatchedChanges, "example.com/lib.Config") ||
			!slices.Contains(match.Risk.MatchedChanges, "example.com/lib.Data") {
			t.Fatalf("expected consumer to match aliased Config and embedded Data, got %+v", match.Risk)
		}
	})
}

func TestConsumerScoreScopedToSelectedPackageClosure(t *testing.T) {
	base := &goModuleSource{
		Module: "example.com/lib",
		Files: map[string]string{
			"lib.go": "package lib\nfunc Break() {}\n",
		},
	}
	cand := &goModuleSource{
		Module: "example.com/lib",
		Files: map[string]string{
			"lib.go": "package lib\nfunc Break(x int) {}\n",
		},
	}
	diff := diffGoModules(base, cand)

	consumer := &goModuleSource{
		Module: "example.com/app",
		Files: map[string]string{
			"selected/sel.go":      "package selected\nfunc Ok() int { return 1 }\n",
			"selected/sel_test.go": "package selected\nimport \"testing\"\nfunc TestOk(t *testing.T) {}\n",
			"helper/helper.go":     "package helper\nimport \"example.com/lib\"\nfunc Use() { lib.Break() }\n",
			"via/via.go":           "package via\nimport \"example.com/app/helper\"\nfunc Run() { helper.Use() }\n",
			"via/via_test.go":      "package via\nimport \"testing\"\nfunc TestVia(t *testing.T) { Run() }\n",
			"unused/unused.go":     "package unused\nimport \"example.com/lib\"\nfunc Dead() { lib.Break() }\n",
		},
	}

	// Selecting only ./selected must NOT inherit risk from unrelated ./unused or ./helper.
	unrelated := matchGoConsumerSource(diff, consumer, []string{"go", "test", "./selected"})
	if unrelated.Risk.Level != "none" || unrelated.Risk.Score != 0 || len(unrelated.Risk.MatchedChanges) != 0 {
		t.Fatalf("unrelated package inflated selected consumer risk: %+v", unrelated.Risk)
	}

	// Selecting ./via MUST inherit risk from its transitive dependency ./helper.
	transitive := matchGoConsumerSource(diff, consumer, []string{"go", "test", "./via"})
	if transitive.Risk.Level != "high" || !slices.Contains(transitive.Risk.MatchedChanges, "example.com/lib.Break") ||
		!slices.Contains(transitive.Risk.PrioritizedPackages, "example.com/app/via") {
		t.Fatalf("expected transitive dependency ./helper to score ./via, got %+v", transitive.Risk)
	}
}

func TestTopologicalResolutionSelectionsTypesAndInit(t *testing.T) {
	producerBase := &goModuleSource{
		Module: "example.com/lib",
		Files: map[string]string{
			"lib.go": `package lib
type Option struct{ Verbose bool }
type Runner interface{ Run() error }
type Client struct{}
func New(opt Option) *Client { return &Client{} }
func (c *Client) Run() error { return nil }
const DefaultMode = 1
`,
		},
	}
	producerCand := &goModuleSource{
		Module: "example.com/lib",
		Files: map[string]string{
			"lib.go": `package lib
type Option struct{ Verbose bool }
type Runner interface{
	Run() error
	Stop() error
}
type Client struct{}
func New(opt Option) *Client { return &Client{} }
func (c *Client) Run() error { return nil }
func (c *Client) Stop() error { return nil }
const DefaultMode = 2
`,
		},
	}
	diff := diffGoModules(producerBase, producerCand)

	// Consumer names dependent package alphabetically BEFORE its internal dependency (a_cmd -> z_core).
	consumerSrc := &goModuleSource{
		Module: "example.com/app",
		Files: map[string]string{
			"a_cmd/cmd.go": `package a_cmd
import "example.com/app/z_core"
func Exec() error { return z_core.GlobalClient.Run() }
`,
			"a_cmd/cmd_test.go": `package a_cmd
import "testing"
func TestExec(t *testing.T) { _ = Exec() }
func TestOther(t *testing.T) {}
`,
			"z_core/core.go": `package z_core
import "example.com/lib"
var GlobalClient = lib.New(lib.Option{Verbose: true})
var _ lib.Runner = (*lib.Client)(nil)
var Mode = lib.DefaultMode
func init() { _ = lib.New(lib.Option{}) }
`,
			"other/other.go": `package other
func Helper() int { return 42 }
`,
			"other/other_test.go": `package other
import "testing"
func TestHelper(t *testing.T) {}
`,
		},
	}

	res := goTypeResolver{}
	inspectGoModule(res, producerBase, true, false, nil)
	analysis := inspectGoModule(res, consumerSrc, false, true, nil)

	byName := map[string]goFunctionInfo{}
	for _, fn := range analysis.Functions {
		byName[fn.Name] = fn
	}
	// Topological sort checks z_core before a_cmd, so info.Selections resolves Client.Run().
	if !slices.Contains(byName["example.com/app/a_cmd.Exec"].Calls, "example.com/lib.Client.Run") {
		t.Fatalf("expected topological cross-package selection example.com/lib.Client.Run, got %+v", byName["example.com/app/a_cmd.Exec"].Calls)
	}
	initFn := byName["example.com/app/z_core.$init"]
	if !initFn.Init {
		t.Fatalf("expected package initializer z_core.$init")
	}
	for _, wantCall := range []string{"example.com/lib.New"} {
		if !slices.Contains(initFn.Calls, wantCall) {
			t.Fatalf("missing call %s in $init: %+v", wantCall, initFn.Calls)
		}
	}
	for _, wantType := range []string{"example.com/lib.Option", "example.com/lib.Option.Verbose", "example.com/lib.Runner", "example.com/lib.DefaultMode"} {
		if !slices.Contains(initFn.Types, wantType) {
			t.Fatalf("missing type/const ref %s in $init: %+v", wantType, initFn.Types)
		}
	}
	if !reflect.DeepEqual(analysis.TestNames, []string{"TestExec", "TestHelper", "TestOther"}) {
		t.Fatalf("unexpected uncapped TestNames: %v", analysis.TestNames)
	}

	match := matchGoConsumerSource(diff, consumerSrc, []string{"go", "test", "./..."})
	if match.Risk.Level != "high" {
		t.Fatalf("expected high risk from Runner.Stop + DefaultMode, got %+v", match.Risk)
	}
	if !slices.Contains(match.Risk.MatchedChanges, "example.com/lib.Runner.Stop") ||
		!slices.Contains(match.Risk.MatchedChanges, "example.com/lib.DefaultMode") {
		t.Fatalf("expected Runner.Stop and DefaultMode matches, got %+v", match.Risk.MatchedChanges)
	}
	// z_core directly references changed APIs and a_cmd transitively imports z_core; both prioritize ahead of unrelated other.
	if len(match.Risk.PrioritizedPackages) < 2 || match.Risk.PrioritizedPackages[0] != "example.com/app/z_core" || match.Risk.PrioritizedPackages[1] != "example.com/app/a_cmd" {
		t.Fatalf("unexpected prioritized packages: %+v", match.Risk.PrioritizedPackages)
	}
}

func TestPrioritizeGoConsumersDedupAndCoveragePreservation(t *testing.T) {
	mkTests := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range n {
			out[i] = fmt.Sprintf("%s%d", prefix, i)
		}
		return out
	}

	candidates := []goConsumerCandidate{
		{
			Index: 0, Repository: "indirect/app", Lockfile: "go.mod",
			Match: &goConsumerMatch{
				Risk:          &goStaticRisk{Level: "none", Score: 0, CanonicalModule: "github.com/indirect/app"},
				TestNames:     mkTests("TestInd", 6),
				SymbolWeights: map[string]float64{},
			},
		},
		{
			Index: 1, Repository: "forkuser/editor", Lockfile: "go.mod",
			Match: &goConsumerMatch{
				Risk:          &goStaticRisk{Level: "high", Score: 10, CanonicalModule: "github.com/owner/editor", MatchedChanges: []string{"lib.Screen.SetPointerShape"}},
				TestNames:     mkTests("TestEd", 10),
				LinkedTests:   10,
				SymbolWeights: map[string]float64{"lib.Screen.SetPointerShape": 10},
			},
		},
		{
			Index: 2, Repository: "owner/editor", Lockfile: "go.mod",
			Match: &goConsumerMatch{
				Risk:          &goStaticRisk{Level: "high", Score: 10, CanonicalModule: "github.com/owner/editor", MatchedChanges: []string{"lib.Screen.SetPointerShape"}},
				TestNames:     mkTests("TestEd", 11),
				LinkedTests:   11,
				SymbolWeights: map[string]float64{"lib.Screen.SetPointerShape": 10},
			},
		},
		{
			Index: 3, Repository: "clone/editor-copy", Lockfile: "go.mod",
			Match: &goConsumerMatch{
				Risk:          &goStaticRisk{Level: "high", Score: 10, CanonicalModule: "github.com/clone/editor-copy", MatchedChanges: []string{"lib.Screen.SetPointerShape"}},
				TestNames:     append(mkTests("TestEd", 9), "TestExtra"),
				LinkedTests:   9,
				SymbolWeights: map[string]float64{"lib.Screen.SetPointerShape": 10},
			},
		},
		{
			Index: 4, Repository: "acme/second-surface", Lockfile: "go.mod",
			Match: &goConsumerMatch{
				Risk:          &goStaticRisk{Level: "medium", Score: 4, CanonicalModule: "github.com/acme/second-surface", MatchedChanges: []string{"lib.Parse"}},
				TestNames:     mkTests("TestParse", 8),
				LinkedTests:   8,
				SymbolWeights: map[string]float64{"lib.Parse": 4},
			},
		},
	}

	ordered := prioritizeGoConsumers(candidates)
	if len(ordered) != len(candidates) {
		t.Fatalf("prioritization dropped consumers: got %d, want %d", len(ordered), len(candidates))
	}

	var repos []string
	for i, c := range ordered {
		repos = append(repos, c.Repository)
		if c.Match.Risk.PriorityRank != i+1 {
			t.Fatalf("rank mismatch at %d: %+v", i, c.Match.Risk)
		}
	}

	// Canonical owner/editor runs first, second unique surface runs second,
	// unmatched indirect/app stays in the list (preserving behavioral coverage),
	// and duplicate module + Jaccard clone are demoted with explicit reasons rather than discarded.
	wantOrder := []string{"owner/editor", "acme/second-surface", "indirect/app", "forkuser/editor", "clone/editor-copy"}
	if !reflect.DeepEqual(repos, wantOrder) {
		t.Fatalf("unexpected priority order:\n got: %v\nwant: %v", repos, wantOrder)
	}
	if ordered[3].Match.Risk.DedupReason != "duplicate_module:owner/editor" {
		t.Fatalf("expected duplicate_module reason, got %q", ordered[3].Match.Risk.DedupReason)
	}
	if !strings.HasPrefix(ordered[4].Match.Risk.DedupReason, "clone_jaccard:owner/editor:") {
		t.Fatalf("expected clone_jaccard reason, got %q", ordered[4].Match.Risk.DedupReason)
	}
}

func TestStaticRiskDistinctFromConfirmedVerdicts(t *testing.T) {
	digest := strings.Repeat("a", 64)
	deps := strings.Repeat("b", 64)
	pass := attempt{Status: "pass", Artifact: digest, Installed: digest, Dependencies: deps, Tests: 5}
	failAttempt := attempt{Status: "fail", Failure: "TestX failed", Artifact: digest, Installed: digest, Dependencies: deps}

	// High static risk with passing tests is STILL a confirmed pass (exit 0).
	highRiskPass := evidence{
		StaticRisk: &goStaticRisk{Level: "high", Score: 15.0, MatchedChanges: []string{"example.com/lib.Screen.SetPointerShape"}},
		Base:       []attempt{pass},
		Candidate:  []attempt{pass},
	}
	if v, reason := highRiskPass.verdict(); v != "pass" || reason != "" {
		t.Fatalf("high static risk altered pass verdict: %s %s", v, reason)
	}
	resPass := result{Consumers: []finding{{Verdict: "pass", StaticRisk: highRiskPass.StaticRisk}}}
	if code := resPass.exitCode(); code != 0 {
		t.Fatalf("high static risk pass exited %d, want 0", code)
	}

	// Zero static risk with passing base and failing candidate is STILL a confirmed regression (exit 1).
	noRiskRegression := evidence{
		StaticRisk: &goStaticRisk{Level: "none", Score: 0},
		Base:       []attempt{pass},
		Candidate:  []attempt{failAttempt},
	}
	if v, reason := noRiskRegression.verdict(); v != "regression" || reason != "candidate_failed" {
		t.Fatalf("zero static risk suppressed confirmed regression: %s %s", v, reason)
	}
	resReg := result{Consumers: []finding{{Verdict: "regression", StaticRisk: noRiskRegression.StaticRisk}}}
	if code := resReg.exitCode(); code != 1 {
		t.Fatalf("confirmed regression exited %d, want 1", code)
	}

	// boundedReport compacts static_risk and preserves verdict/failure within 32 KiB.
	huge := evidence{
		StaticRisk: &goStaticRisk{
			Level:          "high",
			Score:          12.5,
			MatchedChanges: slices.Repeat([]string{strings.Repeat("x", 250)}, 25),
		},
		Base:      []attempt{pass},
		Candidate: []attempt{failAttempt},
	}
	bounded := boundedReport(huge)
	data, err := json.Marshal(bounded)
	if err != nil || len(data) > 32<<10 {
		t.Fatalf("boundedReport exceeded 32 KiB: len=%d err=%v", len(data), err)
	}
	rep := bounded["report"].(evidence)
	if rep.StaticRisk == nil || len(rep.StaticRisk.MatchedChanges) != 10 || len(rep.StaticRisk.MatchedChanges[0]) != 200 {
		t.Fatalf("expected compacted static risk, got %+v", rep.StaticRisk)
	}
}

func TestGoCheckLocalPrioritizationEndToEnd(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")

	initRepo := func(files map[string]string, origin string) string {
		t.Helper()
		dir := t.TempDir()
		for _, args := range [][]string{{"init", "-q", "-b", "main"}} {
			if _, err := git(t.Context(), dir, nil, args...); err != nil {
				t.Fatal(err)
			}
		}
		if origin != "" {
			if _, err := git(t.Context(), dir, nil, "remote", "add", "origin", origin); err != nil {
				t.Fatal(err)
			}
		}
		for name, body := range files {
			full := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := git(t.Context(), dir, nil, "add", "."); err != nil {
			t.Fatal(err)
		}
		if _, err := git(t.Context(), dir, nil, "commit", "-q", "-m", "init"); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	producer := initRepo(map[string]string{
		"go.mod":    "module github.com/acme/term\n\ngo 1.26\n",
		"screen.go": "package term\n\ntype Screen interface {\n\tShow()\n}\n",
	}, "git@github.com:acme/term.git")

	// Add a breaking interface method in the producer working tree.
	if err := os.WriteFile(filepath.Join(producer, "screen.go"), []byte("package term\n\ntype Screen interface {\n\tShow()\n\tSetPointerShape(int)\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	ciOnlyWorkflow := "name: Commitkin\njobs:\n  downstream:\n    runs-on: ubuntu-latest\n    steps:\n      - run: custom\n"

	// Consumer A (alphabetically first) does NOT reference Screen.
	consumerA := initRepo(map[string]string{
		".github/workflows/commitkin-compatibility.yml": ciOnlyWorkflow,
		"go.mod":      "module github.com/acme/aaa-indirect\n\ngo 1.26\n\nrequire github.com/acme/term v1.0.0\n",
		"app.go":      "package app\nfunc Keep() int { return 1 }\n",
		"app_test.go": "package app\nimport \"testing\"\nfunc TestKeep(t *testing.T) {}\n",
	}, "")

	// Consumer Z (alphabetically second) directly implements term.Screen!
	consumerZ := initRepo(map[string]string{
		".github/workflows/commitkin-compatibility.yml": ciOnlyWorkflow,
		"go.mod":         "module github.com/acme/zzz-editor\n\ngo 1.26\n\nrequire github.com/acme/term v1.0.0\n",
		"sim.go":         "package editor\nimport \"github.com/acme/term\"\ntype Sim struct{}\nfunc (*Sim) Show() {}\nvar _ term.Screen = (*Sim)(nil)\n",
		"sim_test.go":    "package editor\nimport \"testing\"\nfunc TestSim(t *testing.T) {}\n",
		"other/other.go": "package other\nfunc Ping() {}\n",
	}, "")

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ecosystem":"go","package":"github.com/acme/term","manifest":"go.mod","default_branch":"main","consumers":[`+
			`{"repository":"acme/aaa-indirect","default_branch":"main","lockfile":"go.mod","command":["go","test","./..."]},`+
			`{"repository":"acme/zzz-editor","default_branch":"main","lockfile":"go.mod","command":["go","test","./..."]}`+
			`],"gaps":[]}`)
	}))
	defer api.Close()

	bin := filepath.Join(t.TempDir(), "commitkin")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}

	t.Setenv("GIT_CONFIG_COUNT", "3")
	repos := [][2]string{
		{"acme/term", producer},
		{"acme/aaa-indirect", consumerA},
		{"acme/zzz-editor", consumerZ},
	}
	for i, pair := range repos {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), "url.file://"+pair[1]+".insteadOf")
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), repoURL(pair[0], true))
	}
	saveTestLogin(t, api.URL)

	runCheck := func(args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"check"}, args...)...)
		cmd.Dir = producer
		var out strings.Builder
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), out.String()
	}

	code, out := runCheck()
	var doc result
	if code != 2 || json.Unmarshal([]byte(out), &doc) != nil {
		t.Fatalf("unexpected check output: code=%d out=%s", code, out)
	}
	if doc.APIChanges == nil || len(doc.APIChanges.Changes) != 1 || doc.APIChanges.Changes[0].Symbol != "github.com/acme/term.Screen.SetPointerShape" {
		t.Fatalf("unexpected APIChanges: %+v", doc.APIChanges)
	}
	if len(doc.Consumers) != 2 {
		t.Fatalf("expected both consumers preserved, got %d", len(doc.Consumers))
	}
	// zzz-editor must be prioritized ahead of aaa-indirect despite alphabetical order.
	if doc.Consumers[0].Repository != "acme/zzz-editor" || doc.Consumers[1].Repository != "acme/aaa-indirect" {
		t.Fatalf("expected zzz-editor prioritized before aaa-indirect, got %+v", doc.Consumers)
	}
	if doc.Consumers[0].StaticRisk == nil || doc.Consumers[0].StaticRisk.Level != "high" || doc.Consumers[0].StaticRisk.PriorityRank != 1 {
		t.Fatalf("unexpected static risk on first consumer: %+v", doc.Consumers[0].StaticRisk)
	}
	if doc.Consumers[1].StaticRisk == nil || doc.Consumers[1].StaticRisk.Level != "none" || doc.Consumers[1].StaticRisk.PriorityRank != 2 {
		t.Fatalf("unexpected static risk on second consumer: %+v", doc.Consumers[1].StaticRisk)
	}
	// Neither consumer is falsely reported as a confirmed regression just because static risk is high.
	if doc.Consumers[0].Verdict == "regression" || doc.Consumers[1].Verdict == "regression" {
		t.Fatalf("static risk must not create regression verdict: %+v", doc.Consumers)
	}

	_, humanOut := runCheck("--human")
	if !strings.Contains(humanOut, "Static Go API diff (github.com/acme/term)") ||
		!strings.Contains(humanOut, "Static risk: high (rank #1") ||
		!strings.Contains(humanOut, "github.com/acme/term.Screen.SetPointerShape") {
		t.Fatalf("unexpected human output:\n%s", humanOut)
	}
}
