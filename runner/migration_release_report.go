package main

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"path/filepath"
	"strings"
)

//go:embed assets/release.html
var releaseHTML string

func (r *releaseReport) summarize() {
	r.Counts = map[string]int{}
	for _, row := range r.Results {
		r.Counts[row.Status]++
	}
	switch {
	case r.Counts["behavior_changed"] > 0:
		r.Verdict = "behavior_changed"
	case r.Counts["migration_failed"] > 0:
		r.Verdict = "migration_failed"
	case len(r.Results) > 0 && r.Counts["verified"] == len(r.Results):
		r.Verdict = "verified"
	default:
		r.Verdict = "inconclusive"
	}
}

func (r *releaseReport) save() error {
	r.summarize()
	if err := saveJSON(filepath.Join(filepath.Dir(r.HTML), "release.json"), r); err != nil {
		return err
	}
	view, err := reportTemplate(releaseHTML, template.FuncMap{"join": strings.Join})
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err = view.Execute(&out, r); err != nil {
		return err
	}
	return saveSnapshot(r.HTML, out.Bytes())
}

func (r releaseReport) summary() {
	fmt.Printf("%s → %s · %s · %s\n", r.Config.Package, r.Config.To, r.Verdict, r.ID)
	for _, row := range r.Results {
		fmt.Print(row.Name)
		if row.From != "" {
			fmt.Print(" · from ", row.From)
		}
		fmt.Printf("  %s  %s\n", row.Status, row.RunID)
		if row.Reason != "" {
			fmt.Println(" ", row.Reason)
		}
		for _, b := range row.Blockers {
			fmt.Printf("  %s requires %s %s (%s)\n", b.Parent, r.Config.Package, b.Requirement, b.Kind)
		}
		for _, name := range row.Changed {
			fmt.Println("  Changed workflow", name)
		}
	}
	fmt.Printf("%d/%d applications verified\n%s\n", r.Counts["verified"], len(r.Results), r.HTML)
}

func loadRelease(store, id string) (releaseReport, error) {
	var r releaseReport
	if !runPattern.MatchString(id) {
		return r, errors.New("invalid release ID")
	}
	dir := filepath.Join(store, "releases", id)
	if err := loadJSON(filepath.Join(dir, "release.json"), &r); err != nil {
		return r, err
	}
	if r.ID != id || r.Version != 1 || len(r.Results) != len(r.Config.Apps) {
		return r, errors.New("invalid release evidence")
	}
	if err := r.Config.validate(); err != nil {
		return r, err
	}
	for i, row := range r.Results {
		if row.Name != r.Config.Apps[i].Name || (row.RunID != "" && !runPattern.MatchString(row.RunID)) {
			return r, errors.New("invalid application evidence")
		}
	}
	r.summarize()
	r.HTML = filepath.Join(dir, "report.html")
	return r, nil
}

type releaseDifference struct {
	Name      string         `json:"name"`
	Before    *releaseResult `json:"before"`
	After     *releaseResult `json:"after"`
	Migration any            `json:"migration,omitempty"`
}

func compareReleases(store, left, right string) (any, error) {
	a, err := loadRelease(store, left)
	if err != nil {
		return nil, err
	}
	b, err := loadRelease(store, right)
	if err != nil {
		return nil, err
	}
	if a.Config.Package != b.Config.Package || a.Config.Ecosystem != b.Config.Ecosystem {
		return nil, errors.New("select releases of the same package and ecosystem")
	}
	rows := map[string]*releaseDifference{}
	for _, v := range a.Results {
		rows[v.Name] = &releaseDifference{Name: v.Name, Before: &v}
	}
	for _, v := range b.Results {
		row := rows[v.Name]
		if row == nil {
			row = &releaseDifference{Name: v.Name}
			rows[v.Name] = row
		}
		row.After = &v
		if row.Before != nil && row.Before.RunID != "" && v.RunID != "" {
			row.Migration, err = compareMigrations(store, row.Before.RunID, v.RunID)
			if err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{"version": 1, "left": left, "right": right, "before": a.Config, "after": b.Config, "applications": rows}, nil
}
