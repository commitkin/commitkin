package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"go.yaml.in/yaml/v4"
)

const ecosystemUsage = `Usage:
  commitkin ecosystem init [--write] [--name NAME]
  commitkin ecosystem list [--config PATH] [--json|--human]
  commitkin ecosystem validate [--config PATH] [--json|--human]
  commitkin ecosystem plan [suites...] [--config PATH] [--suite-branch BRANCH] [--json|--human]
  commitkin ecosystem build [--config PATH] [--branch REF|--commit SHA|--tag TAG|--local] [--runtime docker|host]
  commitkin ecosystem run [suites...] [--all] [--config PATH] [--branch REF|--commit SHA|--tag TAG|--release VER|--base REF --head REF|--local] [--mode single|differential] [--verify] [--failed] [--resume ID] [--jobs N] [--runtime docker|host]
  commitkin ecosystem bisect --good REF [--bad REF] [suites...] [--config PATH]
  commitkin ecosystem report [run-id] [--format human|json|markdown|summary|pr-comment] [--discord]
  commitkin ecosystem import <owner/repo | dir> [--out PATH] [--write] [--json|--human]

Run downstream ecosystem test suites locally in isolated Docker containers or on CI without requiring downstream repositories to install Commitkin.`

func runEcosystem(ctx context.Context, client *http.Client, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Println(ecosystemUsage)
		return 0
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "init":
		return runEcosystemInit(ctx, rest)
	case "list":
		return runEcosystemList(rest)
	case "validate":
		return runEcosystemValidate(rest)
	case "plan":
		return runEcosystemPlan(rest)
	case "build":
		return runEcosystemBuild(ctx, client, rest)
	case "run":
		return runEcosystemRun(ctx, client, rest)
	case "bisect":
		return runEcosystemBisect(ctx, client, rest)
	case "report":
		return runEcosystemReport(ctx, client, rest)
	case "import":
		return runEcosystemImport(ctx, client, rest)
	default:
		fmt.Fprintf(os.Stderr, "unknown ecosystem subcommand %q\n\n%s\n", sub, ecosystemUsage)
		return 2
	}
}

func ecosystemPreferHuman(humanFlag, jsonFlag bool) bool {
	if humanFlag {
		return true
	}
	if jsonFlag {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

func printEcosystemJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func runEcosystemList(args []string) int {
	fs := flag.NewFlagSet("ecosystem list", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to commitkin.ecosystem.yml")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "versioned JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *human && *asJSON {
		fmt.Fprintln(os.Stderr, "choose either --human or --json")
		return 2
	}
	cfg, resolvedPath, digest, err := loadEcosystemConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	plan, err := cfg.buildPlan(resolvedPath, digest, nil, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Ecosystem: %s (%s)\nConfig:    %s\n\n", plan.Name, plan.ProducerRepo, plan.ConfigPath)
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Suite\tRepository\tBranch\tRuntime\tTimeout\tBrowsers")
		for _, s := range plan.Suites {
			browsers := "-"
			if len(s.Browsers) > 0 {
				browsers = strings.Join(s.Browsers, ",")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\tNode %s\t%dm\t%s\n", s.Name, s.Repo, s.Branch, s.Runtime, s.TimeoutMinutes, browsers)
		}
		_ = tw.Flush()
		fmt.Printf("\n%d suite(s) configured.\n", len(plan.Suites))
		return 0
	}
	printEcosystemJSON(plan)
	return 0
}

func runEcosystemValidate(args []string) int {
	fs := flag.NewFlagSet("ecosystem validate", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to commitkin.ecosystem.yml")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "versioned JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, resolvedPath, digest, err := loadEcosystemConfig(*configPath)
	if err != nil {
		if ecosystemPreferHuman(*human, *asJSON) {
			fmt.Fprintln(os.Stderr, err)
		} else {
			printEcosystemJSON(map[string]any{"version": 1, "valid": false, "config_path": resolvedPath, "error": err.Error()})
		}
		return 2
	}
	order, _ := cfg.companionBuildOrder()
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Valid ecosystem config: %s (%s)\n", resolvedPath, cfg.Name)
		fmt.Printf("  Producer:   %s (%d package(s))\n", cfg.Producer.Repo, len(cfg.Producer.Packages))
		fmt.Printf("  Companions: %d (%s)\n", len(cfg.Companions), strings.Join(order, " -> "))
		fmt.Printf("  Suites:     %d\n", len(cfg.Suites))
		fmt.Printf("  SHA-256:    %s\n", digest)
		return 0
	}
	printEcosystemJSON(map[string]any{
		"version":         1,
		"valid":           true,
		"name":            cfg.Name,
		"config_path":     resolvedPath,
		"config_sha256":   digest,
		"producer_repo":   cfg.Producer.Repo,
		"companion_order": order,
		"suite_count":     len(cfg.Suites),
	})
	return 0
}

func runEcosystemPlan(args []string) int {
	fs := flag.NewFlagSet("ecosystem plan", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to commitkin.ecosystem.yml")
	suiteBranch := fs.String("suite-branch", "", "override branch for selected suites")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "versioned JSON output")
	orderedArgs, pos := splitFlagsAndPositionals(args, map[string]bool{"config": true, "suite-branch": true})
	if err := fs.Parse(orderedArgs); err != nil {
		return 2
	}
	cfg, resolvedPath, digest, err := loadEcosystemConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	plan, err := cfg.buildPlan(resolvedPath, digest, pos, *suiteBranch)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Ecosystem Plan: %s\n", plan.Name)
		fmt.Printf("Producer:       %s (%s)\n", plan.ProducerRepo, strings.Join(plan.Packages, ", "))
		if len(plan.CompanionOrder) > 0 {
			fmt.Printf("Companion DAG:  %s\n", strings.Join(plan.CompanionOrder, " -> "))
		}
		fmt.Printf("Config SHA-256: %s\n\n", plan.ConfigSHA256)
		for _, s := range plan.Suites {
			fmt.Printf("• %s (%s@%s) — %s, Node %s, timeout %dm, memory %s\n", s.Name, s.Repo, s.Branch, s.OS, s.Runtime, s.TimeoutMinutes, s.Memory)
			if len(s.Build) > 0 {
				fmt.Printf("    build:       %s\n", strings.Join(s.Build, " && "))
			}
			if len(s.BeforeTest) > 0 {
				fmt.Printf("    before_test: %s\n", strings.Join(s.BeforeTest, " && "))
			}
			fmt.Printf("    test:        %s\n", strings.Join(s.Test, " && "))
			if len(s.Overrides) > 0 {
				var parts []string
				keys := make([]string, 0, len(s.Overrides))
				for k := range s.Overrides {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				for _, k := range keys {
					v := s.Overrides[k]
					if v.Bool != nil {
						parts = append(parts, fmt.Sprintf("%s=%v", k, *v.Bool))
					} else {
						parts = append(parts, fmt.Sprintf("%s=%s", k, v.String))
					}
				}
				fmt.Printf("    overrides:   %s\n", strings.Join(parts, ", "))
			}
		}
		return 0
	}
	printEcosystemJSON(plan)
	return 0
}

func runEcosystemInit(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("ecosystem init", flag.ContinueOnError)
	name := fs.String("name", "", "ecosystem name")
	outPath := fs.String("out", ecosystemConfigFile, "output path")
	write := fs.Bool("write", false, "write commitkin.ecosystem.yml to disk")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	repo := "example/producer"
	if origin, err := git(ctx, cwd, nil, "config", "--get", "remote.origin.url"); err == nil {
		if n, _, err := remoteName(strings.TrimSpace(string(origin))); err == nil {
			repo = n
		}
	}
	pkgName := filepath.Base(cwd)
	pkgDir := "."
	ecoName := *name
	if pkg, _, err := readJSONObjectFile(filepath.Join(cwd, "package.json")); err == nil {
		if n, ok := pkg["name"].(string); ok && n != "" {
			pkgName = n
		}
	}
	if ecoName == "" {
		ecoName = strings.ToLower(sanitizeDockerName(strings.TrimPrefix(pkgName, "@")))
	}
	pm, _ := detectRepoPackageManager(cwd, "")
	cfg := ecosystemConfig{
		Version: 1,
		Kind:    "ecosystem",
		Name:    ecoName,
		Producer: ecosystemProducerConfig{
			Repo:          repo,
			Ecosystem:     "npm",
			DefaultBranch: "main",
			Packages:      []ecosystemPackageRef{{Name: pkgName, Dir: pkgDir}},
			Build: ecosystemProducerBuild{
				PackageManager: pm,
				Install:        []string{pm + " install --frozen-lockfile"},
				Commands:       []string{pm + " run build"},
			},
		},
		Defaults: ecosystemDefaults{
			OS:             "ubuntu-24.04",
			Runtime:        "26",
			TimeoutMinutes: 30,
			Memory:         "8g",
			ShmSize:        "2g",
			PidsLimit:      2048,
			Mode:           "differential",
			Env: map[string]string{
				"CI":           "true",
				"ECOSYSTEM_CI": "true",
			},
		},
		Suites: map[string]ecosystemSuiteConfig{
			"example-consumer": {
				Repo:   "example/downstream-app",
				Branch: "main",
				Build:  []string{"build"},
				Test:   []string{"test"},
			},
		},
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if !*write {
		fmt.Print(string(out))
		fmt.Fprintf(os.Stderr, "\nPreview only. Pass --write to save to %s.\n", *outPath)
		return 0
	}
	if err := os.WriteFile(*outPath, out, 0644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Printf("Wrote %s\n", *outPath)
	return 0
}

func runEcosystemBuild(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("ecosystem build", flag.ContinueOnError)
	var opts ecosystemRunOptions
	fs.StringVar(&opts.ConfigPath, "config", "", "path to commitkin.ecosystem.yml")
	fs.StringVar(&opts.Repo, "repo", "", "producer repository override")
	fs.StringVar(&opts.Branch, "branch", "", "producer branch")
	fs.StringVar(&opts.Commit, "commit", "", "producer commit SHA")
	fs.StringVar(&opts.Tag, "tag", "", "producer tag")
	fs.BoolVar(&opts.Local, "local", false, "build current local working tree")
	fs.StringVar(&opts.LocalDir, "local-dir", "", "local producer checkout directory")
	fs.BoolVar(&opts.Verify, "verify", false, "run producer verify_commands")
	fs.BoolVar(&opts.NoRegistry, "no-registry", false, "skip prebuilt artifact providers and force source build")
	fs.StringVar(&opts.Runtime, "runtime", "docker", "execution runtime: docker or host")
	fs.StringVar(&opts.CacheDir, "cache-dir", "", "artifact and PM cache directory")
	fs.BoolVar(&opts.Verbose, "verbose", false, "stream build logs to stderr")
	fs.BoolVar(&opts.Human, "human", false, "human-readable output")
	fs.BoolVar(&opts.JSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, resolvedPath, digest, err := loadEcosystemConfig(opts.ConfigPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	eng, _, err := newEcosystemEngine(cfg, resolvedPath, digest, opts, client)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	target, err := eng.resolveProducerTarget(ctx, "candidate")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	rec, err := eng.prepareProducerArtifact(ctx, target, cfg.Defaults.Runtime)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if ecosystemPreferHuman(opts.Human, opts.JSON) {
		fmt.Printf("Built %s (%s)\n", rec.Name, rec.Source)
		fmt.Printf("  Commit:    %s\n", rec.CommitSHA)
		fmt.Printf("  Digest:    %s\n", rec.Digest)
		fmt.Printf("  Cache hit: %v\n", rec.CacheHit)
		fmt.Printf("  Duration:  %s\n", (time.Duration(rec.DurationMS) * time.Millisecond).Round(time.Millisecond))
		return 0
	}
	printEcosystemJSON(rec)
	return 0
}

func runEcosystemRun(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("ecosystem run", flag.ContinueOnError)
	var opts ecosystemRunOptions
	var suitePins string
	fs.StringVar(&opts.ConfigPath, "config", "", "path to commitkin.ecosystem.yml")
	fs.BoolVar(&opts.All, "all", false, "run all configured suites")
	fs.StringVar(&opts.Repo, "repo", "", "producer repository override")
	fs.StringVar(&opts.Branch, "branch", "", "producer branch")
	fs.StringVar(&opts.Commit, "commit", "", "producer commit SHA")
	fs.StringVar(&opts.Tag, "tag", "", "producer tag")
	fs.StringVar(&opts.Release, "release", "", "producer npm release version")
	fs.StringVar(&opts.Base, "base", "", "producer base ref for differential comparison")
	fs.StringVar(&opts.Head, "head", "", "producer head ref for differential comparison")
	fs.BoolVar(&opts.Local, "local", false, "test uncommitted local producer checkout")
	fs.StringVar(&opts.LocalDir, "local-dir", "", "local producer checkout directory")
	fs.StringVar(&opts.SuiteBranch, "suite-branch", "", "override downstream suite branch")
	fs.StringVar(&suitePins, "suite-sha", "", "comma-separated suite=sha pins")
	fs.StringVar(&opts.Mode, "mode", "", "execution mode: single or differential")
	fs.BoolVar(&opts.Verify, "verify", false, "verify downstream frozen baseline before applying overrides")
	fs.BoolVar(&opts.ConfirmRetry, "confirm-retry", false, "enable repeat+rollback confirmation on failure")
	fs.BoolVar(&opts.FailedOnly, "failed", false, "rerun only non-passing suites from the latest/resumed run")
	fs.StringVar(&opts.ResumeRunID, "resume", "", "resume an interrupted run by ID")
	fs.IntVar(&opts.Jobs, "jobs", 1, "number of suites to execute in parallel")
	fs.StringVar(&opts.Runtime, "runtime", "docker", "execution runtime: docker or host")
	fs.StringVar(&opts.CacheDir, "cache-dir", "", "cache directory")
	fs.BoolVar(&opts.NoRegistry, "no-registry", false, "skip prebuilt artifact providers and force source build")
	fs.BoolVar(&opts.Verbose, "verbose", false, "stream execution logs to stderr")
	fs.BoolVar(&opts.Human, "human", false, "human-readable output")
	fs.BoolVar(&opts.JSON, "json", false, "JSON output")

	valueFlags := map[string]bool{
		"config": true, "repo": true, "branch": true, "commit": true, "tag": true,
		"release": true, "base": true, "head": true, "local-dir": true, "suite-branch": true,
		"suite-sha": true, "mode": true, "resume": true, "jobs": true, "runtime": true, "cache-dir": true,
	}
	orderedArgs, pos := splitFlagsAndPositionals(args, valueFlags)
	if err := fs.Parse(orderedArgs); err != nil {
		return 2
	}
	if opts.Human && opts.JSON {
		fmt.Fprintln(os.Stderr, "choose either --human or --json")
		return 2
	}
	opts.Suites = pos
	if suitePins != "" {
		opts.SuiteRevs = map[string]string{}
		for _, pair := range strings.Split(suitePins, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if ok && k != "" && v != "" {
				opts.SuiteRevs[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}

	cfg, resolvedPath, digest, err := loadEcosystemConfig(opts.ConfigPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	eng, _, err := newEcosystemEngine(cfg, resolvedPath, digest, opts, client)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	report, err := eng.executeRun(ctx)
	if err != nil {
		report.Error = err.Error()
		if ecosystemPreferHuman(opts.Human, opts.JSON) {
			fmt.Fprintln(os.Stderr, err)
		} else {
			printEcosystemJSON(report)
		}
		return 2
	}
	if ecosystemPreferHuman(opts.Human, opts.JSON) {
		printEcosystemRunHuman(report)
	} else {
		printEcosystemJSON(report)
	}
	return report.exitCode()
}

func printEcosystemRunHuman(r ecosystemRunReport) {
	fmt.Printf("Ecosystem Run: %s (%s, mode=%s, runtime=%s)\n", r.RunID, r.EcosystemName, r.Mode, r.Runtime)
	if r.Release != "" {
		fmt.Printf("Target:        %s release %s\n", r.ProducerRepo, r.Release)
	} else if r.BaseSHA != "" {
		fmt.Printf("Target:        %s %s -> %s\n", r.ProducerRepo, shortSHA(r.BaseSHA), shortSHA(r.CandidateSHA))
	} else {
		fmt.Printf("Target:        %s @ %s\n", r.ProducerRepo, shortSHA(r.CandidateSHA))
	}
	fmt.Println()

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Suite\tRevision\tVerdict\tArtifact\tDuration\tNotes")
	for _, s := range r.Suites {
		verified := "no"
		if s.ArtifactVerified {
			verified = "verified"
		}
		note := s.Error
		if len(note) > 72 {
			note = note[:69] + "..."
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			s.Suite,
			shortSHA(s.Revision),
			s.Verdict,
			verified,
			(time.Duration(s.DurationMS) * time.Millisecond).Round(time.Second),
			note,
		)
	}
	_ = tw.Flush()

	fmt.Printf("\nVerdict: %s (%d/%d passed, %d regression(s), %d existing failure(s), %d infra/incomplete, %d cache hit(s)) in %s\n",
		r.Verdict,
		r.Summary.Passed,
		r.Summary.Total,
		r.Summary.ConfirmedRegressions+r.Summary.BuildRegressions,
		r.Summary.ExistingDownstreamFailures,
		r.Summary.InfraFailures+r.Summary.Timeouts+r.Summary.DependencyResolutionFailure+r.Summary.Inconclusive+r.Summary.Flaky,
		r.Summary.CacheHits,
		(time.Duration(r.DurationMS) * time.Millisecond).Round(time.Second),
	)
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	if sha == "" {
		return "-"
	}
	return sha
}

// splitFlagsAndPositionals allows flags to appear before or after positional
// suite names (e.g., `commitkin ecosystem run bits-ui --branch main`).
func splitFlagsAndPositionals(args []string, valueFlags map[string]bool) (flagArgs, positional []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			key, _, hasEq := strings.Cut(strings.TrimLeft(arg, "-"), "=")
			if !hasEq && valueFlags[key] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		positional = append(positional, arg)
	}
	return flagArgs, positional
}

// Stubs implemented in ecosystem_bisect.go, ecosystem_report.go, and ecosystem_import.go.
func runEcosystemBisect(ctx context.Context, client *http.Client, args []string) int {
	return executeEcosystemBisectCLI(ctx, client, args)
}

func runEcosystemReport(ctx context.Context, client *http.Client, args []string) int {
	return executeEcosystemReportCLI(ctx, client, args)
}

func runEcosystemImport(ctx context.Context, client *http.Client, args []string) int {
	return executeEcosystemImportCLI(ctx, client, args)
}
