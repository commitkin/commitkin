package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const skillsUsage = "commitkin skills install <codex|claude|cursor> [--force]"

func skills(args []string) int {
	install := len(args) > 0 && args[0] == "install"
	if install {
		args = args[1:]
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("Usage:", skillsUsage)
		fmt.Println("Install commitkin-check and commitkin-investigate in your personal skills directory.")
		fmt.Println("Use --force to replace existing SKILL.md files that differ.")
		return 0
	}

	force := len(args) == 2 && args[1] == "--force"
	var agent string
	if install && (len(args) == 1 || force) {
		agent = map[string]string{"codex": ".agents", "claude": ".claude", "cursor": ".cursor"}[args[0]]
	}
	if agent == "" {
		fmt.Fprintln(os.Stderr, "Usage:", skillsUsage)
		return 2
	}
	if err := installSkills(agent, force); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Println("Start a new agent session in your package checkout.")
	return 0
}

func installSkills(agent string, force bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(home) {
		return errors.New("HOME must be an absolute path")
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()

	dir := filepath.Join(agent, "skills")
	files := []struct {
		path    string
		data    []byte
		current bool
	}{
		{path: filepath.Join(dir, "commitkin-check", "SKILL.md"), data: checkSkill},
		{path: filepath.Join(dir, "commitkin-investigate", "SKILL.md"), data: investigateSkill},
	}

	// Check both destinations before changing either skill, even with --force.
	for i, file := range files {
		files[i].current, err = checkSkillFile(root, file.path, file.data, force)
		if err != nil {
			return err
		}
	}
	for _, file := range files {
		if file.current {
			fmt.Println("Already installed", filepath.Join(home, file.path))
			continue
		}
		if err := writeSkill(root, file.path, file.data, force); err != nil {
			return err
		}
		fmt.Println("Installed", filepath.Join(home, file.path))
	}
	return nil
}

func checkSkillFile(root *os.Root, path string, data []byte, force bool) (bool, error) {
	var dir string
	for _, part := range strings.Split(filepath.Dir(path), string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, fmt.Errorf("expected a directory without symlinks at %s", filepath.Join(root.Name(), dir))
		}
	}

	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("expected a regular file at %s", filepath.Join(root.Name(), path))
	}
	if info.Size() == int64(len(data)) {
		existing, err := root.ReadFile(path)
		if err != nil {
			return false, err
		}
		if bytes.Equal(existing, data) {
			return true, nil
		}
	}
	if !force {
		return false, fmt.Errorf("%s differs from the bundled skill. Review it and use --force to replace it", filepath.Join(root.Name(), path))
	}
	return false, nil
}

func writeSkill(root *os.Root, path string, data []byte, force bool) error {
	dir := filepath.Dir(path)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+randomName())
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if force {
		return root.Rename(tmp, path)
	}
	// A file created after preflight must not be overwritten.
	return root.Link(tmp, path)
}
