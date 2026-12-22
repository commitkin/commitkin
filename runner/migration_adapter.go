package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// An adapter owns the reviewed dependency inputs and test protocol. Isolation,
// control runs, protected edits, evidence and replay are common to all migrations.
type migrationAdapter interface {
	config() migrationConfig
	validTarget(migrationScenario) bool
	discover(string) bool
	pin(tree, string) (migrationPin, error)
	transition(migrationScenario, tree, tree) ([]string, error)
	protected(string) bool
	setup(migrationScenario, tree, migrationPin) (tree, []string)
	suite(migrationScenario, migrationCommand, *measurement) error
}

type migrationConfig struct {
	installSuite                                          func(string) (string, error)
	testPackage                                           func(string) string
	prepareSource                                         string
	verifyCommand                                         func(consumer) bool
	framework, image, lock, probe, frozenProbe, testProbe string
	manifests                                             []string
	conflictingLock                                       string
	volume                                                string
	mounts                                                []string
	probeCommand                                          string
}

type migrationPin struct {
	version string
	hashes  []string
}

type migrationCommand func(script string, args ...string) ([]byte, error)

func (c migrationConfig) accepts(app consumer) bool {
	if c.lock != app.Lockfile {
		return false
	}
	if c.verifyCommand != nil {
		return c.verifyCommand(app)
	}
	return app.Framework == c.framework
}

type npmMigration struct{}
type pythonMigration struct{}
type phpMigration struct{}
type goMigration struct{}
type rustMigration struct{}
type rubyMigration struct{}

func (s migrationScenario) adapter() migrationAdapter {
	switch s.Ecosystem {
	case "", "npm": // Earlier v1 runs predate the ecosystem field.
		return npmMigration{}
	case "python":
		return pythonMigration{}
	case "php":
		return phpMigration{}
	case "go":
		return goMigration{}
	case "rust":
		return rustMigration{}
	case "rubygems":
		return rubyMigration{}
	default:
		return nil
	}
}

func (s *migrationScenario) testFields() map[string]*[]string {
	return map[string]*[]string{"vitest": &s.Vitest, "pytest": &s.Pytest, "phpunit": &s.PHPUnit, "go_test": &s.GoTest, "cargo": &s.Cargo, "minitest": &s.Minitest}
}

func (s migrationScenario) tests() []string {
	return *s.testFields()[s.adapter().config().framework]
}

func (s migrationScenario) transition(base, target tree) ([]string, error) {
	adapter := s.adapter()
	if adapter == nil {
		return nil, errors.New("unsupported migration ecosystem")
	}
	return adapter.transition(s, base, target)
}

func (s *migrationScenario) configure(source tree) error {
	adapter := s.adapter()
	config := adapter.config()
	if _, err := adapter.pin(source, s.Package); err != nil {
		return err
	}
	s.Image, s.Probe = config.image, config.probe
	*s.testFields()[config.framework] = s.discoveredTests(source)
	return nil
}

func (s migrationScenario) discoveredTests(source tree) []string {
	adapter := s.adapter()
	pkg := adapter.config().testPackage
	tests := []string{}
	for path := range source {
		if !adapter.discover(path) {
			continue
		}
		if pkg != nil {
			path = pkg(path)
			if path == "" {
				continue
			}
		}
		tests = append(tests, path)
	}
	slices.Sort(tests)
	return slices.Compact(tests)
}

func (s migrationScenario) checkTarget() error {
	adapter := s.adapter()
	if adapter == nil {
		return errors.New("supported migration ecosystems are npm, python, php, go, rust and rubygems")
	}
	framework := adapter.config().framework
	for name, paths := range s.testFields() {
		if name != framework && *paths != nil {
			return fmt.Errorf("select only %s tests for this ecosystem", framework)
		}
	}
	if !adapter.validTarget(s) {
		return fmt.Errorf("provide a package and exact version with compatible %s scenario options", framework)
	}
	return nil
}

func (s migrationScenario) instructions() string {
	return "Copy " + strings.Join(s.adapter().config().manifests, " and ") + " from .commitkin-target/ into the application root exactly."
}
