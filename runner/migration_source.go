package main

import (
	"archive/tar"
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
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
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
	Tests      []string     `json:"vitest"`
	Probe      string       `json:"probe"`
	Expected   observations `json:"expected"`
	Guidance   []string     `json:"guidance,omitempty"`
	Model      string       `json:"model"`
}

type observations map[string]any
type tree map[string][]byte

const manifestFile = "package.json"
const lockFile = "package-lock.json"

func checksum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func saveJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	// Readers can open a run while the next attempt is being recorded.
	temp, err := os.CreateTemp(filepath.Dir(path), ".record-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(append(data, '\n')); err != nil {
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

func safeSource(path string) bool {
	if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\\\r\n") {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(path), "/") {
		switch part {
		case ".git", "node_modules", ".codex", ".agents", ".commitkin-target", "commitkin.spec.ts", ".npmrc":
			return false
		}
		if strings.HasPrefix(part, ".env") && part != ".env.example" {
			return false
		}
	}
	return true
}

// Use committed regular files only. Neither an index nor repository history goes to the agent.
func readMigrationSource(ctx context.Context, root, rev string) (tree, error) {
	if !revisionPattern.MatchString(rev) {
		return nil, errors.New("pin the application to a full commit SHA")
	}
	cmd := gitCommand(ctx, root, nil, "archive", rev)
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
	files := tree{}
	tr := tar.NewReader(out)
	left := int64(128 << 20)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		left -= h.Size
		if h.Typeflag != tar.TypeReg || !safeSource(h.Name) || left < 0 || len(files) >= 50000 {
			return nil, fmt.Errorf("unsupported or oversized source: %s", h.Name)
		}
		files[h.Name], err = io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
	}
	if _, err = io.Copy(io.Discard, out); err != nil {
		return nil, err
	}
	if err = cmd.Wait(); err != nil {
		return nil, err
	}
	return files, nil
}

func (t tree) write(dir string) error {
	for p, data := range t {
		if !fs.ValidPath(p) {
			return fmt.Errorf("invalid snapshot path %q", p)
		}
		path := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func readWorkspace(dir string) (tree, error) {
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
		if !safeSource(p) || !d.Type().IsRegular() {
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
		files[p], err = os.ReadFile(path)
		return err
	})
	return files, err
}

func (t tree) digest() string {
	h := sha256.New()
	for _, p := range slices.Sorted(maps.Keys(t)) {
		fmt.Fprintf(h, "%s\x00%x\n", p, sha256.Sum256(t[p]))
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

var npmPackageName = regexp.MustCompile(`^(@[a-z0-9_.-]+/)?[a-z0-9_][a-z0-9_.-]*$`)
var exactNpmVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(-[A-Za-z0-9.-]+)?$`)

type npmEntry struct {
	Name, Version, Resolved, Integrity string
	Link, InBundle                     bool
}

func locked(t tree, name string) (map[string]npmEntry, error) {
	var lock struct {
		LockfileVersion int
		Packages        map[string]npmEntry
	}
	var pkg struct {
		Workspaces                    any
		Dependencies, DevDependencies map[string]string
	}
	if json.Unmarshal(t[manifestFile], &pkg) != nil || json.Unmarshal(t[lockFile], &lock) != nil || pkg.Workspaces != nil || lock.LockfileVersion < 2 || lock.LockfileVersion > 3 || pkg.Dependencies[name]+pkg.DevDependencies[name] == "" {
		return nil, errors.New("expected a direct dependency in a standalone npm application with a v2/v3 lock")
	}
	key := "node_modules/" + name
	for path, e := range lock.Packages {
		if path == "" {
			continue
		}
		if !fs.ValidPath(path) || !strings.HasPrefix(path, "node_modules/") || e.Link || (e.Resolved != "" && !strings.HasPrefix(e.Resolved, "https://registry.npmjs.org/")) || !e.InBundle && (e.Resolved == "" || e.Integrity == "") {
			return nil, fmt.Errorf("unverified npm source: %s", path)
		}
		if path != key && (strings.HasSuffix(path, "/"+key) || e.Name == name) {
			return nil, fmt.Errorf("duplicate or aliased %s", name)
		}
	}
	e := lock.Packages[key]
	if e.Version == "" || e.InBundle || e.Name != "" && e.Name != name || !strings.HasPrefix(e.Resolved, "https://registry.npmjs.org/"+name+"/-/") {
		return nil, fmt.Errorf("missing ordinary npm registry copy of %s", name)
	}
	return lock.Packages, nil
}

func (s migrationScenario) transition(base, target tree) ([]string, error) {
	a, err := locked(base, s.Package)
	if err != nil {
		return nil, err
	}
	b, err := locked(target, s.Package)
	if err != nil {
		return nil, err
	}
	key := "node_modules/" + s.Package
	if a[key].Version == s.To || b[key].Version != s.To {
		return nil, fmt.Errorf("expected an upgrade to %s@%s", s.Package, s.To)
	}
	// Only the reviewed pair of manifests can supply the transition. No agent-generated
	// dependency graph is ever installed.
	normalized := func(t tree) map[string]any {
		var obj map[string]any
		json.Unmarshal(t[manifestFile], &obj)
		for _, section := range []string{"dependencies", "devDependencies"} {
			deps, _ := obj[section].(map[string]any)
			delete(deps, s.Package)
			for _, n := range s.Companions {
				delete(deps, n)
			}
		}
		return obj
	}
	direct := normalized(base)
	if !reflect.DeepEqual(direct, normalized(target)) {
		return nil, errors.New("target changed scripts, metadata or unapproved direct dependencies")
	}
	for _, section := range []string{"dependencies", "devDependencies", "optionalDependencies"} {
		deps, _ := direct[section].(map[string]any)
		for name := range deps {
			path := "node_modules/" + name
			if a[path] != b[path] {
				return nil, fmt.Errorf("target changed the locked copy of unrelated direct dependency %s", name)
			}
		}
	}
	var changes []string
	keys := maps.Clone(a)
	maps.Copy(keys, b)
	for _, p := range slices.Sorted(maps.Keys(keys)) {
		if p != "" && a[p] != b[p] {
			changes = append(changes, fmt.Sprintf("%s: %s → %s", p, a[p].Version, b[p].Version))
		}
	}
	return changes, nil
}

var protectedSource = regexp.MustCompile(`(?i)(^|/)(__[^/]+__|tests?|specs?|fixtures?|mocks?|snapshots?|e2e|coverage)(/|$)|[./_-](test|spec|snap|config|setup|fixture|mock)[./_-]|(^|/)(vite|vitest|jest|tsconfig|package)[^/]*\.(json|[mc]?[jt]s)$`)

func (s migrationScenario) inspect(base, target, submission tree) (tree, []string, error) {
	for _, p := range []string{manifestFile, lockFile} {
		if !bytes.Equal(target[p], submission[p]) {
			graph, err := locked(submission, s.Package)
			if err != nil || graph["node_modules/"+s.Package].Version != s.To {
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
		if had == has && bytes.Equal(before, after) {
			continue
		}
		if slices.Contains(s.Tests, p) || protectedSource.MatchString(p) && p != manifestFile && p != lockFile || p == "prisma/schema.prisma" {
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
