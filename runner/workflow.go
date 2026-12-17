package main

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

type workflowStep struct {
	Name, Run, Shell, Uses, If string
	With                       map[string]any
	Other                      map[string]any `yaml:",inline"`
}

func (s workflowStep) script(shell, condition string) bool {
	return s.Shell == shell && s.If == condition && s.Uses == "" && s.With == nil && len(s.Other) == 0
}

type workflow struct {
	Defaults any
	Env      map[string]string
	Jobs     map[string]struct {
		Env    map[string]string
		Steps  []workflowStep
		Runner string         `yaml:"runs-on"`
		Other  map[string]any `yaml:",inline"`
	}
}

var unsupportedWorkflow = errors.New("workflow needs CI-specific setup: expected the standard runner, a pinned checkout with a prepared image, or a pinned stdin Dockerfile build with the standard runner")

func workflowSettings(data []byte, ecosystem string) (settings, error) {
	return parseWorkflow(data, ecosystem, false)
}

func parseWorkflow(data []byte, ecosystem string, build bool) (settings, error) {
	var w, known workflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		return settings{}, err
	}
	if err := yaml.Unmarshal(Workflow, &known); err != nil {
		return settings{}, err
	}
	job, ok := w.Jobs["downstream"]
	if !ok || job.Runner != "ubuntu-latest" {
		return settings{}, unsupportedWorkflow
	}
	for key := range job.Other {
		switch key {
		case "name", "timeout-minutes", "permissions":
		default:
			return settings{}, unsupportedWorkflow
		}
	}
	env := w.Env
	if env == nil {
		env = map[string]string{}
	}
	for k, v := range job.Env {
		env[k] = v
	}
	for _, key := range []string{"COMMITKIN_IMAGE", "COMMITKIN_PREPARED", "COMMITKIN_POSTGRES", "COMMITKIN_SETUP", "COMMITKIN_BUILD_SETUP"} {
		if strings.Contains(env[settingKey(key, ecosystem)], "${{") {
			return settings{}, unsupportedWorkflow
		}
	}
	steps := job.Steps
	standard := strings.TrimSpace(known.Jobs["downstream"].Steps[0].Run)
	if len(steps) == 1 && steps[0].script("bash", "") && strings.TrimSpace(steps[0].Run) == standard {
		if build {
			return settings{}, errors.New("standard workflow does not build an image, omit --build-image")
		}
		return readSettings(func(k string) string { return env[k] }, ecosystem, nil)
	}
	key := settingKey("COMMITKIN_IMAGE", ecosystem)
	if len(w.Jobs) != 1 || w.Defaults != nil || env[settingKey("COMMITKIN_POSTGRES", ecosystem)] != "" {
		return settings{}, unsupportedWorkflow
	}
	if len(steps) == 2 || len(steps) == 1 && ecosystem == "php" {
		for k := range env {
			if _, ok := known.Jobs["downstream"].Env[k]; !ok {
				return settings{}, fmt.Errorf("%w: unexpected environment setting for stdin build", unsupportedWorkflow)
			}
		}
		if len(steps) == 1 {
			return combinedPHPBuild(steps[0], standard, env, build)
		}
		return stdinBuild(steps, standard, ecosystem, env, build)
	}
	plan, err := preparedBuild(steps, standard, key)
	if err != nil || env[key] != "" {
		return settings{}, unsupportedWorkflow
	}
	s, err := readSettings(func(k string) string { return env[k] }, ecosystem, plan)
	if err != nil || !s.Prepared {
		return settings{}, unsupportedWorkflow
	}
	if !build {
		return settings{}, fmt.Errorf("review the pinned workflow, %s and the full consumer context, then use investigate with --build-image CONSUMER_SHA", plan.Dockerfile)
	}
	return s, nil
}

var checkout = regexp.MustCompile(`^actions/checkout@[a-f0-9]{40}$`)
var tempFile = regexp.MustCompile(`^"\$RUNNER_TEMP/[a-zA-Z0-9_][a-zA-Z0-9_.-]*"$`)
var literalPath = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]*$`)

func safePath(name string) bool {
	return literalPath.MatchString(name) && path.Clean(name) == name
}

// Recognize the image handoff as data. No part of the job runs on the host.
func preparedBuild(steps []workflowStep, standard, key string) (*imageBuild, error) {
	if len(steps) != 3 && len(steps) != 4 {
		return nil, unsupportedWorkflow
	}
	first, build, runner := steps[0], steps[1], steps[2]
	if !checkout.MatchString(first.Uses) || first.Run != "" || first.If != "" || first.Shell != "" || len(first.Other) != 0 ||
		len(first.With) != 1 || first.With["persist-credentials"] != false ||
		!build.script("", "") || !runner.script("bash", "") {
		return nil, unsupportedWorkflow
	}
	line, export, ok := strings.Cut(strings.TrimSpace(build.Run), "\n")
	args := strings.Fields(line)
	if !ok || len(args) != 7 || args[0] != "docker" || args[1] != "build" || args[6] != "." {
		return nil, unsupportedWorkflow
	}
	if args[2] == "--iidfile" {
		args[2], args[3], args[4], args[5] = args[4], args[5], args[2], args[3]
	}
	if args[2] != "-f" || !safePath(args[3]) || args[4] != "--iidfile" || !tempFile.MatchString(args[5]) ||
		export != `echo "`+key+`=$(cat `+args[5]+`)" >> "$GITHUB_ENV"` {
		return nil, unsupportedWorkflow
	}
	plan := &imageBuild{Dockerfile: args[3], ContextType: "consumer_archive", Platform: buildPlatform}
	run := strings.TrimSpace(runner.Run)
	if len(steps) == 3 && run == standard {
		return plan, nil
	}
	if len(steps) != 4 || !steps[3].script("", "always()") {
		return nil, unsupportedWorkflow
	}
	// A reviewed wrapper may retain the package for a separate offline control.
	// Neither is part of the local comparison. Accept only this invocation shape.
	prefix := strings.TrimSuffix(standard, "./commitkin ci") + "export TMPDIR="
	tail, ok := strings.CutPrefix(run, prefix)
	temp, launch, split := strings.Cut(tail, "\n")
	if !ok || !split || !tempFile.MatchString(temp) {
		return nil, unsupportedWorkflow
	}
	wrapper, ok := strings.CutPrefix(launch, `mkdir "$TMPDIR"
python "$GITHUB_WORKSPACE/`)
	wrapper, end := strings.CutSuffix(wrapper, `" ./commitkin ci`)
	if !ok || !end || !safePath(wrapper) || !strings.HasSuffix(wrapper, ".py") {
		return nil, unsupportedWorkflow
	}
	tail, ok = strings.CutPrefix(strings.TrimSpace(steps[3].Run), "if test -f ")
	wheel, launch, split := strings.Cut(tail, "; then\n")
	if !ok || !split || !tempFile.MatchString(wheel) || !strings.HasSuffix(wheel, `.whl"`) {
		return nil, unsupportedWorkflow
	}
	control, ok := strings.CutPrefix(launch, `  docker run --rm --network none -v "$GITHUB_WORKSPACE:/consumer:ro" \
    -v `+strings.TrimSuffix(wheel, `"`)+`:/inputs/change.whl:ro" \
    "$`+key+`" python /consumer/`)
	control, end = strings.CutSuffix(control, "\nfi")
	if !ok || !end || !safePath(control) || !strings.HasSuffix(control, ".py") {
		return nil, unsupportedWorkflow
	}
	plan.Skipped = []string{wrapper, control}
	return plan, nil
}

func stdinBuild(steps []workflowStep, standard, ecosystem string, env map[string]string, approved bool) (settings, error) {
	build, runner := steps[0], steps[1]
	if !(build.script("", "") || build.script("bash", "")) || !runner.script("bash", "") || strings.TrimSpace(runner.Run) != standard {
		return settings{}, unsupportedWorkflow
	}
	key := settingKey("COMMITKIN_IMAGE", ecosystem)
	lines := strings.Split(strings.TrimSuffix(build.Run, "\n"), "\n")
	if len(lines) != 4 || lines[0] != "set -eu" && lines[0] != "set -euo pipefail" {
		return settings{}, fmt.Errorf("%w: expected strict mode, pinned download, build and image export only", unsupportedWorkflow)
	}
	download, ok := strings.CutPrefix(lines[1], `curl -fsSL "https://raw.githubusercontent.com/$GITHUB_REPOSITORY/$GITHUB_SHA/`)
	file, input, split := strings.Cut(download, `" -o `)
	if !ok || !split || !safePath(file) || !tempFile.MatchString(input) {
		return settings{}, fmt.Errorf("%w: download one literal Dockerfile path at $GITHUB_SHA to $RUNNER_TEMP", unsupportedWorkflow)
	}
	command, ok := strings.CutPrefix(lines[2], "docker build --platform "+buildPlatform+" --iidfile ")
	iid, stdin, split := strings.Cut(command, " - < ")
	if !ok || !split || !tempFile.MatchString(iid) || input == iid || stdin != input ||
		lines[3] != `echo "`+key+`=$(cat `+iid+`)" >> "$GITHUB_ENV"` {
		return settings{}, fmt.Errorf("%w: build the downloaded file on linux/amd64 with empty context and export its distinct iidfile to %s", unsupportedWorkflow, key)
	}
	plan := &imageBuild{Dockerfile: file, ContextType: "empty", Platform: buildPlatform}
	s, err := readSettings(func(k string) string { return env[k] }, ecosystem, plan)
	if err != nil || s.Image != "built-in-previous-step" || env[settingKey("COMMITKIN_PREPARED", ecosystem)] != "false" || s.Setup != "" || s.BuildSetup != "" {
		return settings{}, fmt.Errorf("%w: stdin builds require built-in-previous-step, prepared=false and empty setup commands", unsupportedWorkflow)
	}
	if !approved {
		return settings{}, fmt.Errorf("review the pinned workflow and %s, then use investigate with --build-image CONSUMER_SHA for a networked linux/amd64 stdin build with empty context and subsequent consumer dependency preparation", file)
	}
	s.Image = ""
	return s, nil
}

var phpDownload = regexp.MustCompile(`^curl -fsSL --retry 3 https://raw\.githubusercontent\.com/([^/]+/[^/]+)/([a-f0-9]{40})/([^ ]+) -o ([a-zA-Z0-9_][a-zA-Z0-9_.-]*)$`)
var phpBuildSetup = regexp.MustCompile(`^find \. -exec touch -t ([0-9]{12}) \{\} \+$`)

// The standard runner is split around a checksum-verified stdin build. Its
// export is local to the same shell, so no GITHUB_ENV handoff is needed.
func combinedPHPBuild(step workflowStep, standard string, env map[string]string, approved bool) (settings, error) {
	script, ok := strings.CutPrefix(step.Run, strings.TrimSuffix(standard, "./commitkin ci"))
	lines := strings.Split(strings.TrimSuffix(script, "\n"), "\n")
	if !step.script("bash", "") || !ok || len(lines) != 5 || lines[4] != "./commitkin ci" || !digestPattern.MatchString(env["COMMITKIN_BINARY_SHA256"]) {
		return settings{}, unsupportedWorkflow
	}
	if _, err := serviceURL(env["COMMITKIN_URL"]); err != nil || strings.Contains(env["COMMITKIN_URL"], "${{") || env["EXECUTION_ID"] != "${{ inputs.execution }}" {
		return settings{}, fmt.Errorf("%w: expected the standard runner URL and execution input", unsupportedWorkflow)
	}
	source := phpDownload.FindStringSubmatch(lines[0])
	if source == nil || !validRepo(source[1]) || !safePath(source[3]) || source[4] == "commitkin" {
		return settings{}, fmt.Errorf("%w: expected a Dockerfile at a fixed consumer commit", unsupportedWorkflow)
	}
	input := source[4]
	checksum, ok := strings.CutPrefix(lines[1], `echo "`)
	digest, end := strings.CutSuffix(checksum, "  "+input+`" | sha256sum --check`)
	if !ok || !end || !digestPattern.MatchString(digest) {
		return settings{}, fmt.Errorf("%w: expected the Dockerfile SHA-256 check", unsupportedWorkflow)
	}
	command, ok := strings.CutPrefix(lines[2], "docker build --iidfile ")
	iid, end := strings.CutSuffix(command, " - < "+input)
	if !ok || !end || !literalPath.MatchString(iid) || strings.Contains(iid, "/") || iid == input || iid == "commitkin" ||
		lines[3] != `export COMMITKIN_PHP_IMAGE="$(cat `+iid+`)"` {
		return settings{}, fmt.Errorf("%w: expected an empty context and same-step PHP image ID export", unsupportedWorkflow)
	}

	plan := &imageBuild{Dockerfile: source[3], Repository: source[1], Revision: source[2], Digest: digest, ContextType: "empty", Platform: buildPlatform}
	s, err := readSettings(func(k string) string { return env[k] }, "php", plan)
	setup, shell := strings.CutPrefix(s.Setup, "sh ")
	stamp := phpBuildSetup.FindStringSubmatch(s.BuildSetup)
	if err != nil || s.Image != "" || env["COMMITKIN_PHP_PREPARED"] != "false" || !shell || !safePath(setup) || stamp == nil {
		return settings{}, fmt.Errorf("%w: combined PHP builds require prepared=false, no image, sh SCRIPT and a fixed find/touch build timestamp", unsupportedWorkflow)
	}
	if _, err := time.Parse("200601021504", stamp[1]); err != nil {
		return settings{}, fmt.Errorf("%w: invalid PHP build timestamp", unsupportedWorkflow)
	}
	if !approved {
		return settings{}, fmt.Errorf("review the pinned workflow, %s at %s@%s, %s and the full consumer archive, then use investigate with --build-image CONSUMER_SHA for a networked linux/amd64 stdin build and dependency preparation", plan.Dockerfile, plan.Repository, plan.Revision, setup)
	}
	return s, nil
}
