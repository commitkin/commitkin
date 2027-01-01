package main

import (
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

//go:embed assets/migration.rb
var rubyMigrationScript []byte

const rubyEnvironment = `export BUNDLE_PATH=/opt/commitkin/gems BUNDLE_FROZEN=true BUNDLE_VERSION=system BUNDLE_IGNORE_CONFIG=true
`

func (rubyMigration) config() migrationConfig {
	return migrationConfig{
		framework: "minitest", image: "ruby:4.0.10-bookworm", lock: "Gemfile.lock",
		verifyCommand: func(app consumer) bool {
			return slices.Equal(app.Command, []string{"bundle", "exec", "rake", "test"})
		},
		manifests: []string{"Gemfile", "Gemfile.lock"}, volume: "/opt/commitkin",
		probe: "workflow.rb", frozenProbe: "probe.rb", testProbe: "commitkin_probe.rb",
		probeCommand: rubyEnvironment + `bundle exec ruby -Ilib /opt/commitkin/migration.rb probe >&2
cat /tmp/verified.json`,
	}
}

const gemNamePattern = `[a-zA-Z0-9][a-zA-Z0-9_.-]*`
const gemVersionPattern = `[0-9]+(?:\.[0-9]+)+`

var gemName = regexp.MustCompile("^" + gemNamePattern + "$")
var gemRelease = regexp.MustCompile("^" + gemVersionPattern + "$")

func (a rubyMigration) validTarget(s migrationScenario) bool {
	if s.Prisma || s.Typecheck || len(s.Companions) != 0 || !gemName.MatchString(s.Package) || !gemRelease.MatchString(s.To) {
		return false
	}
	seen := map[string]bool{}
	for _, path := range s.Minitest {
		if !a.discover(path) || !safeMigrationSource(path) || seen[path] {
			return false
		}
		seen[path] = true
	}
	return true
}

func (rubyMigration) discover(path string) bool {
	return strings.HasPrefix(path, "test/") && strings.HasSuffix(path, "_test.rb")
}

func (rubyMigration) protected(path string) bool {
	switch filepath.Base(path) {
	case "Gemfile", "Gemfile.lock", "gems.rb", "gems.locked", "Rakefile", ".ruby-version", ".gemrc", ".rspec":
		return true
	}
	return strings.HasPrefix(path, ".bundle/") || strings.HasPrefix(path, "vendor/") || strings.HasSuffix(path, ".gemspec") || strings.HasSuffix(path, ".rake")
}

var gemDeclaration = regexp.MustCompile(`^gem +("[^"]+"|'[^']+'), *("[^"]+"|'[^']+')$`)
var gemPlatforms = regexp.MustCompile(`^PLATFORMS(\n  [a-zA-Z0-9_.-]+)+$`)
var gemBundler = regexp.MustCompile(`^BUNDLED WITH\n +` + gemVersionPattern + `$`)
var gemDependencyLine = regexp.MustCompile(`^      ` + gemNamePattern + `( \([~<>=!., a-zA-Z0-9-]+\))?$`)
var gemSpecLine = regexp.MustCompile(`^    (` + gemNamePattern + `) \((` + gemVersionPattern + `)\)$`)
var gemChecksumLine = regexp.MustCompile(`^  (` + gemNamePattern + `) \((` + gemVersionPattern + `)\) sha256=([0-9a-f]{64})$`)

type lockedGem struct {
	version, checksum, dependencies string
	direct                          bool
}

// A Gemfile is executable Ruby. Only literal registry pins are admitted to the
// networked installer. Bundler checks the resulting resolution in frozen mode.
func gemfilePins(t tree, name string) (map[string]string, error) {
	for p := range t {
		if strings.HasPrefix(p, ".bundle/") || strings.HasPrefix(p, "vendor/") || p == "gems.rb" || p == ".gemrc" {
			return nil, errors.New("use a checkout without local Bundler configuration, alternate manifests or vendored gems")
		}
	}
	source := false
	direct := map[string]string{}
	for line := range strings.Lines(string(t["Gemfile"].data)) {
		line = strings.Trim(line, " \t\r\n")
		if line == "" {
			continue
		}
		if !source && (line == `source "https://rubygems.org"` || line == "source 'https://rubygems.org'") {
			source = true
			continue
		}
		match := gemDeclaration.FindStringSubmatch(line)
		if match == nil {
			return nil, errors.New("use only a literal rubygems.org source and exact gem pins in Gemfile")
		}
		key, version := match[1][1:len(match[1])-1], match[2][1:len(match[2])-1]
		if !gemName.MatchString(key) || !gemRelease.MatchString(version) || direct[key] != "" {
			return nil, errors.New("use one exact numeric pin per gem in Gemfile")
		}
		direct[key] = version
	}
	if !source || direct[name] == "" || direct["minitest"] == "" {
		return nil, errors.New("pin the target gem and minitest directly in Gemfile")
	}
	return direct, nil
}

type rubyBundle struct {
	gems               map[string]lockedGem
	platforms, bundler string
}

func rubyInputs(t tree, name string) (*rubyBundle, error) {
	direct, err := gemfilePins(t, name)
	if err != nil {
		return nil, err
	}
	sections := strings.Split(strings.TrimSpace(string(t["Gemfile.lock"].data)), "\n\n")
	if len(sections) != 5 || !strings.HasPrefix(sections[0], "GEM\n  remote: https://rubygems.org/\n  specs:\n") ||
		!gemPlatforms.MatchString(sections[1]) || !strings.Contains(sections[1]+"\n", "\n  ruby\n") ||
		!strings.HasPrefix(sections[2], "DEPENDENCIES\n") || !strings.HasPrefix(sections[3], "CHECKSUMS\n") ||
		!gemBundler.MatchString(sections[4]) {
		return nil, errors.New("use a root Gemfile.lock with the ruby platform and rubygems.org checksums (bundle lock --add-checksums)")
	}
	gems := map[string]lockedGem{}
	var last string
	for _, line := range strings.Split(sections[0], "\n")[3:] {
		if last != "" && gemDependencyLine.MatchString(line) {
			gem := gems[last]
			gem.dependencies += line + "\n"
			gems[last] = gem
			continue
		}
		match := gemSpecLine.FindStringSubmatch(line)
		if match == nil || gems[match[1]].version != "" {
			return nil, errors.New("expected one registry version per gem in Gemfile.lock")
		}
		last = match[1]
		gems[last] = lockedGem{version: match[2]}
	}
	var requirements []string
	for key, version := range direct {
		gem := gems[key]
		if version != gem.version {
			return nil, fmt.Errorf("Gemfile and Gemfile.lock disagree on %s", key)
		}
		gem.direct = true
		gems[key] = gem
		requirements = append(requirements, "  "+key+" (= "+version+")")
	}
	slices.Sort(requirements)
	if sections[2] != "DEPENDENCIES\n"+strings.Join(requirements, "\n") {
		return nil, errors.New("expected Gemfile.lock to match the direct dependencies")
	}
	for _, line := range strings.Split(sections[3], "\n")[1:] {
		match := gemChecksumLine.FindStringSubmatch(line)
		if match == nil || gems[match[1]].version != match[2] || gems[match[1]].checksum != "" {
			return nil, errors.New("expected one SHA-256 per locked gem")
		}
		gem := gems[match[1]]
		gem.checksum = match[3]
		gems[match[1]] = gem
	}
	for key, gem := range gems {
		if gem.checksum == "" {
			return nil, fmt.Errorf("missing checksum for %s", key)
		}
	}
	return &rubyBundle{gems, sections[1], sections[4]}, nil
}

func (rubyMigration) pin(t tree, name string) (migrationPin, error) {
	bundle, err := rubyInputs(t, name)
	if err != nil {
		return migrationPin{}, err
	}
	gem := bundle.gems[name]
	return migrationPin{gem.version, []string{gem.checksum}}, nil
}

func (rubyMigration) transition(s migrationScenario, base, target tree) ([]string, error) {
	before, err := rubyInputs(base, s.Package)
	if err != nil {
		return nil, err
	}
	after, err := rubyInputs(target, s.Package)
	if err != nil {
		return nil, err
	}
	from := before.gems[s.Package].version
	if from == s.To || after.gems[s.Package].version != s.To {
		return nil, fmt.Errorf("expected an upgrade to %s %s", s.Package, s.To)
	}
	delete(before.gems, s.Package)
	delete(after.gems, s.Package)
	if before.platforms != after.platforms || before.bundler != after.bundler || !maps.Equal(before.gems, after.gems) {
		return nil, errors.New("unapproved Bundler, platform or dependency changes")
	}
	return []string{fmt.Sprintf("%s: %s → %s", s.Package, from, s.To)}, nil
}

func (rubyMigration) setup(s migrationScenario, t tree, _ migrationPin) (tree, []string) {
	files := tree{"Gemfile": t["Gemfile"], "Gemfile.lock": t["Gemfile.lock"], "suite.rb": regularFile(RubySuite), "migration.rb": regularFile(rubyMigrationScript)}
	return files, []string{rubyEnvironment + `bundle install >&2
cp suite.rb migration.rb /opt/commitkin/
bundle exec ruby migration.rb install "$1"`, "prepare", s.Package}
}

func (rubyMigration) suite(s migrationScenario, run migrationCommand, m *measurement) error {
	data, err := run(rubyEnvironment+`status=0
bundle exec ruby -Ilib -Itest /opt/commitkin/migration.rb suite "$@" >&2 || status=$?
test "$status" -le 1
cat /tmp/tests-"$status".json`, s.Minitest...)
	if err != nil {
		return err
	}
	return m.recordTests("Minitest", data)
}
