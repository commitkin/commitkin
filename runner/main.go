package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type consumer struct {
	Framework  string   `json:"framework,omitempty"`
	Repository string   `json:"repository"`
	Branch     string   `json:"default_branch"`
	Lockfile   string   `json:"lockfile"`
	Command    []string `json:"command"`
}

type discovery struct {
	packageFields
	Branch    string     `json:"default_branch"`
	Consumers []consumer `json:"consumers"`
	Gaps      []setupGap `json:"gaps,omitempty"`

	root, producer string
	ssh            bool
}

type finding struct {
	Base            []string          `json:"base,omitempty"`
	Candidate       []string          `json:"candidate,omitempty"`
	Retries         map[string]string `json:"retries,omitempty"`
	Locations       []string          `json:"locations,omitempty"`
	StaticRisk      *goStaticRisk     `json:"static_risk,omitempty"`
	BaseFailure     string            `json:"base_failure,omitempty"`
	SelectedVersion string            `json:"selected_version,omitempty"`
	Repository      string            `json:"repository"`
	Revision        string            `json:"revision,omitempty"`
	Lockfile        string            `json:"lockfile"`
	Verdict         string            `json:"verdict"`
	Reason          string            `json:"reason,omitempty"`
	Failure         string            `json:"failure,omitempty"`
}

type result struct {
	Gaps               []setupGap              `json:"gaps"`
	Untested           []consumer              `json:"untested,omitempty"`
	APIChanges         *goAPISummary           `json:"api_changes,omitempty"`
	SuggestedConsumers []goSymbolGapSuggestion `json:"suggested_consumers,omitempty"`
	Version            int                     `json:"version"`
	Producer           string                  `json:"producer,omitempty"`
	Base               string                  `json:"base,omitempty"`
	Candidate          string                  `json:"candidate_tree,omitempty"`
	Consumers          []finding               `json:"consumers"`
	Error              string                  `json:"error,omitempty"`
}

func (r result) exitCode() int {
	code := 0
	if r.Error != "" || len(r.Consumers) == 0 {
		code = 2
	}
	for _, f := range r.Consumers {
		if f.Verdict == "regression" {
			return 1
		}
		if f.Verdict != "pass" {
			code = 2
		}
	}
	return code
}

func (d *discovery) load(ctx context.Context, client *http.Client, selection string) error {
	rootOut, err := git(ctx, "", nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return errors.New("run this command inside the producer repository")
	}
	root := strings.TrimSpace(string(rootOut))
	origin, err := git(ctx, root, nil, "config", "--get", "remote.origin.url")
	if err != nil {
		return errors.New("missing Git origin")
	}
	name, ssh, err := remoteName(strings.TrimSpace(string(origin)))
	if err != nil {
		return err
	}
	d.root, d.producer, d.ssh = root, name, ssh
	addr, token, err := cliCredential()
	if err != nil {
		return err
	}
	params := url.Values{"producer": {name}}
	params.Set("include_gaps", "true")
	if selection != "" {
		if !validRepo(selection) {
			return errors.New("use --consumer owner/repo")
		}
		params.Set("consumer", selection)
	}
	resp, err := request(ctx, client, "GET", addr+"/api/cli/consumers?"+params.Encode(), token, nil)
	if err != nil {
		var status httpStatusError
		if errors.As(err, &status) {
			switch status.code {
			case http.StatusUnauthorized:
				return errors.New("Login rejected. " + loginHint)
			case http.StatusNotFound:
				return errors.New("no visible package for this origin, check registration and access")
			}
		}
		return err
	}
	defer resp.Body.Close()
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, d) != nil || d.Consumers == nil {
		return errors.New("invalid consumer discovery response")
	}
	return nil
}

func check(ctx context.Context, d discovery, r *result) error {
	return checkWithOptions(ctx, d, r, false)
}

func checkWithOptions(ctx context.Context, d discovery, r *result, discoverGaps bool) error {
	r.Gaps = d.Gaps
	r.Untested = d.Consumers
	if len(d.Consumers) == 0 {
		return errors.New("no verified consumers available for this selection")
	}
	work, err := os.MkdirTemp("", "commitkin-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	src, base, tree, err := producerSnapshot(ctx, d.root, work, d.Branch)
	if err != nil {
		return err
	}
	r.Base = base
	r.Candidate = tree
	type snapshot struct {
		revision, archive string
		settings          settings
		err               error
	}
	fetched := map[string]snapshot{}
	loadSnapshot := func(c consumer) (snapshot, error) {
		snap, ok := fetched[c.Repository]
		if ok {
			return snap, nil
		}
		dir, err := os.MkdirTemp(work, "consumer-")
		if err != nil {
			return snap, err
		}
		var workflow []byte
		snap.revision, snap.archive, workflow, snap.err = fetchConsumer(ctx, dir, c.Repository, c.Branch, d.ssh)
		if snap.err == nil {
			snap.settings, snap.err = workflowSettings(workflow, d.Ecosystem)
		}
		fetched[c.Repository] = snap
		return snap, nil
	}

	consumers := append([]consumer(nil), d.Consumers...)
	var precomputedRisks []*goStaticRisk
	if d.Ecosystem == "go" {
		if apiDiff, apiErr := compareGoPublicAPI(src.Base, src.Candidate, d.Package, d.Manifest); apiErr == nil && apiDiff != nil {
			r.APIChanges = apiDiff.summary()
			candidates := make([]goConsumerCandidate, len(consumers))
			for i, c := range consumers {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				snap, err := loadSnapshot(c)
				if err != nil {
					return err
				}
				cand := goConsumerCandidate{Index: i, Repository: c.Repository, Lockfile: c.Lockfile}
				if snap.archive != "" {
					if match, err := matchGoConsumer(apiDiff, snap.archive, c.Lockfile, c.Command); err == nil {
						cand.Match = match
					}
				}
				candidates[i] = cand
			}
			ordered := prioritizeGoConsumers(candidates)
			reordered := make([]consumer, len(ordered))
			precomputedRisks = make([]*goStaticRisk, len(ordered))
			for i, item := range ordered {
				reordered[i] = consumers[item.Index]
				if item.Match != nil {
					precomputedRisks[i] = item.Match.Risk
				}
			}
			consumers = reordered
			r.Untested = consumers
			if discoverGaps {
				uncovered := collectUncoveredModifiedGoSymbols(apiDiff, precomputedRisks)
				if len(uncovered) > 0 {
					exclude := map[string]bool{}
					for _, c := range consumers {
						exclude[strings.ToLower(c.Repository)] = true
					}
					producerOwner, _, _ := strings.Cut(d.producer, "/")
					cfg := goDiscoveryHTTPConfig{GitHubToken: os.Getenv("GITHUB_TOKEN")}
					r.SuggestedConsumers = lookupGoSymbolGapCallers(ctx, d.Package, producerOwner, uncovered, exclude, maxGapFillResults, cfg, nil)
				}
			}
		}
	}

	for i, c := range consumers {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		snap, err := loadSnapshot(c)
		if err != nil {
			return err
		}
		var risk *goStaticRisk
		if i < len(precomputedRisks) {
			risk = precomputedRisks[i]
		}
		f := finding{Repository: c.Repository, Lockfile: c.Lockfile, Revision: snap.revision, StaticRisk: risk}
		if snap.err != nil {
			f.Verdict = "ci_only"
			f.Reason = snap.err.Error()
		} else {
			src.Consumer = snap.archive
			e, err := compareWithRisk(ctx, inputs{packageFields: d.packageFields, Framework: c.Framework, Lockfile: c.Lockfile, Command: c.Command}, snap.settings, src, risk)
			f.record(e, err)
		}
		r.Consumers = append(r.Consumers, f)
		r.Untested = r.Untested[1:]
	}
	return nil
}

func (f *finding) record(e evidence, err error) {
	f.Retries = e.Retries
	if e.StaticRisk != nil {
		f.StaticRisk = e.StaticRisk
	}
	for _, a := range e.Base {
		f.Base = append(f.Base, a.Status)
	}
	for _, a := range e.Candidate {
		f.Candidate = append(f.Candidate, a.Status)
	}
	if len(e.Base) > 0 {
		base := e.Base[0]
		f.SelectedVersion = base.SelectedVersion
		f.Failure, f.Locations = base.Failure, base.Locations
	}
	if len(e.Candidate) > 0 && e.Candidate[0].Failure != "" {
		candidate := e.Candidate[0]
		if f.Failure != candidate.Failure {
			f.BaseFailure = f.Failure
		}
		f.Failure, f.Locations = candidate.Failure, candidate.Locations
	}
	if err == nil {
		f.Verdict, f.Reason = e.verdict()
		return
	}
	f.Verdict, f.Reason = "incomplete", err.Error()
	if errors.Is(err, errImageUnavailable) {
		f.Verdict = "ci_only"
	}
}

const usage = `Usage:
  commitkin login           Sign in or check your login with commitkin login status
  commitkin logout          Revoke this device's saved login
  commitkin consumers       List downstream apps and setup gaps without running tests
  commitkin init <package>  Preview a consumer .commitkin.yml (--write to create)
  commitkin verify          Verify a reviewed consumer locally in Docker
  commitkin discover        Discover downstream consumers across registries, GitHub, and local directories
  commitkin check owner/repo          Compare a public or local consumer in Docker without an account
  commitkin check           Discover apps and test local changes in Docker
  commitkin investigate     Read evidence from a hosted check
  commitkin migrate         Verify an npm, Python, PHP, Go, Rust or Ruby application upgrade locally
  commitkin recipe          Validate, export and look up shared setup recipes
  commitkin override        Apply or revert a local package override in native CI
  commitkin shadow-workflow Generate a Commitkin shadow GitHub Actions workflow from existing CI
  ` + skillsUsage + `
  commitkin ci
  commitkin version

For account-free commands pass --ecosystem npm (including TypeScript), python, go, rust or ruby.
Add --help to login, consumers, init, verify, discover, check, investigate, migrate, recipe, override, shadow-workflow or skills for options.`

// version is set at build time from runner/VERSION.
var version = "dev"

func run(ctx context.Context, args []string, client *http.Client) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	if args[0] == "discover" {
		if isGoStaticDiscoverArgs(args[1:]) {
			return runDiscover(ctx, client, args[1:])
		}
		if isTargetedDiscoverArgs(args[1:]) {
			return runDownstream(ctx, client, args)
		}
		return runAutoDiscover(ctx, client, args[1:])
	}
	if args[0] == "init" || args[0] == "verify" || args[0] == "check" && anonymousDownstream(args) {
		return runDownstream(ctx, client, args)
	}
	switch args[0] {
	case "version", "--version":
		fmt.Println("commitkin " + version)
		return 0
	case "-h", "--help", "help":
		fmt.Println("Find downstream apps and see which tests fail with your package change.")
		fmt.Println(usage)
		return 0
	case "login", "logout":
		if err := runLogin(ctx, client, args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	case "skills":
		return skills(args[1:])
	case "ci":
		origin, err := serviceURL(os.Getenv("COMMITKIN_URL"))
		id := os.Getenv("EXECUTION_ID")
		if err == nil && (id == "" || len(args) != 1) {
			err = errors.New("ci requires a dispatched execution")
		}
		if err == nil {
			err = runCI(ctx, ciSession{client, origin, id}, 30*time.Second)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	case "discover":
		return runDiscover(ctx, client, args[1:])
	case "investigate":
		return investigate(ctx, client, args[1:])
	case "migrate":
		return migrate(ctx, client, args[1:])
	case "recipe":
		return runRecipe(ctx, client, args[1:])
	case "override":
		return runOverride(ctx, args[1:])
	case "shadow-workflow":
		return runShadowWorkflow(args[1:])
	case "consumers", "check":
		listConsumers := args[0] == "consumers"
		fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
		filter := fs.String("consumer", "", "select one owner/repo")
		human := fs.Bool("human", false, "show a readable summary instead of the default versioned JSON document")
		var verbose bool
		var discoverGaps bool
		if !listConsumers {
			fs.BoolVar(&verbose, "verbose", false, "stream full local logs to stderr")
			fs.BoolVar(&discoverGaps, "discover-gaps", false, "suggest public Go consumers for modified exported symbols with 0 enrolled hits")
			fs.Usage = func() {
				fmt.Fprintln(fs.Output(), "Usage: commitkin check [--consumer owner/repo] [--human] [--verbose] [--discover-gaps]")
				fmt.Fprintln(fs.Output(), "       commitkin check <owner/repo | dir> [flags]  (account-free check)")
				fmt.Fprintln(fs.Output(), "Discover downstream apps and run their tests locally against the base and your changes in Docker.")
				fmt.Fprintln(fs.Output(), "For account-free check options use commitkin check --public --help.")
				fs.PrintDefaults()
			}
		} else {
			fs.Usage = func() {
				fmt.Fprintln(fs.Output(), "Usage: commitkin consumers [--consumer owner/repo] [--human]")
				fmt.Fprintln(fs.Output(), "List visible downstream test targets and setup gaps without checking local readiness or running tests.")
				fmt.Fprintln(fs.Output(), "Exit 0 for available targets without known gaps, 2 for partial, unavailable, empty or failed discovery.")
				fs.PrintDefaults()
			}
		}
		err := fs.Parse(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		var d discovery
		if err == nil && fs.NArg() != 0 {
			err = errors.New(usage)
		}
		if err == nil {
			ctx = localOutput(ctx, verbose)
			err = d.load(ctx, client, *filter)
		}
		if listConsumers {
			return reportConsumers(d, *filter, *human, err)
		}
		r := result{Version: 1, Producer: d.producer, Consumers: []finding{}}
		if err == nil {
			if _, err = d.consumerScope(*filter); err == nil {
				err = checkWithOptions(ctx, d, &r, discoverGaps)
			}
		}
		if err != nil {
			r.Error = err.Error()
		}
		if *human {
			if r.APIChanges != nil {
				fmt.Printf("Static Go API diff (%s): %d change(s) across %d package(s) (prioritization signal only, not a failure verdict)\n",
					r.APIChanges.Module, len(r.APIChanges.Changes), len(r.APIChanges.ChangedPackages))
			}
			for _, f := range r.Consumers {
				fmt.Printf("%s (%s): %s %s\n", f.Repository, f.Lockfile, f.Verdict, strings.TrimSpace(f.Reason+" "+f.Failure))
				if f.StaticRisk != nil {
					printStaticRisk(f.StaticRisk)
				}
				if f.BaseFailure != "" {
					fmt.Printf("  Baseline: %s\n", f.BaseFailure)
				}
				printRetries(f.Retries)
			}
			for _, c := range r.Untested {
				fmt.Printf("%s (%s): untested\n", c.Repository, c.Lockfile)
			}
			if len(r.SuggestedConsumers) > 0 {
				fmt.Println("\nSuggested public Go consumers for uncovered API changes (static signal only):")
				for _, s := range r.SuggestedConsumers {
					fmt.Printf("  %s (%d stars) — %s\n", s.Repository, s.Stars, s.Reason)
				}
			}
			if err == nil || r.Gaps != nil {
				printGaps(r.Gaps)
			}
			if r.Error != "" {
				fmt.Fprintln(os.Stderr, r.Error)
			}
		} else if json.NewEncoder(os.Stdout).Encode(r) != nil {
			return 2
		}
		return r.exitCode()
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], httpClient()))
}
