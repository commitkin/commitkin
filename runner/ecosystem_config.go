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
	ecosystemNameRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	ecosystemSuiteRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}$`)
	ecosystemMemRe         = regexp.MustCompile(`^[1-9][0-9]*[mMgG]$`)
	ecosystemEnvKeyRe      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	ecosystemRuntimeRe     = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
	ecosystemBrowserSet    = map[string]bool{"chromium": true, "firefox": true, "webkit": true}
	ecosystemPMSet         = map[string]bool{"npm": true, "pnpm": true, "yarn": true}
	ecosystemOverrideModes = map[string]bool{"": true, "dir": true, "pack": true, "verdaccio": true, "bundler_path": true}
	ecosystemPreviewModes  = map[string]bool{"": true, "url": true, "tarball_unpack": true}
)

// ecosystemConfig is the minimal, versioned producer manifest (ecosystem.yml).
// Original suite definitions (tests/*.ts, apps.yml, fixtures/*, helpers) remain
// the sole source of truth for what to run — no mirrored command catalogs.
type ecosystemConfig struct {
	Version        int                             `yaml:"version" json:"version"`
	Kind           string                          `yaml:"kind" json:"kind"`
	Name           string                          `yaml:"name" json:"name"`
	Adapter        string                          `yaml:"adapter,omitempty" json:"adapter,omitempty"`
	Source         *ecosystemSourceConfig          `yaml:"source,omitempty" json:"source,omitempty"`
	SuitesDir      string                          `yaml:"suites_dir,omitempty" json:"suites_dir,omitempty"`
	BuildsDir      string                          `yaml:"builds_dir,omitempty" json:"builds_dir,omitempty"`
	Producer       ecosystemProducerConfig         `yaml:"producer" json:"producer"`
	Defaults       ecosystemDefaults               `yaml:"defaults,omitempty" json:"defaults,omitempty"`
	Schedules      []ecosystemScheduleConfig       `yaml:"schedules,omitempty" json:"schedules,omitempty"`
	Notifications  *ecosystemNotificationsConfig   `yaml:"notifications,omitempty" json:"notifications,omitempty"`
	Suites         map[string]ecosystemSuiteConfig `yaml:"suites" json:"suites"`
	DisabledSuites []string                        `yaml:"disabled_suites,omitempty" json:"disabled_suites,omitempty"`
}

// ecosystemSourceConfig points Commitkin at an untouched upstream ecosystem CI
// repository (pinned by commit SHA) or local checkout directory.
type ecosystemSourceConfig struct {
	Repo string `yaml:"repo,omitempty" json:"repo,omitempty"`
	SHA  string `yaml:"sha,omitempty" json:"sha,omitempty"`
	Ref  string `yaml:"ref,omitempty" json:"ref,omitempty"`
	Dir  string `yaml:"dir,omitempty" json:"dir,omitempty"`
}

type ecosystemProducerConfig struct {
	Repo                         string            `yaml:"repo" json:"repo"`
	Ecosystem                    string            `yaml:"ecosystem" json:"ecosystem"`
	DefaultBranch                string            `yaml:"default_branch,omitempty" json:"default_branch,omitempty"`
	PrimaryPackages              []string          `yaml:"primary_packages,omitempty" json:"primary_packages,omitempty"`
	Packages                     map[string]string `yaml:"packages,omitempty" json:"packages,omitempty"`
	OptionalPackages             map[string]string `yaml:"optional_packages,omitempty" json:"optional_packages,omitempty"`
	PackagesDir                  string            `yaml:"packages_dir,omitempty" json:"packages_dir,omitempty"`
	InstallCommand               string            `yaml:"install_command,omitempty" json:"install_command,omitempty"`
	BuildCommands                []string          `yaml:"build_commands,omitempty" json:"build_commands,omitempty"`
	VerifyCommand                string            `yaml:"verify_command,omitempty" json:"verify_command,omitempty"`
	BuildEnv                     map[string]string `yaml:"build_env,omitempty" json:"build_env,omitempty"`
	OverrideMode                 string            `yaml:"override_mode,omitempty" json:"override_mode,omitempty"`
	PackForYarn                  bool              `yaml:"pack_for_yarn,omitempty" json:"pack_for_yarn,omitempty"`
	InjectDevDependencies        *bool             `yaml:"inject_dev_dependencies,omitempty" json:"inject_dev_dependencies,omitempty"`
	EnforcePnpmLockfileOverrides *bool             `yaml:"enforce_pnpm_lockfile_overrides,omitempty" json:"enforce_pnpm_lockfile_overrides,omitempty"`
	PreviewURL                   string            `yaml:"preview_url,omitempty" json:"preview_url,omitempty"`
	PreviewPackageURL            string            `yaml:"preview_package_url,omitempty" json:"preview_package_url,omitempty"`
	PreviewMode                  string            `yaml:"preview_mode,omitempty" json:"preview_mode,omitempty"`
	PreviewUnpackDir             string            `yaml:"preview_unpack_dir,omitempty" json:"preview_unpack_dir,omitempty"`
	PassthroughDepsFrom          string            `yaml:"passthrough_deps_from,omitempty" json:"passthrough_deps_from,omitempty"`
	AutoPassthroughDeps          []string          `yaml:"auto_passthrough_deps,omitempty" json:"auto_passthrough_deps,omitempty"`
	StaticOverrides              map[string]string `yaml:"static_overrides,omitempty" json:"static_overrides,omitempty"`
	ResolutionPins               []string          `yaml:"resolution_pins,omitempty" json:"resolution_pins,omitempty"`
	ResolutionPinAliases         map[string]string `yaml:"resolution_pin_aliases,omitempty" json:"resolution_pin_aliases,omitempty"`
	YarnPreapprove               []string          `yaml:"yarn_preapprove,omitempty" json:"yarn_preapprove,omitempty"`
	EcosystemCIEnv               string            `yaml:"ecosystem_ci_env,omitempty" json:"ecosystem_ci_env,omitempty"`
	PathOption                   string            `yaml:"path_option,omitempty" json:"path_option,omitempty"`
	MajorOption                  string            `yaml:"major_option,omitempty" json:"major_option,omitempty"`
	VersionOption                string            `yaml:"version_option,omitempty" json:"version_option,omitempty"`
	AfterInstallLines            map[string]string `yaml:"after_install_lines,omitempty" json:"after_install_lines,omitempty"`
	AfterInstallMajor            int               `yaml:"after_install_major,omitempty" json:"after_install_major,omitempty"`
	Manifest                     string            `yaml:"manifest,omitempty" json:"manifest,omitempty"`
}

type ecosystemDefaults struct {
	OS             string            `yaml:"os,omitempty" json:"os,omitempty"`
	Image          string            `yaml:"image,omitempty" json:"image,omitempty"`
	Runtime        string            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	AptPackages    []string          `yaml:"apt_packages,omitempty" json:"apt_packages,omitempty"`
	Command        string            `yaml:"command,omitempty" json:"command,omitempty"`
	VerifyCommand  string            `yaml:"verify_command,omitempty" json:"verify_command,omitempty"`
	TimeoutMinutes int               `yaml:"timeout_minutes,omitempty" json:"timeout_minutes,omitempty"`
	Memory         string            `yaml:"memory,omitempty" json:"memory,omitempty"`
	ShmSize        string            `yaml:"shm_size,omitempty" json:"shm_size,omitempty"`
	PidsLimit      int               `yaml:"pids_limit,omitempty" json:"pids_limit,omitempty"`
	CPUs           float64           `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	Mode           string            `yaml:"mode,omitempty" json:"mode,omitempty"`
	Env            map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

// ecosystemSuiteConfig carries scheduling/resource metadata for a suite.
// Module-backed suites reference <suites_dir>/<name>.ts; command-mode suites
// execute an original upstream helper/command in the same isolated runner.
type ecosystemSuiteConfig struct {
	Module                string                   `yaml:"module,omitempty" json:"module,omitempty"`
	Command               string                   `yaml:"command,omitempty" json:"command,omitempty"`
	VerifyCommand         string                   `yaml:"verify_command,omitempty" json:"verify_command,omitempty"`
	Repo                  string                   `yaml:"repo,omitempty" json:"repo,omitempty"`
	Revision              string                   `yaml:"revision,omitempty" json:"revision,omitempty"`
	Image                 string                   `yaml:"image,omitempty" json:"image,omitempty"`
	AptPackages           []string                 `yaml:"apt_packages,omitempty" json:"apt_packages,omitempty"`
	Runtime               string                   `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	TimeoutMinutes        int                      `yaml:"timeout_minutes,omitempty" json:"timeout_minutes,omitempty"`
	Memory                string                   `yaml:"memory,omitempty" json:"memory,omitempty"`
	ShmSize               string                   `yaml:"shm_size,omitempty" json:"shm_size,omitempty"`
	PidsLimit             int                      `yaml:"pids_limit,omitempty" json:"pids_limit,omitempty"`
	CPUs                  float64                  `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	Bulk                  *bool                    `yaml:"bulk,omitempty" json:"bulk,omitempty"`
	Selectable            *bool                    `yaml:"selectable,omitempty" json:"selectable,omitempty"`
	Browsers              []string                 `yaml:"browsers,omitempty" json:"browsers,omitempty"`
	Env                   map[string]string        `yaml:"env,omitempty" json:"env,omitempty"`
	Producer              *ecosystemProducerConfig `yaml:"producer,omitempty" json:"producer,omitempty"`
	ExpectedFailureReason string                   `yaml:"expected_failure_reason,omitempty" json:"expected_failure_reason,omitempty"`
	Notes                 string                   `yaml:"notes,omitempty" json:"notes,omitempty"`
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
	Name                  string                  `json:"name"`
	Module                string                  `json:"module,omitempty"`
	Command               string                  `json:"command,omitempty"`
	VerifyCommand         string                  `json:"verify_command,omitempty"`
	Repo                  string                  `json:"repo,omitempty"`
	Revision              string                  `json:"revision,omitempty"`
	Image                 string                  `json:"image,omitempty"`
	AptPackages           []string                `json:"apt_packages,omitempty"`
	Runtime               string                  `json:"runtime"`
	OS                    string                  `json:"os"`
	TimeoutMinutes        int                     `json:"timeout_minutes"`
	Memory                string                  `json:"memory"`
	ShmSize               string                  `json:"shm_size"`
	PidsLimit             int                     `json:"pids_limit"`
	CPUs                  float64                 `json:"cpus,omitempty"`
	Bulk                  bool                    `json:"bulk"`
	Selectable            bool                    `json:"selectable"`
	Browsers              []string                `json:"browsers,omitempty"`
	Env                   map[string]string       `json:"env,omitempty"`
	Producer              ecosystemProducerConfig `json:"producer"`
	ExpectedFailureReason string                  `json:"expected_failure_reason,omitempty"`
	Notes                 string                  `json:"notes,omitempty"`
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
	// Only verify local module files eagerly when the suite source is local.
	if cfg.Source == nil || cfg.Source.Repo == "" {
		baseDir := filepath.Dir(resolvedPath)
		if cfg.Source != nil && cfg.Source.Dir != "" {
			if filepath.IsAbs(cfg.Source.Dir) {
				baseDir = cfg.Source.Dir
			} else {
				baseDir = filepath.Join(baseDir, cfg.Source.Dir)
			}
		}
		if err := cfg.verifyModuleFilesExist(baseDir); err != nil {
			return nil, resolvedPath, "", fmt.Errorf("%s: %w", resolvedPath, err)
		}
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
	if c.Adapter != "" && !ecosystemNameRe.MatchString(c.Adapter) {
		addErr("adapter", "must match ^[a-z0-9][a-z0-9._-]{0,63}$")
	}
	if c.Source != nil {
		if c.Source.Repo != "" && c.Source.Dir != "" {
			addErr("source", "choose either source.repo or source.dir, not both")
		}
		if c.Source.Repo != "" && !validRepo(c.Source.Repo) {
			addErr("source.repo", fmt.Sprintf("invalid owner/repo %q", c.Source.Repo))
		}
		if c.Source.SHA != "" && (len(c.Source.SHA) != 40 || !isHex(c.Source.SHA)) {
			addErr("source.sha", "must be a 40-character commit SHA")
		}
	}
	if err := validateRelativeCleanPath(c.SuitesDir); err != nil {
		addErr("suites_dir", err.Error())
	}
	if err := validateRelativeCleanPath(c.BuildsDir); err != nil {
		addErr("builds_dir", err.Error())
	}
	validateProducerConfig("producer", c.Producer, addErr)

	if c.Defaults.Image != "" {
		validateImageRef("defaults.image", c.Defaults.Image, addErr)
	}
	validateAptPackages("defaults.apt_packages", c.Defaults.AptPackages, addErr)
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
		if !ecosystemSuiteRe.MatchString(name) || strings.HasSuffix(name, "/") || strings.Contains(name, "//") || validateRelativeCleanPath(name) != nil {
			addErr(prefix, "invalid suite name")
		}
		if s.Module != "" {
			if err := validateRelativeCleanPath(s.Module); err != nil {
				addErr(prefix+".module", err.Error())
			}
		}
		if s.Repo != "" && !validRepo(s.Repo) {
			addErr(prefix+".repo", fmt.Sprintf("invalid owner/repo %q", s.Repo))
		}
		if s.Revision != "" && (len(s.Revision) != 40 || !isHex(s.Revision)) {
			addErr(prefix+".revision", "must be a 40-character commit SHA")
		}
		if s.Image != "" {
			validateImageRef(prefix+".image", s.Image, addErr)
		}
		validateAptPackages(prefix+".apt_packages", s.AptPackages, addErr)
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
		if s.Producer != nil {
			merged := mergeProducerConfig(c.Producer, *s.Producer)
			validateProducerConfig(prefix+".producer", merged, addErr)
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

func validateProducerConfig(prefix string, p ecosystemProducerConfig, addErr func(string, string)) {
	if !validRepo(p.Repo) {
		addErr(prefix+".repo", fmt.Sprintf("invalid owner/repo %q", p.Repo))
	}
	if !slices.Contains([]string{"npm", "python", "php", "go", "rust", "ruby"}, p.Ecosystem) {
		addErr(prefix+".ecosystem", fmt.Sprintf("unsupported ecosystem %q", p.Ecosystem))
	}
	if !ecosystemOverrideModes[p.OverrideMode] {
		addErr(prefix+".override_mode", fmt.Sprintf("unsupported override_mode %q", p.OverrideMode))
	}
	if !ecosystemPreviewModes[p.PreviewMode] {
		addErr(prefix+".preview_mode", fmt.Sprintf("unsupported preview_mode %q", p.PreviewMode))
	}
	if p.PackagesDir != "" {
		if err := validateRelativeCleanPath(p.PackagesDir); err != nil {
			addErr(prefix+".packages_dir", err.Error())
		}
	}
	if p.PassthroughDepsFrom != "" {
		if err := validateRelativeCleanPath(p.PassthroughDepsFrom); err != nil {
			addErr(prefix+".passthrough_deps_from", err.Error())
		}
	}
	if p.PreviewUnpackDir != "" {
		if err := validateRelativeCleanPath(p.PreviewUnpackDir); err != nil {
			addErr(prefix+".preview_unpack_dir", err.Error())
		}
	}
	if p.Manifest != "" {
		if err := validateRelativeCleanPath(p.Manifest); err != nil {
			addErr(prefix+".manifest", err.Error())
		}
	}
	for name, rel := range p.Packages {
		if err := validateRelativeCleanPath(rel); err != nil {
			addErr(prefix+".packages."+name, err.Error())
		}
	}
	for name, rel := range p.OptionalPackages {
		if err := validateRelativeCleanPath(rel); err != nil {
			addErr(prefix+".optional_packages."+name, err.Error())
		}
	}
	validateEnvMap(prefix+".build_env", p.BuildEnv, addErr)
}

func validateImageRef(prefix, ref string, addErr func(string, string)) {
	if strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\r\n\x00") {
		addErr(prefix, fmt.Sprintf("invalid container image %q", ref))
	}
}

func validateAptPackages(prefix string, pkgs []string, addErr func(string, string)) {
	if len(pkgs) > 32 {
		addErr(prefix, "expected at most 32 apt packages")
		return
	}
	seen := make(map[string]bool, len(pkgs))
	for _, pkg := range pkgs {
		if !recipeAptPkgRe.MatchString(pkg) || seen[pkg] {
			addErr(prefix, fmt.Sprintf("invalid or duplicate apt package %q", pkg))
		}
		seen[pkg] = true
	}
}

func mergeProducerConfig(base, override ecosystemProducerConfig) ecosystemProducerConfig {
	out := base
	if override.Repo != "" {
		out.Repo = override.Repo
	}
	if override.Ecosystem != "" {
		out.Ecosystem = override.Ecosystem
	}
	if override.DefaultBranch != "" {
		out.DefaultBranch = override.DefaultBranch
	}
	if len(override.PrimaryPackages) > 0 {
		out.PrimaryPackages = slices.Clone(override.PrimaryPackages)
	}
	if len(override.Packages) > 0 {
		out.Packages = maps.Clone(override.Packages)
	}
	if len(override.OptionalPackages) > 0 {
		out.OptionalPackages = maps.Clone(override.OptionalPackages)
	}
	if override.PackagesDir != "" {
		out.PackagesDir = override.PackagesDir
	}
	if override.InstallCommand != "" {
		out.InstallCommand = override.InstallCommand
	}
	if len(override.BuildCommands) > 0 {
		out.BuildCommands = slices.Clone(override.BuildCommands)
	}
	if override.VerifyCommand != "" {
		out.VerifyCommand = override.VerifyCommand
	}
	if len(override.BuildEnv) > 0 {
		out.BuildEnv = maps.Clone(override.BuildEnv)
	}
	if override.OverrideMode != "" {
		out.OverrideMode = override.OverrideMode
	}
	if override.PackForYarn {
		out.PackForYarn = true
	}
	if override.InjectDevDependencies != nil {
		out.InjectDevDependencies = override.InjectDevDependencies
	}
	if override.EnforcePnpmLockfileOverrides != nil {
		out.EnforcePnpmLockfileOverrides = override.EnforcePnpmLockfileOverrides
	}
	if override.PreviewURL != "" {
		out.PreviewURL = override.PreviewURL
	}
	if override.PreviewPackageURL != "" {
		out.PreviewPackageURL = override.PreviewPackageURL
	}
	if override.PreviewMode != "" {
		out.PreviewMode = override.PreviewMode
	}
	if override.PreviewUnpackDir != "" {
		out.PreviewUnpackDir = override.PreviewUnpackDir
	}
	if override.PassthroughDepsFrom != "" {
		out.PassthroughDepsFrom = override.PassthroughDepsFrom
	}
	if len(override.AutoPassthroughDeps) > 0 {
		out.AutoPassthroughDeps = slices.Clone(override.AutoPassthroughDeps)
	}
	if len(override.StaticOverrides) > 0 {
		out.StaticOverrides = maps.Clone(override.StaticOverrides)
	}
	if len(override.ResolutionPins) > 0 {
		out.ResolutionPins = slices.Clone(override.ResolutionPins)
	}
	if len(override.ResolutionPinAliases) > 0 {
		out.ResolutionPinAliases = maps.Clone(override.ResolutionPinAliases)
	}
	if len(override.YarnPreapprove) > 0 {
		out.YarnPreapprove = slices.Clone(override.YarnPreapprove)
	}
	if override.EcosystemCIEnv != "" {
		out.EcosystemCIEnv = override.EcosystemCIEnv
	}
	if override.PathOption != "" {
		out.PathOption = override.PathOption
	}
	if override.MajorOption != "" {
		out.MajorOption = override.MajorOption
	}
	if override.VersionOption != "" {
		out.VersionOption = override.VersionOption
	}
	if len(override.AfterInstallLines) > 0 {
		out.AfterInstallLines = maps.Clone(override.AfterInstallLines)
	}
	if override.AfterInstallMajor > 0 {
		out.AfterInstallMajor = override.AfterInstallMajor
	}
	if override.Manifest != "" {
		out.Manifest = override.Manifest
	}
	return out
}

func (c *ecosystemConfig) suiteCommand(name string) string {
	s := c.Suites[name]
	if s.Command != "" {
		return s.Command
	}
	if s.Module != "" {
		return ""
	}
	return c.Defaults.Command
}

func (c *ecosystemConfig) suiteModulePath(name string) string {
	s := c.Suites[name]
	if s.Module != "" {
		return s.Module
	}
	if c.suiteCommand(name) != "" {
		return ""
	}
	return path.Join(c.SuitesDir, name+".ts")
}

func (c *ecosystemConfig) verifyModuleFilesExist(baseDir string) error {
	var missing []string
	for _, name := range c.suiteNames() {
		modRel := c.suiteModulePath(name)
		if modRel == "" {
			continue
		}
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
	image := s.Image
	if image == "" {
		image = c.Defaults.Image
	}
	apt := make([]string, 0, len(c.Defaults.AptPackages)+len(s.AptPackages))
	for _, pkg := range append(slices.Clone(c.Defaults.AptPackages), s.AptPackages...) {
		if !slices.Contains(apt, pkg) {
			apt = append(apt, pkg)
		}
	}
	cmd := c.suiteCommand(name)
	verifyCmd := s.VerifyCommand
	if verifyCmd == "" {
		verifyCmd = c.Defaults.VerifyCommand
	}
	producer := c.Producer
	if s.Producer != nil {
		producer = mergeProducerConfig(c.Producer, *s.Producer)
	}

	return resolvedSuite{
		Name:                  name,
		Module:                c.suiteModulePath(name),
		Command:               cmd,
		VerifyCommand:         verifyCmd,
		Repo:                  s.Repo,
		Revision:              s.Revision,
		Image:                 image,
		AptPackages:           apt,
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
		Producer:              producer,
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
