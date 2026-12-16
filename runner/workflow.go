package main

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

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

var unsupportedWorkflow = errors.New("workflow needs CI-specific setup: expected the standard runner or a pinned checkout, literal Docker build and prepared runner")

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
	plan, err := preparedBuild(steps, standard, key)
	if err != nil || len(w.Jobs) != 1 || w.Defaults != nil || env[key] != "" || env[settingKey("COMMITKIN_POSTGRES", ecosystem)] != "" {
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
	plan := &imageBuild{Dockerfile: args[3]}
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
