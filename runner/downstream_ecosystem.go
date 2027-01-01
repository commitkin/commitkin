package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

type downstreamAdapter struct {
	image, runtime, setup, test, manifest string
	action, versionKey, label             string
}

var downstreamAdapters = map[string]downstreamAdapter{
	"npm":    {"node", "24", "npm ci", "npm test", "package.json", "actions/setup-node", "node-version", "Node.js"},
	"python": {"python", "3.12", `pip install -e ".[test]"`, "pytest", "pyproject.toml", "actions/setup-python", "python-version", "Python"},
	"go":     {"golang", "1.27.5", "go mod download", "go test ./...", "go.mod", "actions/setup-go", "go-version", "Go"},
	"rust":   {"rust", "1.100.1", "cargo fetch --locked", "cargo test", "Cargo.toml", "dtolnay/rust-toolchain", "toolchain", "Rust"},
	"ruby":   {"ruby", "4.0.10", "bundle install", "bundle exec ruby -Itest test/*_test.rb", "*.gemspec", "ruby/setup-ruby", "ruby-version", "Ruby"},
}

var runtimeVersion = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3}){0,2}$`)

func validDownstreamPackage(eco, name string) bool {
	if !recipePkgNameRe.MatchString(name) || validateOverridePackage(eco, name) != nil {
		return false
	}
	switch eco {
	case "npm":
		return npmPackageName.MatchString(name) && !strings.HasPrefix(name, "@.")
	case "python":
		return pythonPackage.MatchString(name)
	case "go":
		return module.CheckPath(name) == nil
	case "rust", "ruby":
		return true
	}
	return false
}

func validDownstreamRelease(eco, version string) bool {
	switch eco {
	case "npm":
		return exactNpmVersion.MatchString(version)
	case "python":
		return pythonVersion.MatchString(version)
	case "go":
		return semver.IsValid(version) && module.CanonicalVersion(version) == version
	case "rust":
		return semver.IsValid("v" + version)
	case "ruby":
		return gemRelease.MatchString(version)
	}
	return false
}

func downstreamPackage(eco string, files tree) (string, error) {
	var name string
	switch eco {
	case "npm":
		var pkg struct {
			Name       string
			Workspaces any
		}
		if json.Unmarshal(files["package.json"].data, &pkg) != nil || pkg.Workspaces != nil {
			return "", errors.New("expected a standalone package.json")
		}
		name = pkg.Name
	case "go":
		name = modfile.ModulePath(files["go.mod"].data)
	case "rust":
		var pkg struct {
			Package   struct{ Name string }
			Workspace any
		}
		if _, err := toml.Decode(string(files["Cargo.toml"].data), &pkg); err != nil || pkg.Workspace != nil {
			return "", errors.New("expected a standalone Cargo.toml")
		}
		name = pkg.Package.Name
	case "ruby":
		for file := range files {
			if path.Base(file) == file && strings.HasSuffix(file, ".gemspec") {
				if name != "" {
					return "", errors.New("choose a producer with one root gemspec")
				}
				name = strings.TrimSuffix(file, ".gemspec")
			}
		}
	}
	if !validDownstreamPackage(eco, name) {
		return "", fmt.Errorf("expected a valid producer name in %s", downstreamAdapters[eco].manifest)
	}
	return name, nil
}

func detectProducerEcosystem(files tree) (string, error) {
	var matches []string
	for _, eco := range []string{"npm", "python", "go", "rust", "ruby"} {
		if eco == "python" {
			if pythonProducerName(files) != "" {
				matches = append(matches, eco)
			}
			continue
		}
		if _, err := downstreamPackage(eco, files); err == nil {
			matches = append(matches, eco)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("multiple ecosystems detected (%s); supply --ecosystem npm, python, go, rust or ruby", strings.Join(matches, ", "))
	}
	return "", errors.New("supply --ecosystem npm, python, go, rust or ruby")
}

func pythonProducerName(files tree) string {
	var manifest struct {
		Project struct{ Name string }
	}
	if data, ok := files["pyproject.toml"]; ok && toml.Unmarshal(data.data, &manifest) == nil && pythonPackage.MatchString(manifest.Project.Name) {
		return manifest.Project.Name
	}
	return ""
}

func detectProducerHint(eco string, files tree) string {
	if eco == "" {
		detected, err := detectProducerEcosystem(files)
		if err != nil {
			return ""
		}
		eco = detected
	}
	if eco == "python" {
		return pythonProducerName(files)
	}
	name, err := downstreamPackage(eco, files)
	if err != nil {
		return ""
	}
	return name
}

func hasConsumerManifest(eco string, files tree) bool {
	switch eco {
	case "npm":
		_, hasPkg := files["package.json"]
		_, hasLock := files["package-lock.json"]
		return hasPkg || hasLock
	case "python":
		for _, name := range []string{"pyproject.toml", "requirements.txt", "setup.py", "setup.cfg"} {
			if _, ok := files[name]; ok {
				return true
			}
		}
		return false
	case "go":
		_, ok := files["go.mod"]
		return ok
	case "rust":
		_, ok := files["Cargo.toml"]
		return ok
	case "ruby":
		if _, ok := files["Gemfile"]; ok {
			return true
		}
		if _, ok := files["Gemfile.lock"]; ok {
			return true
		}
		for file := range files {
			if path.Base(file) == file && strings.HasSuffix(file, ".gemspec") {
				return true
			}
		}
		return false
	}
	return false
}

var (
	rubyGemDecl     = regexp.MustCompile(`(?m)^\s*gem\s+['"]([^'"]+)['"]`)
	rubyGemspecDecl = regexp.MustCompile(`(?m)^[^#\n]*?\badd_(?:runtime_|development_)?dependency\s*\(?\s*['"]([^'"]+)['"]`)
	rubyLockSpec    = regexp.MustCompile(`(?m)^    ([A-Za-z0-9._-]+) \(`)
	pythonReqName   = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)`)
)

func cargoTableHasPackage(table map[string]any, pkg string) bool {
	for _, section := range []string{"dependencies", "dev-dependencies", "build-dependencies", "dev_dependencies", "build_dependencies"} {
		deps, _ := table[section].(map[string]any)
		for name, dep := range deps {
			spec, _ := dep.(map[string]any)
			if upstream, ok := spec["package"].(string); ok {
				name = upstream
			}
			if name == pkg {
				return true
			}
		}
	}
	return false
}

func consumerManifestHasPackage(eco string, files tree, pkg string) bool {
	switch eco {
	case "npm":
		data, ok := files["package.json"]
		if !ok {
			return false
		}
		var manifest struct {
			Dependencies         map[string]any `json:"dependencies"`
			DevDependencies      map[string]any `json:"devDependencies"`
			PeerDependencies     map[string]any `json:"peerDependencies"`
			OptionalDependencies map[string]any `json:"optionalDependencies"`
		}
		if json.Unmarshal(data.data, &manifest) != nil {
			return false
		}
		for _, deps := range []map[string]any{manifest.Dependencies, manifest.DevDependencies, manifest.PeerDependencies, manifest.OptionalDependencies} {
			if _, exists := deps[pkg]; exists {
				return true
			}
		}
		return false
	case "python":
		want := distributionKey(pkg)
		if data, ok := files["pyproject.toml"]; ok {
			var manifest struct {
				Project struct {
					Dependencies         []string            `toml:"dependencies"`
					OptionalDependencies map[string][]string `toml:"optional-dependencies"`
				} `toml:"project"`
			}
			if toml.Unmarshal(data.data, &manifest) == nil {
				for _, spec := range manifest.Project.Dependencies {
					if m := pythonReqName.FindStringSubmatch(spec); m != nil && distributionKey(m[1]) == want {
						return true
					}
				}
				for _, group := range manifest.Project.OptionalDependencies {
					for _, spec := range group {
						if m := pythonReqName.FindStringSubmatch(spec); m != nil && distributionKey(m[1]) == want {
							return true
						}
					}
				}
			}
		}
		if data, ok := files["requirements.txt"]; ok {
			for line := range strings.Lines(string(data.data)) {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
					continue
				}
				if m := pythonReqName.FindStringSubmatch(line); m != nil && distributionKey(m[1]) == want {
					return true
				}
			}
		}
		return false
	case "go":
		data, ok := files["go.mod"]
		if !ok {
			return false
		}
		f, err := modfile.ParseLax("go.mod", data.data, nil)
		if err != nil {
			return false
		}
		for _, req := range f.Require {
			if req.Mod.Path == pkg {
				return true
			}
		}
		return false
	case "rust":
		data, ok := files["Cargo.toml"]
		if !ok {
			return false
		}
		var manifest map[string]any
		if toml.Unmarshal(data.data, &manifest) != nil {
			return false
		}
		if cargoTableHasPackage(manifest, pkg) {
			return true
		}
		targets, _ := manifest["target"].(map[string]any)
		for _, target := range targets {
			table, _ := target.(map[string]any)
			if cargoTableHasPackage(table, pkg) {
				return true
			}
		}
		return false
	case "ruby":
		if data, ok := files["Gemfile"]; ok {
			for _, m := range rubyGemDecl.FindAllSubmatch(data.data, -1) {
				if string(m[1]) == pkg {
					return true
				}
			}
		}
		if data, ok := files["Gemfile.lock"]; ok {
			for _, m := range rubyLockSpec.FindAllSubmatch(data.data, -1) {
				if string(m[1]) == pkg {
					return true
				}
			}
		}
		for file, src := range files {
			if path.Base(file) == file && strings.HasSuffix(file, ".gemspec") {
				for _, m := range rubyGemspecDecl.FindAllSubmatch(src.data, -1) {
					if string(m[1]) == pkg {
						return true
					}
				}
			}
		}
		return false
	}
	return false
}

func disambiguateConsumerEcosystem(matches []string, files tree, packages []string) (string, bool) {
	if len(packages) == 0 {
		return "", false
	}
	declared := make(map[string]int)
	knownPackages := 0
	for _, pkg := range packages {
		found := false
		for _, eco := range matches {
			if consumerManifestHasPackage(eco, files, pkg) {
				declared[eco]++
				found = true
			}
		}
		if found {
			knownPackages++
		}
	}
	var depMatches, syntaxMatches []string
	for _, eco := range matches {
		if declared[eco] == len(packages) {
			depMatches = append(depMatches, eco)
		}
		allValid := true
		for _, pkg := range packages {
			if !validDownstreamPackage(eco, pkg) {
				allValid = false
				break
			}
		}
		if allValid {
			syntaxMatches = append(syntaxMatches, eco)
		}
	}
	if len(depMatches) == 1 {
		return depMatches[0], true
	}
	// Syntax can fill in missing declarations only when the inferred
	// ecosystem accounts for every package declared in any manifest.
	if len(depMatches) == 0 && len(syntaxMatches) == 1 && declared[syntaxMatches[0]] == knownPackages {
		return syntaxMatches[0], true
	}
	return "", false
}

func detectConsumerEcosystem(files tree, packages []string) (string, error) {
	var matches []string
	for _, eco := range []string{"npm", "python", "go", "rust", "ruby"} {
		if hasConsumerManifest(eco, files) {
			matches = append(matches, eco)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		if eco, ok := disambiguateConsumerEcosystem(matches, files, packages); ok {
			return eco, nil
		}
		return "", fmt.Errorf("multiple ecosystems detected (%s); supply --ecosystem npm, python, go, rust or ruby", strings.Join(matches, ", "))
	}
	return "", errors.New("could not detect ecosystem; supply --ecosystem npm, python, go, rust or ruby")
}

var testPath = regexp.MustCompile(`^[a-zA-Z0-9_./@*+-]+$`)
var cargoTestName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]*$`)
var cargoTestFilter = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_:-]*$`)
var cargoFeatures = regexp.MustCompile(`^[a-zA-Z0-9_./+,-]+( [a-zA-Z0-9_./+,-]+)*$`)

func nativeArgs(eco string, args []string, setup bool) ([]string, error) {
	if setup {
		if slices.Equal(args, strings.Fields(downstreamAdapters[eco].setup)) ||
			eco == "npm" && slices.Equal(args, []string{"npm", "ci", "--ignore-scripts"}) ||
			eco == "go" && slices.Equal(args, []string{"go", "mod", "download", "all"}) {
			return args, nil
		}
		return nil, fmt.Errorf("expected %s", downstreamAdapters[eco].setup)
	}
	var rest []string
	switch {
	case eco == "npm" && (slices.Equal(args, []string{"npm", "test"}) || slices.Equal(args, []string{"npm", "run", "test"})):
		return args, nil
	case eco == "npm" && len(args) >= 2 && args[0] == "node" && args[1] == "--test":
		rest = args[2:]
	case eco == "ruby" && len(args) >= 4 && args[0] == "bundle" && args[1] == "exec" && args[2] == "ruby":
		rest = args[3:]
		if rest[0] == "-Itest" || rest[0] == "-Ilib:test" {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			return nil, errors.New("select Minitest files")
		}
	case eco == "ruby" && (len(args) >= 2 && args[0] == "bin/rails" || len(args) >= 4 && args[0] == "bundle" && args[1] == "exec" && args[2] == "rails"):
		rest = args[1:]
		if args[0] == "bundle" {
			rest = args[3:]
		}
		if len(rest) > 0 && (rest[0] == "db:test:prepare" || rest[0] == "db:prepare") {
			rest = rest[1:]
		}
		if len(rest) == 0 || rest[0] != "test" {
			return nil, errors.New("unsupported ruby test command")
		}
		for _, sel := range rest[1:] {
			if !testPath.MatchString(sel) || strings.HasPrefix(sel, "-") || path.IsAbs(sel) || strings.Contains(sel, "..") {
				return nil, errors.New("expected repository-relative test file or directory selectors")
			}
		}
		return args, nil
	case eco == "ruby" && (len(args) >= 1 && args[0] == "bin/rspec" || len(args) >= 3 && args[0] == "bundle" && args[1] == "exec" && args[2] == "rspec"):
		rest = args[1:]
		if args[0] == "bundle" {
			rest = args[3:]
		}
		for _, sel := range rest {
			if !testPath.MatchString(sel) || strings.HasPrefix(sel, "-") || path.IsAbs(sel) || strings.Contains(sel, "..") {
				return nil, errors.New("expected repository-relative RSpec file or directory selectors")
			}
		}
		return args, nil
	case eco == "rust" && len(args) >= 2 && args[0] == "cargo" && args[1] == "test":
		rest = args[2:]
		positional := false
		for i := 0; i < len(rest); i++ {
			if rest[i] == "--" {
				for _, opt := range rest[i+1:] {
					if !slices.Contains([]string{"--exact", "--ignored", "--include-ignored"}, opt) {
						return nil, errors.New("unsupported libtest option")
					}
				}
				return args, nil
			}
			flag, val, sep := strings.Cut(rest[i], "=")
			switch flag {
			case "--lib", "--tests", "--locked", "--all-features", "--no-default-features":
				if sep {
					return nil, errors.New("unsupported Cargo selector")
				}
				continue
			case "--test", "--features", "-F":
				if !sep {
					i++
					if i >= len(rest) {
						return nil, errors.New("missing Cargo selector")
					}
					val = rest[i]
				}
				if flag == "--test" {
					if !cargoTestName.MatchString(val) {
						return nil, errors.New("unsupported Cargo selector")
					}
				} else if !cargoFeatures.MatchString(val) || strings.HasPrefix(val, "-") || strings.Contains(val, "..") {
					return nil, errors.New("unsupported Cargo selector")
				}
				continue
			}
			if strings.HasPrefix(rest[i], "-") || positional || !cargoTestFilter.MatchString(rest[i]) {
				return nil, errors.New("unsupported Cargo selector")
			}
			positional = true
		}
		return args, nil
	case eco == "go" && len(args) >= 2 && args[0] == "go" && args[1] == "test":
		rest = args[2:]
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "-v", "-short", "-count=1":
				continue
			case "-run":
				i++
				if i == len(rest) || strings.HasPrefix(rest[i], "-") {
					return nil, errors.New("missing go test selector")
				}
				continue
			}
			if strings.HasPrefix(rest[i], "-run=") {
				continue
			}
			if rest[i] != "." && (!strings.HasPrefix(rest[i], "./") || !testPath.MatchString(rest[i]) || slices.Contains(strings.Split(rest[i], "/"), "..")) {
				return nil, errors.New("expected local go test packages")
			}
		}
		return args, nil
	default:
		return nil, fmt.Errorf("unsupported %s test command", eco)
	}
	for _, file := range rest {
		if !testPath.MatchString(file) || strings.HasPrefix(file, "-") || path.IsAbs(file) || strings.Contains(file, "..") || eco == "ruby" && !strings.HasSuffix(file, ".rb") {
			return nil, errors.New("expected repository-relative test file selectors")
		}
	}
	return args, nil
}
