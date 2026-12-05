package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// The Go adapter builds with the app's toolchain, so its module must not ask for more than its
// dependencies need.
func TestGoSuiteRequiresOnlyItsDependenciesGo(t *testing.T) {
	dir, err := installGoSuite(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "list", "-m", "-f", "{{.GoVersion}}", "golang.org/x/mod").Output()
	if err != nil {
		t.Fatal(err)
	}
	if needed := strings.TrimSpace(string(out)); semver.Compare("v"+mod.Go.Version, "v"+needed) != 0 {
		t.Fatalf("Go suite declares go %s; golang.org/x/mod needs go %s", mod.Go.Version, needed)
	}
	if mod.Toolchain != nil {
		t.Fatalf("Go suite pins toolchain %s", mod.Toolchain.Name)
	}
}
