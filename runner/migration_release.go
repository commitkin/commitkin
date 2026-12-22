package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const releaseUsage = `Usage:
  commitkin migrate release init --package NAME --to VERSION [--ecosystem npm] [--app NAME=DIR] [--scenario NAME=FILE] [--discover] [--config FILE]
  commitkin migrate release run [--config FILE]
  commitkin migrate release report RELEASE_ID [--open]
  commitkin migrate release compare FIRST_ID SECOND_ID

Repeat --app and --scenario or edit release.json to select apps. Omit a scenario
for npm or Ruby constraint inspection only. Only --discover contacts Commitkin.
Releases run locally without an agent. Use --human for a terminal summary.`

type releaseConfig struct {
	Version   int          `json:"version"`
	Ecosystem string       `json:"ecosystem"`
	Package   string       `json:"package"`
	To        string       `json:"to"`
	Apps      []releaseApp `json:"apps"`
}

type releaseApp struct {
	Name       string `json:"name"`
	Repository string `json:"repository,omitempty"`
	App        string `json:"app"`
	Scenario   string `json:"scenario"`
}

type releaseReport struct {
	Version int             `json:"version"`
	ID      string          `json:"id"`
	Created time.Time       `json:"created"`
	Config  releaseConfig   `json:"config"`
	Results []releaseResult `json:"results"`
	Counts  map[string]int  `json:"counts"`
	Verdict string          `json:"verdict"`
	HTML    string          `json:"html"`
}

type releaseResult struct {
	Name     string           `json:"name"`
	Revision string           `json:"revision,omitempty"`
	From     string           `json:"from,omitempty"`
	RunID    string           `json:"run_id,omitempty"`
	Status   string           `json:"status"`
	Reason   string           `json:"reason,omitempty"`
	Blockers []releaseBlocker `json:"blockers,omitempty"`
	Changed  []string         `json:"changed,omitempty"`
	Passed   int              `json:"passed"`
	Failures int              `json:"failures"`
}

func migrateRelease(ctx context.Context, client *http.Client, args []string) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(releaseUsage)
		return 0
	}
	config := releaseConfig{Version: 1, Apps: []releaseApp{}}
	var path string
	var discover bool
	var o migrateOptions
	f := flag.NewFlagSet("migrate release "+args[0], flag.ContinueOnError)
	f.Usage = func() { fmt.Fprintln(os.Stderr, releaseUsage) }
	if args[0] == "init" || args[0] == "run" {
		f.StringVar(&path, "config", "release.json", "release configuration")
	}
	if args[0] == "init" {
		f.StringVar(&config.Ecosystem, "ecosystem", "npm", "package ecosystem")
		f.StringVar(&config.Package, "package", "", "package name")
		f.StringVar(&config.To, "to", "", "exact target version")
		f.BoolVar(&discover, "discover", false, "list connected applications")
		f.Func("app", "NAME=DIR", config.addPath(false))
		f.Func("scenario", "NAME=FILE", config.addPath(true))
	}
	if err := f.Parse(o.arguments(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	store, err := migrationStore()
	if err != nil {
		return migrationOutput(nil, "", o.human, err)
	}
	switch {
	case args[0] == "init" && f.NArg() == 0:
		if discover {
			if err := config.discover(ctx, client); err != nil {
				return migrationOutput(nil, "", o.human, err)
			}
		}
		if err := config.validate(); err != nil {
			return migrationOutput(nil, "", o.human, err)
		}
		return migrationOutput(config, "verified", o.human, createJSON(path, config))
	case args[0] == "run" && f.NArg() == 0:
		var input releaseConfig
		if err = loadJSON(path, &input); err != nil {
			return migrationOutput(nil, "", o.human, err)
		}
		report, err := input.run(ctx, store, filepath.Dir(path))
		return migrationOutput(&report, report.Verdict, o.human, err)
	case args[0] == "report" && f.NArg() == 1:
		report, err := loadRelease(store, f.Arg(0))
		if err == nil && o.open {
			err = openMigration(ctx, report.HTML)
		}
		return migrationOutput(&report, report.Verdict, o.human, err)
	case args[0] == "compare" && f.NArg() == 2:
		comparison, err := compareReleases(store, f.Arg(0), f.Arg(1))
		return migrationOutput(comparison, "verified", o.human, err)
	default:
		return migrationOutput(nil, "", o.human, errors.New(releaseUsage))
	}
}

func (c *releaseConfig) app(name string) *releaseApp {
	for i := range c.Apps {
		if strings.EqualFold(c.Apps[i].Name, name) {
			return &c.Apps[i]
		}
	}
	c.Apps = append(c.Apps, releaseApp{Name: name})
	return &c.Apps[len(c.Apps)-1]
}

func (c *releaseConfig) addPath(scenario bool) func(string) error {
	return func(arg string) error {
		name, path, ok := strings.Cut(arg, "=")
		if !ok || name == "" || path == "" {
			return errors.New("expected NAME=PATH")
		}
		app := c.app(name)
		dest := &app.App
		if scenario {
			dest = &app.Scenario
		}
		if *dest != "" {
			return fmt.Errorf("duplicate path for %s", name)
		}
		absolute, err := filepath.Abs(path)
		if err == nil {
			*dest = absolute
		}
		return err
	}
}

func (c *releaseConfig) discover(ctx context.Context, client *http.Client) error {
	var d discovery
	if err := d.load(ctx, client, ""); err != nil {
		return err
	}
	scope, err := d.consumerScope("")
	if err != nil {
		return err
	}
	if c.Package != scope.Package || c.Ecosystem != scope.Ecosystem {
		return errors.New("release does not match the connected package")
	}
	for _, app := range scope.Consumers {
		c.app(app.Repository).Repository = app.Repository
	}
	for _, gap := range scope.Gaps {
		c.app(gap.Repository).Repository = gap.Repository
	}
	return nil
}

func (c releaseConfig) validate() error {
	if c.Version != 1 || c.Ecosystem == "" {
		return errors.New("expected a v1 release with an ecosystem")
	}
	seen := map[string]bool{}
	for _, app := range c.Apps {
		key := strings.ToLower(strings.TrimSpace(app.Name))
		if key == "" || seen[key] {
			return errors.New("release requires unique nonempty application names")
		}
		seen[key] = true
	}
	return (migrationScenario{Ecosystem: c.Ecosystem, Package: c.Package, To: c.To}).checkTarget()
}

func (c releaseConfig) run(ctx context.Context, store, dir string) (releaseReport, error) {
	var r releaseReport
	if err := c.validate(); err != nil {
		return r, err
	}
	if len(c.Apps) == 0 {
		return r, errors.New("add applications to the release configuration before running")
	}
	r = releaseReport{Version: 1, ID: strings.TrimPrefix(randomName(), "commitkin-"), Created: time.Now().UTC(), Config: c}
	path := filepath.Join(store, "releases", r.ID)
	r.HTML = filepath.Join(path, "report.html")
	if err := os.MkdirAll(path, 0700); err != nil {
		return r, err
	}
	for _, app := range c.Apps {
		r.Results = append(r.Results, releaseResult{Name: app.Name, Status: "not_run"})
	}
	if err := r.save(); err != nil {
		return r, err
	}
	fmt.Fprintln(os.Stderr, "Release", r.ID)
	for i, app := range c.Apps {
		if ctx.Err() != nil {
			break
		}
		fmt.Fprintln(os.Stderr, "Checking", app.Name)
		r.Results[i] = c.evaluateApp(ctx, store, dir, app)
		if err := r.save(); err != nil {
			return r, err
		}
	}
	return r, nil
}

func configPath(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

func (c releaseConfig) evaluateApp(ctx context.Context, store, dir string, app releaseApp) releaseResult {
	row := releaseResult{Name: app.Name}
	fail := func(status, reason string) releaseResult {
		row.Status, row.Reason = status, reason
		return row
	}
	if app.App == "" {
		return fail("not_configured", "Provide a local checkout. Discovery alone provides no test evidence.")
	}
	root := configPath(dir, app.App)
	if app.Repository != "" && !matchesCheckout(ctx, root, app.Repository) {
		return fail("unsupported_configuration", "Checkout does not match the selected repository")
	}
	if app.Scenario == "" {
		return c.inspectLock(ctx, root, row)
	}
	o := migrateOptions{app: root, scenario: configPath(dir, app.Scenario), upgradeOnly: true, count: 1}
	var s migrationScenario
	if err := loadJSON(o.scenario, &s); err != nil {
		return fail("unsupported_configuration", err.Error())
	}
	if s.Ecosystem == "" {
		s.Ecosystem = "npm"
	}
	if s.Package != c.Package || s.To != c.To || s.Ecosystem != c.Ecosystem || (app.Repository != "" && s.Repository != "" && !strings.EqualFold(app.Repository, s.Repository)) {
		return fail("unsupported_configuration", "Scenario does not match this release or application")
	}
	row.Revision = s.Revision
	if s.Target == "" && revisionPattern.MatchString(s.Revision) {
		return c.inspectLock(ctx, root, row)
	}
	report, err := o.executeScenario(ctx, store, s)
	if err != nil {
		if errors.Is(err, errImageUnavailable) || ctx.Err() != nil {
			return fail("setup_failed", err.Error())
		}
		return fail("unsupported_configuration", err.Error())
	}
	return report.releaseResult(row)
}

func (r *migrationReport) releaseResult(row releaseResult) releaseResult {
	row.RunID = r.Run.ID
	row.Status, row.Reason = r.Verdict, r.Error
	if len(r.Baselines) > 0 {
		row.From = r.Baselines[0].Installed.Version
	}
	if m := r.Control; m != nil {
		row.Changed = m.Changed
		row.Passed, row.Failures = len(m.Passed), len(m.Failures)
		if row.Reason == "" {
			row.Reason = m.Reason
		}
	} else if r.Verdict == "inconclusive" && r.Error != "" {
		if len(r.Baselines) > 0 && r.Baselines[len(r.Baselines)-1].Verdict == "inconclusive" {
			row.Reason = r.Baselines[len(r.Baselines)-1].Reason
		} else {
			row.Status = "setup_failed"
		}
	}
	return row
}
