package main

import (
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/mod/modfile"
)

// goSuiteVersion is the go directive the Go adapter's module declares. The adapter is built with
// the app's own toolchain, so it asks only for what golang.org/x/mod requires, not the runner's Go.
const goSuiteVersion = "1.26.0"

// ecosystem describes how the runner builds and tests one package manager's packages.
type ecosystem struct {
	manifest    string   // filepath.Match pattern for the manifest's base name
	lockfiles   []string // base names the consumer's lockfile may have
	frameworks  []string // test frameworks the suite understands; empty when it takes none
	interpreter string
	mount       string   // where the suite is mounted in the container
	script      string   // what the interpreter runs
	artifact    string   // the built package's file name
	env         []string // extra test environment
	errorMarker string   // prefixes a suite's structured setup error when it exits with code 2
	install     func(work string) (string, error)
	result      func(log string, code int, digest string) (attempt, error)
}

var ecosystems = map[string]ecosystem{
	"rubygems": {manifest: "*.gemspec", lockfiles: []string{"Gemfile.lock"}, interpreter: "ruby", mount: "/suite.rb", script: "/suite.rb",
		artifact: "change.gem", env: []string{"RAILS_ENV=test"}, install: writeSuite("suite.rb", RubySuite), result: testResult},
	"npm": {manifest: "package.json", lockfiles: []string{"package-lock.json"}, frameworks: []string{"node", "jest", "vitest"},
		interpreter: "node", mount: "/suite.mjs", script: "/suite.mjs", artifact: "change.tgz", env: []string{"CI=true"},
		install: writeSuite("suite.mjs", NpmSuite), result: structuredResult},
	"python": {manifest: "pyproject.toml", lockfiles: []string{"uv.lock", "requirements.txt"}, frameworks: []string{"pytest", "unittest"},
		interpreter: "python", mount: "/suite.py", script: "/suite.py", artifact: "change.whl", env: []string{"CI=true"},
		install: writeSuite("suite.py", PythonSuite), result: structuredResult},
	"go": {manifest: "go.mod", lockfiles: []string{"go.mod"}, interpreter: "sh", mount: "/suite", script: "/suite/run.sh",
		artifact: "change.zip", env: []string{"CI=true"}, install: installGoSuite, result: structuredResult},
	"rust": {manifest: "Cargo.toml", lockfiles: []string{"Cargo.lock"}, interpreter: "python3", mount: "/cargo_suite.py",
		script: "/cargo_suite.py", artifact: "change.crate", env: []string{"CI=true"}, errorMarker: "COMMITKIN_CARGO_ERROR ",
		install: writeSuite("cargo_suite.py", RustSuite), result: structuredResult},
	"php": {manifest: "composer.json", lockfiles: []string{"composer.lock"}, interpreter: "php", mount: "/composer_suite.php",
		script: "/composer_suite.php", artifact: "change.zip", env: []string{"CI=true"}, errorMarker: "COMMITKIN_PHP_ERROR ",
		install: writeSuite("composer_suite.php", ComposerSuite), result: structuredResult},
}

// The container reads its bind mount with a different UID and no DAC override.
func (e ecosystem) installSuite(work string) (string, error) {
	path, err := e.install(work)
	if err != nil {
		return "", err
	}
	return path, makeContainerReadable(path)
}

func makeContainerReadable(dir string) error {
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.Chmod(path, 0755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&0111 != 0 {
			return os.Chmod(path, 0555)
		}
		return os.Chmod(path, 0444)
	})
}

func writeSuite(name string, data []byte) func(work string) (string, error) {
	return func(work string) (string, error) {
		path := filepath.Join(work, name)
		return path, os.WriteFile(path, data, 0644)
	}
}

// installGoSuite copies the Go adapter module, which runs as a directory rather than one script.
func installGoSuite(work string) (string, error) {
	dir := filepath.Join(work, "gosuite")
	files, err := fs.Sub(goSuite, "assets/gosuite")
	if err != nil {
		return "", err
	}
	if err := os.CopyFS(dir, files); err != nil {
		return "", err
	}
	sum, err := goSuite.ReadFile("go.sum")
	if err != nil {
		return "", err
	}
	data, err := goSuite.ReadFile("go.mod")
	if err != nil {
		return "", err
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return "", err
	}
	if err := mod.AddGoStmt(goSuiteVersion); err != nil {
		return "", err
	}
	mod.DropToolchainStmt()
	if data, err = mod.Format(); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), data, 0600); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0600)
}
