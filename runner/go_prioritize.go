package main

import (
	"fmt"
	"math"
	"path"
	"slices"
	"sort"
	"strings"
)

const (
	goDiminishingAlpha      = 0.5
	goCloneJaccardThreshold = 0.70
	goCloneMinTests         = 5
)

// goStaticRisk describes deterministic static API-diff and downstream usage matching signals.
// It prioritizes execution order and explains risk signals, and is strictly separate from
// confirmed execution verdicts (pass/regression/etc.).
type goStaticRisk struct {
	Level               string   `json:"level"`
	Score               float64  `json:"score"`
	PriorityRank        int      `json:"priority_rank,omitempty"`
	MatchedChanges      []string `json:"matched_changes,omitempty"`
	MatchedPackages     []string `json:"matched_packages,omitempty"`
	PrioritizedPackages []string `json:"prioritized_packages,omitempty"`
	Reasons             []string `json:"reasons,omitempty"`
	DedupReason         string   `json:"dedup_reason,omitempty"`
	CanonicalModule     string   `json:"canonical_module,omitempty"`
}

type goConsumerMatch struct {
	Risk          *goStaticRisk
	TestNames     []string
	Requires      int
	LinkedTests   int
	SymbolWeights map[string]float64
}

type goConsumerCandidate struct {
	Index      int
	Repository string
	Lockfile   string
	Match      *goConsumerMatch
}

func parseGoCommand(command []string) (packages []string, tags map[string]bool) {
	tags = map[string]bool{}
	if len(command) < 2 || command[0] != "go" || command[1] != "test" {
		return []string{"."}, tags
	}
	for i := 2; i < len(command); i++ {
		arg := command[i]
		if !strings.HasPrefix(arg, "-") {
			packages = append(packages, arg)
			continue
		}
		key, val, has := strings.Cut(arg, "=")
		switch key {
		case "-tags":
			if !has && i+1 < len(command) {
				i++
				val = command[i]
			}
			for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' }) {
				if part != "" {
					tags[part] = true
				}
			}
		case "-run", "-timeout":
			if !has && i+1 < len(command) {
				i++
			}
		}
	}
	if len(packages) == 0 {
		packages = []string{"."}
	}
	return packages, tags
}

func baseImportPath(pkg string) string {
	return strings.TrimSuffix(pkg, "_test")
}

func matchesGoPackagePattern(module, importPath, pattern string) bool {
	base := baseImportPath(importPath)
	rel := "."
	if base != module {
		suffix, ok := strings.CutPrefix(base, module+"/")
		if !ok {
			return false
		}
		rel = suffix
	}

	if pattern == base {
		return true
	}
	if pattern == "./..." || pattern == "..." {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, "/..."); ok {
		clean := strings.TrimPrefix(path.Clean(prefix), "./")
		if clean == "." || clean == "" {
			return true
		}
		return rel == clean || strings.HasPrefix(rel, clean+"/")
	}
	clean := strings.TrimPrefix(path.Clean(pattern), "./")
	if clean == "" {
		clean = "."
	}
	return rel == clean
}

func matchAnyGoPackagePattern(module, importPath string, patterns []string) bool {
	for _, pat := range patterns {
		if matchesGoPackagePattern(module, importPath, pat) {
			return true
		}
	}
	return false
}

func analyzeGoComparison(baseArchive, candidateArchive, consumerArchive, modulePath, manifestPath, lockfile string, command []string) (*goAPIDiff, *goConsumerMatch, error) {
	diff, err := compareGoPublicAPI(baseArchive, candidateArchive, modulePath, manifestPath)
	if err != nil {
		return nil, nil, err
	}
	match, err := matchGoConsumer(diff, consumerArchive, lockfile, command)
	if err != nil {
		return diff, nil, err
	}
	return diff, match, nil
}

func matchGoConsumer(diff *goAPIDiff, consumerArchive, lockfile string, command []string) (*goConsumerMatch, error) {
	consumerSrc, err := readGoModuleArchive(consumerArchive, lockfile)
	if err != nil {
		return nil, err
	}
	return matchGoConsumerSource(diff, consumerSrc, command), nil
}

func matchGoConsumerSource(diff *goAPIDiff, consumerSrc *goModuleSource, command []string) *goConsumerMatch {
	patterns, extraTags := parseGoCommand(command)
	if len(extraTags) > 0 && diff != nil && diff.base != nil && diff.candidate != nil {
		diff = diffGoModulesWithTags(diff.base, diff.candidate, extraTags)
	}
	res := goTypeResolver{}
	if diff != nil && diff.base != nil {
		inspectGoModule(res, diff.base, true, false, extraTags)
	}
	if diff != nil && diff.candidate != nil {
		// Load any newly introduced packages/declarations without overwriting base types
		// so consumer code written against base still resolves removed/changed symbols.
		candRes := goTypeResolver{}
		inspectGoModule(candRes, diff.candidate, true, false, extraTags)
		for pkgPath, pkgObj := range candRes {
			if _, exists := res[pkgPath]; !exists {
				res[pkgPath] = pkgObj
			}
		}
	}

	analysis := inspectGoModule(res, consumerSrc, false, true, extraTags)
	risk := &goStaticRisk{
		Level:           "none",
		CanonicalModule: consumerSrc.Module,
	}
	out := &goConsumerMatch{
		Risk:          risk,
		TestNames:     analysis.TestNames,
		Requires:      consumerSrc.Requires,
		SymbolWeights: map[string]float64{},
	}
	if diff == nil || (len(diff.Changes) == 0 && len(diff.ChangedPackages) == 0) {
		return out
	}

	// Build package import graph and intra-module reverse call graph.
	pkgImports := map[string]map[string]bool{}
	pkgReverseImporters := map[string]map[string]bool{}
	allBasePkgs := map[string]bool{}
	for file, imps := range analysis.Imports {
		dir := path.Dir(file)
		pkg := consumerSrc.Module
		if dir != "." && dir != "" {
			pkg = path.Join(consumerSrc.Module, dir)
		}
		allBasePkgs[pkg] = true
		if pkgImports[pkg] == nil {
			pkgImports[pkg] = map[string]bool{}
		}
		for _, imp := range imps {
			pkgImports[pkg][imp] = true
			if imp == consumerSrc.Module || strings.HasPrefix(imp, consumerSrc.Module+"/") {
				if pkgReverseImporters[imp] == nil {
					pkgReverseImporters[imp] = map[string]bool{}
				}
				pkgReverseImporters[imp][pkg] = true
			}
		}
	}
	for _, fn := range analysis.Functions {
		allBasePkgs[baseImportPath(fn.Package)] = true
	}

	selectedPkgs := map[string]bool{}
	for pkg := range allBasePkgs {
		if matchAnyGoPackagePattern(consumerSrc.Module, pkg, patterns) {
			selectedPkgs[pkg] = true
		}
	}

	// Restrict static-risk scoring to selected packages and their transitive intra-module
	// dependencies so references in unrelated packages never inflate a consumer's priority.
	activePkgs := selectedGoPackageClosure(selectedPkgs, pkgImports, consumerSrc.Module)

	// Map each function/init to its direct matches on diff.Changes.
	pkgScore := map[string]float64{}
	pkgMatchedChanges := map[string]map[string]bool{}
	matchedChangeSet := map[string]bool{}
	reasonsSet := map[string]bool{}
	highestLevel := 0 // 0=none, 1=low, 2=medium, 3=high
	linkedTestsSet := map[string]bool{}

	recordPkgHit := func(pkg, sym string, weight float64, level int, reason string) {
		if len(activePkgs) > 0 && !activePkgs[pkg] {
			return
		}
		if pkgMatchedChanges[pkg] == nil {
			pkgMatchedChanges[pkg] = map[string]bool{}
		}
		if !pkgMatchedChanges[pkg][sym] {
			pkgMatchedChanges[pkg][sym] = true
			pkgScore[pkg] += weight
		}
		matchedChangeSet[sym] = true
		if weight > out.SymbolWeights[sym] {
			out.SymbolWeights[sym] = weight
		}
		if level > highestLevel {
			highestLevel = level
		}
		if reason != "" {
			reasonsSet[reason] = true
		}
	}

	// Build consumer intra-module reverse call graph to count test functions reaching matched symbols.
	fnReverseCallers := map[string]map[string]bool{}
	testFuncsByPkg := map[string][]string{}
	fnByName := map[string]goFunctionInfo{}
	for _, fn := range analysis.Functions {
		fnByName[fn.Name] = fn
		bp := baseImportPath(fn.Package)
		if fn.Test {
			testFuncsByPkg[bp] = append(testFuncsByPkg[bp], fn.Name)
		}
		for _, callee := range fn.Calls {
			if callee == fn.Name {
				continue
			}
			if strings.HasPrefix(callee, consumerSrc.Module+".") || strings.HasPrefix(callee, consumerSrc.Module+"/") {
				if fnReverseCallers[callee] == nil {
					fnReverseCallers[callee] = map[string]bool{}
				}
				fnReverseCallers[callee][fn.Name] = true
			}
		}
	}

	markReachableTests := func(start goFunctionInfo) {
		bp := baseImportPath(start.Package)
		if len(activePkgs) > 0 && !activePkgs[bp] {
			return
		}
		if start.Test && selectedPkgs[bp] {
			linkedTestsSet[start.Name] = true
		}
		if start.Init {
			// Package initialization runs for every test in this package and any importing package.
			if selectedPkgs[bp] {
				for _, t := range testFuncsByPkg[bp] {
					linkedTestsSet[t] = true
				}
			}
			return
		}
		visited := map[string]bool{start.Name: true}
		queue := []string{start.Name}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, caller := range sortedMapKeys(fnReverseCallers[cur]) {
				if visited[caller] {
					continue
				}
				visited[caller] = true
				if cf, ok := fnByName[caller]; ok && cf.Test && selectedPkgs[baseImportPath(cf.Package)] {
					linkedTestsSet[cf.Name] = true
				}
				queue = append(queue, caller)
			}
		}
	}

	for _, change := range diff.Changes {
		// Skip purely additive non-breaking symbols.
		if change.Action == "added" && !change.Breaking {
			continue
		}

		switch change.Kind {
		case "package":
			for pkg, imps := range pkgImports {
				if !imps[change.Package] {
					continue
				}
				if len(activePkgs) > 0 && !activePkgs[pkg] {
					continue
				}
				if change.Action == "removed" {
					recordPkgHit(pkg, change.Symbol, 10.0, 3, "imports removed package "+change.Package)
				} else {
					recordPkgHit(pkg, change.Symbol, 3.0, 2, "imports package with changed init "+change.Package)
				}
				if selectedPkgs[pkg] {
					for _, t := range testFuncsByPkg[pkg] {
						linkedTestsSet[t] = true
					}
				}
			}
		case "requirement", "embedded":
			ownerSym := change.Package + "." + change.Owner
			for _, fn := range analysis.Functions {
				bp := baseImportPath(fn.Package)
				matchesType := slices.Contains(fn.Types, ownerSym)
				matchesMethod := slices.Contains(fn.Calls, change.Symbol) || slices.Contains(fn.Types, change.Symbol)
				if !matchesType && !matchesMethod {
					continue
				}
				reason := fmt.Sprintf("interface %s %s %s", ownerSym, change.Action, change.Name)
				recordPkgHit(bp, change.Symbol, 10.0, 3, reason)
				markReachableTests(fn)
			}
		case "struct_layout":
			ownerSym := change.Package + "." + change.Owner
			for _, fn := range analysis.Functions {
				bp := baseImportPath(fn.Package)
				if !slices.Contains(fn.Positional, ownerSym) {
					continue
				}
				recordPkgHit(bp, ownerSym, 8.0, 3, fmt.Sprintf("positional literal for struct %s with changed field order", ownerSym))
				markReachableTests(fn)
			}
		case "field":
			ownerSym := change.Package + "." + change.Owner
			for _, fn := range analysis.Functions {
				bp := baseImportPath(fn.Package)
				directField := slices.Contains(fn.Types, change.Symbol) || slices.Contains(fn.Keyed, change.Symbol)
				positional := slices.Contains(fn.Positional, ownerSym)
				emptyLit := slices.Contains(fn.EmptyLits, ownerSym)
				if change.Action == "added" {
					if positional {
						recordPkgHit(bp, change.Symbol, 8.0, 3, fmt.Sprintf("positional literal for struct %s with added field %s", ownerSym, change.Name))
						markReachableTests(fn)
					} else if emptyLit || hasPrefixEntry(fn.Keyed, ownerSym+".") {
						recordPkgHit(bp, change.Symbol, 2.0, 2, fmt.Sprintf("struct literal %s with added field %s", ownerSym, change.Name))
						markReachableTests(fn)
					}
					continue
				}
				if directField || positional {
					recordPkgHit(bp, change.Symbol, 8.0, 3, fmt.Sprintf("references %s field %s", change.Action, change.Symbol))
					markReachableTests(fn)
				}
			}
		default:
			for _, fn := range analysis.Functions {
				bp := baseImportPath(fn.Package)
				matched := slices.Contains(fn.Calls, change.Symbol) || slices.Contains(fn.Types, change.Symbol)
				if !matched {
					continue
				}
				if change.Breaking {
					recordPkgHit(bp, change.Symbol, 9.0, 3, fmt.Sprintf("uses %s %s %s", change.Action, change.Kind, change.Symbol))
				} else {
					reason := fmt.Sprintf("calls changed %s %s", change.Kind, change.Symbol)
					if change.Via != "" {
						reason = fmt.Sprintf("calls %s (via %s)", change.Symbol, change.Via)
					}
					recordPkgHit(bp, change.Symbol, 4.0, 2, reason)
				}
				markReachableTests(fn)
			}
		}
	}

	// Package-import fallback: if a package imports a changed producer package without
	// any resolved symbol match, preserve a low-risk signal so callers still see the link.
	changedPkgSet := map[string]bool{}
	for _, cp := range diff.ChangedPackages {
		changedPkgSet[cp] = true
	}
	for pkg, imps := range pkgImports {
		if len(pkgMatchedChanges[pkg]) > 0 {
			continue
		}
		for imp := range imps {
			if changedPkgSet[imp] {
				recordPkgHit(pkg, "pkg:"+imp, 1.0, 1, "imports changed package "+imp)
			}
		}
	}

	// Propagate direct package matches to selected downstream packages that transitively import them
	// (with damped weight so direct users rank above transitive users).
	directPkgs := make([]string, 0, len(pkgScore))
	for pkg := range pkgScore {
		directPkgs = append(directPkgs, pkg)
	}
	sort.Strings(directPkgs)
	for _, srcPkg := range directPkgs {
		srcScore := pkgScore[srcPkg]
		visited := map[string]bool{srcPkg: true}
		type item struct {
			pkg   string
			depth int
		}
		queue := []item{{srcPkg, 0}}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, importer := range sortedMapKeys(pkgReverseImporters[cur.pkg]) {
				if visited[importer] || (len(activePkgs) > 0 && !activePkgs[importer]) {
					continue
				}
				visited[importer] = true
				damped := srcScore / float64(cur.depth+2)
				if damped > pkgScore[importer] {
					pkgScore[importer] = damped
				}
				if selectedPkgs[importer] {
					for _, t := range testFuncsByPkg[importer] {
						linkedTestsSet[t] = true
					}
				}
				queue = append(queue, item{importer, cur.depth + 1})
			}
		}
	}

	out.LinkedTests = len(linkedTestsSet)

	// Rank matched packages deterministically.
	var matchedPkgs []string
	for pkg := range pkgScore {
		matchedPkgs = append(matchedPkgs, pkg)
	}
	sort.Slice(matchedPkgs, func(i, j int) bool {
		if pkgScore[matchedPkgs[i]] != pkgScore[matchedPkgs[j]] {
			return pkgScore[matchedPkgs[i]] > pkgScore[matchedPkgs[j]]
		}
		return matchedPkgs[i] < matchedPkgs[j]
	})

	var prioritizedSelected []string
	for _, pkg := range matchedPkgs {
		if selectedPkgs[pkg] {
			prioritizedSelected = append(prioritizedSelected, pkg)
		}
	}

	// Compute single-consumer score (also refined across consumers by prioritizeGoConsumers).
	rawScore := 0.0
	for _, w := range out.SymbolWeights {
		rawScore += w
	}
	if rawScore > 0 {
		testBonus := 1.0 + 0.10*math.Log2(1.0+float64(out.LinkedTests))
		rawScore = math.Round(rawScore*testBonus*goDepCostWeight(out.Requires)*100) / 100
	}

	switch highestLevel {
	case 3:
		risk.Level = "high"
	case 2:
		risk.Level = "medium"
	case 1:
		risk.Level = "low"
	default:
		risk.Level = "none"
	}
	risk.Score = rawScore
	risk.MatchedChanges = sortedMapKeys(matchedChangeSet)
	risk.MatchedPackages = matchedPkgs
	risk.PrioritizedPackages = prioritizedSelected
	risk.Reasons = sortedMapKeys(reasonsSet)
	return out
}

func selectedGoPackageClosure(selected map[string]bool, pkgImports map[string]map[string]bool, module string) map[string]bool {
	if len(selected) == 0 {
		return nil
	}
	closure := map[string]bool{}
	queue := sortedMapKeys(selected)
	for _, pkg := range queue {
		closure[pkg] = true
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, imp := range sortedMapKeys(pkgImports[cur]) {
			if imp != module && !strings.HasPrefix(imp, module+"/") {
				continue
			}
			if !closure[imp] {
				closure[imp] = true
				queue = append(queue, imp)
			}
		}
	}
	return closure
}

func hasPrefixEntry(list []string, prefix string) bool {
	for _, item := range list {
		if strings.HasPrefix(item, prefix) {
			return true
		}
	}
	return false
}

func goDepCostWeight(requires int) float64 {
	excess := max(0, requires-50)
	return 1.0 / (1.0 + float64(excess)/100.0)
}

func goTestJaccard(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	setA := make(map[string]bool, len(a))
	for _, s := range a {
		setA[s] = true
	}
	inter := 0
	union := len(setA)
	seenB := make(map[string]bool, len(b))
	for _, s := range b {
		if seenB[s] {
			continue
		}
		seenB[s] = true
		if setA[s] {
			inter++
		} else {
			union++
		}
	}
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func isCanonicalGoModuleOwner(repo, module string) bool {
	if repo == "" || module == "" {
		return false
	}
	r := strings.ToLower(repo)
	m := strings.ToLower(module)
	return m == "github.com/"+r || strings.HasPrefix(m, "github.com/"+r+"/")
}

// prioritizeGoConsumers orders enrolled Go consumers so high-risk unique consumers run first
// using canonical module-path / uncapped static Test* Jaccard deduplication and harmonic
// diminishing-returns scoring. All consumers — including unmatched indirect consumers and
// demoted duplicates — are retained in the returned order so behavioral coverage is preserved.
func prioritizeGoConsumers(candidates []goConsumerCandidate) []goConsumerCandidate {
	if len(candidates) <= 1 {
		out := append([]goConsumerCandidate(nil), candidates...)
		if len(out) == 1 && out[0].Match != nil && out[0].Match.Risk != nil {
			out[0].Match.Risk.PriorityRank = 1
		}
		return out
	}

	// Step 1: Identify duplicate modules and clone test suites (Jaccard > 0.70 when >= 5 tests).
	// Prefer canonical module owner, then higher risk score, then more tests, then deterministic repo/lockfile.
	dedupOrder := append([]goConsumerCandidate(nil), candidates...)
	sort.Slice(dedupOrder, func(i, j int) bool {
		a, b := dedupOrder[i], dedupOrder[j]
		aMod, bMod := "", ""
		aScore, bScore := 0.0, 0.0
		aTests, bTests := 0, 0
		if a.Match != nil {
			aTests = len(a.Match.TestNames)
			if a.Match.Risk != nil {
				aMod = a.Match.Risk.CanonicalModule
				aScore = a.Match.Risk.Score
			}
		}
		if b.Match != nil {
			bTests = len(b.Match.TestNames)
			if b.Match.Risk != nil {
				bMod = b.Match.Risk.CanonicalModule
				bScore = b.Match.Risk.Score
			}
		}
		aOwner := isCanonicalGoModuleOwner(a.Repository, aMod)
		bOwner := isCanonicalGoModuleOwner(b.Repository, bMod)
		if aOwner != bOwner {
			return aOwner
		}
		if aScore != bScore {
			return aScore > bScore
		}
		if aTests != bTests {
			return aTests > bTests
		}
		if !strings.EqualFold(a.Repository, b.Repository) {
			return strings.ToLower(a.Repository) < strings.ToLower(b.Repository)
		}
		return a.Lockfile < b.Lockfile
	})

	type keptTests struct {
		repo  string
		tests []string
	}
	seenModules := map[string]string{}
	var seenSuites []keptTests
	var unique, demoted []goConsumerCandidate

	for _, c := range dedupOrder {
		var mod string
		var tests []string
		if c.Match != nil {
			tests = c.Match.TestNames
			if c.Match.Risk != nil {
				mod = strings.ToLower(strings.TrimSpace(c.Match.Risk.CanonicalModule))
			}
		}
		dedupReason := ""
		if mod != "" {
			if primary, exists := seenModules[mod]; exists {
				dedupReason = "duplicate_module:" + primary
			}
		}
		if dedupReason == "" && len(tests) >= goCloneMinTests {
			for _, prev := range seenSuites {
				if len(prev.tests) < goCloneMinTests {
					continue
				}
				if sim := goTestJaccard(tests, prev.tests); sim > goCloneJaccardThreshold {
					dedupReason = fmt.Sprintf("clone_jaccard:%s:%.3f", prev.repo, sim)
					break
				}
			}
		}
		if dedupReason != "" {
			if c.Match != nil && c.Match.Risk != nil {
				c.Match.Risk.DedupReason = dedupReason
			}
			demoted = append(demoted, c)
			continue
		}
		if mod != "" {
			seenModules[mod] = c.Repository
		}
		seenSuites = append(seenSuites, keptTests{repo: c.Repository, tests: tests})
		unique = append(unique, c)
	}

	// Step 2: Greedy diminishing-returns ranking across unique consumers with static matches.
	var matchedUnique, unmatchedUnique []goConsumerCandidate
	for _, c := range unique {
		if c.Match != nil && len(c.Match.SymbolWeights) > 0 {
			matchedUnique = append(matchedUnique, c)
		} else {
			unmatchedUnique = append(unmatchedUnique, c)
		}
	}

	docFreq := map[string]int{}
	for _, c := range matchedUnique {
		for sym := range c.Match.SymbolWeights {
			docFreq[sym]++
		}
	}
	nDocs := max(1, len(matchedUnique))
	seenSyms := map[string]int{}

	remaining := append([]goConsumerCandidate(nil), matchedUnique...)
	ordered := make([]goConsumerCandidate, 0, len(candidates))

	for len(remaining) > 0 {
		bestIdx := 0
		bestScore := -1.0
		for i, c := range remaining {
			gain := 0.0
			for sym, baseW := range c.Match.SymbolWeights {
				idf := 1.0 + math.Log2(1.0+float64(nDocs)/float64(1+docFreq[sym]))
				gain += baseW * idf / math.Pow(1.0+float64(seenSyms[sym]), goDiminishingAlpha)
			}
			testBonus := 1.0 + 0.10*math.Log2(1.0+float64(c.Match.LinkedTests))
			score := math.Round(gain*testBonus*goDepCostWeight(c.Match.Requires)*100) / 100
			if i == 0 || score > bestScore || (score == bestScore && c.Index < remaining[bestIdx].Index) {
				bestIdx = i
				bestScore = score
			}
		}
		chosen := remaining[bestIdx]
		remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
		for sym := range chosen.Match.SymbolWeights {
			seenSyms[sym]++
		}
		if chosen.Match != nil && chosen.Match.Risk != nil {
			chosen.Match.Risk.Score = bestScore
		}
		ordered = append(ordered, chosen)
	}

	// Step 3: Preserve behavioral coverage — append unmatched unique consumers (in original order),
	// followed by demoted duplicate/clone consumers (highest score first, then original order).
	sort.Slice(unmatchedUnique, func(i, j int) bool {
		return unmatchedUnique[i].Index < unmatchedUnique[j].Index
	})
	ordered = append(ordered, unmatchedUnique...)

	sort.Slice(demoted, func(i, j int) bool {
		aScore, bScore := 0.0, 0.0
		if demoted[i].Match != nil && demoted[i].Match.Risk != nil {
			aScore = demoted[i].Match.Risk.Score
		}
		if demoted[j].Match != nil && demoted[j].Match.Risk != nil {
			bScore = demoted[j].Match.Risk.Score
		}
		if aScore != bScore {
			return aScore > bScore
		}
		return demoted[i].Index < demoted[j].Index
	})
	ordered = append(ordered, demoted...)

	for i := range ordered {
		if ordered[i].Match != nil && ordered[i].Match.Risk != nil {
			ordered[i].Match.Risk.PriorityRank = i + 1
		}
	}
	return ordered
}

// compactStaticRisk returns a bounded copy of r suitable for size-limited CI result reports.
func compactStaticRisk(r *goStaticRisk) *goStaticRisk {
	if r == nil {
		return nil
	}
	trim := func(items []string, limit int) []string {
		if len(items) == 0 {
			return nil
		}
		if len(items) > limit {
			items = items[:limit]
		}
		out := make([]string, len(items))
		for i, s := range items {
			if len(s) > 200 {
				s = s[:200]
			}
			out[i] = s
		}
		return out
	}
	dedup := r.DedupReason
	if len(dedup) > 200 {
		dedup = dedup[:200]
	}
	mod := r.CanonicalModule
	if len(mod) > 200 {
		mod = mod[:200]
	}
	return &goStaticRisk{
		Level:               r.Level,
		Score:               r.Score,
		PriorityRank:        r.PriorityRank,
		MatchedChanges:      trim(r.MatchedChanges, 10),
		MatchedPackages:     trim(r.MatchedPackages, 10),
		PrioritizedPackages: trim(r.PrioritizedPackages, 10),
		Reasons:             trim(r.Reasons, 5),
		DedupReason:         dedup,
		CanonicalModule:     mod,
	}
}
