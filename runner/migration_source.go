package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type migrationScenario struct {
	Version    int          `json:"version"`
	Repository string       `json:"repository,omitempty"`
	Revision   string       `json:"revision"`
	Package    string       `json:"package"`
	To         string       `json:"to"`
	Target     string       `json:"target"`
	Companions []string     `json:"companions,omitempty"`
	Image      string       `json:"image"`
	Prisma     bool         `json:"generate_prisma,omitempty"`
	Typecheck  bool         `json:"typecheck,omitempty"`
	Ecosystem  string       `json:"ecosystem,omitempty"`
	Vitest     []string     `json:"vitest,omitzero"`
	Pytest     []string     `json:"pytest,omitzero"`
	PHPUnit    []string     `json:"phpunit,omitzero"`
	GoTest     []string     `json:"go_test,omitzero"`
	Cargo      []string     `json:"cargo,omitzero"`
	Minitest   []string     `json:"minitest,omitzero"`
	Probe      string       `json:"probe"`
	Expected   observations `json:"expected"`
	Guidance   []string     `json:"guidance,omitempty"`
	Model      string       `json:"model"`
}

type observations map[string]any

// Use the same lossless representation for scenarios, probe output and saved evidence.
func (o *observations) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode((*map[string]any)(o))
}

type sourceFile struct {
	data       []byte
	executable bool
}

func regularFile(data []byte) sourceFile { return sourceFile{data: data} }

type tree map[string]sourceFile

func checksum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func createJSON(path string, value any) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func saveJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return saveSnapshot(path, append(data, '\n'))
}

// Readers can open a run while the next attempt is being recorded.
func saveSnapshot(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".record-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func loadJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err = d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("trailing JSON in %s", path)
	}
	return nil
}

func validSourcePath(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\r\n") {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		switch part {
		case ".git", ".commitkin-target", "commitkin.spec.ts", "commitkin_probe.py", "commitkinprobetest.php", "commitkin_probe_test.go", "commitkin_probe.rs", "commitkin_probe.rb":
			return false
		}
	}
	return true
}

// Committed migration inputs and frozen evidence share the original path
// contract. Keep other files visible to adapter validation and protected-edit review.
func excludedMigrationPart(part string) bool {
	switch part {
	case ".agents", ".codex", "node_modules", ".venv", "__pycache__", "auth.json", ".npmrc", ".pypirc":
		return true
	}
	return strings.HasPrefix(part, ".env") && part != ".env.example"
}

func safeMigrationSource(name string) bool {
	return validSourcePath(name) && !slices.ContainsFunc(strings.Split(strings.ToLower(name), "/"), excludedMigrationPart)
}

// Downstream snapshots skip these paths. New agent submissions and downstream
// symlink targets must also respect the exclusions.
func excludedSource(name string) bool {
	if !validSourcePath(name) {
		return false
	}
	lower := strings.ToLower(name)
	for part := range strings.SplitSeq(lower, "/") {
		if excludedMigrationPart(part) {
			return true
		}
		switch part {
		case ".claude", ".cursor", ".windsurf", ".gemini", ".kiro", ".cline", ".roo", ".pytest_cache", ".mypy_cache", ".ruff_cache", ".tox":
			return true
		}
	}
	switch path.Base(lower) {
	case ".netrc", ".gemrc", "credentials.toml", ".git-credentials", "id_rsa", "id_ed25519", "credentials", "pip.conf":
		return true
	}
	return strings.HasSuffix("/"+lower, "/.bundle/config") || strings.HasSuffix(lower, ".key") || strings.HasSuffix(lower, ".pem")
}

func safeSource(name string) bool {
	return validSourcePath(name) && !excludedSource(name)
}

// Use committed regular files only. Neither an index nor repository history goes to the agent.
func readMigrationSource(ctx context.Context, root, rev string) (tree, error) {
	return readCommittedSource(ctx, root, rev, nil, nil)
}

// Only archive consumers can opt in to preserving links. Workspaces written
// on the host and migration submissions still require regular files.
func readCommittedSource(ctx context.Context, root, rev string, links map[string]bool, exclude func(string) bool) (tree, error) {
	if !revisionPattern.MatchString(rev) {
		return nil, errors.New("pin the application to a full commit SHA")
	}
	// Read Git objects directly. Archives apply export-ignore and export-subst.
	var listing limitedLog
	cmd := gitCommand(ctx, root, nil, "--no-replace-objects", "ls-tree", "-rz", "--full-tree", rev+"^{commit}")
	cmd.Stdout = &listing
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if listing.overflow {
		return nil, errors.New("oversized source listing")
	}
	type entry struct {
		path, id   string
		executable bool
	}
	var entries []entry
	var ids bytes.Buffer
	for record := range strings.SplitSeq(strings.TrimSuffix(listing.String(), "\x00"), "\x00") {
		if record == "" {
			continue
		}
		meta, path, _ := strings.Cut(record, "\t")
		if exclude != nil && exclude(path) {
			continue
		}
		mode, id, _ := strings.Cut(meta, " blob ")
		link := mode == "120000" && links != nil
		if link {
			links[path] = true
		}
		if (mode != "100644" && mode != "100755" && !link) || !revisionPattern.MatchString(id) || !safeMigrationSource(path) || len(entries) >= 50000 {
			return nil, fmt.Errorf("unsupported or oversized source: %s", path)
		}
		entries = append(entries, entry{path, id, mode == "100755"})
		fmt.Fprintln(&ids, id)
	}

	cmd = gitCommand(ctx, root, ids.Bytes(), "--no-replace-objects", "cat-file", "--batch")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		if cmd.ProcessState == nil {
			out.Close()
			cmd.Wait()
		}
	}()
	reader := bufio.NewReader(out)
	files := tree{}
	left := 128 << 20
	for _, e := range entries {
		header, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		raw, ok := strings.CutPrefix(strings.TrimSuffix(header, "\n"), e.id+" blob ")
		size, err := strconv.Atoi(raw)
		if !ok || err != nil || size < 0 || size > left {
			return nil, fmt.Errorf("missing or oversized blob: %s", e.path)
		}
		left -= size
		data := make([]byte, size+1)
		if _, err := io.ReadFull(reader, data); err != nil {
			return nil, err
		}
		if data[size] != '\n' {
			return nil, errors.New("invalid Git blob separator")
		}
		files[e.path] = sourceFile{data[:size], e.executable}
	}
	if err = cmd.Wait(); err != nil {
		return nil, err
	}
	return files, nil
}

func (t tree) write(dir string) error {
	for p, file := range t {
		if !fs.ValidPath(p) {
			return fmt.Errorf("invalid snapshot path %q", p)
		}
		path := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		mode := fs.FileMode(0600)
		if file.executable {
			mode = 0700
		}
		if err := os.WriteFile(path, file.data, mode); err != nil {
			return err
		}
	}
	return nil
}

func readWorkspace(dir string) (tree, error) {
	return readWorkspaceFiles(dir, safeMigrationSource)
}

func readAgentSubmission(dir string, base tree) (tree, error) {
	// A committed fixture may match a newer exclusion. Allow it through only
	// if the agent preserved the file and its mode.
	files, err := readWorkspaceFiles(dir, func(name string) bool {
		_, existing := base[name]
		return existing || safeSource(name)
	})
	if err != nil {
		return nil, err
	}
	for name, before := range base {
		if excludedSource(name) {
			after, ok := files[name]
			if !ok || before.executable != after.executable || !bytes.Equal(before.data, after.data) {
				return nil, fmt.Errorf("unsupported submission path %q", name)
			}
		}
	}
	return files, nil
}

func readWorkspaceFiles(dir string, allowed func(string) bool) (tree, error) {
	files := tree{}
	left := int64(128 << 20)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		p, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if p == ".commitkin-target" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if !allowed(p) || !d.Type().IsRegular() {
			return fmt.Errorf("unsupported submission path %q", p)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		left -= info.Size()
		if left < 0 || len(files) >= 50000 || !info.Mode().IsRegular() {
			return errors.New("unsupported or oversized submission")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[p] = sourceFile{data, info.Mode()&0111 != 0}
		return nil
	})
	return files, err
}

func (t tree) digest() string {
	h := sha256.New()
	for _, p := range slices.Sorted(maps.Keys(t)) {
		// Keep digests of previously frozen non-executable trees stable.
		if t[p].executable {
			h.Write([]byte{0})
		}
		fmt.Fprintf(h, "%s\x00%x\n", p, sha256.Sum256(t[p].data))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func migrationDiff(ctx context.Context, root string, a, b tree) ([]byte, error) {
	dir, err := os.MkdirTemp(root, "diff-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = a.write(filepath.Join(dir, "a")); err != nil {
		return nil, err
	}
	if err = b.write(filepath.Join(dir, "b")); err != nil {
		return nil, err
	}
	cmd := gitCommand(ctx, dir, nil, "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-prefix", "--binary", "--", "a", "b")
	cmd.Env = append(cmd.Env, "GIT_CEILING_DIRECTORIES="+dir, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	data, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return data, nil
	}
	return data, err
}

var protectedSource = regexp.MustCompile(`(?i)(^|/)(__[^/]+__|tests?|specs?|fixtures?|mocks?|snapshots?|e2e|coverage)(/|$)|[./_-](test|spec|snap|config|setup|fixture|mock)[./_-]|(^|/)(vite|vitest|jest|tsconfig|package)[^/]*\.(json|[mc]?[jt]s)$`)

func (s migrationScenario) inspect(base, target, submission tree) (tree, []string, error) {
	adapter := s.adapter()
	manifests := adapter.config().manifests
	tests := s.tests()
	for _, p := range manifests {
		if target[p].executable != submission[p].executable || !bytes.Equal(target[p].data, submission[p].data) {
			pin, err := adapter.pin(submission, s.Package)
			if err != nil || pin.version != s.To {
				return nil, nil, errors.New("requested dependency was not installed in the submitted lockfile")
			}
			return nil, []string{"unapproved dependency or manifest changes"}, nil
		}
	}
	clean := maps.Clone(base)
	var review []string
	paths := maps.Clone(base)
	maps.Copy(paths, submission)
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		before, had := base[p]
		after, has := submission[p]
		if had == has && before.executable == after.executable && bytes.Equal(before.data, after.data) {
			continue
		}
		if !slices.Contains(manifests, p) && (slices.Contains(tests, p) || protectedSource.MatchString(p) || adapter.protected(p)) {
			review = append(review, p)
			continue
		}
		if has {
			clean[p] = after
		} else {
			delete(clean, p)
		}
	}
	return clean, review, nil
}
