package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillsInstall(t *testing.T) {
	t.Setenv("COMMITKIN_TOKEN", "")
	t.Setenv("PATH", "")
	sourceSkills, err := filepath.Abs("../.agents/skills")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	for agent, config := range map[string]string{"codex": ".agents", "claude": ".claude", "cursor": ".cursor"} {
		t.Run(agent, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir := filepath.Join(home, config, "skills")
			code, out, diag := cliOutput(t, "skills", "install", agent)
			if code != 0 || diag != "" || !strings.Contains(out, "new agent session") {
				t.Fatalf("install: %d %s %s", code, out, diag)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 2 {
				t.Fatalf("unexpected skills: %v %v", entries, err)
			}
			for _, name := range []string{"commitkin-check", "commitkin-investigate"} {
				path := filepath.Join(dir, name, "SKILL.md")
				want, err := os.ReadFile(filepath.Join(sourceSkills, name, "SKILL.md"))
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(got, want) || !strings.Contains(out, path) {
					t.Fatalf("%s: %v. Run mise exec -- go -C runner generate assets.go to refresh bundled skills", path, err)
				}
			}
			code, out, diag = cliOutput(t, "skills", "install", agent)
			if code != 0 || strings.Count(out, "Already installed") != 2 || diag != "" {
				t.Fatalf("repeat install: %d %s %s", code, out, diag)
			}
		})
	}
}

func TestSkillsConflict(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".agents", "skills")
	path := filepath.Join(dir, "commitkin-investigate", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	code, _, diag := cliOutput(t, "skills", "install", "codex")
	if code != 2 || !strings.Contains(diag, path) || !strings.Contains(diag, "--force") {
		t.Fatalf("conflict: %d %s", code, diag)
	}
	if _, err := os.Stat(filepath.Join(dir, "commitkin-check")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("installed first skill despite conflict")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "custom" {
		t.Fatal("changed custom skill")
	}
	code, _, diag = cliOutput(t, "skills", "install", "codex", "--force")
	if code != 0 {
		t.Fatal(diag)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, investigateSkill) {
		t.Fatal("failed to replace custom skill")
	}
}

func TestSkillsUnsafePaths(t *testing.T) {
	for _, name := range []string{".claude", ".claude/skills", ".claude/skills/commitkin-check", ".claude/skills/commitkin-investigate/SKILL.md"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			path := filepath.Join(home, name)
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), path); err != nil {
				t.Fatal(err)
			}
			code, _, diag := cliOutput(t, "skills", "install", "claude", "--force")
			if code != 2 || !strings.Contains(diag, path) {
				t.Fatalf("unsafe destination: %d %s", code, diag)
			}
		})
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".cursor"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, diag := cliOutput(t, "skills", "install", "cursor"); code != 2 || !strings.Contains(diag, ".cursor") {
		t.Fatalf("blocked directory: %d %s", code, diag)
	}
}

func TestSkillsUsage(t *testing.T) {
	t.Setenv("HOME", "")
	for _, args := range [][]string{{"--help"}, {"skills", "-h"}, {"skills", "install", "--help"}} {
		if code, out, _ := cliOutput(t, args...); code != 0 || !strings.Contains(out, skillsUsage) {
			t.Fatalf("%v: %d %s", args, code, out)
		}
	}
	for _, args := range [][]string{{}, {"install"}, {"remove", "codex"}, {"install", "../custom"}, {"install", "codex", "cursor"}, {"install", "claude", "--unknown"}} {
		if code, _, diag := cliOutput(t, append([]string{"skills"}, args...)...); code != 2 || !strings.Contains(diag, skillsUsage) {
			t.Fatalf("%v: %d %s", args, code, diag)
		}
	}
	for _, home := range []string{"", "relative"} {
		t.Setenv("HOME", home)
		if code, _, diag := cliOutput(t, "skills", "install", "codex"); code != 2 || !strings.Contains(diag, "HOME") {
			t.Fatalf("invalid HOME: %d %s", code, diag)
		}
	}
}
