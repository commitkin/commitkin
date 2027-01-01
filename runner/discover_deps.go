package main

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/mod/modfile"
)

type dependencyEvidence struct {
	Found           bool   `json:"found"`
	Direct          bool   `json:"direct"`
	Kind            string `json:"kind,omitempty"`
	Requirement     string `json:"requirement,omitempty"`
	ResolvedVersion string `json:"resolved_version,omitempty"`
	ManifestPath    string `json:"manifest_path,omitempty"`
	SourceMismatch  string `json:"source_mismatch,omitempty"`
}

var (
	gemfileLineDeclRe  = regexp.MustCompile(`^\s*gem(?:\s*\(|\s+)['"]([^'"]+)['"](.*)$`)
	gemfileGroupOpenRe = regexp.MustCompile(`^\s*group\b([^#]*)\bdo\s*$`)
	gemspecAddDepRe    = regexp.MustCompile(`\badd_(?:(runtime|development)_)?dependency(?:\s*\(|\s+)['"]([^'"]+)['"](.*)$`)
	rubyQuotedStringRe = regexp.MustCompile(`['"]([^'"]+)['"]`)
	rubyVersionReqRe   = regexp.MustCompile(`^(?:~>|>=|<=|!=|==|=|>|<)?\s*[0-9][0-9A-Za-z._-]*$`)
	gemLockSpecLineRe  = regexp.MustCompile(`^    ([A-Za-z0-9._-]+) \(([^)]+)\)`)
	gemLockDepLineRe   = regexp.MustCompile(`^  ([A-Za-z0-9._-]+)(?: \(([^)]+)\))?(!?)\s*$`)
	pythonReqSpecRe    = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)(?:\[[^\]]*\])?\s*(.*)$`)
)

func stripRubyComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func extractRubyRequirements(tail string) string {
	// Stop before keyword options (e.g., require:, path:, git:, group:) so we only capture version constraints.
	if idx := strings.Index(tail, ":"); idx >= 0 {
		// Look for `, key:` or `=>` pattern; trim from the comma preceding it.
		for _, sep := range []string{",", "("} {
			_ = sep
		}
	}
	var reqs []string
	for _, part := range strings.Split(tail, ",") {
		part = strings.TrimSpace(part)
		part = strings.TrimRight(part, ")")
		if part == "" {
			continue
		}
		// Skip keyword arguments like `require: false` or `:group => :test`.
		if strings.Contains(part, "=>") {
			continue
		}
		if colon := strings.IndexByte(part, ':'); colon >= 0 {
			before := strings.TrimSpace(part[:colon])
			if !strings.HasPrefix(before, "'") && !strings.HasPrefix(before, `"`) {
				continue
			}
		}
		m := rubyQuotedStringRe.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		val := strings.TrimSpace(m[1])
		if rubyVersionReqRe.MatchString(val) {
			reqs = append(reqs, val)
		}
	}
	return strings.Join(reqs, ", ")
}

func parseGemfileDependency(data []byte, pkg string) dependencyEvidence {
	var ev dependencyEvidence
	groupStack := []string{}
	blockDepth := 0
	for raw := range strings.Lines(string(data)) {
		line := strings.TrimSpace(stripRubyComment(raw))
		if line == "" {
			continue
		}
		if m := gemfileGroupOpenRe.FindStringSubmatch(line); m != nil {
			kind := "runtime"
			lower := strings.ToLower(m[1])
			if strings.Contains(lower, "development") || strings.Contains(lower, "test") {
				if !strings.Contains(lower, "production") {
					kind = "development"
				}
			}
			groupStack = append(groupStack, kind)
			blockDepth++
			continue
		}
		if line == "end" {
			if blockDepth > 0 {
				blockDepth--
				if len(groupStack) > blockDepth {
					groupStack = groupStack[:blockDepth]
				}
			}
			continue
		}
		if strings.HasSuffix(line, " do") || strings.Contains(line, " do |") {
			blockDepth++
		}
		m := gemfileLineDeclRe.FindStringSubmatch(line)
		if m == nil || m[1] != pkg {
			continue
		}
		kind := "runtime"
		if len(groupStack) > 0 && groupStack[len(groupStack)-1] == "development" {
			kind = "development"
		}
		tail := m[2]
		lowerTail := strings.ToLower(tail)
		if strings.Contains(lowerTail, "group:") && (strings.Contains(lowerTail, "development") || strings.Contains(lowerTail, "test")) {
			kind = "development"
		}
		ev = dependencyEvidence{
			Found:       true,
			Direct:      true,
			Kind:        kind,
			Requirement: extractRubyRequirements(tail),
		}
		if kind == "runtime" {
			return ev
		}
	}
	return ev
}

func parseGemfileLockDependency(data []byte, pkg string) dependencyEvidence {
	var ev dependencyEvidence
	section := ""
	inSpecs := false
	for raw := range strings.Lines(string(data)) {
		trimmed := strings.TrimRight(raw, "\r\n")
		if trimmed == "" {
			inSpecs = false
			continue
		}
		if !strings.HasPrefix(trimmed, " ") {
			section = strings.TrimSpace(trimmed)
			inSpecs = false
			continue
		}
		switch section {
		case "GEM", "PATH", "GIT":
			if strings.TrimSpace(trimmed) == "specs:" {
				inSpecs = true
				continue
			}
			if !inSpecs {
				continue
			}
			if m := gemLockSpecLineRe.FindStringSubmatch(trimmed); m != nil && m[1] == pkg {
				ver := strings.TrimSpace(m[2])
				// Strip Bundler platform suffix when present (e.g. "1.7.1-aarch64-linux" -> "1.7.1").
				if dash := strings.IndexByte(ver, '-'); dash > 0 && !strings.HasPrefix(ver[dash+1:], "rc") && !strings.HasPrefix(ver[dash+1:], "pre") && !strings.HasPrefix(ver[dash+1:], "alpha") && !strings.HasPrefix(ver[dash+1:], "beta") {
					ver = ver[:dash]
				}
				ev.Found = true
				if ev.ResolvedVersion == "" {
					ev.ResolvedVersion = ver
				}
				if ev.Kind == "" {
					ev.Kind = "transitive"
				}
			}
		case "DEPENDENCIES":
			if m := gemLockDepLineRe.FindStringSubmatch(trimmed); m != nil && m[1] == pkg {
				ev.Found = true
				ev.Direct = true
				ev.Kind = "direct"
				if req := strings.TrimSpace(m[2]); req != "" && ev.Requirement == "" {
					ev.Requirement = req
				}
			}
		}
	}
	return ev
}

func parseGemspecDependency(data []byte, pkg string) dependencyEvidence {
	var ev dependencyEvidence
	for raw := range strings.Lines(string(data)) {
		line := strings.TrimSpace(stripRubyComment(raw))
		if line == "" {
			continue
		}
		m := gemspecAddDepRe.FindStringSubmatch(line)
		if m == nil || m[2] != pkg {
			continue
		}
		kind := "runtime"
		if m[1] == "development" {
			kind = "development"
		}
		ev = dependencyEvidence{
			Found:       true,
			Direct:      true,
			Kind:        kind,
			Requirement: extractRubyRequirements(m[3]),
		}
		if kind == "runtime" {
			return ev
		}
	}
	return ev
}

func inspectConsumerDependency(eco, pkg string, files tree, workdir string) dependencyEvidence {
	switch eco {
	case "ruby":
		return inspectRubyDependency(pkg, files, workdir)
	case "npm":
		return inspectNpmDependency(pkg, files, workdir)
	case "python":
		return inspectPythonDependency(pkg, files, workdir)
	case "go":
		return inspectGoDependency(pkg, files, workdir)
	case "rust":
		return inspectRustDependency(pkg, files, workdir)
	}
	return dependencyEvidence{}
}

func inspectRubyDependency(pkg string, files tree, workdir string) dependencyEvidence {
	var ev dependencyEvidence
	if f, ok := files[workdirJoin(workdir, "Gemfile")]; ok && len(f.data) > 0 {
		if g := parseGemfileDependency(f.data, pkg); g.Found {
			ev = g
			ev.ManifestPath = workdirJoin(workdir, "Gemfile")
		}
	}
	// Check root gemspecs in workdir.
	prefix := workdirPrefix(workdir)
	for _, file := range sortedTreeKeys(files) {
		rel, ok := strings.CutPrefix(file, prefix)
		if !ok || strings.Contains(rel, "/") || !strings.HasSuffix(rel, ".gemspec") {
			continue
		}
		if f := files[file]; len(f.data) > 0 {
			if gs := parseGemspecDependency(f.data, pkg); gs.Found {
				if !ev.Found || (!ev.Direct && gs.Direct) || (ev.Kind == "development" && gs.Kind == "runtime") {
					ev.Found = true
					ev.Direct = true
					ev.Kind = gs.Kind
					if gs.Requirement != "" {
						ev.Requirement = gs.Requirement
					}
					ev.ManifestPath = file
				}
			}
		}
	}
	if f, ok := files[workdirJoin(workdir, "Gemfile.lock")]; ok && len(f.data) > 0 {
		if lk := parseGemfileLockDependency(f.data, pkg); lk.Found {
			if !ev.Found {
				ev = lk
				ev.ManifestPath = workdirJoin(workdir, "Gemfile.lock")
			} else {
				if ev.ResolvedVersion == "" {
					ev.ResolvedVersion = lk.ResolvedVersion
				}
				if ev.Requirement == "" && lk.Requirement != "" {
					ev.Requirement = lk.Requirement
				}
				if lk.Direct {
					ev.Direct = true
				}
			}
		}
	}
	return ev
}

func inspectNpmDependency(pkg string, files tree, workdir string) dependencyEvidence {
	var ev dependencyEvidence
	pkgPath := workdirJoin(workdir, "package.json")
	if f, ok := files[pkgPath]; ok && len(f.data) > 0 {
		var manifest struct {
			Dependencies         map[string]string `json:"dependencies"`
			DevDependencies      map[string]string `json:"devDependencies"`
			PeerDependencies     map[string]string `json:"peerDependencies"`
			OptionalDependencies map[string]string `json:"optionalDependencies"`
		}
		if json.Unmarshal(f.data, &manifest) == nil {
			for _, group := range []struct {
				kind string
				deps map[string]string
			}{
				{"runtime", manifest.Dependencies},
				{"runtime", manifest.PeerDependencies},
				{"runtime", manifest.OptionalDependencies},
				{"development", manifest.DevDependencies},
			} {
				if req, ok := group.deps[pkg]; ok {
					ev = dependencyEvidence{
						Found:        true,
						Direct:       true,
						Kind:         group.kind,
						Requirement:  strings.TrimSpace(req),
						ManifestPath: pkgPath,
					}
					break
				}
			}
		}
	}
	lockPath := workdirJoin(workdir, "package-lock.json")
	if f, ok := files[lockPath]; ok && len(f.data) > 0 {
		var lock struct {
			Packages map[string]struct {
				Version string `json:"version"`
			} `json:"packages"`
		}
		if json.Unmarshal(f.data, &lock) == nil {
			if entry, ok := lock.Packages["node_modules/"+pkg]; ok && entry.Version != "" {
				if !ev.Found {
					ev = dependencyEvidence{
						Found:           true,
						Direct:          false,
						Kind:            "transitive",
						ResolvedVersion: entry.Version,
						ManifestPath:    lockPath,
					}
				} else {
					ev.ResolvedVersion = entry.Version
				}
			}
		}
	}
	return ev
}

func inspectPythonDependency(pkg string, files tree, workdir string) dependencyEvidence {
	want := distributionKey(pkg)
	ppPath := workdirJoin(workdir, "pyproject.toml")
	if f, ok := files[ppPath]; ok && len(f.data) > 0 {
		var manifest struct {
			Project struct {
				Dependencies         []string            `toml:"dependencies"`
				OptionalDependencies map[string][]string `toml:"optional-dependencies"`
			} `toml:"project"`
		}
		if toml.Unmarshal(f.data, &manifest) == nil {
			for _, spec := range manifest.Project.Dependencies {
				if m := pythonReqSpecRe.FindStringSubmatch(spec); m != nil && distributionKey(m[1]) == want {
					return dependencyEvidence{
						Found:        true,
						Direct:       true,
						Kind:         "runtime",
						Requirement:  strings.TrimSpace(m[2]),
						ManifestPath: ppPath,
					}
				}
			}
			for _, group := range manifest.Project.OptionalDependencies {
				for _, spec := range group {
					if m := pythonReqSpecRe.FindStringSubmatch(spec); m != nil && distributionKey(m[1]) == want {
						return dependencyEvidence{
							Found:        true,
							Direct:       true,
							Kind:         "development",
							Requirement:  strings.TrimSpace(m[2]),
							ManifestPath: ppPath,
						}
					}
				}
			}
		}
	}
	for _, name := range []string{"requirements.txt", "requirements-test.txt", "requirements-dev.txt"} {
		reqPath := workdirJoin(workdir, name)
		f, ok := files[reqPath]
		if !ok || len(f.data) == 0 {
			continue
		}
		for raw := range strings.Lines(string(f.data)) {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
				continue
			}
			if idx := strings.IndexByte(line, '#'); idx >= 0 {
				line = strings.TrimSpace(line[:idx])
			}
			if m := pythonReqSpecRe.FindStringSubmatch(line); m != nil && distributionKey(m[1]) == want {
				req := strings.TrimSpace(m[2])
				resolved := ""
				if strings.HasPrefix(req, "==") {
					resolved = strings.TrimSpace(strings.TrimPrefix(req, "=="))
					if sp := strings.IndexAny(resolved, " ;"); sp >= 0 {
						resolved = resolved[:sp]
					}
				}
				return dependencyEvidence{
					Found:           true,
					Direct:          true,
					Kind:            "direct",
					Requirement:     req,
					ResolvedVersion: resolved,
					ManifestPath:    reqPath,
				}
			}
		}
	}
	return dependencyEvidence{}
}

func inspectGoDependency(pkg string, files tree, workdir string) dependencyEvidence {
	modPath := workdirJoin(workdir, "go.mod")
	f, ok := files[modPath]
	if !ok || len(f.data) == 0 {
		return dependencyEvidence{}
	}
	parsed, err := modfile.Parse("go.mod", f.data, nil)
	if err != nil {
		parsed, err = modfile.ParseLax("go.mod", f.data, nil)
		if err != nil {
			return dependencyEvidence{}
		}
	}
	for _, req := range parsed.Require {
		if req.Mod.Path == pkg {
			kind := "direct"
			if req.Indirect {
				kind = "transitive"
			}
			return dependencyEvidence{
				Found:           true,
				Direct:          !req.Indirect,
				Kind:            kind,
				ResolvedVersion: req.Mod.Version,
				ManifestPath:    modPath,
			}
		}
	}
	return dependencyEvidence{}
}

func inspectRustDependency(pkg string, files tree, workdir string) dependencyEvidence {
	var ev dependencyEvidence
	cargoPath := workdirJoin(workdir, "Cargo.toml")
	if f, ok := files[cargoPath]; ok && len(f.data) > 0 {
		var manifest map[string]any
		if toml.Unmarshal(f.data, &manifest) == nil {
			if found, kind, req := cargoDepDetails(manifest, pkg); found {
				ev = dependencyEvidence{
					Found:        true,
					Direct:       true,
					Kind:         kind,
					Requirement:  req,
					ManifestPath: cargoPath,
				}
			}
		}
	}
	lockPath := workdirJoin(workdir, "Cargo.lock")
	if f, ok := files[lockPath]; ok && len(f.data) > 0 {
		var lock struct {
			Package []struct {
				Name    string `toml:"name"`
				Version string `toml:"version"`
			} `toml:"package"`
		}
		if toml.Unmarshal(f.data, &lock) == nil {
			for _, p := range lock.Package {
				if p.Name == pkg {
					if !ev.Found {
						ev = dependencyEvidence{
							Found:           true,
							Direct:          false,
							Kind:            "transitive",
							ResolvedVersion: p.Version,
							ManifestPath:    lockPath,
						}
					} else if ev.ResolvedVersion == "" {
						ev.ResolvedVersion = p.Version
					}
					break
				}
			}
		}
	}
	return ev
}

func cargoDepDetails(table map[string]any, pkg string) (bool, string, string) {
	sections := []struct {
		key  string
		kind string
	}{
		{"dependencies", "runtime"},
		{"build-dependencies", "development"},
		{"build_dependencies", "development"},
		{"dev-dependencies", "development"},
		{"dev_dependencies", "development"},
	}
	for _, s := range sections {
		deps, _ := table[s.key].(map[string]any)
		for name, raw := range deps {
			depName := name
			req := ""
			switch v := raw.(type) {
			case string:
				req = v
			case map[string]any:
				if p, ok := v["package"].(string); ok && p != "" {
					depName = p
				}
				if ver, ok := v["version"].(string); ok {
					req = ver
				}
			}
			if depName == pkg {
				return true, s.kind, req
			}
		}
	}
	targets, _ := table["target"].(map[string]any)
	for _, t := range targets {
		if sub, ok := t.(map[string]any); ok {
			if found, kind, req := cargoDepDetails(sub, pkg); found {
				return true, kind, req
			}
		}
	}
	return false, "", ""
}

func isIgnoredManifestPath(rel string) bool {
	if excludedSource(rel) {
		return true
	}
	lower := strings.ToLower(path.Clean(rel))
	parts := strings.Split(lower, "/")
	for i, part := range parts {
		switch part {
		case "vendor", "tmp", "log", "node_modules", ".bundle", "fixtures", "testdata", "dummy":
			return true
		case "test", "tests", "spec":
			// Allow root-level manifests, ignore manifests nested inside test/spec fixture dirs.
			if i < len(parts)-1 {
				return true
			}
		}
	}
	return false
}

func isManifestForEcosystem(eco, file string) bool {
	base := path.Base(file)
	switch eco {
	case "ruby":
		return base == "Gemfile" || base == "Gemfile.lock" || strings.HasSuffix(base, ".gemspec")
	case "npm":
		return base == "package.json" || base == "package-lock.json"
	case "python":
		return base == "pyproject.toml" || base == "requirements.txt" || base == "requirements-dev.txt" || base == "requirements-test.txt"
	case "go":
		return base == "go.mod"
	case "rust":
		return base == "Cargo.toml" || base == "Cargo.lock"
	}
	return false
}

func discoverAppWorkdirs(eco string, paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, file := range paths {
		if !isManifestForEcosystem(eco, file) || isIgnoredManifestPath(file) {
			continue
		}
		dir := path.Dir(file)
		if dir == "" {
			dir = "."
		}
		if !seen[dir] {
			seen[dir] = true
			out = append(out, dir)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if a == "." && b != "." {
			return -1
		}
		if b == "." && a != "." {
			return 1
		}
		return strings.Compare(a, b)
	})
	return out
}

var rustInlineTest = regexp.MustCompile(`(?m)(?:^|[{};])\s*#\s*\[\s*(?:[\w:]+::)?test\s*\]`)

func detectTestFramework(eco string, files tree, workdir string) string {
	switch eco {
	case "ruby":
		inv := inspectRubyTests(files, workdir)
		hasMinitest := len(inv.nestedSuffix)+len(inv.nestedPrefix) > 0
		hasRSpec := len(inv.rspecTests) > 0
		hasSystem := len(inv.systemTests) > 0
		switch {
		case hasMinitest && hasRSpec:
			return "Minitest, RSpec"
		case hasMinitest:
			return "Minitest"
		case hasRSpec:
			return "RSpec"
		case hasSystem:
			return "System tests only"
		default:
			return "None"
		}
	case "npm":
		if f, ok := files[workdirJoin(workdir, "package.json")]; ok && len(f.data) > 0 {
			var pkg struct {
				Scripts map[string]string `json:"scripts"`
			}
			if json.Unmarshal(f.data, &pkg) == nil {
				ts := strings.TrimSpace(pkg.Scripts["test"])
				if isLiteralNodeTestScript(ts) {
					return "node:test"
				}
				if m := unsupportedNpmRe.FindString(ts); m != "" {
					return strings.TrimSpace(m)
				}
			}
		}
		if detectNodeTestGlob(files, workdir) != "" {
			return "node:test"
		}
		return "None"
	case "python":
		for file := range files {
			rel, ok := trimWorkdir(workdir, file)
			if !ok {
				continue
			}
			base := path.Base(rel)
			if strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py") || strings.HasSuffix(base, "_test.py") {
				return "pytest"
			}
		}
		return "None"
	case "go":
		for file := range files {
			rel, ok := trimWorkdir(workdir, file)
			if ok && strings.HasSuffix(rel, "_test.go") {
				return "go test"
			}
		}
		return "None"
	case "rust":
		for file, f := range files {
			rel, ok := trimWorkdir(workdir, file)
			if !ok || !strings.HasSuffix(rel, ".rs") {
				continue
			}
			if rustIntegrationTest.MatchString(rel) ||
				(strings.HasPrefix(rel, "tests/") && strings.Count(rel, "/") == 2 && path.Base(rel) == "main.rs") ||
				(strings.HasPrefix(rel, "src/") && rustInlineTest.Match(f.data)) {
				return "cargo test"
			}
		}
		return "None"
	}
	return "Unknown"
}

func sortedTreeKeys(files tree) []string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
