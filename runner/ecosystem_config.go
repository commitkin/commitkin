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

const ecosystemConfigFile = "commitkin.ecosystem.yml"

var (
	ecosystemNameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	ecosystemSuiteRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	ecosystemMemRe      = regexp.MustCompile(`^[1-9][0-9]*[mMgG]$`)
	ecosystemEnvKeyRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	ecosystemRuntimeRe  = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
	ecosystemBrowserSet = map[string]bool{"chromium": true, "firefox": true, "webkit": true}
	ecosystemPMSet      = map[string]bool{"npm": true, "pnpm": true, "yarn": true}
)

// ecosystemConfig is the versioned declarative configuration for a producer's
// downstream ecosystem CI matrix (commitkin.ecosystem.yml).
type ecosystemConfig struct {
	Version       int                             `yaml:"version" json:"version"`
	Kind          string                          `yaml:"kind" json:"kind"`
	Name          string                          `yaml:"name" json:"name"`
	Producer      ecosystemProducerConfig         `yaml:"producer" json:"producer"`
	Companions    map[string]ecosystemCompanion   `yaml:"companions,omitempty" json:"companions,omitempty"`
	Defaults      ecosystemDefaults               `yaml:"defaults,omitempty" json:"defaults,omitempty"`
	Schedule      *ecosystemScheduleConfig        `yaml:"schedule,omitempty" json:"schedule,omitempty"`
	Notifications *ecosystemNotificationsConfig   `yaml:"notifications,omitempty" json:"notifications,omitempty"`
	Suites        map[string]ecosystemSuiteConfig `yaml:"suites" json:"suites"`
}

type ecosystemProducerConfig struct {
	Repo              string                       `yaml:"repo" json:"repo"`
	Ecosystem         string                       `yaml:"ecosystem" json:"ecosystem"`
	DefaultBranch     string                       `yaml:"default_branch,omitempty" json:"default_branch,omitempty"`
	ExpectedRootName  string                       `yaml:"expected_root_name,omitempty" json:"expected_root_name,omitempty"`
	Packages          []ecosystemPackageRef        `yaml:"packages" json:"packages"`
	Build             ecosystemProducerBuild       `yaml:"build,omitempty" json:"build,omitempty"`
	ArtifactProviders []ecosystemArtifactProvider  `yaml:"artifact_providers,omitempty" json:"artifact_providers,omitempty"`
	PackageManager    ecosystemPackageManagerHints `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
}

type ecosystemPackageRef struct {
	Name string `yaml:"name" json:"name"`
	Dir  string `yaml:"dir" json:"dir"`
}

type ecosystemProducerBuild struct {
	PackageManager string            `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
	Workdir        string            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Install        []string          `yaml:"install,omitempty" json:"install,omitempty"`
	Commands       []string          `yaml:"commands,omitempty" json:"commands,omitempty"`
	VerifyCommands []string          `yaml:"verify_commands,omitempty" json:"verify_commands,omitempty"`
	Env            map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

type ecosystemArtifactProvider struct {
	Type                    string `yaml:"type" json:"type"`
	Name                    string `yaml:"name,omitempty" json:"name,omitempty"`
	URLTemplate             string `yaml:"url_template" json:"url_template"`
	UnpackDir               string `yaml:"unpack_dir,omitempty" json:"unpack_dir,omitempty"`
	Retry503                bool   `yaml:"retry_503,omitempty" json:"retry_503,omitempty"`
	MaxRetries              int    `yaml:"max_retries,omitempty" json:"max_retries,omitempty"`
	DefaultRetryAfterSecond int    `yaml:"default_retry_after_seconds,omitempty" json:"default_retry_after_seconds,omitempty"`
}

type ecosystemPackageManagerHints struct {
	YarnPreapprove []string `yaml:"yarn_preapprove,omitempty" json:"yarn_preapprove,omitempty"`
}

// ecosystemOverrideValue represents a suite/companion override value:
//   - Bool != nil && *Bool == true  -> force build & override from companion
//   - Bool != nil && *Bool == false -> explicitly disable override
//   - String != ""                  -> pin to explicit version, URL, or path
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

type ecosystemCompanion struct {
	Repo          string                            `yaml:"repo" json:"repo"`
	Branch        string                            `yaml:"branch,omitempty" json:"branch,omitempty"`
	Revision      string                            `yaml:"revision,omitempty" json:"revision,omitempty"`
	Runtime       string                            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	BeforeInstall []string                          `yaml:"before_install,omitempty" json:"before_install,omitempty"`
	BeforeBuild   []string                          `yaml:"before_build,omitempty" json:"before_build,omitempty"`
	Build         []string                          `yaml:"build,omitempty" json:"build,omitempty"`
	Env           map[string]string                 `yaml:"env,omitempty" json:"env,omitempty"`
	Overrides     map[string]ecosystemOverrideValue `yaml:"overrides,omitempty" json:"overrides,omitempty"`
	Packages      map[string]string                 `yaml:"packages" json:"packages"`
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
	VerifyBaseline bool              `yaml:"verify_baseline,omitempty" json:"verify_baseline,omitempty"`
	Retries        int               `yaml:"retries,omitempty" json:"retries,omitempty"`
	Browsers       []string          `yaml:"browsers,omitempty" json:"browsers,omitempty"`
	Env            map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

type ecosystemHook struct {
	Phase   string `yaml:"phase" json:"phase"`
	Command string `yaml:"command" json:"command"`
	Workdir string `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Trusted bool   `yaml:"trusted" json:"trusted"`
}

type ecosystemSuiteConfig struct {
	Repo                  string                            `yaml:"repo" json:"repo"`
	Branch                string                            `yaml:"branch,omitempty" json:"branch,omitempty"`
	Revision              string                            `yaml:"revision,omitempty" json:"revision,omitempty"`
	Workdir               string                            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	IsolatedDir           bool                              `yaml:"isolated_dir,omitempty" json:"isolated_dir,omitempty"`
	PackageManager        string                            `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
	Runtime               string                            `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	TimeoutMinutes        int                               `yaml:"timeout_minutes,omitempty" json:"timeout_minutes,omitempty"`
	Memory                string                            `yaml:"memory,omitempty" json:"memory,omitempty"`
	ShmSize               string                            `yaml:"shm_size,omitempty" json:"shm_size,omitempty"`
	PidsLimit             int                               `yaml:"pids_limit,omitempty" json:"pids_limit,omitempty"`
	CPUs                  float64                           `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	BeforeInstall         []string                          `yaml:"before_install,omitempty" json:"before_install,omitempty"`
	BeforeBuild           []string                          `yaml:"before_build,omitempty" json:"before_build,omitempty"`
	Build                 []string                          `yaml:"build,omitempty" json:"build,omitempty"`
	BeforeTest            []string                          `yaml:"before_test,omitempty" json:"before_test,omitempty"`
	Test                  []string                          `yaml:"test" json:"test"`
	Env                   map[string]string                 `yaml:"env,omitempty" json:"env,omitempty"`
	Overrides             map[string]ecosystemOverrideValue `yaml:"overrides,omitempty" json:"overrides,omitempty"`
	Browsers              []string                          `yaml:"browsers,omitempty" json:"browsers,omitempty"`
	Hooks                 []ecosystemHook                   `yaml:"hooks,omitempty" json:"hooks,omitempty"`
	ExpectedFailureReason string                            `yaml:"expected_failure_reason,omitempty" json:"expected_failure_reason,omitempty"`
}

type ecosystemScheduleConfig struct {
	Cron     string   `yaml:"cron" json:"cron"`
	Timezone string   `yaml:"timezone,omitempty" json:"timezone,omitempty"`
	Enabled  bool     `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Mode     string   `yaml:"mode,omitempty" json:"mode,omitempty"`
	Suites   []string `yaml:"suites,omitempty" json:"suites,omitempty"`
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

// resolvedSuite is the fully merged, validated plan for one suite.
type resolvedSuite struct {
	Name                  string                            `json:"name"`
	Repo                  string                            `json:"repo"`
	Branch                string                            `json:"branch"`
	Revision              string                            `json:"revision,omitempty"`
	Workdir               string                            `json:"workdir"`
	IsolatedDir           bool                              `json:"isolated_dir,omitempty"`
	PackageManager        string                            `json:"package_manager,omitempty"`
	Runtime               string                            `json:"runtime"`
	OS                    string                            `json:"os"`
	TimeoutMinutes        int                               `json:"timeout_minutes"`
	Memory                string                            `json:"memory"`
	ShmSize               string                            `json:"shm_size"`
	PidsLimit             int                               `json:"pids_limit"`
	CPUs                  float64                           `json:"cpus,omitempty"`
	BeforeInstall         []string                          `json:"before_install,omitempty"`
	BeforeBuild           []string                          `json:"before_build,omitempty"`
	Build                 []string                          `json:"build,omitempty"`
	BeforeTest            []string                          `json:"before_test,omitempty"`
	Test                  []string                          `json:"test"`
	Env                   map[string]string                 `json:"env,omitempty"`
	Overrides             map[string]ecosystemOverrideValue `json:"overrides,omitempty"`
	ExplicitCompanions    []string                          `json:"explicit_companions,omitempty"`
	Browsers              []string                          `json:"browsers,omitempty"`
	Hooks                 []ecosystemHook                   `json:"hooks,omitempty"`
	ExpectedFailureReason string                            `json:"expected_failure_reason,omitempty"`
}

type ecosystemPlan struct {
	Version        int             `json:"version"`
	Name           string          `json:"name"`
	ConfigPath     string          `json:"config_path,omitempty"`
	ConfigSHA256   string          `json:"config_sha256"`
	ProducerRepo   string          `json:"producer_repo"`
	Ecosystem      string          `json:"ecosystem"`
	Packages       []string        `json:"packages"`
	CompanionOrder []string        `json:"companion_order,omitempty"`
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
	return cfg, resolvedPath, digest, nil
}

func findEcosystemConfigPath(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(abs); err != nil {
			return "", fmt.Errorf("ecosystem config not found: %s", explicit)
		}
		return abs, nil
	}
	candidates := []string{
		ecosystemConfigFile,
		filepath.Join(".commitkin", "ecosystem.yml"),
		filepath.Join("ecosystems", "svelte", ecosystemConfigFile),
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			abs, err := filepath.Abs(c)
			if err != nil {
				return c, nil
			}
			return abs, nil
		}
	}
	return "", fmt.Errorf("no ecosystem config found (checked %s, .commitkin/ecosystem.yml); pass --config PATH or run `commitkin ecosystem init`", ecosystemConfigFile)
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
	addErr := func(path, msg string) {
		errs = append(errs, fmt.Sprintf("%s: %s", path, msg))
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

	// Producer validation
	if !validRepo(c.Producer.Repo) {
		addErr("producer.repo", fmt.Sprintf("invalid owner/repo %q", c.Producer.Repo))
	}
	if !slices.Contains([]string{"npm", "python", "php", "go", "rust", "ruby"}, c.Producer.Ecosystem) {
		addErr("producer.ecosystem", fmt.Sprintf("unsupported ecosystem %q", c.Producer.Ecosystem))
	}
	if len(c.Producer.Packages) == 0 {
		addErr("producer.packages", "must declare at least one published package")
	}
	seenProdPkgs := map[string]bool{}
	for i, p := range c.Producer.Packages {
		prefix := fmt.Sprintf("producer.packages[%d]", i)
		if strings.TrimSpace(p.Name) == "" {
			addErr(prefix+".name", "is required")
		} else if seenProdPkgs[p.Name] {
			addErr(prefix+".name", fmt.Sprintf("duplicate package %q", p.Name))
		} else {
			seenProdPkgs[p.Name] = true
		}
		if err := validateRelativeCleanPath(p.Dir); err != nil {
			addErr(prefix+".dir", err.Error())
		}
	}
	if c.Producer.Build.Workdir != "" {
		if err := validateRelativeCleanPath(c.Producer.Build.Workdir); err != nil {
			addErr("producer.build.workdir", err.Error())
		}
	}
	if c.Producer.Build.PackageManager != "" && !ecosystemPMSet[c.Producer.Build.PackageManager] {
		addErr("producer.build.package_manager", fmt.Sprintf("unsupported package manager %q", c.Producer.Build.PackageManager))
	}
	validateEnvMap("producer.build.env", c.Producer.Build.Env, addErr)
	validateCommands("producer.build.install", c.Producer.Build.Install, addErr)
	validateCommands("producer.build.commands", c.Producer.Build.Commands, addErr)
	validateCommands("producer.build.verify_commands", c.Producer.Build.VerifyCommands, addErr)

	for i, ap := range c.Producer.ArtifactProviders {
		prefix := fmt.Sprintf("producer.artifact_providers[%d]", i)
		switch ap.Type {
		case "commit_tarball", "pkg_pr_new":
		default:
			addErr(prefix+".type", fmt.Sprintf("unsupported provider type %q (supported: commit_tarball, pkg_pr_new)", ap.Type))
		}
		if !strings.HasPrefix(ap.URLTemplate, "https://") {
			addErr(prefix+".url_template", "must use https://")
		}
		if ap.UnpackDir != "" {
			if err := validateRelativeCleanPath(ap.UnpackDir); err != nil {
				addErr(prefix+".unpack_dir", err.Error())
			}
		}
	}

	// Defaults validation
	if c.Defaults.Runtime != "" && !ecosystemRuntimeRe.MatchString(c.Defaults.Runtime) {
		addErr("defaults.runtime", fmt.Sprintf("invalid runtime version %q", c.Defaults.Runtime))
	}
	if c.Defaults.TimeoutMinutes < 0 || c.Defaults.TimeoutMinutes > 240 {
		addErr("defaults.timeout_minutes", "must be between 1 and 240")
	}
	if c.Defaults.Memory != "" && !ecosystemMemRe.MatchString(c.Defaults.Memory) {
		addErr("defaults.memory", fmt.Sprintf("invalid memory limit %q (e.g. 8g)", c.Defaults.Memory))
	}
	if c.Defaults.ShmSize != "" && !ecosystemMemRe.MatchString(c.Defaults.ShmSize) {
		addErr("defaults.shm_size", fmt.Sprintf("invalid shm_size %q (e.g. 2g)", c.Defaults.ShmSize))
	}
	if c.Defaults.Mode != "" && c.Defaults.Mode != "single" && c.Defaults.Mode != "differential" {
		addErr("defaults.mode", "must be \"single\" or \"differential\"")
	}
	validateEnvMap("defaults.env", c.Defaults.Env, addErr)
	validateBrowsers("defaults.browsers", c.Defaults.Browsers, addErr)

	// Companions validation
	companionPkgOwner := map[string]string{}
	for id, comp := range c.Companions {
		prefix := "companions." + id
		if !ecosystemNameRe.MatchString(id) {
			addErr(prefix, "invalid companion identifier")
		}
		if !validRepo(comp.Repo) {
			addErr(prefix+".repo", fmt.Sprintf("invalid owner/repo %q", comp.Repo))
		}
		if len(comp.Packages) == 0 {
			addErr(prefix+".packages", "must export at least one package")
		}
		for pkgName, relDir := range comp.Packages {
			if strings.TrimSpace(pkgName) == "" {
				addErr(prefix+".packages", "package name cannot be empty")
				continue
			}
			if prev, dup := companionPkgOwner[pkgName]; dup && prev != id {
				addErr(prefix+".packages."+pkgName, fmt.Sprintf("package already provided by companion %q", prev))
			} else {
				companionPkgOwner[pkgName] = id
			}
			if err := validateRelativeCleanPath(relDir); err != nil {
				addErr(prefix+".packages."+pkgName, err.Error())
			}
		}
		if comp.Runtime != "" && !ecosystemRuntimeRe.MatchString(comp.Runtime) {
			addErr(prefix+".runtime", fmt.Sprintf("invalid runtime version %q", comp.Runtime))
		}
		validateEnvMap(prefix+".env", comp.Env, addErr)
		validateCommands(prefix+".before_install", comp.BeforeInstall, addErr)
		validateCommands(prefix+".before_build", comp.BeforeBuild, addErr)
		validateCommands(prefix+".build", comp.Build, addErr)
	}

	// Verify companion DAG is acyclic.
	if _, err := c.companionBuildOrder(); err != nil {
		addErr("companions", err.Error())
	}

	// Suites validation
	if len(c.Suites) == 0 {
		addErr("suites", "must define at least one suite")
	}
	for name, s := range c.Suites {
		prefix := "suites." + name
		if !ecosystemSuiteRe.MatchString(name) {
			addErr(prefix, "invalid suite name (must match ^[a-z0-9][a-z0-9._-]{0,63}$)")
		}
		if !validRepo(s.Repo) {
			addErr(prefix+".repo", fmt.Sprintf("invalid owner/repo %q", s.Repo))
		}
		if s.Workdir != "" {
			if err := validateRelativeCleanPath(s.Workdir); err != nil {
				addErr(prefix+".workdir", err.Error())
			}
		}
		if s.PackageManager != "" && !ecosystemPMSet[s.PackageManager] {
			addErr(prefix+".package_manager", fmt.Sprintf("unsupported package manager %q", s.PackageManager))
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
		if len(s.Test) == 0 {
			addErr(prefix+".test", "must define at least one test command")
		}
		validateEnvMap(prefix+".env", s.Env, addErr)
		validateBrowsers(prefix+".browsers", s.Browsers, addErr)
		validateCommands(prefix+".before_install", s.BeforeInstall, addErr)
		validateCommands(prefix+".before_build", s.BeforeBuild, addErr)
		validateCommands(prefix+".build", s.Build, addErr)
		validateCommands(prefix+".before_test", s.BeforeTest, addErr)
		validateCommands(prefix+".test", s.Test, addErr)
		for i, h := range s.Hooks {
			hp := fmt.Sprintf("%s.hooks[%d]", prefix, i)
			switch h.Phase {
			case "before_install", "before_build", "after_build", "before_test", "after_test":
			default:
				addErr(hp+".phase", fmt.Sprintf("invalid hook phase %q", h.Phase))
			}
			if strings.TrimSpace(h.Command) == "" {
				addErr(hp+".command", "is required")
			}
			if !h.Trusted {
				addErr(hp+".trusted", "custom executable hooks must explicitly set trusted: true")
			}
			if h.Workdir != "" {
				if err := validateRelativeCleanPath(h.Workdir); err != nil {
					addErr(hp+".workdir", err.Error())
				}
			}
		}
	}

	// Schedule validation
	if c.Schedule != nil {
		fields := strings.Fields(c.Schedule.Cron)
		if len(fields) != 5 {
			addErr("schedule.cron", "must be a 5-field cron expression")
		}
		if c.Schedule.Mode != "" && c.Schedule.Mode != "single" && c.Schedule.Mode != "differential" {
			addErr("schedule.mode", "must be \"single\" or \"differential\"")
		}
		for _, sn := range c.Schedule.Suites {
			if _, ok := c.Suites[sn]; !ok {
				addErr("schedule.suites", fmt.Sprintf("unknown suite %q", sn))
			}
		}
	}

	if len(errs) > 0 {
		slices.Sort(errs)
		return fmt.Errorf("invalid ecosystem config:\n  - %s", strings.Join(errs, "\n  - "))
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

func validateCommands(prefix string, cmds []string, addErr func(string, string)) {
	for i, cmd := range cmds {
		trimmed := strings.TrimSpace(cmd)
		if trimmed == "" {
			addErr(fmt.Sprintf("%s[%d]", prefix, i), "command cannot be empty")
			continue
		}
		if strings.ContainsAny(trimmed, "\r\n\x00;`$|&<>") {
			addErr(fmt.Sprintf("%s[%d]", prefix, i), fmt.Sprintf("command %q contains shell control characters; use a package.json script or an explicit trusted hook", cmd))
		}
	}
}

// companionPackageIndex maps exported package name -> companion ID.
func (c *ecosystemConfig) companionPackageIndex() map[string]string {
	idx := make(map[string]string)
	for id, comp := range c.Companions {
		for pkg := range comp.Packages {
			idx[pkg] = id
		}
	}
	return idx
}

// companionBuildOrder topologically sorts companions so dependencies are built
// before dependents (e.g. vite-plugin-svelte before sveltekit) and rejects cycles.
func (c *ecosystemConfig) companionBuildOrder() ([]string, error) {
	if len(c.Companions) == 0 {
		return nil, nil
	}
	pkgOwner := c.companionPackageIndex()
	ids := make([]string, 0, len(c.Companions))
	for id := range c.Companions {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	deps := make(map[string][]string, len(ids))
	for _, id := range ids {
		comp := c.Companions[id]
		seen := map[string]bool{}
		for pkg, val := range comp.Overrides {
			if !val.IsTrue() {
				continue
			}
			owner, ok := pkgOwner[pkg]
			if !ok || owner == id || seen[owner] {
				continue
			}
			seen[owner] = true
			deps[id] = append(deps[id], owner)
		}
		slices.Sort(deps[id])
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(ids))
	var order []string
	var visit func(id string, stack []string) error
	visit = func(id string, stack []string) error {
		switch state[id] {
		case visited:
			return nil
		case visiting:
			cycle := append(append([]string{}, stack...), id)
			return fmt.Errorf("cyclic companion dependency: %s", strings.Join(cycle, " -> "))
		}
		state[id] = visiting
		for _, dep := range deps[id] {
			if err := visit(dep, append(stack, id)); err != nil {
				return err
			}
		}
		state[id] = visited
		order = append(order, id)
		return nil
	}
	for _, id := range ids {
		if err := visit(id, nil); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func (c *ecosystemConfig) suiteNames() []string {
	names := make([]string, 0, len(c.Suites))
	for name := range c.Suites {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (c *ecosystemConfig) selectSuites(requested []string) ([]string, error) {
	available := c.suiteNames()
	if len(requested) == 0 {
		return available, nil
	}
	var out []string
	var invalid []string
	seen := map[string]bool{}
	for _, name := range requested {
		name = strings.TrimSpace(name)
		if name == "" || name == "-" {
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

func (c *ecosystemConfig) resolveSuite(name, suiteBranchOverride string) (resolvedSuite, error) {
	s, ok := c.Suites[name]
	if !ok {
		return resolvedSuite{}, fmt.Errorf("unknown suite %q", name)
	}
	env := make(map[string]string, len(c.Defaults.Env)+len(s.Env))
	maps.Copy(env, c.Defaults.Env)
	maps.Copy(env, s.Env)

	branch := s.Branch
	if suiteBranchOverride != "" {
		branch = suiteBranchOverride
	}
	if branch == "" {
		branch = "main"
	}
	workdir := s.Workdir
	if workdir == "" {
		workdir = "."
	}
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
	browsers := slices.Clone(s.Browsers)
	if len(browsers) == 0 && len(c.Defaults.Browsers) > 0 {
		browsers = slices.Clone(c.Defaults.Browsers)
	}
	overrides := make(map[string]ecosystemOverrideValue, len(s.Overrides))
	maps.Copy(overrides, s.Overrides)

	// Identify companions explicitly requested via overrides: true.
	pkgOwner := c.companionPackageIndex()
	explicitSet := map[string]bool{}
	for pkg, val := range overrides {
		if val.IsTrue() {
			if owner, ok := pkgOwner[pkg]; ok {
				explicitSet[owner] = true
			}
		}
	}
	var explicitCompanions []string
	if order, err := c.companionBuildOrder(); err == nil {
		for _, id := range order {
			if explicitSet[id] {
				explicitCompanions = append(explicitCompanions, id)
			}
		}
	}

	return resolvedSuite{
		Name:                  name,
		Repo:                  s.Repo,
		Branch:                branch,
		Revision:              s.Revision,
		Workdir:               workdir,
		IsolatedDir:           s.IsolatedDir,
		PackageManager:        s.PackageManager,
		Runtime:               rt,
		OS:                    osName,
		TimeoutMinutes:        timeout,
		Memory:                memory,
		ShmSize:               shm,
		PidsLimit:             pids,
		CPUs:                  cpus,
		BeforeInstall:         slices.Clone(s.BeforeInstall),
		BeforeBuild:           slices.Clone(s.BeforeBuild),
		Build:                 slices.Clone(s.Build),
		BeforeTest:            slices.Clone(s.BeforeTest),
		Test:                  slices.Clone(s.Test),
		Env:                   env,
		Overrides:             overrides,
		ExplicitCompanions:    explicitCompanions,
		Browsers:              browsers,
		Hooks:                 slices.Clone(s.Hooks),
		ExpectedFailureReason: s.ExpectedFailureReason,
	}, nil
}

func (c *ecosystemConfig) buildPlan(configPath, configDigest string, requested []string, suiteBranchOverride string) (ecosystemPlan, error) {
	selected, err := c.selectSuites(requested)
	if err != nil {
		return ecosystemPlan{}, err
	}
	order, err := c.companionBuildOrder()
	if err != nil {
		return ecosystemPlan{}, err
	}
	pkgs := make([]string, 0, len(c.Producer.Packages))
	for _, p := range c.Producer.Packages {
		pkgs = append(pkgs, p.Name)
	}
	suites := make([]resolvedSuite, 0, len(selected))
	for _, name := range selected {
		rs, err := c.resolveSuite(name, suiteBranchOverride)
		if err != nil {
			return ecosystemPlan{}, err
		}
		suites = append(suites, rs)
	}
	return ecosystemPlan{
		Version:        1,
		Name:           c.Name,
		ConfigPath:     configPath,
		ConfigSHA256:   configDigest,
		ProducerRepo:   c.Producer.Repo,
		Ecosystem:      c.Producer.Ecosystem,
		Packages:       pkgs,
		CompanionOrder: order,
		Suites:         suites,
	}, nil
}
