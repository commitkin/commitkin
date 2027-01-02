package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEcosystemWorkerIntegration(t *testing.T) {
	mode := os.Getenv("COMMITKIN_TEST_ECOSYSTEM_RUNTIME")
	if mode == "" {
		t.Skip("set COMMITKIN_TEST_ECOSYSTEM_RUNTIME to host or docker to provision Node dependencies")
	}
	staged := t.TempDir()
	work := t.TempDir()
	if err := os.Chmod(work, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(staged, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(staged, "custom"), 0755); err != nil {
		t.Fatal(err)
	}
	source := `
import {state, verifySubstitutions} from '../utils.ts'
import fs from 'node:fs'
import path from 'node:path'
import {execFileSync} from 'node:child_process'
import http from 'node:http'
if (state.env.SUITE_BRANCH !== "chosen" || state.buildsDir !== "companions") throw Error("wrong options")
const dir=state.workspace
const pkg=path.join(dir,"package")
fs.mkdirSync(pkg)
fs.writeFileSync(path.join(pkg,"package.json"),'{"name":"sample","version":"1.0.0"}')
fs.writeFileSync(path.join(pkg,"index.js"),'preview')
const archive=execFileSync("tar",["-czf","-","package"],{cwd:dir,env:{...process.env,COPYFILE_DISABLE:"1"}})
const server=http.createServer((req,res)=>res.end(archive))
await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve))
try {
 const url='http://127.0.0.1:'+server.address().port+'/preview.tgz'
 const installed=path.join(dir,"node_modules","sample")
 fs.cpSync(pkg,installed,{recursive:true})
 const proof={sample:{mode:'url',url,strictAllCopies:true}}
 const verify=(manager)=>verifySubstitutions(dir,proof,{sample:url},manager,{primaryPackages:["sample"],enforcePnpmLockfileOverrides:false})
 if(!await verify("npm")) throw Error("preview rejected: "+state.verification.errors)
 fs.writeFileSync(path.join(dir,"pnpm-lock.yaml"),"overrides:\n  sample: "+url)
 const nested=path.join(dir,"node_modules","other","node_modules","sample")
 fs.cpSync(pkg,nested,{recursive:true})
 fs.writeFileSync(path.join(nested,"index.js"),"registry")
 if(await verify("npm")) throw Error("mixed copies accepted")
 fs.rmSync(nested,{recursive:true})
 fs.writeFileSync(path.join(installed,"index.js"),"registry")
 for (const pm of ["npm","yarn","pnpm"]) if(await verify(pm)) throw Error("registry accepted: "+pm)
 fs.rmSync(installed,{recursive:true})
 if(await verify("pnpm")) throw Error("missing copy accepted")
} finally {server.close()}
export const skip="planned custom module"
`
	if err := os.WriteFile(filepath.Join(staged, "custom", "module.ts"), []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	r := newEcosystemRuntimeRunner(mode, t.TempDir(), true)
	res, err := r.run(t.Context(), ecosystemExecRequest{NodeMajor: "26", StagedDir: staged, WorkHostDir: work, Timeout: 4 * time.Minute, LogWriter: os.Stderr, Spec: ecosystemWorkerSpec{Action: "plan_suite", Adapter: "vite", Suite: "demo", Module: "custom/module.ts", BuildsDir: "companions", Env: map[string]string{"SUITE_BRANCH": "chosen"}}})
	if err != nil || res.SkipReason != "planned custom module" {
		t.Fatalf("worker: %+v %v", res, err)
	}
}

func TestEcosystemParallelCacheAndPermissions(t *testing.T) {
	dir := t.TempDir()
	r := newEcosystemRuntimeRunner("docker", dir, false)
	mounts, err := r.ensureSharedCacheDirs()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range mounts {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0002 == 0 {
			t.Fatalf("mount %q is not writable", path)
		}
	}
	prod := ecosystemProducerConfig{Repo: "example/lib", Ecosystem: "npm"}
	prodJSON, _ := json.Marshal(prod)
	extraJSON, _ := json.Marshal(map[string]string(nil))
	e := ecosystemEngine{cacheDir: dir, cfg: &ecosystemConfig{Adapter: "vite", Producer: prod}, producerCache: map[string]*ecosystemArtifactRecord{}, buildLocks: map[string]*sync.Mutex{}}
	target := producerTarget{Repo: "example/lib", Commit: strings.Repeat("b", 40)}
	for _, major := range []string{"24", "26"} {
		key := artifactCacheKey("producer-v3", "vite", prod.Repo, string(prodJSON), target.Repo, "git:"+target.Commit, "", "", major, "", string(extraJSON), "verify=false", "noreg=false")
		if _, err := writeCachedArtifact(dir, key, ecosystemArtifactRecord{Release: "1.0.0", Digest: major}, ""); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			major := fmt.Sprint(24 + 2*(i%2))
			rec, err := e.prepareProducerArtifact(t.Context(), target, prod, "", nil, major)
			if err != nil || rec.Digest != major {
				t.Errorf("wrong cache entry: %v %v", rec, err)
			}
		})
	}
	wg.Wait()
}

func TestEcosystemRemoteNames(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "feature/main"}, {"-c", "user.name=Example", "-c", "user.email=dev@example.org", "commit", "--allow-empty", "-m", "one"}, {"tag", "shared"}, {"-c", "user.name=Example", "-c", "user.email=dev@example.org", "commit", "--allow-empty", "-m", "two"}, {"branch", "shared"}} {
		if err := runGitSimple(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, ref := range []string{"main", "shared"} {
		if _, err := resolveRemoteGitSHA(ctx, dir, ref); err == nil {
			t.Fatal("unexpected resolution of", ref)
		}
	}
	branch, err := resolveRemoteGitSHA(ctx, dir, "refs/heads/shared")
	if err != nil {
		t.Fatal(err)
	}
	tag, err := resolveRemoteGitSHA(ctx, dir, "refs/tags/shared")
	if err != nil || tag == branch {
		t.Fatal(tag, branch, err)
	}
}

func TestHostedEcosystemDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_TEST_ECOSYSTEM_RUNTIME") != "docker" {
		t.Skip("requires Docker")
	}
	// This local repository supplies a real test and a fixed downstream revision.
	var source bytes.Buffer
	gz := gzip.NewWriter(&source)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"package.json": `{"name":"example-package","version":"1.0.0","main":"index.js","scripts":{"build":"sh fixture.sh"}}`,
		"index.js":     "module.exports=42\n",
		"fixture.sh": `set -e
git init -q -b main app
cd app
git add package.json test.js
git -c user.name=Example -c user.email=app@example.org commit -qm tests
git clone -q --bare . ../app.git
`,
		"app/package.json": `{"name":"example-app","scripts":{"test":"node test.js"},"dependencies":{"example-package":"1.0.0"}}`,
		"app/test.js":      `require('assert').strictEqual(require('example-package'),42)`,
	}
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "repo/" + name, Mode: 0644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(source.Bytes()))}, nil
	})}
	var run hostedEcosystemRun
	if err := json.Unmarshal([]byte(`{"suite":"app","mode":"single","repo":"example/producer","candidate_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","candidate":"https://codeload.github.com/example/producer/tar.gz/b","runtime":"26","timeout_minutes":2,"downstream":"example/app","agent":"npm","branch":"main","config":{"test":["npm test"],"env":{"GIT_CONFIG_COUNT":"2","GIT_CONFIG_KEY_1":"url.file:///artifacts/producer/app.git.insteadOf","GIT_CONFIG_VALUE_1":"https://github.com/example/app.git","npm_config_offline":"true"}}}`), &run); err != nil {
		t.Fatal(err)
	}
	result, err := run.execute(t.Context(), client, t.TempDir(), packageFields{Ecosystem: "npm", Manifest: "package.json", Package: "example-package"})
	if err != nil {
		t.Fatal(err)
	}
	if r := result.EcosystemResult; r == nil || r.Verdict != "passed" || len(r.Attempts) != 1 || len(r.Attempts[0].Packages) != 1 || r.Revision == "" {
		t.Fatalf("report: %+v %s", r, result.Detail)
	}
}

func TestEcosystemCheckpointIdentity(t *testing.T) {
	root := t.TempDir()
	staged := filepath.Join(root, "snapshot")
	if err := os.MkdirAll(filepath.Join(staged, "tests"), 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(staged, "tests", "app.ts")
	if err := os.WriteFile(path, []byte("// original"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := &ecosystemConfig{Name: "example", Adapter: "vite", Producer: ecosystemProducerConfig{Repo: "example/lib"}, SuitesDir: "tests", Suites: map[string]ecosystemSuiteConfig{"app": {}}}
	e := ecosystemEngine{cfg: cfg, configHash: "config", runDir: filepath.Join(root, "run"), stagedDir: staged, opts: ecosystemRunOptions{Mode: "single", Runtime: "docker", ResumeRunID: "run", Commit: strings.Repeat("a", 40)}}
	if err := os.Mkdir(e.runDir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.executeRun(t.Context()); err == nil {
		t.Fatal("missing checkpoint was ignored")
	}
	target, err := e.resolveProducerTarget(t.Context(), "candidate", cfg.Producer)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := e.runIdentity("single", producerTarget{}, target)
	if err != nil {
		t.Fatal(err)
	}
	report := ecosystemRunReport{RunID: "run", Identity: identity, Mode: "single", ConfigSHA256: "config", Adapter: cfg.Adapter, EcosystemName: cfg.Name, CandidateSHA: target.Commit,
		Suites: []ecosystemSuiteResult{{Suite: "app", Module: "tests/app.ts", Verdict: "passed", ArtifactVerified: true}}}
	if err := saveEcosystemRunReport(e.runDir, report); err != nil {
		t.Fatal(err)
	}
	resumed, err := e.executeRun(t.Context())
	if err != nil || resumed.Summary.Passed != 1 {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	e.opts.ResumeRunID = ""
	e.opts.FailedOnly = true
	e.opts.Commit = strings.Repeat("b", 40)
	if _, err := e.executeRun(t.Context()); err == nil {
		t.Fatal("reused another producer revision")
	}
	e.opts.Commit = target.Commit
	if err := os.WriteFile(path, []byte("// changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.executeRun(t.Context()); err == nil {
		t.Fatal("reused modified module")
	}
	if err := saveEcosystemRunReport(filepath.Join(root, "missing"), report); err == nil {
		t.Fatal("checkpoint write error ignored")
	}
}

func TestEcosystemBisectAndSkippedSummary(t *testing.T) {
	for verdict, want := range map[string]string{"passed": "good", "test_failure": "bad", "timeout": "skip", "infra_failure": "skip", "dependency_resolution_failure": "skip", "skipped": "skip", "build_failure": "skip"} {
		result := ecosystemSuiteResult{Verdict: verdict, ArtifactVerified: true, Revision: "frozen"}
		if got := bisectResult(result); got != want {
			t.Fatalf("%s: %s", verdict, got)
		}
		result.ArtifactVerified = false
		if got := bisectResult(result); got != "skip" {
			t.Fatalf("unverified %s: %s", verdict, got)
		}
	}
	report := ecosystemRunReport{Suites: []ecosystemSuiteResult{{Verdict: "skipped"}}}
	report.summarize()
	if report.Verdict != "skipped" || report.Summary.Passed != 0 {
		t.Fatal(report)
	}
}

func TestEcosystemProducerErrors(t *testing.T) {
	for _, tc := range []struct{ status, phase, want string }{
		{"timeout", "producer_build", "timeout"}, {"infra_failure", "checkout", "infra_failure"},
		{"infra_failure", "producer_install", "infra_failure"}, {"infra_failure", "producer_build", "build_failure"},
	} {
		failure := producerPreparationError{ecosystemWorkerResult{Status: tc.status, FailedPhase: tc.phase, Phases: []ecosystemPhaseResult{{Phase: tc.phase, ExitCode: 1}}}}
		if got := failure.verdict(); got != tc.want {
			t.Fatalf("%v: %s", tc, got)
		}
	}
}
