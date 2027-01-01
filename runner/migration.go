package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

const migrateUsage = `Usage:
  commitkin migrate init [--ecosystem npm|python|php|go|rust|rubygems] --package NAME --to VERSION [--app DIR] [--scenario FILE] [--consumer OWNER/REPO]
  commitkin migrate run [--scenario FILE] [--app DIR] --upgrade-only
  commitkin migrate run [--scenario FILE] [--app DIR] --reference SHA
  commitkin migrate run [--scenario FILE] [--app DIR] --agent codex --allow-ai [--attempts N] [--variation FILE]
  commitkin migrate report [--html FILE] RUN_ID [--open]
  commitkin migrate verify ATTEMPT_ID
  commitkin migrate compare RUN_ID RUN_ID
  commitkin migrate release --help

Local, committed standalone npm (Vitest), Python (pytest), PHP (PHPUnit), Go (go test), Rust (Cargo) or Ruby (Minitest) apps. Review the scenario and pinned
source before running. Setup downloads dependencies. Only --agent codex with
--allow-ai sends work to your configured provider. Add --human for text output.
Exit 0 verified, 1 migration failure or changed behavior, 2 incomplete or review.`

type migrationRun struct {
	Version      int               `json:"version"`
	ID           string            `json:"id"`
	Created      time.Time         `json:"created"`
	CLI          string            `json:"cli"`
	Scenario     migrationScenario `json:"scenario"`
	Source       string            `json:"source_sha256"`
	Target       string            `json:"dependencies_sha256"`
	Probe        string            `json:"probe_sha256"`
	Guidance     map[string]string `json:"guidance_sha256"`
	Prompt       string            `json:"prompt,omitempty"`
	Image        string            `json:"image"`
	Platform     string            `json:"platform"`
	Changes      []string          `json:"dependency_changes"`
	Agent        string            `json:"agent"`
	AgentVersion string            `json:"agent_version,omitempty"`
	Replacement  bool              `json:"replacement,omitempty"`
	Count        int               `json:"requested_attempts"`
	Reference    string            `json:"reference,omitempty"`
}

type migrationAttempt struct {
	Version   int            `json:"version"`
	ID        string         `json:"id"`
	Condition string         `json:"condition"`
	Source    string         `json:"submission_sha256,omitempty"`
	Patch     string         `json:"patch_sha256,omitempty"`
	Seconds   float64        `json:"seconds"`
	Model     string         `json:"actual_model,omitempty"`
	Usage     map[string]any `json:"usage,omitempty"`
	Error     string         `json:"error,omitempty"`
	Evidence  measurement    `json:"evidence"`
}

type migrationReport struct {
	Run       migrationRun       `json:"run"`
	Baselines []measurement      `json:"baselines"`
	Control   *measurement       `json:"upgrade_only,omitempty"`
	Attempts  []migrationAttempt `json:"attempts"`
	Verdict   string             `json:"verdict"`
	Error     string             `json:"error,omitempty"`
	HTML      string             `json:"html"`
}

type migrateOptions struct {
	ecosystem, scenario, app, agent, reference, variation, pkg, to, consumer, html string
	count                                                                          int
	upgradeOnly, allow, human, open                                                bool
}

func migrationStore() (string, error) {
	if dir := os.Getenv("COMMITKIN_MIGRATIONS"); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".commitkin", "migrations"), err
}

func (o *migrateOptions) agentFlags(f *flag.FlagSet) {
	f.StringVar(&o.agent, "agent", "", "native agent (codex)")
	f.BoolVar(&o.allow, "allow-ai", false, "authorize sending reviewed source and guidance to Codex")
	f.IntVar(&o.count, "attempts", 1, "fresh attempts per condition (1-20)")
	f.StringVar(&o.variation, "variation", "", "additional guidance for paired attempts")
}

// Reports accept --open and --human after the ID as well as before it.
func (o *migrateOptions) arguments(args []string) []string {
	var rest []string
	for _, arg := range args[1:] {
		switch {
		case arg == "--human":
			o.human = true
		case args[0] == "report" && arg == "--open":
			o.open = true
		default:
			rest = append(rest, arg)
		}
	}
	return rest
}

func matchesCheckout(ctx context.Context, dir, repository string) bool {
	origin, err := git(ctx, dir, nil, "remote", "get-url", "origin")
	if err != nil {
		return false
	}
	name, _, err := remoteName(strings.TrimSpace(string(origin)))
	return err == nil && strings.EqualFold(name, repository)
}

func migrate(ctx context.Context, client *http.Client, args []string) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(migrateUsage)
		return 0
	}
	if args[0] == "release" {
		return migrateRelease(localOutput(ctx, true), client, args[1:])
	}
	var o migrateOptions
	f := flag.NewFlagSet("migrate "+args[0], flag.ContinueOnError)
	f.Usage = func() { fmt.Fprintln(f.Output(), migrateUsage); f.PrintDefaults() }
	f.BoolVar(&o.human, "human", false, "readable summary")
	switch args[0] {
	case "init", "run":
		f.StringVar(&o.scenario, "scenario", "migration.json", "scenario file")
		f.StringVar(&o.app, "app", ".", "application checkout")
		if args[0] == "init" {
			f.StringVar(&o.ecosystem, "ecosystem", "", "npm (default), python, php, go, rust or rubygems")
			f.StringVar(&o.pkg, "package", "", "package name")
			f.StringVar(&o.to, "to", "", "exact target version")
			f.StringVar(&o.consumer, "consumer", "", "select a connected application from a producer checkout")
		} else {
			f.BoolVar(&o.upgradeOnly, "upgrade-only", false, "measure the dependency change without an agent or patch")
			f.StringVar(&o.reference, "reference", "", "verify a local commit instead of invoking Codex")
			o.agentFlags(f)
		}
	case "report":
		f.StringVar(&o.html, "html", "", "render a new private HTML copy")
		f.BoolVar(&o.open, "open", false, "open the local report")
	case "verify", "compare":
	default:
		fmt.Fprintln(os.Stderr, migrateUsage)
		return 2
	}
	ids := o.arguments(args)
	if err := f.Parse(ids); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	ctx = localOutput(ctx, true)
	dir, err := migrationStore()
	var result any
	verdict := "verified"
	if err == nil {
		switch {
		case args[0] == "init" && f.NArg() == 0:
			result, err = o.init(ctx, client)
		case args[0] == "run" && f.NArg() == 0:
			var report *migrationReport
			report, err = o.execute(ctx, dir)
			if report != nil {
				result = report
				verdict = report.Verdict
			}
		case args[0] == "verify" && f.NArg() == 1:
			var check measurement
			check, err = replayMigration(ctx, dir, f.Arg(0))
			result = check
			verdict = check.Verdict
		case args[0] == "report" && f.NArg() == 1:
			var report migrationReport
			report, err = loadReport(dir, f.Arg(0))
			if err == nil && o.html != "" {
				err = report.renderTo(o.html)
				report.HTML = o.html
			}
			if err == nil && o.open {
				err = openMigration(ctx, report.HTML)
			}
			if err == nil {
				verdict = report.Verdict
				result = &report
			}
		case args[0] == "compare" && f.NArg() == 2:
			result, err = compareMigrations(dir, f.Arg(0), f.Arg(1))
		default:
			err = errors.New(migrateUsage)
		}
	}
	return migrationOutput(result, verdict, o.human, err)
}

func migrationOutput(result any, verdict string, human bool, err error) int {
	if err != nil {
		verdict = "inconclusive"
		result = map[string]any{"version": 1, "error": err.Error()}
	}
	if r, ok := result.(interface{ summary() }); human && ok {
		r.summary()
	} else {
		encoder := json.NewEncoder(os.Stdout)
		if human {
			encoder.SetIndent("", "  ")
		}
		if encoder.Encode(result) != nil {
			return 2
		}
	}
	switch verdict {
	case "verified":
		return 0
	case "migration_failed", "behavior_changed":
		return 1
	default:
		return 2
	}
}

func (o migrateOptions) init(ctx context.Context, client *http.Client) (migrationScenario, error) {
	s := migrationScenario{
		Version: 1, Package: o.pkg, To: o.to, Ecosystem: o.ecosystem, Model: "gpt-6.2-sol",
		Target: "target", Expected: observations{},
	}
	if o.consumer != "" {
		var d discovery
		if err := d.load(ctx, client, o.consumer); err != nil {
			return s, err
		}
		scope, err := d.consumerScope(o.consumer)
		if err != nil {
			return s, err
		}
		if s.Ecosystem != "" && s.Ecosystem != scope.Ecosystem {
			return s, errors.New("consumer ecosystem does not match --ecosystem")
		}
		s.Ecosystem = scope.Ecosystem
		adapter := s.adapter()
		if adapter == nil || len(scope.Consumers) != 1 ||
			!adapter.config().accepts(scope.Consumers[0].consumer) || o.pkg != "" && o.pkg != d.Package {
			return s, errors.New("select one standalone npm/Vitest, Python/pytest, PHP/PHPUnit, Go/go test, Rust/Cargo or Ruby/Minitest consumer with a supported lockfile")
		}
		if !matchesCheckout(ctx, o.app, o.consumer) {
			return s, errors.New("--app must point to the selected consumer checkout")
		}
		s.Repository = o.consumer
		s.Package = d.Package
	}
	if s.Ecosystem == "" {
		s.Ecosystem = "npm"
	}
	if err := s.checkTarget(); err != nil {
		return s, err
	}
	rev, err := git(ctx, o.app, nil, "rev-parse", "HEAD")
	if err != nil {
		return s, err
	}
	s.Revision = strings.TrimSpace(string(rev))
	source, err := readMigrationSource(ctx, o.app, s.Revision)
	if err != nil {
		return s, err
	}
	if err = s.configure(source); err != nil {
		return s, err
	}
	return s, createJSON(o.scenario, s)
}

func (o migrateOptions) validate(s migrationScenario) error {
	if err := s.checkTarget(); err != nil {
		return err
	}
	if s.Version != 1 ||
		s.Probe == "" || len(s.Expected) == 0 || len(s.tests()) == 0 || s.Target == "" || s.Image == "" {
		return errors.New("complete the v1 scenario including target, tests, protected probe and expected observations")
	}
	if o.upgradeOnly {
		if o.reference != "" || o.agent != "" || o.allow || o.count != 1 || o.variation != "" {
			return errors.New("use --upgrade-only without reference or agent options")
		}
	} else if o.reference != "" {
		if o.agent != "" || o.allow || o.count != 1 || o.variation != "" || !revisionPattern.MatchString(o.reference) {
			return errors.New("use --reference SHA alone for a reference check")
		}
	} else if o.agent != "codex" || !o.allow || s.Model == "" || o.count < 1 || o.count > 20 {
		return errors.New("review repository authorization, then specify --agent codex --allow-ai with 1-20 attempts, or use --reference SHA or --upgrade-only")
	}
	return nil
}

func (r *migrationRun) resolveImage(ctx context.Context) error {
	id, err := resolveImage(ctx, r.Scenario.Image)
	if err != nil {
		return err
	}
	_, platform := (runtime{}).localImage(ctx, id, "")
	if platform == "" {
		return errors.New("could not establish image platform")
	}
	r.Image, r.Platform = id, platform
	return nil
}

func (o migrateOptions) execute(ctx context.Context, store string) (*migrationReport, error) {
	var s migrationScenario
	if err := loadJSON(o.scenario, &s); err != nil {
		return nil, err
	}
	return o.executeScenario(ctx, store, s, nil)
}

func (o migrateOptions) executeScenario(ctx context.Context, store string, s migrationScenario, repairs *releaseSession) (*migrationReport, error) {
	if err := o.validate(s); err != nil {
		return nil, err
	}
	base, err := readMigrationSource(ctx, o.app, s.Revision)
	if err != nil {
		return nil, err
	}
	config := s.adapter().config()
	var packages []string
	if config.testPackage != nil {
		packages = s.discoveredTests(base)
	}
	for _, test := range s.tests() {
		_, ok := base[test]
		if config.testPackage != nil {
			ok = slices.Contains(packages, test)
		}
		if !ok || strings.HasPrefix(test, "-") {
			return nil, fmt.Errorf("missing or invalid original test %q", test)
		}
	}
	dir, err := os.OpenRoot(filepath.Dir(o.scenario))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var probe []byte
	if repairs != nil {
		probe = repairs.input.probe
	} else {
		probe, err = dir.ReadFile(s.Probe)
		if err != nil {
			return nil, err
		}
	}
	for path, file := range base {
		if bytes.Equal(file.data, probe) {
			return nil, fmt.Errorf("keep the protected probe outside the agent source (%s)", path)
		}
	}
	target := tree{}
	if revisionPattern.MatchString(s.Target) {
		ref, err := readMigrationSource(ctx, o.app, s.Target)
		if err != nil {
			return nil, err
		}
		if _, exists := ref[config.conflictingLock]; exists {
			return nil, fmt.Errorf("target contains conflicting %s", config.conflictingLock)
		}
		for _, p := range config.manifests {
			target[p] = ref[p]
		}
	} else {
		if config.conflictingLock != "" {
			if _, err := dir.Lstat(filepath.Join(s.Target, config.conflictingLock)); err == nil {
				return nil, fmt.Errorf("target contains conflicting %s", config.conflictingLock)
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		for _, p := range config.manifests {
			data, err := dir.ReadFile(filepath.Join(s.Target, p))
			if err != nil {
				return nil, err
			}
			target[p] = regularFile(data)
		}
	}
	changes, err := s.transition(base, target)
	if err != nil {
		return nil, err
	}
	input := migrationRun{
		Version: 1, ID: strings.TrimPrefix(randomName(), "commitkin-"), Created: time.Now().UTC(),
		CLI: version, Scenario: s, Source: base.digest(), Target: target.digest(), Probe: checksum(probe),
		Changes: changes, Count: o.count, Agent: o.agent, Reference: o.reference, Guidance: map[string]string{},
	}
	var reference tree
	files := tree{}
	if o.upgradeOnly {
		input.Agent = "upgrade_only"
		input.Count = 0
	} else if o.reference != "" {
		input.Agent = "reference"
		reference, err = readMigrationSource(ctx, o.app, o.reference)
		if err != nil {
			return nil, err
		}
	} else {
		var variation []byte
		if o.variation != "" {
			variation, err = os.ReadFile(o.variation)
			if err != nil {
				return nil, err
			}
		}
		files, err = s.readGuidance(dir, variation)
		if err != nil {
			return nil, err
		}
		if err := input.prepareCodex(ctx, files, probe); err != nil {
			return nil, err
		}
	}
	if err = input.resolveImage(ctx); err != nil {
		return nil, err
	}
	path := filepath.Join(store, input.ID)
	if err = os.MkdirAll(store, 0700); err != nil {
		return nil, err
	}
	if err = os.Mkdir(path, 0700); err != nil {
		return nil, err
	}
	if err = base.write(filepath.Join(path, "base")); err != nil {
		return nil, err
	}
	if err = target.write(filepath.Join(path, "target")); err != nil {
		return nil, err
	}
	if err = files.write(filepath.Join(path, "guidance")); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(path, config.frozenProbe), probe, 0600); err != nil {
		return nil, err
	}
	if err = saveJSON(filepath.Join(path, "run.json"), input); err != nil {
		return nil, err
	}
	report := &migrationReport{Run: input, HTML: filepath.Join(path, "report.html"), Verdict: "inconclusive"}
	trial := migrationTrial{
		migrationReport: report, lab: migrationLab{s, input.Image, input.Platform, probe, path},
		base: base, target: target, reference: reference, guidance: files, repairs: repairs,
	}
	if err = trial.evaluate(ctx); err != nil {
		report.Error = err.Error()
	}
	if err = saveJSON(filepath.Join(path, "evidence.json"), report); err != nil {
		return nil, err
	}
	if err = report.render(); err != nil {
		return nil, err
	}
	return report, nil
}

type migrationTrial struct {
	*migrationReport
	lab                               migrationLab
	base, target, reference, guidance tree
	repairs                           *releaseSession
}

func (r *migrationTrial) evaluate(ctx context.Context) error {
	fmt.Fprintln(os.Stderr, "Checking original application twice…")
	original, err := r.lab.prepare(ctx, r.base)
	if err != nil {
		return err
	}
	defer original.close()
	for range 2 {
		m := r.lab.measure(ctx, r.base, original, nil, nil)
		r.Baselines = append(r.Baselines, m)
		if m.Verdict != "verified" || !m.sameBaseline(r.Baselines[0]) {
			if m.Verdict != "inconclusive" {
				r.Verdict = "baseline_failed"
			}
			return errors.New("original workflow or suite failed to establish a stable passing control")
		}
	}
	fmt.Fprintln(os.Stderr, "Checking approved dependency upgrade without source edits…")
	upgraded := mergeTarget(r.base, r.target)
	d, err := r.lab.prepare(ctx, upgraded)
	if err != nil {
		return err
	}
	defer d.close()
	control := r.lab.measure(ctx, upgraded, d, &r.Baselines[0], nil)
	r.Control = &control
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if r.Run.Agent == "upgrade_only" {
		if r.repairs == nil || !needsRepair(control) {
			r.Verdict = control.Verdict
			return nil
		}
		plan := r.repairs.release.Plan
		if err := r.repairs.input.guidanceErr; err != nil {
			return err
		}
		r.guidance = r.repairs.input.guidance
		if err := r.Run.prepareCodex(ctx, r.guidance, r.lab.probe); err != nil {
			return err
		}
		r.Run.Agent = "codex"
		r.Run.Count = plan.Attempts
		r.Run.Replacement = plan.Mode == "replacement"
		if err := r.guidance.write(filepath.Join(r.lab.work, "guidance")); err != nil {
			return err
		}
		if err := saveJSON(filepath.Join(r.lab.work, "run.json"), r.Run); err != nil {
			return err
		}
		if err := r.checkpoint(); err != nil {
			return err
		}
	}
	return r.runAttempts(ctx, d)
}

func (r *migrationTrial) checkpoint() error {
	if err := saveJSON(filepath.Join(r.lab.work, "evidence.json"), r.migrationReport); err != nil {
		return err
	}
	if r.repairs != nil {
		if err := r.render(); err != nil {
			return err
		}
		return r.repairs.save(r.migrationReport)
	}
	return nil
}

func (r *migrationTrial) runAttempts(ctx context.Context, d dependencies) error {
	for i := 0; i < r.Run.Count; i++ {
		conditions := []string{"original"}
		if r.reference != nil {
			conditions = []string{"reference"}
		}
		if r.guidance["variation.md"].data != nil {
			conditions = append(conditions, "revised")
			if i%2 == 1 {
				slices.Reverse(conditions)
			}
		}
		for _, condition := range conditions {
			if err := ctx.Err(); err != nil {
				return err
			}
			a := migrationAttempt{Version: 1, ID: fmt.Sprintf("%s-%02d", r.Run.ID, len(r.Attempts)+1), Condition: condition}
			fmt.Fprintln(os.Stderr, "Verifying", a.ID, condition)
			if err := a.run(ctx, r, d); err != nil {
				a.Error = err.Error()
				a.Evidence = measurement{Version: 1, Verdict: "inconclusive", Reason: a.Error}
			}
			r.Attempts = append(r.Attempts, a)
			if err := saveJSON(filepath.Join(r.lab.work, a.ID, "attempt.json"), a); err != nil {
				return err
			}
			if err := r.checkpoint(); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if a.Error != "" {
				return errors.New("execution interrupted, see attempt evidence")
			}
		}
	}
	r.Verdict = "verified"
	for _, a := range r.Attempts {
		switch a.Evidence.Verdict {
		case "verified":
		case "behavior_changed", "migration_failed":
			if r.Verdict == "verified" || a.Evidence.Verdict == "behavior_changed" {
				r.Verdict = a.Evidence.Verdict
			}
		default:
			r.Verdict = a.Evidence.Verdict
			return nil
		}
	}
	return nil
}

func mergeTarget(base, target tree) tree {
	t := maps.Clone(base)
	maps.Copy(t, target)
	return t
}

func (a *migrationAttempt) run(ctx context.Context, trial *migrationTrial, d dependencies) error {
	dir := filepath.Join(trial.lab.work, a.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	started := time.Now()
	defer func() { a.Seconds = time.Since(started).Seconds() }()
	submission := trial.reference
	var agentErr error
	if trial.reference == nil {
		submission, agentErr = a.codex(ctx, trial.Run, dir, trial.base, trial.target, trial.guidance)
		if submission == nil {
			return agentErr
		}
	}
	a.Source = submission.digest()
	if err := submission.write(filepath.Join(dir, "submission")); err != nil {
		return err
	}
	diff, err := migrationDiff(context.WithoutCancel(ctx), trial.lab.work, trial.base, submission)
	if err != nil {
		return err
	}
	a.Patch = checksum(diff)
	if err = os.WriteFile(filepath.Join(dir, "change.patch"), diff, 0600); err != nil {
		return err
	}
	if agentErr != nil {
		return agentErr
	}
	a.Evidence = trial.lab.verify(ctx, trial.base, trial.target, submission, d, &trial.Baselines[0])
	return nil
}

func (lab migrationLab) verify(ctx context.Context, base, target, submission tree, d dependencies, baseline *measurement) measurement {
	clean, review, err := lab.scenario.inspect(base, target, submission)
	if err != nil {
		return measurement{Version: 1, Verdict: "migration_failed", Reason: err.Error()}
	}
	if clean == nil {
		return measurement{Version: 1, Verdict: "review_required", Review: review}
	}
	return lab.measure(ctx, clean, d, baseline, review)
}

var runPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var attemptPattern = regexp.MustCompile(`^[0-9a-f]{32}-[0-9]{2}$`)

func loadReport(store, id string) (migrationReport, error) {
	var report migrationReport
	if !runPattern.MatchString(id) {
		return report, errors.New("invalid migration run ID")
	}
	err := loadJSON(filepath.Join(store, id, "evidence.json"), &report)
	if err == nil && (report.Run.ID != id || report.Run.Version != 1) {
		err = errors.New("invalid migration evidence")
	}
	report.HTML = filepath.Join(store, id, "report.html")
	return report, err
}

func replayMigration(ctx context.Context, store, id string) (measurement, error) {
	var result measurement
	if !attemptPattern.MatchString(id) {
		return result, errors.New("invalid migration attempt ID")
	}
	report, err := loadReport(store, id[:32])
	if err != nil {
		return result, err
	}
	r := report.Run
	pos := slices.IndexFunc(report.Attempts, func(a migrationAttempt) bool { return a.ID == id })
	if pos < 0 || len(report.Baselines) != 2 || report.Control == nil {
		return result, errors.New("no frozen attempt")
	}
	a := report.Attempts[pos]
	if a.Error != "" {
		return result, errors.New("the agent did not finish this attempt, inspect its private diagnostics")
	}
	path := filepath.Join(store, r.ID)
	base, err := readWorkspace(filepath.Join(path, "base"))
	if err != nil {
		return result, err
	}
	target, err := readWorkspace(filepath.Join(path, "target"))
	if err != nil {
		return result, err
	}
	submission, err := readWorkspace(filepath.Join(path, id, "submission"))
	if err != nil {
		return result, err
	}
	adapter := r.Scenario.adapter()
	if adapter == nil {
		return result, errors.New("unsupported migration ecosystem")
	}
	probe, err := os.ReadFile(filepath.Join(path, adapter.config().frozenProbe))
	if err != nil {
		return result, err
	}
	patch, err := os.ReadFile(filepath.Join(path, id, "change.patch"))
	if err != nil {
		return result, err
	}
	var frozen migrationRun
	if err = loadJSON(filepath.Join(path, "run.json"), &frozen); err != nil {
		return result, err
	}
	if !reflect.DeepEqual(r, frozen) || r.Source != base.digest() || r.Target != target.digest() ||
		a.Source != submission.digest() || r.Probe != checksum(probe) || a.Patch != checksum(patch) {
		return result, errors.New("frozen migration inputs changed")
	}
	var recorded migrationAttempt
	if err = loadJSON(filepath.Join(path, id, "attempt.json"), &recorded); err != nil || !reflect.DeepEqual(a, recorded) {
		return result, errors.New("recorded attempt changed")
	}
	for name, hash := range r.Guidance {
		if !safeMigrationSource(name) || filepath.Base(name) != name {
			return result, errors.New("invalid guidance name")
		}
		data, err := os.ReadFile(filepath.Join(path, "guidance", name))
		if err != nil || checksum(data) != hash {
			return result, errors.New("frozen guidance changed")
		}
	}
	if err := r.Scenario.checkTarget(); err != nil {
		return result, err
	}
	if _, err = r.Scenario.transition(base, target); err != nil {
		return result, err
	}
	if !platformName.MatchString(r.Platform) {
		return result, errors.New("missing or invalid recorded migration platform")
	}
	if _, platform := (runtime{}).localImage(ctx, r.Image, r.Platform); platform != r.Platform {
		return result, errors.New("recorded migration image or platform unavailable")
	}
	lab := migrationLab{r.Scenario, r.Image, r.Platform, probe, path}
	d, err := lab.prepare(ctx, mergeTarget(base, target))
	if err != nil {
		return result, err
	}
	defer d.close()
	if d.installed != report.Control.Installed {
		return result, errors.New("installed dependency or runtime changed since original verification")
	}
	return lab.verify(ctx, base, target, submission, d, &report.Baselines[0]), nil
}
