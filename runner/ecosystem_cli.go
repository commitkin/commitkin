package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"go.yaml.in/yaml/v4"
)

const ecosystemUsage = `Usage:
  commitkin ecosystem init [--write] [--name NAME] [--ecosystem TYPE]
  commitkin ecosystem snapshot <owner/repo | dir> [--producer owner/repo] --out <dir> [--pin SHA] [--json|--human]
  commitkin ecosystem refresh [--config PATH] [--source <owner/repo|dir>] [--to REF] [--json|--human]
  commitkin ecosystem list [--config PATH] [--bulk] [--json|--human]
  commitkin ecosystem validate [--config PATH] [--json|--human]
  commitkin ecosystem plan [suites...] [--config PATH] [--bulk] [--json|--human]
  commitkin ecosystem build [--config PATH] [--source <owner/repo|dir>] [--source-sha SHA] [--branch REF|--commit SHA|--tag TAG|--local] [--runtime docker|host]
  commitkin ecosystem run [suites...] [--all|--bulk] [--config PATH] [--source <owner/repo|dir>] [--source-sha SHA] [--branch REF|--commit SHA|--tag TAG|--release VER|--base REF --head REF|--local] [--mode single|differential] [--override pkg=ref] [--pin repo=sha,...] [--verify] [--failed] [--resume ID] [--jobs N] [--runtime docker|host]
  commitkin ecosystem bisect --good REF [--bad REF] [suites...] [--config PATH]
  commitkin ecosystem report [run-id] [--format human|json|markdown|summary|pr-comment] [--discord]

Run existing ecosystem CI definitions unchanged in isolated Docker containers through Commitkin's unified runner.`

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
	case "snapshot":
		return executeEcosystemSnapshotCLI(ctx, client, rest)
	case "refresh":
		return executeEcosystemRefreshCLI(ctx, client, rest)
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
		return executeEcosystemBisectCLI(ctx, client, rest)
	case "report":
		return executeEcosystemReportCLI(ctx, client, rest)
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
	configPath := fs.String("config", "", "path to ecosystem.yml")
	bulkOnly := fs.Bool("bulk", false, "list only scheduled bulk suites")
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
	plan, err := cfg.buildPlan(resolvedPath, digest, nil, *bulkOnly)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Ecosystem: %s (producer=%s, ecosystem=%s)\nConfig:    %s\n\n", plan.Name, plan.ProducerRepo, plan.Ecosystem, plan.ConfigPath)
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Suite\tTarget\tBulk\tRuntime\tTimeout")
		for _, s := range plan.Suites {
			bulkLabel := "yes"
			if !s.Bulk {
				bulkLabel = "manual"
			}
			target := s.Module
			if target == "" {
				target = "command"
			}
			rtLabel := s.Image
			if rtLabel == "" {
				rtLabel = "Node " + s.Runtime
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%dm\n", s.Name, target, bulkLabel, rtLabel, s.TimeoutMinutes)
		}
		_ = tw.Flush()
		fmt.Printf("\n%d suite(s) active (%d bulk, %d disabled excluded).\n", len(plan.Suites), plan.BulkCount, len(plan.DisabledSuites))
		return 0
	}
	printEcosystemJSON(plan)
	return 0
}

func runEcosystemValidate(args []string) int {
	fs := flag.NewFlagSet("ecosystem validate", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to ecosystem.yml")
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
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Valid ecosystem config: %s (%s)\n", resolvedPath, cfg.Name)
		fmt.Printf("  Adapter:    %s\n", cfg.Adapter)
		fmt.Printf("  Producer:   %s\n", cfg.Producer.Repo)
		fmt.Printf("  Suites:     %d active (%d bulk, %d disabled)\n", len(cfg.Suites), len(cfg.bulkSuiteNames()), len(cfg.DisabledSuites))
		fmt.Printf("  SHA-256:    %s\n", digest)
		return 0
	}
	printEcosystemJSON(map[string]any{
		"version":        1,
		"valid":          true,
		"name":           cfg.Name,
		"adapter":        cfg.Adapter,
		"config_path":    resolvedPath,
		"config_sha256":  digest,
		"producer_repo":  cfg.Producer.Repo,
		"suite_count":    len(cfg.Suites),
		"bulk_count":     len(cfg.bulkSuiteNames()),
		"disabled_count": len(cfg.DisabledSuites),
	})
	return 0
}

func runEcosystemPlan(args []string) int {
	fs := flag.NewFlagSet("ecosystem plan", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to ecosystem.yml")
	bulkOnly := fs.Bool("bulk", false, "plan only scheduled bulk suites")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "versioned JSON output")
	orderedArgs, pos := splitFlagsAndPositionals(args, map[string]bool{"config": true})
	if err := fs.Parse(orderedArgs); err != nil {
		return 2
	}
	cfg, resolvedPath, digest, err := loadEcosystemConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	plan, err := cfg.buildPlan(resolvedPath, digest, pos, *bulkOnly)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ecosystemPreferHuman(*human, *asJSON) {
		fmt.Printf("Ecosystem Plan: %s (producer=%s)\n", plan.Name, plan.ProducerRepo)
		fmt.Printf("Config SHA-256: %s\n\n", plan.ConfigSHA256)
		for _, s := range plan.Suites {
			scope := "bulk+manual"
			if !s.Bulk {
				scope = "manual-only"
			}
			target := s.Module
			if target == "" {
				target = "command"
			}
			rtLabel := s.Image
			if rtLabel == "" {
				rtLabel = "Node " + s.Runtime
			}
			fmt.Printf("• %s (%s) — %s, %s, timeout %dm, memory %s [%s]\n",
				s.Name, target, s.OS, rtLabel, s.TimeoutMinutes, s.Memory, scope)
		}
		return 0
	}
	printEcosystemJSON(plan)
	return 0
}

func runEcosystemInit(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("ecosystem init", flag.ContinueOnError)
	name := fs.String("name", "", "ecosystem name")
	ecoType := fs.String("ecosystem", "npm", "producer ecosystem: npm, python, php, go, rust, ruby")
	adapter := fs.String("adapter", "", "optional metadata label")
	outPath := fs.String("out", ecosystemConfigFile, "output path")
	write := fs.Bool("write", false, "write ecosystem.yml to disk")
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
	ecoName := *name
	if ecoName == "" {
		ecoName = strings.ToLower(sanitizeDockerName(filepath.Base(cwd)))
	}
	cfg := ecosystemConfig{
		Version:   1,
		Kind:      "ecosystem",
		Name:      ecoName,
		Adapter:   *adapter,
		SuitesDir: "tests",
		BuildsDir: "builds",
		Producer: ecosystemProducerConfig{
			Repo:          repo,
			Ecosystem:     *ecoType,
			DefaultBranch: "main",
		},
		Defaults: ecosystemDefaults{
			OS:             "ubuntu-24.04",
			Runtime:        "24",
			TimeoutMinutes: 30,
			Memory:         "8g",
			ShmSize:        "2g",
			PidsLimit:      2048,
			Mode:           "differential",
			Env: map[string]string{
				"CI": "true",
			},
		},
		Suites: map[string]ecosystemSuiteConfig{
			"example-consumer": {},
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
	fs.StringVar(&opts.ConfigPath, "config", "", "path to ecosystem.yml")
	fs.StringVar(&opts.Source, "source", "", "suite source owner/repo or local directory override")
	fs.StringVar(&opts.SourceSHA, "source-sha", "", "pinned commit SHA for --source repository")
	fs.StringVar(&opts.Repo, "repo", "", "producer repository override")
	fs.StringVar(&opts.Branch, "branch", "", "producer branch")
	fs.StringVar(&opts.Commit, "commit", "", "producer commit SHA")
	fs.StringVar(&opts.Tag, "tag", "", "producer tag")
	fs.BoolVar(&opts.Local, "local", false, "build current local working tree")
	fs.StringVar(&opts.LocalDir, "local-dir", "", "local producer checkout directory")
	fs.StringVar(&opts.RolldownRef, "rolldown-ref", "", "rolldown preview ref or URL")
	fs.BoolVar(&opts.Verify, "verify", false, "run producer verify tests")
	fs.BoolVar(&opts.NoRegistry, "no-registry", false, "skip prebuilt preview providers and force source build")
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
	if err := eng.resolveSource(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	target, err := eng.resolveProducerTarget(ctx, "candidate", cfg.Producer)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	rec, err := eng.prepareProducerArtifact(ctx, target, cfg.Producer, cfg.Defaults.Image, cfg.Defaults.AptPackages, cfg.Defaults.Runtime)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if ecosystemPreferHuman(opts.Human, opts.JSON) {
		fmt.Printf("Built %s (%s)\n", rec.Name, rec.Source)
		fmt.Printf("  Commit:    %s\n", rec.CommitSHA)
		fmt.Printf("  Version:   %s (major %d)\n", rec.Version, rec.Major)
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
	var pinArg string
	var overrideArgs []string
	fs.StringVar(&opts.ConfigPath, "config", "", "path to ecosystem.yml")
	fs.StringVar(&opts.Source, "source", "", "suite source owner/repo or local directory override")
	fs.StringVar(&opts.SourceSHA, "source-sha", "", "pinned commit SHA for --source repository")
	fs.BoolVar(&opts.All, "all", false, "run all active configured suites")
	fs.BoolVar(&opts.BulkOnly, "bulk", false, "run only scheduled bulk suites")
	fs.StringVar(&opts.Repo, "repo", "", "producer repository override")
	fs.StringVar(&opts.Branch, "branch", "", "producer branch")
	fs.StringVar(&opts.Commit, "commit", "", "producer commit SHA")
	fs.StringVar(&opts.Tag, "tag", "", "producer tag")
	fs.StringVar(&opts.Release, "release", "", "producer release version or preview URL")
	fs.StringVar(&opts.Base, "base", "", "producer base ref for differential comparison")
	fs.StringVar(&opts.Head, "head", "", "producer head ref for differential comparison")
	fs.BoolVar(&opts.Local, "local", false, "test uncommitted local producer checkout")
	fs.StringVar(&opts.LocalDir, "local-dir", "", "local producer checkout directory")
	fs.StringVar(&opts.SuiteBranch, "suite-branch", "", "override downstream suite branch")
	fs.StringVar(&pinArg, "pin", "", "comma-separated owner/repo=sha revision pins")
	fs.Func("override", "additional package override pkg=ref (repeatable)", func(s string) error {
		overrideArgs = append(overrideArgs, s)
		return nil
	})
	fs.StringVar(&opts.RolldownRef, "rolldown-ref", "", "rolldown preview ref or URL")
	fs.StringVar(&opts.NitroRef, "nitro-ref", "", "nitro companion ref")
	fs.StringVar(&opts.H3Ref, "h3-ref", "", "h3 companion ref")
	fs.StringVar(&opts.NitroVersion, "nitro-version", "", "nitro version mode")
	fs.IntVar(&opts.ProducerMajor, "major", 0, "explicit producer major version override")
	fs.StringVar(&opts.Mode, "mode", "", "execution mode: single or differential")
	fs.BoolVar(&opts.Verify, "verify", false, "verify downstream frozen baseline before applying overrides")
	fs.BoolVar(&opts.ConfirmRetry, "confirm-retry", false, "enable repeat+rollback confirmation on failure")
	fs.BoolVar(&opts.FailedOnly, "failed", false, "rerun only non-passing suites from the latest/resumed run")
	fs.StringVar(&opts.ResumeRunID, "resume", "", "resume an interrupted run by ID")
	fs.IntVar(&opts.Jobs, "jobs", 1, "number of suites to execute in parallel")
	fs.StringVar(&opts.Runtime, "runtime", "docker", "execution runtime: docker or host")
	fs.StringVar(&opts.CacheDir, "cache-dir", "", "cache directory")
	fs.BoolVar(&opts.NoRegistry, "no-registry", false, "skip prebuilt preview providers and force source build")
	fs.BoolVar(&opts.Verbose, "verbose", false, "stream execution logs to stderr")
	fs.BoolVar(&opts.Human, "human", false, "human-readable output")
	fs.BoolVar(&opts.JSON, "json", false, "JSON output")

	valueFlags := map[string]bool{
		"config": true, "source": true, "source-sha": true, "repo": true, "branch": true, "commit": true, "tag": true,
		"release": true, "base": true, "head": true, "local-dir": true, "suite-branch": true,
		"pin": true, "override": true, "rolldown-ref": true, "nitro-ref": true, "h3-ref": true, "nitro-version": true,
		"major": true, "mode": true, "resume": true, "jobs": true, "runtime": true, "cache-dir": true,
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
	if pinArg != "" {
		opts.PinnedRevs = map[string]string{}
		for _, pair := range strings.Split(pinArg, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if ok && k != "" && v != "" {
				opts.PinnedRevs[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	if len(overrideArgs) > 0 {
		opts.ExtraOverrides = map[string]string{}
		for _, pair := range overrideArgs {
			k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if ok && k != "" && v != "" {
				opts.ExtraOverrides[strings.TrimSpace(k)] = strings.TrimSpace(v)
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
	fmt.Printf("Ecosystem Run: %s (%s, adapter=%s, mode=%s, runtime=%s)\n", r.RunID, r.EcosystemName, r.Adapter, r.Mode, r.Runtime)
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
		if s.Skipped {
			verified = "skipped"
		} else if s.ArtifactVerified {
			verified = "verified"
		}
		note := s.Error
		if s.Skipped && s.SkipReason != "" {
			note = s.SkipReason
		}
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

	fmt.Printf("\nVerdict: %s (%d/%d passed, %d skipped, %d regression(s), %d existing failure(s), %d infra/incomplete, %d cache hit(s)) in %s\n",
		r.Verdict,
		r.Summary.Passed,
		r.Summary.Total,
		r.Summary.Skipped,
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
