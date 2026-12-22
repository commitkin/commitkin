package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type repairPlan struct {
	Attempts int    `json:"attempts_per_condition"`
	Mode     string `json:"mode"`
	GuideSHA string `json:"guide_sha256,omitempty"`
	guide    []byte
}

type releaseSession struct {
	release *releaseReport
	index   int
	input   *releaseInput
}

func (s *releaseSession) save(report *migrationReport) error {
	row := &s.release.Results[s.index]
	*row = report.releaseResult(row.Name, s.release.Plan)
	return s.release.save()
}

func (o migrateOptions) repairPlan(f *flag.FlagSet, replacement string) (*repairPlan, error) {
	var requested, emptyPath bool
	f.Visit(func(v *flag.Flag) {
		if (v.Name == "variation" || v.Name == "replacement") && v.Value.String() == "" {
			emptyPath = true
		}
		if v.Name != "config" {
			requested = true
		}
	})
	if !requested {
		return nil, nil
	}
	if o.agent != "codex" || !o.allow || o.count < 1 || o.count > 20 {
		return nil, errors.New("review all selected applications, then use --agent codex --allow-ai with 1-20 attempts per condition")
	}
	if emptyPath {
		return nil, errors.New("expected a migration guide path")
	}
	p := &repairPlan{Attempts: o.count, Mode: "original"}
	path := o.variation
	switch {
	case o.variation != "" && replacement != "":
		return nil, errors.New("choose either --variation or --replacement")
	case o.variation != "":
		p.Mode = "supplement"
	case replacement != "":
		p.Mode = "replacement"
		path = replacement
	default:
		return p, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("expected a nonempty migration guide")
	}
	p.guide, p.GuideSHA = data, checksum(data)
	return p, nil
}

// Freeze all probes before comparing guidance. A passing app can still own a
// protected probe that must never reach another application's agent.
func (p repairPlan) freeze(apps []releaseApp, inputs []releaseInput) error {
	probes := make(map[string]string)
	for i := range inputs {
		input := &inputs[i]
		if input.err != nil || input.scenario.Probe == "" {
			continue
		}
		if err := input.freeze(p.guide, apps[i].App != ""); err != nil {
			if p.guide != nil {
				return fmt.Errorf("cannot check shared guidance against %s's protected probe: %w", apps[i].Name, err)
			}
			input.err = err
			continue
		}
		probes[checksum(input.probe)] = apps[i].Name
	}
	if owner, ok := probes[p.GuideSHA]; ok {
		return fmt.Errorf("shared guidance matches the protected probe for %s", owner)
	}
	for i := range inputs {
		for name, file := range inputs[i].guidance {
			if owner, ok := probes[checksum(file.data)]; ok {
				return fmt.Errorf("guidance %q for %s matches the protected probe for %s", name, apps[i].Name, owner)
			}
		}
	}
	return nil
}

func (input *releaseInput) freeze(guide []byte, checkout bool) error {
	dir, err := os.OpenRoot(filepath.Dir(input.path))
	if err != nil {
		return err
	}
	defer dir.Close()
	s := input.scenario
	input.probe, err = dir.ReadFile(s.Probe)
	if err != nil {
		return err
	}
	if checkout && s.Target != "" && s.adapter() != nil {
		input.guidance, input.guidanceErr = s.readGuidance(dir, guide)
	}
	return nil
}

func (p repairPlan) preview(apps []releaseApp, inputs []releaseInput) {
	maximum := 0
	for i, app := range apps {
		s := inputs[i].scenario
		switch {
		case inputs[i].err != nil || app.App == "" || s.Target == "":
			fmt.Fprintln(os.Stderr, app.Name, "· no runnable scenario")
		case strings.TrimSpace(s.Model) == "":
			fmt.Fprintln(os.Stderr, app.Name, "· missing model")
		default:
			fmt.Fprintln(os.Stderr, app.Name, "· requested model", s.Model)
			maximum += p.Attempts
		}
	}
	if p.GuideSHA != "" {
		maximum *= 2
	}
	fmt.Fprintln(os.Stderr, "Maximum Codex attempts:", maximum)
}

func needsRepair(control measurement) bool {
	return len(control.Review) == 0 && (control.Verdict == "migration_failed" || control.Verdict == "behavior_changed")
}

type repairCounts struct {
	Requested  int `json:"requested"`
	Attempted  int `json:"attempted"`
	Verified   int `json:"verified"`
	Incomplete int `json:"incomplete"`
}

func (c repairCounts) String() string {
	return fmt.Sprintf("%d/%d verified · %d attempted · %d incomplete", c.Verified, c.Requested, c.Attempted, c.Incomplete)
}

type repairResults struct {
	Model      string                  `json:"requested_model"`
	Guidance   map[string]string       `json:"guidance_sha256"`
	Conditions map[string]repairCounts `json:"conditions"`
	Attempts   []repairAttempt         `json:"attempts"`
	Warnings   []string                `json:"warnings,omitempty"`
	Error      string                  `json:"error,omitempty"`
}

type repairAttempt struct {
	ID        string `json:"id"`
	Condition string `json:"condition"`
	Model     string `json:"actual_model"`
	Verdict   string `json:"verdict"`
}

func (r migrationReport) repairResults(plan *repairPlan) *repairResults {
	x := &repairResults{
		Model: r.Run.Scenario.Model, Guidance: r.Run.Guidance, Error: r.Error,
		Conditions: map[string]repairCounts{}, Attempts: []repairAttempt{},
	}
	requested := repairCounts{Requested: plan.Attempts, Incomplete: plan.Attempts}
	x.Conditions["original"] = requested
	if plan.GuideSHA != "" {
		x.Conditions["revised"] = requested
	}
	var missing, drift bool
	for _, a := range r.Attempts {
		v := a.Evidence.Verdict
		x.Attempts = append(x.Attempts, repairAttempt{a.ID, a.Condition, a.Model, v})
		missing = missing || a.Model == ""
		drift = drift || a.Model != "" && a.Model != x.Model
		c := x.Conditions[a.Condition]
		c.Attempted++
		if v != "inconclusive" {
			c.Incomplete--
		}
		if v == "verified" {
			c.Verified++
		}
		x.Conditions[a.Condition] = c
	}
	if missing {
		x.Warnings = append(x.Warnings, "Served model unreported for one or more attempts.")
	}
	if drift {
		x.Warnings = append(x.Warnings, "Served model differs from the requested model.")
	}
	for _, counts := range x.Conditions {
		if counts.Incomplete != 0 {
			x.Warnings = append(x.Warnings, "Incomplete evaluation. Some attempts are missing or inconclusive.")
			break
		}
	}
	return x
}

func (a repairAttempt) ServedModel() string {
	if a.Model == "" {
		return "unreported"
	}
	return a.Model
}

func (row releaseResult) RepairLabel() string {
	switch row.Status {
	case "verified":
		return "Unnecessary"
	case "dependency_conflict", "additional_upgrades_required":
		return "Blocked"
	case "not_run", "not_configured", "unsupported_configuration":
		return "Not run"
	default:
		return "Inconclusive"
	}
}
