package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed assets/release.rb
var rubyConstraints []byte

//go:embed assets/release.mjs
var npmConstraints []byte

type releaseBlocker struct {
	Parent      string `json:"parent"`
	Requirement string `json:"requirement"`
	Kind        string `json:"kind"`
}

type constraintCheck struct {
	From     string           `json:"from"`
	Blockers []releaseBlocker `json:"blockers"`
	Reason   string           `json:"reason"`
}

func (c releaseConfig) inspectLock(ctx context.Context, root string, row releaseResult) releaseResult {
	row.Status = "unsupported_configuration"
	var files tree
	var command string
	switch c.Ecosystem {
	case "rubygems":
		files = tree{"release.rb": regularFile(rubyConstraints)}
		command = `exec ruby release.rb "$@"`
	case "npm":
		files = tree{"release.mjs": regularFile(npmConstraints)}
		command = `exec node release.mjs "$@"`
	default:
		row.Reason = "Supply a reviewed scenario. Constraint inspection alone supports npm and Ruby."
		return row
	}
	if row.Revision == "" {
		head, err := git(ctx, root, nil, "rev-parse", "HEAD")
		if err != nil {
			row.Reason = "Unable to read the checkout revision"
			return row
		}
		row.Revision = strings.TrimSpace(string(head))
	}
	if !revisionPattern.MatchString(row.Revision) {
		row.Reason = "Expected a pinned application commit"
		return row
	}
	input := migrationRun{Scenario: migrationScenario{Ecosystem: c.Ecosystem}}
	config := input.Scenario.adapter().config()
	names := []string{config.lock}
	if c.Ecosystem == "npm" {
		if extra, err := git(ctx, root, nil, "--no-replace-objects", "ls-tree", "--full-tree", "--name-only", row.Revision, "--", shrinkwrapFile); err != nil {
			row.Reason = "Unable to inspect the npm checkout"
			return row
		} else if len(extra) > 0 {
			row.Reason = "npm-shrinkwrap.json takes precedence over package-lock.json"
			return row
		}
		names = append(names, manifestFile)
	}
	for _, name := range names {
		var out limitedLog
		cmd := gitCommand(ctx, root, nil, "--no-replace-objects", "cat-file", "blob", row.Revision+":"+name)
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil || out.overflow {
			row.Reason = fmt.Sprintf("Missing or oversized %s at the selected revision", name)
			return row
		}
		files[name] = regularFile(out.Bytes())
	}
	row.Status = "setup_failed"
	input.Scenario.Image = config.image
	if err := input.resolveImage(ctx); err != nil {
		row.Reason = err.Error()
		return row
	}
	tmp, err := os.MkdirTemp("", "commitkin-constraints-")
	if err != nil {
		row.Reason = err.Error()
		return row
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "work")
	if err = config.writeMount(dir, files); err != nil {
		row.Reason = err.Error()
		return row
	}
	lab := migrationLab{image: input.Image, platform: input.Platform}
	data, err := lab.container(ctx, "none", dir, "--read-only", "--tmpfs", "/tmp:rw,nosuid,size=64m", input.Image, "-ec", command, "constraints", c.Package, c.To)
	if err != nil {
		row.Reason = err.Error()
		return row
	}
	var check constraintCheck
	if err = json.Unmarshal(data, &check); err != nil {
		row.Reason = err.Error()
		return row
	}
	row.From = check.From
	row.Blockers = check.Blockers
	row.Reason = check.Reason
	switch {
	case len(check.Blockers) > 0:
		row.Status = "additional_upgrades_required"
		for _, b := range check.Blockers {
			if b.Kind != "transitive" {
				row.Status = "dependency_conflict"
				break
			}
		}
	case check.Reason != "":
		row.Status = "unsupported_configuration"
	default:
		row.Status = "not_configured"
		row.Reason = "No conflicting ranges found. Supply a reviewed scenario to install and test this upgrade."
	}
	return row
}
