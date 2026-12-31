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
			var manifest struct {
				Project struct{ Name string }
			}
			if data, ok := files["pyproject.toml"]; ok && toml.Unmarshal(data.data, &manifest) == nil && pythonPackage.MatchString(manifest.Project.Name) {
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
