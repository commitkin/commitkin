package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

//go:embed assets/migration.php
var phpMigrationScript []byte

const composerManifest = "composer.json"
const composerLock = "composer.lock"
const composerImage = "composer:2.11.4@sha256:d301f89c4b4af25be5c735b80cac42e3caaa06c638006b10fa81ab39c4d92646"

func (phpMigration) config() migrationConfig {
	return migrationConfig{
		framework: "phpunit", verifyCommand: phpunitConsumer, image: composerImage, lock: composerLock,
		manifests: []string{composerManifest, composerLock}, volume: "/work/vendor",
		prepareSource: "composer --no-plugins --no-scripts --no-interaction dump-autoload --dev",
		probe:         "WorkflowTest.php", frozenProbe: "probe.php", testProbe: "CommitkinProbeTest.php",
		probeCommand: "php vendor/.commitkin/migration.php probe CommitkinProbeTest.php >&2\ncat /tmp/observations.json",
	}
}

// PHP discovery records PHPUnit in the verified command, without a framework field.
func phpunitConsumer(app consumer) bool {
	args := app.Command
	if len(args) > 0 && args[0] == "php" {
		args = args[1:]
	}
	return (app.Framework == "" || app.Framework == "phpunit") && len(args) > 0 && strings.TrimPrefix(args[0], "./") == "vendor/bin/phpunit"
}

var composerName = regexp.MustCompile(`^[a-z0-9]+(?:[_.-][a-z0-9]+)*/[a-z0-9]+(?:(?:[_.]|-{1,2})[a-z0-9]+)*$`)
var composerRelease = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)
var composerArchive = regexp.MustCompile(`^https://api\.github\.com/repos/([\w.-]+/[\w.-]+)/zipball/([0-9a-f]{40})$`)

func (phpMigration) validTarget(s migrationScenario) bool {
	if s.Prisma || s.Typecheck || !composerName.MatchString(s.Package) || !composerRelease.MatchString(s.To) {
		return false
	}
	for _, name := range s.Companions {
		if !composerName.MatchString(name) {
			return false
		}
	}
	for _, p := range s.PHPUnit {
		if !strings.HasSuffix(p, ".php") || strings.HasPrefix(p, "vendor/") {
			return false
		}
	}
	return true
}

func (phpMigration) discover(name string) bool { return strings.HasSuffix(name, "Test.php") }

func (a phpMigration) protected(path string) bool {
	name := filepath.Base(path)
	switch strings.ToLower(name) {
	case "phpunit.xml", "phpunit.xml.dist", "phpunit.dist.xml", "bootstrap.php", "composer.json", "composer.lock", ".user.ini", "php.ini":
		return true
	}
	return a.discover(name) || strings.HasPrefix(strings.ToLower(path), "vendor/")
}

type composerPackage struct {
	Name, Version, Type string
	Dist, Source        struct{ Type, URL, Reference, Shasum string }
	Provide, Replace    map[string]string
	Require, Conflict   map[string]string
	Autoload            map[string]any
	Bin                 []string
}

type composerInputs struct {
	manifest map[string]any
	packages map[string]composerPackage
}

func composerInputsFor(t tree, name string) (composerInputs, error) {
	data := composerInputs{packages: map[string]composerPackage{}}
	var lock struct {
		Packages []composerPackage
		Dev      []composerPackage `json:"packages-dev"`
		Aliases  []json.RawMessage
	}
	if json.Unmarshal(t[composerManifest].data, &data.manifest) != nil || json.Unmarshal(t[composerLock].data, &lock) != nil || len(lock.Aliases) > 0 {
		return data, errors.New("expected a root composer.json and composer.lock without aliases")
	}
	root := data.manifest
	config, _ := root["config"].(map[string]any)
	if root["repositories"] != nil || config["vendor-dir"] != nil || config["bin-dir"] != nil || config["optimize-autoloader"] == true || config["classmap-authoritative"] == true {
		return data, errors.New("use the default Composer registry, vendor paths and unoptimized autoloader")
	}
	for _, key := range []string{"provide", "replace"} {
		entries, _ := root[key].(map[string]any)
		if entries[name] != nil {
			return data, errors.New("root package substitutes the target")
		}
	}
	required, _ := root["require"].(map[string]any)
	dev, _ := root["require-dev"].(map[string]any)
	if required[name] == nil && dev[name] == nil {
		return data, errors.New("expected a direct Composer dependency")
	}
	for path := range t {
		if strings.HasPrefix(strings.ToLower(path), "vendor/") {
			return data, errors.New("use a PHP checkout without committed vendor files")
		}
	}
	for _, pkg := range append(lock.Packages, lock.Dev...) {
		archive := composerArchive.FindStringSubmatch(pkg.Dist.URL)
		if !composerName.MatchString(pkg.Name) || pkg.Type != "library" || !composerRelease.MatchString(strings.TrimPrefix(pkg.Version, "v")) ||
			pkg.Dist.Type != "zip" || archive == nil || archive[2] != pkg.Dist.Reference ||
			pkg.Source.Type != "git" || pkg.Source.Reference != pkg.Dist.Reference || !strings.EqualFold(pkg.Source.URL, "https://github.com/"+archive[1]+".git") {
			return data, fmt.Errorf("expected a pinned GitHub registry ZIP for Composer library %s", pkg.Name)
		}
		_, provides := pkg.Provide[name]
		_, replaces := pkg.Replace[name]
		if _, ok := data.packages[pkg.Name]; ok || provides || replaces {
			return data, fmt.Errorf("duplicate or substituted Composer dependency %s", pkg.Name)
		}
		data.packages[pkg.Name] = pkg
	}
	if data.packages[name].Name == "" || data.packages["phpunit/phpunit"].Name == "" {
		return data, errors.New("lock the target and phpunit/phpunit in composer.lock")
	}
	return data, nil
}

func (phpMigration) pin(t tree, name string) (migrationPin, error) {
	data, err := composerInputsFor(t, name)
	if err != nil {
		return migrationPin{}, err
	}
	target := data.packages[name]
	return migrationPin{strings.TrimPrefix(target.Version, "v"), []string{target.Dist.Reference}}, nil
}

func (phpMigration) transition(s migrationScenario, base, target tree) ([]string, error) {
	before, err := composerInputsFor(base, s.Package)
	if err != nil {
		return nil, err
	}
	after, err := composerInputsFor(target, s.Package)
	if err != nil {
		return nil, err
	}
	if strings.TrimPrefix(before.packages[s.Package].Version, "v") == s.To || strings.TrimPrefix(after.packages[s.Package].Version, "v") != s.To {
		return nil, fmt.Errorf("expected an upgrade to %s %s", s.Package, s.To)
	}
	approved := append([]string{s.Package}, s.Companions...)
	for _, manifest := range []map[string]any{before.manifest, after.manifest} {
		for _, section := range []string{"require", "require-dev"} {
			requirements, _ := manifest[section].(map[string]any)
			for _, key := range approved {
				delete(requirements, key)
			}
		}
	}
	if !reflect.DeepEqual(before.manifest, after.manifest) {
		return nil, errors.New("unapproved Composer manifest changes")
	}
	all := maps.Clone(before.packages)
	maps.Copy(all, after.packages)
	var changes []string
	for _, key := range slices.Sorted(maps.Keys(all)) {
		a, b := before.packages[key], after.packages[key]
		if reflect.DeepEqual(a, b) {
			continue
		}
		if !slices.Contains(approved, key) {
			return nil, fmt.Errorf("unapproved Composer lock change for %s", key)
		}
		changes = append(changes, fmt.Sprintf("%s: %s → %s", key, a.Version, b.Version))
	}
	return changes, nil
}

func (phpMigration) setup(s migrationScenario, t tree, _ migrationPin) (tree, []string) {
	files := tree{composerManifest: t[composerManifest], composerLock: t[composerLock], "migration.php": regularFile(phpMigrationScript), "composer_suite.php": regularFile(ComposerSuite)}
	return files, []string{`php migration.php install "$@"
mkdir vendor/.commitkin
cp migration.php composer_suite.php vendor/.commitkin/`, "prepare", s.Package}
}

func (phpMigration) suite(s migrationScenario, run migrationCommand, m *measurement) error {
	data, err := run(`php vendor/.commitkin/migration.php suite "$@"`, s.PHPUnit...)
	if err != nil {
		return err
	}
	return m.recordTests("PHPUnit", data)
}
