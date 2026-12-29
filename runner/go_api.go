package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/mod/modfile"
)

const (
	maxGoSourceFileBytes  = 2 << 20
	maxGoModuleTotalBytes = 32 << 20
	maxGoArchiveEntries   = 200_000
)

type goModuleSource struct {
	Module       string
	Requires     int
	Files        map[string]string
	AssetDigests map[string]string
}

type goFunctionInfo struct {
	Name       string
	File       string
	Package    string
	Exported   bool
	Test       bool
	TestFile   bool
	Init       bool
	BodyDigest string
	Calls      []string
	Types      []string
	DataRefs   []string
	Positional []string
	Keyed      []string
	EmptyLits  []string
}

type goModuleAnalysis struct {
	Module    string
	Functions []goFunctionInfo
	Imports   map[string][]string
	Values    map[string]string
	TestNames []string
	Packages  map[string]*types.Package
	Errors    int
	Skipped   int
}

type goAPIChange struct {
	Package  string `json:"package"`
	Owner    string `json:"owner,omitempty"`
	Name     string `json:"name"`
	Symbol   string `json:"symbol"`
	Kind     string `json:"kind"`
	Action   string `json:"action"`
	Breaking bool   `json:"breaking,omitempty"`
	Via      string `json:"via,omitempty"`
}

type goAPISummary struct {
	Module          string        `json:"module"`
	ChangedPackages []string      `json:"changed_packages,omitempty"`
	Changes         []goAPIChange `json:"changes,omitempty"`
}

type goAPIDiff struct {
	Module          string
	ChangedPackages []string
	Changes         []goAPIChange
	base            *goModuleSource
	candidate       *goModuleSource
}

func (d *goAPIDiff) summary() *goAPISummary {
	if d == nil {
		return nil
	}
	return &goAPISummary{
		Module:          d.Module,
		ChangedPackages: d.ChangedPackages,
		Changes:         d.Changes,
	}
}

// readGoModuleArchive reads a Go module's go.mod and .go sources from a .tar or .tar.gz archive
// relative to manifestPath (e.g. "go.mod" or "sub/go.mod"), skipping vendor, testdata, dot/underscore
// directories, and nested modules.
func readGoModuleArchive(archivePath, manifestPath string) (*goModuleSource, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	br := bufio.NewReader(f)
	header, err := br.Peek(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	var reader io.Reader = br
	if len(header) == 2 && header[0] == 0x1f && header[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		reader = gz
	}

	manifestRel := path.Clean(filepath.ToSlash(manifestPath))
	if manifestRel == "" || manifestRel == "." {
		manifestRel = "go.mod"
	}
	modDir := path.Dir(manifestRel)

	var modData []byte
	rawFiles := map[string]string{}
	rawAssets := map[string]string{}
	nestedMods := map[string]bool{}
	var totalBytes int64
	var totalAssetBytes int64

	tr := tar.NewReader(reader)
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		entries++
		if entries > maxGoArchiveEntries {
			return nil, errors.New("archive exceeds entry limit")
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		rel := stripArchivePrefix(hdr.Name)
		if rel == "" {
			continue
		}
		var inMod string
		if modDir == "." {
			inMod = rel
		} else if trimmed, ok := strings.CutPrefix(rel, modDir+"/"); ok {
			inMod = trimmed
		} else {
			continue
		}
		inMod = path.Clean(inMod)
		if inMod == "." || inMod == ".." || strings.HasPrefix(inMod, "../") || strings.HasPrefix(inMod, "/") {
			continue
		}
		if inMod == "go.mod" {
			if hdr.Size > maxGoSourceFileBytes {
				return nil, errors.New("go.mod exceeds size limit")
			}
			modData, err = io.ReadAll(io.LimitReader(tr, maxGoSourceFileBytes+1))
			if err != nil {
				return nil, err
			}
			continue
		}
		if path.Base(inMod) == "go.mod" {
			nestedMods[path.Dir(inMod)] = true
			continue
		}
		if !strings.HasSuffix(inMod, ".go") {
			if inMod == "go.sum" || shouldSkipAssetPath(inMod) || hdr.Size < 0 || hdr.Size > maxGoSourceFileBytes || totalAssetBytes+hdr.Size > maxGoModuleTotalBytes {
				continue
			}
			h := sha256.New()
			n, err := io.Copy(h, io.LimitReader(tr, maxGoSourceFileBytes+1))
			if err != nil || n > maxGoSourceFileBytes || totalAssetBytes+n > maxGoModuleTotalBytes {
				continue
			}
			totalAssetBytes += n
			rawAssets[inMod] = hex.EncodeToString(h.Sum(nil))
			continue
		}
		if shouldSkipGoPath(inMod) {
			continue
		}
		if hdr.Size < 0 || hdr.Size > maxGoSourceFileBytes {
			continue
		}
		if totalBytes+hdr.Size > maxGoModuleTotalBytes {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxGoSourceFileBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxGoSourceFileBytes || totalBytes+int64(len(data)) > maxGoModuleTotalBytes {
			continue
		}
		totalBytes += int64(len(data))
		rawFiles[inMod] = string(data)
	}

	if len(modData) == 0 {
		return nil, fmt.Errorf("missing %s in archive", manifestRel)
	}
	mf, err := modfile.Parse("go.mod", modData, nil)
	if err != nil || mf.Module == nil || mf.Module.Mod.Path == "" {
		return nil, fmt.Errorf("invalid go.mod in archive: %w", err)
	}

	files := make(map[string]string, len(rawFiles))
	for name, src := range rawFiles {
		if inNestedModule(name, nestedMods) {
			continue
		}
		files[name] = src
	}
	assets := make(map[string]string, len(rawAssets))
	for name, sum := range rawAssets {
		if inNestedModule(name, nestedMods) {
			continue
		}
		assets[name] = sum
	}

	return &goModuleSource{
		Module:       mf.Module.Mod.Path,
		Requires:     len(mf.Require),
		Files:        files,
		AssetDigests: assets,
	}, nil
}

func shouldSkipAssetPath(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, seg := range parts[:len(parts)-1] {
		if seg == "" || seg == "vendor" || seg == "testdata" || seg == ".git" {
			return true
		}
	}
	return false
}

func stripArchivePrefix(name string) string {
	clean := strings.TrimPrefix(filepath.ToSlash(name), "./")
	clean = strings.TrimPrefix(clean, "/")
	if _, rest, ok := strings.Cut(clean, "/"); ok {
		return rest
	}
	return ""
}

func shouldSkipGoPath(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, seg := range parts[:len(parts)-1] {
		if seg == "" || seg == "vendor" || seg == "testdata" || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "_") {
			return true
		}
	}
	base := parts[len(parts)-1]
	return strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_")
}

func inNestedModule(rel string, nestedMods map[string]bool) bool {
	for dir := path.Dir(rel); dir != "." && dir != ""; dir = path.Dir(dir) {
		if nestedMods[dir] {
			return true
		}
	}
	return false
}

func isInternalGoPackage(rel string) bool {
	for _, seg := range strings.Split(path.Dir(rel), "/") {
		if seg == "internal" {
			return true
		}
	}
	return false
}

func requiresIgnoreTag(expr constraint.Expr) bool {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		return e.Tag == "ignore"
	case *constraint.AndExpr:
		return requiresIgnoreTag(e.X) || requiresIgnoreTag(e.Y)
	case *constraint.OrExpr:
		return requiresIgnoreTag(e.X) && requiresIgnoreTag(e.Y)
	default:
		return false
	}
}

func isIgnoredGoBuild(src string) bool {
	hasGoBuild := false
	var plusBuild []constraint.Expr
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "package ") {
			break
		}
		if !strings.HasPrefix(trimmed, "//") {
			continue
		}
		if constraint.IsGoBuild(trimmed) {
			hasGoBuild = true
			if expr, err := constraint.Parse(trimmed); err == nil {
				return requiresIgnoreTag(expr)
			}
			return false
		}
		if !hasGoBuild && constraint.IsPlusBuild(trimmed) {
			if expr, err := constraint.Parse(trimmed); err == nil {
				plusBuild = append(plusBuild, expr)
			}
		}
	}
	for _, expr := range plusBuild {
		if requiresIgnoreTag(expr) {
			return true
		}
	}
	return false
}

var nonLinuxGOOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true,
	"hurd": true, "illumos": true, "ios": true, "js": true, "netbsd": true,
	"openbsd": true, "plan9": true, "solaris": true, "wasip1": true, "windows": true, "zos": true,
}

var nonAMD64GOARCH = map[string]bool{
	"386": true, "arm": true, "arm64": true, "loong64": true, "mips": true,
	"mips64": true, "mips64le": true, "mipsle": true, "ppc64": true, "ppc64le": true,
	"riscv64": true, "s390x": true, "wasm": true,
}

// matchesTypeCheckPlatform filters platform-specific Go files to a single consistent target
// (linux/amd64 plus any caller-specified build tags) so go/types avoids duplicate declarations
// across *_unix.go / *_win.go / *_plan9.go variants while keeping custom-tagged files active.
func matchesTypeCheckPlatform(filename, src string, extraTags map[string]bool) bool {
	if isIgnoredGoBuild(src) {
		return false
	}
	base := strings.TrimSuffix(path.Base(filename), ".go")
	base = strings.TrimSuffix(base, "_test")
	parts := strings.Split(base, "_")
	if len(parts) >= 2 {
		last := parts[len(parts)-1]
		if nonLinuxGOOS[last] || nonAMD64GOARCH[last] {
			return false
		}
		if len(parts) >= 3 && nonLinuxGOOS[parts[len(parts)-2]] {
			return false
		}
	}
	hasGoBuild := false
	var plusBuild []constraint.Expr
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "package ") {
			break
		}
		if !strings.HasPrefix(trimmed, "//") {
			continue
		}
		if constraint.IsGoBuild(trimmed) {
			hasGoBuild = true
			if expr, err := constraint.Parse(trimmed); err == nil {
				return evalTypeCheckTag(expr, extraTags)
			}
		} else if !hasGoBuild && constraint.IsPlusBuild(trimmed) {
			if expr, err := constraint.Parse(trimmed); err == nil {
				plusBuild = append(plusBuild, expr)
			}
		}
	}
	for _, expr := range plusBuild {
		if !evalTypeCheckTag(expr, extraTags) {
			return false
		}
	}
	return true
}

func evalTypeCheckTag(expr constraint.Expr, extraTags map[string]bool) bool {
	return expr.Eval(func(tag string) bool {
		switch tag {
		case "linux", "unix", "amd64", "gc", "go1.1", "go1.18", "go1.19", "go1.20",
			"go1.21", "go1.22", "go1.23", "go1.24", "go1.25", "go1.26", "go1.27":
			return true
		case "ignore", "cgo":
			return false
		}
		if nonLinuxGOOS[tag] || nonAMD64GOARCH[tag] {
			return false
		}
		if extraTags[tag] {
			return true
		}
		return false
	})
}

type goTypeResolver map[string]*types.Package

func (r goTypeResolver) Import(pkg string) (*types.Package, error) {
	if p := r[pkg]; p != nil {
		return p, nil
	}
	name := path.Base(pkg)
	if !token.IsIdentifier(name) {
		name = "unknown"
	}
	p := types.NewPackage(pkg, name)
	p.MarkComplete()
	r[pkg] = p
	return p, nil
}

// topoSortGoPackages sorts intra-module packages so dependencies are type-checked
// before dependents, keeping non-_test packages before _test packages.
func topoSortGoPackages(groups map[string][]*ast.File) []string {
	pkgs := make([]string, 0, len(groups))
	for pkg := range groups {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	present := make(map[string]bool, len(pkgs))
	for _, p := range pkgs {
		present[p] = true
	}

	inDeg := make(map[string]int, len(pkgs))
	adj := make(map[string][]string, len(pkgs))
	seenEdge := map[[2]string]bool{}
	addEdge := func(dep, user string) {
		if dep == user || !present[dep] || !present[user] {
			return
		}
		edge := [2]string{dep, user}
		if seenEdge[edge] {
			return
		}
		seenEdge[edge] = true
		adj[dep] = append(adj[dep], user)
		inDeg[user]++
	}

	for _, pkg := range pkgs {
		if strings.HasSuffix(pkg, "_test") {
			addEdge(strings.TrimSuffix(pkg, "_test"), pkg)
		}
		for _, f := range groups[pkg] {
			for _, imp := range f.Imports {
				target := strings.Trim(imp.Path.Value, "\"`")
				addEdge(target, pkg)
			}
		}
	}

	var ready []string
	for _, p := range pkgs {
		if inDeg[p] == 0 {
			ready = append(ready, p)
		}
	}
	sortOrder := func(list []string) {
		sort.Slice(list, func(i, j int) bool {
			ti := strings.HasSuffix(list[i], "_test")
			tj := strings.HasSuffix(list[j], "_test")
			if ti != tj {
				return !ti
			}
			return list[i] < list[j]
		})
	}
	sortOrder(ready)

	ordered := make([]string, 0, len(pkgs))
	visited := make(map[string]bool, len(pkgs))
	for len(ready) > 0 {
		cur := ready[0]
		ready = ready[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		ordered = append(ordered, cur)
		for _, nxt := range adj[cur] {
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				ready = append(ready, nxt)
			}
		}
		sortOrder(ready)
	}

	var rem []string
	for _, p := range pkgs {
		if !visited[p] {
			rem = append(rem, p)
		}
	}
	sortOrder(rem)
	return append(ordered, rem...)
}

func namedGoTypeName(typ types.Type) string {
	if typ == nil {
		return ""
	}
	if p, ok := typ.(*types.Pointer); ok {
		typ = p.Elem()
	}
	if n, ok := typ.(*types.Named); ok && n.Obj() != nil {
		return n.Obj().Name()
	}
	if a, ok := typ.(*types.Alias); ok && a.Obj() != nil {
		return a.Obj().Name()
	}
	return ""
}

func qualifyGoFunc(fn *types.Func) string {
	if fn == nil || fn.Pkg() == nil {
		return ""
	}
	prefix := fn.Pkg().Path()
	if sig, ok := fn.Type().(*types.Signature); ok && sig.Recv() != nil {
		if recv := namedGoTypeName(sig.Recv().Type()); recv != "" {
			prefix += "." + recv
		}
	}
	return prefix + "." + fn.Name()
}

func qualifyGoSelection(sel *types.Selection) (callRef, typeRef string) {
	if sel == nil || sel.Obj() == nil {
		return "", ""
	}
	recv := sel.Recv()
	if p, ok := recv.(*types.Pointer); ok {
		recv = p.Elem()
	}
	var recvPkg, recvName string
	switch r := recv.(type) {
	case *types.Named:
		if r.Obj() != nil {
			recvName = r.Obj().Name()
			if r.Obj().Pkg() != nil {
				recvPkg = r.Obj().Pkg().Path()
			}
		}
	case *types.Alias:
		if r.Obj() != nil {
			recvName = r.Obj().Name()
			if r.Obj().Pkg() != nil {
				recvPkg = r.Obj().Pkg().Path()
			}
		}
	}
	switch obj := sel.Obj().(type) {
	case *types.Func:
		if ref := qualifyGoFunc(obj); ref != "" {
			callRef = ref
		}
		if recvPkg != "" && recvName != "" && obj.Exported() {
			alt := recvPkg + "." + recvName + "." + obj.Name()
			if callRef == "" {
				callRef = alt
			} else if alt != callRef {
				typeRef = alt
			}
		}
	case *types.Var:
		if recvPkg != "" && recvName != "" && obj.Exported() {
			typeRef = recvPkg + "." + recvName + "." + obj.Name()
		}
	}
	return callRef, typeRef
}

func qualifyGoObject(obj types.Object) string {
	if obj == nil || obj.Pkg() == nil || !obj.Exported() {
		return ""
	}
	if obj.Parent() != obj.Pkg().Scope() {
		return ""
	}
	return obj.Pkg().Path() + "." + obj.Name()
}

func qualifyGoPackageValue(obj types.Object) string {
	if obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return ""
	}
	return obj.Pkg().Path() + "." + obj.Name()
}

func collectGoRefs(node ast.Node, info *types.Info, calls, typeRefs, dataRefs, positional, keyed, emptyLits map[string]bool) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CompositeLit:
			if tv, ok := info.Types[x]; ok && tv.Type != nil {
				t := tv.Type
				if p, ok := t.(*types.Pointer); ok {
					t = p.Elem()
				}
				var pkgPath, typeName string
				switch nt := t.(type) {
				case *types.Named:
					if nt.Obj() != nil && nt.Obj().Pkg() != nil {
						pkgPath, typeName = nt.Obj().Pkg().Path(), nt.Obj().Name()
					}
				case *types.Alias:
					if nt.Obj() != nil && nt.Obj().Pkg() != nil {
						pkgPath, typeName = nt.Obj().Pkg().Path(), nt.Obj().Name()
					}
				}
				if pkgPath != "" && typeName != "" {
					base := pkgPath + "." + typeName
					typeRefs[base] = true
					if len(x.Elts) == 0 {
						if emptyLits != nil {
							emptyLits[base] = true
						}
					} else {
						for _, elt := range x.Elts {
							if kv, ok := elt.(*ast.KeyValueExpr); ok {
								if id, ok := kv.Key.(*ast.Ident); ok && id.IsExported() {
									fieldRef := base + "." + id.Name
									typeRefs[fieldRef] = true
									if keyed != nil {
										keyed[fieldRef] = true
									}
								}
							} else if positional != nil {
								positional[base] = true
							}
						}
					}
				}
			}
		case *ast.SelectorExpr:
			if sel, ok := info.Selections[x]; ok {
				cRef, tRef := qualifyGoSelection(sel)
				if cRef != "" {
					calls[cRef] = true
				}
				if tRef != "" {
					typeRefs[tRef] = true
				}
			}
		case *ast.Ident:
			obj := info.Uses[x]
			if obj == nil {
				return true
			}
			switch u := obj.(type) {
			case *types.Func:
				if ref := qualifyGoFunc(u); ref != "" {
					calls[ref] = true
				}
			case *types.TypeName:
				if ref := qualifyGoObject(u); ref != "" {
					typeRefs[ref] = true
				}
			case *types.Const, *types.Var:
				if ref := qualifyGoObject(u); ref != "" {
					typeRefs[ref] = true
				}
				if dataRefs != nil {
					if ref := qualifyGoPackageValue(u); ref != "" {
						dataRefs[ref] = true
					}
				}
			}
		}
		return true
	})
}

func sortedMapKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func astDigest(node ast.Node) string {
	if node == nil {
		return ""
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, token.NewFileSet(), node); err != nil {
		return ""
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:])
}

// inspectGoModule type-checks a Go module's packages in topological order using res
// (which may already contain producer packages) and extracts function/init call and type references.
func inspectGoModule(res goTypeResolver, source *goModuleSource, declarationsOnly, includeTests bool, extraTags map[string]bool) *goModuleAnalysis {
	set := token.NewFileSet()
	groups := map[string][]*ast.File{}
	locations := map[*ast.File]string{}
	report := &goModuleAnalysis{
		Module:   source.Module,
		Imports:  map[string][]string{},
		Values:   map[string]string{},
		Packages: map[string]*types.Package{},
	}

	names := make([]string, 0, len(source.Files))
	for name := range source.Files {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		isTestFile := strings.HasSuffix(name, "_test.go")
		if isTestFile && (!includeTests || declarationsOnly) {
			continue
		}
		src := source.Files[name]
		if !matchesTypeCheckPlatform(name, src, extraTags) {
			continue
		}
		file, err := parser.ParseFile(set, name, src, parser.SkipObjectResolution)
		if err != nil {
			report.Skipped++
			continue
		}
		dir := path.Dir(name)
		pkg := source.Module
		if dir != "." && dir != "" {
			pkg = path.Join(source.Module, dir)
		}
		if strings.HasSuffix(file.Name.Name, "_test") {
			pkg += "_test"
		}
		groups[pkg] = append(groups[pkg], file)
		locations[file] = name
		for _, imp := range file.Imports {
			report.Imports[name] = append(report.Imports[name], strings.Trim(imp.Path.Value, "\"`"))
		}
	}

	packages := topoSortGoPackages(groups)
	testSet := map[string]bool{}

	for _, pkg := range packages {
		info := &types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Uses:       map[*ast.Ident]types.Object{},
			Defs:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
		}
		cfg := types.Config{
			Importer:         res,
			IgnoreFuncBodies: declarationsOnly,
			Error:            func(error) { report.Errors++ },
		}
		checked, _ := cfg.Check(pkg, set, groups[pkg], info)
		if checked != nil {
			res[pkg] = checked
			report.Packages[pkg] = checked
		}
		if declarationsOnly {
			continue
		}

		var pkgScope *types.Scope
		if checked != nil {
			pkgScope = checked.Scope()
		}

		for _, f := range groups[pkg] {
			loc := locations[f]
			isTestFile := strings.HasSuffix(loc, "_test.go")
			initCalls := map[string]bool{}
			initTypes := map[string]bool{}
			initDataRefs := map[string]bool{}
			initPos := map[string]bool{}
			initKeyed := map[string]bool{}
			initEmpty := map[string]bool{}
			var initDigests []string
			hasPkgInit := false
			hasExplicitInit := false

			for _, decl := range f.Decls {
				switch d := decl.(type) {
				case *ast.GenDecl:
					if d.Tok == token.VAR || d.Tok == token.TYPE || d.Tok == token.CONST {
						declCalls := map[string]bool{}
						declTypes := map[string]bool{}
						declDataRefs := map[string]bool{}
						declPos := map[string]bool{}
						declKeyed := map[string]bool{}
						declEmpty := map[string]bool{}
						collectGoRefs(d, info, declCalls, declTypes, declDataRefs, declPos, declKeyed, declEmpty)
						hasVarInit := false
						if d.Tok == token.VAR || d.Tok == token.CONST {
							for _, spec := range d.Specs {
								vs, ok := spec.(*ast.ValueSpec)
								if !ok {
									continue
								}
								if d.Tok == token.VAR && len(vs.Values) > 0 {
									hasVarInit = true
								}
								for i, ident := range vs.Names {
									if ident.Name == "_" {
										continue
									}
									sym := pkg + "." + ident.Name
									valKey := d.Tok.String() + ":" + formatExpr(vs.Type) + "="
									if d.Tok == token.CONST && pkgScope != nil {
										if c, ok := pkgScope.Lookup(ident.Name).(*types.Const); ok && c.Val() != nil {
											valKey += c.Val().ExactString()
										}
									}
									if i < len(vs.Values) {
										valKey += "|" + formatExpr(vs.Values[i])
									}
									if d.Tok == token.VAR {
										line := set.PositionFor(vs.Pos(), false).Line
										if !d.Lparen.IsValid() {
											line = set.PositionFor(d.Pos(), false).Line
										}
										if embeds := embedDigestAboveLine(loc, source.Files[loc], line, source.AssetDigests); embeds != "" {
											valKey += "|embed:" + embeds
										}
									}
									report.Values[sym] = valKey
								}
							}
						}
						hasRefs := len(declCalls)+len(declTypes)+len(declDataRefs)+len(declPos)+len(declKeyed)+len(declEmpty) > 0
						if hasRefs {
							for k := range declCalls {
								initCalls[k] = true
							}
							for k := range declTypes {
								initTypes[k] = true
							}
							for k := range declDataRefs {
								initDataRefs[k] = true
							}
							for k := range declPos {
								initPos[k] = true
							}
							for k := range declKeyed {
								initKeyed[k] = true
							}
							for k := range declEmpty {
								initEmpty[k] = true
							}
						}
						if hasRefs || hasVarInit {
							hasPkgInit = true
							if hasVarInit {
								hasExplicitInit = true
							}
							initDigests = append(initDigests, astDigest(d))
						}
					}
				case *ast.FuncDecl:
					if d.Body == nil {
						continue
					}
					if d.Recv == nil && d.Name.Name == "init" {
						hasPkgInit = true
						hasExplicitInit = true
						collectGoRefs(d.Body, info, initCalls, initTypes, initDataRefs, initPos, initKeyed, initEmpty)
						initDigests = append(initDigests, astDigest(d.Body))
						continue
					}
					obj, _ := info.Defs[d.Name].(*types.Func)
					name := qualifyGoFunc(obj)
					if name == "" {
						continue
					}
					isTest := isTestFile && d.Recv == nil && strings.HasPrefix(d.Name.Name, "Test") && d.Type != nil && d.Type.Params.NumFields() == 1
					if isTest {
						testSet[d.Name.Name] = true
					}
					calls := map[string]bool{}
					typeRefs := map[string]bool{}
					dataRefs := map[string]bool{}
					positional := map[string]bool{}
					keyed := map[string]bool{}
					emptyLits := map[string]bool{}
					if d.Recv != nil {
						collectGoRefs(d.Recv, info, calls, typeRefs, dataRefs, positional, keyed, emptyLits)
					}
					if d.Type != nil {
						collectGoRefs(d.Type, info, calls, typeRefs, dataRefs, positional, keyed, emptyLits)
					}
					collectGoRefs(d.Body, info, calls, typeRefs, dataRefs, positional, keyed, emptyLits)
					report.Functions = append(report.Functions, goFunctionInfo{
						Name:       name,
						File:       loc,
						Package:    pkg,
						Exported:   d.Name.IsExported() && (d.Recv == nil || ast.IsExported(receiverTypeName(d.Recv))),
						Test:       isTest,
						TestFile:   isTestFile,
						BodyDigest: astDigest(d.Body),
						Calls:      sortedMapKeys(calls),
						Types:      sortedMapKeys(typeRefs),
						DataRefs:   sortedMapKeys(dataRefs),
						Positional: sortedMapKeys(positional),
						Keyed:      sortedMapKeys(keyed),
						EmptyLits:  sortedMapKeys(emptyLits),
					})
				}
			}

			if hasExplicitInit || (hasPkgInit && (len(initCalls) > 0 || len(initTypes) > 0 || len(initDataRefs) > 0 || len(initPos) > 0 || len(initKeyed) > 0 || len(initEmpty) > 0)) {
				sort.Strings(initDigests)
				sum := sha256.Sum256([]byte(strings.Join(initDigests, "\n")))
				report.Functions = append(report.Functions, goFunctionInfo{
					Name:       pkg + ".$init",
					File:       loc,
					Package:    pkg,
					TestFile:   isTestFile,
					Init:       true,
					BodyDigest: hex.EncodeToString(sum[:]),
					Calls:      sortedMapKeys(initCalls),
					Types:      sortedMapKeys(initTypes),
					DataRefs:   sortedMapKeys(initDataRefs),
					Positional: sortedMapKeys(initPos),
					Keyed:      sortedMapKeys(initKeyed),
					EmptyLits:  sortedMapKeys(initEmpty),
				})
			}
		}
	}

	report.TestNames = sortedMapKeys(testSet)
	return report
}

func fileImportAliases(f *ast.File, checked map[string]*types.Package) map[string]string {
	aliases := map[string]string{}
	for _, imp := range f.Imports {
		importPath := strings.Trim(imp.Path.Value, "\"`")
		if importPath == "" {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name != "_" && imp.Name.Name != "." {
				aliases[imp.Name.Name] = importPath
			}
			continue
		}
		alias := ""
		if p := checked[importPath]; p != nil && p.Name() != "" {
			alias = p.Name()
		} else {
			base := path.Base(importPath)
			if len(base) >= 2 && base[0] == 'v' && base[1] >= '2' && base[1] <= '9' {
				parent := path.Dir(importPath)
				if parent != "." && parent != "" {
					base = path.Base(parent)
				}
			}
			alias = base
		}
		if token.IsIdentifier(alias) {
			aliases[alias] = importPath
		}
	}
	return aliases
}

func formatQualifiedType(x ast.Expr, aliases map[string]string) string {
	if x == nil {
		return ""
	}
	switch t := x.(type) {
	case *ast.Ident:
		if t.Name == "interface{}" {
			return "any"
		}
		return t.Name
	case *ast.SelectorExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			if pkgPath, found := aliases[id.Name]; found {
				return pkgPath + "." + t.Sel.Name
			}
		}
		return formatQualifiedType(t.X, aliases) + "." + t.Sel.Name
	case *ast.StarExpr:
		return "*" + formatQualifiedType(t.X, aliases)
	case *ast.ArrayType:
		if t.Len == nil {
			return "[]" + formatQualifiedType(t.Elt, aliases)
		}
		return "[" + formatExpr(t.Len) + "]" + formatQualifiedType(t.Elt, aliases)
	case *ast.MapType:
		return "map[" + formatQualifiedType(t.Key, aliases) + "]" + formatQualifiedType(t.Value, aliases)
	case *ast.ChanType:
		switch t.Dir {
		case ast.SEND:
			return "chan<- " + formatQualifiedType(t.Value, aliases)
		case ast.RECV:
			return "<-chan " + formatQualifiedType(t.Value, aliases)
		default:
			return "chan " + formatQualifiedType(t.Value, aliases)
		}
	case *ast.Ellipsis:
		return "..." + formatQualifiedType(t.Elt, aliases)
	case *ast.ParenExpr:
		return "(" + formatQualifiedType(t.X, aliases) + ")"
	case *ast.IndexExpr:
		return formatQualifiedType(t.X, aliases) + "[" + formatQualifiedType(t.Index, aliases) + "]"
	case *ast.IndexListExpr:
		parts := make([]string, len(t.Indices))
		for i, idx := range t.Indices {
			parts[i] = formatQualifiedType(idx, aliases)
		}
		return formatQualifiedType(t.X, aliases) + "[" + strings.Join(parts, ",") + "]"
	case *ast.FuncType:
		return "func" + formatFuncSigQualified(t, aliases)
	case *ast.InterfaceType:
		if t.Methods == nil || len(t.Methods.List) == 0 {
			return "any"
		}
		return formatExpr(t)
	case *ast.BinaryExpr:
		return formatQualifiedType(t.X, aliases) + t.Op.String() + formatQualifiedType(t.Y, aliases)
	case *ast.UnaryExpr:
		return t.Op.String() + formatQualifiedType(t.X, aliases)
	default:
		return formatExpr(x)
	}
}

func formatTypeParamsQualified(fl *ast.FieldList, aliases map[string]string) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	var parts []string
	for _, f := range fl.List {
		constraint := formatQualifiedType(f.Type, aliases)
		for range max(1, len(f.Names)) {
			parts = append(parts, constraint)
		}
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func formatFieldsQualified(fl *ast.FieldList, aliases map[string]string) string {
	if fl == nil {
		return ""
	}
	var parts []string
	for _, f := range fl.List {
		typ := formatQualifiedType(f.Type, aliases)
		for range max(1, len(f.Names)) {
			parts = append(parts, typ)
		}
	}
	return strings.Join(parts, ",")
}

func formatFuncSigQualified(t *ast.FuncType, aliases map[string]string) string {
	if t == nil {
		return "()()"
	}
	return formatTypeParamsQualified(t.TypeParams, aliases) + "(" + formatFieldsQualified(t.Params, aliases) + ")(" + formatFieldsQualified(t.Results, aliases) + ")"
}

func formatExpr(x ast.Node) string {
	if x == nil {
		return ""
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, token.NewFileSet(), x); err != nil {
		return ""
	}
	return strings.ReplaceAll(buf.String(), "interface{}", "any")
}

func receiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	t := strings.TrimPrefix(formatExpr(recv.List[0].Type), "*")
	name, _, _ := strings.Cut(t, "[")
	return name
}

func embeddedFieldName(expr ast.Expr) string {
	t := strings.TrimPrefix(formatExpr(expr), "*")
	t, _, _ = strings.Cut(t, "[")
	if idx := strings.LastIndexByte(t, '.'); idx >= 0 {
		return t[idx+1:]
	}
	return t
}

type apiItemKey struct {
	pkg   string
	owner string
	name  string
}

type apiItemEntry struct {
	kind  string
	forms []string
}

type apiSurface struct {
	packages map[string]bool
	items    map[apiItemKey]apiItemEntry
}

func extractGoAPISurface(source *goModuleSource, checked map[string]*types.Package) apiSurface {
	surface := apiSurface{
		packages: map[string]bool{},
		items:    map[apiItemKey]apiItemEntry{},
	}
	formSets := map[apiItemKey]map[string]bool{}
	kinds := map[apiItemKey]string{}

	add := func(pkg, kind, owner, name, form string) {
		k := apiItemKey{pkg: pkg, owner: owner, name: name}
		if formSets[k] == nil {
			formSets[k] = map[string]bool{}
		}
		formSets[k][kind+":"+form] = true
		if kinds[k] == "" {
			kinds[k] = kind
		}
	}

	names := make([]string, 0, len(source.Files))
	for name := range source.Files {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, rel := range names {
		if strings.HasSuffix(rel, "_test.go") || isInternalGoPackage(rel) {
			continue
		}
		src := source.Files[rel]
		if isIgnoredGoBuild(src) {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil || f.Name == nil || f.Name.Name == "main" {
			continue
		}
		dir := path.Dir(rel)
		pkg := source.Module
		if dir != "." && dir != "" {
			pkg = path.Join(source.Module, dir)
		}
		surface.packages[pkg] = true
		var pkgScope *types.Scope
		if cp := checked[pkg]; cp != nil {
			pkgScope = cp.Scope()
		}
		aliases := fileImportAliases(f, checked)

		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				owner := ""
				kind := "function"
				recvPrefix := ""
				if d.Recv != nil && len(d.Recv.List) > 0 {
					raw := formatExpr(d.Recv.List[0].Type)
					if strings.HasPrefix(raw, "*") {
						recvPrefix = "*"
					}
					owner = receiverTypeName(d.Recv)
					if !ast.IsExported(owner) {
						continue
					}
					kind = "method"
				}
				add(pkg, kind, owner, d.Name.Name, recvPrefix+formatFuncSigQualified(d.Type, aliases))
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if !s.Name.IsExported() {
							continue
						}
						name := s.Name.Name
						tparams := formatTypeParamsQualified(s.TypeParams, aliases)
						switch v := s.Type.(type) {
						case *ast.InterfaceType:
							add(pkg, "interface", "", name, "interface"+tparams)
							if v.Methods != nil {
								for _, m := range v.Methods.List {
									if len(m.Names) == 0 {
										qt := formatQualifiedType(m.Type, aliases)
										add(pkg, "embedded", name, qt, qt)
										continue
									}
									if ft, ok := m.Type.(*ast.FuncType); ok {
										add(pkg, "requirement", name, m.Names[0].Name, formatFuncSigQualified(ft, aliases))
									}
								}
							}
						case *ast.StructType:
							add(pkg, "struct", "", name, "struct"+tparams)
							var layout []string
							if v.Fields != nil {
								for _, m := range v.Fields.List {
									ft := formatQualifiedType(m.Type, aliases)
									if len(m.Names) == 0 {
										fn := embeddedFieldName(m.Type)
										add(pkg, "field", name, fn, "embedded:"+ft)
										layout = append(layout, "embedded:"+fn+":"+ft)
										continue
									}
									for _, fn := range m.Names {
										add(pkg, "field", name, fn.Name, ft)
										layout = append(layout, fn.Name+":"+ft)
									}
								}
							}
							add(pkg, "struct_layout", name, "$layout", strings.Join(layout, ";"))
						case *ast.FuncType:
							alias := ""
							extra := ""
							if s.Assign.IsValid() {
								alias = "="
								extra = aliasUnderlyingForm(pkgScope, name)
							}
							add(pkg, "type", "", name, alias+tparams+formatFuncSigQualified(v, aliases)+extra)
						default:
							alias := ""
							extra := ""
							if s.Assign.IsValid() {
								alias = "="
								extra = aliasUnderlyingForm(pkgScope, name)
							}
							add(pkg, "type", "", name, alias+tparams+formatQualifiedType(v, aliases)+extra)
						}
					case *ast.ValueSpec:
						for i, ident := range s.Names {
							if !ident.IsExported() {
								continue
							}
							typStr := formatQualifiedType(s.Type, aliases)
							valStr := ""
							if d.Tok == token.CONST && pkgScope != nil {
								if c, ok := pkgScope.Lookup(ident.Name).(*types.Const); ok && c.Val() != nil {
									valStr = c.Val().ExactString()
								}
							}
							if valStr == "" && i < len(s.Values) {
								valStr = formatExpr(s.Values[i])
							}
							if d.Tok == token.VAR {
								if embeds := specEmbedDigest(rel, s, d, source.AssetDigests); embeds != "" {
									valStr += "|embed:" + embeds
								}
							}
							add(pkg, d.Tok.String(), "", ident.Name, typStr+"="+valStr)
						}
					}
				}
			}
		}
	}

	for k, set := range formSets {
		surface.items[k] = apiItemEntry{
			kind:  kinds[k],
			forms: sortedMapKeys(set),
		}
	}
	return surface
}

func normalizedBuildConstraints(src string) string {
	hasGoBuild := false
	var plus []string
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "package ") {
			break
		}
		if !strings.HasPrefix(trimmed, "//") {
			continue
		}
		if constraint.IsGoBuild(trimmed) {
			hasGoBuild = true
			if expr, err := constraint.Parse(trimmed); err == nil {
				return "go:build:" + expr.String()
			}
			return "go:build:raw:" + trimmed
		}
		if !hasGoBuild && constraint.IsPlusBuild(trimmed) {
			if expr, err := constraint.Parse(trimmed); err == nil {
				plus = append(plus, expr.String())
			} else {
				plus = append(plus, trimmed)
			}
		}
	}
	if len(plus) == 0 {
		return ""
	}
	return "+build:" + strings.Join(plus, "\n")
}

func aliasUnderlyingForm(pkgScope *types.Scope, name string) string {
	if pkgScope == nil {
		return ""
	}
	tn, ok := pkgScope.Lookup(name).(*types.TypeName)
	if !ok || tn.Type() == nil {
		return ""
	}
	underlying := tn.Type().Underlying()
	if underlying == nil {
		return ""
	}
	var methods []string
	mset := types.NewMethodSet(types.NewPointer(tn.Type()))
	for i := range mset.Len() {
		sel := mset.At(i)
		if fn, ok := sel.Obj().(*types.Func); ok && fn.Exported() {
			methods = append(methods, fn.Name()+":"+types.TypeString(fn.Type(), nil))
		}
	}
	sort.Strings(methods)
	form := "|underlying:" + types.TypeString(underlying, nil)
	if len(methods) > 0 {
		form += "|methods:" + strings.Join(methods, ";")
	}
	return form
}

func parseEmbedPatterns(text string) []string {
	rest := strings.TrimPrefix(text, "//go:embed")
	if rest == text || len(rest) == 0 || (rest[0] != ' ' && rest[0] != '\t') {
		return nil
	}
	var patterns []string
	rest = strings.TrimSpace(rest)
	for len(rest) > 0 {
		if rest[0] == '"' || rest[0] == '`' {
			quote := rest[0]
			end := 1
			for end < len(rest) && rest[end] != quote {
				if quote == '"' && rest[end] == '\\' && end+1 < len(rest) {
					end += 2
					continue
				}
				end++
			}
			if end < len(rest) {
				patterns = append(patterns, rest[1:end])
				rest = strings.TrimSpace(rest[end+1:])
				continue
			}
		}
		idx := strings.IndexAny(rest, " \t")
		if idx < 0 {
			patterns = append(patterns, rest)
			break
		}
		patterns = append(patterns, rest[:idx])
		rest = strings.TrimSpace(rest[idx+1:])
	}
	return patterns
}

func embedPatternsDigest(filePath string, patterns []string, assets map[string]string) string {
	if len(patterns) == 0 {
		return ""
	}
	dir := path.Dir(filePath)
	var entries []string
	for _, raw := range patterns {
		includeHidden := strings.HasPrefix(raw, "all:")
		pat := strings.TrimPrefix(raw, "all:")
		pat = strings.TrimPrefix(path.Clean(pat), "./")
		var matched []string
		for assetPath, sum := range assets {
			rel := assetPath
			if dir != "." && dir != "" {
				var ok bool
				rel, ok = strings.CutPrefix(assetPath, dir+"/")
				if !ok {
					continue
				}
			}
			if !includeHidden && hasHiddenEmbedSegment(rel) {
				continue
			}
			if matchesEmbedPattern(rel, pat) {
				matched = append(matched, rel+"="+sum)
			}
		}
		sort.Strings(matched)
		entries = append(entries, raw+":"+strings.Join(matched, ","))
	}
	return strings.Join(entries, ";")
}

func hasHiddenEmbedSegment(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "_") {
			return true
		}
	}
	return false
}

func matchesEmbedPattern(rel, pat string) bool {
	if rel == pat || strings.HasPrefix(rel, pat+"/") {
		return true
	}
	if ok, err := path.Match(pat, rel); err == nil && ok {
		return true
	}
	// Pattern may match an ancestor directory (e.g. "templates/*").
	for cur := path.Dir(rel); cur != "." && cur != ""; cur = path.Dir(cur) {
		if ok, err := path.Match(pat, cur); err == nil && ok {
			return true
		}
	}
	return false
}

func embedDigestAboveLine(filePath, src string, line int, assets map[string]string) string {
	if line <= 1 || len(assets) == 0 {
		return ""
	}
	lines := strings.Split(src, "\n")
	if line-1 > len(lines) {
		return ""
	}
	var patterns []string
	for i := line - 2; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || !strings.HasPrefix(trimmed, "//") {
			break
		}
		patterns = append(patterns, parseEmbedPatterns(trimmed)...)
	}
	if len(patterns) == 0 {
		return ""
	}
	slices.Reverse(patterns)
	return embedPatternsDigest(filePath, patterns, assets)
}

func specEmbedDigest(filePath string, spec *ast.ValueSpec, decl *ast.GenDecl, assets map[string]string) string {
	var group *ast.CommentGroup
	if spec.Doc != nil {
		group = spec.Doc
	} else if !decl.Lparen.IsValid() {
		group = decl.Doc
	}
	if group == nil {
		return ""
	}
	var patterns []string
	for _, c := range group.List {
		patterns = append(patterns, parseEmbedPatterns(c.Text)...)
	}
	return embedPatternsDigest(filePath, patterns, assets)
}

func normalizedSemanticDirectives(filePath, src string, assets map[string]string) string {
	buildTag := normalizedBuildConstraints(src)
	var patterns []string
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		patterns = append(patterns, parseEmbedPatterns(trimmed)...)
	}
	if len(patterns) == 0 {
		return buildTag
	}
	return buildTag + "\x00embed:" + embedPatternsDigest(filePath, patterns, assets)
}

func normalizedFileDigest(name, src string, assets map[string]string) string {
	directives := normalizedSemanticDirectives(name, src, assets)
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		sum := sha256.Sum256([]byte(directives + "\x00" + strings.TrimSpace(src)))
		return "raw:" + hex.EncodeToString(sum[:])
	}
	return directives + "\x00" + astDigest(f)
}

func changedProductionFiles(base, candidate *goModuleSource) (map[string]bool, map[string]bool) {
	files := map[string]bool{}
	pkgs := map[string]bool{}
	all := map[string]bool{}
	for name := range base.Files {
		all[name] = true
	}
	for name := range candidate.Files {
		all[name] = true
	}
	for name := range all {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		bSrc, inBase := base.Files[name]
		cSrc, inCand := candidate.Files[name]
		if (!inBase || isIgnoredGoBuild(bSrc)) && (!inCand || isIgnoredGoBuild(cSrc)) {
			continue
		}
		if inBase && inCand && normalizedFileDigest(name, bSrc, base.AssetDigests) == normalizedFileDigest(name, cSrc, candidate.AssetDigests) {
			continue
		}
		files[name] = true
		if !isInternalGoPackage(name) {
			dir := path.Dir(name)
			pkg := base.Module
			if dir != "." && dir != "" {
				pkg = path.Join(base.Module, dir)
			}
			pkgs[pkg] = true
		}
	}
	return files, pkgs
}

func formatSymbol(pkg, owner, name string) string {
	if owner == "" {
		return pkg + "." + name
	}
	return pkg + "." + owner + "." + name
}

// compareGoPublicAPI deterministically compares the exported Go API surface and reachable
// production implementations between base and candidate module archives.
func compareGoPublicAPI(baseArchive, candidateArchive, expectedModule, manifestPath string) (*goAPIDiff, error) {
	base, err := readGoModuleArchive(baseArchive, manifestPath)
	if err != nil {
		return nil, err
	}
	candidate, err := readGoModuleArchive(candidateArchive, manifestPath)
	if err != nil {
		return nil, err
	}
	if expectedModule != "" && (base.Module != expectedModule || candidate.Module != expectedModule) {
		return nil, fmt.Errorf("producer module mismatch: expected %s, got base=%s candidate=%s", expectedModule, base.Module, candidate.Module)
	}
	if base.Module != candidate.Module {
		return nil, fmt.Errorf("producer module path changed from %s to %s", base.Module, candidate.Module)
	}
	return diffGoModules(base, candidate), nil
}

func diffGoModules(base, candidate *goModuleSource) *goAPIDiff {
	return diffGoModulesWithTags(base, candidate, nil)
}

func diffGoModulesWithTags(base, candidate *goModuleSource, extraTags map[string]bool) *goAPIDiff {
	diff := &goAPIDiff{
		Module:    base.Module,
		base:      base,
		candidate: candidate,
	}
	changedFiles, changedPkgs := changedProductionFiles(base, candidate)
	if len(changedFiles) == 0 {
		return diff
	}

	baseRes := goTypeResolver{}
	baseAnalysis := inspectGoModule(baseRes, base, false, false, extraTags)
	candRes := goTypeResolver{}
	candAnalysis := inspectGoModule(candRes, candidate, false, false, extraTags)

	baseSurface := extractGoAPISurface(base, baseAnalysis.Packages)
	candSurface := extractGoAPISurface(candidate, candAnalysis.Packages)

	removedPkgs := map[string]bool{}
	var changes []goAPIChange
	structuralSymbols := map[string]bool{}

	for pkg := range baseSurface.packages {
		if !candSurface.packages[pkg] {
			removedPkgs[pkg] = true
			changedPkgs[pkg] = true
			changes = append(changes, goAPIChange{
				Package:  pkg,
				Name:     path.Base(pkg),
				Symbol:   pkg,
				Kind:     "package",
				Action:   "removed",
				Breaking: true,
			})
		}
	}

	allKeys := map[apiItemKey]bool{}
	for k := range baseSurface.items {
		allKeys[k] = true
	}
	for k := range candSurface.items {
		allKeys[k] = true
	}

	sortedKeys := make([]apiItemKey, 0, len(allKeys))
	for k := range allKeys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Slice(sortedKeys, func(i, j int) bool {
		if sortedKeys[i].pkg != sortedKeys[j].pkg {
			return sortedKeys[i].pkg < sortedKeys[j].pkg
		}
		if sortedKeys[i].owner != sortedKeys[j].owner {
			return sortedKeys[i].owner < sortedKeys[j].owner
		}
		return sortedKeys[i].name < sortedKeys[j].name
	})

	for _, k := range sortedKeys {
		if removedPkgs[k.pkg] {
			continue
		}
		oldItem, inBase := baseSurface.items[k]
		newItem, inCand := candSurface.items[k]
		if inBase && inCand && oldItem.kind == newItem.kind && slices.Equal(oldItem.forms, newItem.forms) {
			continue
		}

		var kind, action string
		var breaking bool
		switch {
		case inBase && !inCand:
			// Suppress member removals when the owning type itself was removed.
			if k.owner != "" {
				if _, ownerRemains := candSurface.items[apiItemKey{pkg: k.pkg, name: k.owner}]; !ownerRemains {
					continue
				}
			}
			kind = oldItem.kind
			action = "removed"
			breaking = kind != "field" || ast.IsExported(k.name)
		case !inBase && inCand:
			kind = newItem.kind
			action = "added"
			if k.owner != "" {
				if _, ownerExisted := baseSurface.items[apiItemKey{pkg: k.pkg, name: k.owner}]; !ownerExisted {
					// Members of a brand-new type are covered by the type itself.
					continue
				}
				if kind == "requirement" || kind == "embedded" || kind == "field" {
					breaking = true
				}
			}
		default:
			kind = newItem.kind
			action = "changed"
			if kind == "field" && !ast.IsExported(k.name) {
				continue
			}
			breaking = true
		}

		sym := formatSymbol(k.pkg, k.owner, k.name)
		structuralSymbols[sym] = true
		changedPkgs[k.pkg] = true
		changes = append(changes, goAPIChange{
			Package:  k.pkg,
			Owner:    k.owner,
			Name:     k.name,
			Symbol:   sym,
			Kind:     kind,
			Action:   action,
			Breaking: breaking,
		})
	}

	// Detect changed production function bodies and walk the intra-module reverse call graph
	// so unexported/internal changes reachable from exported APIs are surfaced accurately.
	behaviorChanges := reachableBehaviorChanges(base.Module, baseAnalysis, candAnalysis, structuralSymbols)
	for _, bc := range behaviorChanges {
		changedPkgs[bc.Package] = true
		changes = append(changes, bc)
	}

	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Breaking != changes[j].Breaking {
			return changes[i].Breaking
		}
		if changes[i].Symbol != changes[j].Symbol {
			return changes[i].Symbol < changes[j].Symbol
		}
		if changes[i].Action != changes[j].Action {
			return changes[i].Action < changes[j].Action
		}
		return changes[i].Kind < changes[j].Kind
	})

	diff.ChangedPackages = sortedMapKeys(changedPkgs)
	diff.Changes = changes
	return diff
}

func reachableBehaviorChanges(module string, baseAnalysis, candAnalysis *goModuleAnalysis, structural map[string]bool) []goAPIChange {
	baseDigests := map[string]string{}
	candDigests := map[string]string{}
	exportedInfo := map[string]goFunctionInfo{}
	initPkgByKey := map[string]string{}
	reverseCallers := map[string]map[string]bool{}

	recordGraph := func(analysis *goModuleAnalysis, digests map[string]string) {
		for _, fn := range analysis.Functions {
			key := fn.Name
			if fn.Init {
				key = fn.Name + "#" + fn.File
				if !isInternalGoPackage(fn.File) {
					initPkgByKey[key] = fn.Package
				}
			}
			digests[key] = fn.BodyDigest
			if fn.Exported && !isInternalGoPackage(fn.File) {
				exportedInfo[key] = fn
			}
			for _, callee := range fn.Calls {
				if callee == key {
					continue
				}
				if strings.HasPrefix(callee, module+".") || strings.HasPrefix(callee, module+"/") {
					if reverseCallers[callee] == nil {
						reverseCallers[callee] = map[string]bool{}
					}
					reverseCallers[callee][key] = true
				}
			}
			for _, dataRef := range fn.DataRefs {
				if strings.HasPrefix(dataRef, module+".") || strings.HasPrefix(dataRef, module+"/") {
					if reverseCallers[dataRef] == nil {
						reverseCallers[dataRef] = map[string]bool{}
					}
					reverseCallers[dataRef][key] = true
				}
			}
		}
		for sym, val := range analysis.Values {
			digests["val:"+sym] = val
			// Connect data symbol to its reverse callers so changed internal vars/consts propagate.
			if reverseCallers[sym] != nil {
				if reverseCallers["val:"+sym] == nil {
					reverseCallers["val:"+sym] = map[string]bool{}
				}
				for caller := range reverseCallers[sym] {
					reverseCallers["val:"+sym][caller] = true
				}
			}
		}
	}
	recordGraph(baseAnalysis, baseDigests)
	recordGraph(candAnalysis, candDigests)
	// Ensure value-to-reader edges collected from either side attach to val:<sym>.
	for _, analysis := range []*goModuleAnalysis{baseAnalysis, candAnalysis} {
		for sym := range analysis.Values {
			for caller := range reverseCallers[sym] {
				if reverseCallers["val:"+sym] == nil {
					reverseCallers["val:"+sym] = map[string]bool{}
				}
				reverseCallers["val:"+sym][caller] = true
			}
		}
	}

	changedImpls := map[string]bool{}
	for name, bDig := range baseDigests {
		if cDig, ok := candDigests[name]; !ok || bDig != cDig {
			changedImpls[name] = true
		}
	}
	for name := range candDigests {
		if _, ok := baseDigests[name]; !ok {
			changedImpls[name] = true
		}
	}

	if len(changedImpls) == 0 {
		return nil
	}

	// Track exported packages whose package-level init() / var initializers changed
	// directly or call a changed internal/unexported helper.
	changedInitPkgs := map[string]bool{}

	// Reverse BFS from every changed implementation node to all reachable exported APIs and inits.
	reachedVia := map[string]string{}
	changedSorted := sortedMapKeys(changedImpls)
	for _, start := range changedSorted {
		if pkg, ok := initPkgByKey[start]; ok {
			changedInitPkgs[pkg] = true
		}
		if fn, ok := exportedInfo[start]; ok {
			if _, exists := reachedVia[fn.Name]; !exists {
				reachedVia[fn.Name] = ""
			}
		}
		visited := map[string]bool{start: true}
		queue := []string{start}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			callers := sortedMapKeys(reverseCallers[cur])
			for _, caller := range callers {
				if visited[caller] {
					continue
				}
				visited[caller] = true
				if pkg, ok := initPkgByKey[caller]; ok {
					changedInitPkgs[pkg] = true
				}
				if fn, ok := exportedInfo[caller]; ok {
					viaName := strings.TrimPrefix(start, "val:")
					if idx := strings.IndexByte(viaName, '#'); idx >= 0 {
						viaName = viaName[:idx]
					}
					if prev, exists := reachedVia[fn.Name]; !exists || prev > viaName {
						reachedVia[fn.Name] = viaName
					}
				}
				queue = append(queue, caller)
			}
		}
	}

	var out []goAPIChange
	for _, sym := range sortedMapKeys(reachedVia) {
		if structural[sym] {
			continue
		}
		fn := exportedInfo[sym]
		short := strings.TrimPrefix(sym, fn.Package+".")
		owner, name := "", short
		kind := "function"
		if o, n, ok := strings.Cut(short, "."); ok {
			owner, name, kind = o, n, "method"
		}
		via := reachedVia[sym]
		if via == sym {
			via = ""
		}
		out = append(out, goAPIChange{
			Package: fn.Package,
			Owner:   owner,
			Name:    name,
			Symbol:  sym,
			Kind:    kind,
			Action:  "behavior_changed",
			Via:     via,
		})
	}
	for _, pkg := range sortedMapKeys(changedInitPkgs) {
		if structural[pkg] {
			continue
		}
		out = append(out, goAPIChange{
			Package: pkg,
			Name:    path.Base(pkg),
			Symbol:  pkg,
			Kind:    "package",
			Action:  "behavior_changed",
		})
	}
	return out
}
