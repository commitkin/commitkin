package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var nonCodeCommitRe = regexp.MustCompile(`^(?:release|docs)[:(]`)

type ecosystemBisectStep struct {
	CommitSHA  string `json:"commit_sha"`
	Subject    string `json:"subject"`
	Result     string `json:"result"` // "good", "bad", "skip"
	Verdict    string `json:"verdict,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

type ecosystemBisectReport struct {
	Version        int                   `json:"version"`
	Command        string                `json:"command"`
	EcosystemName  string                `json:"ecosystem_name"`
	ProducerRepo   string                `json:"producer_repo"`
	GoodRef        string                `json:"good_ref"`
	BadRef         string                `json:"bad_ref"`
	Suites         []string              `json:"suites"`
	FirstBadCommit string                `json:"first_bad_commit,omitempty"`
	FirstBadInfo   string                `json:"first_bad_info,omitempty"`
	Steps          []ecosystemBisectStep `json:"steps"`
	DurationMS     int64                 `json:"duration_ms"`
	Error          string                `json:"error,omitempty"`
}

func executeEcosystemBisectCLI(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("ecosystem bisect", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to commitkin.ecosystem.yml")
	goodRef := fs.String("good", "", "last known good producer ref (commit or tag, required)")
	badRef := fs.String("bad", "", "known bad producer ref (default branch/HEAD)")
	repo := fs.String("repo", "", "producer repository override")
	branch := fs.String("branch", "", "producer branch")
	runtimeMode := fs.String("runtime", "docker", "execution runtime: docker or host")
	cacheDir := fs.String("cache-dir", "", "cache directory")
	verbose := fs.Bool("verbose", false, "stream logs to stderr")
	human := fs.Bool("human", false, "human-readable output")
	asJSON := fs.Bool("json", false, "JSON output")

	orderedArgs, pos := splitFlagsAndPositionals(args, map[string]bool{
		"config": true, "good": true, "bad": true, "repo": true, "branch": true,
		"runtime": true, "cache-dir": true,
	})
	if err := fs.Parse(orderedArgs); err != nil {
		return 2
	}
	if strings.TrimSpace(*goodRef) == "" {
		fmt.Fprintln(os.Stderr, "supply --good <commit|tag>")
		return 2
	}
	cfg, resolvedPath, digest, err := loadEcosystemConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	suites, err := cfg.selectSuites(pos, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	started := time.Now()
	prodRepo := *repo
	if prodRepo == "" {
		prodRepo = cfg.Producer.Repo
	}
	bad := *badRef
	if bad == "" {
		bad = *branch
	}
	if bad == "" {
		bad = cfg.Producer.DefaultBranch
	}
	if bad == "" {
		bad = "main"
	}

	opts := ecosystemRunOptions{
		ConfigPath: resolvedPath,
		Suites:     suites,
		Repo:       prodRepo,
		Mode:       "single",
		Runtime:    *runtimeMode,
		CacheDir:   *cacheDir,
		Verbose:    *verbose,
		NoRegistry: false,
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

	pinnedSuites := make([]resolvedSuite, 0, len(suites))
	for _, name := range suites {
		rs, err := cfg.resolveSuite(name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		pinnedSuites = append(pinnedSuites, rs)
	}

	bisectDir, err := os.MkdirTemp("", "commitkin-eco-bisect-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer os.RemoveAll(bisectDir)

	repoDir := filepath.Join(bisectDir, "producer")
	if _, err := checkoutGitRepo(ctx, prodRepo, bad, "", repoDir, false); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	// Ensure goodRef is fetched in case it is a tag or non-branch commit.
	_ = runGitSimple(ctx, repoDir, "fetch", "--tags", "origin", *goodRef)

	report := ecosystemBisectReport{
		Version:       1,
		Command:       "ecosystem bisect",
		EcosystemName: cfg.Name,
		ProducerRepo:  prodRepo,
		GoodRef:       *goodRef,
		BadRef:        bad,
		Suites:        suites,
	}

	testCurrentCommit := func(sha string) (string, string, int64) {
		stepStart := time.Now()
		target := producerTarget{Repo: repoDir, Commit: sha}
		for _, rs := range pinnedSuites {
			res := eng.runSuite(ctx, rs, producerTarget{}, target, "single")
			if len(res.ResolvedRevisions) > 0 {
				if eng.opts.PinnedRevs == nil {
					eng.opts.PinnedRevs = map[string]string{}
				}
				for repoKey, rev := range res.ResolvedRevisions {
					if _, exists := eng.opts.PinnedRevs[repoKey]; !exists && rev != "" {
						eng.opts.PinnedRevs[repoKey] = rev
					}
				}
			}
			if outcome := bisectResult(res); outcome != "good" {
				return outcome, res.Verdict, time.Since(stepStart).Milliseconds()
			}
		}
		return "good", "passed", time.Since(stepStart).Milliseconds()
	}

	headSHA := gitHeadSHA(ctx, repoDir)
	outcome, verdict, dur := testCurrentCommit(headSHA)
	report.Steps = append(report.Steps, ecosystemBisectStep{
		CommitSHA:  headSHA,
		Subject:    gitCommitSubject(ctx, repoDir),
		Result:     outcome,
		Verdict:    verdict,
		DurationMS: dur,
	})
	if outcome != "bad" {
		report.Error = "starting bad commit did not establish a verified test failure"
		report.DurationMS = time.Since(started).Milliseconds()
		outputBisectReport(report, ecosystemPreferHuman(*human, *asJSON))
		return 2
	}

	if err := runGitSimple(ctx, repoDir, "bisect", "start", "HEAD", *goodRef); err != nil {
		report.Error = err.Error()
		report.DurationMS = time.Since(started).Milliseconds()
		outputBisectReport(report, ecosystemPreferHuman(*human, *asJSON))
		return 2
	}
	defer func() {
		_ = runGitSimple(context.Background(), repoDir, "bisect", "reset")
	}()

	for {
		curSHA := gitHeadSHA(ctx, repoDir)
		subj := gitCommitSubject(ctx, repoDir)
		var bisectCmd string
		if nonCodeCommitRe.MatchString(subj) {
			report.Steps = append(report.Steps, ecosystemBisectStep{
				CommitSHA: curSHA,
				Subject:   subj,
				Result:    "skip",
			})
			bisectCmd = "skip"
		} else {
			resLabel, v, d := testCurrentCommit(curSHA)
			report.Steps = append(report.Steps, ecosystemBisectStep{
				CommitSHA:  curSHA,
				Subject:    subj,
				Result:     resLabel,
				Verdict:    v,
				DurationMS: d,
			})
			bisectCmd = resLabel
		}
		_ = runGitSimple(ctx, repoDir, "reset", "--hard", "HEAD")
		out, err := exec.CommandContext(ctx, "git", "-C", repoDir, "bisect", bisectCmd).CombinedOutput()
		text := string(out)
		if err != nil {
			if strings.Contains(text, "only 'skip'ped commits left") {
				report.Error = strings.TrimSpace(text)
				break
			}
			report.Error = fmt.Sprintf("git bisect %s failed: %v (%s)", bisectCmd, err, strings.TrimSpace(text))
			break
		}
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "bisecting:") {
			firstLine := strings.Split(strings.TrimSpace(text), "\n")[0]
			if fields := strings.Fields(firstLine); len(fields) > 0 && len(fields[0]) == 40 && isHex(fields[0]) {
				report.FirstBadCommit = fields[0]
			}
			report.FirstBadInfo = strings.TrimSpace(text)
			break
		}
	}

	report.DurationMS = time.Since(started).Milliseconds()
	outputBisectReport(report, ecosystemPreferHuman(*human, *asJSON))
	if report.Error != "" {
		return 2
	}
	return 0
}

func gitHeadSHA(ctx context.Context, dir string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitCommitSubject(ctx context.Context, dir string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "log", "-1", "--format=%s").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func bisectResult(res ecosystemSuiteResult) string {
	if res.ArtifactVerified && res.Revision != "" {
		switch res.Verdict {
		case "passed":
			return "good"
		case "test_failure":
			return "bad"
		}
	}
	return "skip"
}

func outputBisectReport(r ecosystemBisectReport, human bool) {
	if !human {
		printEcosystemJSON(r)
		return
	}
	fmt.Printf("Bisect %s (%s -> %s) on %s\n", r.ProducerRepo, r.GoodRef, r.BadRef, strings.Join(r.Suites, ", "))
	for _, st := range r.Steps {
		fmt.Printf("  %-4s %s  %s (%s)\n", st.Result, shortSHA(st.CommitSHA), st.Subject, (time.Duration(st.DurationMS) * time.Millisecond).Round(time.Second))
	}
	if r.FirstBadCommit != "" {
		fmt.Printf("\nFirst bad commit: %s\n%s\n", r.FirstBadCommit, r.FirstBadInfo)
	}
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, r.Error)
	}
}
