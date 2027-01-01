package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func migrationPrompt(s migrationScenario) string {
	return fmt.Sprintf(`Upgrade this application to %s@%s while preserving its existing behavior, especially the workflows exercised in %s. Make the necessary source changes directly.
%s Consult the guidance in .commitkin-target/ before editing. Preserve original tests, fixtures, configuration and commands. Do not modify .commitkin-target/. This is an offline source workspace. The caller installs dependencies and runs verification separately. Do not try to access network services or files outside this directory. Summarize changes and remaining uncertainties.`, s.Package, s.To, strings.Join(s.tests(), ", "), s.instructions())
}

func (s migrationScenario) readGuidance(dir *os.Root, variation []byte) (tree, error) {
	files := tree{}
	// Guides are flattened into one directory alongside the approved manifests.
	names := slices.Concat(s.adapter().config().manifests, []string{"variation.md"})
	for _, path := range s.Guidance {
		name := filepath.Base(path)
		if !safeSource(path) || slices.ContainsFunc(names, func(other string) bool { return strings.EqualFold(name, other) }) {
			return nil, fmt.Errorf("expected unique guidance filenames distinct from variation.md and dependency files: %q", path)
		}
		names = append(names, name)
		data, err := dir.ReadFile(path)
		if err != nil {
			return nil, err
		}
		files[name] = regularFile(data)
	}
	if variation != nil {
		files["variation.md"] = regularFile(variation)
	}
	return files, nil
}

func (r *migrationRun) prepareCodex(ctx context.Context, files tree, probe []byte) error {
	if strings.TrimSpace(r.Scenario.Model) == "" {
		return errors.New("set the requested Codex model in the scenario")
	}
	for _, file := range files {
		if bytes.Equal(file.data, probe) {
			return errors.New("keep the protected probe out of agent guidance")
		}
	}
	version, err := codexVersion(ctx)
	if err != nil {
		return err
	}
	r.AgentVersion = version
	r.Prompt = migrationPrompt(r.Scenario)
	for name, file := range files {
		r.Guidance[name] = checksum(file.data)
	}
	return nil
}

func codexVersion(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "codex", "--version").Output()
	if err != nil {
		return "", fmt.Errorf("native Codex CLI: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (a *migrationAttempt) codex(ctx context.Context, r migrationRun, dir string, base, target, guidance tree) (tree, error) {
	work, err := os.MkdirTemp("", "commitkin-agent-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	if err = base.write(work); err != nil {
		return nil, err
	}
	packet := maps.Clone(guidance)
	if a.Condition != "revised" {
		delete(packet, "variation.md")
	} else if r.Replacement {
		packet = tree{"variation.md": guidance["variation.md"]}
	}
	maps.Copy(packet, target)
	if err = packet.write(filepath.Join(work, ".commitkin-target")); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	// workspace-write by itself allows reading the rest of the machine. Use a
	// named restricted-read profile so the protected checks and siblings stay private.
	bin, err := exec.LookPath("codex")
	if err != nil {
		return nil, err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return nil, err
	}
	// The CLI launches its own executable as a filesystem sandbox helper.
	scope := fmt.Sprintf(`permissions.commitkin.filesystem={":minimal"="read",":workspace_roots"="write",%q="read"}`, bin)
	cmd := exec.CommandContext(ctx, bin, "exec", "--json", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check", "--no-subagents",
		"--disable", "apps", "--disable", "plugins", "--disable", "memories", "--disable", "hooks",
		"-c", `web_search="disabled"`, "-c", `default_permissions="commitkin"`,
		"-c", scope,
		"-c", `shell_environment_policy.inherit="none"`, "-c", `shell_environment_policy.set={PATH="/usr/bin:/bin"}`,
		"--model", r.Scenario.Model, "-")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader(r.Prompt)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	for _, k := range []string{"HOME", "USER", "CODEX_HOME", "CODEX_API_KEY", "LANG", "TMPDIR", "SSL_CERT_FILE"} {
		if val, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+val)
		}
	}
	var events limitedLog
	var diagnostics logTail
	cmd.Stdout = &events
	cmd.Stderr = &diagnostics
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if events.overflow {
		err = errors.New("Codex event stream exceeded 16 MiB")
	}
	if writeErr := os.WriteFile(filepath.Join(dir, "events.jsonl"), events.Bytes(), 0600); writeErr != nil {
		return nil, writeErr
	}
	completed := false
	for line := range bytes.Lines(events.Bytes()) {
		var e struct {
			Type, Model string
			Usage       map[string]any
		}
		if json.Unmarshal(line, &e) != nil {
			err = errors.New("invalid Codex event")
			break
		}
		if e.Model != "" {
			a.Model = e.Model
		}
		if e.Type == "turn.completed" {
			completed = true
			a.Usage = e.Usage
		}
		if e.Type == "turn.failed" {
			err = errors.New("Codex turn failed")
		}
	}
	if err == nil && !completed {
		err = errors.New("no completed Codex turn")
	}
	if err != nil {
		if writeErr := os.WriteFile(filepath.Join(dir, "diagnostics.txt"), diagnostics, 0600); writeErr != nil {
			return nil, writeErr
		}
		err = fmt.Errorf("Codex: %w (see private diagnostics.txt and events.jsonl)", err)
	}
	submission, readErr := readAgentSubmission(work, base)
	if readErr != nil {
		return nil, readErr
	}
	return submission, err
}
