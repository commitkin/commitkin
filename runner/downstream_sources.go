package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

type resolvedSource struct {
	Name         string            `json:"name"`
	Kind         string            `json:"kind"` // run_in_repo | inventory_yaml | inventory_json
	Repo         string            `json:"repo,omitempty"`
	Path         string            `json:"path,omitempty"`
	RequestedRef string            `json:"requested_ref,omitempty"`
	Revision     string            `json:"revision,omitempty"`
	TreeSHA256   string            `json:"tree_sha256,omitempty"`
	Dirty        bool              `json:"dirty,omitempty"`
	FileHashes   map[string]string `json:"file_hashes,omitempty"`

	source downstreamSource
}

type resolvedSuite struct {
	Name           string            `json:"name"`
	Origin         string            `json:"origin"` // inline | run_in_repo | inventory_yaml | inventory_json | adhoc
	SourceName     string            `json:"source_name,omitempty"`
	SourceFile     string            `json:"source_file,omitempty"`
	SourceFileHash string            `json:"source_file_sha256,omitempty"`
	SourceRevision string            `json:"source_revision,omitempty"`
	Repo           string            `json:"repo,omitempty"`
	Path           string            `json:"path,omitempty"`
	Ref            string            `json:"ref,omitempty"`
	Workdir        string            `json:"workdir"`
	Ecosystem      string            `json:"ecosystem"`
	PackageManager string            `json:"package_manager"`
	Image          string            `json:"image"`
	Runtime        string            `json:"runtime,omitempty"`
	AptPackages    []string          `json:"apt_packages,omitempty"`
	Services       []string          `json:"services,omitempty"`
	ShmSize        string            `json:"shm_size,omitempty"`
	PidsLimit      int               `json:"pids_limit,omitempty"`
	Packages       []string          `json:"packages,omitempty"`
	Gemfile        string            `json:"gemfile,omitempty"`
	Setup          commandList       `json:"setup,omitempty"`
	BeforeBuild    commandList       `json:"before_build,omitempty"`
	Build          commandList       `json:"build,omitempty"`
	BeforeTest     commandList       `json:"before_test,omitempty"`
	Test           commandList       `json:"test,omitempty"`
	AfterTest      commandList       `json:"after_test,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	TimeoutSec     float64           `json:"timeout_sec"`
	NetworkTest    string            `json:"network_test"`
	VerifyMode     string            `json:"verify_mode"`
	Assumptions    []string          `json:"assumptions,omitempty"`
	Unresolved     map[string]string `json:"unresolved,omitempty"`

	// Internal link to the loaded source tree (for runInRepo or source-relative fixtures)
	sourceRef           *resolvedSource
	producerPackages    []string
	snapshot            *downstreamSource
	serviceDigests      map[string]string
	producerImageDigest string
	bridgeImageDigest   string
}

func inferProducerEcosystemAndPackages(files tree, explicitEco string, explicitPkgs []producerPackageSpec) (string, []producerPackageSpec, []string, error) {
	var assumptions []string
	eco := explicitEco
	if eco == "" {
		var detected []string
		if _, ok := files["package.json"]; ok {
			detected = append(detected, "npm")
		}
		for f := range files {
			if strings.HasSuffix(f, ".gemspec") && strings.Count(f, "/") <= 2 {
				detected = append(detected, "ruby")
				break
			}
		}
		if _, ok := files["pyproject.toml"]; ok {
			detected = append(detected, "python")
		}
		if _, ok := files["go.mod"]; ok {
			detected = append(detected, "go")
		}
		if _, ok := files["Cargo.toml"]; ok {
			detected = append(detected, "rust")
		}
		if len(detected) == 1 {
			eco = detected[0]
			assumptions = append(assumptions, fmt.Sprintf("inferred ecosystem=%s from producer manifests", eco))
		} else if len(detected) > 1 {
			return "", nil, nil, fmt.Errorf("multiple producer ecosystems detected (%s); set ecosystem explicitly in .commitkin.yml", strings.Join(detected, ", "))
		} else {
			return "", nil, nil, errors.New("could not infer producer ecosystem; set ecosystem explicitly in .commitkin.yml")
		}
	}

	if !supportedWorkerEcosystem(eco) {
		return "", nil, nil, fmt.Errorf("unsupported Downstream CI ecosystem %q (choose npm or ruby)", eco)
	}
	if len(explicitPkgs) > 0 {
		out := make([]producerPackageSpec, len(explicitPkgs))
		for i, p := range explicitPkgs {
			if p.Path == "" {
				p.Path = "."
			}
			out[i] = p
		}
		return eco, out, assumptions, nil
	}

	switch eco {
	case "npm":
		pkgs, note, err := discoverJSProducerPackages(files)
		if err != nil {
			return eco, nil, assumptions, err
		}
		if note != "" {
			assumptions = append(assumptions, note)
		}
		return eco, pkgs, assumptions, nil
	case "ruby":
		pkgs, note, err := discoverRubyProducerPackages(files)
		if err != nil {
			return eco, nil, assumptions, err
		}
		if note != "" {
			assumptions = append(assumptions, note)
		}
		return eco, pkgs, assumptions, nil
	}
	return "", nil, nil, fmt.Errorf("unsupported producer ecosystem %q", eco)
}

func discoverJSProducerPackages(files tree) ([]producerPackageSpec, string, error) {
	rootRaw, ok := files["package.json"]
	if !ok {
		return nil, "", errors.New("missing producer package.json")
	}
	var root struct {
		Name       string `json:"name"`
		Private    bool   `json:"private"`
		Workspaces any    `json:"workspaces"`
	}
	if err := json.Unmarshal(rootRaw.data, &root); err != nil {
		return nil, "", fmt.Errorf("invalid producer package.json: %w", err)
	}

	var patterns []string
	switch ws := root.Workspaces.(type) {
	case []any:
		for _, item := range ws {
			if s, ok := item.(string); ok {
				patterns = append(patterns, s)
			}
		}
	case map[string]any:
		if list, ok := ws["packages"].([]any); ok {
			for _, item := range list {
				if s, ok := item.(string); ok {
					patterns = append(patterns, s)
				}
			}
		}
	}
	if pnpmWS, ok := files["pnpm-workspace.yaml"]; ok {
		var wsDoc struct {
			Packages []string `yaml:"packages"`
		}
		if yaml.Unmarshal(pnpmWS.data, &wsDoc) == nil {
			patterns = append(patterns, wsDoc.Packages...)
		}
	}

	var found []producerPackageSpec
	seen := map[string]bool{}
	if len(patterns) > 0 {
		for _, file := range slices.Sorted(maps.Keys(files)) {
			if path.Base(file) != "package.json" || file == "package.json" {
				continue
			}
			dir := path.Dir(file)
			matched := false
			for _, pat := range patterns {
				pat = strings.TrimSuffix(strings.TrimPrefix(pat, "./"), "/")
				if strings.HasPrefix(pat, "!") {
					continue
				}
				if matchWorkspaceGlob(pat, dir) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			var sub struct {
				Name    string `json:"name"`
				Private bool   `json:"private"`
			}
			if json.Unmarshal(files[file].data, &sub) != nil || sub.Private || sub.Name == "" || seen[sub.Name] {
				continue
			}
			seen[sub.Name] = true
			found = append(found, producerPackageSpec{Name: sub.Name, Path: dir})
		}
		if len(found) > 0 {
			return found, fmt.Sprintf("inferred %d workspace producer package(s)", len(found)), nil
		}
	}
	if root.Name != "" {
		return []producerPackageSpec{{Name: root.Name, Path: "."}}, fmt.Sprintf("inferred producer package %s from package.json", root.Name), nil
	}
	return nil, "", errors.New("could not infer JS producer package name from package.json or workspaces")
}

func matchWorkspaceGlob(pattern, dir string) bool {
	if pattern == dir {
		return true
	}
	if strings.HasSuffix(pattern, "/*") {
		prefix := strings.TrimSuffix(pattern, "/*")
		return path.Dir(dir) == prefix
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		return dir == prefix || strings.HasPrefix(dir, prefix+"/")
	}
	ok, _ := path.Match(pattern, dir)
	return ok
}

func discoverRubyProducerPackages(files tree) ([]producerPackageSpec, string, error) {
	var found []producerPackageSpec
	for _, f := range slices.Sorted(maps.Keys(files)) {
		if !strings.HasSuffix(f, ".gemspec") {
			continue
		}
		dir := path.Dir(f)
		if dir != "." && strings.Count(dir, "/") > 1 {
			continue
		}
		name := strings.TrimSuffix(path.Base(f), ".gemspec")
		found = append(found, producerPackageSpec{Name: name, Path: dir})
	}
	if len(found) == 0 {
		return nil, "", errors.New("no .gemspec found in Ruby producer")
	}
	return found, fmt.Sprintf("inferred %d Ruby gem(s) from gemspec(s)", len(found)), nil
}

func defaultImageForEcosystem(eco, runtime string) string {
	switch eco {
	case "npm":
		if runtime == "" {
			runtime = "24"
		}
		return "node:" + runtime + "-bookworm"
	case "ruby":
		if runtime == "" {
			runtime = "3.4"
		}
		return "ruby:" + runtime + "-bookworm"
	default:
		return ""
	}
}

func inferConsumerDefaultsFromTree(s *resolvedSuite, files tree) {
	wd := s.Workdir
	if wd == "" {
		wd = "."
	}
	fileAt := func(rel string) (sourceFile, bool) {
		f, ok := files[workdirJoin(wd, rel)]
		return f, ok
	}

	// Explicit suite settings take precedence over the maintained consumer defaults.
	raw, ok := fileAt(downstreamFile)
	if !ok && wd != "." {
		raw, ok = files[downstreamFile]
	}
	if ok {
		if cfg, err := parseDownstream(raw.data); err == nil && (s.Ecosystem == "" || cfg.Ecosystem == s.Ecosystem) && (cfg.Workdir == wd || hasTreeFile(files, wd, downstreamFile) && cfg.Workdir == ".") {
			if s.Ecosystem == "" {
				s.Ecosystem = cfg.Ecosystem
			}
			if s.Runtime == "" && s.Image == "" && cfg.Runtime != "" {
				s.Runtime = cfg.Runtime
				s.Assumptions = append(s.Assumptions, fmt.Sprintf("reused runtime=%s from consumer .commitkin.yml", cfg.Runtime))
			}
			if len(s.Services) == 0 && len(cfg.Services) > 0 {
				s.Services = slices.Clone(cfg.Services)
			}
			if len(s.AptPackages) == 0 && len(cfg.AptPackages) > 0 {
				s.AptPackages = slices.Clone(cfg.AptPackages)
			}
			if len(s.Setup) == 0 && len(cfg.Setup) > 0 {
				for _, step := range cfg.Setup {
					s.Setup = append(s.Setup, commandSpec{Shell: step})
				}
			}
			names := s.Packages
			if len(names) == 0 {
				names = s.producerPackages
			}
			for _, pkg := range names {
				if len(s.Test) > 0 || len(s.Build) > 0 {
					break
				}
				if cmd := cfg.Dependencies[pkg]; cmd != "" {
					s.Test = commandList{{Shell: cmd}}
					s.Assumptions = append(s.Assumptions, fmt.Sprintf("reused test command from consumer .commitkin.yml for %s", pkg))
					break
				}
			}
		}
	}

	if s.Ecosystem == "npm" {
		if s.PackageManager == "" || s.PackageManager == "auto" {
			var pkg struct{ PackageManager string }
			if pj, ok := fileAt("package.json"); ok {
				_ = json.Unmarshal(pj.data, &pkg)
			}
			pm, _, _ := strings.Cut(pkg.PackageManager, "@")
			switch {
			case pm == "npm" || pm == "pnpm" || pm == "yarn":
				s.PackageManager = pm
			case hasTreeFile(files, wd, "pnpm-lock.yaml") || hasTreeFile(files, wd, "pnpm-workspace.yaml"):
				s.PackageManager = "pnpm"
				s.Assumptions = append(s.Assumptions, "inferred package_manager=pnpm from pnpm-lock.yaml")
			case hasTreeFile(files, wd, "yarn.lock"):
				s.PackageManager = "yarn"
				s.Assumptions = append(s.Assumptions, "inferred package_manager=yarn from yarn.lock")
			case hasTreeFile(files, wd, "package-lock.json"):
				s.PackageManager = "npm"
				s.Assumptions = append(s.Assumptions, "inferred package_manager=npm from package-lock.json")
			default:
				s.PackageManager = "npm"
				s.Assumptions = append(s.Assumptions, "defaulted package_manager=npm")
			}
		}
		if s.Image == "" && s.Runtime == "" {
			if v, err := detectManifestRuntime("npm", files, wd); err == nil && v != "" {
				s.Runtime = v
				s.Assumptions = append(s.Assumptions, fmt.Sprintf("inferred runtime=%s from consumer manifests", v))
			}
		}
		if len(s.Test) == 0 && len(s.Build) == 0 {
			if pj, ok := fileAt("package.json"); ok {
				var parsed struct {
					Scripts map[string]string `json:"scripts"`
				}
				if json.Unmarshal(pj.data, &parsed) == nil && strings.TrimSpace(parsed.Scripts["test"]) != "" {
					s.Test = commandList{{Shell: s.PackageManager + " test"}}
					s.Assumptions = append(s.Assumptions, fmt.Sprintf("inferred test=%s test from package.json scripts.test", s.PackageManager))
				}
			}
		}
	} else if s.Ecosystem == "ruby" {
		if s.PackageManager == "" || s.PackageManager == "auto" {
			s.PackageManager = "bundler"
		}
		if s.Image == "" && s.Runtime == "" {
			if v, err := detectManifestRuntime("ruby", files, wd); err == nil && v != "" {
				// Use major.minor for standard Ruby bookworm image tag unless full patch matches
				parts := strings.Split(v, ".")
				if len(parts) >= 2 {
					s.Runtime = parts[0] + "." + parts[1]
				} else {
					s.Runtime = v
				}
				s.Assumptions = append(s.Assumptions, fmt.Sprintf("inferred runtime=%s from consumer manifests", s.Runtime))
			}
		}
	}

	if s.Image == "" {
		s.Image = defaultImageForEcosystem(s.Ecosystem, s.Runtime)
		s.Assumptions = append(s.Assumptions, fmt.Sprintf("inferred image=%s", s.Image))
	}
}

func hasTreeFile(files tree, workdir, rel string) bool {
	_, ok := files[workdirJoin(workdir, rel)]
	return ok
}

func fetchSourceSnapshot(ctx context.Context, client *http.Client, baseDir string, src sourceConfig) (resolvedSource, error) {
	out := resolvedSource{
		Name:         src.Name,
		Repo:         src.Repo,
		Path:         src.Path,
		RequestedRef: src.Ref,
		FileHashes:   map[string]string{},
	}
	var ds downstreamSource
	var err error
	if src.Path != "" {
		abs := src.Path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(baseDir, abs)
		}
		ds, err = localDirSnapshot(ctx, abs, src.Repo)
		if err != nil {
			return out, fmt.Errorf("source %q (%s): %w", src.Name, src.Path, err)
		}
		out.Path = abs
		out.Revision = ds.Revision
		out.TreeSHA256 = ds.Digest
		if dirtyOut, derr := git(ctx, abs, nil, "status", "--porcelain"); derr == nil && len(strings.TrimSpace(string(dirtyOut))) > 0 {
			out.Dirty = true
		}
	} else {
		repo := normalizeGitHubRepo(src.Repo)
		sha, serr := resolveRemoteRef(ctx, client, repo, src.Ref)
		if serr != nil {
			return out, fmt.Errorf("source %q (%s@%s): %w", src.Name, repo, src.Ref, serr)
		}
		ds, err = publicDownstream(ctx, client, repo, sha, false)
		if err != nil {
			return out, fmt.Errorf("source %q (%s@%s): %w", src.Name, repo, sha, err)
		}
		out.Repo = repo
		out.Revision = sha
		out.TreeSHA256 = ds.Digest
	}
	out.source = ds

	kind := src.Kind
	if kind == "" || kind == "auto" {
		if src.Inventory != nil {
			ext := strings.ToLower(path.Ext(src.Inventory.File))
			if ext == ".json" {
				kind = "inventory_json"
			} else {
				kind = "inventory_yaml"
			}
		} else if len(discoverRunInRepoFiles(ds.files, src.TestsDir)) > 0 {
			kind = "run_in_repo"
		} else {
			return out, fmt.Errorf("source %q: could not infer source kind (no tests/*.ts found and no inventory configured)", src.Name)
		}
	}
	out.Kind = kind
	return out, nil
}

// localDirSnapshot snapshots a local directory (Git checkout or plain directory for fixtures/tests).
func localDirSnapshot(ctx context.Context, dir, repo string) (downstreamSource, error) {
	if s, err := localDownstream(ctx, dir, repo); err == nil {
		return s, nil
	}
	// Fallback for non-git local directories (e.g., fixture source directories)
	s := downstreamSource{Repository: repo, Local: true, files: tree{}, links: map[string]bool{}}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return s, err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return s, fmt.Errorf("directory not found: %s", dir)
	}
	err = filepath.WalkDir(abs, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if p == abs {
			return nil
		}
		rel, err := filepath.Rel(abs, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if excludedSource(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := s.validateLink(rel, target); err != nil {
				return err
			}
			s.files[rel] = regularFile([]byte(target))
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		s.files[rel] = sourceFile{data: data, executable: fi.Mode()&0111 != 0}
		return nil
	})
	if err != nil {
		return s, err
	}
	s.Digest = s.digest()
	return s, nil
}

func normalizeGitHubRepo(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "https://github.com/")
	raw = strings.TrimPrefix(raw, "http://github.com/")
	raw = strings.TrimPrefix(raw, "git@github.com:")
	raw = strings.TrimSuffix(raw, ".git")
	raw = strings.Trim(raw, "/")
	return raw
}

func resolveRemoteRef(ctx context.Context, client *http.Client, repo, ref string) (string, error) {
	if !validRepo(repo) {
		return "", fmt.Errorf("invalid GitHub repository %q", repo)
	}
	if revisionPattern.MatchString(ref) {
		return ref, nil
	}
	target := ref
	if target == "" {
		target = "HEAD"
	}
	reqURL := "https://api.github.com/repos/" + repo + "/commits/" + target
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	resp, err := request(ctx, client, "GET", reqURL, token, nil)
	if err != nil {
		return "", fmt.Errorf("resolve %s@%s: %w", repo, target, err)
	}
	defer resp.Body.Close()
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&commit); err != nil || !revisionPattern.MatchString(commit.SHA) {
		return "", fmt.Errorf("could not resolve commit SHA for %s@%s", repo, target)
	}
	return commit.SHA, nil
}

func discoverRunInRepoFiles(files tree, explicitDir string) []string {
	dirs := []string{"tests", "src/tests"}
	if explicitDir != "" {
		dirs = []string{strings.Trim(explicitDir, "/")}
	}
	var found []string
	for _, dir := range dirs {
		prefix := dir + "/"
		for _, f := range slices.Sorted(maps.Keys(files)) {
			rel, ok := strings.CutPrefix(f, prefix)
			if !ok {
				continue
			}
			parts := strings.Split(rel, "/")
			skip := false
			for _, p := range parts {
				if strings.HasPrefix(p, "_") || p == "fixtures" || p == "shared" || p == "utils" {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			base := parts[len(parts)-1]
			if strings.HasSuffix(base, ".d.ts") || strings.HasSuffix(base, ".test.ts") || strings.HasSuffix(base, ".spec.ts") {
				continue
			}
			ext := path.Ext(base)
			if ext == ".ts" || ext == ".mts" || ext == ".js" || ext == ".mjs" {
				found = append(found, f)
			}
		}
		if len(found) > 0 {
			break
		}
	}
	return found
}

func filterSuiteName(name string, include, exclude []string) bool {
	if len(include) > 0 && !slices.Contains(include, name) && !slices.Contains(include, path.Base(name)) {
		return false
	}
	if slices.Contains(exclude, name) || slices.Contains(exclude, path.Base(name)) {
		return false
	}
	return true
}

func expandSourceSuites(srcCfg sourceConfig, rs *resolvedSource, defaultEco string, producerPkgs []string) ([]resolvedSuite, error) {
	switch rs.Kind {
	case "run_in_repo":
		files := discoverRunInRepoFiles(rs.source.files, srcCfg.TestsDir)
		var suites []resolvedSuite
		for _, relFile := range files {
			name := strings.TrimSuffix(relFile, path.Ext(relFile))
			if !filterSuiteName(name, srcCfg.Include, srcCfg.Exclude) {
				continue
			}
			fileHash := checksum(rs.source.files[relFile].data)
			rs.FileHashes[relFile] = fileHash
			eco := defaultEco
			if eco == "" {
				eco = "npm"
			}
			s := resolvedSuite{
				Name:             rs.Name + ":" + name,
				Origin:           "run_in_repo",
				SourceName:       rs.Name,
				SourceFile:       relFile,
				SourceFileHash:   fileHash,
				SourceRevision:   rs.Revision,
				Workdir:          ".",
				Ecosystem:        eco,
				PackageManager:   "auto",
				producerPackages: producerPkgs,
				TimeoutSec:       900,
				NetworkTest:      "none",
				VerifyMode:       "auto",
				Unresolved: map[string]string{
					"consumer_repo": "unresolved (evaluated in isolated worker from " + relFile + ")",
					"consumer_ref":  "unresolved (evaluated in isolated worker)",
					"commands":      "unresolved (evaluated in isolated worker)",
					"callbacks":     "unresolved (evaluated in isolated worker)",
				},
				sourceRef: rs,
			}
			applySuiteOverrides(&s, srcCfg.Overrides)
			suites = append(suites, s)
		}
		return suites, nil

	case "inventory_yaml", "inventory_json":
		if srcCfg.Inventory == nil {
			return nil, fmt.Errorf("source %q: inventory configuration is required for %s", rs.Name, rs.Kind)
		}
		invFile := path.Clean(srcCfg.Inventory.File)
		raw, ok := rs.source.files[invFile]
		if !ok {
			return nil, fmt.Errorf("source %q: inventory file %q not found", rs.Name, invFile)
		}
		fileHash := checksum(raw.data)
		rs.FileHashes[invFile] = fileHash

		var root any
		if rs.Kind == "inventory_json" {
			if err := json.Unmarshal(raw.data, &root); err != nil {
				return nil, fmt.Errorf("source %q: parse %s: %w", rs.Name, invFile, err)
			}
		} else {
			if err := yaml.Unmarshal(raw.data, &root); err != nil {
				return nil, fmt.Errorf("source %q: parse %s: %w", rs.Name, invFile, err)
			}
		}

		entries, err := selectInventoryEntries(root, srcCfg.Inventory.EntriesPath)
		if err != nil {
			return nil, fmt.Errorf("source %q (%s): %w", rs.Name, invFile, err)
		}

		fields := srcCfg.Inventory.Fields
		fieldKey := func(logical, fallback string) string {
			if v := fields[logical]; v != "" {
				return v
			}
			return fallback
		}

		var suites []resolvedSuite
		for _, entry := range entries {
			name := stringFromMap(entry.fields, fieldKey("name", "name"))
			if name == "" {
				name = entry.key
			}
			if name == "" || !filterSuiteName(name, srcCfg.Include, srcCfg.Exclude) {
				continue
			}
			s := resolvedSuite{
				Name:             rs.Name + ":" + name,
				Origin:           rs.Kind,
				SourceName:       rs.Name,
				SourceFile:       invFile,
				SourceFileHash:   fileHash,
				SourceRevision:   rs.Revision,
				Workdir:          ".",
				Ecosystem:        defaultEco,
				PackageManager:   "auto",
				producerPackages: producerPkgs,
				TimeoutSec:       900,
				NetworkTest:      "none",
				VerifyMode:       "auto",
				Env:              map[string]string{},
				sourceRef:        rs,
			}
			applySuiteOverrides(&s, srcCfg.Inventory.Defaults)

			if v := stringFromMap(entry.fields, fieldKey("repo", "repo")); v != "" {
				s.Repo = normalizeGitHubRepo(v)
			}
			if v := stringFromMap(entry.fields, fieldKey("path", "path")); v != "" {
				rel, err := validateSourceRelativePath(v)
				if err != nil {
					return nil, fmt.Errorf("source %q (%s) suite %q: %w", rs.Name, invFile, name, err)
				}
				s.Path = rel
			}
			if v := stringFromMap(entry.fields, fieldKey("ref", "ref")); v != "" {
				s.Ref = v
			} else if v := stringFromMap(entry.fields, "branch"); v != "" && fields["ref"] == "" {
				s.Ref = v
			}
			if v := stringFromMap(entry.fields, fieldKey("workdir", "workdir")); v != "" {
				if v != "." && !safePath(v) {
					return nil, fmt.Errorf("source %q (%s) suite %q: invalid workdir %q", rs.Name, invFile, name, v)
				}
				s.Workdir = v
			}
			if v := stringFromMap(entry.fields, fieldKey("gemfile", "gemfile")); v != "" {
				s.Gemfile = v
			}
			if cmds := commandsFromAny(entry.fields[fieldKey("setup", "setup")]); len(cmds) > 0 {
				s.Setup = cmds
			}
			if cmds := commandsFromAny(entry.fields[fieldKey("build", "build")]); len(cmds) > 0 {
				s.Build = cmds
			}
			if cmds := commandsFromAny(entry.fields[fieldKey("test", "test")]); len(cmds) > 0 {
				s.Test = cmds
			}
			if envMap := stringMapFromAny(entry.fields[fieldKey("env", "env")]); len(envMap) > 0 {
				for k, v := range envMap {
					s.Env[k] = v
				}
			}
			if svcs := stringSliceFromAny(entry.fields[fieldKey("services", "services")]); len(svcs) > 0 {
				s.Services = svcs
			}
			if apts := stringSliceFromAny(entry.fields[fieldKey("apt_packages", "apt_packages")]); len(apts) > 0 {
				s.AptPackages = apts
			}
			if rt := stringFromMap(entry.fields, fieldKey("runtime", "runtime")); rt != "" {
				s.Runtime = rt
			}
			if mins := stringFromMap(entry.fields, fieldKey("timeout_minutes", "timeout_minutes")); mins != "" {
				if d, derr := parsePositiveDuration(mins + "m"); derr == nil {
					s.TimeoutSec = d.Seconds()
				}
			}

			applySuiteOverrides(&s, srcCfg.Overrides)
			suites = append(suites, s)
		}
		return suites, nil
	default:
		return nil, fmt.Errorf("unsupported source kind %q", rs.Kind)
	}
}

func validateSourceRelativePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "\\") {
		return "", fmt.Errorf("inventory path %q must be a safe relative path within the source repository", raw)
	}
	trimmed = strings.TrimPrefix(trimmed, "./")
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" || !safePath(trimmed) {
		return "", fmt.Errorf("inventory path %q must be a safe relative path within the source repository", raw)
	}
	return trimmed, nil
}

type inventoryEntry struct {
	key    string
	fields map[string]any
}

func selectInventoryEntries(root any, entriesPath string) ([]inventoryEntry, error) {
	cur := root
	if strings.TrimSpace(entriesPath) != "" {
		for part := range strings.SplitSeq(entriesPath, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("entries_path %q does not resolve to an object at %q", entriesPath, part)
			}
			cur = m[part]
		}
	}
	var out []inventoryEntry
	switch typed := cur.(type) {
	case []any:
		for i, item := range typed {
			if m, ok := item.(map[string]any); ok {
				out = append(out, inventoryEntry{key: fmt.Sprintf("entry-%d", i+1), fields: m})
			} else if s, ok := item.(string); ok {
				out = append(out, inventoryEntry{key: s, fields: map[string]any{"name": s, "repo": s}})
			}
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(typed)) {
			if m, ok := typed[k].(map[string]any); ok {
				out = append(out, inventoryEntry{key: k, fields: m})
			}
		}
	default:
		return nil, errors.New("inventory entries_path did not resolve to a list or mapping")
	}
	return out, nil
}

func stringFromMap(m map[string]any, key string) string {
	if m == nil || key == "" {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case fmt.Stringer:
		return strings.TrimSpace(t.String())
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", t))
	}
}

func commandsFromAny(v any) commandList {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return nil
		}
		return commandList{{Shell: s}}
	case []any:
		var out commandList
		for _, item := range t {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, commandSpec{Shell: strings.TrimSpace(s)})
			}
		}
		return out
	}
	return nil
}

func stringSliceFromAny(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range list {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func stringMapFromAny(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, val := range m {
		if val != nil {
			out[k] = fmt.Sprintf("%v", val)
		}
	}
	return out
}

func applySuiteOverrides(s *resolvedSuite, ov *suiteConfig) {
	if ov == nil {
		return
	}
	if ov.Ecosystem != "" {
		s.Ecosystem = ov.Ecosystem
	}
	if ov.PackageManager != "" {
		s.PackageManager = ov.PackageManager
	}
	if ov.Image != "" {
		s.Image = ov.Image
	}
	if ov.Runtime != "" {
		s.Runtime = ov.Runtime
	}
	if len(ov.AptPackages) > 0 {
		s.AptPackages = slices.Clone(ov.AptPackages)
	}
	if len(ov.Services) > 0 {
		s.Services = slices.Clone(ov.Services)
	}
	if ov.ShmSize != "" {
		s.ShmSize = ov.ShmSize
	}
	if ov.PidsLimit > 0 {
		s.PidsLimit = ov.PidsLimit
	}
	if len(ov.Packages) > 0 {
		s.Packages = slices.Clone(ov.Packages)
	}
	if ov.Gemfile != "" {
		s.Gemfile = ov.Gemfile
	}
	if len(ov.Setup) > 0 {
		s.Setup = slices.Clone(ov.Setup)
	}
	if len(ov.BeforeBuild) > 0 {
		s.BeforeBuild = slices.Clone(ov.BeforeBuild)
	}
	if len(ov.Build) > 0 {
		s.Build = slices.Clone(ov.Build)
	}
	if len(ov.BeforeTest) > 0 {
		s.BeforeTest = slices.Clone(ov.BeforeTest)
	}
	if len(ov.Test) > 0 {
		s.Test = slices.Clone(ov.Test)
	}
	if len(ov.AfterTest) > 0 {
		s.AfterTest = slices.Clone(ov.AfterTest)
	}
	if len(ov.Env) > 0 {
		if s.Env == nil {
			s.Env = map[string]string{}
		}
		for k, v := range ov.Env {
			s.Env[k] = v
		}
	}
	if ov.Timeout != "" {
		if d, err := parsePositiveDuration(ov.Timeout); err == nil {
			s.TimeoutSec = d.Seconds()
		}
	}
	if ov.Network != nil && ov.Network.Test != "" {
		s.NetworkTest = ov.Network.Test
	}
	if ov.VerifyMode != "" {
		s.VerifyMode = ov.VerifyMode
	}
}
