package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/mod/sumdb/dirhash"
)

func migrationInstall(target string) error {
	if err := prepare(); err != nil {
		return err
	}
	graph, err := modules()
	if err != nil {
		return err
	}
	for _, m := range graph {
		if m.Path != target || m.Main || m.Replace != nil {
			continue
		}
		if m.Dir == "" || m.Sum == "" || m.GoModSum == "" {
			return errors.New("missing installed Go module or checksums")
		}
		hash, err := dirhash.HashDir(m.Dir, m.Path+"@"+m.Version, dirhash.Hash1)
		if err != nil {
			return err
		}
		if hash != m.Sum {
			return errors.New("installed module differs from go.sum")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{
			"go": strings.TrimPrefix(runtime.Version(), "go"), "version": m.Version, "integrity": m.Sum, "files": hash, "entry": m.Dir,
		})
	}
	return fmt.Errorf("expected the original module path %s", target)
}

func migrationTest(target string, packages []string) error {
	s, err := testSelection(append([]string{"go", "test"}, packages...))
	if err != nil {
		return err
	}
	c, err := s.eligible(target)
	if err != nil {
		return err
	}
	// A migration must preserve the whole selected suite, including packages
	// whose tests do not themselves depend on the upgraded module.
	dependent := c.roots
	c.roots = map[string]bool{}
	for _, p := range c.packages {
		if !p.DepOnly && p.ForTest == "" && len(p.Match) > 0 && p.Module != nil && p.Module.Main {
			c.roots[p.ImportPath] = true
		}
	}
	if len(c.roots) != len(packages) {
		return errors.New("expected one distinct application package for each go_test selection")
	}
	r, err := s.run(c)
	if err != nil {
		return err
	}
	if len(r.Failures) == 0 && !slices.ContainsFunc(r.passedIDs, func(id string) bool {
		path, _, _ := strings.Cut(id, " ")
		return dependent[path]
	}) {
		return errors.New("no passing Go test in a package that imports the target")
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Passed, Failures []string
		Skipped          int
	}{r.passedIDs, r.Failures, r.skipped})
}

func migrationProbe() error {
	f, err := manifest()
	if err != nil {
		return err
	}
	s := selection{tests: []string{"-run=^TestCommitkinWorkflow$"}, packages: []string{"."}}
	root := f.Module.Mod.Path
	r, err := s.run(coverage{roots: map[string]bool{root: true}})
	if err != nil {
		return err
	}
	if len(r.Failures) != 0 || r.skipped != 0 || len(r.passedIDs) != 1 || r.passedIDs[0] != root+" TestCommitkinWorkflow" {
		return fmt.Errorf("expected one passing TestCommitkinWorkflow, failures %v", r.Failures)
	}
	return nil
}
