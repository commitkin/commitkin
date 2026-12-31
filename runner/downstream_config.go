package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

const downstreamFile = ".commitkin.yml"
const maxDownstreamConfig = 64 << 10

// Maintained by the consumer. Pins, setup history and outcomes belong to separate documents.
type downstreamConfig struct {
	Version      int               `yaml:"version" json:"version"`
	Ecosystem    string            `yaml:"ecosystem" json:"ecosystem"`
	Runtime      string            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	Workdir      string            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Services     []string          `yaml:"services,omitempty" json:"services,omitempty"`
	Setup        []string          `yaml:"setup" json:"setup"`
	Dependencies map[string]string `yaml:"dependencies" json:"dependencies"`
}

func parseDownstream(data []byte) (downstreamConfig, error) {
	var c downstreamConfig
	if len(data) > maxDownstreamConfig {
		return c, errors.New("oversized .commitkin.yml")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return c, fmt.Errorf("invalid .commitkin.yml: %w", err)
	}
	root := documentMapping(&doc)
	if root == nil || !literalManifest(root, 0) {
		return c, errors.New("invalid .commitkin.yml: use integer version 1 and literal string values without aliases or merge keys")
	}
	loader, err := yaml.NewLoader(bytes.NewReader(data), yaml.WithKnownFields())
	if err != nil {
		return c, err
	}
	if err = loader.Load(&c); err != nil {
		return c, fmt.Errorf("invalid .commitkin.yml: %w", err)
	}
	if loader.Load(new(yaml.Node)) != io.EOF {
		return c, errors.New("expected one YAML document")
	}
	if c.Version != 1 || c.Ecosystem != "python" {
		return c, errors.New("expected version 1 and ecosystem python")
	}
	if c.Runtime == "" {
		c.Runtime = "3.12"
	}
	if !slices.Contains([]string{"3.11", "3.12", "3.13", "3.14"}, c.Runtime) {
		return c, errors.New("unsupported runtime, use a Python minor version from 3.11 to 3.14")
	}
	if c.Workdir == "" {
		c.Workdir = "."
	}
	if c.Workdir != "." && !safePath(c.Workdir) {
		return c, errors.New("expected a repository-relative workdir")
	}
	if len(c.Services) > 0 && !slices.Equal(c.Services, []string{"postgres:18"}) {
		return c, errors.New("unsupported services, only [postgres:18] is available")
	}
	if len(c.Setup) == 0 || len(c.Setup) > 32 || len(c.Dependencies) == 0 || len(c.Dependencies) > 128 {
		return c, errors.New("expected 1–32 setup steps and 1–128 dependencies")
	}
	for i, step := range c.Setup {
		if _, err := downstreamArgs(step, true); err != nil {
			return c, fmt.Errorf("setup step %d: %w", i+1, err)
		}
	}
	deps := make(map[string]string)
	for name, cmd := range c.Dependencies {
		key := distributionKey(name)
		if !pythonPackage.MatchString(name) || len(name) > 255 || deps[key] != "" {
			return c, fmt.Errorf("invalid or duplicate distribution %q", name)
		}
		if _, err := downstreamArgs(cmd, false); err != nil {
			return c, fmt.Errorf("dependency %s: %w", name, err)
		}
		deps[key] = cmd
	}
	c.Dependencies = deps
	return c, nil
}

func literalManifest(node *yaml.Node, depth int) bool {
	if depth > 2 || node.Anchor != "" || node.Kind == yaml.AliasNode {
		return false
	}
	if node.Kind == yaml.ScalarNode {
		return node.Tag == "!!str"
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Tag != "!!str" {
				return false
			}
			if depth == 0 && key.Value == "version" {
				if value.Tag != "!!int" || value.Value != "1" {
					return false
				}
			} else if !literalManifest(value, depth+1) {
				return false
			}
		}
		return true
	}
	for _, child := range node.Content {
		if !literalManifest(child, depth+1) {
			return false
		}
	}
	return node.Kind == yaml.SequenceNode
}

// A deliberately small argv grammar. Neither CI snippets nor maintained commands
// are ever passed to a shell. Reject substitutions even inside quotes.
func downstreamArgs(line string, setup bool) ([]string, error) {
	if len(line) > maxSetupRecipeCmdLen || hasControlChars(line) || strings.ContainsAny(line, "\\$;&|`") {
		return nil, errors.New("use a single literal pip install or pytest command without shell operators")
	}
	var args []string
	var word strings.Builder
	var quote rune
	for _, r := range line + " " {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ':
			if word.Len() > 0 {
				args = append(args, word.String())
				word.Reset()
			}
		default:
			word.WriteRune(r)
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if len(args) >= 2 && args[0] == "python" && args[1] == "-m" {
		args = args[2:]
	}
	if setup {
		if len(args) < 3 || args[0] != "pip" || args[1] != "install" {
			return nil, errors.New("expected pip install with arguments")
		}
		for _, arg := range args[2:] {
			if arg == "--only-binary=:all:" {
				continue
			}
			if strings.ContainsAny(arg, ":@") || strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, ">") || strings.HasPrefix(arg, "<") || strings.Contains(arg, "..") ||
				strings.HasPrefix(arg, "-") && !slices.Contains([]string{"-e", "--editable", "-r", "--requirement", "-c", "--constraint", "--no-deps", "--no-build-isolation", "--require-hashes", "--pre", "-U", "--upgrade", "-q", "--quiet"}, arg) {
				return nil, fmt.Errorf("unsupported pip argument %q", arg)
			}
		}
		return args[2:], nil
	}
	if len(args) == 0 || args[0] != "pytest" {
		return nil, errors.New("expected pytest or python -m pytest")
	}
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "@") || strings.Contains(arg, "..") || strings.ContainsAny(arg, "<>") {
			return nil, fmt.Errorf("unsupported pytest argument %q", arg)
		}
	}
	return args[1:], nil
}

var pythonImageTag = regexp.MustCompile(`^python:(3\.1[1-4])-bookworm$`)

// All five registry ecosystems use this ordering. Only a maintained target opts
// into anonymous execution. Other sources are proposals for maintainer review.
func selectDownstream(eco, repo, sha, pkg string, files tree, registry setupRecipeBundle) (string, *setupRecipe, error) {
	if _, ok := files[downstreamFile]; ok {
		return "manifest", nil, nil
	}
	var matched *setupRecipe
	stale := false
	for i, r := range registry.Recipes {
		if r.Ecosystem != eco || !strings.EqualFold(r.ConsumerRepo, repo) {
			continue
		}
		for _, name := range r.UpstreamPackages {
			if name != pkg && !(eco == "python" && distributionKey(name) == distributionKey(pkg)) {
				continue
			}
			if r.PinnedSHA != sha {
				stale = true
				continue
			}
			if matched != nil {
				return "registry", nil, errors.New("ambiguous setup recipes")
			}
			matched = &registry.Recipes[i]
		}
	}
	if matched != nil {
		return "registry", matched, nil
	}
	if stale {
		return "registry", nil, errors.New("stale setup recipe, no match at the selected revision")
	}
	if _, ok := downstreamWorkflow(files, eco); ok {
		return "ci", nil, nil
	}
	return "fallback", nil, nil
}

func downstreamWorkflow(files tree, eco string) ([]byte, bool) {
	var best []byte
	score := 0
	for _, file := range slices.Sorted(maps.Keys(files)) {
		base := strings.ToLower(path.Base(file))
		data := files[file].data
		if path.Dir(file) != ".github/workflows" || strings.Contains(base, "commitkin") || !slices.Contains([]string{".yml", ".yaml"}, path.Ext(base)) || len(data) > 256<<10 {
			continue
		}
		if n := scoreWorkflowFile(base, data, eco); n > score {
			score, best = n, data
		}
	}
	return best, best != nil
}

func downstreamProposal(files tree, packages []string, recipe *setupRecipe) (downstreamConfig, string, error) {
	c := downstreamConfig{Version: 1, Ecosystem: "python", Setup: []string{`pip install -e ".[test]"`}, Dependencies: map[string]string{}}
	command, source := "pytest", "fallback"
	if recipe != nil {
		match := pythonImageTag.FindStringSubmatch(recipe.BaseImage)
		if match == nil || len(recipe.Env)+len(recipe.AptPackages) != 0 {
			return c, "registry", errors.New("recipe requires custom image, packages or environment, review it manually")
		}
		c.Runtime, c.Setup, command, source = match[1], recipe.SetupCmds, recipe.TestCmd, "registry"
	} else if data, ok := downstreamWorkflow(files, "python"); ok {
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return c, "ci", err
		}
		root := documentMapping(&doc)
		jobs := mapLookup(root, "jobs")
		for i := 0; i+1 < len(jobs.Content); i += 2 {
			job := jobs.Content[i+1]
			steps := mapLookup(job, "steps")
			if steps == nil || classifySideEffectJob(jobs.Content[i].Value, job) != "" {
				continue
			}
			var setup []string
			workdir := extractDefaultWorkdir(job)
			if workdir == "" {
				workdir = extractDefaultWorkdir(root)
			}
			runtime := ""
			for _, step := range steps.Content {
				if classifyUnsafeStep(step, "python") != "" || containsSecretRef(step) || mapLookup(step, "if") != nil {
					continue
				}
				if strings.HasPrefix(scalarValue(mapLookup(step, "uses")), "actions/setup-python@") {
					if v := scalarValue(mapLookup(mapLookup(step, "with"), "python-version")); strings.HasPrefix(v, "3.") && !strings.Contains(v, "$") {
						runtime = v
					}
				}
				if dir := scalarValue(mapLookup(step, "working-directory")); dir != "" && dir != workdir {
					if len(setup) != 0 {
						break
					}
					workdir = dir
				}
				for line := range strings.Lines(scalarValue(mapLookup(step, "run"))) {
					line = strings.TrimSpace(line)
					if _, err := downstreamArgs(line, true); err == nil {
						setup = append(setup, line)
						continue
					}
					if _, err := downstreamArgs(line, false); err == nil {
						if len(setup) > 0 {
							c.Setup = setup
						}
						c.Workdir, c.Runtime, command, source = workdir, runtime, line, "ci"
						break
					}
				}
				if source == "ci" {
					break
				}
			}
			if source == "ci" {
				break
			}
		}
	}
	for _, pkg := range packages {
		c.Dependencies[pkg] = command
	}
	return c, source, nil
}
