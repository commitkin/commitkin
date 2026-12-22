package main

import (
	"errors"
	"fmt"
	"path/filepath"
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
	framework, image, lock, probe, frozenProbe, testProbe string
	manifests                                             []string
	volume                                                string
	mounts                                                []string
	probeCommand                                          string
}

type migrationPin struct {
	version string
	hashes  []string
}

type migrationCommand func(script string, args ...string) ([]byte, error)

type npmMigration struct{}
type pythonMigration struct{}

func (s migrationScenario) adapter() migrationAdapter {
	switch s.Ecosystem {
	case "", "npm": // Earlier v1 runs predate the ecosystem field.
		return npmMigration{}
	case "python":
		return pythonMigration{}
	default:
		return nil
	}
}

func (s migrationScenario) tests() []string {
	if s.Ecosystem == "python" {
		return s.Pytest
	}
	return s.Vitest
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
	tests := []string{}
	for path := range source {
		if adapter.discover(filepath.Base(path)) {
			tests = append(tests, path)
		}
	}
	slices.Sort(tests)
	if s.Ecosystem == "python" {
		s.Pytest = tests
	} else {
		s.Vitest = tests
	}
	return nil
}

func (s migrationScenario) checkTarget() error {
	adapter := s.adapter()
	if adapter == nil {
		return errors.New("supported migration ecosystems are npm and python")
	}
	if !adapter.validTarget(s) {
		return fmt.Errorf("provide a package and exact version with compatible %s scenario options", adapter.config().framework)
	}
	return nil
}

func (s migrationScenario) instructions() string {
	return "Copy " + strings.Join(s.adapter().config().manifests, " and ") + " from .commitkin-target/ into the application root exactly."
}
