package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type hostedEcosystemRun struct {
	Suite, Repo, Mode, Runtime, Downstream, Branch, Agent string
	Snapshot, Candidate, Base                             string
	CandidateSHA                                          string `json:"candidate_sha"`
	BaseSHA                                               string `json:"base_sha"`
	RolldownRef                                           string `json:"rolldown_ref"`
	TimeoutMinutes                                        int    `json:"timeout_minutes"`
	Browsers                                              []string
	Config                                                struct {
		ecosystemSuiteConfig
		Adapter       string
		BuildsDir     string `json:"builds_dir"`
		Defaults      ecosystemDefaults
		Build, Test   []string
		BeforeInstall []string `json:"before_install"`
		BeforeBuild   []string `json:"before_build"`
		BeforeTest    []string `json:"before_test"`
	}
}

type hostedEcosystemResult struct {
	Suite      string          `json:"suite"`
	Verdict    string          `json:"verdict"`
	Repository string          `json:"repository"`
	Revision   string          `json:"revision"`
	Attempts   []hostedAttempt `json:"attempts"`
}

type hostedAttempt struct {
	Side      string   `json:"side"`
	Status    string   `json:"status"`
	Producer  string   `json:"producer"`
	Digest    string   `json:"digest"`
	Revisions string   `json:"revisions"`
	Packages  []string `json:"packages"`
	Phase     string   `json:"phase,omitempty"`
	Signature string   `json:"signature,omitempty"`
	Detail    string   `json:"detail,omitempty"`
}

// GitHub archives have a single top-level directory. Only materialize regular
// files under the selected prefix. Never follow links into the runner host.
func unpackHostedSource(archive, dir, prefix string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	r := tar.NewReader(gz)
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		_, rel, ok := strings.Cut(h.Name, "/")
		if !ok || !strings.HasPrefix(rel, prefix) || h.Typeflag == tar.TypeDir {
			continue
		}
		rel = strings.TrimPrefix(rel, prefix)
		if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
			return errors.New("invalid archive path")
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		dest := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644|h.FileInfo().Mode().Perm()&0111)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, r)
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
}

func (h hostedEcosystemRun) execute(ctx context.Context, client *http.Client, work string, pkg packageFields) (evidence, error) {
	start := time.Now()
	if !ecosystemSuiteRe.MatchString(h.Suite) || !validRepo(h.Repo) || (h.Mode != "single" && h.Mode != "differential") ||
		len(h.CandidateSHA) != 40 || !isHex(h.CandidateSHA) || (h.Mode == "differential" && (len(h.BaseSHA) != 40 || !isHex(h.BaseSHA) || h.BaseSHA == h.CandidateSHA)) {
		return evidence{}, fail("invalid_inputs", errors.New("invalid hosted suite selection"))
	}
	fetch := func(name, url, prefix string) error {
		archive := filepath.Join(work, name+".tar.gz")
		if err := downloadArchive(ctx, client, url, archive); err != nil {
			return err
		}
		return unpackHostedSource(archive, filepath.Join(work, name), prefix)
	}
	staged := filepath.Join(work, "snapshot")
	cfg := &ecosystemConfig{Version: 1, Name: "hosted", Adapter: h.Config.Adapter, SuitesDir: "tests", BuildsDir: h.Config.BuildsDir, Defaults: h.Config.Defaults,
		Producer: ecosystemProducerConfig{Repo: h.Repo, Ecosystem: pkg.Ecosystem}}
	if cfg.BuildsDir == "" {
		cfg.BuildsDir = "builds"
	}
	suite := h.Config.ecosystemSuiteConfig
	suite.Runtime, suite.TimeoutMinutes, suite.Browsers = h.Runtime, h.TimeoutMinutes, h.Browsers
	cfg.Suites = map[string]ecosystemSuiteConfig{h.Suite: suite}
	if cfg.Adapter != "" {
		if err := cfg.validate(); err != nil {
			return evidence{}, err
		}
		if err := fetch("snapshot", h.Snapshot, ".commitkin/ecosystem/"); err != nil {
			return evidence{}, err
		}
		// Load declarative producer config from the snapshot's ecosystem.yml when present.
		if snapBytes, err := os.ReadFile(filepath.Join(staged, ecosystemConfigFile)); err == nil {
			if snapCfg, _, err := parseEcosystemConfig(snapBytes); err == nil {
				cfg.Producer = mergeProducerConfig(snapCfg.Producer, cfg.Producer)
			}
		}
	} else {
		if pkg.Ecosystem != "npm" || !validRepo(h.Downstream) || !filepath.IsLocal(pkg.Manifest) || !ecosystemRuntimeRe.MatchString(h.Runtime) {
			return evidence{}, fail("invalid_inputs", errors.New("command suites require an npm producer and a downstream repository"))
		}
		injectDev := true
		cfg.Producer = ecosystemProducerConfig{
			Repo:                  h.Repo,
			Ecosystem:             "npm",
			PrimaryPackages:       []string{pkg.Package},
			Manifest:              pkg.Manifest,
			InstallCommand:        "npm install --no-audit --no-fund",
			BuildCommands:         []string{"npm run build --if-present"},
			PackForYarn:           true,
			InjectDevDependencies: &injectDev,
		}
		suite.Module = "tests/" + h.Suite + ".ts"
		cfg.Suites[h.Suite] = suite
		if err := os.MkdirAll(filepath.Join(staged, "tests"), 0755); err != nil {
			return evidence{}, err
		}
		tests := h.Config.Test
		if len(tests) == 0 {
			tests = []string{"test"}
		}
		options, err := json.Marshal(map[string]any{"repo": h.Downstream, "branch": h.Branch, "agent": h.Agent, "test": tests, "build": h.Config.Build,
			"beforeInstall": h.Config.BeforeInstall, "beforeBuild": h.Config.BeforeBuild, "beforeTest": h.Config.BeforeTest})
		if err != nil {
			return evidence{}, err
		}
		module := fmt.Sprintf("import {runInRepo} from '../utils.ts'\nexport async function test(options){await runInRepo({...options,...%s})}\n", options)
		if err := os.WriteFile(filepath.Join(staged, suite.Module), []byte(module), 0644); err != nil {
			return evidence{}, err
		}
	}
	if err := cfg.verifyModuleFilesExist(staged); err != nil {
		return evidence{}, err
	}
	if err := fetch("candidate", h.Candidate, ""); err != nil {
		return evidence{}, err
	}
	candidate := producerTarget{Repo: h.Repo, LocalDir: filepath.Join(work, "candidate"), Commit: h.CandidateSHA}
	var base producerTarget
	if h.Mode == "differential" {
		if err := fetch("base", h.Base, ""); err != nil {
			return evidence{}, err
		}
		base = producerTarget{Repo: h.Repo, LocalDir: filepath.Join(work, "base"), Commit: h.BaseSHA}
	}
	opts := ecosystemRunOptions{Mode: h.Mode, Runtime: "docker", RolldownRef: h.RolldownRef, ConfirmRetry: true, CacheDir: filepath.Join(work, "cache")}
	engine, _, err := newEcosystemEngine(cfg, filepath.Join(staged, ecosystemConfigFile), "", opts, client)
	if err != nil {
		return evidence{}, err
	}
	rs, err := cfg.resolveSuite(h.Suite)
	if err != nil {
		return evidence{}, err
	}
	sr := engine.runSuite(ctx, rs, base, candidate, h.Mode)
	result := compactHostedResult(sr)
	return evidence{Seconds: int(time.Since(start).Seconds()), EcosystemResult: &result, Detail: tailString(sr.Error, 512)}, nil
}

func compactHostedResult(sr ecosystemSuiteResult) hostedEcosystemResult {
	result := hostedEcosystemResult{Suite: sr.Suite, Verdict: sr.Verdict, Repository: sr.Repo, Revision: sr.Revision}
	for _, a := range sr.Attempts {
		att := hostedAttempt{Side: a.Side, Status: a.Status, Producer: a.ProducerSHA, Digest: a.ProducerDigest, Phase: a.FailedPhase, Signature: failureSignature(a), Detail: tailString(a.Error, 512)}
		if verifiedAttempt(a) && primaryRevision(a) == sr.Revision {
			revisions, _ := json.Marshal(a.ResolvedRevisions)
			att.Revisions = sha256Hex(revisions)
			for name, proof := range a.Verification.Packages {
				if proof.Verified && len(proof.ResolvedCopies) > 0 {
					att.Packages = append(att.Packages, name)
				}
			}
		}
		result.Attempts = append(result.Attempts, att)
	}
	return result
}
