package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"slices"
	"strings"
)

func countLabel(n int, singular string) string {
	if n != 1 {
		singular += "s"
	}
	return fmt.Sprintf("%d %s", n, singular)
}

func (r migrationReport) summary() {
	fmt.Printf("%s → %s · %s · %s\n", r.Run.Scenario.Package, r.Run.Scenario.To, r.Verdict, r.Run.ID)
	if r.Error != "" {
		fmt.Println(r.Error)
	}
	if r.Control != nil {
		fmt.Printf("Upgrade only  %s  %s passed\n", r.Control.Verdict, countLabel(len(r.Control.Passed), "test"))
	}
	totals := r.totals()
	for _, condition := range slices.Sorted(maps.Keys(totals)) {
		t := totals[condition]
		fmt.Printf("%s  %d/%d verified\n", condition, t.Verified, t.Attempts)
	}
	for _, a := range r.Attempts {
		fmt.Printf("%s  %s  %s  %s\n", a.ID, a.Condition, a.Evidence.Verdict, a.Evidence.Reason)
		for _, reason := range a.Evidence.Review {
			fmt.Println("  Review", reason)
		}
		if a.Evidence.Types != nil && a.Evidence.Types.Diagnostics != "" {
			fmt.Println("  TypeScript check failed")
		}
		for _, name := range a.Evidence.Changed {
			fmt.Println("  Changed workflow", name)
		}
	}
	fmt.Println(r.HTML)
}

func openMigration(ctx context.Context, path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	opener := "xdg-open"
	if goruntime.GOOS == "darwin" {
		opener = "open"
	}
	return exec.CommandContext(ctx, opener, path).Run()
}

type migrationTotals struct {
	Attempts  int            `json:"attempts"`
	Verified  int            `json:"verified"`
	Workflows map[string]int `json:"matched_observations"`
}

func (r migrationReport) totals() map[string]migrationTotals {
	totals := map[string]migrationTotals{}
	for _, a := range r.Attempts {
		t := totals[a.Condition]
		if t.Workflows == nil {
			t.Workflows = map[string]int{}
		}
		t.Attempts++
		if a.Evidence.Verdict == "verified" {
			t.Verified++
		}
		for k, want := range r.Run.Scenario.Expected {
			if v, ok := a.Evidence.Observed[k]; ok && reflect.DeepEqual(v, want) {
				t.Workflows[k]++
			}
		}
		totals[a.Condition] = t
	}
	return totals
}

func compareMigrations(store, left, right string) (any, error) {
	a, err := loadReport(store, left)
	if err != nil {
		return nil, err
	}
	b, err := loadReport(store, right)
	if err != nil {
		return nil, err
	}
	x, y := a.Run, b.Run
	x.ID, y.ID = "", ""
	x.Created = y.Created
	x.Scenario.Guidance = nil
	y.Scenario.Guidance = nil
	fields := func(v migrationRun) map[string]any {
		data, _ := json.Marshal(v)
		var obj map[string]any
		json.Unmarshal(data, &obj)
		return obj
	}
	l, r := fields(x), fields(y)
	changes := map[string][2]any{}
	keys := maps.Clone(l)
	maps.Copy(keys, r)
	for k := range keys {
		if !reflect.DeepEqual(l[k], r[k]) {
			changes[k] = [2]any{l[k], r[k]}
		}
	}
	return map[string]any{
		"version": 1, "left": left, "right": right, "changed_inputs": changes,
		"before": a.totals(), "after": b.totals(),
		"before_status": a.Verdict, "after_status": b.Verdict,
	}, nil
}

//go:embed assets/migration.html
var migrationHTML string

//go:generate cp ../app/assets/stylesheets/tokens.css assets/tokens.css
//go:embed assets/tokens.css
var migrationTokens string

type workflowRow struct {
	Name     string
	Expected any
	Observed any
	Present  bool
	Status   string
}

func (r migrationReport) workflowRows() []workflowRow {
	var rows []workflowRow
	for _, name := range slices.Sorted(maps.Keys(r.Run.Scenario.Expected)) {
		row := workflowRow{Name: name, Expected: r.Run.Scenario.Expected[name]}
		row.Observed, row.Present = r.Control.Observed[name]
		switch {
		case !row.Present:
			row.Status = "Unknown"
		case !reflect.DeepEqual(row.Observed, row.Expected):
			row.Status = "Changed"
		default:
			row.Status = "Matched"
		}
		rows = append(rows, row)
	}
	return rows
}

func (r migrationReport) render() error {
	return r.renderTo(r.HTML)
}

func (r migrationReport) renderTo(path string) error {
	patches := map[string]string{}
	messages := map[string]string{}
	for _, a := range r.Attempts {
		if a.Patch == "" {
			continue
		}
		if !attemptPattern.MatchString(a.ID) {
			return errors.New("invalid attempt ID")
		}
		patch, err := os.ReadFile(filepath.Join(filepath.Dir(r.HTML), a.ID, "change.patch"))
		if err != nil {
			return err
		}
		if checksum(patch) != a.Patch {
			return errors.New("patch changed")
		}
		patches[a.ID] = string(patch)
		if r.Run.Agent == "codex" {
			messages[a.ID], err = agentMessage(filepath.Join(filepath.Dir(r.HTML), a.ID, "events.jsonl"))
			if err != nil {
				return err
			}
		}
	}
	var amendment string
	if hash, ok := r.Run.Guidance["variation.md"]; ok {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(r.HTML), "guidance", "variation.md"))
		if err != nil || checksum(data) != hash {
			return errors.New("missing or changed guidance variation")
		}
		amendment = string(data)
	}
	funcs := template.FuncMap{
		"count":     countLabel,
		"tokens":    func() template.CSS { return template.CSS(migrationTokens) },
		"message":   func(id string) string { return messages[id] },
		"amendment": func() string { return amendment },
		"json": func(v any) (string, error) {
			data, err := json.MarshalIndent(v, "", "  ")
			return string(data), err
		},
		"label":     func(v string) string { return strings.ReplaceAll(v, "_", " ") },
		"totals":    r.totals,
		"workflows": r.workflowRows,
		"patch":     func(id string) string { return patches[id] },
	}
	view, err := template.New("report").Funcs(funcs).Parse(migrationHTML)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return view.Execute(f, r)
}

// The agent's account is optional context. Only independent measurements affect grading.
func agentMessage(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var message string
	for line := range bytes.Lines(data) {
		var e struct {
			Type string
			Item struct{ Type, Phase, Text string }
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "item.completed" && e.Item.Type == "agent_message" && e.Item.Phase == "final_answer" {
			message = e.Item.Text
		}
	}
	return message, nil
}
