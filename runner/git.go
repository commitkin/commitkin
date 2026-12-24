package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

func git(ctx context.Context, dir string, input []byte, args ...string) ([]byte, error) {
	return gitCommand(ctx, dir, input, args...).Output()
}

func gitCommand(ctx context.Context, dir string, input []byte, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = progress(ctx)
	// Git hooks may export an index or worktree. Scratch repositories must own their index.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "COMMITKIN_") {
			continue
		}
		switch key {
		case "GIT_INDEX_FILE", "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=Commitkin", "GIT_AUTHOR_EMAIL=local@commitkin.invalid", "GIT_COMMITTER_NAME=Commitkin", "GIT_COMMITTER_EMAIL=local@commitkin.invalid")
	return cmd
}

type textBuffer struct {
	buffer    bytes.Buffer
	truncated bool
}

func (b *textBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if left := (128 << 10) - b.buffer.Len(); n > left {
		p = p[:left]
		b.truncated = true
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

func gitText(ctx context.Context, dir string, args ...string) (string, bool, error) {
	cmd := gitCommand(ctx, dir, nil, args...)
	var out textBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false, errors.New("requested text unavailable at the pinned revision")
	}
	if bytes.IndexByte(out.buffer.Bytes(), 0) >= 0 {
		return "", false, errors.New("binary source is unavailable")
	}
	return out.buffer.String(), out.truncated, nil
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func validRepo(name string) bool {
	if !repoName.MatchString(name) {
		return false
	}
	for _, s := range strings.Split(name, "/") {
		if s == "." || s == ".." {
			return false
		}
	}
	return true
}

func remoteName(raw string) (name string, ssh bool, err error) {
	if strings.HasPrefix(raw, "git@github.com:") {
		name = strings.TrimPrefix(raw, "git@github.com:")
		ssh = true
	} else {
		u, e := url.Parse(raw)
		if e != nil || !strings.EqualFold(u.Host, "github.com") || (u.Scheme != "https" && u.Scheme != "ssh") || u.RawQuery != "" {
			return "", false, errors.New("expected a GitHub HTTPS or SSH origin")
		}
		name = strings.TrimPrefix(u.Path, "/")
		ssh = u.Scheme == "ssh"
	}
	name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
	if !validRepo(name) {
		return "", false, errors.New("invalid GitHub repository name")
	}
	return name, ssh, nil
}

func repoURL(name string, ssh bool) string {
	if ssh {
		return "git@github.com:" + name + ".git"
	}
	return "https://github.com/" + name + ".git"
}

// GitHub's legacy tarballs include this directory in the install path.
// pip records the absolute URL in direct_url.json and its hash in RECORD.
func archivePrefix(repo, sha string) string {
	return strings.Replace(repo, "/", "-", 1) + "-" + sha[:7] + "/"
}

func archive(ctx context.Context, gitdir, rev, path, prefix string) error {
	_, err := git(ctx, gitdir, nil, "archive", "--prefix="+prefix, "--output", path, rev)
	if err != nil {
		return err
	}
	return os.Chmod(path, 0444)
}

func producerSnapshot(ctx context.Context, root, work, branch string) (sources, string, string, error) {
	var s sources
	dir := filepath.Join(work, "producer.git")
	if _, err := git(ctx, root, nil, "clone", "--bare", "--shared", "--", root, dir); err != nil {
		return s, "", "", err
	}
	remote, err := git(ctx, root, nil, "remote", "get-url", "origin")
	if err != nil {
		return s, "", "", err
	}
	if _, err := git(ctx, dir, nil, "fetch", "--no-tags", "--", strings.TrimSpace(string(remote)), "refs/heads/"+branch); err != nil {
		return s, "", "", fmt.Errorf("fetch default branch: %w", err)
	}
	base, err := git(ctx, dir, nil, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return s, "", "", err
	}
	unmerged, err := git(ctx, root, nil, "ls-files", "--unmerged", "-z")
	if err != nil || len(unmerged) != 0 {
		return s, "", "", errors.New("resolve the producer's index conflicts before running checks")
	}
	index, err := git(ctx, root, nil, "ls-files", "--stage", "-z")
	if err != nil {
		return s, "", "", err
	}
	if _, err = git(ctx, dir, index, "update-index", "-z", "--index-info"); err != nil {
		return s, "", "", err
	}
	// A sparse checkout leaves tracked files outside its selection absent on disk.
	tracked, err := git(ctx, root, nil, "ls-files", "-t", "-z")
	if err != nil {
		return s, "", "", err
	}
	var skipped bytes.Buffer
	for _, entry := range bytes.Split(tracked, []byte{0}) {
		if path, ok := bytes.CutPrefix(entry, []byte("S ")); ok {
			skipped.Write(path)
			skipped.WriteByte(0)
		}
	}
	if skipped.Len() > 0 {
		if _, err = git(ctx, root, skipped.Bytes(), "--git-dir="+dir, "--work-tree="+root, "update-index", "--skip-worktree", "-z", "--stdin"); err != nil {
			return s, "", "", err
		}
	}
	if _, err = git(ctx, root, nil, "--git-dir="+dir, "--work-tree="+root, "add", "-u"); err != nil {
		return s, "", "", err
	}
	paths, err := git(ctx, root, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return s, "", "", err
	}
	if len(paths) > 0 {
		if _, err = git(ctx, root, paths, "--git-dir="+dir, "--work-tree="+root, "--literal-pathspecs", "add", "-f", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return s, "", "", err
		}
	}
	tree, err := git(ctx, dir, nil, "write-tree")
	if err != nil {
		return s, "", "", err
	}
	candidate, err := git(ctx, dir, nil, "commit-tree", strings.TrimSpace(string(tree)), "-p", "HEAD", "-m", "Commitkin working tree")
	if err != nil {
		return s, "", "", err
	}
	baseSHA := strings.TrimSpace(string(base))
	merged, err := git(ctx, dir, nil, "merge-tree", "--write-tree", baseSHA, strings.TrimSpace(string(candidate)))
	if err != nil {
		return s, "", "", errors.New("working tree cannot be merged onto the default branch")
	}
	candidateTree := strings.TrimSpace(string(merged))
	s.Base = filepath.Join(work, "base.tar")
	s.Candidate = filepath.Join(work, "candidate.tar")
	if err = archive(ctx, dir, baseSHA, s.Base, "source/"); err == nil {
		err = archive(ctx, dir, candidateTree, s.Candidate, "source/")
	}
	return s, baseSHA, candidateTree, err
}

func fetchConsumer(ctx context.Context, dir, name, branch string, ssh bool) (rev, path string, workflow []byte, err error) {
	if !validRepo(name) {
		err = errors.New("invalid consumer repository")
		return
	}
	if _, err = git(ctx, dir, nil, "init", "--bare", "-q"); err != nil {
		return
	}
	if _, err = git(ctx, dir, nil, "fetch", "--depth=1", "--no-tags", repoURL(name, ssh), "refs/heads/"+branch); err != nil {
		err = fmt.Errorf("cannot fetch %s with local Git credentials: %w", name, err)
		return
	}
	sha, err := git(ctx, dir, nil, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return
	}
	rev = strings.TrimSpace(string(sha))
	workflow, err = git(ctx, dir, nil, "show", rev+":.github/workflows/commitkin-compatibility.yml")
	if err != nil {
		err = fmt.Errorf("consumer workflow unavailable at %s: %w", rev, err)
		return
	}
	path = filepath.Join(dir, "consumer.tar")
	err = archive(ctx, dir, rev, path, archivePrefix(name, rev))
	return
}
