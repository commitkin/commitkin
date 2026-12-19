package main

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

type patch struct {
	archive, failure string
	producer, review bool
}

type verification struct {
	Verdict     string              `json:"verdict,omitempty"`
	Reason      string              `json:"reason,omitempty"`
	Prepared    *preparedComparison `json:"prepared_comparison,omitempty"`
	Build       *imageBuild         `json:"image_build,omitempty"`
	Differences []string            `json:"ci_differences,omitempty"`
	evidence
	Outcome string `json:"outcome"`
	Note    string `json:"note,omitempty"`
	Side    string `json:"patch_side,omitempty"`
}

func (v verification) exitCode() int {
	switch v.Outcome {
	case "reproduced", "verified_local":
		return 0
	case "patch_failed":
		return 1
	default:
		return 2
	}
}

func reproduced(e evidence, failure string) bool {
	verdict, _ := e.verdict()
	if verdict != "regression" || failure == "" {
		return false
	}
	return matchesFailure(e.Candidate[0].Failure, failure)
}

func matchesFailure(observed, failure string) bool {
	if observed == failure {
		return true
	}
	// A bounded CI report may shorten the diagnostic but keeps its full SHA-256.
	_, suffix, ok := strings.Cut(failure, "… [")
	return ok && strings.HasSuffix(suffix, "]") && digestPattern.MatchString(strings.TrimSuffix(suffix, "]")) && strings.HasSuffix(observed, " ["+suffix)
}

func verify(recorded, local evidence, fix patch, ecosystem string) verification {
	v := verification{evidence: local, Outcome: "not_reproduced"}
	if !reproduced(local, fix.failure) {
		v.Note = "The local comparison did not match the recorded regression."
		return v
	}
	before, after := recorded.Base[0], local.Base[0]
	if before.DependencySchema != after.DependencySchema || ecosystem == "rubygems" && after.DependencySchema != "rubygems-v2" {
		v.Differences = append(v.Differences, "dependency_schema")
	}
	if before.Dependencies != after.Dependencies {
		v.Differences = append(v.Differences, "dependency_fingerprint")
	}
	if difference := recorded.Environment.difference(local.Environment); difference != "" {
		v.Differences = append(v.Differences, difference)
	}
	v.Prepared = recorded.Environment.comparePreparation(local.Environment)
	preparedDifference := v.Prepared.difference()
	if preparedDifference != "" {
		v.Differences = append(v.Differences, preparedDifference)
	}
	if local.Base[0].Artifact != recorded.Base[0].Artifact || local.Candidate[0].Artifact != recorded.Candidate[0].Artifact {
		v.Differences = append(v.Differences, "rebuilt_package_bytes")
	}
	if len(v.Differences) > 0 {
		v.Note = "Local replay only. CI parity is unconfirmed (" + strings.Join(v.Differences, ", ") + ")."
		if preparedDifference != "" {
			v.Note += " " + v.Prepared.note()
		}
	}
	v.Outcome = "reproduced"
	if fix.archive == "" {
		return v
	}
	v.Side = "consumer"
	if fix.producer {
		v.Side = "producer"
	}
	if len(local.Patched) == 0 {
		v.Outcome = "incomplete"
		return v
	}
	a, b := local.Patched[0], local.Base[0]
	switch {
	case a.Installed != a.Artifact || !digestPattern.MatchString(a.Artifact) || a.Dependencies != b.Dependencies || a.DependencySchema != b.DependencySchema || !fix.producer && a.Artifact != local.Candidate[0].Artifact:
		v.Outcome = "provenance_changed"
	case a.Status != "pass" || a.Failure != "" || len(local.Patched) != 1:
		v.Outcome = "patch_failed"
	case fix.producer && a.Artifact == local.Candidate[0].Artifact:
		v.Outcome = "review_required"
		v.Note += " The producer patch left the tested package unchanged."
	case fix.review || a.Tests == 0 || b.Tests == 0 || a.Tests-a.Skipped < b.Tests-b.Skipped || a.Assertions < b.Assertions || a.Skipped > b.Skipped:
		v.Outcome = "review_required"
		v.Note += " The patch touches test inputs or the recorded counts do not establish unchanged coverage."
	default:
		v.Outcome = "verified_local"
		v.Note += " Local tests passed. Semantic equivalence is unverified."
	}
	v.Note = strings.TrimSpace(v.Note)
	return v
}

var revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func fetchRevision(ctx context.Context, dir, repo, sha string, ssh bool) error {
	if !validRepo(repo) || !revisionPattern.MatchString(sha) {
		return errors.New("missing or invalid repository or pinned revision")
	}
	if _, err := git(ctx, dir, nil, "init", "--bare", "-q"); err != nil {
		return err
	}
	if _, err := git(ctx, dir, nil, "fetch", "--depth=1", "--no-tags", "--", repoURL(repo, ssh), sha); err != nil {
		return fmt.Errorf("cannot fetch %s at %s with your Git access. Check credentials and whether the pinned commit still exists", repo, sha)
	}
	out, err := git(ctx, dir, nil, "rev-parse", "FETCH_HEAD^{commit}")
	if err != nil || strings.TrimSpace(string(out)) != sha {
		return errors.New("fetched commit does not match the recorded revision")
	}
	return nil
}

var suspicious = regexp.MustCompile(`(?im)^(?:-[^\n]*(?:assert|refute|expect|should|test_|it\s|describe|raises|require[.(])|\+[^\n]*\b(?:skip|pending|xfail|xdescribe|xit|ignore|disabled|only|focus|todo|omit|exit)\b)`)

type pinnedRevision struct {
	dir, repo, sha string
}

// A patch changes the exported tree but must keep its target's install path.
func (r pinnedRevision) archive(ctx context.Context, object, path string) error {
	return archive(ctx, r.dir, object, path, archivePrefix(r.repo, r.sha))
}

func (r pinnedRevision) applyPatch(ctx context.Context, file, archivePath string) (bool, error) {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false, errors.New("provide a regular unified diff up to 1 MiB")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	if _, err = git(ctx, r.dir, nil, "read-tree", r.sha); err != nil {
		return false, err
	}
	if _, err = git(ctx, r.dir, data, "apply", "--cached", "--whitespace=nowarn", "-"); err != nil {
		return false, errors.New("patch does not apply to the recorded revision")
	}
	names, err := git(ctx, r.dir, nil, "diff", "--cached", "--no-renames", "--name-only", "-z", r.sha)
	if err != nil || len(names) == 0 {
		return false, errors.New("empty patch")
	}
	for _, name := range strings.Split(strings.TrimSuffix(string(names), "\x00"), "\x00") {
		if !filepath.IsLocal(name) || strings.HasPrefix(name, ".github/") || strings.HasPrefix(name, ".git") {
			return false, errors.New("patch changes a protected path")
		}
		if filepath.Ext(name) == ".gemspec" {
			return false, errors.New("patch changes a Ruby gem specification")
		}
		switch filepath.Base(name) {
		case "Gemfile", "Gemfile.lock", "package-lock.json", "package.json", "composer.json", "composer.lock", "Cargo.lock", "Cargo.toml", "go.mod", "go.sum", "uv.lock", "requirements.txt", "pyproject.toml", ".gitattributes", ".gitmodules":
			return false, errors.New("patch changes dependency inputs or archive configuration")
		}
	}
	diff, err := git(ctx, r.dir, nil, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-renames", r.sha)
	if err != nil {
		return false, err
	}
	tree, err := git(ctx, r.dir, nil, "write-tree")
	if err != nil {
		return false, err
	}
	return suspicious.Match(diff) || strings.Contains(string(diff), "deleted file mode") || strings.Contains(string(diff), "Binary files"), r.archive(ctx, strings.TrimSpace(string(tree)), archivePath)
}

func (r pinnedRevision) regularFile(ctx context.Context, file string) bool {
	entry, err := git(ctx, r.dir, nil, "ls-tree", r.sha, "--", file)
	return err == nil && (strings.HasPrefix(string(entry), "100644 blob ") || strings.HasPrefix(string(entry), "100755 blob "))
}

// A consumer patch or archive attribute must not substitute another script
// for the one reviewed alongside the workflow.
func (r pinnedRevision) checkSetup(ctx context.Context, script, archive string) error {
	data, truncated, err := gitText(ctx, r.dir, "cat-file", "blob", r.sha+":"+script)
	if err != nil || truncated || !r.regularFile(ctx, script) {
		return errors.New("PHP setup requires a regular reviewed script up to 128 KiB")
	}
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	tr := tar.NewReader(file)
	name := archivePrefix(r.repo, r.sha) + script
	for {
		h, err := tr.Next()
		if err != nil {
			return errors.New("reviewed PHP setup script missing from consumer archive")
		}
		if h.Name == name {
			if h.Typeflag == tar.TypeReg && h.Size == int64(len(data)) {
				if body, err := io.ReadAll(tr); err == nil && string(body) == data {
					return nil
				}
			}
			return errors.New("archived PHP setup script differs from the reviewed source")
		}
	}
}

func (b *imageBuild) pinSource(ctx context.Context, app pinnedRevision, env *environment, ssh bool) error {
	b.prefix = archivePrefix(app.repo, app.sha)
	data, truncated, err := gitText(ctx, app.dir, "cat-file", "blob", app.sha+":"+b.Dockerfile)
	if err != nil || truncated {
		return errors.New("pinned Dockerfile missing or over 128 KiB")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	if b.ContextType == "empty" {
		if env != nil && env.Platform != "" && env.Platform != b.Platform {
			return errors.New("recorded platform differs from the pinned linux/amd64 stdin build")
		}
		if !app.regularFile(ctx, b.Dockerfile) {
			return errors.New("stdin Dockerfile must be a regular file at the reviewed consumer revision")
		}
		if b.Revision != "" {
			if env == nil || env.Platform == "" {
				return errors.New("combined PHP build requires a recorded linux/amd64 platform")
			}
			if b.Repository != app.repo || b.Digest != digest {
				return errors.New("workflow Dockerfile repository or checksum differs from the reviewed consumer")
			}
			pin := pinnedRevision{app.dir, app.repo, b.Revision}
			if err := fetchRevision(ctx, pin.dir, pin.repo, pin.sha, ssh); err != nil {
				return err
			}
			source, truncated, err := gitText(ctx, pin.dir, "cat-file", "blob", pin.sha+":"+b.Dockerfile)
			if err != nil || truncated || !pin.regularFile(ctx, b.Dockerfile) || source != data {
				return errors.New("downloaded Dockerfile pin differs from the reviewed consumer file")
			}
		}
		b.stdin = data
	}
	b.Digest = digest
	return nil
}

func (d *investigation) retrieve(ctx context.Context, o investigationOptions) error {
	work, err := os.MkdirTemp("", "commitkin-investigate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	producer := filepath.Join(work, "producer.git")
	consumer := filepath.Join(work, "consumer.git")
	for _, dir := range []string{producer, consumer} {
		if err = os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	if o.diff {
		for _, rev := range []string{d.Base, d.Candidate} {
			if err = fetchRevision(ctx, producer, d.Producer, rev, o.ssh); err != nil {
				return err
			}
		}
		d.Diff, d.Truncated, err = gitText(ctx, producer, "diff", "--no-ext-diff", "--no-textconv", d.Base, d.Candidate, "--")
		return err
	}
	if o.source != "" {
		side, path, ok := strings.Cut(o.source, ":")
		if !ok || !filepath.IsLocal(path) || filepath.Clean(path) != path || path == "." {
			return errors.New("use --source base:path, candidate:path or consumer:path")
		}
		dir, repo, rev := producer, d.Producer, d.Candidate
		switch side {
		case "base":
			rev = d.Base
		case "candidate":
		case "consumer":
			if len(d.Consumers) != 1 {
				return errors.New("select a visible consumer with --execution")
			}
			dir, repo, rev = consumer, d.Consumers[0].Repository, d.Consumers[0].Revision
		default:
			return errors.New("unknown source side")
		}
		if err = fetchRevision(ctx, dir, repo, rev, o.ssh); err != nil {
			return err
		}
		d.Source, d.Truncated, err = gitText(ctx, dir, "cat-file", "blob", rev+":"+path)
		return err
	}
	if d.Status == "superseded" || d.Status == "conflict" {
		return errors.New("stale comparison, select a current run")
	}
	var selected []investigationEntry
	for _, a := range d.Consumers {
		if a.Verdict == "regression" {
			selected = append(selected, a)
		}
	}
	if len(selected) != 1 {
		return errors.New("select one visible regression with --execution")
	}
	a := selected[0]
	verdict, _ := a.verdict()
	if verdict != "regression" || a.PackageInputs == nil || len(a.Command) == 0 || a.Lockfile == "" {
		return errors.New("insufficient recorded evidence or permissions for a verified replay")
	}
	if o.buildImage != "" && o.buildImage != a.Revision {
		return errors.New("--build-image must match the selected consumer revision, review its pinned workflow, Dockerfile and context first")
	}
	pkg := *a.PackageInputs
	src := sources{filepath.Join(work, "base.tar"), filepath.Join(work, "candidate.tar"), filepath.Join(work, "consumer.tar")}
	base := pinnedRevision{producer, d.Producer, d.Base}
	candidate := pinnedRevision{producer, d.Producer, d.Candidate}
	app := pinnedRevision{consumer, a.Repository, a.Revision}
	for _, item := range []struct {
		pinnedRevision
		dest string
	}{{base, src.Base}, {candidate, src.Candidate}, {app, src.Consumer}} {
		if err = fetchRevision(ctx, item.dir, item.repo, item.sha, o.ssh); err != nil {
			return err
		}
		if err = item.archive(ctx, item.sha, item.dest); err != nil {
			return err
		}
	}
	workflow, trunc, err := gitText(ctx, consumer, "cat-file", "blob", a.Revision+":.github/workflows/commitkin-compatibility.yml")
	if err != nil || trunc {
		return errors.New("pinned consumer workflow unavailable or too large")
	}
	s, err := parseWorkflow([]byte(workflow), pkg.Ecosystem, o.buildImage != "")
	if err != nil {
		return err
	}
	var setup string
	if b := s.Build; b != nil {
		if o.reuseImage != "" {
			if err := b.requestReuse(o.reuseImage, a.Environment); err != nil {
				return err
			}
		}
		if err := b.pinSource(ctx, app, a.Environment, o.ssh); err != nil {
			return err
		}
		if b.Revision != "" {
			setup = path.Join(path.Dir(a.Lockfile), strings.TrimPrefix(s.Setup, "sh "))
			if !safePath(setup) {
				return errors.New("expected PHP setup relative to the consumer lockfile")
			}
			if err := app.checkSetup(ctx, setup, src.Consumer); err != nil {
				return err
			}
		}
	}
	fix := patch{failure: a.Candidate[0].Failure}
	if !o.reproduce {
		target, file := app, o.consumerPatch
		if o.producerPatch != "" {
			target, file = candidate, o.producerPatch
			fix.producer = true
		}
		fix.archive = filepath.Join(work, "patched.tar")
		fix.review, err = target.applyPatch(ctx, file, fix.archive)
		if err != nil {
			return err
		}
		if setup != "" && !fix.producer {
			if err := app.checkSetup(ctx, setup, fix.archive); err != nil {
				return err
			}
		}
	}
	e, err := compareWithPatch(ctx, inputs{packageFields: pkg, Lockfile: a.Lockfile, Framework: a.Framework, Command: a.Command}, s, src, fix)
	if err != nil {
		d.Local = &verification{Build: s.Build, evidence: e, Outcome: "incomplete", Note: errorCode(err)}
		if o.reuseImage != "" && e.Environment != nil {
			if diff := a.Environment.difference(e.Environment); diff != "" {
				d.Local.Differences = []string{diff}
			}
		}
		return err
	}
	v := verify(a.evidence, e, fix, pkg.Ecosystem)
	v.recordBuild(s.Build)
	d.Local = &v
	return nil
}

func (v *verification) recordBuild(b *imageBuild) {
	if b == nil {
		return
	}
	v.Build = b
	if b.Reused {
		v.Note = strings.TrimSpace(v.Note + " Reused the hosted input image by verified config and platform.")
	} else {
		v.Differences = append(v.Differences, "reconstructed_image")
		v.Note = strings.TrimSpace(v.Note + " Reconstructed from the pinned consumer Dockerfile.")
	}
	if len(b.Skipped) > 0 {
		v.Differences = append(v.Differences, "skipped_workflow_steps")
		v.Note += " Skipped the CI wrapper and its separate control."
	}
}
