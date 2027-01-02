package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

type replayInputIssue struct {
	Scope   string `json:"scope"`
	Input   string `json:"input"`
	Message string `json:"message"`
}

type replayReport struct {
	downstreamCheckReport
	OriginalResultFile string             `json:"original_result_file,omitempty"`
	UnavailableInputs  []replayInputIssue `json:"unavailable_inputs,omitempty"`
	VerdictComparison  map[string]string  `json:"verdict_comparison,omitempty"` // suite -> "matched" | "changed (was X, now Y)"
}

func runDownstreamReplay(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	var suiteFilter []string
	var concurrency int
	var cacheDir, resultOut, summaryFile string
	var offline, allowSetup, human, jsonOut, verbose bool
	fs.Func("suite", "replay only the named suite(s)", func(s string) error {
		for part := range strings.SplitSeq(s, ",") {
			if p := strings.TrimSpace(part); p != "" {
				suiteFilter = append(suiteFilter, p)
			}
		}
		return nil
	})
	fs.IntVar(&concurrency, "concurrency", 2, "maximum number of suites to replay concurrently (1–16)")
	fs.StringVar(&cacheDir, "cache-dir", "", "private local cache directory (mode 0700)")
	fs.StringVar(&resultOut, "result-out", "", "write replayed JSON result to this file")
	fs.StringVar(&summaryFile, "summary-file", "", "write replayed Markdown summary to this file")
	fs.BoolVar(&offline, "offline-setup", false, "require cached dependencies; never connect setup to network")
	fs.BoolVar(&allowSetup, "allow-setup", false, "authorize isolated Docker execution")
	fs.BoolVar(&human, "human", false, "readable summary instead of JSON")
	fs.BoolVar(&jsonOut, "json", false, "output JSON even on a terminal")
	fs.BoolVar(&verbose, "verbose", false, "stream container logs to stderr")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: commitkin replay <result.json | -> [--suite NAME...] [--concurrency N] [--allow-setup]")
		fmt.Fprintln(fs.Output(), "Rerun a recorded Downstream CI comparison at its exact resolved inputs. Reports unavailable inputs explicitly.")
		fs.PrintDefaults()
	}

	positional, err := parseDownstreamArgs(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	rep := replayReport{
		downstreamCheckReport: downstreamCheckReport{
			Version:   1,
			Command:   "replay",
			StartedAt: time.Now().UTC(),
			Suites:    []suiteResultRecord{},
			Verdict:   "incomplete",
		},
		VerdictComparison: map[string]string{},
	}
	if err == nil && len(positional) != 1 {
		err = errors.New("supply one recorded result JSON file (or - for stdin)")
	}
	if err == nil && human && jsonOut {
		err = errors.New("choose either --human or --json")
	}
	if err == nil && (concurrency < 1 || concurrency > 16) {
		err = errors.New("--concurrency must be between 1 and 16")
	}

	if err == nil && offline && cacheDir == "" {
		err = errors.New("--offline-setup requires --cache-dir")
	}
	var recorded downstreamCheckReport
	if err == nil {
		rep.OriginalResultFile = positional[0]
		var raw []byte
		if positional[0] == "-" {
			raw, err = io.ReadAll(io.LimitReader(os.Stdin, 32<<20))
		} else {
			raw, err = readBoundedFile(positional[0], 32<<20)
		}
		if err == nil {
			if uerr := json.Unmarshal(raw, &recorded); uerr != nil || recorded.Version != 1 || recorded.Producer == nil {
				err = errors.New("invalid or unsupported Downstream CI result JSON")
			}
		}
	}

	if err == nil && recorded.Producer.Candidate.Worktree {
		paths, e := worktreeReportPaths(ctx, recorded.Producer.Root, []string{resultOut, summaryFile})
		if e != nil {
			err = e
		} else {
			candidate := &recorded.Producer.Candidate
			for _, output := range paths {
				if !slices.Contains(candidate.OutputPaths, output) {
					candidate.OutputPaths = append(candidate.OutputPaths, output)
				}
			}
		}
	}
	if err == nil {
		ctx = localOutput(ctx, verbose)
		issues, plan := validateReplayInputs(ctx, client, recorded, suiteFilter)
		rep.UnavailableInputs = issues
		if len(issues) > 0 {
			var msgs []string
			for _, iss := range issues {
				msgs = append(msgs, fmt.Sprintf("%s (%s): %s", iss.Scope, iss.Input, iss.Message))
			}
			err = errors.New("unavailable replay inputs: " + strings.Join(msgs, "; "))
		} else if !allowSetup {
			err = errors.New("all recorded inputs verified; pass --allow-setup to execute the pinned replay in Docker")
		} else {
			rep.Producer = plan.Producer
			rep.Sources = plan.Sources
			o := checkOptions{
				concurrency: concurrency,
				cacheDir:    cacheDir,
				resultOut:   resultOut,
				summaryFile: summaryFile,
				pullImages:  false, // Replay requires exact recorded image digests!
				offline:     offline,
				allowSetup:  true,
				verbose:     verbose,
			}
			err = executeDownstreamPlan(ctx, client, o, plan, &rep.downstreamCheckReport)
			if err == nil {
				origByName := map[string]string{}
				for _, s := range recorded.Suites {
					origByName[s.Name] = s.Verdict
				}
				for _, s := range rep.Suites {
					orig := origByName[s.Name]
					if s.Verdict == orig {
						rep.VerdictComparison[s.Name] = "matched"
					} else {
						rep.VerdictComparison[s.Name] = fmt.Sprintf("changed (was %s, now %s)", orig, s.Verdict)
					}
				}
			}
		}
	}

	rep.ElapsedMs = time.Since(rep.StartedAt).Milliseconds()
	if err != nil {
		rep.Error = err.Error()
	}
	rep.finalizeSummary()
	if resultOut != "" {
		rep.ResultFile = resultOut
		rep.ReplayCommand = "commitkin replay " + shellQuoteArg(resultOut) + " --allow-setup"
	}
	if rep.Producer != nil {
		if writeErr := writeReportFiles(rep.downstreamCheckReport, resultOut, summaryFile); writeErr != nil && rep.Error == "" {
			rep.Error = writeErr.Error()
			rep.finalizeSummary()
		}
	}

	useHuman := (human && !jsonOut) || (!jsonOut && isTerminal(os.Stdout))
	if useHuman {
		fmt.Print(renderCheckHuman(rep.downstreamCheckReport))
		if len(rep.UnavailableInputs) > 0 {
			fmt.Println("\nUnavailable replay inputs:")
			for _, iss := range rep.UnavailableInputs {
				fmt.Printf("  - [%s] %s: %s\n", iss.Scope, iss.Input, iss.Message)
			}
		}
		if len(rep.VerdictComparison) > 0 {
			fmt.Println("\nReplay comparison vs recorded verdicts:")
			for _, name := range sortedKeys(rep.VerdictComparison) {
				fmt.Printf("  - %s: %s\n", name, rep.VerdictComparison[name])
			}
		}
	} else {
		_ = json.NewEncoder(os.Stdout).Encode(rep)
	}
	return rep.exitCode()
}

func validateReplayInputs(ctx context.Context, client *http.Client, recorded downstreamCheckReport, suiteFilter []string) ([]replayInputIssue, downstreamPlanReport) {
	var issues []replayInputIssue
	plan := downstreamPlanReport{
		Version:  1,
		Command:  "replay",
		Producer: recorded.Producer,
		Sources:  recorded.Sources,
		Verdict:  "planned",
	}
	if !supportedWorkerEcosystem(plan.Producer.Ecosystem) {
		issues = append(issues, replayInputIssue{"producer", plan.Producer.Ecosystem, "unsupported ecosystem"})
	}
	// 1. Verify producer root & exact base/candidate revisions or working tree digest
	if _, err := os.Stat(recorded.Producer.Root); err != nil {
		issues = append(issues, replayInputIssue{Scope: "producer", Input: recorded.Producer.Root, Message: "producer repository path is unavailable"})
	} else {
		if snap, err := committedDownstream(ctx, recorded.Producer.Root, recorded.Producer.Base.SHA); err != nil || snap.Digest != recorded.Producer.Base.TreeSHA256 {
			issues = append(issues, replayInputIssue{Scope: "producer", Input: recorded.Producer.Base.SHA, Message: "recorded base commit is unavailable in producer git repo"})
		}
		if recorded.Producer.Candidate.Worktree {
			wt, err := localDownstream(ctx, recorded.Producer.Root, "", recorded.Producer.Candidate.OutputPaths...)
			if err != nil {
				issues = append(issues, replayInputIssue{Scope: "producer", Input: "WORKTREE", Message: fmt.Sprintf("cannot inspect local working tree: %v", err)})
			} else if wt.Digest != recorded.Producer.Candidate.TreeSHA256 {
				issues = append(issues, replayInputIssue{
					Scope:   "producer",
					Input:   "WORKTREE",
					Message: fmt.Sprintf("working tree content changed (recorded %s, current %s); commit candidate revisions for portable replay", shortRev(recorded.Producer.Candidate.TreeSHA256), shortRev(wt.Digest)),
				})
			}
		} else if snap, err := committedDownstream(ctx, recorded.Producer.Root, recorded.Producer.Candidate.SHA); err != nil || snap.Digest != recorded.Producer.Candidate.TreeSHA256 {
			issues = append(issues, replayInputIssue{Scope: "producer", Input: recorded.Producer.Candidate.SHA, Message: "recorded candidate commit is unavailable in producer git repo"})
		}
	}

	head := plan.Producer.Candidate.SHA
	if plan.Producer.Candidate.Worktree {
		head = ""
	}
	if err := checkProducerExclusions(ctx, plan.Producer.Root, plan.Producer.Base.SHA, head, plan.Producer.Candidate.OutputPaths); err != nil {
		issues = append(issues, replayInputIssue{"producer", "snapshot", err.Error()})
	}

	selected := func(name string) bool { return len(suiteFilter) == 0 || slices.Contains(suiteFilter, name) }
	required := map[string]bool{}
	for _, s := range recorded.Suites {
		if selected(s.Name) {
			required[s.SourceName] = true
		}
	}
	sources := map[string]*resolvedSource{}
	for i := range plan.Sources {
		src := &plan.Sources[i]
		if !required[src.Name] {
			continue
		}
		var snap downstreamSource
		var err error
		if src.Path != "" {
			snap, err = localDirSnapshot(ctx, src.Path, src.Repo)
		} else {
			snap, err = publicDownstream(ctx, client, src.Repo, src.Revision, false)
		}
		if err != nil || snap.Digest != src.TreeSHA256 {
			msg := "recorded source tree changed"
			if err != nil {
				msg = err.Error()
			}
			issues = append(issues, replayInputIssue{"source:" + src.Name, src.Revision, msg})
			continue
		}
		src.source = snap
		sources[src.Name] = src
	}
	images := map[string]bool{}
	for _, b := range recorded.ProducerBuilds {
		images[b.Image] = true
	}
	seen := map[string]bool{}
	for _, s := range recorded.Suites {
		if !selected(s.Name) {
			continue
		}
		scope := "suite:" + s.Name
		if seen[s.Name] {
			issues = append(issues, replayInputIssue{scope, s.Name, "duplicate suite identity"})
			continue
		}
		seen[s.Name] = true
		src := sources[s.SourceName]
		if s.SourceName != "" && (src == nil || src.Revision != s.SourceRevision || checksum(src.source.files[s.SourceFile].data) != s.SourceFileHash) {
			issues = append(issues, replayInputIssue{scope, s.SourceFile, "source snapshot unavailable or changed"})
			continue
		}
		env := s.Environment
		verifyImage := func(role, id string) {
			if !imageDigest.MatchString(id) {
				issues = append(issues, replayInputIssue{scope, role, "missing immutable image digest"})
			} else if _, _, err := inspectLocalLinuxImage(ctx, id); err != nil {
				issues = append(issues, replayInputIssue{scope, role + " " + id, "image unavailable locally"})
			}
		}
		verifyImage("worker", env.ImageDigest)
		if s.Origin == "run_in_repo" {
			verifyImage("bridge", env.BridgeImageDigest)
		}
		for ref, id := range env.Services {
			verifyImage(ref, id)
		}
		if env.ProducerImageDigest == "" && len(images) == 1 {
			for id := range images {
				env.ProducerImageDigest = id
			}
		}
		if !images[env.ProducerImageDigest] {
			issues = append(issues, replayInputIssue{scope, "producer", "missing matching producer build image"})
		} else {
			verifyImage("producer", env.ProducerImageDigest)
		}
		c := s.Consumer
		rs := resolvedSuite{
			Name: s.Name, Origin: s.Origin, SourceName: s.SourceName, SourceFile: s.SourceFile,
			SourceFileHash: s.SourceFileHash, SourceRevision: s.SourceRevision, sourceRef: src,
			Repo: c.Repo, Path: c.Path, Ref: c.Revision, Workdir: c.Workdir,
			Ecosystem: recorded.Producer.Ecosystem, PackageManager: s.PackageManager,
			Image: env.ImageDigest, Services: sortedKeys(env.Services), serviceDigests: env.Services,
			producerImageDigest: env.ProducerImageDigest, bridgeImageDigest: env.BridgeImageDigest,
			ShmSize: env.ShmSize, PidsLimit: env.PidsLimit, Packages: s.Packages, Gemfile: s.Gemfile,
			Setup: s.EffectiveCommands.Setup, BeforeBuild: s.EffectiveCommands.BeforeBuild,
			Build: s.EffectiveCommands.Build, BeforeTest: s.EffectiveCommands.BeforeTest,
			Test: s.EffectiveCommands.Test, AfterTest: s.EffectiveCommands.AfterTest,
			Env: s.Env, TimeoutSec: s.TimeoutSec, NetworkTest: env.NetworkTest, VerifyMode: s.VerifyMode,
		}
		if c.Path == "" && !revisionPattern.MatchString(c.Revision) {
			issues = append(issues, replayInputIssue{scope, c.Repo, "missing pinned consumer revision"})
			continue
		}
		snap, err := fetchConsumerSnapshot(ctx, client, rs)
		if err != nil || c.TreeSHA256 != snap.Digest {
			msg := fmt.Sprintf("consumer snapshot changed (recorded %s, current %s)", shortRev(c.TreeSHA256), shortRev(snap.Digest))
			if err != nil {
				msg = err.Error()
			}
			issues = append(issues, replayInputIssue{scope, c.Path + c.Repo, msg})
			continue
		}
		rs.snapshot = &snap
		plan.Suites = append(plan.Suites, rs)
	}
	if len(plan.Suites) == 0 && len(issues) == 0 {
		issues = append(issues, replayInputIssue{Scope: "replay", Input: "suites", Message: "no recorded suites matched the selection"})
	}
	return issues, plan
}
