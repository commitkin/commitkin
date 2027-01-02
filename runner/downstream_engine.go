package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// dockerCleaner tracks every active container and internal network across concurrent workers
// so success, failure, timeout, or SIGINT/SIGTERM cancellation never leaves orphaned resources.
type dockerCleaner struct {
	mu         sync.Mutex
	containers map[string]struct{}
	networks   map[string]struct{}
}

func newDockerCleaner() *dockerCleaner {
	return &dockerCleaner{
		containers: map[string]struct{}{},
		networks:   map[string]struct{}{},
	}
}

func (c *dockerCleaner) addContainer(name string) {
	c.mu.Lock()
	c.containers[name] = struct{}{}
	c.mu.Unlock()
}

func (c *dockerCleaner) removeContainer(name string) {
	cleanupDocker("rm", "-fv", name)
	c.mu.Lock()
	delete(c.containers, name)
	c.mu.Unlock()
}

func (c *dockerCleaner) addNetwork(name string) {
	c.mu.Lock()
	c.networks[name] = struct{}{}
	c.mu.Unlock()
}

func (c *dockerCleaner) removeNetwork(name string) {
	cleanupDocker("network", "rm", name)
	c.mu.Lock()
	delete(c.networks, name)
	c.mu.Unlock()
}

func (c *dockerCleaner) cleanupAll() {
	c.mu.Lock()
	containers := make([]string, 0, len(c.containers))
	for name := range c.containers {
		containers = append(containers, name)
	}
	networks := make([]string, 0, len(c.networks))
	for name := range c.networks {
		networks = append(networks, name)
	}
	c.containers = map[string]struct{}{}
	c.networks = map[string]struct{}{}
	c.mu.Unlock()

	for _, name := range containers {
		cleanupDocker("rm", "-fv", name)
	}
	for _, name := range networks {
		cleanupDocker("network", "rm", name)
	}
}

type checkOptions struct {
	planOptions
	concurrency int
	cacheDir    string
	resultOut   string
	summaryFile string
	pullImages  bool
	offline     bool
	allowSetup  bool
	human       bool
	jsonOut     bool
	verbose     bool
}

func runDownstreamCheck(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	var o checkOptions
	fs.StringVar(&o.configPath, "config", "", "path to Downstream CI config (default .commitkin.yml)")
	fs.StringVar(&o.baseRef, "base", "HEAD", "producer base Git ref")
	fs.StringVar(&o.candidateRef, "candidate", "WORKTREE", "producer candidate Git ref or WORKTREE")
	fs.StringVar(&o.candidateRef, "head", "WORKTREE", "alias for --candidate")
	fs.Func("suite", "run only the named suite(s) (repeatable or comma-separated)", func(s string) error {
		for part := range strings.SplitSeq(s, ",") {
			if p := strings.TrimSpace(part); p != "" {
				o.suiteFilter = append(o.suiteFilter, p)
			}
		}
		return nil
	})
	fs.Func("source", "run only suites from the named source (repeatable)", func(s string) error {
		if p := strings.TrimSpace(s); p != "" {
			o.sourceFilter = append(o.sourceFilter, p)
		}
		return nil
	})
	fs.IntVar(&o.concurrency, "concurrency", 2, "maximum number of suites to run concurrently (1–16)")
	fs.StringVar(&o.cacheDir, "cache-dir", "", "private local cache directory (mode 0700) for immutable dependency inputs only")
	fs.StringVar(&o.resultOut, "result-out", "", "write full machine-readable JSON result to this file (for commitkin replay)")
	fs.StringVar(&o.summaryFile, "summary-file", "", "write a Markdown summary (e.g. $GITHUB_STEP_SUMMARY)")
	fs.BoolVar(&o.pullImages, "pull-images", false, "pull missing Docker images before pinning their immutable sha256 digest")
	fs.BoolVar(&o.offline, "offline-setup", false, "require cached dependencies and local images; never fetch setup over network")
	fs.BoolVar(&o.allowSetup, "allow-setup", false, "authorize isolated Docker execution of configured consumer setup and tests")
	fs.StringVar(&o.consumerSHA, "consumer-sha", "", "pinned consumer commit from discovery")
	fs.StringVar(&o.consumerWorkdir, "consumer-workdir", "", "reviewed consumer application directory")
	fs.StringVar(&o.expectedConfig, "expect-config", "", "verify the reviewed consumer configuration SHA-256 before setup")
	fs.StringVar(&o.packageName, "package", "", "discovered producer package")
	fs.StringVar(&o.adhocTest, "test", "", "explicit test command when checking an ad-hoc positional consumer")
	fs.BoolVar(&o.human, "human", false, "show concise human terminal output")
	fs.BoolVar(&o.jsonOut, "json", false, "output machine-readable JSON even on a terminal")
	fs.BoolVar(&o.verbose, "verbose", false, "stream isolated container logs to stderr")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin check [--base main] [--candidate HEAD|WORKTREE] [--suite NAME...] [--concurrency N] [--allow-setup]")
		fmt.Fprintln(fs.Output(), "       commitkin check <owner/repo | dir> [--test CMD] [--base REF] [--candidate REF|WORKTREE] [--allow-setup]")
		fmt.Fprintln(fs.Output(), "       commitkin check --connected [--consumer owner/repo]")
		fmt.Fprintln(fs.Output(), "Compare producer revisions against downstream suites in isolated Docker containers.")
		fs.PrintDefaults()
	}

	positional, err := parseDownstreamArgs(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	report := downstreamCheckReport{
		Version:   1,
		Command:   "check",
		StartedAt: time.Now().UTC(),
		Suites:    []suiteResultRecord{},
		Verdict:   "incomplete",
	}
	if err == nil && o.human && o.jsonOut {
		err = errors.New("choose either --human or --json")
	}
	if err == nil && len(positional) > 1 {
		err = errors.New("expected at most one positional consumer target")
	}
	if err == nil && len(positional) == 1 {
		o.adhocTarget = positional[0]
	}
	if err == nil && (o.concurrency < 1 || o.concurrency > 16) {
		err = errors.New("--concurrency must be between 1 and 16")
	}
	if err == nil && o.offline && o.cacheDir == "" {
		err = errors.New("--offline-setup requires --cache-dir")
	}
	if err == nil && o.adhocTarget == "" && (o.consumerSHA != "" || o.expectedConfig != "" || o.consumerWorkdir != "" || o.packageName != "") {
		err = errors.New("consumer selection flags require a positional consumer")
	}
	if err == nil && !o.allowSetup && o.expectedConfig == "" {
		err = errors.New("review `commitkin plan` first, then pass --allow-setup to execute isolated Docker containers")
	}

	if err == nil {
		ctx = localOutput(ctx, o.verbose)
		o.outputPaths = []string{o.resultOut, o.summaryFile}
		plan, _, perr := buildStaticPlan(ctx, client, o.planOptions)
		if perr != nil {
			err = perr
		} else {
			if !o.allowSetup {
				if o.human || (!o.jsonOut && isTerminal(os.Stdout)) {
					printPlanHuman(plan)
					fmt.Println("Review these inputs, then repeat this command with --allow-setup to execute.")
				} else {
					_ = json.NewEncoder(os.Stdout).Encode(plan)
				}
				return 0
			}
			report.ConfigPath = plan.ConfigPath
			report.Producer = plan.Producer
			report.Sources = plan.Sources
			err = executeDownstreamPlan(ctx, client, o, plan, &report)
		}
	}

	report.ElapsedMs = time.Since(report.StartedAt).Milliseconds()
	if err != nil {
		report.Error = err.Error()
	}
	report.finalizeSummary()
	if o.resultOut != "" {
		report.ResultFile = o.resultOut
		report.ReplayCommand = "commitkin replay " + shellQuoteArg(o.resultOut) + " --allow-setup"
	} else {
		report.ReplayCommand = "commitkin replay <saved-result.json> --allow-setup"
	}
	if report.Producer != nil {
		if werr := writeReportFiles(report, o.resultOut, o.summaryFile); werr != nil && report.Error == "" {
			report.Error = werr.Error()
			report.finalizeSummary()
		}
	}

	useHuman := (o.human && !o.jsonOut) || (!o.jsonOut && isTerminal(os.Stdout))
	if useHuman {
		fmt.Print(renderCheckHuman(report))
	} else {
		_ = json.NewEncoder(os.Stdout).Encode(report)
	}
	return report.exitCode()
}

func parseDownstreamArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, hasEq := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if hasEq {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return positional, nil
}

// executeDownstreamPlan is THE single unified execution engine for Downstream CI.
// Every suite—plain unit test, native compiled gem, multi-package workspace, headless browser,
// Postgres/Redis service test, runInRepo source, or YAML/JSON inventory—flows through this sequence.
func executeDownstreamPlan(
	ctx context.Context,
	client *http.Client,
	o checkOptions,
	plan downstreamPlanReport,
	report *downstreamCheckReport,
) error {
	workDir, err := os.MkdirTemp("", "commitkin-downstream-ci-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	cleaner := newDockerCleaner()
	defer cleaner.cleanupAll()

	// Also clean up containers immediately on context cancellation (SIGINT/SIGTERM)
	cancelDone := make(chan struct{})
	defer close(cancelDone)
	go func() {
		select {
		case <-ctx.Done():
			cleaner.cleanupAll()
		case <-cancelDone:
		}
	}()

	helperDir, helperHash, err := installDownstreamHelpers(workDir)
	if err != nil {
		return err
	}

	// Snapshot producer base and candidate ONCE
	baseSnap, err := committedDownstream(ctx, plan.Producer.Root, plan.Producer.Base.SHA)
	if err != nil {
		return fmt.Errorf("snapshot producer base: %w", err)
	}
	var candSnap downstreamSource
	if plan.Producer.Candidate.Worktree {
		candSnap, err = localDownstream(ctx, plan.Producer.Root, "", plan.Producer.Candidate.OutputPaths...)
		if err != nil {
			return fmt.Errorf("snapshot producer working tree: %w", err)
		}
		if candSnap.Digest != plan.Producer.Candidate.TreeSHA256 {
			return errors.New("producer working tree changed during planning; re-run check")
		}
	} else {
		candSnap, err = committedDownstream(ctx, plan.Producer.Root, plan.Producer.Candidate.SHA)
		if err != nil {
			return fmt.Errorf("snapshot producer candidate: %w", err)
		}
	}

	buildStore := newProducerBuildStore(workDir, helperDir, helperHash, o.cacheDir, o.offline)
	if baseSnap.Digest != plan.Producer.Base.TreeSHA256 || candSnap.Digest != plan.Producer.Candidate.TreeSHA256 {
		return errors.New("producer snapshot digest mismatch")
	}

	// Bounded concurrency worker pool across selected suites
	n := len(plan.Suites)
	results := make([]suiteResultRecord, n)
	sem := make(chan struct{}, o.concurrency)
	var wg sync.WaitGroup
	var buildsMu sync.Mutex
	seenBuilds := map[string]bool{}

	recordBuild := func(b producerBuildRecord) {
		key := b.Side + ":" + b.TreeSHA256 + ":" + b.Image + ":" + b.Platform
		buildsMu.Lock()
		if !seenBuilds[key] {
			seenBuilds[key] = true
			report.ProducerBuilds = append(report.ProducerBuilds, b)
		}
		buildsMu.Unlock()
	}

	for i, suite := range plan.Suites {
		wg.Add(1)
		go func(idx int, s resolvedSuite) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = suiteResultRecord{
					Name:    s.Name,
					Origin:  s.Origin,
					Verdict: "inconclusive",
					Reason:  "cancelled",
				}
				return
			}
			res := runSingleSuite(ctx, client, cleaner, buildStore, recordBuild, workDir, helperDir, helperHash, o, plan.Producer, baseSnap, candSnap, s)
			results[idx] = res
		}(i, suite)
	}
	wg.Wait()

	report.Suites = results
	return nil
}

type runInRepoBridgeResolution struct {
	Supported   bool                  `json:"supported"`
	Reason      string                `json:"reason,omitempty"`
	Invocations []runInRepoInvocation `json:"invocations,omitempty"`
}

type runInRepoInvocation struct {
	Repo          string            `json:"repo"`
	Branch        string            `json:"branch"`
	Tag           string            `json:"tag"`
	Commit        string            `json:"commit"`
	Dir           string            `json:"dir"`
	Agent         string            `json:"agent"`
	BeforeInstall []string          `json:"before_install"`
	BeforeBuild   []string          `json:"before_build"`
	Build         []string          `json:"build"`
	BeforeTest    []string          `json:"before_test"`
	Test          []string          `json:"test"`
	Overrides     map[string]string `json:"overrides"`
	Callbacks     map[string]bool   `json:"callbacks"`
	Verify        bool              `json:"verify"`
}

var scriptName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_:.-]*$`)

func resolveBridgeCommands(s *resolvedSuite, inv runInRepoInvocation, files tree) {
	// Keep explicit overrides and avoid adding inferred tests to a callback-only suite.
	tests := s.Test
	inferConsumerDefaultsFromTree(s, files)
	if len(inv.Test) > 0 || inv.Callbacks["test"] || len(inv.Build) > 0 || inv.Callbacks["build"] {
		s.Test = tests
	}
	s.BeforeBuild = bridgeCommands(s.PackageManager, s.BeforeBuild, inv.BeforeBuild)
	s.Build = bridgeCommands(s.PackageManager, s.Build, inv.Build)
	s.BeforeTest = bridgeCommands(s.PackageManager, s.BeforeTest, inv.BeforeTest)
	s.Test = bridgeCommands(s.PackageManager, s.Test, inv.Test)
}

func bridgeCommands(pm string, configured commandList, captured []string) commandList {
	if len(configured) > 0 {
		return configured
	}
	var result commandList
	for _, cmd := range captured {
		if scriptName.MatchString(cmd) {
			result = append(result, commandSpec{Argv: []string{pm, "run", cmd}})
		} else {
			result = append(result, commandSpec{Shell: cmd})
		}
	}
	return result
}

func runSingleSuite(
	ctx context.Context,
	client *http.Client,
	cleaner *dockerCleaner,
	buildStore *producerBuildStore,
	recordBuild func(producerBuildRecord),
	workDir, helperDir, helperHash string,
	o checkOptions,
	producer *producerPlan,
	baseSnap, candSnap downstreamSource,
	s resolvedSuite,
) (res suiteResultRecord) {
	started := time.Now()
	res = suiteResultRecord{
		Name:           s.Name,
		Origin:         s.Origin,
		SourceName:     s.SourceName,
		SourceFile:     s.SourceFile,
		SourceFileHash: s.SourceFileHash,
		SourceRevision: s.SourceRevision,
		Consumer: suiteConsumerRecord{
			Repo:         s.Repo,
			Path:         s.Path,
			RequestedRef: s.Ref,
			Workdir:      s.Workdir,
		},
		Environment: suiteEnvironmentRecord{
			Image:       s.Image,
			AptPackages: slices.Clone(s.AptPackages),
			Services:    map[string]string{},
			ShmSize:     s.ShmSize,
			NetworkTest: s.NetworkTest,
		},
		PackageManager: s.PackageManager,
		VerifyMode:     s.VerifyMode,
		Env:            maps.Clone(s.Env),
		Gemfile:        s.Gemfile,
		Packages:       slices.Clone(s.Packages),
		TimeoutSec:     s.TimeoutSec,
		Verdict:        "inconclusive",
	}
	defer func() { res.ElapsedMs = time.Since(started).Milliseconds() }()

	suiteWork, err := os.MkdirTemp(workDir, "suite-"+sanitizeSuiteName(s.Name)+"-")
	if err != nil {
		res.Verdict, res.Reason = "setup_error", err.Error()
		return res
	}

	// Resolve dynamic invocations in a network-isolated worker before fetching the consumer.
	var bridgeMeta map[string]any
	var bridgeInvocation *runInRepoInvocation
	var sourceTarPath string
	if s.Origin == "run_in_repo" {
		if s.sourceRef == nil {
			res.Verdict, res.Reason = "setup_error", "missing external source tree for run_in_repo suite"
			return res
		}
		sourceTarPath = filepath.Join(suiteWork, "source.tar")
		if err := writeDownstreamTar(sourceTarPath, "source", s.sourceRef.source); err != nil {
			res.Verdict, res.Reason = "setup_error", err.Error()
			return res
		}
		bridgeRef := s.bridgeImageDigest
		if bridgeRef == "" {
			bridgeRef = s.Image
		}
		if bridgeRef == "" {
			bridgeRef = defaultImageForEcosystem("npm", "")
		}
		bridgeID, bridgePlatform, berr := resolveOrPullImage(ctx, bridgeRef, o.pullImages, o.offline)
		if berr != nil {
			res.Verdict, res.Reason = "setup_error", berr.Error()
			return res
		}
		res.Environment.BridgeImageDigest = bridgeID
		resolvedBridge, berr := resolveRunInRepoInWorker(ctx, cleaner, bridgeID, bridgePlatform, helperDir, sourceTarPath, s.SourceFile)
		if berr != nil {
			res.Verdict, res.Reason = "unsupported", fmt.Sprintf("isolated runInRepo evaluation failed: %v", berr)
			return res
		}
		if !resolvedBridge.Supported || len(resolvedBridge.Invocations) == 0 {
			res.Verdict, res.Reason = "unsupported", resolvedBridge.Reason
			return res
		}
		if len(resolvedBridge.Invocations) != 1 {
			res.Verdict, res.Reason = "unsupported", "expected exactly one runInRepo invocation per suite"
			return res
		}
		inv := resolvedBridge.Invocations[0]
		bridgeInvocation = &inv
		if inv.Repo == "" {
			res.Verdict, res.Reason = "unsupported", "runInRepo suite did not specify a downstream repository"
			return res
		}
		if s.snapshot != nil && s.Repo != normalizeGitHubRepo(inv.Repo) {
			res.Verdict, res.Reason = "setup_error", "recorded runInRepo repository changed"
			return res
		}
		s.Repo = normalizeGitHubRepo(inv.Repo)
		if s.snapshot == nil {
			if inv.Commit != "" {
				s.Ref = inv.Commit
			} else if inv.Tag != "" {
				s.Ref = inv.Tag
			} else if inv.Branch != "" {
				s.Ref = inv.Branch
			}
			if inv.Dir != "" && s.Workdir == "." {
				s.Workdir = inv.Dir
			}
			if inv.Agent != "" && s.PackageManager == "auto" {
				s.PackageManager = inv.Agent
			}
		}
		if !slices.Contains([]string{"auto", "npm", "pnpm", "yarn"}, s.PackageManager) {
			res.Verdict, res.Reason = "unsupported", "unsupported runInRepo agent: "+s.PackageManager
			return res
		}
		if s.Workdir != "." && !safePath(s.Workdir) {
			res.Verdict, res.Reason = "unsupported", "invalid runInRepo directory"
			return res
		}
		bridgeMeta = map[string]any{
			"suite_file":    s.SourceFile,
			"callbacks":     inv.Callbacks,
			"source_sha256": s.sourceRef.TreeSHA256,
		}
		res.Consumer.Repo = s.Repo
		res.Consumer.RequestedRef = s.Ref
		res.Consumer.Workdir = s.Workdir
	}

	// Pin the consumer once for all attempts.
	consumerSnap, cerr := fetchConsumerSnapshot(ctx, client, s)
	if cerr != nil {
		res.Verdict, res.Reason = "setup_error", cerr.Error()
		return res
	}
	res.Consumer.Revision = consumerSnap.Revision
	res.Consumer.TreeSHA256 = consumerSnap.Digest
	res.Consumer.LockfileHashes = extractLockfileHashes(consumerSnap.files, s.Workdir)

	// Infer any missing PM/test defaults from the real consumer snapshot
	if s.snapshot == nil {
		if bridgeInvocation != nil {
			// Preserve callback-only phases, without synthesizing an extra test.
			resolveBridgeCommands(&s, *bridgeInvocation, consumerSnap.files)
		} else {
			inferConsumerDefaultsFromTree(&s, consumerSnap.files)
		}
	}
	if bridgeInvocation != nil {
		bridgeMeta["before_install"] = bridgeCommands(s.PackageManager, nil, bridgeInvocation.BeforeInstall)
	}
	res.Environment.Image = s.Image
	res.Environment.AptPackages = s.AptPackages
	res.Environment.PidsLimit = s.PidsLimit
	// Only now are the consumer runtime, apt and service requirements known.
	workerImageID, platform, err := resolveEnvironment(ctx, s.Image, s.AptPackages, o)
	if err != nil {
		res.Verdict, res.Reason = "setup_error", err.Error()
		return res
	}
	res.Environment.ImageDigest = workerImageID
	res.Environment.Platform = platform

	var pgImageID, redisImageID string
	for _, svc := range s.Services {
		ref := svc
		if pinned, ok := s.serviceDigests[svc]; ok {
			ref = pinned
		}
		svcID, _, serr := resolveOrPullImage(ctx, ref, o.pullImages, o.offline)
		if serr != nil {
			res.Verdict, res.Reason = "setup_error", fmt.Sprintf("unavailable service %s: %v", svc, serr)
			return res
		}
		res.Environment.Services[svc] = svcID
		low := strings.ToLower(path.Base(svc))
		switch {
		case strings.HasPrefix(low, "postgres"):
			pgImageID = svcID
		case strings.HasPrefix(low, "redis"), strings.HasPrefix(low, "valkey"):
			redisImageID = svcID
		default:
			res.Verdict, res.Reason = "unsupported", "unknown service role: "+svc
			return res
		}
	}

	res.PackageManager = s.PackageManager
	res.EffectiveCommands = suiteEffectiveCommands{
		Setup:       s.Setup,
		BeforeBuild: s.BeforeBuild,
		Build:       s.Build,
		BeforeTest:  s.BeforeTest,
		Test:        s.Test,
		AfterTest:   s.AfterTest,
	}

	hasTest := len(s.Test) > 0 || (bridgeMeta != nil && hasBridgeCallback(bridgeMeta, "test"))
	hasBuild := len(s.Build) > 0 || (bridgeMeta != nil && hasBridgeCallback(bridgeMeta, "build"))
	if !hasTest && !hasBuild {
		res.Verdict, res.Reason = "inconclusive", "suite defines neither test nor build commands"
		return res
	}
	if hasTest {
		res.CheckKind = "test"
	} else {
		res.CheckKind = "build_only"
	}

	// A replay already pins the effective image, including any apt layer.
	buildRef, apt := producer.Image, producer.AptPackages
	if s.producerImageDigest != "" {
		buildRef, apt = s.producerImageDigest, nil
	}
	buildImageID, buildPlatform, err := resolveEnvironment(ctx, buildRef, apt, o)
	if err != nil {
		res.Verdict, res.Reason = "setup_error", fmt.Sprintf("producer environment: %v", err)
		return res
	}
	res.Environment.ProducerImageDigest = buildImageID
	build := func(side string, snap downstreamSource) producerBuildRecord {
		b, err := buildStore.buildOnce(ctx, cleaner, side, snap, producer, buildImageID, buildPlatform)
		if err != nil {
			b.Failed, b.FailureKind, b.Error = true, "setup_error", err.Error()
		}
		recordBuild(b)
		if b.Failed {
			res.Verdict = "setup_error"
			switch b.FailureKind {
			case "timeout", "unsupported":
				res.Verdict = b.FailureKind
			case "compile_error":
				res.Verdict = "base_failed"
			}
			res.FailedPhase, res.FailureKind, res.Reason = "producer_build", b.FailureKind, "producer "+side+": "+b.Error
		}
		return b
	}
	baseBuild := build("base", baseSnap)
	if baseBuild.Failed {
		return res
	}
	candBuild := build("candidate", candSnap)
	if candBuild.Failed {
		if candBuild.FailureKind != "compile_error" {
			return res
		}
		if baseSnap.Digest == candSnap.Digest {
			res.Verdict, res.Reason = "flaky", "identical producer snapshots produced different builds"
			return res
		}
		repeat := build("repeat", candSnap)
		if repeat.Failed && repeat.FailureKind != "compile_error" {
			return res
		}
		if !repeat.Failed || repeat.Error != candBuild.Error {
			res.Verdict, res.Reason = "flaky", "producer build failure did not reproduce"
			return res
		}
		rollback := build("rollback", baseSnap)
		if rollback.Failed {
			if rollback.FailureKind == "compile_error" {
				res.Verdict = "flaky"
			}
			return res
		}
		if rollback.Manifest.ManifestSHA256 != baseBuild.Manifest.ManifestSHA256 {
			res.Verdict, res.Reason = "inconclusive", "producer control build changed on rollback"
			return res
		}
		res.Verdict, res.Reason, res.ErrorDiff = "build_regression", "producer build failed twice between passing controls", candBuild.Error
		return res
	}

	// Prepare the consumer independently of either producer revision.
	consumerTar := filepath.Join(suiteWork, "consumer.tar")
	if err := writeDownstreamTar(consumerTar, "consumer", consumerSnap); err != nil {
		res.Verdict, res.Reason = "setup_error", err.Error()
		return res
	}

	// Reports omit empty maps and slices. Normalize those inputs before
	// hashing so a JSON round-trip cannot invalidate a prepared archive.
	if len(s.Env) == 0 {
		s.Env = nil
	}
	if len(s.Setup) == 0 {
		s.Setup = nil
	}
	prepInput := map[string]any{
		"ecosystem":       s.Ecosystem,
		"package_manager": s.PackageManager,
		"workdir":         s.Workdir,
		"gemfile":         s.Gemfile,
		"setup":           s.Setup,
		"env":             s.Env,
	}
	prepMounts := map[string]string{"consumer.tar": consumerTar}
	if bridgeMeta != nil {
		prepInput["bridge"] = bridgeMeta
		prepMounts["source.tar"] = sourceTarPath
	}
	prepInput["timeout_sec"] = s.TimeoutSec
	prepKeyRaw, _ := json.Marshal([]any{"consumer_prepare", helperHash, workerImageID, platform, consumerSnap.Digest, prepInput})
	prepTar := filepath.Join(suiteWork, "prepared.tar")
	if _, err := runCachedStage(ctx, o.cacheDir, o.offline, checksum(prepKeyRaw), prepTar, func(dst string) error {
		return runWorkerStageToFile(ctx, cleaner, workerImageID, platform, helperDir, "consumer_prepare", prepInput, prepMounts, "bridge", s.PidsLimit, s.ShmSize, time.Duration(s.TimeoutSec*float64(time.Second)), dst)
	}); err != nil {
		res.Verdict, res.FailedPhase, res.FailureKind, res.Reason = stageFailureKind(err, "setup_error"), "setup", stageFailureKind(err, "prepare_error"), err.Error()
		return res
	}

	// Execute each attempt in a fresh environment.
	runAttempt := func(side string, build producerBuildRecord) suiteAttemptRecord {
		att := executeSuiteAttempt(ctx, cleaner, workerImageID, platform, pgImageID, redisImageID, helperDir, prepTar, build.ArtifactTar, sourceTarPath, s, bridgeMeta, side)
		evaluateAttemptStatus(&att, s.VerifyMode)
		res.Attempts = append(res.Attempts, att)
		return att
	}

	baseAtt := runAttempt("base", baseBuild)
	if baseAtt.Status == "pass" {
		candAtt := runAttempt("candidate", candBuild)
		if (candAtt.Status == "fail" || candAtt.Status == "build_fail") && distinctProducerBuild(baseAtt, candAtt) {
			repAtt := runAttempt("repeat", candBuild)
			if repAtt.Status == candAtt.Status && repAtt.FailedPhase == candAtt.FailedPhase && repAtt.FailureSignature == candAtt.FailureSignature {
				_ = runAttempt("rollback", baseBuild)
			}
		}
	} else if baseAtt.Status == "fail" || baseAtt.Status == "build_fail" {
		candAtt := runAttempt("candidate", candBuild)
		if candAtt.Status == "pass" && distinctProducerBuild(baseAtt, candAtt) {
			repCand := runAttempt("repeat_candidate", candBuild)
			if repCand.Status == "pass" {
				_ = runAttempt("repeat_base", baseBuild)
			}
		}
	}

	verdict, reason, failedPhase, failureKind, errorDiff := classifySuiteVerdict(res.Attempts)
	res.Verdict = verdict
	res.Reason = reason
	res.FailedPhase = failedPhase
	res.FailureKind = failureKind
	res.ErrorDiff = errorDiff

	// Summarize what ran and what was skipped
	if len(res.Attempts) > 0 {
		last := res.Attempts[len(res.Attempts)-1]
		for _, p := range last.Phases {
			res.WhatRan = append(res.WhatRan, fmt.Sprintf("%s: %s", p.Phase, strings.Join(p.Commands, " && ")))
		}
		if last.Skipped > 0 {
			res.WhatSkipped = append(res.WhatSkipped, fmt.Sprintf("%d skipped test(s)", last.Skipped))
		}
	}
	return res
}

func hasBridgeCallback(bridge map[string]any, phase string) bool {
	cbs, ok := bridge["callbacks"].(map[string]bool)
	return ok && cbs[phase]
}

func fetchConsumerSnapshot(ctx context.Context, client *http.Client, s resolvedSuite) (downstreamSource, error) {
	if s.snapshot != nil {
		return *s.snapshot, nil
	}
	if s.Path != "" {
		// External sources may only reference relative fixture subtrees inside their source snapshot.
		if s.sourceRef != nil || s.SourceName != "" {
			if s.sourceRef == nil {
				return downstreamSource{}, fmt.Errorf("missing loaded source %q for fixture path %s", s.SourceName, s.Path)
			}
			rel, err := validateSourceRelativePath(s.Path)
			if err != nil {
				return downstreamSource{}, err
			}
			sub := extractSubtree(s.sourceRef.source, rel)
			if len(sub.files) > 0 {
				return sub, nil
			}
			return downstreamSource{}, fmt.Errorf("missing fixture %s in source %s", rel, s.SourceName)
		}
		return localDirSnapshot(ctx, s.Path, s.Repo)
	}
	if s.Repo == "" {
		return downstreamSource{}, errors.New("consumer target has neither repo nor path")
	}
	sha, err := resolveRemoteRef(ctx, client, s.Repo, s.Ref)
	if err != nil {
		return downstreamSource{}, err
	}
	return publicDownstream(ctx, client, s.Repo, sha, false)
}

func extractSubtree(parent downstreamSource, relDir string) downstreamSource {
	prefix := strings.Trim(path.Clean(relDir), "/")
	if prefix == "" || prefix == "." {
		return parent
	}
	prefix += "/"
	out := downstreamSource{
		Repository: parent.Repository,
		Revision:   parent.Revision,
		Local:      parent.Local,
		files:      tree{},
		links:      map[string]bool{},
	}
	for name, sf := range parent.files {
		if trimmed, ok := strings.CutPrefix(name, prefix); ok {
			out.files[trimmed] = sf
			if parent.links[name] {
				out.links[trimmed] = true
			}
		}
	}
	out.Digest = out.digest()
	return out
}

func extractLockfileHashes(files tree, workdir string) map[string]string {
	out := map[string]string{}
	for _, name := range []string{"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "Gemfile", "Gemfile.lock", "go.mod", "go.sum", "Cargo.lock"} {
		if f, ok := files[workdirJoin(workdir, name)]; ok {
			out[name] = checksum(f.data)
		}
	}
	return out
}

func resolveRunInRepoInWorker(
	ctx context.Context,
	cleaner *dockerCleaner,
	imageID, platform, helperDir, sourceTar, suiteRelFile string,
) (runInRepoBridgeResolution, error) {
	var res runInRepoBridgeResolution
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	name := randomName()
	cleaner.addContainer(name)
	defer cleaner.removeContainer(name)

	args := buildHardenedRunArgs(name, platform, "none", 512, "", "2g")
	args = append(args,
		"-v", helperDir+":/downstream:ro",
		"-v", sourceTar+":/inputs/source.tar:ro",
		"--entrypoint", "sh",
		imageID,
		"-ec",
		`tar -xf /inputs/source.tar --no-same-owner -C /tmp && exec node /downstream/run_in_repo_bridge.mjs resolve /tmp/source "$1"`,
		"bridge", suiteRelFile,
	)
	cmd := exec.CommandContext(runCtx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.MultiWriter(&stderr, progress(ctx))
	if err := cmd.Run(); err != nil {
		return res, fmt.Errorf("bridge exit: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &res); err != nil {
		return res, fmt.Errorf("invalid bridge output: %w (%s)", err, strings.TrimSpace(stdout.String()))
	}
	return res, nil
}

func executeSuiteAttempt(
	ctx context.Context,
	cleaner *dockerCleaner,
	imageID, platform, pgImageID, redisImageID, helperDir, prepTar, artifactsTar, sourceTar string,
	s resolvedSuite,
	bridgeMeta map[string]any,
	side string,
) suiteAttemptRecord {
	started := time.Now()
	att := suiteAttemptRecord{Side: side}
	timeout := time.Duration(s.TimeoutSec * float64(time.Second))
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()

	name := randomName()
	netMode := "none"
	var serviceEnv []string

	// Start isolated disposable services if configured
	if pgImageID != "" || redisImageID != "" {
		netName := name + "-net"
		if err := docker(runCtx, "network", "create", "--internal", netName); err != nil {
			att.ElapsedMs = time.Since(started).Milliseconds()
			att.Error = fmt.Sprintf("create internal service network: %v", err)
			return att
		}
		cleaner.addNetwork(netName)
		defer cleaner.removeNetwork(netName)
		netMode = netName

		if pgImageID != "" {
			dbName := name + "-db"
			password := randomName()
			cleaner.addContainer(dbName)
			defer cleaner.removeContainer(dbName)
			if err := docker(runCtx, postgresArgs(dbName, name, netName, password, pgImageID)...); err != nil {
				att.ElapsedMs = time.Since(started).Milliseconds()
				att.Error = fmt.Sprintf("start postgres service: %v", err)
				return att
			}
			readyCtx, stopReady := context.WithTimeout(runCtx, 60*time.Second)
			err := docker(readyCtx, "exec", dbName, "sh", "-ec", "until pg_isready -U postgres >/dev/null 2>&1; do sleep 1; done")
			stopReady()
			if err != nil {
				att.ElapsedMs = time.Since(started).Milliseconds()
				att.Error = fmt.Sprintf("postgres service failed readiness check: %v", err)
				return att
			}
			serviceEnv = append(serviceEnv,
				"DATABASE_URL=postgres://postgres:"+password+"@db/consumer_test",
				"PGHOST=db", "PGPORT=5432", "PGUSER=postgres", "PGPASSWORD="+password, "PGDATABASE=consumer_test",
			)
		}
		if redisImageID != "" {
			rcName := name + "-redis"
			cleaner.addContainer(rcName)
			defer cleaner.removeContainer(rcName)
			if err := docker(runCtx, redisArgs(rcName, name, netName, redisImageID)...); err != nil {
				att.ElapsedMs = time.Since(started).Milliseconds()
				att.Error = fmt.Sprintf("start redis service: %v", err)
				return att
			}
			readyCtx, stopReady := context.WithTimeout(runCtx, 30*time.Second)
			err := docker(readyCtx, "exec", rcName, "sh", "-ec", "until redis-cli ping >/dev/null 2>&1 || valkey-cli ping >/dev/null 2>&1; do sleep 1; done")
			stopReady()
			if err != nil {
				att.ElapsedMs = time.Since(started).Milliseconds()
				att.Error = fmt.Sprintf("redis service failed readiness check: %v", err)
				return att
			}
			serviceEnv = append(serviceEnv, "REDIS_URL=redis://redis:6379/0")
		}
	} else if s.NetworkTest == "explicit_online" {
		netMode = "bridge"
	}

	inputPayload := map[string]any{
		"ecosystem":         s.Ecosystem,
		"package_manager":   s.PackageManager,
		"workdir":           s.Workdir,
		"gemfile":           s.Gemfile,
		"selected_packages": s.Packages,
		"before_build":      s.BeforeBuild,
		"build":             s.Build,
		"before_test":       s.BeforeTest,
		"test":              s.Test,
		"after_test":        s.AfterTest,
		"env":               s.Env,
		"timeout_sec":       timeout.Seconds(),
	}
	if bridgeMeta != nil {
		inputPayload["bridge"] = bridgeMeta
	}

	mounts := map[string]string{
		"prepared.tar":  prepTar,
		"artifacts.tar": artifactsTar,
	}
	if sourceTar != "" {
		mounts["source.tar"] = sourceTar
	}

	cleaner.addContainer(name)
	defer cleaner.removeContainer(name)

	inputJSON, _ := json.Marshal(inputPayload)
	args := buildHardenedRunArgs(name, platform, netMode, s.PidsLimit, s.ShmSize, "4g")
	args = append(args,
		"-e", "COMMITKIN_INPUT="+string(inputJSON),
		"-v", helperDir+":/downstream:ro",
	)
	for _, kv := range serviceEnv {
		args = append(args, "-e", kv)
	}
	for dstName, hostPath := range mounts {
		args = append(args, "-v", hostPath+":/inputs/"+dstName+":ro")
	}
	args = append(args, "--entrypoint", "python3", imageID, "-I", "/downstream/worker.py", "attempt")

	cmd := exec.CommandContext(runCtx, "docker", args...)
	var stdout limitedLog
	var stderr logTail
	cmd.Stdout = &stdout
	cmd.Stderr = io.MultiWriter(&stderr, progress(ctx))
	err := cmd.Run()
	att.ElapsedMs = time.Since(started).Milliseconds()

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		att.TimedOut = true
		att.FailedPhase = "test"
		return att
	}
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if idx := strings.LastIndex(msg, "COMMITKIN_WORKER_ERROR:"); idx >= 0 {
			msg = strings.TrimSpace(msg[idx+len("COMMITKIN_WORKER_ERROR:"):])
		}
		if msg == "" {
			msg = err.Error()
		}
		att.Error = msg
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 4 {
			att.Status = "unsupported"
		}
		return att
	}
	if stdout.overflow || json.Unmarshal(stdout.Bytes(), &att) != nil {
		att.Error = "worker produced invalid or truncated attempt report"
		return att
	}
	att.Side = side
	att.ElapsedMs = time.Since(started).Milliseconds()
	return att
}

type workerStageError struct {
	kind    string
	message string
}

func (e *workerStageError) Error() string { return e.message }

func stageFailureKind(err error, fallback string) string {
	var failure *workerStageError
	if errors.As(err, &failure) {
		return failure.kind
	}
	return fallback
}

func runWorkerStageToFile(
	ctx context.Context,
	cleaner *dockerCleaner,
	imageID, platform, helperDir, stage string,
	inputPayload map[string]any,
	mounts map[string]string,
	network string,
	pidsLimit int,
	shmSize string,
	timeout time.Duration,
	dstFile string,
) error {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	name := randomName()
	cleaner.addContainer(name)
	defer cleaner.removeContainer(name)

	inputJSON, err := json.Marshal(inputPayload)
	if err != nil {
		return err
	}
	args := buildHardenedRunArgs(name, platform, network, pidsLimit, shmSize, "4g")
	args = append(args,
		"-e", "COMMITKIN_INPUT="+string(inputJSON),
		"-v", helperDir+":/downstream:ro",
	)
	for dstName, hostPath := range mounts {
		args = append(args, "-v", hostPath+":/inputs/"+dstName+":ro")
	}
	args = append(args, "--entrypoint", "python3", imageID, "-I", "/downstream/worker.py", stage)

	f, err := os.OpenFile(dstFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(runCtx, "docker", args...)
	var stderr logTail
	cmd.Stdout = f
	cmd.Stderr = io.MultiWriter(&stderr, progress(ctx))
	err = cmd.Run()
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(dstFile)
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return &workerStageError{"timeout", fmt.Sprintf("%s timed out after %s", stage, timeout)}
		}
		msg := strings.TrimSpace(string(stderr))
		if idx := strings.LastIndex(msg, "COMMITKIN_WORKER_ERROR:"); idx >= 0 {
			msg = strings.TrimSpace(msg[idx+len("COMMITKIN_WORKER_ERROR:"):])
		}
		if exit, ok := err.(*exec.ExitError); ok {
			switch exit.ExitCode() {
			case 3:
				if stage == "producer_build" && msg != "" {
					return &workerStageError{"compile_error", msg}
				}
			case 4:
				return &workerStageError{"unsupported", msg}
			case 124:
				return &workerStageError{"timeout", msg}
			}
		}
		return fmt.Errorf("%s failed: %w: %s", stage, err, msg)
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Chmod(dstFile, 0444)
}

func buildHardenedRunArgs(name, platform, network string, pidsLimit int, shmSize, memory string) []string {
	if pidsLimit <= 0 {
		pidsLimit = 1024
	}
	args := []string{
		"run", "--rm", "--pull=never",
		"--name", name,
		"--label", "commitkin.downstream=1",
		"--network", network,
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--read-only",
		"--cpus=2",
		"--memory=" + memory,
		fmt.Sprintf("--pids-limit=%d", pidsLimit),
		"--user=65534:65534",
		"--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=3g",
		"--workdir=/tmp",
		"--log-driver=none",
		"-e", "HOME=/tmp",
		"-e", "CI=true",
		"-e", "XDG_CACHE_HOME=/tmp/.cache",
		"-e", "XDG_CONFIG_HOME=/tmp/.config",
	}
	if platform != "" {
		args = append(args, "--platform="+platform)
	}
	if shmSize != "" {
		args = append(args, "--shm-size="+shmSize)
	}
	// Scrub proxy env vars to prevent Docker daemon/client credential injection
	for _, proxy := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "FTP_PROXY", "NO_PROXY"} {
		args = append(args, "-e", proxy+"=", "-e", strings.ToLower(proxy)+"=")
	}
	return args
}
