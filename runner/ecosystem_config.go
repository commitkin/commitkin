package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

const ecosystemConfigFile = "ecosystem.yml"

var (
	ecosystemNameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	ecosystemSuiteRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	ecosystemMemRe      = regexp.MustCompile(`^[1-9][0-9]*[mMgG]$`)
	ecosystemEnvKeyRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	ecosystemRuntimeRe  = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
	ecosystemBrowserSet = map[string]bool{"chromium": true, "firefox": true, "webkit": true}
	ecosystemPMSet      = map[string]bool{"npm": true, "pnpm": true, "yarn": true}
	ecosystemAdapterSet = map[string]bool{"svelte": true, "vitest": true, "vite": true, "vue": true, "nuxt": true}
)

// ecosystemConfig is the minimal, versioned producer manifest (ecosystem.yml).
// For module-backed suites (tests/*.ts), the TypeScript suite files remain the
// sole source of truth for commands, overrides, and hooks — no second catalog.
type ecosystemConfig struct {
	Version        int                             `yaml:"version" json:"version"`
	Kind           string                          `yaml:"kind" json:"kind"`
	Name           string                          `yaml:"name" json:"name"`
	Adapter        string                          `yaml:"adapter" json:"adapter"`
	SuitesDir      string                          `yaml:"suites_dir,omitempty" json:"suites_dir,omitempty"`
	BuildsDir      string                          `yaml:"builds_dir,omitempty" json:"builds_dir,omitempty"`
	Producer       ecosystemProducerConfig         `yaml:"producer" json:"producer"`
	Defaults       ecosystemDefaults               `yaml:"defaults,omitempty" json:"defaults,omitempty"`
	Schedules      []ecosystemScheduleConfig       `yaml:"schedules,omitempty" json:"schedules,omitempty"`
	Notifications  *ecosystemNotificationsConfig   `yaml:"notifications,omitempty" json:"notifications,omitempty"`
	Suites         map[string]ecosystemSuiteConfig `yaml:"suites" json:"suites"`
	DisabledSuites []string                        `yaml:"disabled_suites,omitempty" json:"disabled_suites,omitempty"`
}

type ecosystemProducerConfig struct {
	Repo          string `yaml:"repo" json:"repo"`
	Ecosystem     string `yaml:"ecosystem" json:"ecosystem"`
	DefaultBranch string `yaml:"default_branch,omitempty" json:"default_branch,omitempty"`
}

type ecosystemDefaults struct {
	OS             string            `yaml:"os,omitempty" json:"os,omitempty"`
	Runtime        string            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	TimeoutMinutes int               `yaml:"timeout_minutes,omitempty" json:"timeout_minutes,omitempty"`
	Memory         string            `yaml:"memory,omitempty" json:"memory,omitempty"`
	ShmSize        string            `yaml:"shm_size,omitempty" json:"shm_size,omitempty"`
	PidsLimit      int               `yaml:"pids_limit,omitempty" json:"pids_limit,omitempty"`
	CPUs           float64           `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	Mode           string            `yaml:"mode,omitempty" json:"mode,omitempty"`
	Env            map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

// ecosystemSuiteConfig carries ONLY workflow/scheduling/resource metadata for a
// suite whose executable definition lives in <suites_dir>/<name>.ts.
type ecosystemSuiteConfig struct {
	Module                string            `yaml:"module,omitempty" json:"module,omitempty"`
	Runtime               string            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	TimeoutMinutes        int               `yaml:"timeout_minutes,omitempty" json:"timeout_minutes,omitempty"`
	Memory                string            `yaml:"memory,omitempty" json:"memory,omitempty"`
	ShmSize               string            `yaml:"shm_size,omitempty" json:"shm_size,omitempty"`
	PidsLimit             int               `yaml:"pids_limit,omitempty" json:"pids_limit,omitempty"`
	CPUs                  float64           `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	Bulk                  *bool             `yaml:"bulk,omitempty" json:"bulk,omitempty"`
	Selectable            *bool             `yaml:"selectable,omitempty" json:"selectable,omitempty"`
	Browsers              []string          `yaml:"browsers,omitempty" json:"browsers,omitempty"`
	Env                   map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	ExpectedFailureReason string            `yaml:"expected_failure_reason,omitempty" json:"expected_failure_reason,omitempty"`
	Notes                 string            `yaml:"notes,omitempty" json:"notes,omitempty"`
}

type ecosystemScheduleConfig struct {
	Name        string   `yaml:"name,omitempty" json:"name,omitempty"`
	Cron        string   `yaml:"cron" json:"cron"`
	Timezone    string   `yaml:"timezone,omitempty" json:"timezone,omitempty"`
	Branch      string   `yaml:"branch,omitempty" json:"branch,omitempty"`
	RolldownRef string   `yaml:"rolldown_ref,omitempty" json:"rolldown_ref,omitempty"`
	Enabled     bool     `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Mode        string   `yaml:"mode,omitempty" json:"mode,omitempty"`
	Suites      []string `yaml:"suites,omitempty" json:"suites,omitempty"`
}

type ecosystemNotificationsConfig struct {
	Discord   *ecosystemDiscordConfig   `yaml:"discord,omitempty" json:"discord,omitempty"`
	PRComment *ecosystemPRCommentConfig `yaml:"pr_comment,omitempty" json:"pr_comment,omitempty"`
}

type ecosystemDiscordConfig struct {
	WebhookURLEnv string `yaml:"webhook_url_env,omitempty" json:"webhook_url_env,omitempty"`
	Username      string `yaml:"username,omitempty" json:"username,omitempty"`
	AvatarURL     string `yaml:"avatar_url,omitempty" json:"avatar_url,omitempty"`
}

type ecosystemPRCommentConfig struct {
	CompareWorkflow  string `yaml:"compare_workflow,omitempty" json:"compare_workflow,omitempty"`
	CompareJobPrefix string `yaml:"compare_job_prefix,omitempty" json:"compare_job_prefix,omitempty"`
}

type ecosystemOverrideValue struct {
	Bool   *bool  `json:"bool,omitempty"`
	String string `json:"string,omitempty"`
}

func (v ecosystemOverrideValue) IsTrue() bool  { return v.Bool != nil && *v.Bool }
func (v ecosystemOverrideValue) IsFalse() bool { return v.Bool != nil && !*v.Bool }
func (v ecosystemOverrideValue) IsEmpty() bool { return v.Bool == nil && v.String == "" }

func overrideBool(b bool) ecosystemOverrideValue { return ecosystemOverrideValue{Bool: &b} }
func overrideStr(s string) ecosystemOverrideValue {
	return ecosystemOverrideValue{String: s}
}

func (v *ecosystemOverrideValue) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return errors.New("override value must be a boolean or string")
	}
	switch node.Tag {
	case "!!bool":
		b, err := strconv.ParseBool(node.Value)
		if err != nil {
			return err
		}
		v.Bool = &b
		v.String = ""
		return nil
	case "!!str":
		v.Bool = nil
		v.String = node.Value
		return nil
	default:
		return fmt.Errorf("override value must be a boolean or string, got %s", node.Tag)
	}
}

func (v ecosystemOverrideValue) MarshalYAML() (any, error) {
	if v.Bool != nil {
		return *v.Bool, nil
	}
	return v.String, nil
}

type resolvedSuite struct {
	Name                  string            `json:"name"`
	Module                string            `json:"module"`
	Runtime               string            `json:"runtime"`
	OS                    string            `json:"os"`
	TimeoutMinutes        int               `json:"timeout_minutes"`
	Memory                string            `json:"memory"`
	ShmSize               string            `json:"shm_size"`
	PidsLimit             int               `json:"pids_limit"`
	CPUs                  float64           `json:"cpus,omitempty"`
	Bulk                  bool              `json:"bulk"`
	Selectable            bool              `json:"selectable"`
	Browsers              []string          `json:"browsers,omitempty"`
	Env                   map[string]string `json:"env,omitempty"`
	ExpectedFailureReason string            `json:"expected_failure_reason,omitempty"`
	Notes                 string            `json:"notes,omitempty"`
}

type ecosystemPlan struct {
	Version        int             `json:"version"`
	Name           string          `json:"name"`
	Adapter        string          `json:"adapter"`
	ConfigPath     string          `json:"config_path,omitempty"`
	ConfigSHA256   string          `json:"config_sha256"`
	ProducerRepo   string          `json:"producer_repo"`
	Ecosystem      string          `json:"ecosystem"`
	SuitesDir      string          `json:"suites_dir"`
	BuildsDir      string          `json:"builds_dir"`
	BulkCount      int             `json:"bulk_count"`
	Selectable     int             `json:"selectable_count"`
	DisabledSuites []string        `json:"disabled_suites,omitempty"`
	Suites         []resolvedSuite `json:"suites"`
}

func loadEcosystemConfig(configPath string) (*ecosystemConfig, string, string, error) {
	resolvedPath, err := findEcosystemConfigPath(configPath)
	if err != nil {
		return nil, "", "", err
	}
	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return nil, "", "", fmt.Errorf("read ecosystem config %s: %w", resolvedPath, err)
	}
	cfg, digest, err := parseEcosystemConfig(data)
	if err != nil {
		return nil, resolvedPath, "", fmt.Errorf("%s: %w", resolvedPath, err)
	}
	if err := cfg.verifyModuleFilesExist(filepath.Dir(resolvedPath)); err != nil {
		return nil, resolvedPath, "", fmt.Errorf("%s: %w", resolvedPath, err)
	}
	return cfg, resolvedPath, digest, nil
}

func findEcosystemConfigPath(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if st, err := os.Stat(abs); err == nil {
			if st.IsDir() {
				cand := filepath.Join(abs, ecosystemConfigFile)
				if fileExists(cand) {
					return cand, nil
				}
			} else {
				return abs, nil
			}
		}
		return "", fmt.Errorf("ecosystem config not found: %s", explicit)
	}
	candidates := []string{
		ecosystemConfigFile,
		"commitkin.ecosystem.yml",
		filepath.Join(".commitkin", "ecosystem.yml"),
		filepath.Join("ecosystems", "svelte", ecosystemConfigFile),
	}
	for _, c := range candidates {
		if fileExists(c) {
			abs, err := filepath.Abs(c)
			if err == nil {
				return abs, nil
			}
			return c, nil
		}
	}
	return "", fmt.Errorf("no ecosystem config found (checked %s, .commitkin/ecosystem.yml); pass --config PATH", ecosystemConfigFile)
}

func parseEcosystemConfig(data []byte) (*ecosystemConfig, string, error) {
	if len(data) == 0 {
		return nil, "", errors.New("ecosystem config is empty")
	}
	if len(data) > 2<<20 {
		return nil, "", errors.New("ecosystem config exceeds 2 MiB limit")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, "", fmt.Errorf("invalid YAML: %w", err)
	}
	if err := rejectYAMLAliases(&doc); err != nil {
		return nil, "", err
	}
	var cfg ecosystemConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, "", fmt.Errorf("decode ecosystem config: %w", err)
	}
	if cfg.SuitesDir == "" {
		cfg.SuitesDir = "tests"
	}
	if cfg.BuildsDir == "" {
		cfg.BuildsDir = "builds"
	}
	if err := cfg.validate(); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	return &cfg, hex.EncodeToString(sum[:]), nil
}

func rejectYAMLAliases(node *yaml.Node) error {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.AliasNode {
		return errors.New("YAML aliases are not allowed in ecosystem config")
	}
	if node.Tag == "!!merge" {
		return errors.New("YAML merge keys are not allowed in ecosystem config")
	}
	for _, child := range node.Content {
		if err := rejectYAMLAliases(child); err != nil {
			return err
		}
	}
	return nil
}

func (c *ecosystemConfig) validate() error {
	var errs []string
	addErr := func(fieldPath, msg string) {
		errs = append(errs, fmt.Sprintf("%s: %s", fieldPath, msg))
	}

	if c.Version != 1 {
		addErr("version", "must be 1")
	}
	if c.Kind != "" && c.Kind != "ecosystem" {
		addErr("kind", "must be \"ecosystem\"")
	}
	if c.Name == "" || !ecosystemNameRe.MatchString(c.Name) {
		addErr("name", "must match ^[a-z0-9][a-z0-9._-]{0,63}$")
	}
	if !ecosystemAdapterSet[c.Adapter] {
		addErr("adapter", fmt.Sprintf("unsupported adapter %q (supported: svelte, vitest, vite, vue, nuxt)", c.Adapter))
	}
	if err := validateRelativeCleanPath(c.SuitesDir); err != nil {
		addErr("suites_dir", err.Error())
	}
	if err := validateRelativeCleanPath(c.BuildsDir); err != nil {
		addErr("builds_dir", err.Error())
	}
	if !validRepo(c.Producer.Repo) {
		addErr("producer.repo", fmt.Sprintf("invalid owner/repo %q", c.Producer.Repo))
	}
	if !slices.Contains([]string{"npm", "python", "php", "go", "rust", "ruby"}, c.Producer.Ecosystem) {
		addErr("producer.ecosystem", fmt.Sprintf("unsupported ecosystem %q", c.Producer.Ecosystem))
	}

	if c.Defaults.Runtime != "" && !ecosystemRuntimeRe.MatchString(c.Defaults.Runtime) {
		addErr("defaults.runtime", fmt.Sprintf("invalid runtime version %q", c.Defaults.Runtime))
	}
	if c.Defaults.TimeoutMinutes < 0 || c.Defaults.TimeoutMinutes > 240 {
		addErr("defaults.timeout_minutes", "must be between 1 and 240")
	}
	if c.Defaults.Memory != "" && !ecosystemMemRe.MatchString(c.Defaults.Memory) {
		addErr("defaults.memory", fmt.Sprintf("invalid memory limit %q", c.Defaults.Memory))
	}
	if c.Defaults.ShmSize != "" && !ecosystemMemRe.MatchString(c.Defaults.ShmSize) {
		addErr("defaults.shm_size", fmt.Sprintf("invalid shm_size %q", c.Defaults.ShmSize))
	}
	if c.Defaults.Mode != "" && c.Defaults.Mode != "single" && c.Defaults.Mode != "differential" {
		addErr("defaults.mode", "must be \"single\" or \"differential\"")
	}
	validateEnvMap("defaults.env", c.Defaults.Env, addErr)

	if len(c.Suites) == 0 {
		addErr("suites", "must define at least one suite")
	}
	for name, s := range c.Suites {
		prefix := "suites." + name
		if !ecosystemSuiteRe.MatchString(name) {
			addErr(prefix, "invalid suite name")
		}
		if s.Module != "" {
			if err := validateRelativeCleanPath(s.Module); err != nil {
				addErr(prefix+".module", err.Error())
			}
		}
		if s.Runtime != "" && !ecosystemRuntimeRe.MatchString(s.Runtime) {
			addErr(prefix+".runtime", fmt.Sprintf("invalid runtime version %q", s.Runtime))
		}
		if s.TimeoutMinutes < 0 || s.TimeoutMinutes > 240 {
			addErr(prefix+".timeout_minutes", "must be between 1 and 240")
		}
		if s.Memory != "" && !ecosystemMemRe.MatchString(s.Memory) {
			addErr(prefix+".memory", fmt.Sprintf("invalid memory limit %q", s.Memory))
		}
		if s.ShmSize != "" && !ecosystemMemRe.MatchString(s.ShmSize) {
			addErr(prefix+".shm_size", fmt.Sprintf("invalid shm_size %q", s.ShmSize))
		}
		validateEnvMap(prefix+".env", s.Env, addErr)
		validateBrowsers(prefix+".browsers", s.Browsers, addErr)
	}

	for i, sc := range c.Schedules {
		prefix := fmt.Sprintf("schedules[%d]", i)
		if len(strings.Fields(sc.Cron)) != 5 {
			addErr(prefix+".cron", "must be a 5-field cron expression")
		}
		if sc.Mode != "" && sc.Mode != "single" && sc.Mode != "differential" {
			addErr(prefix+".mode", "must be \"single\" or \"differential\"")
		}
		for _, sn := range sc.Suites {
			if _, ok := c.Suites[sn]; !ok {
				addErr(prefix+".suites", fmt.Sprintf("unknown suite %q", sn))
			}
		}
	}

	if len(errs) > 0 {
		slices.Sort(errs)
		return fmt.Errorf("invalid ecosystem config:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

func (c *ecosystemConfig) suiteModulePath(name string) string {
	s := c.Suites[name]
	if s.Module != "" {
		return s.Module
	}
	return path.Join(c.SuitesDir, name+".ts")
}

func (c *ecosystemConfig) verifyModuleFilesExist(baseDir string) error {
	var missing []string
	for _, name := range c.suiteNames() {
		modRel := c.suiteModulePath(name)
		if !fileExists(filepath.Join(baseDir, filepath.FromSlash(modRel))) {
			missing = append(missing, modRel)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing suite module file(s): %s", strings.Join(missing, ", "))
	}
	return nil
}

func validateRelativeCleanPath(p string) error {
	if p == "" || p == "." {
		return nil
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsAny(p, "\r\n\x00") {
		return fmt.Errorf("path %q must be a clean repo-relative path", p)
	}
	clean := path.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("path %q escapes repository root", p)
	}
	return nil
}

func validateEnvMap(prefix string, env map[string]string, addErr func(string, string)) {
	for k, v := range env {
		if !ecosystemEnvKeyRe.MatchString(k) {
			addErr(prefix+"."+k, "invalid environment variable name")
		}
		if strings.ContainsAny(v, "\x00") {
			addErr(prefix+"."+k, "contains NUL byte")
		}
	}
}

func validateBrowsers(prefix string, browsers []string, addErr func(string, string)) {
	for _, b := range browsers {
		if !ecosystemBrowserSet[b] {
			addErr(prefix, fmt.Sprintf("unsupported browser %q (supported: chromium, firefox, webkit)", b))
		}
	}
}

func (c *ecosystemConfig) suiteNames() []string {
	names := make([]string, 0, len(c.Suites))
	for name := range c.Suites {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (c *ecosystemConfig) bulkSuiteNames() []string {
	var names []string
	for _, name := range c.suiteNames() {
		s := c.Suites[name]
		if s.Bulk == nil || *s.Bulk {
			names = append(names, name)
		}
	}
	return names
}

func (c *ecosystemConfig) selectSuites(requested []string, bulkOnly bool) ([]string, error) {
	available := c.suiteNames()
	if len(requested) == 0 {
		if bulkOnly {
			return c.bulkSuiteNames(), nil
		}
		return available, nil
	}
	var out []string
	var invalid []string
	seen := map[string]bool{}
	for _, name := range requested {
		name = strings.TrimSpace(name)
		if name == "" || name == "-" {
			if bulkOnly {
				return c.bulkSuiteNames(), nil
			}
			return available, nil
		}
		if _, ok := c.Suites[name]; !ok {
			invalid = append(invalid, name)
			continue
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(invalid) > 0 {
		return nil, fmt.Errorf("unknown suite(s): %s (available: %s)", strings.Join(invalid, ", "), strings.Join(available, ", "))
	}
	return out, nil
}

func (c *ecosystemConfig) resolveSuite(name string) (resolvedSuite, error) {
	s, ok := c.Suites[name]
	if !ok {
		return resolvedSuite{}, fmt.Errorf("unknown suite %q", name)
	}
	env := make(map[string]string, len(c.Defaults.Env)+len(s.Env))
	maps.Copy(env, c.Defaults.Env)
	maps.Copy(env, s.Env)

	osName := c.Defaults.OS
	if osName == "" {
		osName = "ubuntu-24.04"
	}
	rt := s.Runtime
	if rt == "" {
		rt = c.Defaults.Runtime
	}
	if rt == "" {
		rt = "26"
	}
	timeout := s.TimeoutMinutes
	if timeout == 0 {
		timeout = c.Defaults.TimeoutMinutes
	}
	if timeout == 0 {
		timeout = 30
	}
	memory := s.Memory
	if memory == "" {
		memory = c.Defaults.Memory
	}
	if memory == "" {
		memory = "8g"
	}
	shm := s.ShmSize
	if shm == "" {
		shm = c.Defaults.ShmSize
	}
	if shm == "" {
		shm = "2g"
	}
	pids := s.PidsLimit
	if pids == 0 {
		pids = c.Defaults.PidsLimit
	}
	if pids == 0 {
		pids = 2048
	}
	cpus := s.CPUs
	if cpus == 0 {
		cpus = c.Defaults.CPUs
	}
	bulk := s.Bulk == nil || *s.Bulk
	selectable := s.Selectable == nil || *s.Selectable

	return resolvedSuite{
		Name:                  name,
		Module:                c.suiteModulePath(name),
		Runtime:               rt,
		OS:                    osName,
		TimeoutMinutes:        timeout,
		Memory:                memory,
		ShmSize:               shm,
		PidsLimit:             pids,
		CPUs:                  cpus,
		Bulk:                  bulk,
		Selectable:            selectable,
		Browsers:              slices.Clone(s.Browsers),
		Env:                   env,
		ExpectedFailureReason: s.ExpectedFailureReason,
		Notes:                 s.Notes,
	}, nil
}

func (c *ecosystemConfig) buildPlan(configPath, configDigest string, requested []string, bulkOnly bool) (ecosystemPlan, error) {
	selected, err := c.selectSuites(requested, bulkOnly)
	if err != nil {
		return ecosystemPlan{}, err
	}
	suites := make([]resolvedSuite, 0, len(selected))
	bulkCount := 0
	selectableCount := 0
	for _, name := range selected {
		rs, err := c.resolveSuite(name)
		if err != nil {
			return ecosystemPlan{}, err
		}
		if rs.Bulk {
			bulkCount++
		}
		if rs.Selectable {
			selectableCount++
		}
		suites = append(suites, rs)
	}
	return ecosystemPlan{
		Version:        1,
		Name:           c.Name,
		Adapter:        c.Adapter,
		ConfigPath:     configPath,
		ConfigSHA256:   configDigest,
		ProducerRepo:   c.Producer.Repo,
		Ecosystem:      c.Producer.Ecosystem,
		SuitesDir:      c.SuitesDir,
		BuildsDir:      c.BuildsDir,
		BulkCount:      bulkCount,
		Selectable:     selectableCount,
		DisabledSuites: slices.Clone(c.DisabledSuites),
		Suites:         suites,
	}, nil
}
