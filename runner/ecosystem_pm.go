package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

var (
	pkgDepFields        = []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"}
	pkgIndentRe         = regexp.MustCompile(`(?m)^([ \t]+)"`)
	semver3Re           = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)`)
	minimumReleaseAgeRe = regexp.MustCompile(`(?m)^([ \t]*minimumReleaseAge[ \t]*:[ \t]*\d+[^\r\n]*)$`)
)

type semver3 struct {
	major, minor, patch int
}

func parseSemver3(raw string) (semver3, error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	// Strip leading "v" or prefix like "pnpm@"
	if idx := strings.LastIndex(last, "@"); idx >= 0 {
		last = last[idx+1:]
	}
	last = strings.TrimPrefix(last, "v")
	m := semver3Re.FindStringSubmatch(last)
	if len(m) != 4 {
		return semver3{}, fmt.Errorf("failed to parse semver from %q", raw)
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	pat, _ := strconv.Atoi(m[3])
	return semver3{major: maj, minor: min, patch: pat}, nil
}

func compareSemver3(a, b semver3) int {
	if a.major != b.major {
		return a.major - b.major
	}
	if a.minor != b.minor {
		return a.minor - b.minor
	}
	return a.patch - b.patch
}

// stringifyPackageJSON preserves original newline style, indentation, and
// trailing newline, matching svelte-ecosystem-ci/package-json.ts.
func stringifyPackageJSON(pkg map[string]any, original string) (string, error) {
	newline := "\n"
	if strings.Contains(original, "\r\n") {
		newline = "\r\n"
	}
	trimmed := strings.TrimSpace(original)
	multiline := strings.Contains(trimmed, "\n")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if multiline {
		indent := "  "
		if m := pkgIndentRe.FindStringSubmatch(original); len(m) == 2 {
			indent = m[1]
		}
		enc.SetIndent("", indent)
	}
	if err := enc.Encode(pkg); err != nil {
		return "", err
	}
	out := strings.TrimSuffix(buf.String(), "\n")
	if newline != "\n" {
		out = strings.ReplaceAll(out, "\n", newline)
	}
	if strings.HasSuffix(original, "\n") {
		out += newline
	}
	return out, nil
}

func readJSONObjectFile(filePath string) (map[string]any, string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, "", err
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, "", fmt.Errorf("parse %s: %w", filePath, err)
	}
	if obj == nil {
		obj = map[string]any{}
	}
	return obj, string(data), nil
}

func readRootManifestDepNames(repoDir string) (map[string]bool, error) {
	pkg, _, err := readJSONObjectFile(filepath.Join(repoDir, "package.json"))
	if err != nil {
		return nil, err
	}
	deps := map[string]bool{}
	for _, field := range []string{"dependencies", "devDependencies", "peerDependencies"} {
		if m, ok := pkg[field].(map[string]any); ok {
			for k := range m {
				deps[k] = true
			}
		}
	}
	return deps, nil
}

func detectRepoPackageManager(repoDir, explicit string) (pm string, versionHint string) {
	if explicit != "" {
		return explicit, ""
	}
	if pkg, _, err := readJSONObjectFile(filepath.Join(repoDir, "package.json")); err == nil {
		if pmField, ok := pkg["packageManager"].(string); ok && strings.TrimSpace(pmField) != "" {
			name, rest, _ := strings.Cut(strings.TrimSpace(pmField), "@")
			// Strip +sha512... suffix
			ver, _, _ := strings.Cut(rest, "+")
			switch name {
			case "pnpm", "yarn", "npm":
				return name, ver
			}
		}
	}
	if fileExists(filepath.Join(repoDir, "pnpm-lock.yaml")) || fileExists(filepath.Join(repoDir, "pnpm-workspace.yaml")) {
		return "pnpm", ""
	}
	if fileExists(filepath.Join(repoDir, "yarn.lock")) {
		return "yarn", ""
	}
	if fileExists(filepath.Join(repoDir, "package-lock.json")) {
		return "npm", ""
	}
	return "pnpm", ""
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// expandWorkspaceSiblingOverrides adds workspace:* sibling dependencies exported
// by the same companion repository so pnpm resolves them locally rather than in
// the consumer workspace.
func expandWorkspaceSiblingOverrides(overrides map[string]string, companionHostDir string, packages map[string]string) error {
	for {
		added := false
		names := make([]string, 0, len(packages))
		for name := range packages {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			if _, present := overrides[name]; !present {
				continue
			}
			relPath := packages[name]
			pkgFile := filepath.Join(companionHostDir, filepath.FromSlash(relPath), "package.json")
			if !fileExists(pkgFile) {
				continue
			}
			pkg, _, err := readJSONObjectFile(pkgFile)
			if err != nil {
				return err
			}
			for _, field := range pkgDepFields {
				m, ok := pkg[field].(map[string]any)
				if !ok {
					continue
				}
				for dep, rawVer := range m {
					ver, ok := rawVer.(string)
					if !ok || !strings.HasPrefix(ver, "workspace:") {
						continue
					}
					depRel, known := packages[dep]
					if !known {
						continue
					}
					if _, already := overrides[dep]; already {
						continue
					}
					depDir := filepath.Join(companionHostDir, filepath.FromSlash(depRel))
					if !fileExists(filepath.Join(depDir, "package.json")) {
						continue
					}
					overrides[dep] = depDir
					added = true
				}
			}
		}
		if !added {
			return nil
		}
	}
}

// patchLinkedPackageWorkspaceDeps rewrites workspace:* dependencies inside
// staged local override packages to file:<runtimePath> so pnpm/yarn/npm can
// install them inside another repository.
//
// hostPaths maps pkgName -> staged host directory.
// runtimePaths maps pkgName -> path visible inside the execution environment
// (e.g. "/artifacts/kit/packages/kit" in Docker or host path in host mode).
func patchLinkedPackageWorkspaceDeps(hostPaths, runtimePaths map[string]string) error {
	names := make([]string, 0, len(hostPaths))
	for name := range hostPaths {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		hostDir := hostPaths[name]
		if !dirExists(hostDir) {
			continue
		}
		pkgFile := filepath.Join(hostDir, "package.json")
		if !fileExists(pkgFile) {
			continue
		}
		pkg, original, err := readJSONObjectFile(pkgFile)
		if err != nil {
			return err
		}
		modified := false
		for _, field := range pkgDepFields {
			deps, ok := pkg[field].(map[string]any)
			if !ok {
				continue
			}
			for dep, rawVer := range deps {
				ver, ok := rawVer.(string)
				if !ok || !strings.HasPrefix(ver, "workspace:") {
					continue
				}
				targetRuntime, exists := runtimePaths[dep]
				if !exists || targetRuntime == "" {
					continue
				}
				if _, isLocal := hostPaths[dep]; !isLocal {
					continue
				}
				deps[dep] = "file:" + targetRuntime
				modified = true
			}
		}
		if modified {
			formatted, err := stringifyPackageJSON(pkg, original)
			if err != nil {
				return err
			}
			if err := os.WriteFile(pkgFile, []byte(formatted), 0644); err != nil {
				return err
			}
		}
	}
	return nil
}

type jsOverrideOptions struct {
	RepoDir        string
	PackageManager string
	PMVersion      string
	// Overrides maps package name -> override spec (already prefixed with "file:" for local dirs, or version string).
	Overrides      map[string]string
	YarnPreapprove []string
}

// applyJSOverrides updates package.json, pnpm-workspace.yaml, and/or .yarnrc.yml
// for pnpm, yarn, or npm, matching svelte-ecosystem-ci/utils.ts semantics.
func applyJSOverrides(opts jsOverrideOptions) error {
	if len(opts.Overrides) == 0 {
		return nil
	}
	pkgFile := filepath.Join(opts.RepoDir, "package.json")
	pkg, original, err := readJSONObjectFile(pkgFile)
	if err != nil {
		return err
	}

	switch opts.PackageManager {
	case "pnpm":
		devDeps, _ := pkg["devDependencies"].(map[string]any)
		if devDeps == nil {
			devDeps = map[string]any{}
		}
		for name, val := range opts.Overrides {
			if !strings.Contains(name, ">") {
				devDeps[name] = val
			}
		}
		pkg["devDependencies"] = devDeps

		wsFile := filepath.Join(opts.RepoDir, "pnpm-workspace.yaml")
		hasWS := fileExists(wsFile)
		hasPkgPnpmOverrides := false
		if pnpmObj, ok := pkg["pnpm"].(map[string]any); ok {
			if ov, ok := pnpmObj["overrides"].(map[string]any); ok && len(ov) > 0 {
				hasPkgPnpmOverrides = true
			}
		}

		useWorkspaceFile := false
		if v, err := parseSemver3(opts.PMVersion); err == nil {
			if v.major >= 11 {
				useWorkspaceFile = true
			} else if hasWS && !hasPkgPnpmOverrides && compareSemver3(v, semver3{10, 5, 1}) >= 0 {
				useWorkspaceFile = true
			}
		} else {
			// Default runtime ships pnpm 11+ if version couldn't be determined.
			useWorkspaceFile = true
		}

		if useWorkspaceFile {
			if err := updatePnpmWorkspaceOverrides(wsFile, opts.Overrides); err != nil {
				return err
			}
		} else {
			pnpmObj, _ := pkg["pnpm"].(map[string]any)
			if pnpmObj == nil {
				pnpmObj = map[string]any{}
			}
			existing, _ := pnpmObj["overrides"].(map[string]any)
			if existing == nil {
				existing = map[string]any{}
			}
			for k, v := range opts.Overrides {
				existing[k] = v
			}
			pnpmObj["overrides"] = existing
			pkg["pnpm"] = pnpmObj
		}

		if err := disablePnpmMinimumReleaseAge(wsFile); err != nil {
			return err
		}

	case "yarn":
		res, _ := pkg["resolutions"].(map[string]any)
		if res == nil {
			res = map[string]any{}
		}
		for k, v := range opts.Overrides {
			res[k] = v
		}
		pkg["resolutions"] = res
		if len(opts.YarnPreapprove) > 0 {
			if err := preapproveYarnPackages(opts.RepoDir, opts.YarnPreapprove); err != nil {
				return err
			}
		}

	case "npm":
		ov, _ := pkg["overrides"].(map[string]any)
		if ov == nil {
			ov = map[string]any{}
		}
		for k, v := range opts.Overrides {
			ov[k] = v
			if deps, ok := pkg["dependencies"].(map[string]any); ok {
				if _, exists := deps[k]; exists {
					deps[k] = v
				}
			}
			if devDeps, ok := pkg["devDependencies"].(map[string]any); ok {
				if _, exists := devDeps[k]; exists {
					devDeps[k] = v
				}
			}
		}
		pkg["overrides"] = ov

	default:
		return fmt.Errorf("unsupported package manager %q", opts.PackageManager)
	}

	formatted, err := stringifyPackageJSON(pkg, original)
	if err != nil {
		return err
	}
	return os.WriteFile(pkgFile, []byte(formatted), 0644)
}

func updatePnpmWorkspaceOverrides(wsFile string, overrides map[string]string) error {
	ws := map[string]any{}
	if fileExists(wsFile) {
		data, err := os.ReadFile(wsFile)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(data)) > 0 {
			if err := yaml.Unmarshal(data, &ws); err != nil {
				return fmt.Errorf("parse %s: %w", wsFile, err)
			}
			if ws == nil {
				ws = map[string]any{}
			}
		}
	}
	existing, _ := ws["overrides"].(map[string]any)
	if existing == nil {
		existing = map[string]any{}
	}
	for k, v := range overrides {
		existing[k] = v
	}
	ws["overrides"] = existing
	out, err := yaml.Marshal(ws)
	if err != nil {
		return err
	}
	return os.WriteFile(wsFile, out, 0644)
}

func disablePnpmMinimumReleaseAge(wsFile string) error {
	if !fileExists(wsFile) {
		return nil
	}
	data, err := os.ReadFile(wsFile)
	if err != nil {
		return err
	}
	text := string(data)
	if !strings.Contains(text, "minimumReleaseAge") {
		return nil
	}
	updated := minimumReleaseAgeRe.ReplaceAllString(text, "# $1 -- disabled by commitkin")
	if updated == text {
		return nil
	}
	return os.WriteFile(wsFile, []byte(updated), 0644)
}

func preapproveYarnPackages(repoDir string, packages []string) error {
	rcFile := filepath.Join(repoDir, ".yarnrc.yml")
	if !fileExists(rcFile) {
		return nil
	}
	data, err := os.ReadFile(rcFile)
	if err != nil {
		return err
	}
	rc := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &rc); err != nil {
			return fmt.Errorf("parse %s: %w", rcFile, err)
		}
		if rc == nil {
			rc = map[string]any{}
		}
	}
	seen := map[string]bool{}
	var merged []string
	if existing, ok := rc["npmPreapprovedPackages"].([]any); ok {
		for _, item := range existing {
			if s, ok := item.(string); ok && !seen[s] {
				seen[s] = true
				merged = append(merged, s)
			}
		}
	}
	for _, pkg := range packages {
		if !seen[pkg] {
			seen[pkg] = true
			merged = append(merged, pkg)
		}
	}
	rc["npmPreapprovedPackages"] = merged
	out, err := yaml.Marshal(rc)
	if err != nil {
		return err
	}
	return os.WriteFile(rcFile, out, 0644)
}

// assertPnpmLockfileOverrides parses all YAML documents in pnpm-lock.yaml
// (pnpm 11 uses multi-document YAML) and verifies every override was applied.
func assertPnpmLockfileOverrides(repoDir string, overrides map[string]string) error {
	lockFile := filepath.Join(repoDir, "pnpm-lock.yaml")
	if !fileExists(lockFile) {
		return nil
	}
	data, err := os.ReadFile(lockFile)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var appliedMaps []map[string]any
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("parse pnpm-lock.yaml: %w", err)
		}
		if ov, ok := doc["overrides"].(map[string]any); ok {
			appliedMaps = append(appliedMaps, ov)
		}
	}

	var missing []string
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, name := range keys {
		want := overrides[name]
		matched := false
		for _, applied := range appliedMaps {
			if got, ok := applied[name].(string); ok && got == want {
				matched = true
				break
			}
		}
		if !matched {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("pnpm did not apply overrides for %s in %s", strings.Join(missing, ", "), repoDir)
	}
	return nil
}

// computePackageVerificationDigests computes SHA-256 digests of key files
// inside a built local package directory (package.json plus up to 6 key
// entrypoint/compiled JS files) for post-install cryptographic verification.
func computePackageVerificationDigests(pkgDir string) (map[string]string, string, error) {
	pkgFile := filepath.Join(pkgDir, "package.json")
	pkg, _, err := readJSONObjectFile(pkgFile)
	if err != nil {
		return nil, "", err
	}
	version, _ := pkg["version"].(string)

	candidates := []string{"package.json"}
	for _, key := range []string{"main", "module"} {
		if s, ok := pkg[key].(string); ok && s != "" {
			candidates = append(candidates, filepath.ToSlash(filepath.Clean(s)))
		}
	}
	// Collect top-level string targets from exports map (e.g. "./compiler": { "default": "./src/compiler/index.js" })
	if exp, ok := pkg["exports"].(map[string]any); ok {
		var expPaths []string
		collectExportPaths(exp, &expPaths)
		slices.Sort(expPaths)
		for _, ep := range expPaths {
			if len(candidates) >= 6 {
				break
			}
			candidates = append(candidates, ep)
		}
	}

	digests := map[string]string{}
	seen := map[string]bool{}
	for _, rel := range candidates {
		rel = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
		if rel == "" || strings.HasPrefix(rel, "..") || strings.Contains(rel, "*") || seen[rel] {
			continue
		}
		full := filepath.Join(pkgDir, filepath.FromSlash(rel))
		if !fileExists(full) {
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		digests[rel] = hex.EncodeToString(sum[:])
		seen[rel] = true
	}
	if len(digests) == 0 {
		return nil, version, fmt.Errorf("no verifiable files found in %s", pkgDir)
	}
	return digests, version, nil
}

func collectExportPaths(node any, out *[]string) {
	switch v := node.(type) {
	case string:
		if strings.HasSuffix(v, ".js") || strings.HasSuffix(v, ".mjs") || strings.HasSuffix(v, ".cjs") {
			*out = append(*out, v)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if k == "types" {
				continue
			}
			collectExportPaths(v[k], out)
		}
	}
}
