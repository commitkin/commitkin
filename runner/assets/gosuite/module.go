// The Go suite runs inside the consumer's selected toolchain image.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
	"golang.org/x/mod/sumdb/dirhash"
	modzip "golang.org/x/mod/zip"
)

func command(args ...string) ([]byte, error) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

func hook(name string) error {
	if script := os.Getenv(name); script != "" {
		_, err := command("sh", "-ec", script)
		return err
	}
	return nil
}

func manifest() (*modfile.File, error) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		return nil, err
	}
	file, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return nil, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	if real != filepath.Join(dir, "go.mod") || !(dir == "/work" || strings.HasPrefix(dir, "/work/")) {
		return nil, errors.New("expected a regular module manifest inside the repository")
	}
	for ancestor := dir; ; ancestor = filepath.Dir(ancestor) {
		work, err := os.ReadFile(filepath.Join(ancestor, "go.work"))
		if err == nil {
			workspace, err := modfile.ParseWork("go.work", work, nil)
			if err != nil {
				return nil, err
			}
			for _, use := range workspace.Use {
				if filepath.Join(ancestor, use.Path) == dir {
					return nil, errors.New("choose a standalone Go module outside workspace membership")
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if ancestor == "/work" {
			break
		}
	}
	return file, nil
}

func prepare() error {
	if _, err := manifest(); err != nil {
		return err
	}
	return verifyDependencies()
}

func verifyDependencies() error {
	before, err := os.ReadFile("go.sum")
	if err != nil {
		return err
	}
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		return err
	}
	if _, err := command("go", "mod", "download", "all"); err != nil {
		return err
	}
	for name, original := range map[string][]byte{"go.sum": before, "go.mod": mod} {
		after, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if !bytes.Equal(original, after) {
			return fmt.Errorf("commit the complete %s before verification", name)
		}
	}
	_, err = command("go", "mod", "verify")
	return err
}

func zipVersion(path string) module.Version {
	_, major, _ := module.SplitPathVersion(path)
	version := "v0"
	if major != "" {
		version = strings.TrimSuffix(major[1:], "-unstable")
	}
	return module.Version{Path: path, Version: version + ".0.0"}
}

func build(target string) error {
	if err := recordRemovedPackages(target, "."); err != nil {
		return err
	}
	if err := hook("COMMITKIN_BUILD_SETUP"); err != nil {
		return err
	}
	file, err := manifest()
	if err != nil {
		return err
	}
	if file.Module == nil || file.Module.Mod.Path != target {
		return errors.New("producer module path differs from registration")
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if dir != "/work" {
		// The go command adds the repository-root LICENSE to a nested module's zip when the module has none.
		_, err := os.Lstat("LICENSE")
		if errors.Is(err, os.ErrNotExist) {
			license, err := os.ReadFile("/work/LICENSE")
			if err == nil {
				err = os.WriteFile("LICENSE", license, 0644)
			} else if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	out, err := os.Create("/output/change.zip")
	if err != nil {
		return err
	}
	err = modzip.CreateFromDir(out, zipVersion(target), dir)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

type selectedModule struct {
	Path, Version, Dir, Sum, GoModSum string
	Main                              bool
	Replace                           *selectedModule
}

func modules() ([]selectedModule, error) {
	data, err := command("go", "list", "-mod=readonly", "-m", "-json", "all")
	if err != nil {
		return nil, err
	}
	var result []selectedModule
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var m selectedModule
		if err := dec.Decode(&m); err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, nil
}

func fingerprint(graph []selectedModule, target, dest string) (string, string, error) {
	var selected string
	var entries []string
	for _, m := range graph {
		if m.Main {
			continue
		}
		if m.Path == target {
			if m.Replace == nil || m.Replace.Dir != dest {
				return "", "", errors.New("target replacement was not selected")
			}
			selected = m.Version
			continue
		}
		entry := []string{m.Path, m.Version}
		if m.Replace != nil {
			m = *m.Replace
		}
		if m.Version == "" {
			sum, err := dirhash.HashDir(m.Dir, "local", dirhash.Hash1)
			if err != nil {
				return "", "", err
			}
			entry = append(entry, m.Path, sum)
		} else {
			data, err := command("go", "mod", "download", "-json", m.Path+"@"+m.Version)
			if err != nil {
				return "", "", err
			}
			var downloaded selectedModule
			if err := json.Unmarshal(data, &downloaded); err != nil {
				return "", "", err
			}
			if downloaded.Sum == "" || downloaded.GoModSum == "" {
				return "", "", errors.New("missing module checksums")
			}
			entry = append(entry, m.Path, m.Version, downloaded.Sum, downloaded.GoModSum)
		}
		b, err := json.Marshal(entry)
		if err != nil {
			return "", "", err
		}
		entries = append(entries, string(b))
	}
	if selected == "" {
		return "", "", errors.New("target absent from module graph")
	}
	sort.Strings(entries)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(entries, "\n")))), selected, nil
}

const targetDir = "/tmp/commitkin-go-target"

func install(target string) (map[string]string, error) {
	file, err := manifest()
	if err != nil {
		return nil, err
	}
	if file.Go != nil && semver.Compare("v"+file.Go.Version, "v1.14") >= 0 {
		if info, err := os.Stat("vendor"); err == nil && info.IsDir() {
			return nil, errors.New("vendored modules are unsupported")
		}
	}
	for _, r := range file.Replace {
		if r.Old.Path == target {
			return nil, errors.New("consumer already replaces the target")
		}
	}
	if err := verifyDependencies(); err != nil {
		return nil, err
	}
	graph, err := modules()
	if err != nil {
		return nil, err
	}
	var original string
	for _, m := range graph {
		if m.Path == target && !m.Main {
			original = m.Version
		}
	}
	if original == "" {
		return nil, errors.New("consumer does not select the target")
	}
	const archive = "/inputs/change.zip"
	const dest = targetDir
	version := zipVersion(target)
	if err := modzip.Unzip(dest, version, archive); err != nil {
		return nil, err
	}
	if _, err := command("go", "mod", "edit", "-replace="+target+"="+dest); err != nil {
		return nil, err
	}
	if err := hook("COMMITKIN_SETUP"); err != nil {
		return nil, err
	}
	graph, err = modules()
	if err != nil {
		return nil, err
	}
	dependencies, selected, err := fingerprint(graph, target, dest)
	if err != nil {
		return nil, err
	}
	if selected != original {
		return nil, errors.New("selected target version changed")
	}
	if _, err := command("go", "mod", "verify"); err != nil {
		return nil, err
	}
	content, err := dirhash.HashDir(dest, version.String(), dirhash.Hash1)
	if err != nil {
		return nil, err
	}
	expected, err := dirhash.HashZip(archive, dirhash.Hash1)
	if err != nil {
		return nil, err
	}
	if content != expected {
		return nil, errors.New("installed module differs from the archive")
	}
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", h.Sum(nil))
	return map[string]string{"artifact": digest, "installed": digest, "dependencies": dependencies, "selected_version": selected}, nil
}
