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
	public, allow, write, human, verbose, offline                  bool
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
	Ecosystem string              `json:"ecosystem"`
	Package   string              `json:"package,omitempty"`
	Targets   []downstreamTarget  `json:"targets"`
	Producer  *downstreamProducer `json:"producer,omitempty"`
	Preview   string              `json:"preview,omitempty"`
	Written   bool                `json:"written,omitempty"`
	Execution *downstreamRun      `json:"execution,omitempty"`
	Verdict   string              `json:"verdict"`
	Error     string              `json:"error,omitempty"`
}

func anonymousDownstream(args []string) bool {
	for _, arg := range args[1:] {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		key, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch key {
		case "public", "consumer-dir", "consumer-sha", "config", "expect-config", "allow-setup", "package", "ecosystem", "base", "head", "release", "image", "consumer-version", "producer-version", "registry", "cache-dir", "offline-setup":
			return true
		case "consumer":
			if args[0] == "discover" {
				return true
			}
		}
	}
	return false
}

func runDownstream(ctx context.Context, client *http.Client, args []string) int {
	o := downstreamOptions{command: args[0]}
	fs := flag.NewFlagSet(o.command, flag.ContinueOnError)
	fs.StringVar(&o.eco, "ecosystem", "python", "consumer ecosystem: npm (including TypeScript), python, go, rust, ruby")
	fs.Func("package", "upstream package (repeat for init)", func(s string) error { o.packages = append(o.packages, s); return nil })
	fs.Func("consumer", "owner/repo (repeat for discovery)", func(s string) error {
		if !validRepo(s) {
			return errors.New("expected owner/repo")
		}
		o.repos = append(o.repos, s)
		return nil
	})
	fs.BoolVar(&o.human, "human", false, "readable summary instead of JSON")
	fs.StringVar(&o.dir, "consumer-dir", "", "local consumer Git root, including uncommitted changes")
	if o.command == "init" || o.command == "discover" {
		fs.StringVar(&o.registry, "registry", "", "local setup recipe JSON for selection only")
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
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	report := downstreamReport{Version: 1, Command: o.command, Ecosystem: o.eco, Verdict: "incomplete", Targets: []downstreamTarget{}}
	if err == nil && fs.NArg() != 0 {
		err = errors.New("unexpected positional argument")
	}
	if err == nil {
		err = report.run(localOutput(ctx, o.verbose), client, o)
	}
	if err != nil {
		report.Error = err.Error()
	}
	if o.human {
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
	if !slices.Contains(setupRecipeEcosystems, o.eco) {
		return errors.New("unsupported ecosystem")
	}
	if len(o.packages) > 1 && o.command != "init" || len(o.repos) > 1 && o.command != "discover" {
		return errors.New("select one consumer and package")
	}
	if o.dir != "" && (o.public || o.sha != "") {
		return errors.New("choose a local checkout or a public revision")
	}
	if o.command == "check" && (len(o.repos) != 1 || o.dir == "" && !o.public) {
		return errors.New("use --consumer owner/repo with --public or --consumer-dir DIR")
	}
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
	if o.command == "check" {
		p, pkg, err := producerInputs(ctx, o)
		if err != nil {
			return err
		}
		r.Producer = &p
		o.pkg = pkg
	}
	if o.pkg == "" {
		return errors.New("supply --package NAME")
	}
	r.Package = o.pkg
	if o.command == "init" || o.command == "verify" && !o.public && o.sha == "" && len(o.repos) == 0 {
		if o.dir == "" {
			o.dir = "."
		}
	}
	if o.dir != "" && len(o.repos) == 0 {
		o.repos = []string{""}
	}
	if o.registry != "" && o.dir == "" && (len(o.repos) != 1 || !revisionPattern.MatchString(o.sha)) {
		return errors.New("--registry requires --consumer-dir DIR or --consumer owner/repo with a full --consumer-sha")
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
	started := time.Now()
	run := &downstreamRun{Release: o.release, ConsumerVersion: o.consumerVersion, ProducerVersion: o.producerVersion, Started: started.UTC()}
	r.Execution = run
	err := run.execute(ctx, o, r.Targets[0], r.Producer)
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

func (r *downstreamReport) selectTarget(ctx context.Context, t *downstreamTarget, o downstreamOptions) error {
	if o.config != "" {
		data, err := readBoundedFile(o.config, maxDownstreamConfig)
		if err != nil {
			return err
		}
		t.Overlay = true
		t.files[downstreamFile] = regularFile(data)
		t.Digest = t.digest()
	}
	data, exists := t.files[downstreamFile]
	var registry setupRecipeBundle
	if !exists && o.registry != "" {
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
	t.Source, t.Recipe, err = selectDownstream(o.eco, t.Repository, t.Revision, o.pkg, t.files, registry)
	if err != nil {
		return err
	}
	if t.Recipe != nil && t.Local {
		committed := downstreamSource{links: map[string]bool{}}
		committed.files, err = readCommittedSource(ctx, o.dir, t.Revision, committed.links)
		if err != nil || committed.digest() != t.Digest {
			t.Recipe = nil
			return errors.New("stale setup recipe, local source differs from the selected revision or cannot be verified")
		}
	}
	if o.command == "init" {
		if exists {
			return errors.New(".commitkin.yml already exists, refusing to replace it")
		}
		if t.Recipe != nil && len(o.packages) > 1 {
			return errors.New("review registry targets one at a time")
		}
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
	if !exists {
		if t.Source == "ci" || t.Source == "fallback" {
			pkgs := o.packages
			if len(pkgs) == 0 || o.command != "init" {
				pkgs = []string{o.pkg}
			}
			proposal, source, err := downstreamProposal(o.eco, t.files, pkgs, nil)
			if err != nil {
				return err
			}
			t.Source = source
			t.Config = &proposal
		}
		return errors.New("no maintained .commitkin.yml, review the suggested source separately")
	}
	t.Manifest = checksum(data.data)
	if o.expected != "" && t.Manifest != o.expected {
		return errors.New("stale verification: .commitkin.yml changed")
	}
	c, err := parseDownstream(data.data)
	if err != nil {
		return err
	}
	t.Config = &c
	if o.eco != c.Ecosystem || c.Dependencies[o.pkg] == "" {
		return errors.New("consumer does not opt in for this ecosystem and package")
	}
	return nil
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
		fmt.Printf("%s %s (%s) %s\n", t.Repository, t.Revision, origin, t.Source)
		if t.Manifest != "" {
			fmt.Println("Config SHA-256", t.Manifest)
		}
		if t.Config != nil {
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
	} else {
		fmt.Println("No tests ran.")
	}
	fmt.Println(r.Verdict)
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, r.Error)
	}
}
