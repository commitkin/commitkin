package main

import (
	"errors"
	"strings"

	"go.yaml.in/yaml/v3"
)

type workflow struct {
	Env  map[string]string
	Jobs map[string]struct {
		Env   map[string]string
		Steps []struct {
			Run, Shell string
			Other      map[string]any `yaml:",inline"`
		}
		Runner string         `yaml:"runs-on"`
		Other  map[string]any `yaml:",inline"`
	}
}

func workflowSettings(data []byte, ecosystem string) (settings, error) {
	var w workflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		return settings{}, err
	}
	job, ok := w.Jobs["downstream"]
	unsupported := errors.New("workflow needs CI-specific setup")
	if !ok || len(job.Steps) != 1 || job.Steps[0].Shell != "bash" || job.Runner != "ubuntu-latest" {
		return settings{}, unsupported
	}
	for key := range job.Other {
		switch key {
		case "name", "timeout-minutes", "permissions":
		default:
			return settings{}, unsupported
		}
	}
	step := job.Steps[0]
	for key := range step.Other {
		if key != "name" {
			return settings{}, unsupported
		}
	}
	var known workflow
	if err := yaml.Unmarshal(Workflow, &known); err != nil {
		return settings{}, err
	}
	if strings.TrimSpace(step.Run) != strings.TrimSpace(known.Jobs["downstream"].Steps[0].Run) {
		return settings{}, unsupported
	}
	env := w.Env
	if env == nil {
		env = map[string]string{}
	}
	for k, v := range job.Env {
		env[k] = v
	}
	for _, key := range []string{"CK_IMAGE", "CK_PREPARED", "CK_POSTGRES", "CK_SETUP", "CK_BUILD_SETUP"} {
		if usesPackageAdapter(ecosystem) {
			key = strings.Replace(key, "CK_", "CK_"+strings.ToUpper(ecosystem)+"_", 1)
		}
		if strings.Contains(env[key], "${{") {
			return settings{}, unsupported
		}
	}
	return readSettings(func(k string) string { return env[k] }, ecosystem)
}
