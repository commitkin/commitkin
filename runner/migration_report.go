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
	ActualModels []*string      `json:"actual_models,omitempty"`
	Attempts     int            `json:"attempts"`
	Verified     int            `json:"verified"`
	Workflows    map[string]int `json:"matched_observations"`
}

func (r migrationReport) totals() map[string]migrationTotals {
	totals := map[string]migrationTotals{}
	for _, a := range r.Attempts {
		t := totals[a.Condition]
		if t.Workflows == nil {
			t.Workflows = map[string]int{}
		}
		if r.Run.Agent == "codex" {
			var model *string
			if a.Model != "" {
				model = &a.Model
			}
			t.ActualModels = append(t.ActualModels, model)
		}
		t.Attempts++
		if a.Evidence.Verdict == "verified" {
			t.Verified++
		}
		for k, want := range r.Run.Scenario.Expected {
			if v, ok := a.Evidence.Observed[k]; ok && equalObservation(v, want) {
				t.Workflows[k]++
			}
		}
		totals[a.Condition] = t
	}
	return totals
}

func (r migrationReport) comparisonInputs(totals map[string]migrationTotals) (map[string]json.RawMessage, error) {
	r.Run.Scenario.Guidance = nil // Guidance hashes already capture the contents of the local files.
	inputs := struct {
		migrationRun
		Models map[string][]*string `json:"actual_models,omitempty"`
	}{migrationRun: r.Run}
	if r.Run.Agent == "codex" {
		inputs.Models = make(map[string][]*string)
		for condition, t := range totals {
			inputs.Models[condition] = t.ActualModels
		}
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		return nil, err
	}
	// Keep nested observation numbers intact when comparing the scenario.
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	delete(fields, "id")
	delete(fields, "created")
	return fields, nil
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
	before, after := a.totals(), b.totals()
	l, err := a.comparisonInputs(before)
	if err != nil {
		return nil, err
	}
	r, err := b.comparisonInputs(after)
	if err != nil {
		return nil, err
	}
	changes := map[string][2]json.RawMessage{}
	keys := maps.Clone(l)
	maps.Copy(keys, r)
	for k := range keys {
		if !bytes.Equal(l[k], r[k]) {
			changes[k] = [2]json.RawMessage{l[k], r[k]}
		}
	}
	result := map[string]any{
		"version": 1, "left": left, "right": right, "changed_inputs": changes,
		"before": before, "after": after,
		"before_status": a.Verdict, "after_status": b.Verdict,
	}
	for field := range changes {
		if field != "guidance_sha256" && field != "replacement" {
			result["warning"] = "Other inputs changed. These results cannot isolate the effect of guidance."
			break
		}
	}
	return result, nil
}

//go:embed assets/migration.css
var migrationStyles string

func reportTemplate(body string, funcs template.FuncMap) (*template.Template, error) {
	funcs["count"] = countLabel
	funcs["tokens"] = func() template.CSS { return template.CSS(migrationTokens) }
	funcs["styles"] = func() template.CSS { return template.CSS(migrationStyles) }
	funcs["label"] = func(v string) string { return strings.ReplaceAll(v, "_", " ") }
	return template.New("report").Funcs(funcs).Parse(body)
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
		case !equalObservation(row.Observed, row.Expected):
			row.Status = "Changed"
		default:
			row.Status = "Matched"
		}
		rows = append(rows, row)
	}
	return rows
}

func (r migrationReport) render() error {
	return r.renderTo("")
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
		"message":   func(id string) string { return messages[id] },
		"amendment": func() string { return amendment },
		"json": func(v any) (string, error) {
			data, err := json.MarshalIndent(v, "", "  ")
			return string(data), err
		},
		"totals":    r.totals,
		"workflows": r.workflowRows,
		"patch":     func(id string) string { return patches[id] },
	}
	view, err := reportTemplate(migrationHTML, funcs)
	if err != nil {
		return err
	}
	if path == "" {
		var out bytes.Buffer
		if err := view.Execute(&out, r); err != nil {
			return err
		}
		return saveSnapshot(r.HTML, out.Bytes())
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
