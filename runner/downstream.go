package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

type downstreamOptions struct {
	command, dir, config, expected, sha, registry, eco, pkg, cache string
	base, head, release, image, consumerVersion, producerVersion   string
	public, allow, write, human, jsonOut, verbose, offline         bool
	positional                                                     bool
	repos, packages                                                []string
}

type downstreamTarget struct {
	downstreamSource
	Source   string            `json:"source,omitempty"`
	Manifest string            `json:"config_sha256,omitempty"`
	Config   *downstreamConfig `json:"config,omitempty"`
	Recipe   *setupRecipe      `json:"recipe,omitempty"`
	Gap      string            `json:"gap,omitempty"`
}

type downstreamReport struct {
	Version   int                 `json:"version"`
	Command   string              `json:"command"`
	Ecosystem string              `json:"ecosystem,omitempty"`
	Package   string              `json:"package,omitempty"`
	Targets   []downstreamTarget  `json:"targets"`
	Producer  *downstreamProducer `json:"producer,omitempty"`
	Preview   string              `json:"preview,omitempty"`
	Written   bool                `json:"written,omitempty"`
	Execution *downstreamRun      `json:"execution,omitempty"`
	Verdict   string              `json:"verdict"`
	Error     string              `json:"error,omitempty"`
}

func isExplicitLocalPath(target string) bool {
	return target == "." || target == ".." ||
		strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") ||
		filepath.IsAbs(target)
}

func looksLikeCheckTarget(target string) bool {
	if isExplicitLocalPath(target) || validRepo(target) {
		return true
	}
	info, err := os.Stat(target)
	return err == nil && info.IsDir()
}

func isGoStaticDiscoverArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		key, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if key == "module" || key == "analyze-stdin" {
			return true
		}
	}
	return false
}

func isTargetedDiscoverArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		key, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch key {
		case "consumer", "consumer-dir", "consumer-sha", "config", "expect-config", "recipes":
			return true
		}
	}
	return false
}

func anonymousDownstream(args []string) bool {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return args[0] == "check" && i+1 < len(args) && looksLikeCheckTarget(args[i+1])
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			if args[0] == "check" && looksLikeCheckTarget(arg) {
				return true
			}
			continue
		}
		key, _, hasEq := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch key {
		case "public", "consumer-dir", "consumer-sha", "config", "expect-config", "allow-setup", "package", "ecosystem", "base", "head", "release", "image", "consumer-version", "producer-version", "recipes", "cache-dir", "offline-setup":
			return true
		case "consumer":
			if args[0] == "discover" {
				return true
			}
			if !hasEq && i+1 < len(args) {
				i++
			}
		}
	}
	return false
}

func parseDownstreamArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, hasEq := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if hasEq {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return positional, nil
}

func resolveDownstreamPositional(o *downstreamOptions, positional []string) error {
	if len(positional) == 0 {
		return nil
	}
	if o.command == "init" {
		o.packages = append(o.packages, positional...)
		return nil
	}
	if o.command != "check" {
		return errors.New("unexpected positional argument")
	}
	if len(positional) > 1 {
		return errors.New("expected at most one consumer target")
	}
	target := positional[0]
	o.positional = true
	isLocalPath := isExplicitLocalPath(target)
	if o.public {
		if isLocalPath {
			return errors.New("choose a local checkout or a public revision")
		}
		if len(o.repos) > 0 {
			return errors.New("specify the consumer once (positional target or --consumer)")
		}
		if !validRepo(target) {
			return errors.New("expected owner/repo")
		}
		o.repos = []string{target}
		return nil
	}
	if !isLocalPath {
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			isLocalPath = true
		}
	}
	if isLocalPath {
		if o.dir != "" {
			return errors.New("specify the consumer directory once (positional target or --consumer-dir)")
		}
		o.dir = target
		return nil
	}
	if validRepo(target) {
		if len(o.repos) > 0 || o.dir != "" {
			return errors.New("specify the consumer once (positional target or --consumer / --consumer-dir)")
		}
		o.public = true
		o.repos = []string{target}
		return nil
	}
	return errors.New("expected owner/repo or an existing local directory")
}

func runDownstream(ctx context.Context, client *http.Client, args []string) int {
	o := downstreamOptions{command: args[0]}
	fs := flag.NewFlagSet(o.command, flag.ContinueOnError)
	fs.StringVar(&o.eco, "ecosystem", "", "consumer ecosystem: npm (including TypeScript), python, go, rust, ruby")
	fs.Func("package", "upstream package (repeat for init)", func(s string) error { o.packages = append(o.packages, s); return nil })
	fs.Func("consumer", "owner/repo (repeat for discovery)", func(s string) error {
		if !validRepo(s) {
			return errors.New("expected owner/repo")
		}
		o.repos = append(o.repos, s)
		return nil
	})
	fs.BoolVar(&o.human, "human", false, "readable summary instead of JSON")
	fs.BoolVar(&o.jsonOut, "json", false, "output versioned JSON even on a terminal")
	fs.StringVar(&o.dir, "consumer-dir", "", "local consumer Git root, including uncommitted changes")
	if o.command == "init" || o.command == "discover" {
		fs.StringVar(&o.registry, "recipes", "", "local setup recipe JSON for selection only")
	}
	if o.command == "init" {
		fs.BoolVar(&o.write, "write", false, "create .commitkin.yml without replacing an existing file")
	} else {
		fs.BoolVar(&o.public, "public", false, "use anonymous public GitHub sources")
		fs.StringVar(&o.sha, "consumer-sha", "", "full public consumer commit SHA")
		fs.StringVar(&o.config, "config", "", "try a local .commitkin.yml on this source")
		fs.StringVar(&o.expected, "expect-config", "", "require the reviewed config SHA-256")
	}
	if o.command == "verify" || o.command == "check" {
		fs.BoolVar(&o.allow, "allow-setup", false, "approve the reviewed sources and networked dependency preparation in Docker")
		fs.StringVar(&o.cache, "cache-dir", "", "private local prepared dependency cache (outside the checkouts)")
		fs.BoolVar(&o.offline, "offline-setup", false, "require cached dependencies, never connect setup to the network")
		fs.BoolVar(&o.verbose, "verbose", false, "stream local logs to stderr")
		fs.StringVar(&o.image, "image", "", "reviewed local runtime image ID (sha256:...)")
		fs.StringVar(&o.release, "release", "", "require this installed upstream release")
		fs.StringVar(&o.consumerVersion, "consumer-version", "", "explicit consumer SCM archive version")
	}
	if o.command == "check" {
		fs.StringVar(&o.base, "base", "", "producer base commit SHA (default HEAD)")
		fs.StringVar(&o.head, "head", "", "producer candidate commit SHA (default working tree)")
		fs.StringVar(&o.producerVersion, "producer-version", "", "explicit producer SCM archive version for both builds")
	}
	fs.Usage = func() {
		switch o.command {
		case "check":
			fmt.Fprintln(fs.Output(), "Usage: commitkin check <owner/repo | dir> [flags]")
			fmt.Fprintln(fs.Output(), "       commitkin check --public --consumer owner/repo --consumer-sha SHA --expect-config DIGEST --allow-setup")
			fmt.Fprintln(fs.Output(), "Compare local producer changes against a downstream app's .commitkin.yml in Docker without an account.")
		case "discover":
			fmt.Fprintln(fs.Output(), "Usage: commitkin discover --ecosystem TYPE --package NAME [--consumer owner/repo | --consumer-dir DIR]")
			fmt.Fprintln(fs.Output(), "Find account-free downstream opt-ins and review targets without running tests.")
		case "verify":
			fmt.Fprintln(fs.Output(), "Usage: commitkin verify --package NAME [--ecosystem TYPE] [--consumer-dir DIR | --public --consumer owner/repo --consumer-sha SHA] --allow-setup")
			fmt.Fprintln(fs.Output(), "Verify a reviewed consumer's .commitkin.yml locally in Docker.")
		case "init":
			fmt.Fprintln(fs.Output(), "Usage: commitkin init <package...> [--ecosystem TYPE] [--consumer-dir DIR] [--write]")
			fmt.Fprintln(fs.Output(), "Preview or create a consumer .commitkin.yml without replacing an existing file.")
		}
		fs.PrintDefaults()
	}
	positional, err := parseDownstreamArgs(fs, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err == nil && o.human && o.jsonOut {
		err = errors.New("choose either --human or --json")
	}
	if err == nil {
		err = resolveDownstreamPositional(&o, positional)
	}
	report := downstreamReport{Version: 1, Command: o.command, Ecosystem: o.eco, Verdict: "incomplete", Targets: []downstreamTarget{}}
	if err == nil {
		err = report.run(localOutput(ctx, o.verbose), client, o)
	}
	if err != nil {
		report.Error = err.Error()
	}
	human := (o.human && !o.jsonOut) || (!o.jsonOut && isTerminal(os.Stdout))
	if human {
		report.printHuman()
	} else if json.NewEncoder(os.Stdout).Encode(report) != nil {
		return 2
	}
	if err == nil {
		switch report.Verdict {
		case "pass", "preview", "written", "discovered":
			return 0
		case "regression":
			return 1
		}
	}
	return 2
}

func (r *downstreamReport) run(ctx context.Context, client *http.Client, o downstreamOptions) error {
	if o.command == "check" {
		return r.runCheck(ctx, client, o)
	}
	if o.eco != "" && !slices.Contains(setupRecipeEcosystems, o.eco) {
		return errors.New("unsupported ecosystem")
	}
	if o.command == "discover" && o.eco == "" {
		return errors.New("supply --ecosystem npm, python, go, rust or ruby")
	}
	if len(o.packages) > 1 && o.command != "init" || len(o.repos) > 1 && o.command != "discover" {
		return errors.New("select one consumer and package")
	}
	if o.dir != "" && (o.public || o.sha != "") {
		return errors.New("choose a local checkout or a public revision")
	}
	if o.command == "init" || o.command == "verify" && !o.public && o.sha == "" && len(o.repos) == 0 {
		if o.dir == "" {
			o.dir = "."
		}
	}
	if len(o.packages) == 0 {
		if o.command == "init" {
			return initMissingPackageError(ctx, o)
		}
		return errors.New("supply --package NAME")
	}
	if o.eco != "" {
		if err := normalizeDownstreamPackages(&o); err != nil {
			return err
		}
		r.Package = o.pkg
	}
	if o.dir != "" && len(o.repos) == 0 {
		o.repos = []string{""}
	}
	if o.registry != "" && o.dir == "" && (len(o.repos) != 1 || !revisionPattern.MatchString(o.sha)) {
		return errors.New("--recipes requires --consumer-dir DIR or --consumer owner/repo with a full --consumer-sha")
	}
	if len(o.repos) == 0 && o.command == "discover" && o.sha == "" && o.config == "" {
		// Repository search is only a source of names. Opt-in requires the actual file.
		resp, err := request(ctx, client, "GET", "https://api.github.com/search/repositories?q="+url.QueryEscape("topic:commitkin archived:false")+"&per_page=25", "", nil)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var names struct {
			Items []struct {
				Name string `json:"full_name"`
			}
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&names); err != nil {
			return err
		}
		for _, item := range names.Items {
			o.repos = append(o.repos, item.Name)
		}
	}
	if len(o.repos) == 0 {
		return errors.New("no candidates, supply --consumer owner/repo")
	}
	if len(o.repos) > 25 || len(o.repos) > 1 && (o.dir != "" || o.sha != "" || o.config != "" || o.expected != "") {
		return errors.New("use up to 25 names, or one consumer for local or pinned inputs")
	}
	for _, repo := range o.repos {
		var s downstreamSource
		var err error
		if o.dir != "" {
			s, err = localDownstream(ctx, o.dir, repo)
		} else {
			s, err = publicDownstream(ctx, client, repo, o.sha, o.command == "discover" && o.config == "" && o.registry == "")
		}
		target := downstreamTarget{downstreamSource: s}
		if err == nil {
			err = target.loadManifest(o)
		}
		if err == nil && o.eco == "" {
			err = r.inferTargetEcosystem(&target, &o)
		}
		if err == nil {
			err = r.selectTarget(ctx, &target, o)
		}
		if err != nil {
			target.Gap = err.Error()
		}
		if o.command == "discover" {
			target.files = nil
		}
		r.Targets = append(r.Targets, target)
		if err != nil && o.command != "discover" {
			return err
		}
	}
	if o.command == "discover" {
		r.Verdict = "discovered"
		for _, target := range r.Targets {
			if target.Gap != "" {
				r.Verdict = "gaps"
			}
		}
		return nil
	}
	if o.command == "init" {
		return nil
	}
	if !o.allow {
		return errors.New("review the pinned sources and setup before using --allow-setup")
	}
	if err := validateDownstreamExecOptions(o); err != nil {
		return err
	}
	return r.executeDownstream(ctx, o, environment{})
}

func initMissingPackageError(ctx context.Context, o downstreamOptions) error {
	repo := ""
	if len(o.repos) == 1 {
		repo = o.repos[0]
	}
	if s, err := localDownstream(ctx, o.dir, repo); err == nil {
		if lib := detectProducerHint(o.eco, s.files); lib != "" {
			return fmt.Errorf(`supply an upstream dependency to offer tests for. The .commitkin.yml file belongs in a downstream consumer app.
In that app, run "commitkin init %[1]s" and review the proposed configuration.
Run "commitkin init %[1]s --write" to create the file, then run "commitkin check <app>" here.`, lib)
		}
	}
	return errors.New("supply an upstream dependency to offer tests for (e.g. commitkin init <package> or --package NAME)")
}

func (t *downstreamTarget) loadManifest(o downstreamOptions) error {
	if o.config != "" && !t.Overlay {
		data, err := readBoundedFile(o.config, maxDownstreamConfig)
		if err != nil {
			return err
		}
		t.applyOverlay(data)
	}
	data, exists := t.files[downstreamFile]
	if !exists {
		return nil
	}
	t.Source = "manifest"
	if o.command == "init" {
		return errors.New(".commitkin.yml already exists, refusing to replace it")
	}
	t.Manifest = checksum(data.data)
	if o.expected != "" && t.Manifest != o.expected {
		return errors.New("stale verification: .commitkin.yml changed")
	}
	cfg, err := parseDownstream(data.data)
	if err != nil {
		return err
	}
	t.Config = &cfg
	return nil
}

func (r *downstreamReport) inferTargetEcosystem(t *downstreamTarget, o *downstreamOptions) error {
	if t.Config != nil {
		o.eco = t.Config.Ecosystem
	} else {
		eco, err := detectConsumerEcosystem(t.files, o.packages)
		if err != nil {
			if o.command == "verify" {
				return errors.New("no maintained .commitkin.yml, review the suggested source separately")
			}
			return err
		}
		o.eco = eco
	}
	r.Ecosystem = o.eco
	if err := normalizeDownstreamPackages(o); err != nil {
		return err
	}
	r.Package = o.pkg
	return nil
}

func normalizeDownstreamPackages(o *downstreamOptions) error {
	if len(o.packages) > 0 {
		o.pkg = o.packages[0]
	}
	seen := map[string]bool{}
	for _, pkg := range o.packages {
		// Registry-only discovery accepts the existing recipe key syntax.
		if !recipePkgNameRe.MatchString(pkg) || (o.command != "discover" || o.eco == "python") && !validDownstreamPackage(o.eco, pkg) {
			return errors.New("invalid package name")
		}
		if o.eco == "python" {
			pkg = distributionKey(pkg)
		}
		if seen[pkg] {
			return errors.New("duplicate package name")
		}
		seen[pkg] = true
	}
	if o.eco == "python" {
		o.pkg = distributionKey(o.pkg)
	}
	return nil
}

func validateDownstreamExecOptions(o downstreamOptions) error {
	if o.offline && o.cache == "" {
		return errors.New("--offline-setup requires --cache-dir")
	}
	if o.release != "" && !validDownstreamRelease(o.eco, o.release) {
		return errors.New("invalid release version")
	}
	if o.eco != "python" && (o.consumerVersion != "" || o.producerVersion != "") {
		return errors.New("SCM overrides require Python")
	}
	for _, v := range []string{o.consumerVersion, o.producerVersion} {
		if v != "" && !pythonVersion.MatchString(v) {
			return errors.New("invalid Python release or SCM version")
		}
	}
	return nil
}

var executeDownstreamRun = func(run *downstreamRun, ctx context.Context, o downstreamOptions, t downstreamTarget, p *downstreamProducer, preflight environment) error {
	return run.execute(ctx, o, t, p, preflight)
}

func (r *downstreamReport) executeDownstream(ctx context.Context, o downstreamOptions, preflight environment) error {
	started := time.Now()
	run := &downstreamRun{Release: o.release, ConsumerVersion: o.consumerVersion, ProducerVersion: o.producerVersion, Started: started.UTC()}
	r.Execution = run
	err := executeDownstreamRun(run, ctx, o, r.Targets[0], r.Producer, preflight)
	run.Millis = time.Since(started).Milliseconds()
	if err != nil {
		r.Verdict = "setup_error"
		if errors.Is(err, context.DeadlineExceeded) {
			r.Verdict = "timeout"
		} else if run.Stage == "test" {
			r.Verdict = "inconclusive"
		}
		return err
	}
	r.Verdict = run.verdict(o.command)
	return nil
}

func pinnedCheckCommand(o downstreamOptions, t downstreamTarget) string {
	parts := []string{"commitkin", "check", "--public", "--consumer", t.Repository, "--consumer-sha", t.Revision}
	for _, option := range []struct{ flag, value string }{
		{"--ecosystem", o.eco}, {"--package", o.pkg}, {"--config", o.config},
		{"--base", o.base}, {"--head", o.head}, {"--release", o.release},
		{"--consumer-version", o.consumerVersion}, {"--producer-version", o.producerVersion},
		{"--image", o.image}, {"--cache-dir", o.cache},
	} {
		if option.value != "" {
			parts = append(parts, option.flag, option.value)
		}
	}
	if o.offline {
		parts = append(parts, "--offline-setup")
	}
	if o.human {
		parts = append(parts, "--human")
	} else if o.jsonOut {
		parts = append(parts, "--json")
	}
	if o.verbose {
		parts = append(parts, "--verbose")
	}
	parts = append(parts, "--expect-config", t.Manifest, "--allow-setup")
	for i, part := range parts {
		parts[i] = shellQuoteArg(part)
	}
	return strings.Join(parts, " ")
}

func (r *downstreamReport) runCheck(ctx context.Context, client *http.Client, o downstreamOptions) error {
	if o.eco != "" && !slices.Contains(setupRecipeEcosystems, o.eco) {
		return errors.New("unsupported ecosystem")
	}
	if len(o.packages) > 1 || len(o.repos) > 1 {
		return errors.New("select one consumer and package")
	}
	if o.dir != "" && (o.public || o.sha != "") {
		return errors.New("choose a local checkout or a public revision")
	}
	if o.dir == "" && (!o.public || len(o.repos) != 1) {
		return errors.New("use owner/repo, a local directory, or --consumer owner/repo with --public or --consumer-dir DIR")
	}
	if o.sha != "" && !revisionPattern.MatchString(o.sha) {
		return errors.New("review and supply --consumer-sha with a full commit SHA")
	}
	if o.public && o.allow {
		if !revisionPattern.MatchString(o.sha) {
			return errors.New("--allow-setup with a public consumer requires --consumer-sha and --expect-config (or omit --allow-setup in an interactive terminal)")
		}
		if o.expected == "" && o.config == "" {
			return errors.New("--allow-setup with a public consumer requires --expect-config (or --config), or omit --allow-setup in an interactive terminal")
		}
	}
	if o.offline && o.cache == "" {
		return errors.New("--offline-setup requires --cache-dir")
	}
	if _, err := producerBaseRevision(ctx, o); err != nil {
		return err
	}
	var overlayData []byte
	if o.config != "" {
		var err error
		overlayData, err = readBoundedFile(o.config, maxDownstreamConfig)
		if err != nil {
			return err
		}
	}

	var s downstreamSource
	var err error
	if o.dir != "" {
		repo := ""
		if len(o.repos) == 1 {
			repo = o.repos[0]
		}
		s, err = localDownstream(ctx, o.dir, repo)
	} else {
		s, err = publicDownstreamMetadata(ctx, client, o.repos[0], o.sha, o.config == "", true)
	}
	if err != nil {
		r.Targets = append(r.Targets, downstreamTarget{downstreamSource: s, Gap: err.Error()})
		return err
	}
	if o.config != "" {
		s.applyOverlay(overlayData)
	}

	target := downstreamTarget{downstreamSource: s}
	if err := target.loadManifest(o); err != nil {
		target.Gap = err.Error()
		r.Targets = append(r.Targets, target)
		return err
	}
	if o.eco == "" {
		if target.Config != nil {
			o.eco = target.Config.Ecosystem
		} else {
			baseFiles, err := producerBaseFiles(ctx, o)
			if err != nil {
				return err
			}
			o.eco, err = detectProducerEcosystem(baseFiles)
			if err != nil {
				target.Gap = err.Error()
				r.Targets = append(r.Targets, target)
				return err
			}
		}
		r.Ecosystem = o.eco
	}

	if err := normalizeDownstreamPackages(&o); err != nil {
		return err
	}
	p, pkg, err := producerInputs(ctx, o)
	r.Package = pkg
	if err != nil {
		target.Gap = err.Error()
		r.Targets = append(r.Targets, target)
		return err
	}
	r.Producer = &p
	o.pkg = pkg
	o.packages = []string{pkg}

	inferredPublic := false
	if target.Config == nil && o.public {
		h := newDiscoveryHTTPClient(client, "", "", true)
		snap, snapErr := loadPublicGitHubTree(ctx, h, "check", o.eco, githubInspection{repo: target.Repository, sha: target.Revision})
		if snapErr == nil {
			snapErr = snap.InspectionErr
			if _, exists := snap.Files[downstreamFile]; exists && snapErr == nil {
				snapErr = errors.New("stale verification: .commitkin.yml appeared at the selected revision")
			}
		}
		if snapErr != nil {
			target.Gap = snapErr.Error()
			r.Targets = append(r.Targets, target)
			return snapErr
		}
		if snap.Truncated {
			target.Gap = snap.inspectionError().Error()
		}
		target.Repository = snap.Repo.FullName
		target.files = snap.Files
		inferredPublic = true
	}

	err = r.selectTarget(ctx, &target, o)
	if err != nil {
		target.Gap = err.Error()
	}
	r.Targets = append(r.Targets, target)
	if err != nil {
		return err
	}
	if err := validateDownstreamExecOptions(o); err != nil {
		return err
	}

	var env environment
	if !o.allow {
		if !isInteractive() {
			if o.public {
				return fmt.Errorf("interactive approval requires a terminal; review the pinned config and run:\n  %s", pinnedCheckCommand(o, r.Targets[0]))
			}
			return errors.New("review the pinned sources and setup before using --allow-setup")
		}
		env, err = resolveDownstreamEnv(ctx, o.eco, r.Targets[0].Config, o.image)
		if err != nil {
			return err
		}
		approved, err := confirmDownstreamSetup(ctx, *r, r.Targets[0], env, o)
		if err != nil {
			return err
		}
		if !approved {
			return errors.New("setup not approved")
		}
	} else {
		env, err = resolveDownstreamEnv(ctx, o.eco, r.Targets[0].Config, o.image)
		if err != nil {
			return err
		}
	}

	if o.public {
		fullSource, err := publicDownstream(ctx, client, r.Targets[0].Repository, r.Targets[0].Revision, false)
		if err != nil {
			return err
		}
		if o.config != "" {
			fullSource.applyOverlay(overlayData)
		} else if inferredPublic {
			if _, exists := fullSource.files[downstreamFile]; exists {
				return errors.New("stale verification: .commitkin.yml appeared at the selected revision")
			}
			recheck := downstreamTarget{downstreamSource: fullSource}
			o.expected = r.Targets[0].Manifest
			if err := inferCheckTargetConfig(&recheck, o); err != nil {
				return err
			}
		} else {
			data, exists := fullSource.files[downstreamFile]
			if !exists || checksum(data.data) != r.Targets[0].Manifest {
				return errors.New("stale verification: .commitkin.yml changed")
			}
		}
		r.Targets[0].downstreamSource = fullSource
	}

	return r.executeDownstream(ctx, o, env)
}

func inferCheckTargetConfig(t *downstreamTarget, o downstreamOptions) error {
	var selected *evaluatedConsumer
	var gaps []string
	for _, wd := range discoverAppWorkdirs(o.eco, sortedTreeKeys(t.files)) {
		ev := evaluateConsumerTree(o.eco, o.pkg, t.files, wd)
		if !ev.Dependency.Found {
			continue
		}
		if ev.Status != "inferred" {
			gaps = append(gaps, wd+": "+strings.Join(ev.Gaps, ", "))
			continue
		}
		if o.expected != "" && ev.ConfigSHA256 != o.expected {
			continue
		}
		if selected != nil {
			return errors.New("multiple supported applications depend on this package, select a reviewed --expect-config digest from discover")
		}
		selected = &ev
	}
	if selected == nil {
		if o.expected != "" {
			return errors.New("stale verification: no supported application matches the reviewed configuration")
		}
		if len(gaps) > 0 {
			return fmt.Errorf("could not infer runnable setup without .commitkin.yml: %s", strings.Join(gaps, "; "))
		}
		return fmt.Errorf("no .commitkin.yml found and consumer does not appear to depend on %s", o.pkg)
	}
	t.Source = selected.ConfigSource
	t.Manifest = selected.ConfigSHA256
	t.Config = selected.Config
	return nil
}

func (r *downstreamReport) selectTarget(ctx context.Context, t *downstreamTarget, o downstreamOptions) error {
	if t.Config != nil {
		if o.eco != t.Config.Ecosystem || t.Config.Dependencies[o.pkg] == "" {
			return errors.New("consumer does not opt in for this ecosystem and package")
		}
		return nil
	}
	var registry setupRecipeBundle
	if o.registry != "" {
		raw, err := readBoundedFile(o.registry, maxSetupRecipeFileBytes)
		if err != nil {
			return err
		}
		registry, err = parseSetupRecipeBundle(raw, true)
		if err != nil {
			return err
		}
	}
	var err error
	t.Source, t.Recipe, err = selectDownstream(o.eco, t.Repository, t.Revision, o.packages, t.files, registry)
	if err != nil {
		return err
	}
	if t.Recipe != nil && t.Local {
		committed, err := committedDownstream(ctx, o.dir, t.Revision)
		if err != nil || committed.Digest != t.Digest {
			t.Recipe = nil
			return errors.New("stale setup recipe, local source differs from the selected revision or cannot be verified")
		}
	}
	if o.command == "init" {
		c, source, err := downstreamProposal(o.eco, t.files, o.packages, t.Recipe)
		if err != nil {
			return err
		}
		t.Source = source
		raw, err := yaml.Marshal(c)
		if err != nil {
			return err
		}
		if _, err = parseDownstream(raw); err != nil {
			return err
		}
		r.Preview = string(raw)
		r.Verdict = "preview"
		if o.write {
			f, err := os.OpenFile(filepath.Join(o.dir, downstreamFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if err != nil {
				return err
			}
			_, err = f.Write(raw)
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
			r.Written = true
			r.Verdict = "written"
		}
		return nil
	}
	if o.command == "check" {
		return inferCheckTargetConfig(t, o)
	}
	if t.Source == "ci" || t.Source == "fallback" {
		proposal, source, err := downstreamProposal(o.eco, t.files, o.packages, nil)
		if err != nil {
			return err
		}
		t.Source = source
		t.Config = &proposal
	}
	return errors.New("no maintained .commitkin.yml, review the suggested source separately")
}

func (r downstreamReport) printHuman() {
	for _, t := range r.Targets {
		origin := "public"
		if t.Local {
			origin = "local checkout"
		}
		if t.Overlay {
			origin += " with local config"
		}
		header := strings.TrimSpace(fmt.Sprintf("%s %s", t.Repository, t.Revision))
		if header != "" {
			fmt.Printf("%s (%s) %s\n", header, origin, t.Source)
		} else {
			fmt.Printf("(%s) %s\n", origin, t.Source)
		}
		if t.Manifest != "" {
			fmt.Println("Config SHA-256", t.Manifest)
		}
		if t.Config != nil && r.Ecosystem != "" && t.Config.Dependencies[r.Package] != "" {
			label := downstreamAdapters[r.Ecosystem].label
			fmt.Printf("%s · %s %s · %s\n", r.Package, label, t.Config.Runtime, t.Config.Dependencies[r.Package])
		}
		if t.Gap != "" && t.Gap != r.Error {
			fmt.Println("Gap", t.Gap)
		}
	}
	if r.Preview != "" {
		fmt.Print(r.Preview)
	}
	if r.Execution != nil {
		for _, a := range r.Execution.Attempts {
			fmt.Printf("%s %s (%d passed, %d failed, %d skipped, %d ms) %s\n", a.Side, a.Status, a.Passed, a.Failed, a.Skipped, a.Millis, a.Failure)
			if len(a.Loaded) > 0 {
				action := "Loaded"
				if r.Ecosystem == "rust" {
					action = "Linked"
				}
				fmt.Printf("  %s %s %s from %s\n", action, r.Package, a.Version, a.Loaded[0])
			}
		}
		if len(r.Execution.Attempts) == 0 {
			fmt.Println("No completed test attempts.")
		}
	} else if r.Command != "init" && len(r.Targets) > 0 {
		fmt.Println("No tests ran.")
	}
	if r.Error == "" || len(r.Targets) > 0 || r.Execution != nil {
		fmt.Println(r.Verdict)
	}
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, r.Error)
	}
}
