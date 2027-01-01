package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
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
	AptPackages  []string          `yaml:"apt_packages,omitempty" json:"apt_packages,omitempty"`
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
	adapter, valid := downstreamAdapters[c.Ecosystem]
	if c.Version != 1 || !valid {
		return c, errors.New("expected version 1 and ecosystem npm, python, go, rust or ruby")
	}
	if c.Runtime == "" {
		c.Runtime = adapter.runtime
	}
	if !runtimeVersion.MatchString(c.Runtime) {
		return c, errors.New("expected a numeric runtime version")
	}
	if c.Ecosystem == "python" && !slices.Contains([]string{"3.11", "3.12", "3.13", "3.14"}, c.Runtime) {
		return c, errors.New("unsupported runtime, use a Python minor version from 3.11 to 3.14")
	}
	if c.Workdir == "" {
		c.Workdir = "."
	}
	if c.Workdir != "." && !safePath(c.Workdir) {
		return c, errors.New("expected a repository-relative workdir")
	}
	if err := validateDownstreamServices(c.Services); err != nil {
		return c, err
	}
	if len(c.AptPackages) > 32 {
		return c, errors.New("expected at most 32 apt_packages")
	}
	seenApt := make(map[string]bool, len(c.AptPackages))
	for _, pkg := range c.AptPackages {
		if !recipeAptPkgRe.MatchString(pkg) || seenApt[pkg] {
			return c, fmt.Errorf("invalid or duplicate apt package %q", pkg)
		}
		seenApt[pkg] = true
	}
	if len(c.Setup) == 0 || len(c.Setup) > 32 || len(c.Dependencies) == 0 || len(c.Dependencies) > 128 {
		return c, errors.New("expected 1–32 setup steps and 1–128 dependencies")
	}
	if c.Ecosystem != "python" && len(c.Setup) != 1 {
		return c, errors.New("expected one native dependency setup command")
	}
	for i, step := range c.Setup {
		if _, err := commandArgs(c.Ecosystem, step, true); err != nil {
			return c, fmt.Errorf("setup step %d: %w", i+1, err)
		}
	}
	deps := make(map[string]string)
	for name, cmd := range c.Dependencies {
		key := name
		if c.Ecosystem == "python" {
			key = distributionKey(name)
		}
		if !validDownstreamPackage(c.Ecosystem, name) || deps[key] != "" {
			return c, fmt.Errorf("invalid or duplicate package %q", name)
		}
		if _, err := commandArgs(c.Ecosystem, cmd, false); err != nil {
			return c, fmt.Errorf("dependency %s: %w", name, err)
		}
		deps[key] = cmd
	}
	c.Dependencies = deps
	return c, nil
}

var (
	supportedPostgresServices = []string{"postgres:14", "postgres:15", "postgres:16", "postgres:17", "postgres:18"}
	supportedRedisServices    = []string{"redis:7", "valkey:8"}
)

func validateDownstreamServices(services []string) error {
	if len(services) > 2 {
		return errors.New("expected at most 2 services (one postgres and one redis/valkey)")
	}
	var hasPG, hasRedis bool
	for _, svc := range services {
		switch {
		case slices.Contains(supportedPostgresServices, svc):
			if hasPG {
				return errors.New("duplicate postgres service")
			}
			hasPG = true
		case slices.Contains(supportedRedisServices, svc):
			if hasRedis {
				return errors.New("duplicate redis/valkey service")
			}
			hasRedis = true
		default:
			return fmt.Errorf("unsupported service %q; supported services are postgres:14..18, redis:7, valkey:8", svc)
		}
	}
	return nil
}

func downstreamPostgresService(services []string) string {
	for _, svc := range services {
		if slices.Contains(supportedPostgresServices, svc) {
			return svc
		}
	}
	return ""
}

func downstreamRedisService(services []string) string {
	for _, svc := range services {
		if slices.Contains(supportedRedisServices, svc) {
			return svc
		}
	}
	return ""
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
func commandArgs(eco, line string, setup bool) ([]string, error) {
	if len(line) > maxSetupRecipeCmdLen || hasControlChars(line) || strings.ContainsAny(line, "\\$;&|`") {
		return nil, errors.New("use one literal command without shell operators")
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
	if eco != "python" {
		return nativeArgs(eco, args, setup)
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

// All five registry ecosystems use this ordering. Only a maintained target opts
// into anonymous execution. Other sources are proposals for maintainer review.
func selectDownstream(eco, repo, sha string, packages []string, files tree, registry setupRecipeBundle) (string, *setupRecipe, error) {
	if _, ok := files[downstreamFile]; ok {
		return "manifest", nil, nil
	}
	requested := make(map[string]bool, len(packages))
	for _, pkg := range packages {
		if eco == "python" {
			pkg = distributionKey(pkg)
		}
		requested[pkg] = true
	}
	var matched *setupRecipe
	stale := false
	for i, r := range registry.Recipes {
		if r.Ecosystem != eco || !strings.EqualFold(r.ConsumerRepo, repo) {
			continue
		}
		for _, name := range r.UpstreamPackages {
			if eco == "python" {
				name = distributionKey(name)
			}
			if !requested[name] {
				continue
			}
			if r.PinnedSHA != sha {
				stale = true
				continue
			}
			if len(packages) > 1 {
				return "registry", nil, errors.New("review registry targets one at a time")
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

func downstreamProposal(eco string, files tree, packages []string, recipe *setupRecipe) (downstreamConfig, string, error) {
	return downstreamProposalAt(eco, files, "", packages, recipe)
}

// An empty scope lets init choose a CI workdir. Discovery and check pass the
// verified application directory, including "." for a root application.
func downstreamProposalAt(eco string, files tree, scope string, packages []string, recipe *setupRecipe) (downstreamConfig, string, error) {
	adapter := downstreamAdapters[eco]
	c := downstreamConfig{Version: 1, Ecosystem: eco, Workdir: scope, Setup: []string{adapter.setup}, Dependencies: map[string]string{}}
	command, source := adapter.test, "fallback"
	if recipe != nil {
		version := strings.TrimSuffix(strings.TrimPrefix(recipe.BaseImage, adapter.image+":"), "-bookworm")
		if !runtimeVersion.MatchString(version) || recipe.BaseImage != adapter.image+":"+version+"-bookworm" || len(recipe.Env)+len(recipe.AptPackages) != 0 {
			return c, "registry", errors.New("recipe requires custom image, packages or environment, review it manually")
		}
		c.Runtime, c.Setup, command, source = version, recipe.SetupCmds, recipe.TestCmd, "registry"
	} else {
		ciUnsupported := ""
		if data, ok := downstreamWorkflow(files, eco); ok {
			ci, unsupported, err := inferFromCI(eco, files, data, scope)
			if err != nil {
				return c, "ci", err
			}
			ciUnsupported = unsupported
			if ci.found {
				c.Workdir, c.Runtime, c.Services, c.AptPackages, command, source = ci.workdir, ci.runtime, ci.services, ci.aptPackages, ci.command, "ci"
				if len(ci.setup) > 0 {
					c.Setup = ci.setup
				}
			}
		}
		if c.Runtime == "" {
			v, err := detectManifestRuntime(eco, files, c.Workdir)
			if err != nil {
				return c, source, err
			}
			c.Runtime = v
		}
		if err := refineEcosystemProposal(eco, files, &c, &command, source == "ci", ciUnsupported); err != nil {
			return c, source, err
		}
	}
	for _, pkg := range packages {
		if eco == "python" {
			pkg = distributionKey(pkg)
		}
		c.Dependencies[pkg] = command
	}
	return c, source, nil
}

func proposalRuntime(eco, v string) string {
	v = strings.TrimSpace(v)
	switch eco {
	case "npm":
		v = strings.TrimPrefix(v, "v")
	case "go":
		v = strings.TrimPrefix(v, "go")
	case "ruby":
		v = strings.TrimPrefix(v, "ruby-")
	}
	if !runtimeVersion.MatchString(v) {
		return ""
	}
	if eco != "python" {
		return v
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return ""
	}
	minor := parts[0] + "." + parts[1]
	if !slices.Contains([]string{"3.11", "3.12", "3.13", "3.14"}, minor) {
		return ""
	}
	return minor
}
