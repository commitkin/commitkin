package main

import (
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/mod/semver"
)

//go:embed assets/migration_rust.py
var rustMigrationScript []byte

const cratesRegistry = "registry+https://github.com/rust-lang/crates.io-index"
const rustProbe = "tests/commitkin_probe.rs"

func (rustMigration) config() migrationConfig {
	return migrationConfig{
		framework: "cargo", image: "rust:1.100.1-bookworm", lock: "Cargo.lock",
		verifyCommand: func(app consumer) bool {
			return app.Framework == "" && len(app.Command) >= 2 && app.Command[0] == "cargo" && app.Command[1] == "test"
		},
		manifests: []string{"Cargo.toml", "Cargo.lock"}, volume: "/opt/commitkin",
		probe: "workflow.rs", frozenProbe: "probe.rs", testProbe: rustProbe,
		mounts:       []string{"--tmpfs", "/build:rw,nosuid,nodev,exec,size=2g", "-e", "TMPDIR=/build", "-e", "RUSTUP_AUTO_INSTALL=0"},
		probeCommand: "python3 -B /opt/commitkin/migration_rust.py probe " + rustProbe,
	}
}

var rustIntegrationTest = regexp.MustCompile(`^tests/[A-Za-z_][A-Za-z0-9_-]*\.rs$`)
var rustCrateName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
var crateChecksum = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (a rustMigration) validTarget(s migrationScenario) bool {
	v := "v" + s.To
	if s.Typecheck || s.Prisma || len(s.Companions) > 0 || !rustCrateName.MatchString(s.Package) || !semver.IsValid(v) || semver.Canonical(v)+semver.Build(v) != v {
		return false
	}
	seen := map[string]bool{}
	for _, p := range s.Cargo {
		if !a.discover(p) || seen[p] {
			return false
		}
		seen[p] = true
	}
	return true
}

func (rustMigration) discover(path string) bool {
	return rustIntegrationTest.MatchString(path) && path != rustProbe
}

func (rustMigration) protected(path string) bool {
	switch filepath.Base(path) {
	case "Cargo.toml", "Cargo.lock", "rust-toolchain", "rust-toolchain.toml", "build.rs":
		return true
	}
	return strings.HasPrefix(path, "tests/") || strings.HasPrefix(path, ".cargo/") || strings.HasPrefix(path, "target/")
}

type cargoPackage struct {
	Name, Version, Source, Checksum string
}

type cargoInputs struct {
	manifest map[string]any
	target   cargoPackage
	packages map[string]cargoPackage
}

func cargoInputsFor(t tree, name string) (cargoInputs, error) {
	data := cargoInputs{packages: map[string]cargoPackage{}}
	for path := range t {
		if strings.HasPrefix(path, ".cargo/") || strings.HasPrefix(path, "target/") || strings.HasSuffix(path, "/Cargo.toml") || path == "rust-toolchain" || path == "rust-toolchain.toml" {
			return data, fmt.Errorf("unsupported Cargo checkout path %s", path)
		}
	}
	var lock struct {
		Version int
		Package []cargoPackage
	}
	if toml.Unmarshal(t["Cargo.toml"].data, &data.manifest) != nil || toml.Unmarshal(t["Cargo.lock"].data, &lock) != nil || lock.Version < 3 || lock.Version > 4 {
		return data, errors.New("expected a root Cargo.toml and v3 or v4 Cargo.lock")
	}
	m := data.manifest
	pkg, _ := m["package"].(map[string]any)
	if pkg["name"] == nil || pkg["workspace"] != nil || pkg["autotests"] == false || m["workspace"] != nil || m["patch"] != nil || m["replace"] != nil || m["test"] != nil {
		return data, errors.New("use a standalone Cargo package with automatic integration test discovery and no overrides")
	}
	deps, _ := m["dependencies"].(map[string]any)
	if deps[name] == nil {
		return data, fmt.Errorf("expected a direct dependency on %s", name)
	}
	if err := registryDependencies(m); err != nil {
		return data, err
	}
	platforms, _ := m["target"].(map[string]any)
	for _, platform := range platforms {
		table, _ := platform.(map[string]any)
		if err := registryDependencies(table); err != nil {
			return data, err
		}
	}
	root := false
	for _, p := range lock.Package {
		if p.Source == "" && !root && p.Name == pkg["name"] && p.Version == pkg["version"] {
			root = true
			continue
		}
		if p.Source != cratesRegistry || !crateChecksum.MatchString(p.Checksum) || !rustCrateName.MatchString(p.Name) || !semver.IsValid("v"+p.Version) {
			return data, fmt.Errorf("expected checksummed crates.io sources for %s", p.Name)
		}
		if p.Name == name {
			if data.target.Name != "" {
				return data, fmt.Errorf("multiple locked versions of %s", name)
			}
			data.target = p
		} else {
			data.packages[p.Name+"@"+p.Version] = p
		}
	}
	if !root || data.target.Name == "" {
		return data, errors.New("missing root package or target crate in Cargo.lock")
	}
	return data, nil
}

func registryDependencies(m map[string]any) error {
	for _, section := range []string{"dependencies", "dev-dependencies", "build-dependencies", "dev_dependencies", "build_dependencies"} {
		deps, _ := m[section].(map[string]any)
		for name, value := range deps {
			switch spec := value.(type) {
			case string:
				continue
			case map[string]any:
				if spec["version"] != nil && spec["git"] == nil && spec["path"] == nil && spec["registry"] == nil && spec["registry-index"] == nil && spec["package"] == nil && spec["workspace"] == nil {
					continue
				}
			}
			return fmt.Errorf("use a versioned crates.io dependency without aliases for %s", name)
		}
	}
	return nil
}

func (rustMigration) pin(t tree, name string) (migrationPin, error) {
	data, err := cargoInputsFor(t, name)
	if err != nil {
		return migrationPin{}, err
	}
	return migrationPin{data.target.Version, []string{data.target.Checksum}}, nil
}

func (rustMigration) transition(s migrationScenario, base, target tree) ([]string, error) {
	before, err := cargoInputsFor(base, s.Package)
	if err != nil {
		return nil, err
	}
	after, err := cargoInputsFor(target, s.Package)
	if err != nil {
		return nil, err
	}
	if before.target.Version == s.To || after.target.Version != s.To {
		return nil, fmt.Errorf("expected an upgrade to %s@%s", s.Package, s.To)
	}
	for _, m := range []map[string]any{before.manifest, after.manifest} {
		deps := m["dependencies"].(map[string]any)
		options, _ := deps[s.Package].(map[string]any)
		delete(options, "version")
		if len(options) == 0 {
			delete(deps, s.Package)
		}
	}
	if !reflect.DeepEqual(before.manifest, after.manifest) || !maps.Equal(before.packages, after.packages) {
		return nil, errors.New("only the target version may change, preserve Cargo options and unrelated locked crates")
	}
	return []string{fmt.Sprintf("%s: %s → %s", s.Package, before.target.Version, s.To)}, nil
}

func (rustMigration) setup(s migrationScenario, t tree, _ migrationPin) (tree, []string) {
	files := tree{"Cargo.toml": t["Cargo.toml"], "Cargo.lock": t["Cargo.lock"], "src/lib.rs": {}, "cargo_suite.py": regularFile(RustSuite), "migration_rust.py": regularFile(rustMigrationScript)}
	return files, []string{`python3 -B migration_rust.py install "$1"
cp cargo_suite.py migration_rust.py /opt/commitkin/`, "prepare", s.Package}
}

func (rustMigration) suite(s migrationScenario, run migrationCommand, m *measurement) error {
	data, err := run(`python3 -B /opt/commitkin/migration_rust.py suite "$@"`, s.Cargo...)
	if err != nil {
		return err
	}
	if err := m.recordTests("cargo test", data); err != nil {
		return err
	}
	if len(m.Failures) == 0 {
		for _, path := range s.Cargo {
			id := strings.ReplaceAll(strings.TrimSuffix(filepath.Base(path), ".rs"), "-", "_") + "::"
			if !slices.ContainsFunc(m.Passed, func(test string) bool { return strings.HasPrefix(test, id) }) {
				return fmt.Errorf("no passing tests recorded for %s", path)
			}
		}
	}
	return nil
}
