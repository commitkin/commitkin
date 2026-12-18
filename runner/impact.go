package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

type coverageGap struct {
	Repository string `json:"repository"`
	Lockfile   string `json:"lockfile"`
	Reason     string `json:"reason"`
}

type impactTarget struct {
	consumer
	Check string `json:"check"`
}

type impactSummary struct {
	EligibleApps       int  `json:"eligible_apps"`
	EligibleTargets    int  `json:"eligible_targets"`
	UnavailableTargets *int `json:"unavailable_targets"`
}

type impactReport struct {
	Version   int    `json:"version"`
	Status    string `json:"status"`
	Producer  string `json:"producer,omitempty"`
	Selection string `json:"consumer,omitempty"`
	*impactScope
	Error string `json:"error,omitempty"`
}

// A failed lookup has no scope, even when the response contained some valid rows.
type impactScope struct {
	packageFields
	Branch    string         `json:"default_branch"`
	Summary   impactSummary  `json:"summary"`
	Consumers []impactTarget `json:"consumers"`
	Gaps      []coverageGap  `json:"gaps"`
	Unknowns  []string       `json:"unknowns"`
}

var gapReasons = map[string]string{
	"discovered":             "test command needs verification",
	"verifying":              "verification in progress",
	"setup_failed":           "setup failed, review the verification logs",
	"unsupported_dependency": "dependency setup prevents verification",
}

func (d discovery) impactScope(selection string) (*impactScope, error) {
	invalid := errors.New("invalid consumer discovery response")
	eco, ok := ecosystems[d.Ecosystem]
	if !ok || d.Package == "" || d.Manifest == "" {
		return nil, invalid
	}
	scope := &impactScope{
		packageFields: d.packageFields, Branch: d.Branch,
		Consumers: []impactTarget{}, Gaps: d.Gaps,
		Unknowns: []string{"code_path_coverage", "runtime_readiness", "breakage"},
	}
	if d.Gaps == nil {
		scope.Unknowns = append(scope.Unknowns, "setup_gaps")
	} else {
		scope.Summary.UnavailableTargets = new(len(d.Gaps))
	}
	// A repository can have multiple lockfiles. Each can occur only once across both lists.
	seen := make(map[[2]string]bool)
	accept := func(repo, lockfile string) bool {
		key := [2]string{strings.ToLower(repo), lockfile}
		if !validRepo(repo) || selection != "" && !strings.EqualFold(repo, selection) || lockfile == "" || seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	apps := make(map[string]bool)
	missingBranch := d.Branch == ""
	for _, c := range d.Consumers {
		if !accept(c.Repository, c.Lockfile) || len(c.Command) == 0 || c.Command[0] == "" ||
			len(eco.frameworks) > 0 && !slices.Contains(eco.frameworks, c.Framework) {
			return nil, invalid
		}
		missingBranch = missingBranch || c.Branch == ""
		apps[strings.ToLower(c.Repository)] = true
		scope.Consumers = append(scope.Consumers, impactTarget{c, "commitkin check --consumer " + c.Repository})
	}
	for _, g := range scope.Gaps {
		if !accept(g.Repository, g.Lockfile) || gapReasons[g.Reason] == "" {
			return nil, invalid
		}
	}
	if missingBranch {
		scope.Unknowns = append(scope.Unknowns, "default_branch")
	}
	slices.SortFunc(scope.Consumers, func(a, b impactTarget) int {
		if a.Repository != b.Repository {
			return strings.Compare(a.Repository, b.Repository)
		}
		return strings.Compare(a.Lockfile, b.Lockfile)
	})
	slices.SortFunc(scope.Gaps, func(a, b coverageGap) int {
		if a.Repository != b.Repository {
			return strings.Compare(a.Repository, b.Repository)
		}
		return strings.Compare(a.Lockfile, b.Lockfile)
	})
	scope.Summary.EligibleApps = len(apps)
	scope.Summary.EligibleTargets = len(scope.Consumers)
	return scope, nil
}

func reportImpact(d discovery, selection string, human bool, err error) int {
	r := impactReport{Version: 1, Producer: d.producer}
	if validRepo(selection) {
		r.Selection = selection
	}
	if err == nil {
		r.impactScope, err = d.impactScope(selection)
	}
	switch {
	case err != nil:
		r.Status, r.Error = "failed", err.Error()
	case len(r.Consumers) == 0 && len(r.Gaps) == 0:
		r.Status = "empty"
	case len(r.Consumers) == 0:
		r.Status = "unavailable"
	case len(r.Gaps) > 0 || r.Gaps == nil || slices.Contains(r.Unknowns, "default_branch"):
		r.Status = "partial"
	default:
		r.Status = "available"
	}
	if human {
		r.printHuman()
	} else if json.NewEncoder(os.Stdout).Encode(r) != nil {
		return 2
	}
	if r.Status != "available" {
		return 2
	}
	return 0
}

func (r impactReport) printHuman() {
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, r.Error)
		return
	}
	fmt.Printf("%s · %s %q (%q)", r.Producer, r.Ecosystem, r.Package, r.Manifest)
	if r.Selection != "" {
		fmt.Printf(" for %s", r.Selection)
	}
	fmt.Printf(" — %s\nEligible apps %d · test targets %d", r.Status, r.Summary.EligibleApps, r.Summary.EligibleTargets)
	if r.Gaps != nil {
		fmt.Printf(" · visible gaps %d", len(r.Gaps))
	}
	fmt.Println()
	for _, c := range r.Consumers {
		fmt.Printf("  %s (%q)", c.Repository, c.Lockfile)
		if c.Framework != "" {
			fmt.Printf(" %q", c.Framework)
		}
		fmt.Printf(" %q → %s\n", strings.Join(c.Command, " "), c.Check)
	}
	for _, g := range r.Gaps {
		fmt.Printf("  %s (%q) — %s\n", g.Repository, g.Lockfile, gapReasons[g.Reason])
	}
	if r.Status == "empty" {
		fmt.Println("No verified consumers visible for this selection. Check app access and verification.")
	}
	fmt.Println("No tests run. Still unknown —", strings.ReplaceAll(strings.Join(r.Unknowns, ", "), "_", " ")+".")
}
