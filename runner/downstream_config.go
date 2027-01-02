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
	"time"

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

// ============================================================================
// Producer-side Downstream CI configuration (.commitkin.yml / --config FILE)
// ============================================================================

type commandSpec struct {
	Shell      string            `json:"shell,omitempty"`
	Argv       []string          `json:"argv,omitempty"`
	Workdir    string            `json:"workdir,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	TimeoutSec float64           `json:"timeout_sec,omitempty"`
}

func (c commandSpec) String() string {
	if len(c.Argv) > 0 {
		return strings.Join(c.Argv, " ")
	}
	return c.Shell
}

func (c commandSpec) MarshalYAML() (any, error) {
	if c.Workdir == "" && len(c.Env) == 0 && c.TimeoutSec == 0 {
		if c.Shell != "" {
			return c.Shell, nil
		}
		return c.Argv, nil
	}
	out := map[string]any{}
	if c.Shell != "" {
		out["cmd"] = c.Shell
	} else if len(c.Argv) > 0 {
		out["argv"] = c.Argv
	}
	if c.Workdir != "" {
		out["workdir"] = c.Workdir
	}
	if len(c.Env) > 0 {
		out["env"] = c.Env
	}
	if c.TimeoutSec > 0 {
		out["timeout"] = fmt.Sprintf("%gs", c.TimeoutSec)
	}
	return out, nil
}

type commandList []commandSpec

func (cl *commandList) UnmarshalYAML(value *yaml.Node) error {
	if value == nil || value.Kind == 0 || value.Tag == "!!null" {
		*cl = nil
		return nil
	}
	if value.Anchor != "" || value.Kind == yaml.AliasNode {
		return errors.New("YAML anchors and aliases are not supported")
	}
	parseOne := func(n *yaml.Node) (commandSpec, error) {
		var spec commandSpec
		if n.Anchor != "" || n.Kind == yaml.AliasNode {
			return spec, errors.New("YAML anchors and aliases are not supported")
		}
		switch n.Kind {
		case yaml.ScalarNode:
			if n.Tag != "!!str" || strings.TrimSpace(n.Value) == "" {
				return spec, errors.New("command must be a non-empty string")
			}
			spec.Shell = strings.TrimSpace(n.Value)
			return spec, nil
		case yaml.SequenceNode:
			var argv []string
			for _, item := range n.Content {
				if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
					return spec, errors.New("argv command elements must be strings")
				}
				argv = append(argv, item.Value)
			}
			if len(argv) == 0 {
				return spec, errors.New("empty argv command")
			}
			spec.Argv = argv
			return spec, nil
		case yaml.MappingNode:
			var raw struct {
				Cmd     string            `yaml:"cmd"`
				Argv    []string          `yaml:"argv"`
				Workdir string            `yaml:"workdir"`
				Env     map[string]string `yaml:"env"`
				Timeout string            `yaml:"timeout"`
			}
			if err := n.Decode(&raw); err != nil {
				return spec, err
			}
			if raw.Cmd == "" && len(raw.Argv) == 0 {
				return spec, errors.New("command object requires cmd or argv")
			}
			if raw.Cmd != "" && len(raw.Argv) > 0 {
				return spec, errors.New("command object cannot specify both cmd and argv")
			}
			if raw.Workdir != "" && raw.Workdir != "." && !safePath(raw.Workdir) {
				return spec, errors.New("command workdir must be repository-relative")
			}
			spec = commandSpec{Shell: strings.TrimSpace(raw.Cmd), Argv: raw.Argv, Workdir: raw.Workdir, Env: raw.Env}
			if raw.Timeout != "" {
				d, err := parsePositiveDuration(raw.Timeout)
				if err != nil {
					return spec, fmt.Errorf("invalid command timeout %q: %w", raw.Timeout, err)
				}
				spec.TimeoutSec = d.Seconds()
			}
			return spec, nil
		default:
			return spec, errors.New("unsupported command value")
		}
	}

	if value.Kind == yaml.ScalarNode || value.Kind == yaml.MappingNode {
		one, err := parseOne(value)
		if err != nil {
			return err
		}
		*cl = []commandSpec{one}
		return nil
	}
	if value.Kind == yaml.SequenceNode {
		var out []commandSpec
		for _, child := range value.Content {
			one, err := parseOne(child)
			if err != nil {
				return err
			}
			out = append(out, one)
		}
		*cl = out
		return nil
	}
	return errors.New("expected command string or list")
}

type producerPackageSpec struct {
	Name string `yaml:"name,omitempty" json:"name"`
	Path string `yaml:"path,omitempty" json:"path"`
}

type producerConfig struct {
	Packages    []producerPackageSpec `yaml:"packages,omitempty" json:"packages,omitempty"`
	Build       commandList           `yaml:"build,omitempty" json:"build,omitempty"`
	Image       string                `yaml:"image,omitempty" json:"image,omitempty"`
	Runtime     string                `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	AptPackages []string              `yaml:"apt_packages,omitempty" json:"apt_packages,omitempty"`
	Env         map[string]string     `yaml:"env,omitempty" json:"env,omitempty"`
	Timeout     string                `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Workdir     string                `yaml:"workdir,omitempty" json:"workdir,omitempty"`
}

type networkPolicy struct {
	Test string `yaml:"test,omitempty" json:"test,omitempty"` // none (default) | service_only | explicit_online
}

type suiteConfig struct {
	Repo           string            `yaml:"repo,omitempty" json:"repo,omitempty"`
	Path           string            `yaml:"path,omitempty" json:"path,omitempty"`
	Ref            string            `yaml:"ref,omitempty" json:"ref,omitempty"`
	Workdir        string            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Ecosystem      string            `yaml:"ecosystem,omitempty" json:"ecosystem,omitempty"`
	PackageManager string            `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
	Image          string            `yaml:"image,omitempty" json:"image,omitempty"`
	Runtime        string            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	AptPackages    []string          `yaml:"apt_packages,omitempty" json:"apt_packages,omitempty"`
	Services       []string          `yaml:"services,omitempty" json:"services,omitempty"`
	ShmSize        string            `yaml:"shm_size,omitempty" json:"shm_size,omitempty"`
	PidsLimit      int               `yaml:"pids_limit,omitempty" json:"pids_limit,omitempty"`
	Packages       []string          `yaml:"packages,omitempty" json:"packages,omitempty"`
	Gemfile        string            `yaml:"gemfile,omitempty" json:"gemfile,omitempty"`
	Setup          commandList       `yaml:"setup,omitempty" json:"setup,omitempty"`
	BeforeBuild    commandList       `yaml:"before_build,omitempty" json:"before_build,omitempty"`
	Build          commandList       `yaml:"build,omitempty" json:"build,omitempty"`
	BeforeTest     commandList       `yaml:"before_test,omitempty" json:"before_test,omitempty"`
	Test           commandList       `yaml:"test,omitempty" json:"test,omitempty"`
	AfterTest      commandList       `yaml:"after_test,omitempty" json:"after_test,omitempty"`
	Env            map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Timeout        string            `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Network        *networkPolicy    `yaml:"network,omitempty" json:"network,omitempty"`
	VerifyMode     string            `yaml:"verify_mode,omitempty" json:"verify_mode,omitempty"`
}

type inventoryConfig struct {
	File        string            `yaml:"file" json:"file"`
	EntriesPath string            `yaml:"entries_path,omitempty" json:"entries_path,omitempty"`
	Fields      map[string]string `yaml:"fields,omitempty" json:"fields,omitempty"`
	Defaults    *suiteConfig      `yaml:"defaults,omitempty" json:"defaults,omitempty"`
}

type sourceConfig struct {
	Name      string           `yaml:"name" json:"name"`
	Repo      string           `yaml:"repo,omitempty" json:"repo,omitempty"`
	Path      string           `yaml:"path,omitempty" json:"path,omitempty"`
	Ref       string           `yaml:"ref,omitempty" json:"ref,omitempty"`
	Kind      string           `yaml:"kind,omitempty" json:"kind,omitempty"` // auto | run_in_repo | inventory_yaml | inventory_json
	TestsDir  string           `yaml:"tests_dir,omitempty" json:"tests_dir,omitempty"`
	Include   []string         `yaml:"include,omitempty" json:"include,omitempty"`
	Exclude   []string         `yaml:"exclude,omitempty" json:"exclude,omitempty"`
	Overrides *suiteConfig     `yaml:"overrides,omitempty" json:"overrides,omitempty"`
	Inventory *inventoryConfig `yaml:"inventory,omitempty" json:"inventory,omitempty"`
}

type downstreamCIConfig struct {
	Version   int                    `yaml:"version" json:"version"`
	Ecosystem string                 `yaml:"ecosystem,omitempty" json:"ecosystem,omitempty"`
	Producer  *producerConfig        `yaml:"producer,omitempty" json:"producer,omitempty"`
	Suites    map[string]suiteConfig `yaml:"suites,omitempty" json:"suites,omitempty"`
	Sources   []sourceConfig         `yaml:"sources,omitempty" json:"sources,omitempty"`
}

func hasYAMLAnchorsOrMerge(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	if node.Anchor != "" || node.Kind == yaml.AliasNode || node.Tag == "!!merge" {
		return true
	}
	for _, child := range node.Content {
		if hasYAMLAnchorsOrMerge(child) {
			return true
		}
	}
	return false
}

func isDownstreamCIConfig(data []byte) bool {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false
	}
	root := documentMapping(&doc)
	if root == nil {
		return false
	}
	return mapLookup(root, "suites") != nil || mapLookup(root, "sources") != nil || mapLookup(root, "producer") != nil
}

func validateServiceRef(svc string) error {
	if slices.Contains(supportedPostgresServices, svc) || slices.Contains(supportedRedisServices, svc) {
		return nil
	}
	// Allow pinned image digests or explicit postgres/redis/valkey tags (e.g. postgres:16-alpine, postgres:16@sha256:...)
	low := strings.ToLower(strings.TrimSpace(svc))
	if low == "" || strings.ContainsAny(low, " \t\r\n") || strings.HasPrefix(low, "-") {
		return fmt.Errorf("invalid service image %q", svc)
	}
	base := path.Base(low)
	name, _, _ := strings.Cut(base, ":")
	name, _, _ = strings.Cut(name, "@")
	switch name {
	case "postgres", "redis", "valkey":
		return nil
	default:
		return fmt.Errorf("unsupported service %q; supported services are postgres, redis, and valkey", svc)
	}
}

func parseDownstreamCIConfig(data []byte) (downstreamCIConfig, error) {
	var cfg downstreamCIConfig
	if len(data) > 256<<10 {
		return cfg, errors.New("oversized Downstream CI config")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return cfg, fmt.Errorf("invalid config YAML: %w", err)
	}
	if hasYAMLAnchorsOrMerge(&doc) {
		return cfg, errors.New("YAML anchors, aliases, and merge keys are not supported")
	}
	loader, err := yaml.NewLoader(bytes.NewReader(data), yaml.WithKnownFields())
	if err != nil {
		return cfg, err
	}
	if err := loader.Load(&cfg); err != nil {
		return cfg, fmt.Errorf("invalid Downstream CI config: %w", err)
	}
	if loader.Load(new(yaml.Node)) != io.EOF {
		return cfg, errors.New("expected one YAML document")
	}
	if cfg.Version != 1 {
		return cfg, errors.New("expected version: 1")
	}
	if cfg.Ecosystem != "" && !supportedWorkerEcosystem(cfg.Ecosystem) {
		return cfg, fmt.Errorf("unsupported ecosystem %q", cfg.Ecosystem)
	}
	if len(cfg.Suites) == 0 && len(cfg.Sources) == 0 {
		return cfg, errors.New("config must declare at least one suite or source")
	}
	if cfg.Producer != nil {
		if err := validateAptList(cfg.Producer.AptPackages); err != nil {
			return cfg, err
		}
		if dir := cfg.Producer.Workdir; dir != "" && dir != "." && !safePath(dir) {
			return cfg, errors.New("producer workdir must be repository-relative")
		}
		if cfg.Producer.Timeout != "" {
			if _, err := parsePositiveDuration(cfg.Producer.Timeout); err != nil {
				return cfg, fmt.Errorf("producer timeout: %w", err)
			}
		}
	}
	for name, s := range cfg.Suites {
		if strings.TrimSpace(name) == "" {
			return cfg, errors.New("suite name cannot be empty")
		}
		if err := validateSuiteConfig(name, s, true); err != nil {
			return cfg, err
		}
	}
	seenSources := map[string]bool{}
	for i, src := range cfg.Sources {
		if strings.TrimSpace(src.Name) == "" {
			return cfg, fmt.Errorf("sources[%d]: name is required", i)
		}
		if seenSources[src.Name] {
			return cfg, fmt.Errorf("duplicate source name %q", src.Name)
		}
		seenSources[src.Name] = true
		if (src.Repo == "" && src.Path == "") || (src.Repo != "" && src.Path != "") {
			return cfg, fmt.Errorf("source %q: specify exactly one of repo or path", src.Name)
		}
		if src.Kind != "" && !slices.Contains([]string{"auto", "run_in_repo", "inventory_yaml", "inventory_json"}, src.Kind) {
			return cfg, fmt.Errorf("source %q: unsupported kind %q", src.Name, src.Kind)
		}
		if src.Overrides != nil {
			if err := validateSuiteConfig(src.Name+" overrides", *src.Overrides, false); err != nil {
				return cfg, err
			}
		}
		if src.Inventory != nil {
			if strings.TrimSpace(src.Inventory.File) == "" || !safePath(src.Inventory.File) {
				return cfg, fmt.Errorf("source %q: inventory.file must be a relative path", src.Name)
			}
			if src.Inventory.Defaults != nil {
				if err := validateSuiteConfig(src.Name+" inventory defaults", *src.Inventory.Defaults, false); err != nil {
					return cfg, err
				}
			}
		}
	}
	return cfg, nil
}

func validateAptList(pkgs []string) error {
	if len(pkgs) > 64 {
		return errors.New("expected at most 64 apt_packages")
	}
	seen := map[string]bool{}
	for _, pkg := range pkgs {
		if !recipeAptPkgRe.MatchString(pkg) || seen[pkg] {
			return fmt.Errorf("invalid or duplicate apt package %q", pkg)
		}
		seen[pkg] = true
	}
	return nil
}

func supportedWorkerEcosystem(eco string) bool {
	return eco == "npm" || eco == "ruby"
}

func validateSuiteConfig(name string, s suiteConfig, requireTarget bool) error {
	if s.Ecosystem != "" && !supportedWorkerEcosystem(s.Ecosystem) {
		return fmt.Errorf("suite %q: unsupported ecosystem %q", name, s.Ecosystem)
	}
	if requireTarget {
		if (s.Repo == "" && s.Path == "") || (s.Repo != "" && s.Path != "") {
			return fmt.Errorf("suite %q: specify exactly one of repo or path", name)
		}
	}
	if s.Workdir != "" && s.Workdir != "." && !safePath(s.Workdir) {
		return fmt.Errorf("suite %q: workdir must be repository-relative", name)
	}
	if s.Gemfile != "" && !safePath(s.Gemfile) {
		return fmt.Errorf("suite %q: gemfile must be repository-relative", name)
	}
	if s.PackageManager != "" && !slices.Contains([]string{"auto", "npm", "pnpm", "yarn", "bundler"}, s.PackageManager) {
		return fmt.Errorf("suite %q: unsupported package_manager %q", name, s.PackageManager)
	}
	if s.VerifyMode != "" && !slices.Contains([]string{"auto", "runtime_load", "build_artifact", "native_binary"}, s.VerifyMode) {
		return fmt.Errorf("suite %q: unsupported verify_mode %q", name, s.VerifyMode)
	}
	if s.Network != nil && s.Network.Test != "" && !slices.Contains([]string{"none", "service_only", "explicit_online"}, s.Network.Test) {
		return fmt.Errorf("suite %q: unsupported network.test %q", name, s.Network.Test)
	}
	if err := validateAptList(s.AptPackages); err != nil {
		return fmt.Errorf("suite %q: %w", name, err)
	}
	if len(s.Services) > 4 {
		return fmt.Errorf("suite %q: expected at most 4 services", name)
	}
	for _, svc := range s.Services {
		if err := validateServiceRef(svc); err != nil {
			return fmt.Errorf("suite %q: %w", name, err)
		}
	}
	if s.Timeout != "" {
		if _, err := parsePositiveDuration(s.Timeout); err != nil {
			return fmt.Errorf("suite %q: timeout: %w", name, err)
		}
	}
	if s.PidsLimit < 0 || s.PidsLimit > 8192 {
		return fmt.Errorf("suite %q: pids_limit must be between 0 and 8192", name)
	}
	return nil
}

func parsePositiveDuration(raw string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d <= 0 {
		return 0, errors.New("expected positive duration such as 10m or 300s")
	}
	return d, nil
}
