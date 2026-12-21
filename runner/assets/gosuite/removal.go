package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type baseline struct {
	Roots                 map[string]bool
	Imports               map[string][]string
	Version, Dependencies string
}

type loadError struct {
	ImportStack []string
	Pos, Err    string
}

type removal struct{ Root, Path, Message string }

// Capture the active source and physical position before running consumer code.
func (p pkg) imports(visit func(path, pos, key string)) {
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	for _, name := range slices.Concat(p.GoFiles, p.CgoFiles) {
		file := filepath.Join(p.Dir, name)
		rel, err := filepath.Rel(cwd, file)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		fs := token.NewFileSet()
		src, err := parser.ParseFile(fs, rel, data, parser.ImportsOnly)
		if err != nil {
			continue
		}
		digest := sha256.Sum256(data)
		for _, spec := range src.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil || !slices.Contains(p.Imports, path) {
				continue
			}
			pos := fs.PositionFor(spec.Pos(), false).String()
			key := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%x", p.ImportPath, path, pos, digest)))
			visit(path, pos, fmt.Sprintf("%x", key))
		}
	}
}

func (c coverage) baseline(dir string) *baseline {
	b := &baseline{Imports: map[string][]string{}}
	for root := range c.roots {
		p := c.packages[root]
		p.imports(func(path, pos, key string) {
			dep := c.packages[path]
			m := dep.Module
			if m == nil || m.Path != c.target || m.Replace == nil || m.Replace.Dir != dir || m.Dir != dir {
				return
			}
			rel, ok := strings.CutPrefix(path, m.Path+"/")
			if ok && filepath.IsLocal(rel) && dep.Dir == filepath.Join(dir, rel) {
				b.Imports[path] = append(b.Imports[path], key)
			}
		})
	}
	return b
}

// A module ZIP omits nested modules and irregular files. Only retain directories
// genuinely absent from the producer tree, before those exclusions take effect.
func absent(dir, rel string) bool {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		if err != nil || !info.IsDir() {
			return false
		}
		if _, err := os.Lstat(filepath.Join(dir, "go.mod")); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return false
}

func (b baseline) removed(target, dir string) []string {
	var removed []string
	for path := range b.Imports {
		rel, ok := strings.CutPrefix(path, target+"/")
		if ok && absent(dir, rel) {
			removed = append(removed, path)
		}
	}
	return removed
}

func readBaseline() (baseline, error) {
	var b baseline
	data, err := os.ReadFile("/suite/baseline.json")
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	err = json.Unmarshal(data, &b)
	return b, err
}

func recordRemovedPackages(target, dir string) error {
	b, err := readBaseline()
	if err != nil || b.Roots == nil {
		return err
	}
	data, err := json.Marshal(b.removed(target, dir))
	if err != nil {
		return err
	}
	return os.WriteFile("/output/removed.json", data, 0644)
}

func (s *selection) useBaseline(record map[string]string) error {
	b, err := readBaseline()
	if err != nil || b.Version != record["selected_version"] || b.Dependencies != record["dependencies"] {
		return err
	}
	data, err := os.ReadFile("/inputs/removed.json")
	if err != nil {
		return err
	}
	var removed []string
	if err := json.Unmarshal(data, &removed); err != nil {
		return err
	}
	for path := range b.Imports {
		if !slices.Contains(removed, path) {
			delete(b.Imports, path)
		}
	}
	s.base = b
	return nil
}

func (s selection) confirmRemoval(c *coverage) error {
	invalid := errors.New("unconfirmed Go package load error")
	var cause *loadError
	var path string
	for id, p := range c.packages {
		if p.Error == nil {
			continue
		}
		e := p.Error
		expected := "cannot find module providing package " + id + ": import lookup disabled by -mod=readonly"
		if cause != nil || p.Module != nil || !p.DepOnly || !p.Incomplete || len(e.ImportStack) != 1 || e.Err != expected {
			return invalid
		}
		cause, path = e, id
	}
	if cause == nil {
		return invalid
	}
	root := cause.ImportStack[0]
	p := c.packages[root]
	rel, ok := strings.CutPrefix(path, c.target+"/")
	if !ok || !s.base.Roots[root] || !absent(s.targetDir, rel) {
		return invalid
	}
	if len(p.Match) == 0 || p.DepOnly || p.Module == nil || !p.Module.Main || p.ForTest != "" || len(p.DepsErrors) != 1 {
		return invalid
	}
	for id, other := range c.packages {
		if id != path && other.Incomplete && len(other.DepsErrors) == 0 {
			return invalid
		}
		for _, e := range other.DepsErrors {
			if e.Pos != cause.Pos || e.Err != cause.Err || !slices.Equal(e.ImportStack, cause.ImportStack) {
				return invalid
			}
		}
	}
	p.imports(func(imported, pos, key string) {
		if path == imported && pos == cause.Pos && slices.Contains(s.base.Imports[path], key) {
			c.removed = &removal{root, path, pos + ": " + cause.Err}
		}
	})
	if c.removed == nil {
		return invalid
	}
	return nil
}
