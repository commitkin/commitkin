package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

type substitutedPackage struct {
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	ArtifactSHA256 string            `json:"artifact_sha256"`
	FilesSHA256    string            `json:"files_sha256"`
	Copies         int               `json:"copies"`
	NativeBinaries map[string]string `json:"native_binaries,omitempty"`
}

type loadedBinaryRecord struct {
	Package string `json:"package"`
	File    string `json:"file"`
	SHA256  string `json:"sha256"`
}

type phaseRecord struct {
	Phase     string   `json:"phase"`
	Commands  []string `json:"commands,omitempty"`
	ExitCode  int      `json:"exit_code"`
	TimedOut  bool     `json:"timed_out,omitempty"`
	ElapsedMs int64    `json:"elapsed_ms"`
}

type suiteAttemptRecord struct {
	Side               string                       `json:"side"`   // base | candidate | repeat | rollback | repeat_candidate | repeat_base
	Status             string                       `json:"status"` // pass | fail | build_fail | skipped | unverified_load | inconclusive | timeout | setup_error
	ElapsedMs          int64                        `json:"elapsed_ms"`
	CheckKind          string                       `json:"check_kind"` // test | build_only | empty
	PackageManager     string                       `json:"package_manager,omitempty"`
	ManifestSHA256     string                       `json:"manifest_sha256,omitempty"`
	RuntimeABI         string                       `json:"runtime_abi,omitempty"`
	InstalledSHA256    string                       `json:"installed_sha256,omitempty"`
	DependenciesSHA256 string                       `json:"dependencies_sha256,omitempty"`
	Substituted        []substitutedPackage         `json:"substituted,omitempty"`
	NativeBinaries     map[string]map[string]string `json:"native_binaries,omitempty"`
	LoadedPackages     []string                     `json:"loaded_packages,omitempty"`
	LoadedFiles        []string                     `json:"loaded_files,omitempty"`
	LoadedBinaries     []loadedBinaryRecord         `json:"loaded_binaries,omitempty"`
	BinaryVerified     bool                         `json:"binary_verified"`
	BinaryErrors       []string                     `json:"binary_errors,omitempty"`
	Phases             []phaseRecord                `json:"phases,omitempty"`
	FailedPhase        string                       `json:"failed_phase,omitempty"`
	TimedOut           bool                         `json:"timed_out,omitempty"`
	ExitCode           int                          `json:"exit_code"`
	RecognizedTests    bool                         `json:"recognized_tests"`
	Passed             int                          `json:"passed"`
	Failed             int                          `json:"failed"`
	Skipped            int                          `json:"skipped"`
	Failures           []string                     `json:"failures,omitempty"`
	FailureSignature   string                       `json:"failure_signature,omitempty"`
	Locations          []string                     `json:"locations,omitempty"`
	TestsSHA256        string                       `json:"tests_sha256,omitempty"`
	OutputTail         string                       `json:"output_tail,omitempty"`
	Error              string                       `json:"error,omitempty"`
}

type suiteEnvironmentRecord struct {
	BridgeImageDigest   string            `json:"bridge_image_digest,omitempty"`
	ProducerImageDigest string            `json:"producer_image_digest,omitempty"`
	PidsLimit           int               `json:"pids_limit,omitempty"`
	Image               string            `json:"image"`
	ImageDigest         string            `json:"image_digest"`
	Platform            string            `json:"platform"`
	AptPackages         []string          `json:"apt_packages,omitempty"`
	Services            map[string]string `json:"services,omitempty"` // ref -> sha256 digest
	ShmSize             string            `json:"shm_size,omitempty"`
	NetworkTest         string            `json:"network_test"`
}

type suiteConsumerRecord struct {
	Repo           string            `json:"repo,omitempty"`
	Path           string            `json:"path,omitempty"`
	RequestedRef   string            `json:"requested_ref,omitempty"`
	Revision       string            `json:"revision,omitempty"`
	TreeSHA256     string            `json:"tree_sha256,omitempty"`
	Workdir        string            `json:"workdir"`
	LockfileHashes map[string]string `json:"lockfile_hashes,omitempty"`
}

type suiteEffectiveCommands struct {
	Setup       commandList `json:"setup,omitempty"`
	BeforeBuild commandList `json:"before_build,omitempty"`
	Build       commandList `json:"build,omitempty"`
	BeforeTest  commandList `json:"before_test,omitempty"`
	Test        commandList `json:"test,omitempty"`
	AfterTest   commandList `json:"after_test,omitempty"`
}

type suiteResultRecord struct {
	Name              string                 `json:"name"`
	Origin            string                 `json:"origin"`
	SourceName        string                 `json:"source_name,omitempty"`
	SourceFile        string                 `json:"source_file,omitempty"`
	SourceFileHash    string                 `json:"source_file_sha256,omitempty"`
	SourceRevision    string                 `json:"source_revision,omitempty"`
	Consumer          suiteConsumerRecord    `json:"consumer"`
	Environment       suiteEnvironmentRecord `json:"environment"`
	PackageManager    string                 `json:"package_manager,omitempty"`
	VerifyMode        string                 `json:"verify_mode,omitempty"`
	CheckKind         string                 `json:"check_kind,omitempty"` // test | build_only
	EffectiveCommands suiteEffectiveCommands `json:"effective_commands,omitempty"`
	Env               map[string]string      `json:"env,omitempty"`
	Gemfile           string                 `json:"gemfile,omitempty"`
	Packages          []string               `json:"packages,omitempty"`
	TimeoutSec        float64                `json:"timeout_sec,omitempty"`
	Verdict           string                 `json:"verdict"`
	Reason            string                 `json:"reason,omitempty"`
	FailedPhase       string                 `json:"failed_phase,omitempty"`
	FailureKind       string                 `json:"failure_kind,omitempty"`
	ErrorDiff         string                 `json:"error_diff,omitempty"`
	WhatRan           []string               `json:"what_ran,omitempty"`
	WhatSkipped       []string               `json:"what_skipped,omitempty"`
	ElapsedMs         int64                  `json:"elapsed_ms"`
	Attempts          []suiteAttemptRecord   `json:"attempts,omitempty"`
}

type downstreamSummaryCounts struct {
	Total           int `json:"total"`
	Pass            int `json:"pass"`
	Regression      int `json:"regression"`
	BuildRegression int `json:"build_regression"`
	BaseFailed      int `json:"base_failed"`
	Fixed           int `json:"fixed"`
	Flaky           int `json:"flaky"`
	Unsupported     int `json:"unsupported"`
	Skipped         int `json:"skipped"`
	Inconclusive    int `json:"inconclusive"`
	SetupError      int `json:"setup_error"`
	Timeout         int `json:"timeout"`
}

type downstreamCheckReport struct {
	Version        int                     `json:"version"`
	Command        string                  `json:"command"`
	StartedAt      time.Time               `json:"started_at"`
	ElapsedMs      int64                   `json:"elapsed_ms"`
	ConfigPath     string                  `json:"config_path,omitempty"`
	Producer       *producerPlan           `json:"producer,omitempty"`
	ProducerBuilds []producerBuildRecord   `json:"producer_builds,omitempty"`
	Sources        []resolvedSource        `json:"sources,omitempty"`
	Suites         []suiteResultRecord     `json:"suites"`
	Summary        downstreamSummaryCounts `json:"summary"`
	Verdict        string                  `json:"verdict"`
	ReplayCommand  string                  `json:"replay_command,omitempty"`
	ResultFile     string                  `json:"result_file,omitempty"`
	Error          string                  `json:"error,omitempty"`
}

func computeFailureSignature(a suiteAttemptRecord) string {
	if a.TimedOut {
		return "timeout:" + a.FailedPhase
	}
	parts := append([]string(nil), a.Failures...)
	sort.Strings(parts)
	if len(parts) == 0 && a.Error != "" {
		parts = []string{a.Error}
	}
	if len(parts) == 0 && a.ExitCode != 0 {
		parts = []string{fmt.Sprintf("phase=%s exit=%d", a.FailedPhase, a.ExitCode)}
	}
	if len(parts) == 0 {
		return ""
	}
	joined := strings.Join(parts, " | ")
	sum := sha256.Sum256([]byte(a.FailedPhase + "\x00" + joined))
	snippet := joined
	if len(snippet) > 400 {
		snippet = snippet[:400]
	}
	return fmt.Sprintf("%s [%x]", snippet, sum[:8])
}

func evaluateAttemptStatus(a *suiteAttemptRecord, verifyMode string) {
	a.FailureSignature = computeFailureSignature(*a)
	if a.TimedOut {
		a.Status = "timeout"
		return
	}
	if a.Status == "unsupported" && a.Error != "" {
		return
	}
	if a.Error != "" {
		a.Status = "setup_error"
		return
	}
	if !a.BinaryVerified || len(a.BinaryErrors) > 0 {
		a.Status = "unverified_load"
		return
	}
	if (a.CheckKind != "test" && a.CheckKind != "build_only") || len(a.Phases) == 0 {
		a.Status = "inconclusive"
		return
	}
	if a.FailedPhase == "build" {
		a.Status = "build_fail"
		return
	}
	if a.FailedPhase == "before_build" || a.FailedPhase == "before_test" || a.FailedPhase == "patchFiles" || a.FailedPhase == "after_test" {
		a.Status = "inconclusive"
		return
	}

	if a.CheckKind == "test" && a.RecognizedTests && a.Passed+a.Failed == 0 && a.Skipped > 0 {
		a.Status = "skipped"
		return
	}
	// Check provenance: for runtime_load or native_binary (or auto on test runs), verify producer was actually loaded
	hasNative := len(a.NativeBinaries) > 0
	if verifyMode == "native_binary" || (verifyMode == "auto" && hasNative && a.CheckKind == "test") {
		if len(a.LoadedBinaries) == 0 {
			a.Status = "unverified_load"
			return
		}
	} else if verifyMode == "runtime_load" || a.CheckKind == "test" {
		if len(a.LoadedPackages) == 0 {
			a.Status = "unverified_load"
			return
		}
	}

	if a.CheckKind == "build_only" {
		if a.ExitCode == 0 {
			a.Status = "pass"
		} else {
			a.Status = "build_fail"
		}
		return
	}

	// Test check
	if a.RecognizedTests && a.TestsSHA256 != "" {
		if a.Passed+a.Failed == 0 {
			a.Status = "inconclusive"
			return
		}
		if a.ExitCode == 0 && a.Failed == 0 && a.Passed > 0 {
			a.Status = "pass"
			return
		}
		if a.ExitCode != 0 && a.Failed > 0 {
			a.Status = "fail"
			return
		}
		a.Status = "inconclusive"
		return
	}

	a.Status = "unsupported"
	a.Error = "test runner did not report verifiable executed and skipped test identities"
}

func comparableAttempts(base, other suiteAttemptRecord) (bool, string) {
	if base.DependenciesSHA256 == "" || other.DependenciesSHA256 == "" {
		return false, "missing dependency fingerprint"
	}
	if base.DependenciesSHA256 != other.DependenciesSHA256 {
		return false, "unrelated dependencies changed between base and candidate"
	}
	if base.RuntimeABI != other.RuntimeABI {
		return false, "runtime ABI changed between base and candidate"
	}
	if base.CheckKind != other.CheckKind {
		return false, "check kind changed between attempts"
	}
	// An early build failure prevented tests on just one side.
	if (base.Status == "build_fail") == (other.Status == "build_fail") && (base.TestsSHA256 == "" || base.TestsSHA256 != other.TestsSHA256) {
		return false, "test selection changed between attempts"
	}
	return true, ""
}

func distinctProducerBuild(base, cand suiteAttemptRecord) bool {
	if base.ManifestSHA256 == "" || cand.ManifestSHA256 == "" {
		return false
	}
	if base.InstalledSHA256 == "" || cand.InstalledSHA256 == "" {
		return false
	}
	return base.ManifestSHA256 != cand.ManifestSHA256 && base.InstalledSHA256 != cand.InstalledSHA256
}

// classifySuiteVerdict implements Commitkin's strict confirmation rules across all 11 verdicts.
func classifySuiteVerdict(attempts []suiteAttemptRecord) (verdict, reason, failedPhase, failureKind, errorDiff string) {
	if len(attempts) == 0 {
		return "inconclusive", "no attempts executed", "", "", ""
	}
	base := attempts[0]

	switch base.Status {
	case "unsupported":
		return "unsupported", base.Error, base.FailedPhase, "unsupported", base.Error
	case "timeout":
		return "timeout", "baseline attempt timed out", base.FailedPhase, "timeout", base.FailureSignature
	case "setup_error":
		return "setup_error", base.Error, base.FailedPhase, "setup_error", base.Error
	case "skipped":
		return "skipped", "baseline executed only skipped tests", "", "skipped", ""
	case "unverified_load":
		msg := "baseline did not prove producer package or binary was loaded"
		if len(base.BinaryErrors) > 0 {
			msg = strings.Join(base.BinaryErrors, "; ")
		}
		return "inconclusive", msg, "", "unverified_load", msg
	case "inconclusive":
		return "inconclusive", "baseline produced inconclusive evidence", base.FailedPhase, "inconclusive", base.FailureSignature
	}

	// Case 1: Baseline FAILED (test failure or build failure)
	if base.Status == "fail" || base.Status == "build_fail" {
		if len(attempts) < 2 {
			return "base_failed", "baseline failed", base.FailedPhase, base.Status, base.FailureSignature
		}
		cand := attempts[1]
		if cand.Status == "unsupported" || cand.Status == "setup_error" {
			return cand.Status, cand.Error, cand.FailedPhase, cand.Status, cand.Error
		}
		if cand.Status == "timeout" {
			return "timeout", "candidate timed out after failing baseline", cand.FailedPhase, "timeout", cand.FailureSignature
		}
		if cand.Status == "pass" {
			if ok, why := comparableAttempts(base, cand); !ok {
				return "inconclusive", why, "", "incomparable", why
			}
			if !distinctProducerBuild(base, cand) {
				return "flaky", "candidate passed with identical producer artifact as failing baseline", "", "flaky", ""
			}
			// Check repeat_candidate (attempt 3) before requiring repeat_base (attempt 4)
			if len(attempts) >= 3 {
				repCand := attempts[2]
				if ok, why := comparableAttempts(cand, repCand); !ok {
					return "inconclusive", why, "", "incomparable", why
				}
				if repCand.Status != "pass" || repCand.ManifestSHA256 != cand.ManifestSHA256 || repCand.InstalledSHA256 != cand.InstalledSHA256 {
					return "flaky", "candidate pass did not reproduce on clean repeat", "", "flaky", ""
				}
			}
			if len(attempts) == 4 {
				repBase := attempts[3]
				if ok, why := comparableAttempts(base, repBase); !ok {
					return "inconclusive", why, "", "incomparable", why
				}
				if repBase.Status == base.Status && repBase.FailedPhase == base.FailedPhase && repBase.ManifestSHA256 == base.ManifestSHA256 && repBase.FailureSignature == base.FailureSignature && repBase.InstalledSHA256 == base.InstalledSHA256 {
					return "fixed", "baseline failed consistently and candidate passed consistently", "", "fixed",
						fmt.Sprintf("fixed baseline %s: %s", base.FailedPhase, base.FailureSignature)
				}
				return "flaky", "baseline failure did not reproduce during fix confirmation", "", "flaky", ""
			}
			return "inconclusive", "fix confirmation incomplete", "", "inconclusive", ""
		}
		if cand.Status == "fail" || cand.Status == "build_fail" {
			diff := "same failure on base and candidate: " + base.FailureSignature
			if cand.FailureSignature != base.FailureSignature {
				diff = fmt.Sprintf("base failed (%s); candidate failed differently (%s)", base.FailureSignature, cand.FailureSignature)
			}
			return "base_failed", "pre-existing failure on baseline", base.FailedPhase, base.Status, diff
		}
		return "inconclusive", "candidate attempt inconclusive after failing baseline", cand.FailedPhase, cand.Status, cand.FailureSignature
	}

	// Case 2: Baseline PASSED
	if len(attempts) < 2 {
		return "inconclusive", "candidate attempt missing", "", "inconclusive", ""
	}
	cand := attempts[1]
	switch cand.Status {
	case "unsupported":
		return "unsupported", cand.Error, cand.FailedPhase, "unsupported", cand.Error
	case "timeout":
		return "timeout", "candidate attempt timed out", cand.FailedPhase, "timeout", cand.FailureSignature
	case "setup_error":
		return "setup_error", cand.Error, cand.FailedPhase, "setup_error", cand.Error
	case "skipped":
		return "skipped", "candidate executed only skipped tests", "", "skipped", ""
	case "unverified_load":
		msg := "candidate did not prove producer package or binary was loaded"
		if len(cand.BinaryErrors) > 0 {
			msg = strings.Join(cand.BinaryErrors, "; ")
		}
		return "inconclusive", msg, "", "unverified_load", msg
	case "inconclusive":
		return "inconclusive", "candidate produced inconclusive evidence", cand.FailedPhase, "inconclusive", cand.FailureSignature
	case "pass":
		if ok, why := comparableAttempts(base, cand); !ok {
			return "inconclusive", why, "", "incomparable", why
		}
		return "pass", "", "", "", ""
	case "fail", "build_fail":
		if ok, why := comparableAttempts(base, cand); !ok {
			return "inconclusive", why, cand.FailedPhase, "incomparable", why
		}
		if !distinctProducerBuild(base, cand) {
			return "flaky", "candidate failed with identical producer artifact as passing baseline", cand.FailedPhase, "flaky", cand.FailureSignature
		}
		if len(attempts) < 3 {
			return "inconclusive", "confirmation attempts (repeat + rollback) did not complete", cand.FailedPhase, cand.Status, cand.FailureSignature
		}
		repeat := attempts[2]
		if repeat.Status != cand.Status || repeat.FailedPhase != cand.FailedPhase || repeat.FailureSignature != cand.FailureSignature ||
			repeat.ManifestSHA256 != cand.ManifestSHA256 || repeat.InstalledSHA256 != cand.InstalledSHA256 {
			return "flaky", "candidate failure did not reproduce identically on clean repeat", cand.FailedPhase, "flaky",
				fmt.Sprintf("attempt 1 (%s) vs repeat (%s)", cand.FailureSignature, repeat.FailureSignature)
		}
		if len(attempts) < 4 {
			return "inconclusive", "rollback baseline confirmation did not complete", cand.FailedPhase, cand.Status, cand.FailureSignature
		}
		rollback := attempts[3]
		if rollback.Status != "pass" || rollback.ManifestSHA256 != base.ManifestSHA256 || rollback.InstalledSHA256 != base.InstalledSHA256 {
			return "flaky", "rollback baseline control failed after candidate failures", rollback.FailedPhase, "flaky", rollback.FailureSignature
		}
		if ok, why := comparableAttempts(cand, repeat); !ok {
			return "inconclusive", why, cand.FailedPhase, "incomparable", why
		}
		if ok, why := comparableAttempts(base, rollback); !ok {
			return "inconclusive", why, rollback.FailedPhase, "incomparable", why
		}
		if cand.Status == "build_fail" {
			return "build_regression", "confirmed build/compilation regression (2 matching candidate build failures between passing base controls)",
				cand.FailedPhase, "build_failure", fmt.Sprintf("base passed; candidate failed in %s phase: %s", cand.FailedPhase, cand.FailureSignature)
		}
		return "regression", "confirmed regression (2 matching candidate failures between passing base controls)",
			cand.FailedPhase, "test_failure", fmt.Sprintf("base passed; candidate failed in %s phase: %s", cand.FailedPhase, cand.FailureSignature)
	}
	return "inconclusive", "unrecognized attempt state", "", "inconclusive", ""
}

func (r *downstreamCheckReport) finalizeSummary() {
	var s downstreamSummaryCounts
	s.Total = len(r.Suites)
	for _, suite := range r.Suites {
		switch suite.Verdict {
		case "pass":
			s.Pass++
		case "regression":
			s.Regression++
		case "build_regression":
			s.BuildRegression++
		case "base_failed":
			s.BaseFailed++
		case "fixed":
			s.Fixed++
		case "flaky":
			s.Flaky++
		case "unsupported":
			s.Unsupported++
		case "skipped":
			s.Skipped++
		case "inconclusive":
			s.Inconclusive++
		case "setup_error":
			s.SetupError++
		case "timeout":
			s.Timeout++
		}
	}
	r.Summary = s
	switch {
	case r.Error != "" || s.Total == 0:
		r.Verdict = "incomplete"
	case s.Regression > 0:
		r.Verdict = "regression"
	case s.BuildRegression > 0:
		r.Verdict = "build_regression"
	case s.Timeout > 0:
		r.Verdict = "timeout"
	case s.SetupError > 0:
		r.Verdict = "setup_error"
	case s.Flaky > 0:
		r.Verdict = "flaky"
	case s.Inconclusive > 0:
		r.Verdict = "inconclusive"
	case s.BaseFailed > 0:
		r.Verdict = "base_failed"
	case s.Unsupported > 0:
		r.Verdict = "unsupported"
	case s.Skipped > 0:
		r.Verdict = "skipped"
	case s.Fixed > 0 && s.Pass+s.Fixed == s.Total:
		r.Verdict = "fixed"
	default:
		r.Verdict = "pass"
	}
}

func (r downstreamCheckReport) exitCode() int {
	if r.Error != "" || len(r.Suites) == 0 {
		return 2
	}
	if r.Summary.Regression > 0 || r.Summary.BuildRegression > 0 {
		return 1
	}
	if r.Summary.Pass+r.Summary.Fixed == r.Summary.Total && r.Summary.Total > 0 {
		return 0
	}
	return 2
}

func renderCheckHuman(r downstreamCheckReport) string {
	var b strings.Builder
	if r.Producer != nil {
		fmt.Fprintf(&b, "Commitkin Downstream CI (%s) — %s\n", r.Producer.Ecosystem, strings.ToUpper(r.Verdict))
		fmt.Fprintf(&b, "  Base:      %s (%s)\n", r.Producer.Base.Requested, shortRev(r.Producer.Base.SHA))
		if r.Producer.Candidate.Worktree {
			fmt.Fprintf(&b, "  Candidate: WORKTREE (HEAD %s, tree %s)\n", shortRev(r.Producer.Candidate.SHA), shortRev(r.Producer.Candidate.TreeSHA256))
		} else {
			fmt.Fprintf(&b, "  Candidate: %s (%s)\n", r.Producer.Candidate.Requested, shortRev(r.Producer.Candidate.SHA))
		}
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "Error: %s\n", r.Error)
	}
	for _, s := range r.Suites {
		target := s.Consumer.Repo
		if target == "" {
			target = s.Consumer.Path
		}
		fmt.Fprintf(&b, "\n[%s] %s (%s @ %s)\n", strings.ToUpper(s.Verdict), s.Name, target, shortRev(s.Consumer.Revision))
		if s.Reason != "" {
			fmt.Fprintf(&b, "  reason: %s\n", s.Reason)
		}
		if s.FailedPhase != "" {
			fmt.Fprintf(&b, "  failed phase: %s (%s)\n", s.FailedPhase, s.FailureKind)
		}
		if s.ErrorDiff != "" {
			fmt.Fprintf(&b, "  diff: %s\n", s.ErrorDiff)
		}
		if len(s.WhatRan) > 0 {
			fmt.Fprintf(&b, "  ran: %s\n", strings.Join(s.WhatRan, ", "))
		}
		if len(s.WhatSkipped) > 0 {
			fmt.Fprintf(&b, "  skipped: %s\n", strings.Join(s.WhatSkipped, ", "))
		}
		for _, a := range s.Attempts {
			fmt.Fprintf(&b, "  attempt %-16s %-14s (%d passed, %d failed, %d skipped, %dms)", a.Side, a.Status, a.Passed, a.Failed, a.Skipped, a.ElapsedMs)
			if len(a.LoadedBinaries) > 0 {
				fmt.Fprintf(&b, " [binary: %s %s]", a.LoadedBinaries[0].Package, shortRev(a.LoadedBinaries[0].SHA256))
			} else if len(a.LoadedPackages) > 0 {
				fmt.Fprintf(&b, " [loaded: %s]", strings.Join(a.LoadedPackages, ", "))
			}
			b.WriteByte('\n')
		}
	}
	fmt.Fprintf(&b, "\nSummary: %d total | %d pass | %d regression | %d build_regression | %d fixed | %d base_failed | %d flaky | %d inconclusive | %d unsupported | %d skipped | %d setup_error | %d timeout\n",
		r.Summary.Total, r.Summary.Pass, r.Summary.Regression, r.Summary.BuildRegression,
		r.Summary.Fixed, r.Summary.BaseFailed, r.Summary.Flaky, r.Summary.Inconclusive,
		r.Summary.Unsupported, r.Summary.Skipped, r.Summary.SetupError, r.Summary.Timeout)
	if r.ReplayCommand != "" {
		fmt.Fprintf(&b, "Replay:  %s\n", r.ReplayCommand)
	}
	return b.String()
}

// renderCheckMarkdown produces a clean GitHub Actions Step Summary suitable for PR reviews.
func renderCheckMarkdown(r downstreamCheckReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Commitkin Downstream CI — `%s`\n\n", r.Verdict)
	if r.Producer != nil {
		candLabel := fmt.Sprintf("`%s` (`%s`)", r.Producer.Candidate.Requested, shortRev(r.Producer.Candidate.SHA))
		if r.Producer.Candidate.Worktree {
			candLabel = fmt.Sprintf("`WORKTREE` (HEAD `%s`, tree `%s`)", shortRev(r.Producer.Candidate.SHA), shortRev(r.Producer.Candidate.TreeSHA256))
		}
		fmt.Fprintf(&b, "- **Ecosystem:** `%s`\n", r.Producer.Ecosystem)
		fmt.Fprintf(&b, "- **Base:** `%s` (`%s`)\n", r.Producer.Base.Requested, shortRev(r.Producer.Base.SHA))
		fmt.Fprintf(&b, "- **Candidate:** %s\n", candLabel)
		fmt.Fprintf(&b, "- **Summary:** %d total · %d pass · %d regression · %d build regression · %d fixed · %d base failed · %d flaky · %d inconclusive · %d unsupported\n\n",
			r.Summary.Total, r.Summary.Pass, r.Summary.Regression, r.Summary.BuildRegression,
			r.Summary.Fixed, r.Summary.BaseFailed, r.Summary.Flaky, r.Summary.Inconclusive, r.Summary.Unsupported)
	}

	b.WriteString("| Suite | Verdict | Consumer | Phase | Provenance | Duration |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, s := range r.Suites {
		consumer := s.Consumer.Repo
		if consumer == "" {
			consumer = s.Consumer.Path
		}
		if s.Consumer.Revision != "" {
			consumer = fmt.Sprintf("`%s@%s`", consumer, shortRev(s.Consumer.Revision))
		}
		phase := s.FailedPhase
		if phase == "" {
			phase = s.CheckKind
		}
		prov := "—"
		if len(s.Attempts) > 0 {
			last := s.Attempts[len(s.Attempts)-1]
			if len(last.LoadedBinaries) > 0 {
				prov = fmt.Sprintf("binary `%s` (`%s`)", last.LoadedBinaries[0].Package, shortRev(last.LoadedBinaries[0].SHA256))
			} else if len(last.LoadedPackages) > 0 {
				prov = fmt.Sprintf("loaded `%s`", strings.Join(last.LoadedPackages, ", "))
			} else if len(last.Substituted) > 0 {
				names := make([]string, len(last.Substituted))
				for i, sp := range last.Substituted {
					names[i] = sp.Name + "@" + sp.Version
				}
				prov = fmt.Sprintf("verified `%s`", strings.Join(names, ", "))
			}
		}
		fmt.Fprintf(&b, "| `%s` | **%s** | %s | `%s` | %s | %dms |\n",
			s.Name, s.Verdict, consumer, phase, prov, s.ElapsedMs)
	}

	for _, s := range r.Suites {
		if s.Verdict == "pass" {
			continue
		}
		fmt.Fprintf(&b, "\n<details>\n<summary><code>%s</code> — %s</summary>\n\n", s.Name, s.Verdict)
		if s.Reason != "" {
			fmt.Fprintf(&b, "- **Reason:** %s\n", s.Reason)
		}
		if s.ErrorDiff != "" {
			fmt.Fprintf(&b, "- **Error diff:** `%s`\n", s.ErrorDiff)
		}
		if len(s.Attempts) > 0 {
			for _, a := range s.Attempts {
				fmt.Fprintf(&b, "- Attempt `%s`: `%s` (%d passed, %d failed, %d skipped, %dms)\n",
					a.Side, a.Status, a.Passed, a.Failed, a.Skipped, a.ElapsedMs)
			}
		}
		b.WriteString("\n</details>\n")
	}

	if r.ReplayCommand != "" {
		fmt.Fprintf(&b, "\n### Replay\n\n```sh\n%s\n```\n", r.ReplayCommand)
	}
	return b.String()
}

func writeReportFiles(r downstreamCheckReport, resultOut, summaryFile string) error {
	if resultOut != "" {
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(resultOut, append(data, '\n'), 0644); err != nil {
			return err
		}
	}
	if summaryFile != "" {
		md := renderCheckMarkdown(r)
		if err := os.WriteFile(summaryFile, []byte(md), 0644); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
