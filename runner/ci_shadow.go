package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"
)

const (
	defaultShadowActionRef = "commitkin/commitkin/actions/override@master"
	shadowWorkflowUsage    = `Usage:
  commitkin shadow-workflow --ecosystem <npm|python|go|rust|ruby> --package <name> [flags]

Read a downstream repository's GitHub Actions CI workflow and deterministically
generate a safe Commitkin shadow workflow YAML with base vs. candidate override jobs.`
)

type shadowWorkflowOptions struct {
	WorkflowPath string
	RepoDir      string
	Ecosystem    string
	Package      string
	Workdir      string
	ActionRef    string
	JobFilter    string
	OutputPath   string
}

type shadowStrippedItem struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type shadowJobReport struct {
	SourceJob     string               `json:"source_job"`
	BaseJob       string               `json:"base_job"`
	CandidateJob  string               `json:"candidate_job"`
	InjectBefore  string               `json:"inject_before"`
	Workdir       string               `json:"workdir,omitempty"`
	StrippedSteps []shadowStrippedItem `json:"stripped_steps,omitempty"`
}

type shadowWorkflowResult struct {
	Version        int                  `json:"version"`
	SourceWorkflow string               `json:"source_workflow"`
	Ecosystem      string               `json:"ecosystem"`
	Package        string               `json:"package"`
	ActionRef      string               `json:"action_ref"`
	KeptJobs       []shadowJobReport    `json:"kept_jobs"`
	StrippedJobs   []shadowStrippedItem `json:"stripped_jobs,omitempty"`
	Warnings       []string             `json:"warnings,omitempty"`
	YAML           string               `json:"yaml"`
	Error          string               `json:"error,omitempty"`
}

func runShadowWorkflow(args []string) int {
	fs := flag.NewFlagSet("shadow-workflow", flag.ContinueOnError)
	var opts shadowWorkflowOptions
	asJSON := fs.Bool("json", false, "output structured JSON metadata and generated YAML")
	human := fs.Bool("human", false, "print a summary when writing to --output")
	fs.StringVar(&opts.WorkflowPath, "workflow", "", "path to a specific .github/workflows/*.yml file")
	fs.StringVar(&opts.RepoDir, "repo-dir", ".", "downstream repository root to scan for .github/workflows/*.yml when --workflow is omitted")
	fs.StringVar(&opts.Ecosystem, "ecosystem", "", "target ecosystem (npm, python, go, rust, ruby)")
	fs.StringVar(&opts.Package, "package", "", "upstream package, module, crate, or gem name")
	fs.StringVar(&opts.Workdir, "workdir", "", "consumer working directory passed to actions/override (inherits step working-directory when omitted)")
	fs.StringVar(&opts.ActionRef, "action-ref", defaultShadowActionRef, "GitHub Action reference for Commitkin override")
	fs.StringVar(&opts.JobFilter, "job", "", "optional single job ID to shadow from the source workflow")
	fs.StringVar(&opts.OutputPath, "output", "", "write generated shadow workflow YAML to this file instead of stdout")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), shadowWorkflowUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, shadowWorkflowUsage)
		return 2
	}

	res, err := generateShadowWorkflow(opts)
	if err != nil {
		res.Error = err.Error()
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(res)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		return 2
	}

	if opts.OutputPath != "" {
		if err := os.MkdirAll(filepath.Dir(opts.OutputPath), 0755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := os.WriteFile(opts.OutputPath, []byte(res.YAML), 0644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}

	if *asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(res); err != nil {
			return 2
		}
		return 0
	}
	if opts.OutputPath != "" {
		if *human {
			fmt.Printf("Generated shadow workflow %s from %s (%d test job(s) shadowed, %d job(s) stripped)\n",
				opts.OutputPath, res.SourceWorkflow, len(res.KeptJobs), len(res.StrippedJobs))
			for _, j := range res.KeptJobs {
				fmt.Printf("  kept:     %s -> %s, %s (override before %q)\n", j.SourceJob, j.BaseJob, j.CandidateJob, j.InjectBefore)
			}
			for _, s := range res.StrippedJobs {
				fmt.Printf("  stripped: %s (%s)\n", s.Name, s.Reason)
			}
		}
		return 0
	}
	fmt.Print(res.YAML)
	return 0
}

func generateShadowWorkflow(opts shadowWorkflowOptions) (shadowWorkflowResult, error) {
	res := shadowWorkflowResult{Version: 1}
	eco, err := normalizeOverrideEcosystem(opts.Ecosystem)
	if err != nil {
		return res, err
	}
	res.Ecosystem = eco
	opts.Package = strings.TrimSpace(opts.Package)
	if err := validateOverridePackage(eco, opts.Package); err != nil {
		return res, err
	}
	res.Package = opts.Package

	actionRef := strings.TrimSpace(opts.ActionRef)
	if actionRef == "" {
		actionRef = defaultShadowActionRef
	}
	res.ActionRef = actionRef

	wfPath := strings.TrimSpace(opts.WorkflowPath)
	if wfPath == "" {
		repoDir := opts.RepoDir
		if strings.TrimSpace(repoDir) == "" {
			repoDir = "."
		}
		wfPath, err = selectPrimaryCIWorkflow(repoDir, eco)
		if err != nil {
			return res, err
		}
	}
	res.SourceWorkflow = wfPath

	data, err := os.ReadFile(wfPath)
	if err != nil {
		return res, fmt.Errorf("read workflow %s: %w", wfPath, err)
	}
	return generateShadowWorkflowFromBytes(data, wfPath, eco, opts.Package, opts.Workdir, actionRef, opts.JobFilter)
}

func selectPrimaryCIWorkflow(repoDir, ecosystem string) (string, error) {
	wfDir := filepath.Join(repoDir, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", wfDir, err)
	}
	type candidate struct {
		path  string
		name  string
		score int
	}
	var cands []candidate
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
			continue
		}
		if strings.Contains(lower, "commitkin") {
			continue
		}
		full := filepath.Join(wfDir, name)
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		score := scoreWorkflowFile(lower, data, ecosystem)
		if score > 0 {
			cands = append(cands, candidate{path: full, name: name, score: score})
		}
	}
	if len(cands) == 0 {
		return "", fmt.Errorf("no testable GitHub Actions workflows found in %s", wfDir)
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].name < cands[j].name
	})
	return cands[0].path, nil
}

func scoreWorkflowFile(lowerFilename string, data []byte, ecosystem string) int {
	base := strings.TrimSuffix(strings.TrimSuffix(lowerFilename, ".yml"), ".yaml")
	if isSideEffectIdentifier(base) {
		return 0
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return 0
	}
	root := documentMapping(&doc)
	if root == nil {
		return 0
	}
	jobsNode := mapLookup(root, "jobs")
	if jobsNode == nil || jobsNode.Kind != yaml.MappingNode {
		return 0
	}
	testJobs := 0
	for i := 0; i+1 < len(jobsNode.Content); i += 2 {
		jobID := jobsNode.Content[i].Value
		jobNode := jobsNode.Content[i+1]
		if reason := classifySideEffectJob(jobID, jobNode); reason != "" {
			continue
		}
		steps := mapLookup(jobNode, "steps")
		if steps == nil || steps.Kind != yaml.SequenceNode {
			continue
		}
		if findTestStepIndex(steps.Content, ecosystem) >= 0 {
			testJobs++
		}
	}
	if testJobs == 0 {
		return 0
	}
	score := testJobs * 10
	switch base {
	case "ci", "test", "tests":
		score += 50
	case "main", "check", "build", "verify", "pr":
		score += 20
	}
	return score
}

func generateShadowWorkflowFromBytes(data []byte, sourcePath, ecosystem, pkg, workdir, actionRef, jobFilter string) (shadowWorkflowResult, error) {
	res := shadowWorkflowResult{
		Version:        1,
		SourceWorkflow: sourcePath,
		Ecosystem:      ecosystem,
		Package:        pkg,
		ActionRef:      actionRef,
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return res, fmt.Errorf("parse workflow YAML: %w", err)
	}
	root := documentMapping(&doc)
	if root == nil {
		return res, errors.New("workflow YAML root must be a mapping")
	}
	jobsNode := mapLookup(root, "jobs")
	if jobsNode == nil || jobsNode.Kind != yaml.MappingNode || len(jobsNode.Content) == 0 {
		return res, errors.New("workflow YAML has no jobs")
	}

	sourceName := scalarValue(mapLookup(root, "name"))
	wfName := "Commitkin shadow compatibility"
	if sourceName != "" {
		wfName = fmt.Sprintf("Commitkin shadow (%s)", sourceName)
	}

	outRoot := &yaml.Node{Kind: yaml.MappingNode}
	mapSet(outRoot, "name", scalarNode(wfName))
	mapSet(outRoot, "on", buildShadowDispatchNode())
	mapSet(outRoot, "permissions", buildReadOnlyPermissionsNode())

	// Preserve safe top-level env (stripping secrets).
	if topEnv := mapLookup(root, "env"); topEnv != nil && topEnv.Kind == yaml.MappingNode {
		sanitized, strippedKeys := sanitizeEnvNode(topEnv)
		for _, k := range strippedKeys {
			res.Warnings = append(res.Warnings, fmt.Sprintf("stripped secret-referencing top-level env %q", k))
		}
		if len(sanitized.Content) > 0 {
			mapSet(outRoot, "env", sanitized)
		}
	}
	if topDefaults := mapLookup(root, "defaults"); topDefaults != nil {
		mapSet(outRoot, "defaults", cloneYAMLNode(topDefaults))
	}

	// First pass: decide which jobs are kept vs stripped.
	type plannedJob struct {
		id            string
		node          *yaml.Node
		steps         []*yaml.Node
		testStepIdx   int
		testStepLabel string
		workdir       string
		strippedSteps []shadowStrippedItem
	}
	var planned []plannedJob
	keptSet := map[string]bool{}
	topDefaultWorkdir := extractDefaultWorkdir(root)

	for i := 0; i+1 < len(jobsNode.Content); i += 2 {
		jobID := jobsNode.Content[i].Value
		jobNode := jobsNode.Content[i+1]

		if jobFilter != "" && jobID != jobFilter {
			res.StrippedJobs = append(res.StrippedJobs, shadowStrippedItem{Name: jobID, Reason: "excluded by --job filter"})
			continue
		}
		if jobNode.Kind != yaml.MappingNode {
			res.StrippedJobs = append(res.StrippedJobs, shadowStrippedItem{Name: jobID, Reason: "non-mapping job definition"})
			continue
		}
		if mapLookup(jobNode, "uses") != nil && mapLookup(jobNode, "steps") == nil {
			res.StrippedJobs = append(res.StrippedJobs, shadowStrippedItem{Name: jobID, Reason: "reusable workflow call has no inline steps"})
			continue
		}
		if reason := classifySideEffectJob(jobID, jobNode); reason != "" {
			res.StrippedJobs = append(res.StrippedJobs, shadowStrippedItem{Name: jobID, Reason: reason})
			continue
		}

		stepsNode := mapLookup(jobNode, "steps")
		if stepsNode == nil || stepsNode.Kind != yaml.SequenceNode || len(stepsNode.Content) == 0 {
			res.StrippedJobs = append(res.StrippedJobs, shadowStrippedItem{Name: jobID, Reason: "job has no steps"})
			continue
		}

		// Filter unsafe / secret-dependent / upload steps first.
		var keptSteps []*yaml.Node
		var strippedSteps []shadowStrippedItem
		for idx, st := range stepsNode.Content {
			if st.Kind != yaml.MappingNode {
				continue
			}
			label := stepLabel(st, idx)
			if reason := classifyUnsafeStep(st, ecosystem); reason != "" {
				strippedSteps = append(strippedSteps, shadowStrippedItem{Name: label, Reason: reason})
				continue
			}
			cleaned, stepWarnings := sanitizeStepNode(st)
			for _, w := range stepWarnings {
				res.Warnings = append(res.Warnings, fmt.Sprintf("job %s step %q: %s", jobID, label, w))
			}
			keptSteps = append(keptSteps, cleaned)
		}

		testIdx := findTestStepIndex(keptSteps, ecosystem)
		if testIdx < 0 {
			if jobFilter == "" {
				res.StrippedJobs = append(res.StrippedJobs, shadowStrippedItem{Name: jobID, Reason: "no test step detected"})
				continue
			}
			// Explicit --job filter: inject before the final run step if one exists.
			testIdx = findLastRunStepIndex(keptSteps)
			if testIdx < 0 {
				res.StrippedJobs = append(res.StrippedJobs, shadowStrippedItem{Name: jobID, Reason: "no run step available for override injection"})
				continue
			}
		}

		effectiveWorkdir := strings.TrimSpace(workdir)
		if effectiveWorkdir == "" {
			if stepWD := scalarValue(mapLookup(keptSteps[testIdx], "working-directory")); stepWD != "" {
				effectiveWorkdir = stepWD
			} else if goDir := extractGoDashCWorkdir(keptSteps[testIdx], ecosystem); goDir != "" {
				effectiveWorkdir = goDir
			} else if jobWD := extractDefaultWorkdir(jobNode); jobWD != "" {
				effectiveWorkdir = jobWD
			} else if topDefaultWorkdir != "" {
				effectiveWorkdir = topDefaultWorkdir
			}
		}

		keptSet[jobID] = true
		planned = append(planned, plannedJob{
			id:            jobID,
			node:          jobNode,
			steps:         keptSteps,
			testStepIdx:   testIdx,
			testStepLabel: stepLabel(keptSteps[testIdx], testIdx),
			workdir:       effectiveWorkdir,
			strippedSteps: strippedSteps,
		})
	}

	if len(planned) == 0 {
		return res, fmt.Errorf("no testable jobs remained in %s after stripping side-effect jobs", sourcePath)
	}

	outJobs := &yaml.Node{Kind: yaml.MappingNode}
	for _, p := range planned {
		baseID := p.id + "_base"
		candID := p.id + "_candidate"

		baseNode, baseWarn := buildSideJobNode(p.id, p.node, p.steps, p.testStepIdx, "base", "${{ inputs.upstream_base_ref }}", ecosystem, pkg, p.workdir, actionRef, keptSet)
		candNode, _ := buildSideJobNode(p.id, p.node, p.steps, p.testStepIdx, "candidate", "${{ inputs.upstream_head_ref }}", ecosystem, pkg, p.workdir, actionRef, keptSet)
		res.Warnings = append(res.Warnings, baseWarn...)

		mapSet(outJobs, baseID, baseNode)
		mapSet(outJobs, candID, candNode)

		res.KeptJobs = append(res.KeptJobs, shadowJobReport{
			SourceJob:     p.id,
			BaseJob:       baseID,
			CandidateJob:  candID,
			InjectBefore:  p.testStepLabel,
			Workdir:       p.workdir,
			StrippedSteps: p.strippedSteps,
		})
	}
	mapSet(outRoot, "jobs", outJobs)

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(outRoot); err != nil {
		return res, fmt.Errorf("encode shadow workflow YAML: %w", err)
	}
	if err := enc.Close(); err != nil {
		return res, err
	}
	res.YAML = buf.String()
	return res, nil
}

func buildSideJobNode(
	sourceJobID string,
	sourceJob *yaml.Node,
	keptSteps []*yaml.Node,
	testStepIdx int,
	side string,
	refExpr string,
	ecosystem string,
	pkg string,
	workdir string,
	actionRef string,
	keptSet map[string]bool,
) (*yaml.Node, []string) {
	var warnings []string
	out := &yaml.Node{Kind: yaml.MappingNode}

	displayName := scalarValue(mapLookup(sourceJob, "name"))
	if displayName == "" {
		displayName = sourceJobID
	}
	mapSet(out, "name", scalarNode(fmt.Sprintf("%s (%s)", displayName, side)))

	// Copy safe job-level properties in source order while sanitizing env/needs/if and stripping environment/permissions.
	for i := 0; i+1 < len(sourceJob.Content); i += 2 {
		key := sourceJob.Content[i].Value
		val := sourceJob.Content[i+1]
		switch key {
		case "name", "steps", "permissions", "environment":
			continue
		case "if":
			if cond := scalarValue(val); cond != "" {
				if isEventBlockingCondition(cond) || referencesSecrets(cond) {
					warnings = append(warnings, fmt.Sprintf("job %s: cleared job-level if condition %q for workflow_dispatch", sourceJobID, cond))
					continue
				}
				mapSet(out, "if", cloneYAMLNode(val))
			}
		case "needs":
			rewritten := rewriteJobNeeds(val, keptSet, side)
			if rewritten != nil {
				mapSet(out, "needs", rewritten)
			}
		case "concurrency":
			if containsSecretRef(val) {
				warnings = append(warnings, fmt.Sprintf("job %s: omitted concurrency referencing secrets", sourceJobID))
				continue
			}
			mapSet(out, "concurrency", namespaceConcurrencyNode(val, side))
		case "env":
			if val.Kind == yaml.MappingNode {
				sanitized, stripped := sanitizeEnvNode(val)
				for _, k := range stripped {
					warnings = append(warnings, fmt.Sprintf("job %s: stripped secret-referencing env %q", sourceJobID, k))
				}
				if len(sanitized.Content) > 0 {
					mapSet(out, "env", sanitized)
				}
			}
		case "services", "container":
			cleaned, stripped := stripSecretsFromNode(val)
			if stripped {
				warnings = append(warnings, fmt.Sprintf("job %s: stripped secret references inside %s", sourceJobID, key))
			}
			mapSet(out, key, cleaned)
		default:
			if containsSecretRef(val) {
				warnings = append(warnings, fmt.Sprintf("job %s: omitted %s referencing secrets", sourceJobID, key))
				continue
			}
			mapSet(out, key, cloneYAMLNode(val))
		}
	}

	// Build steps sequence with Commitkin override step injected directly before testStepIdx.
	stepsSeq := &yaml.Node{Kind: yaml.SequenceNode}
	for idx, st := range keptSteps {
		if idx == testStepIdx {
			stepsSeq.Content = append(stepsSeq.Content, buildOverrideStepNode(side, refExpr, ecosystem, pkg, workdir, actionRef))
		}
		stepsSeq.Content = append(stepsSeq.Content, cloneYAMLNode(st))
	}
	mapSet(out, "steps", stepsSeq)
	rewriteNeedsExpressions(out, keptSet, side)
	return out, warnings
}

func namespaceConcurrencyNode(val *yaml.Node, side string) *yaml.Node {
	if val.Kind == yaml.ScalarNode {
		return scalarNode(val.Value + "-" + side)
	}
	cloned := cloneYAMLNode(val)
	if cloned.Kind == yaml.MappingNode {
		if grp := mapLookup(cloned, "group"); grp != nil && grp.Kind == yaml.ScalarNode {
			grp.Value = grp.Value + "-" + side
		}
	}
	return cloned
}

func rewriteNeedsExpressions(node *yaml.Node, keptSet map[string]bool, side string) {
	if node == nil || len(keptSet) == 0 {
		return
	}
	if node.Kind == yaml.ScalarNode && strings.Contains(node.Value, "needs") {
		updated := node.Value
		for jobID := range keptSet {
			target := jobID + "_" + side
			reDot := regexp.MustCompile(`\bneeds\.` + regexp.QuoteMeta(jobID) + `\b`)
			updated = reDot.ReplaceAllString(updated, "needs."+target)
			reSingle := regexp.MustCompile(`\bneeds\['` + regexp.QuoteMeta(jobID) + `'\]`)
			updated = reSingle.ReplaceAllString(updated, "needs['"+target+"']")
			reDouble := regexp.MustCompile(`\bneeds\["` + regexp.QuoteMeta(jobID) + `"\]`)
			updated = reDouble.ReplaceAllString(updated, `needs["`+target+`"]`)
		}
		node.Value = updated
		return
	}
	for _, child := range node.Content {
		rewriteNeedsExpressions(child, keptSet, side)
	}
}

func buildOverrideStepNode(side, refExpr, ecosystem, pkg, workdir, actionRef string) *yaml.Node {
	step := &yaml.Node{Kind: yaml.MappingNode}
	mapSet(step, "name", scalarNode(fmt.Sprintf("Commitkin override %s (%s)", pkg, side)))
	mapSet(step, "uses", scalarNode(actionRef))
	withNode := &yaml.Node{Kind: yaml.MappingNode}
	mapSet(withNode, "ecosystem", scalarNode(ecosystem))
	mapSet(withNode, "package", scalarNode(pkg))
	mapSet(withNode, "repo", scalarNode("${{ inputs.upstream_repo }}"))
	mapSet(withNode, "ref", scalarNode(refExpr))
	if workdir != "" && workdir != "." {
		mapSet(withNode, "workdir", scalarNode(workdir))
	}
	mapSet(withNode, "verify-load", scalarNode("true"))
	mapSet(step, "with", withNode)
	return step
}

func buildShadowDispatchNode() *yaml.Node {
	inputs := &yaml.Node{Kind: yaml.MappingNode}
	addInput := func(name, desc string) {
		m := &yaml.Node{Kind: yaml.MappingNode}
		mapSet(m, "description", scalarNode(desc))
		mapSet(m, "required", boolNode(true))
		mapSet(m, "type", scalarNode("string"))
		mapSet(inputs, name, m)
	}
	addInput("upstream_repo", "Upstream GitHub repository (owner/repo)")
	addInput("upstream_base_ref", "Upstream base Git ref or commit SHA")
	addInput("upstream_head_ref", "Upstream candidate Git ref or commit SHA")

	wd := &yaml.Node{Kind: yaml.MappingNode}
	mapSet(wd, "inputs", inputs)

	onNode := &yaml.Node{Kind: yaml.MappingNode}
	mapSet(onNode, "workflow_dispatch", wd)
	return onNode
}

func buildReadOnlyPermissionsNode() *yaml.Node {
	p := &yaml.Node{Kind: yaml.MappingNode}
	mapSet(p, "contents", scalarNode("read"))
	return p
}

// --- Classifiers ---

var sideEffectJobTokens = map[string]bool{
	"deploy": true, "deployment": true, "deployments": true,
	"release": true, "releases": true, "goreleaser": true,
	"publish": true, "publishing": true,
	"pages": true, "gh-pages": true, "gh_pages": true,
	"docker-push": true, "docker_push": true, "push-image": true, "push_image": true,
	"promote": true, "notarize": true, "sign": true, "signing": true,
	"notify": true, "slack": true, "discord": true, "announce": true,
	"label": true, "labeler": true, "stale": true, "cla": true, "dco": true,
	"codeql": true, "scorecard": true, "dependabot": true,
	"vercel": true, "netlify": true, "heroku": true, "fly": true,
	"terraform": true, "pulumi": true, "cd": true,
}

var sideEffectJobPhrases = []string{
	"docker-push", "docker_push", "docker push",
	"github-pages", "github pages", "gh-pages", "gh_pages",
	"deploy-pages", "deploy_pages", "deploy docs", "docs-deploy",
	"npm-publish", "pypi-publish", "crates-publish", "gem-release",
	"upload-release", "publish-package", "publish-docker",
}

func isSideEffectIdentifier(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return false
	}
	for _, phrase := range sideEffectJobPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	tokens := splitIdentifierTokens(lower)
	for _, tok := range tokens {
		if sideEffectJobTokens[tok] {
			return true
		}
	}
	return false
}

func splitIdentifierTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
}

var sideEffectActions = []string{
	"actions/deploy-pages",
	"actions/upload-pages-artifact",
	"peaceiris/actions-gh-pages",
	"jamesives/github-pages-deploy-action",
	"softprops/action-gh-release",
	"ncipollo/release-action",
	"goreleaser/goreleaser-action",
	"pypa/gh-action-pypi-publish",
	"js-devtools/npm-publish",
	"rubygems/release-gem",
	"amondnet/vercel-action",
	"superfly/flyctl-actions",
	"aws-actions/amazon-ecs-deploy-task-definition",
}

func classifySideEffectJob(jobID string, jobNode *yaml.Node) string {
	if isSideEffectIdentifier(jobID) {
		return fmt.Sprintf("side-effect job %q", jobID)
	}
	if name := scalarValue(mapLookup(jobNode, "name")); isSideEffectIdentifier(name) {
		return fmt.Sprintf("side-effect job name %q", name)
	}
	if envNode := mapLookup(jobNode, "environment"); envNode != nil {
		envName := scalarValue(envNode)
		if envName == "" && envNode.Kind == yaml.MappingNode {
			envName = scalarValue(mapLookup(envNode, "name"))
		}
		if envName != "" {
			return fmt.Sprintf("deployment environment %q", envName)
		}
	}
	if perms := mapLookup(jobNode, "permissions"); perms != nil && perms.Kind == yaml.MappingNode {
		for _, risky := range []string{"deployments", "pages", "packages"} {
			if strings.EqualFold(scalarValue(mapLookup(perms, risky)), "write") {
				return fmt.Sprintf("write permission %q indicates side-effect job", risky)
			}
		}
	}
	if steps := mapLookup(jobNode, "steps"); steps != nil && steps.Kind == yaml.SequenceNode {
		for _, st := range steps.Content {
			uses := strings.ToLower(scalarValue(mapLookup(st, "uses")))
			for _, prefix := range sideEffectActions {
				if strings.HasPrefix(uses, prefix) {
					return fmt.Sprintf("uses side-effect action %s", prefix)
				}
			}
			if strings.HasPrefix(uses, "docker/build-push-action") {
				withNode := mapLookup(st, "with")
				if withNode != nil && strings.EqualFold(scalarValue(mapLookup(withNode, "push")), "true") {
					return "pushes Docker image"
				}
			}
			runCmd := strings.ToLower(scalarValue(mapLookup(st, "run")))
			if containsSideEffectCommand(runCmd) {
				return "contains release/publish/deploy shell command"
			}
		}
	}
	return ""
}

var sideEffectCmdPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^\s*docker\s+push\b`),
	regexp.MustCompile(`(?m)^\s*npm\s+publish\b`),
	regexp.MustCompile(`(?m)^\s*yarn\s+publish\b`),
	regexp.MustCompile(`(?m)^\s*pnpm\s+publish\b`),
	regexp.MustCompile(`(?m)^\s*cargo\s+publish\b`),
	regexp.MustCompile(`(?m)^\s*gem\s+push\b`),
	regexp.MustCompile(`(?m)^\s*twine\s+upload\b`),
	regexp.MustCompile(`(?m)^\s*gh\s+release\s+(create|upload)\b`),
	regexp.MustCompile(`(?m)^\s*flyctl\s+deploy\b`),
	regexp.MustCompile(`(?m)^\s*vercel\s+--prod\b`),
	regexp.MustCompile(`(?m)^\s*terraform\s+apply\b`),
}

func containsSideEffectCommand(run string) bool {
	for _, re := range sideEffectCmdPatterns {
		if re.MatchString(run) {
			return true
		}
	}
	return false
}

var unsafeStepActionPrefixes = []string{
	"codecov/codecov-action",
	"coverallsapp/github-action",
	"actions/upload-artifact",
	"actions/upload-pages-artifact",
	"actions/deploy-pages",
	"github/codeql-action/upload-sarif",
	"softprops/action-gh-release",
	"docker/login-action",
	"docker/build-push-action",
	"aws-actions/configure-aws-credentials",
	"google-github-actions/auth",
	"azure/login",
	"marocchino/sticky-pull-request-comment",
	"peter-evans/create-or-update-comment",
	"dorny/test-reporter",
	"enricomi/publish-unit-test-result-action",
	"mikepenz/action-junit-report",
	"8398a7/action-slack",
	"rtcamp/action-slack-notify",
	"slackapi/slack-github-action",
}

func classifyUnsafeStep(step *yaml.Node, ecosystem string) string {
	uses := strings.ToLower(scalarValue(mapLookup(step, "uses")))
	for _, prefix := range unsafeStepActionPrefixes {
		if strings.HasPrefix(uses, prefix) {
			return fmt.Sprintf("upload/reporting/auth action %s", prefix)
		}
	}
	run := scalarValue(mapLookup(step, "run"))
	lowerRun := strings.ToLower(run)
	if containsSideEffectCommand(lowerRun) {
		return "side-effect release/publish command"
	}
	if strings.Contains(lowerRun, "codecov.io") || strings.Contains(lowerRun, "codecov upload") {
		return "coverage upload script"
	}

	// Checkout steps are preserved (with secret tokens stripped during sanitization).
	if strings.HasPrefix(uses, "actions/checkout") {
		return ""
	}
	// Strip non-test steps that depend on secrets in with/run/if/env.
	isTest := isTestStep(step, ecosystem)
	if !isTest && containsSecretRef(step) {
		return "depends on GitHub Actions secrets"
	}
	if strings.HasPrefix(uses, "actions/github-script") {
		return "github-script side-effect step"
	}
	return ""
}

func sanitizeStepNode(step *yaml.Node) (*yaml.Node, []string) {
	cleaned := cloneYAMLNode(step)
	var warnings []string

	uses := strings.ToLower(scalarValue(mapLookup(cleaned, "uses")))
	if strings.HasPrefix(uses, "actions/checkout") {
		if withNode := mapLookup(cleaned, "with"); withNode != nil && withNode.Kind == yaml.MappingNode {
			if tok := mapLookup(withNode, "token"); tok != nil && containsSecretRef(tok) {
				mapDelete(withNode, "token")
				warnings = append(warnings, "stripped custom secret token from actions/checkout")
			}
			if len(withNode.Content) == 0 {
				mapDelete(cleaned, "with")
			}
		}
	}

	if envNode := mapLookup(cleaned, "env"); envNode != nil && envNode.Kind == yaml.MappingNode {
		sanitized, stripped := sanitizeEnvNode(envNode)
		for _, k := range stripped {
			warnings = append(warnings, fmt.Sprintf("stripped secret-referencing env %q", k))
		}
		if len(sanitized.Content) > 0 {
			mapSet(cleaned, "env", sanitized)
		} else {
			mapDelete(cleaned, "env")
		}
	}
	if ifNode := mapLookup(cleaned, "if"); ifNode != nil {
		cond := scalarValue(ifNode)
		if isEventBlockingCondition(cond) || referencesSecrets(cond) {
			mapDelete(cleaned, "if")
			warnings = append(warnings, fmt.Sprintf("cleared step if condition %q", cond))
		}
	}
	return cleaned, warnings
}

var secretRefPattern = regexp.MustCompile(`\$\{\{[^}]*\bsecrets\.`)

func referencesSecrets(s string) bool {
	return secretRefPattern.MatchString(s)
}

func containsSecretRef(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	if n.Kind == yaml.ScalarNode {
		return referencesSecrets(n.Value)
	}
	for _, c := range n.Content {
		if containsSecretRef(c) {
			return true
		}
	}
	return false
}

func stripSecretsFromNode(n *yaml.Node) (*yaml.Node, bool) {
	c := cloneYAMLNode(n)
	stripped := stripSecretsInPlace(c)
	return c, stripped
}

func stripSecretsInPlace(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	stripped := false
	switch n.Kind {
	case yaml.MappingNode:
		var out []*yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if v.Kind == yaml.ScalarNode && referencesSecrets(v.Value) {
				stripped = true
				continue
			}
			if stripSecretsInPlace(v) {
				stripped = true
			}
			out = append(out, k, v)
		}
		n.Content = out
	case yaml.SequenceNode:
		for _, item := range n.Content {
			if stripSecretsInPlace(item) {
				stripped = true
			}
		}
	}
	return stripped
}

func sanitizeEnvNode(env *yaml.Node) (*yaml.Node, []string) {
	out := &yaml.Node{Kind: yaml.MappingNode}
	var stripped []string
	for i := 0; i+1 < len(env.Content); i += 2 {
		k := env.Content[i].Value
		v := env.Content[i+1]
		if containsSecretRef(v) {
			stripped = append(stripped, k)
			continue
		}
		out.Content = append(out.Content, cloneYAMLNode(env.Content[i]), cloneYAMLNode(v))
	}
	return out, stripped
}

func isEventBlockingCondition(cond string) bool {
	lower := strings.ToLower(cond)
	return strings.Contains(lower, "github.event_name") ||
		strings.Contains(lower, "github.ref") ||
		strings.Contains(lower, "github.event.pull_request")
}

func rewriteJobNeeds(needsNode *yaml.Node, keptSet map[string]bool, side string) *yaml.Node {
	var deps []string
	switch needsNode.Kind {
	case yaml.ScalarNode:
		if keptSet[needsNode.Value] {
			deps = append(deps, needsNode.Value+"_"+side)
		}
	case yaml.SequenceNode:
		for _, item := range needsNode.Content {
			if item.Kind == yaml.ScalarNode && keptSet[item.Value] {
				deps = append(deps, item.Value+"_"+side)
			}
		}
	}
	if len(deps) == 0 {
		return nil
	}
	if len(deps) == 1 {
		return scalarNode(deps[0])
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, d := range deps {
		seq.Content = append(seq.Content, scalarNode(d))
	}
	return seq
}

// --- Test Step Detection ---

var ecosystemTestPatterns = map[string][]*regexp.Regexp{
	"go": {
		regexp.MustCompile(`\bgo\s+(?:-C\s+\S+\s+)?test\b`),
		regexp.MustCompile(`\bgotestsum\b`),
		regexp.MustCompile(`\bginkgo\b`),
	},
	"rust": {
		regexp.MustCompile(`\bcargo\s+(?:nextest\s+run|test)\b`),
		regexp.MustCompile(`\bcargo-nextest\b`),
		regexp.MustCompile(`\bcross\s+test\b`),
	},
	"npm": {
		regexp.MustCompile(`\bnpm\s+(?:test|t|run\s+test(?:[:\w-]*))\b`),
		regexp.MustCompile(`\byarn\s+(?:test|run\s+test(?:[:\w-]*))\b`),
		regexp.MustCompile(`\bpnpm\s+(?:test|run\s+test(?:[:\w-]*))\b`),
		regexp.MustCompile(`\bbun\s+test\b`),
		regexp.MustCompile(`\b(?:npx\s+)?(?:vitest|jest|mocha|ava|tap)\b`),
		regexp.MustCompile(`\bnode\s+--test\b`),
	},
	"python": {
		regexp.MustCompile(`\bpytest\b`),
		regexp.MustCompile(`\bpython3?\s+-m\s+(?:pytest|unittest)\b`),
		regexp.MustCompile(`\buv\s+run\s+(?:.*\s)?(?:pytest|unittest)\b`),
		regexp.MustCompile(`\bpoetry\s+run\s+(?:pytest|unittest)\b`),
		regexp.MustCompile(`\bhatch\s+run\s+.*test\b`),
		regexp.MustCompile(`\b(?:tox|nox)\b`),
		regexp.MustCompile(`\bmanage\.py\s+test\b`),
	},
	"ruby": {
		regexp.MustCompile(`\b(?:bundle\s+exec\s+|bin/)?rspec\b`),
		regexp.MustCompile(`\b(?:bundle\s+exec\s+|bin/)?rails\s+(?:[\w:]+\s+)*test(?::\w+)?\b`),
		regexp.MustCompile(`\b(?:bundle\s+exec\s+)?rake\s+(?:test|spec)\b`),
		regexp.MustCompile(`\bruby\s+-I\s*test\b`),
		regexp.MustCompile(`\bminitest\b`),
	},
}

var genericTestPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bmake\s+test(?:[\w-]*)\b`),
	regexp.MustCompile(`\bjust\s+test(?:[\w-]*)\b`),
	regexp.MustCompile(`\btask\s+test(?:[\w-]*)\b`),
}

var setupOnlyCommandPattern = regexp.MustCompile(`(?m)^\s*(?:npm\s+(?:ci|install)|yarn\s+install|pnpm\s+install|bundle\s+install|pip3?\s+install|uv\s+(?:sync|pip\s+install)|go\s+mod\s+download|cargo\s+fetch|rails\s+db:prepare|bin/rails\s+db:prepare)\b`)

func findTestStepIndex(steps []*yaml.Node, ecosystem string) int {
	// First pass: exact ecosystem test command match.
	for i, st := range steps {
		if matchesEcosystemTestStep(st, ecosystem) {
			return i
		}
	}
	// Second pass: generic test command (make test, just test, or step named "Run tests"),
	// excluding steps that clearly belong to a different ecosystem in polyglot workflows.
	for i, st := range steps {
		if isGenericTestStep(st, ecosystem) {
			return i
		}
	}
	return -1
}

func isTestStep(step *yaml.Node, ecosystem string) bool {
	return matchesEcosystemTestStep(step, ecosystem) || isGenericTestStep(step, ecosystem)
}

func matchesEcosystemTestStep(step *yaml.Node, ecosystem string) bool {
	run := stripShellComments(scalarValue(mapLookup(step, "run")))
	if run == "" {
		return false
	}
	for _, re := range ecosystemTestPatterns[ecosystem] {
		if re.MatchString(run) {
			return true
		}
	}
	return false
}

func matchesOtherEcosystemTestStep(step *yaml.Node, ecosystem string) bool {
	for other := range ecosystemTestPatterns {
		if other == ecosystem {
			continue
		}
		if matchesEcosystemTestStep(step, other) {
			return true
		}
	}
	return false
}

func isGenericTestStep(step *yaml.Node, ecosystem string) bool {
	run := stripShellComments(scalarValue(mapLookup(step, "run")))
	if run == "" {
		return false
	}
	if matchesOtherEcosystemTestStep(step, ecosystem) {
		return false
	}
	for _, re := range genericTestPatterns {
		if re.MatchString(run) {
			return true
		}
	}
	name := strings.ToLower(scalarValue(mapLookup(step, "name")))
	if (strings.Contains(name, "test") || strings.Contains(name, "spec")) &&
		!strings.Contains(name, "install") && !strings.Contains(name, "setup") &&
		!strings.Contains(name, "prepare") && !strings.Contains(name, "upload") &&
		!setupOnlyCommandPattern.MatchString(run) {
		return true
	}
	return false
}

var goDashCPattern = regexp.MustCompile(`\bgo\s+-C\s+([A-Za-z0-9_./-]+)\s+test\b`)

func extractGoDashCWorkdir(step *yaml.Node, ecosystem string) string {
	if ecosystem != "go" {
		return ""
	}
	run := stripShellComments(scalarValue(mapLookup(step, "run")))
	if m := goDashCPattern.FindStringSubmatch(run); len(m) == 2 {
		return m[1]
	}
	return ""
}

func findLastRunStepIndex(steps []*yaml.Node) int {
	for i := len(steps) - 1; i >= 0; i-- {
		if scalarValue(mapLookup(steps[i], "run")) != "" {
			return i
		}
	}
	return -1
}

func stripShellComments(script string) string {
	var kept []string
	for _, line := range strings.Split(script, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func extractDefaultWorkdir(node *yaml.Node) string {
	defaults := mapLookup(node, "defaults")
	if defaults == nil || defaults.Kind != yaml.MappingNode {
		return ""
	}
	runDefaults := mapLookup(defaults, "run")
	if runDefaults == nil || runDefaults.Kind != yaml.MappingNode {
		return ""
	}
	return scalarValue(mapLookup(runDefaults, "working-directory"))
}

func stepLabel(step *yaml.Node, idx int) string {
	if name := scalarValue(mapLookup(step, "name")); name != "" {
		return name
	}
	if uses := scalarValue(mapLookup(step, "uses")); uses != "" {
		return uses
	}
	if run := scalarValue(mapLookup(step, "run")); run != "" {
		line, _, _ := strings.Cut(strings.TrimSpace(run), "\n")
		if len(line) > 60 {
			line = line[:57] + "..."
		}
		return line
	}
	return fmt.Sprintf("step-%d", idx+1)
}

// --- YAML AST Helpers ---

func documentMapping(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		if doc.Content[0].Kind == yaml.MappingNode {
			return doc.Content[0]
		}
		return nil
	}
	if doc.Kind == yaml.MappingNode {
		return doc
	}
	return nil
}

func mapLookup(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapSet(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, scalarNode(key), val)
}

func mapDelete(m *yaml.Node, key string) {
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func scalarValue(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

func scalarNode(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

func boolNode(v bool) *yaml.Node {
	val := "false"
	if v {
		val = "true"
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: val}
}

func cloneYAMLNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, c := range n.Content {
			cp.Content[i] = cloneYAMLNode(c)
		}
	}
	return &cp
}
