package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

const goEnvironment = `export GOENV=off GOTOOLCHAIN=local GOWORK=off GOFLAGS= GOMODCACHE=/opt/commitkin/modules GOCACHE=/tmp/build
`

func (goMigration) config() migrationConfig {
	return migrationConfig{
		framework: "go_test", testPackage: goTestPackage, lock: "go.mod", image: "golang:1.27.5-bookworm",
		verifyCommand: func(app consumer) bool {
			return app.Framework == "" && len(app.Command) >= 2 && app.Command[0] == "go" && app.Command[1] == "test"
		},
		manifests: []string{"go.mod", "go.sum"}, volume: "/opt/commitkin", installSuite: installGoSuite,
		probe: "workflow_test.go", frozenProbe: "probe.go", testProbe: "commitkin_probe_test.go",
		// Go executes the newly compiled test binary. Keep /tmp non-executable.
		mounts: []string{"--tmpfs", "/go-tmp:rw,nosuid,nodev,exec,size=512m", "-e", "GOTMPDIR=/go-tmp", "-e", "GOPROXY=off", "-e", "GOSUMDB=off"},
		probeCommand: goEnvironment + `/opt/commitkin/suite migration-probe
cat /tmp/observations.json`,
	}
}

func (goMigration) validTarget(s migrationScenario) bool {
	if s.Prisma || s.Typecheck || len(s.Companions) != 0 || module.Check(s.Package, s.To) != nil || module.CanonicalVersion(s.To) != s.To {
		return false
	}
	for _, p := range s.GoTest {
		if p != "." && (!strings.HasPrefix(p, "./") || strings.Contains(p, "...") || "./"+filepath.Clean(p) != p || !filepath.IsLocal(p)) {
			return false
		}
	}
	return true
}

func (goMigration) discover(path string) bool {
	name := filepath.Base(path)
	return !strings.HasPrefix(name, "_") && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, "_test.go")
}

func goTestPackage(path string) string {
	dir := filepath.Dir(path)
	if dir == "." {
		return dir
	}
	for part := range strings.SplitSeq(dir, "/") {
		if part == "testdata" || strings.HasPrefix(part, "_") || strings.HasPrefix(part, ".") {
			return ""
		}
	}
	return "./" + dir
}

func (goMigration) protected(path string) bool {
	switch filepath.Base(path) {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return true
	}
	return strings.HasSuffix(path, "_test.go") || strings.HasPrefix(path, "vendor/") || strings.Contains("/"+path+"/", "/testdata/")
}

func goInputs(t tree, name string) (*modfile.File, migrationPin, error) {
	var pin migrationPin
	for path := range t {
		if path == "go.work" || strings.HasPrefix(path, "vendor/") || strings.HasSuffix(path, "/go.mod") {
			return nil, pin, errors.New("choose a standalone Go module without a workspace, nested modules or vendoring")
		}
	}
	f, err := modfile.Parse("go.mod", t["go.mod"].data, nil)
	if err != nil {
		return nil, pin, err
	}
	if f.Module == nil || f.Module.Mod.Path == name || len(f.Replace) > 0 || len(f.Exclude) > 0 {
		return nil, pin, errors.New("expected a root go.mod without replacements or exclusions")
	}
	for _, r := range f.Require {
		if r.Mod.Path == name {
			if r.Indirect || pin.version != "" || module.Check(name, r.Mod.Version) != nil {
				return nil, pin, errors.New("expected one direct Go module requirement")
			}
			pin.version = r.Mod.Version
		}
	}
	if pin.version == "" {
		return nil, pin, fmt.Errorf("missing direct requirement for %s", name)
	}
	sums := map[string]string{}
	for line := range strings.Lines(string(t["go.sum"].data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			return nil, pin, errors.New("invalid go.sum entry")
		}
		if fields[0] != name || (fields[1] != pin.version && fields[1] != pin.version+"/go.mod") {
			continue
		}
		hash, ok := strings.CutPrefix(fields[2], "h1:")
		decoded, err := base64.StdEncoding.DecodeString(hash)
		if !ok || err != nil || len(decoded) != 32 || sums[fields[1]] != "" {
			return nil, pin, errors.New("invalid or duplicate target checksum")
		}
		sums[fields[1]] = fields[2]
	}
	if len(sums) != 2 {
		return nil, pin, fmt.Errorf("commit both module and go.mod checksums for %s@%s", name, pin.version)
	}
	pin.hashes = []string{sums[pin.version]}
	return f, pin, nil
}

func (goMigration) pin(t tree, name string) (migrationPin, error) {
	_, p, err := goInputs(t, name)
	return p, err
}

func (goMigration) transition(s migrationScenario, base, target tree) ([]string, error) {
	before, a, err := goInputs(base, s.Package)
	if err != nil {
		return nil, err
	}
	after, b, err := goInputs(target, s.Package)
	if err != nil {
		return nil, err
	}
	if a.version == s.To || b.version != s.To {
		return nil, fmt.Errorf("expected an upgrade to %s@%s", s.Package, s.To)
	}
	if err := before.AddRequire(s.Package, s.To); err != nil {
		return nil, err
	}
	want, err := before.Format()
	if err != nil {
		return nil, err
	}
	got, err := after.Format()
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(want, got) {
		return nil, errors.New("only the target requirement may change in go.mod")
	}
	return []string{fmt.Sprintf("%s: %s → %s", s.Package, a.version, b.version)}, nil
}

func (goMigration) setup(s migrationScenario, t tree, _ migrationPin) (tree, []string) {
	return tree{"go.mod": t["go.mod"], "go.sum": t["go.sum"]}, []string{goEnvironment + `export GOPROXY=https://proxy.golang.org
GOMODCACHE=/tmp/helper go -C gosuite build -mod=readonly -o /opt/commitkin/suite .
exec /opt/commitkin/suite migration-install "$1"`, "prepare", s.Package}
}

func (goMigration) suite(s migrationScenario, run migrationCommand, m *measurement) error {
	data, err := run(goEnvironment+`exec /opt/commitkin/suite migration-test "$@"`, append([]string{s.Package}, s.GoTest...)...)
	if err != nil {
		return err
	}
	return m.recordTests("go test", data)
}
