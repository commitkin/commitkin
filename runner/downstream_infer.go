package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v4"
	"golang.org/x/mod/modfile"
)

type ciProposal struct {
	workdir     string
	runtime     string
	setup       []string
	services    []string
	aptPackages []string
	command     string
	found       bool
}

var (
	erbTagPattern     = regexp.MustCompile(`<%[\s\S]*?%>`)
	rubyLockVersionRe = regexp.MustCompile(`(?m)^RUBY VERSION\s*\n\s+ruby\s+([0-9]+(?:\.[0-9]+){1,2})`)
	rubyGemfileVerRe  = regexp.MustCompile(`(?m)^\s*ruby\s+['"](?:ruby-)?([0-9]+(?:\.[0-9]+){1,2})['"]`)
	nodeLiteralTestRe = regexp.MustCompile(`^node --test(?: [a-zA-Z0-9_./*+-]+)*$`)
	unsupportedNpmRe  = regexp.MustCompile(`(?i)\b(vitest|jest|mocha|ava|tap|playwright|cypress|karma)\b|^\s*(?:bun|deno)\s+test\b`)
	railsSystemTestRe = regexp.MustCompile(`(?i)\b(?:bin/rails|bundle\s+exec\s+rails|rails)\s+(?:db:(?:test:)?prepare\s+)?test:(?:system|all)\b`)
	railsDBPrepareRe  = regexp.MustCompile(`^(?:bin/rails|bundle\s+exec\s+rails)\s+db:(?:test:)?prepare$`)
	pgMajorVersionRe  = regexp.MustCompile(`^postgres:(1[4-8])(?:[-.].*)?$`)
	redis7VersionRe   = regexp.MustCompile(`^redis:7(?:[-.].*)?$`)
	valkey8VersionRe  = regexp.MustCompile(`^valkey:8(?:[-.].*)?$`)
)

func workdirJoin(workdir, rel string) string {
	if workdir == "" || workdir == "." {
		return path.Clean(rel)
	}
	return path.Clean(path.Join(workdir, rel))
}

func workdirPrefix(workdir string) string {
	if workdir == "" || workdir == "." {
		return ""
	}
	return strings.TrimSuffix(path.Clean(workdir), "/") + "/"
}

func trimWorkdir(workdir, file string) (string, bool) {
	prefix := workdirPrefix(workdir)
	if prefix == "" {
		return file, true
	}
	return strings.CutPrefix(file, prefix)
}

func isSystemTestJob(jobID string, job *yaml.Node) bool {
	id := strings.ToLower(jobID)
	name := strings.ToLower(scalarValue(mapLookup(job, "name")))
	return strings.Contains(id, "system") || strings.Contains(name, "system test") || strings.Contains(name, "e2e")
}

func extractCIJobServices(job *yaml.Node) ([]string, error) {
	services := mapLookup(job, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return nil, nil
	}
	var out []string
	for i := 0; i+1 < len(services.Content); i += 2 {
		key := strings.TrimSpace(services.Content[i].Value)
		val := services.Content[i+1]
		image := strings.TrimSpace(scalarValue(mapLookup(val, "image")))
		if image == "" {
			image = strings.TrimSpace(scalarValue(val))
		}
		imgBase := strings.ToLower(image)
		service := strings.ToLower(key)
		if image != "" {
			imgBase = path.Base(imgBase)
			service, _, _ = strings.Cut(imgBase, ":")
		}
		switch service {
		case "postgres", "postgresql":
			if imgBase == "" || imgBase == "postgres" || imgBase == "postgres:latest" {
				if !slices.Contains(out, "postgres:18") {
					out = append(out, "postgres:18")
				}
				continue
			}
			if m := pgMajorVersionRe.FindStringSubmatch(imgBase); m != nil {
				svc := "postgres:" + m[1]
				if !slices.Contains(out, svc) {
					out = append(out, svc)
				}
				continue
			}
			return nil, fmt.Errorf("CI test job requires unsupported service %q; supported postgres versions are 14–18", image)
		case "redis":
			if imgBase == "" || imgBase == "redis" || imgBase == "redis:latest" || redis7VersionRe.MatchString(imgBase) {
				if !slices.Contains(out, "redis:7") {
					out = append(out, "redis:7")
				}
				continue
			}
			return nil, fmt.Errorf("CI test job requires unsupported service %q; supported redis version is redis:7", image)
		case "valkey":
			if imgBase == "" || imgBase == "valkey" || imgBase == "valkey:latest" || valkey8VersionRe.MatchString(imgBase) {
				if !slices.Contains(out, "valkey:8") {
					out = append(out, "valkey:8")
				}
				continue
			}
			return nil, fmt.Errorf("CI test job requires unsupported service %q; supported valkey version is valkey:8", image)
		}
		label := image
		if label == "" {
			label = key
		}
		return nil, fmt.Errorf("CI test job requires unsupported service %q; supported services are postgres:14..18, redis:7, valkey:8", label)
	}
	return out, nil
}

func inferFromCI(eco string, files tree, workflowData []byte, scope string) (ciProposal, string, error) {
	var res ciProposal
	adapter := downstreamAdapters[eco]
	var doc yaml.Node
	if err := yaml.Unmarshal(workflowData, &doc); err != nil {
		return res, "", err
	}
	root := documentMapping(&doc)
	jobs := mapLookup(root, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return res, "", nil
	}

	unsupportedHint := ""
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		jobID := jobs.Content[i].Value
		job := jobs.Content[i+1]
		steps := mapLookup(job, "steps")
		if steps == nil || steps.Kind != yaml.SequenceNode || classifySideEffectJob(jobID, job) != "" {
			continue
		}
		systemJob := eco == "ruby" && isSystemTestJob(jobID, job)
		setup := make(map[string][]string)
		rubyPrepare := make(map[string]bool)
		var aptPackages []string
		defaultDir := extractDefaultWorkdir(job)
		if defaultDir == "" {
			defaultDir = extractDefaultWorkdir(root)
		}
		runtime := ""
		for _, step := range steps.Content {
			if classifyUnsafeStep(step, eco) != "" || containsSecretRef(step) || mapLookup(step, "if") != nil {
				continue
			}
			uses := scalarValue(mapLookup(step, "uses"))
			if strings.HasPrefix(uses, adapter.action+"@") {
				withNode := mapLookup(step, "with")
				if v := proposalRuntime(eco, scalarValue(mapLookup(withNode, adapter.versionKey))); v != "" {
					runtime = v
				} else if vf := scalarValue(mapLookup(withNode, adapter.versionKey+"-file")); vf != "" && safePath(vf) {
					if f, ok := files[vf]; ok {
						if v := parseRuntimeFile(eco, vf, f.data); v != "" {
							runtime = v
						}
					}
				}
			}
			workdir := scalarValue(mapLookup(step, "working-directory"))
			if workdir == "" {
				workdir = defaultDir
			}
			workdir = path.Clean(workdir)
			if (workdir != "." && !safePath(workdir)) || (scope != "" && workdir != scope) {
				continue
			}
			runScript := scalarValue(mapLookup(step, "run"))
			if systemJob {
				if runScript != "" && unsupportedHint == "" {
					unsupportedHint = "CI workflow only defines browser system tests (test:system); non-system Minitest tests are required"
				}
				continue
			}
			for _, pkg := range extractAptPackagesFromRun(runScript) {
				if !slices.Contains(aptPackages, pkg) {
					aptPackages = append(aptPackages, pkg)
				}
			}
			for line := range strings.Lines(runScript) {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if _, err := commandArgs(eco, line, true); err == nil {
					if eco != "python" {
						setup[workdir] = []string{line}
					} else {
						setup[workdir] = append(setup[workdir], line)
					}
					continue
				}
				if eco == "ruby" && railsDBPrepareRe.MatchString(line) {
					rubyPrepare[workdir] = true
					continue
				}
				if _, err := commandArgs(eco, line, false); err == nil {
					if len(setup) > 0 && len(setup[workdir]) == 0 {
						continue
					}
					cmd := line
					if eco == "ruby" && rubyPrepare[workdir] {
						cmd = attachRailsDBPrepare(cmd)
					}
					services, svcErr := extractCIJobServices(job)
					if svcErr != nil {
						return res, "", svcErr
					}
					wd := workdir
					if wd == "." {
						wd = ""
					}
					res = ciProposal{
						workdir:     wd,
						runtime:     runtime,
						setup:       setup[workdir],
						services:    services,
						aptPackages: aptPackages,
						command:     cmd,
						found:       true,
					}
					return res, "", nil
				}
				if unsupportedHint == "" {
					switch eco {
					case "ruby":
						if railsSystemTestRe.MatchString(line) {
							unsupportedHint = "CI test job only runs browser system tests; non-system Minitest or RSpec tests are required"
						}
					case "npm":
						if m := unsupportedNpmRe.FindString(line); m != "" {
							unsupportedHint = fmt.Sprintf("CI test job runs %s; Commitkin account-free npm checks currently support node --test only", strings.TrimSpace(m))
						}
					}
				}
			}
		}
	}
	return res, unsupportedHint, nil
}

func attachRailsDBPrepare(cmd string) string {
	fields := strings.Fields(cmd)
	if len(fields) >= 2 && fields[0] == "bin/rails" && fields[1] == "test" {
		return "bin/rails db:test:prepare " + strings.Join(fields[1:], " ")
	}
	if len(fields) >= 4 && fields[0] == "bundle" && fields[1] == "exec" && fields[2] == "rails" && fields[3] == "test" {
		return "bundle exec rails db:test:prepare " + strings.Join(fields[3:], " ")
	}
	return cmd
}

func extractAptPackagesFromRun(script string) []string {
	joined := strings.ReplaceAll(script, "\\\r\n", " ")
	joined = strings.ReplaceAll(joined, "\\\n", " ")
	var out []string
	for line := range strings.Lines(joined) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, segment := range splitShellSegments(line) {
			fields := strings.Fields(segment)
			i := 0
			for i < len(fields) && (fields[i] == "sudo" || strings.Contains(fields[i], "=")) {
				i++
			}
			if i >= len(fields) || (fields[i] != "apt-get" && fields[i] != "apt") {
				continue
			}
			i++
			installIdx := -1
			for j := i; j < len(fields); j++ {
				if fields[j] == "install" {
					installIdx = j
					break
				}
			}
			if installIdx < 0 {
				continue
			}
			skipNext := false
			for _, tok := range fields[installIdx+1:] {
				if skipNext {
					skipNext = false
					continue
				}
				if tok == "-o" || tok == "-t" || tok == "--option" || tok == "--target-release" {
					skipNext = true
					continue
				}
				if strings.HasPrefix(tok, "-") || strings.ContainsAny(tok, "$`\"'()") {
					continue
				}
				if recipeAptPkgRe.MatchString(tok) && !slices.Contains(out, tok) {
					out = append(out, tok)
				}
			}
		}
	}
	return out
}

func splitShellSegments(line string) []string {
	line = strings.ReplaceAll(line, "&&", "\n")
	line = strings.ReplaceAll(line, ";", "\n")
	return strings.Split(line, "\n")
}

func parseRuntimeFile(eco, filename string, data []byte) string {
	base := strings.ToLower(path.Base(filename))
	if eco == "go" && base == "go.mod" {
		f, err := modfile.Parse("go.mod", data, nil)
		if err != nil {
			f, err = modfile.ParseLax("go.mod", data, nil)
			if err != nil {
				return ""
			}
		}
		if f.Toolchain != nil {
			if v := proposalRuntime("go", f.Toolchain.Name); v != "" {
				return v
			}
		}
		if f.Go != nil {
			return proposalRuntime("go", f.Go.Version)
		}
		return ""
	}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return proposalRuntime(eco, line)
	}
	return ""
}

func detectManifestRuntime(eco string, files tree, workdir string) (string, error) {
	switch eco {
	case "npm":
		for _, name := range []string{".nvmrc", ".node-version"} {
			if f, ok := files[workdirJoin(workdir, name)]; ok {
				if v := parseRuntimeFile("npm", name, f.data); v != "" {
					return v, nil
				}
			}
		}
		if f, ok := files[workdirJoin(workdir, "package.json")]; ok {
			var pkg struct {
				Engines struct {
					Node string `json:"node"`
				} `json:"engines"`
			}
			if json.Unmarshal(f.data, &pkg) == nil {
				if v := proposalRuntime("npm", strings.TrimSpace(pkg.Engines.Node)); v != "" {
					return v, nil
				}
			}
		}
	case "python":
		if f, ok := files[workdirJoin(workdir, ".python-version")]; ok {
			if v := parseRuntimeFile("python", ".python-version", f.data); v != "" {
				return v, nil
			}
		}
	case "go":
		if f, ok := files[workdirJoin(workdir, "go.mod")]; ok {
			if v := parseRuntimeFile("go", "go.mod", f.data); v != "" {
				return v, nil
			}
		}
	case "rust":
		if f, ok := files[workdirJoin(workdir, "rust-toolchain.toml")]; ok {
			var tc struct {
				Toolchain struct {
					Channel string `toml:"channel"`
				} `toml:"toolchain"`
			}
			if toml.Unmarshal(f.data, &tc) == nil {
				ch := strings.TrimSpace(tc.Toolchain.Channel)
				if strings.HasPrefix(strings.ToLower(ch), "nightly") {
					return "", errors.New("nightly Rust toolchain is not supported; use a stable numeric Rust version")
				}
				if v := proposalRuntime("rust", ch); v != "" {
					return v, nil
				}
			}
		}
		if f, ok := files[workdirJoin(workdir, "rust-toolchain")]; ok {
			raw := strings.TrimSpace(string(f.data))
			if strings.HasPrefix(strings.ToLower(raw), "nightly") {
				return "", errors.New("nightly Rust toolchain is not supported; use a stable numeric Rust version")
			}
			if v := parseRuntimeFile("rust", "rust-toolchain", f.data); v != "" {
				return v, nil
			}
		}
		if f, ok := files[workdirJoin(workdir, "Cargo.toml")]; ok {
			var cargo struct {
				Package struct {
					RustVersion string `toml:"rust-version"`
				} `toml:"package"`
			}
			if toml.Unmarshal(f.data, &cargo) == nil {
				if v := proposalRuntime("rust", strings.TrimSpace(cargo.Package.RustVersion)); v != "" {
					return v, nil
				}
			}
		}
	case "ruby":
		if f, ok := files[workdirJoin(workdir, ".ruby-version")]; ok {
			if v := parseRuntimeFile("ruby", ".ruby-version", f.data); v != "" {
				return v, nil
			}
		}
		if f, ok := files[workdirJoin(workdir, "Gemfile.lock")]; ok {
			if m := rubyLockVersionRe.FindSubmatch(f.data); m != nil {
				if v := proposalRuntime("ruby", string(m[1])); v != "" {
					return v, nil
				}
			}
		}
		if f, ok := files[workdirJoin(workdir, "Gemfile")]; ok {
			if m := rubyGemfileVerRe.FindSubmatch(f.data); m != nil {
				if v := proposalRuntime("ruby", string(m[1])); v != "" {
					return v, nil
				}
			}
		}
	}
	return "", nil
}

func refineEcosystemProposal(eco string, files tree, c *downstreamConfig, command *string, fromCI bool, ciUnsupported string) error {
	switch eco {
	case "npm":
		return refineNpmProposal(files, c, command, fromCI, ciUnsupported)
	case "python":
		return refinePythonProposal(files, c, fromCI)
	case "go":
		return refineGoProposal(files, c.Workdir)
	case "rust":
		return refineRustProposal(files, c.Workdir)
	case "ruby":
		return refineRubyProposal(files, c, command, fromCI, ciUnsupported)
	}
	return nil
}

func refineNpmProposal(files tree, c *downstreamConfig, command *string, fromCI bool, ciUnsupported string) error {
	wd := c.Workdir
	if _, hasLock := files[workdirJoin(wd, "package-lock.json")]; !hasLock {
		for _, other := range []string{"pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb"} {
			if _, exists := files[workdirJoin(wd, other)]; exists {
				return fmt.Errorf("unsupported JavaScript lockfile %s; expected package-lock.json (npm)", other)
			}
		}
	}
	if f, ok := files[workdirJoin(wd, "package.json")]; ok {
		var pkg struct {
			Workspaces any               `json:"workspaces"`
			Scripts    map[string]string `json:"scripts"`
		}
		if json.Unmarshal(f.data, &pkg) == nil {
			if pkg.Workspaces != nil {
				return errors.New("npm workspaces are not supported; use a standalone package.json")
			}
			if !fromCI {
				testScript := strings.TrimSpace(pkg.Scripts["test"])
				if testScript != "" {
					if isLiteralNodeTestScript(testScript) {
						*command = "npm test"
						return nil
					}
					if m := unsupportedNpmRe.FindString(testScript); m != "" {
						return fmt.Errorf("package.json scripts.test uses %s; Commitkin account-free npm checks currently support node --test only", strings.TrimSpace(m))
					}
				}
			}
		}
	}
	if !fromCI && ciUnsupported != "" {
		return errors.New(ciUnsupported)
	}
	if !fromCI {
		if glob := detectNodeTestGlob(files, wd); glob != "" {
			*command = "node --test " + glob
		}
	}
	return nil
}

func isLiteralNodeTestScript(script string) bool {
	if !nodeLiteralTestRe.MatchString(script) || strings.Contains(script, "..") {
		return false
	}
	for _, arg := range strings.Fields(script)[2:] {
		if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "/") {
			return false
		}
	}
	return true
}

func detectNodeTestGlob(files tree, workdir string) string {
	var top, nested []string
	for file := range files {
		rel, ok := trimWorkdir(workdir, file)
		if !ok {
			continue
		}
		lower := strings.ToLower(rel)
		if !strings.HasPrefix(lower, "test/") && !strings.HasPrefix(lower, "tests/") {
			continue
		}
		for _, ext := range []string{".test.js", ".test.mjs", ".test.cjs", ".test.ts", ".test.mts", ".test.cts"} {
			if strings.HasSuffix(lower, ext) {
				if strings.Count(rel, "/") == 1 {
					top = append(top, rel)
				}
				nested = append(nested, rel)
				break
			}
		}
	}
	if len(nested) == 0 {
		return ""
	}
	slices.Sort(nested)
	if len(nested) == 1 {
		return nested[0]
	}
	dir := strings.Split(nested[0], "/")[0]
	ext := path.Ext(nested[0])
	allSameDirAndExt := true
	for _, f := range nested {
		if !strings.HasPrefix(f, dir+"/") || path.Ext(f) != ext {
			allSameDirAndExt = false
			break
		}
	}
	if allSameDirAndExt {
		if len(top) == len(nested) {
			return dir + "/*.test" + ext
		}
		return dir + "/**/*.test" + ext
	}
	return nested[0]
}

func refinePythonProposal(files tree, c *downstreamConfig, fromCI bool) error {
	if fromCI {
		return nil
	}
	wd := c.Workdir
	if f, ok := files[workdirJoin(wd, "pyproject.toml")]; ok {
		var manifest struct {
			Project struct {
				OptionalDependencies map[string][]string `toml:"optional-dependencies"`
			} `toml:"project"`
		}
		if toml.Unmarshal(f.data, &manifest) == nil && len(manifest.Project.OptionalDependencies) > 0 {
			for _, extra := range []string{"test", "tests", "dev"} {
				if _, exists := manifest.Project.OptionalDependencies[extra]; exists {
					c.Setup = []string{fmt.Sprintf(`pip install -e ".[%s]"`, extra)}
					return nil
				}
			}
		}
	}
	var setup []string
	for _, name := range []string{"requirements.txt", "requirements-test.txt", "requirements-dev.txt"} {
		if _, ok := files[workdirJoin(wd, name)]; ok {
			setup = append(setup, "pip install -r "+name)
		}
	}
	if len(setup) > 0 {
		if _, project := files[workdirJoin(wd, "pyproject.toml")]; project {
			setup = append(setup, "pip install -e .")
		}
		c.Setup = setup
	}
	return nil
}

func refineGoProposal(files tree, workdir string) error {
	if _, ok := files[workdirJoin(workdir, "go.work")]; ok {
		return errors.New("Go workspaces (go.work) are not supported; use a standalone module")
	}
	for file := range files {
		rel, ok := trimWorkdir(workdir, file)
		if ok && strings.HasPrefix(rel, "vendor/") {
			return errors.New("vendored Go modules (vendor/) are not supported")
		}
	}
	if f, ok := files[workdirJoin(workdir, "go.mod")]; ok {
		parsed, err := modfile.Parse("go.mod", f.data, nil)
		if err != nil {
			parsed, err = modfile.ParseLax("go.mod", f.data, nil)
		}
		if err == nil && len(parsed.Replace) > 0 {
			return errors.New("existing go.mod replace directives are not supported")
		}
	}
	return nil
}

func refineRustProposal(files tree, workdir string) error {
	if f, ok := files[workdirJoin(workdir, "Cargo.toml")]; ok {
		var cargo struct {
			Workspace any `toml:"workspace"`
		}
		if _, err := toml.Decode(string(f.data), &cargo); err == nil && cargo.Workspace != nil {
			return errors.New("Cargo workspaces are not supported; use a standalone crate")
		}
	}
	return nil
}

type rubyTestInventory struct {
	topSuffix    []string
	topPrefix    []string
	nestedSuffix []string
	nestedPrefix []string
	systemTests  []string
	rspecTests   []string
	hasTestDir   bool
	hasLibDir    bool
}

func inspectRubyTests(files tree, workdir string) rubyTestInventory {
	var inv rubyTestInventory
	for file := range files {
		rel, ok := trimWorkdir(workdir, file)
		if !ok {
			continue
		}
		if strings.HasPrefix(rel, "lib/") {
			inv.hasLibDir = true
		}
		if strings.HasPrefix(rel, "spec/") && strings.HasSuffix(rel, "_spec.rb") {
			if strings.HasPrefix(rel, "spec/system/") {
				inv.systemTests = append(inv.systemTests, rel)
			} else {
				inv.rspecTests = append(inv.rspecTests, rel)
			}
			continue
		}
		if !strings.HasPrefix(rel, "test/") {
			continue
		}
		inv.hasTestDir = true
		if strings.HasPrefix(rel, "test/system/") && strings.HasSuffix(rel, "_test.rb") {
			inv.systemTests = append(inv.systemTests, rel)
			continue
		}
		if strings.HasPrefix(rel, "test/dummy/") || strings.HasPrefix(rel, "test/fixtures/") ||
			strings.HasPrefix(rel, "test/isolation/assets/node_modules/") {
			continue
		}
		base := path.Base(rel)
		topLevel := strings.Count(rel, "/") == 1
		if strings.HasSuffix(base, "_test.rb") {
			inv.nestedSuffix = append(inv.nestedSuffix, rel)
			if topLevel {
				inv.topSuffix = append(inv.topSuffix, rel)
			}
		} else if strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".rb") {
			inv.nestedPrefix = append(inv.nestedPrefix, rel)
			if topLevel {
				inv.topPrefix = append(inv.topPrefix, rel)
			}
		}
	}
	return inv
}

func isRailsApp(files tree, workdir string) bool {
	if _, ok := files[workdirJoin(workdir, "config/application.rb")]; !ok {
		return false
	}
	if _, ok := files[workdirJoin(workdir, "bin/rails")]; ok {
		return true
	}
	return inspectRubyDependency("rails", files, workdir).Found || inspectRubyDependency("railties", files, workdir).Found
}

func railsHasDatabase(files tree, workdir string) bool {
	if _, ok := files[workdirJoin(workdir, "config/database.yml")]; ok {
		return true
	}
	if _, ok := files[workdirJoin(workdir, "db/schema.rb")]; ok {
		return true
	}
	for file := range files {
		rel, ok := trimWorkdir(workdir, file)
		if ok && strings.HasPrefix(rel, "db/migrate/") {
			return true
		}
	}
	return false
}

func inspectRailsDatabaseAdapters(data []byte) []string {
	cleaned := erbTagPattern.ReplaceAllString(string(data), "placeholder")
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(cleaned), &raw); err != nil {
		return nil
	}
	testSection, ok := raw["test"].(map[string]any)
	if !ok {
		return nil
	}
	var adapters []string
	if a, ok := testSection["adapter"].(string); ok && strings.TrimSpace(a) != "" {
		adapters = append(adapters, strings.ToLower(strings.TrimSpace(a)))
	}
	for _, val := range testSection {
		if sub, ok := val.(map[string]any); ok {
			if a, ok := sub["adapter"].(string); ok && strings.TrimSpace(a) != "" {
				a = strings.ToLower(strings.TrimSpace(a))
				if !slices.Contains(adapters, a) {
					adapters = append(adapters, a)
				}
			}
		}
	}
	return adapters
}

func refineRubyProposal(files tree, c *downstreamConfig, command *string, fromCI bool, ciUnsupported string) error {
	wd := c.Workdir
	rails := isRailsApp(files, wd)
	inv := inspectRubyTests(files, wd)

	// Inspect database.yml for service and schema requirements.
	if dbFile, ok := files[workdirJoin(wd, "config/database.yml")]; ok {
		for _, adapter := range inspectRailsDatabaseAdapters(dbFile.data) {
			switch adapter {
			case "postgresql", "postgis":
				if downstreamPostgresService(c.Services) == "" {
					c.Services = append(c.Services, "postgres:18")
				}
				_, hasStructure := files[workdirJoin(wd, "db/structure.sql")]
				_, hasSchema := files[workdirJoin(wd, "db/schema.rb")]
				if hasStructure && !hasSchema && !slices.Contains(c.AptPackages, "postgresql-client") {
					c.AptPackages = append(c.AptPackages, "postgresql-client")
				}
			case "mysql2", "trilogy":
				return fmt.Errorf("test database adapter %q is not supported; only sqlite3 and postgres:14..18 are currently supported", adapter)
			}
		}
	}

	nonSystemCount := len(inv.nestedSuffix) + len(inv.nestedPrefix)
	if nonSystemCount == 0 && len(inv.rspecTests) == 0 {
		if len(inv.systemTests) > 0 {
			return errors.New("only browser system tests found in test/system or spec/system, expected non-system Minitest or RSpec tests")
		}
		if !fromCI && ciUnsupported != "" {
			return errors.New(ciUnsupported)
		}
		if inv.hasTestDir {
			return errors.New("no Minitest or RSpec test files found")
		}
	}
	if !fromCI && ciUnsupported != "" {
		return errors.New(ciUnsupported)
	}
	if !fromCI && inspectRubyDependency("ruby-vips", files, wd).Found && !slices.Contains(c.AptPackages, "libvips") {
		c.AptPackages = append(c.AptPackages, "libvips")
	}
	if fromCI {
		return nil
	}

	if nonSystemCount == 0 && len(inv.rspecTests) > 0 {
		if _, hasBin := files[workdirJoin(wd, "bin/rspec")]; hasBin {
			*command = "bin/rspec"
		} else {
			*command = "bundle exec rspec"
		}
		return nil
	}

	if rails {
		prefix := "bundle exec rails"
		if _, hasBin := files[workdirJoin(wd, "bin/rails")]; hasBin {
			prefix = "bin/rails"
		}
		if railsHasDatabase(files, wd) {
			*command = prefix + " db:test:prepare test"
		} else {
			*command = prefix + " test"
		}
		return nil
	}

	flag := "-Itest"
	if inv.hasLibDir {
		flag = "-Ilib:test"
	}
	switch {
	case len(inv.nestedSuffix) > 0:
		if len(inv.topSuffix) == len(inv.nestedSuffix) {
			*command = "bundle exec ruby " + flag + " test/*_test.rb"
		} else {
			*command = "bundle exec ruby " + flag + " test/**/*_test.rb"
		}
	case len(inv.nestedPrefix) > 0:
		if len(inv.topPrefix) == len(inv.nestedPrefix) {
			*command = "bundle exec ruby " + flag + " test/test_*.rb"
		} else {
			*command = "bundle exec ruby " + flag + " test/**/test_*.rb"
		}
	}
	return nil
}
