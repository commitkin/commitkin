package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDiscoverHelpSeparatesStaticGoAnalysis(t *testing.T) {
	code, _, help := cliOutput(t, "discover", "--help")
	if code != 0 || !strings.Contains(help, "go-discover") || !strings.Contains(help, "--local") {
		t.Fatalf("missing discovery guidance: %s", help)
	}
	for _, flag := range []string{"--module", "--consumer", "--recipes"} {
		if strings.Contains(help, flag) {
			t.Errorf("obsolete discover flag %s: %s", flag, help)
		}
	}
	code, _, help = cliOutput(t, "go-discover", "--help")
	if code != 0 || !strings.Contains(help, "go-discover --module") {
		t.Fatalf("missing Go discovery guidance: %s", help)
	}
}

func TestDiscoverRubyStaticDependencyParsing(t *testing.T) {
	gemfile := []byte(`
source "https://rubygems.org"
# gem "example-gem", "~> 9.9"
gem "example-gem-extra", "~> 1.0"
gem "example-gem", "~> 1.3", ">= 1.3.0"
group :development, :test do
  gem "dev-only-gem", "~> 2.0"
end
`)
	ev := parseGemfileDependency(gemfile, "example-gem")
	if !ev.Found || !ev.Direct || ev.Kind != "runtime" || ev.Requirement != "~> 1.3, >= 1.3.0" {
		t.Fatalf("unexpected Gemfile runtime parse: %+v", ev)
	}
	devEv := parseGemfileDependency(gemfile, "dev-only-gem")
	if !devEv.Found || !devEv.Direct || devEv.Kind != "development" || devEv.Requirement != "~> 2.0" {
		t.Fatalf("unexpected Gemfile dev parse: %+v", devEv)
	}
	if miss := parseGemfileDependency(gemfile, "example"); miss.Found {
		t.Fatalf("substring must not match: %+v", miss)
	}

	lock := []byte(`GEM
  remote: https://rubygems.org/
  specs:
    example-gem (1.3.4)
    transitive-gem (2.1.0-x86_64-linux)
      example-gem (~> 1.3)

PLATFORMS
  ruby

DEPENDENCIES
  example-gem (~> 1.3)
`)
	directLock := parseGemfileLockDependency(lock, "example-gem")
	if !directLock.Found || !directLock.Direct || directLock.ResolvedVersion != "1.3.4" || directLock.Requirement != "~> 1.3" {
		t.Fatalf("unexpected direct Gemfile.lock parse: %+v", directLock)
	}
	transLock := parseGemfileLockDependency(lock, "transitive-gem")
	if !transLock.Found || transLock.Direct || transLock.Kind != "transitive" || transLock.ResolvedVersion != "2.1.0" {
		t.Fatalf("unexpected transitive Gemfile.lock parse: %+v", transLock)
	}

	gemspec := []byte(`
Gem::Specification.new do |spec|
  # spec.add_dependency "commented-gem"
  spec.add_runtime_dependency "example-gem", ">= 1.2", "< 2.0"
  spec.add_development_dependency("dev-spec-gem", "~> 0.5")
end
`)
	rtSpec := parseGemspecDependency(gemspec, "example-gem")
	if !rtSpec.Found || !rtSpec.Direct || rtSpec.Kind != "runtime" || rtSpec.Requirement != ">= 1.2, < 2.0" {
		t.Fatalf("unexpected runtime gemspec parse: %+v", rtSpec)
	}
	devSpec := parseGemspecDependency(gemspec, "dev-spec-gem")
	if !devSpec.Found || !devSpec.Direct || devSpec.Kind != "development" || devSpec.Requirement != "~> 0.5" {
		t.Fatalf("unexpected dev gemspec parse: %+v", devSpec)
	}
	if miss := parseGemspecDependency(gemspec, "commented-gem"); miss.Found {
		t.Fatalf("commented dependency must not match: %+v", miss)
	}
}

func TestDiscoverGitHubURLAndSubpathParsing(t *testing.T) {
	cases := []struct {
		raw     string
		repo    string
		subpath string
		ok      bool
	}{
		{"https://github.com/example/widget", "example/widget", ".", true},
		{"https://github.com/example/widget.git", "example/widget", ".", true},
		{"https://github.com/example/mono/tree/main/gems/widget", "example/mono", "gems/widget", true},
		{"https://gitlab.com/example/widget", "", "", false},
		{"", "", "", false},
	}
	for _, tc := range cases {
		repo, sub, ok := parseGitHubRepoAndSubpath(tc.raw)
		if ok != tc.ok || repo != tc.repo || sub != tc.subpath {
			t.Errorf("parseGitHubRepoAndSubpath(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.raw, repo, sub, ok, tc.repo, tc.subpath, tc.ok)
		}
	}
}

func TestDiscoverRubyGemsAndGitHubProviders(t *testing.T) {
	shaBlog := strings.Repeat("a", 40)
	shaWidget := strings.Repeat("b", 40)
	shaForum := strings.Repeat("c", 40)
	shaMismatch := strings.Repeat("d", 40)
	shaTopic := strings.Repeat("e", 40)

	var codeSearchCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/gems/example-gem/reverse_dependencies.json":
			switch r.URL.Query().Get("only") {
			case "runtime":
				_ = json.NewEncoder(w).Encode([]string{"widget-gem", "no-source-gem", "archived-gem", "mismatch-gem", "renamed-gem"})
			case "development":
				_ = json.NewEncoder(w).Encode([]string{"dev-helper-gem"})
			}
		case r.URL.Path == "/api/v1/gems/widget-gem.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "widget-gem", "version": "2.0.0", "downloads": 50000,
				"metadata": map[string]any{"source_code_uri": "https://github.com/example/widget"},
				"dependencies": map[string]any{
					"runtime": []map[string]string{{"name": "example-gem", "requirements": "~> 1.3"}},
				},
			})
		case r.URL.Path == "/api/v1/gems/no-source-gem.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "no-source-gem", "version": "1.0.0", "downloads": 100,
				"dependencies": map[string]any{
					"runtime": []map[string]string{{"name": "example-gem", "requirements": ">= 1.0"}},
				},
			})
		case r.URL.Path == "/api/v1/gems/archived-gem.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "archived-gem", "version": "1.0.0", "homepage_uri": "https://github.com/example/archived",
				"dependencies": map[string]any{
					"runtime": []map[string]string{{"name": "example-gem", "requirements": ">= 1.0"}},
				},
			})
		case r.URL.Path == "/api/v1/gems/mismatch-gem.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "mismatch-gem", "version": "1.0.0", "source_code_uri": "https://github.com/example/mismatch",
				"dependencies": map[string]any{
					"runtime": []map[string]string{{"name": "example-gem", "requirements": ">= 1.0"}},
				},
			})
		case r.URL.Path == "/api/v1/gems/renamed-gem.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "renamed-gem", "version": "1.0.0", "source_code_uri": "https://github.com/example/old-widget",
				"dependencies": map[string]any{
					"runtime": []map[string]string{{"name": "example-gem", "requirements": "~> 1.3"}},
				},
			})
		case r.URL.Path == "/api/v1/gems/dev-helper-gem.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "dev-helper-gem", "version": "0.5.0", "source_code_uri": "https://github.com/example/forum",
				"dependencies": map[string]any{
					"development": []map[string]string{{"name": "example-gem", "requirements": "~> 1.1"}},
				},
			})

		// GitHub search/code
		case r.URL.Path == "/search/code":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			codeSearchCalls.Add(1)
			q := r.URL.Query().Get("q")
			items := []map[string]any{}
			if strings.Contains(q, "filename:Gemfile.lock") {
				items = []map[string]any{
					{"path": "Gemfile.lock", "repository": map[string]any{"full_name": "example/blog", "fork": false, "private": false}},
					{"path": "Gemfile.lock", "repository": map[string]any{"full_name": "example/forum", "fork": false, "private": false}},
					{"path": "Gemfile.lock", "repository": map[string]any{"full_name": "example/substring-only", "fork": false, "private": false}},
					{"path": "vendor/bundle/Gemfile.lock", "repository": map[string]any{"full_name": "example/vendored", "fork": false, "private": false}},
					{"path": "Gemfile.lock", "repository": map[string]any{"full_name": "example/forked", "fork": true, "private": false}},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(items), "incomplete_results": false, "items": items})

		// GitHub topic search
		case r.URL.Path == "/search/repositories":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"full_name": "example/optin", "default_branch": "main", "stargazers_count": 20},
				},
			})

		// Renamed repository redirect -> example/widget
		case r.URL.Path == "/repos/example/old-widget":
			http.Redirect(w, r, "/repos/example/widget", http.StatusMovedPermanently)
		case r.URL.Path == "/repos/example/widget":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/widget", "default_branch": "main", "stargazers_count": 120})
		case r.URL.Path == "/repos/example/blog":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/blog", "default_branch": "main", "stargazers_count": 80})
		case r.URL.Path == "/repos/example/forum":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/forum", "default_branch": "main", "stargazers_count": 40})
		case r.URL.Path == "/repos/example/archived":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/archived", "default_branch": "main", "archived": true})
		case r.URL.Path == "/repos/example/mismatch":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/mismatch", "default_branch": "main"})
		case r.URL.Path == "/repos/example/substring-only":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/substring-only", "default_branch": "main"})
		case r.URL.Path == "/repos/example/optin":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/optin", "default_branch": "main", "stargazers_count": 20})

		// Commits
		case r.URL.Path == "/repos/example/widget/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": shaWidget})
		case r.URL.Path == "/repos/example/blog/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": shaBlog})
		case r.URL.Path == "/repos/example/forum/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": shaForum})
		case r.URL.Path == "/repos/example/archived/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": shaMismatch})
		case r.URL.Path == "/repos/example/mismatch/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": shaMismatch})
		case r.URL.Path == "/repos/example/substring-only/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": shaMismatch})
		case r.URL.Path == "/repos/example/optin/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": shaTopic})

		// Trees
		case r.URL.Path == "/repos/example/widget/git/trees/"+shaWidget:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{
				{"path": "Gemfile", "type": "blob"},
				{"path": "Gemfile.lock", "type": "blob"},
				{"path": "test/widget_test.rb", "type": "blob"},
			}})
		case r.URL.Path == "/repos/example/blog/git/trees/"+shaBlog:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{
				{"path": "Gemfile", "type": "blob"},
				{"path": "Gemfile.lock", "type": "blob"},
				{"path": ".ruby-version", "type": "blob"},
				{"path": "bin/rails", "type": "blob"},
				{"path": "config/application.rb", "type": "blob"},
				{"path": "test/models/post_test.rb", "type": "blob"},
			}})
		case r.URL.Path == "/repos/example/forum/git/trees/"+shaForum:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{
				{"path": "Gemfile", "type": "blob"},
				{"path": "Gemfile.lock", "type": "blob"},
				{"path": "spec/models/topic_spec.rb", "type": "blob"},
			}})
		case r.URL.Path == "/repos/example/archived/git/trees/"+shaMismatch:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{{"path": "Gemfile", "type": "blob"}}})
		case r.URL.Path == "/repos/example/mismatch/git/trees/"+shaMismatch:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{{"path": "Gemfile", "type": "blob"}}})
		case r.URL.Path == "/repos/example/substring-only/git/trees/"+shaMismatch:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{{"path": "Gemfile", "type": "blob"}, {"path": "Gemfile.lock", "type": "blob"}}})
		case r.URL.Path == "/repos/example/optin/git/trees/"+shaTopic:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{
				{"path": ".commitkin.yml", "type": "blob"},
				{"path": "Gemfile", "type": "blob"},
				{"path": "Gemfile.lock", "type": "blob"},
				{"path": "test/optin_test.rb", "type": "blob"},
			}})

		// Raw files
		case r.URL.Path == "/example/widget/"+shaWidget+"/Gemfile":
			_, _ = io.WriteString(w, "source 'https://rubygems.org'\ngem 'example-gem', '~> 1.3'\n")
		case r.URL.Path == "/example/widget/"+shaWidget+"/Gemfile.lock":
			_, _ = io.WriteString(w, "GEM\n  specs:\n    example-gem (1.3.0)\n\nDEPENDENCIES\n  example-gem (~> 1.3)\n")
		case r.URL.Path == "/example/blog/"+shaBlog+"/Gemfile":
			_, _ = io.WriteString(w, "source 'https://rubygems.org'\ngem 'rails'\ngem 'example-gem', '~> 1.2'\n")
		case r.URL.Path == "/example/blog/"+shaBlog+"/Gemfile.lock":
			_, _ = io.WriteString(w, "GEM\n  specs:\n    example-gem (1.2.1)\n\nDEPENDENCIES\n  example-gem (~> 1.2)\n")
		case r.URL.Path == "/example/blog/"+shaBlog+"/.ruby-version":
			_, _ = io.WriteString(w, "4.0.10\n")
		case r.URL.Path == "/example/forum/"+shaForum+"/Gemfile":
			_, _ = io.WriteString(w, "source 'https://rubygems.org'\ngem 'example-gem'\n")
		case r.URL.Path == "/example/forum/"+shaForum+"/Gemfile.lock":
			_, _ = io.WriteString(w, "GEM\n  specs:\n    example-gem (1.1.0)\n\nDEPENDENCIES\n  example-gem\n")
		case r.URL.Path == "/example/mismatch/"+shaMismatch+"/Gemfile":
			_, _ = io.WriteString(w, "source 'https://rubygems.org'\ngem 'other-gem'\n")
		case r.URL.Path == "/example/substring-only/"+shaMismatch+"/Gemfile":
			_, _ = io.WriteString(w, "source 'https://rubygems.org'\ngem 'example-gem-extra'\n")
		case r.URL.Path == "/example/substring-only/"+shaMismatch+"/Gemfile.lock":
			_, _ = io.WriteString(w, "GEM\n  specs:\n    example-gem-extra (1.0.0)\n\nDEPENDENCIES\n  example-gem-extra\n")
		case r.URL.Path == "/example/optin/"+shaTopic+"/.commitkin.yml":
			_, _ = io.WriteString(w, "version: 1\necosystem: ruby\nsetup:\n  - bundle install\ndependencies:\n  example-gem: bundle exec ruby -Itest test/optin_test.rb\n")
		case r.URL.Path == "/example/optin/"+shaTopic+"/Gemfile":
			_, _ = io.WriteString(w, "source 'https://rubygems.org'\ngem 'example-gem'\n")
		case r.URL.Path == "/example/optin/"+shaTopic+"/Gemfile.lock":
			_, _ = io.WriteString(w, "GEM\n  specs:\n    example-gem (1.3.0)\n\nDEPENDENCIES\n  example-gem\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cacheDir := filepath.Join(t.TempDir(), "cache")
	h := newDiscoveryHTTPClient(srv.Client(), "test-token", cacheDir, false)
	h.RubyGemsBase = srv.URL
	h.GitHubBase = srv.URL
	h.GitHubRawBase = srv.URL
	h.AllowInsecureTestHosts = true
	h.RubyGemsMinSpacing = 0

	report, err := executeAutoDiscover(t.Context(), srv.Client(), autoDiscoverOptions{
		eco:      "ruby",
		pkg:      "example-gem",
		registry: true,
		github:   true,
		limit:    25,
		cacheDir: cacheDir,
	}, h)
	if err != nil {
		t.Fatalf("unexpected discover error: %v", err)
	}
	if report.Verdict != "discovered" {
		t.Fatalf("expected verdict discovered, got %q (sources=%+v)", report.Verdict, report.Sources)
	}

	byRepo := map[string]discoveredConsumer{}
	for _, c := range report.Consumers {
		key := c.Repository
		if key == "" {
			key = c.PackageName
		}
		byRepo[key] = c
	}

	// Substring-only match must be eliminated.
	if _, exists := byRepo["example/substring-only"]; exists {
		t.Fatal("substring-only match should have been eliminated")
	}
	// Configured opt-in must rank first.
	if report.Consumers[0].Repository != "example/optin" || report.Consumers[0].Status != "configured" {
		t.Fatalf("expected example/optin configured first, got %+v", report.Consumers[0])
	}
	// Renamed repo merged into example/widget cleanly.
	widget, ok := byRepo["example/widget"]
	if !ok || widget.Status != "inferred" || widget.Dependency.ResolvedVersion != "1.3.0" {
		t.Fatalf("expected example/widget inferred at 1.3.0, got %+v", widget)
	}
	// Blog inferred as Rails Minitest.
	blog, ok := byRepo["example/blog"]
	if !ok || blog.Status != "inferred" || blog.TestFramework != "Minitest" || blog.Runtime != "4.0.10" || blog.TestCommand != "bin/rails test" {
		t.Fatalf("unexpected example/blog consumer: %+v", blog)
	}
	// Forum merged from both GitHub and RubyGems, now inferred as supported RSpec.
	forum, ok := byRepo["example/forum"]
	if !ok || forum.Status != "inferred" || forum.TestFramework != "RSpec" || forum.TestCommand != "bundle exec rspec" || !slices.Equal(forum.Sources, []string{"github", "rubygems"}) {
		t.Fatalf("unexpected example/forum consumer: %+v", forum)
	}
	// Mismatch, archived, and no-source gems classified as insufficient with explicit reasons.
	if mm := byRepo["example/mismatch"]; mm.Status != "insufficient" || mm.Dependency.SourceMismatch == "" {
		t.Fatalf("expected source mismatch for example/mismatch, got %+v", mm)
	}
	if arch := byRepo["example/archived"]; arch.Status != "insufficient" || !arch.Archived {
		t.Fatalf("expected archived insufficient, got %+v", arch)
	}
	if ns := byRepo["no-source-gem"]; ns.Status != "insufficient" {
		t.Fatalf("expected no-source-gem insufficient, got %+v", ns)
	}

	// Second call with cache enabled should make zero new GitHub code search HTTP requests.
	callsBefore := codeSearchCalls.Load()
	if _, err := executeAutoDiscover(t.Context(), srv.Client(), autoDiscoverOptions{
		eco: "ruby", pkg: "example-gem", github: true, limit: 25, cacheDir: cacheDir,
	}, h); err != nil {
		t.Fatalf("cached discover failed: %v", err)
	}
	if codeSearchCalls.Load() != callsBefore {
		t.Fatalf("expected cached code search (0 new requests), got %d -> %d", callsBefore, codeSearchCalls.Load())
	}
}

func TestDiscoverHandlesMissingAuthAndRateLimitsHonestly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/gems/example-gem/reverse_dependencies.json":
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/search/repositories":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h := newDiscoveryHTTPClient(srv.Client(), "", "", true)
	h.RubyGemsBase = srv.URL
	h.GitHubBase = srv.URL
	h.GitHubRawBase = srv.URL
	h.AllowInsecureTestHosts = true
	h.RubyGemsMinSpacing = 0

	// Missing GitHub token -> GitHub code search marked unavailable (NOT 0 clean results).
	report, err := executeAutoDiscover(t.Context(), srv.Client(), autoDiscoverOptions{
		eco: "ruby", pkg: "example-gem", registry: true, github: true, limit: 10, noCache: true,
	}, h)
	if err != nil {
		t.Fatalf("expected partial verdict when topic search succeeds, got err=%v", err)
	}
	if report.Verdict != "partial" {
		t.Fatalf("expected partial verdict, got %q", report.Verdict)
	}
	var sawRGUnavailable, sawGHUnavailable bool
	for _, s := range report.Sources {
		if s.Source == "rubygems" && s.Status == "unavailable" && strings.Contains(s.Error, "429") {
			sawRGUnavailable = true
		}
		if s.Source == "github" && s.Status == "unavailable" && strings.Contains(s.Error, "authentication") {
			sawGHUnavailable = true
		}
	}
	if !sawRGUnavailable || !sawGHUnavailable {
		t.Fatalf("expected honest unavailable source reports, got %+v", report.Sources)
	}
}

func TestDiscoverLocalOfflineWorktreesMonorepoAndExclusions(t *testing.T) {
	workspace := t.TempDir()

	// Producer repo inside the scanned workspace (must be excluded from results).
	producerDir := filepath.Join(workspace, "example-gem")
	if err := os.MkdirAll(producerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles := func(root string, files map[string]string) {
		t.Helper()
		for rel, content := range files {
			full := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeFiles(producerDir, map[string]string{
		"example-gem.gemspec": "Gem::Specification.new { |s| s.name = 'example-gem' }\n",
		"Gemfile":             "source 'https://rubygems.org'\ngemspec\n",
	})
	mustGit(t, producerDir, "init", "-q", "-b", "main")
	mustGit(t, producerDir, "add", ".")
	mustGit(t, producerDir, "commit", "-qm", "init producer")

	// Configured local consumer with a linked worktree (must be deduplicated to 1 consumer).
	shopDir := filepath.Join(workspace, "shop")
	writeFiles(shopDir, map[string]string{
		".commitkin.yml":      "version: 1\necosystem: ruby\nsetup:\n  - bundle install\ndependencies:\n  example-gem: bundle exec ruby -Itest test/shop_test.rb\n",
		"Gemfile":             "source 'https://rubygems.org'\ngem 'example-gem', '~> 1.3'\n",
		"Gemfile.lock":        "GEM\n  specs:\n    example-gem (1.3.0)\n\nDEPENDENCIES\n  example-gem (~> 1.3)\n",
		"test/shop_test.rb":   "class ShopTest < Minitest::Test; end\n",
		".gitignore":          "ignored_app/\n",
		"ignored_app/Gemfile": "source 'https://rubygems.org'\ngem 'example-gem'\n",
	})
	mustGit(t, shopDir, "init", "-q", "-b", "main")
	mustGit(t, shopDir, "remote", "add", "origin", "https://github.com/example/shop.git")
	mustGit(t, shopDir, "add", ".")
	mustGit(t, shopDir, "commit", "-qm", "init shop")
	// Add a linked worktree + dirty working file in main checkout.
	wtDir := filepath.Join(workspace, "shop-worktree")
	mustGit(t, shopDir, "worktree", "add", "-q", "-b", "feature", wtDir)
	if err := os.WriteFile(filepath.Join(shopDir, "README.md"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlink loop inside workspace (must not hang or fail).
	if err := os.Symlink(workspace, filepath.Join(workspace, "loop-link")); err != nil {
		t.Fatal(err)
	}

	// Monorepo consumer with two nested apps (Minitest and RSpec, both inferred).
	monoDir := filepath.Join(workspace, "mono")
	writeFiles(monoDir, map[string]string{
		"apps/web/Gemfile":          "source 'https://rubygems.org'\ngem 'example-gem'\n",
		"apps/web/Gemfile.lock":     "GEM\n  specs:\n    example-gem (1.3.2)\n\nDEPENDENCIES\n  example-gem\n",
		"apps/web/test/web_test.rb": "class WebTest < Minitest::Test; end\n",
		"apps/admin/Gemfile":        "source 'https://rubygems.org'\ngem 'example-gem'\n",
		"apps/admin/Gemfile.lock":   "GEM\n  specs:\n    example-gem (1.3.2)\n\nDEPENDENCIES\n  example-gem\n",
		"apps/admin/spec/a_spec.rb": "RSpec.describe 'a' do; end\n",
	})
	mustGit(t, monoDir, "init", "-q", "-b", "main")
	mustGit(t, monoDir, "add", ".")
	mustGit(t, monoDir, "commit", "-qm", "init mono")

	// Run from producer checkout with ONLY --local (must auto-infer ecosystem & package, zero HTTP calls!).
	t.Chdir(producerDir)
	failClient := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected network call in offline --local mode: %s", req.URL)
	})}

	var out bytes.Buffer
	oldStdout := os.Stdout
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = wPipe
	code := run(t.Context(), []string{"discover", "--local", workspace, "--json"}, failClient)
	wPipe.Close()
	os.Stdout = oldStdout
	_, _ = io.Copy(&out, rPipe)
	rPipe.Close()

	if code != 0 {
		t.Fatalf("expected exit 0, got %d out=%s", code, out.String())
	}
	var report autoDiscoverReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}
	if report.Ecosystem != "ruby" || report.Package != "example-gem" || report.Verdict != "discovered" {
		t.Fatalf("unexpected report header: %+v", report)
	}
	if len(report.Sources) != 1 || report.Sources[0].Source != "local" || report.Sources[0].APIRequests != 0 {
		t.Fatalf("expected offline local-only source, got %+v", report.Sources)
	}
	// Expect 3 unique consumers: example/shop (worktree deduplicated), mono (apps/web), mono (apps/admin).
	if len(report.Consumers) != 3 {
		t.Fatalf("expected 3 unique local consumers (worktree deduplicated, producer excluded), got %d: %+v", len(report.Consumers), report.Consumers)
	}
	if report.Consumers[0].Repository != "example/shop" || report.Consumers[0].Status != "configured" || !report.Consumers[0].Dirty || report.Consumers[0].Revision == "" {
		t.Fatalf("expected example/shop configured+dirty first, got %+v", report.Consumers[0])
	}
	if report.Consumers[1].Workdir != "apps/admin" || report.Consumers[1].Status != "inferred" || report.Consumers[1].TestCommand != "bundle exec rspec" {
		t.Fatalf("expected mono apps/admin inferred as RSpec second, got %+v", report.Consumers[1])
	}
	if report.Consumers[2].Workdir != "apps/web" || report.Consumers[2].Status != "inferred" {
		t.Fatalf("expected mono apps/web inferred third, got %+v", report.Consumers[2])
	}
}

func TestCheckInfersConfigWithoutManifestAndRespectsAuthoritativeManifest(t *testing.T) {
	t.Setenv("COMMITKIN_URL", "invalid")

	producer := releaseCheckout(t, tree{
		"example-gem.gemspec": regularFile([]byte("Gem::Specification.new { |s| s.name = 'example-gem' }\n")),
		"lib/example_gem.rb":  regularFile([]byte("module ExampleGem; end\n")),
	})
	consumerNoCfg := releaseCheckout(t, tree{
		"Gemfile":           regularFile([]byte("source 'https://rubygems.org'\ngem 'example-gem', '~> 1.3'\n")),
		"Gemfile.lock":      regularFile([]byte("GEM\n  specs:\n    example-gem (1.3.0)\n\nDEPENDENCIES\n  example-gem (~> 1.3)\n")),
		"test/unit_test.rb": regularFile([]byte("class UnitTest < Minitest::Test; end\n")),
		".ruby-version":     regularFile([]byte("4.0.10\n")),
	})
	consumerBadCfg := releaseCheckout(t, tree{
		".commitkin.yml":    regularFile([]byte("version: 99\n")),
		"Gemfile":           regularFile([]byte("source 'https://rubygems.org'\ngem 'example-gem'\n")),
		"Gemfile.lock":      regularFile([]byte("GEM\n  specs:\n    example-gem (1.3.0)\n\nDEPENDENCIES\n  example-gem\n")),
		"test/unit_test.rb": regularFile([]byte("class UnitTest < Minitest::Test; end\n")),
	})

	t.Chdir(producer)

	// 1. Without .commitkin.yml: check infers config, requires approval/allow-setup, and populates config + config_sha256.
	code, out, _ := cliOutput(t, "check", consumerNoCfg)
	var report downstreamReport
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil {
		t.Fatalf("expected exit 2 awaiting approval, got code=%d out=%s", code, out)
	}
	if len(report.Targets) != 1 || report.Targets[0].Config == nil || report.Targets[0].Source != "fallback" ||
		report.Targets[0].Manifest == "" || report.Targets[0].Config.Dependencies["example-gem"] != "bundle exec ruby -Itest test/*_test.rb" ||
		!strings.Contains(report.Error, "--allow-setup") {
		t.Fatalf("expected inferred config awaiting approval, got %+v", report)
	}

	// 2. Invalid maintained .commitkin.yml is NEVER silently bypassed by inference.
	code, out, _ = cliOutput(t, "check", consumerBadCfg)
	if code != 2 || !strings.Contains(out, "invalid .commitkin.yml") {
		t.Fatalf("expected invalid maintained .commitkin.yml to fail hard, got code=%d out=%s", code, out)
	}

	// 3. Interactive approval prompt clearly labels inferred config and executes when approved.
	origInteractive, origInput, origOutput := isInteractive, promptInput, promptOutput
	origResolve, origExec := resolveDownstreamEnv, executeDownstreamRun
	t.Cleanup(func() {
		isInteractive, promptInput, promptOutput = origInteractive, origInput, origOutput
		resolveDownstreamEnv, executeDownstreamRun = origResolve, origExec
	})
	var promptBuf bytes.Buffer
	isInteractive = func() bool { return true }
	promptInput = strings.NewReader("y\n")
	promptOutput = &promptBuf
	resolveDownstreamEnv = func(_ context.Context, _ string, _ *downstreamConfig, _ string) (environment, error) {
		return environment{Image: "sha256:" + strings.Repeat("1", 64), Platform: "linux/amd64"}, nil
	}
	ran := false
	executeDownstreamRun = func(run *downstreamRun, _ context.Context, _ downstreamOptions, target downstreamTarget, _ *downstreamProducer, _ environment) error {
		ran = true
		if target.Config == nil || target.Source != "fallback" {
			return fmt.Errorf("unexpected target: %+v", target)
		}
		run.Attempts = []downstreamAttempt{
			{Side: "base", Status: "pass", Passed: 3, Loaded: []string{"/tmp/target/lib/example_gem.rb"}},
			{Side: "candidate", Status: "pass", Passed: 3, Loaded: []string{"/tmp/target/lib/example_gem.rb"}},
		}
		return nil
	}
	code, out, _ = cliOutput(t, "check", consumerNoCfg, "--json")
	if code != 0 || !ran || !strings.Contains(promptBuf.String(), "inferred from project manifests (no .commitkin.yml)") {
		t.Fatalf("expected interactive approval to run inferred config, code=%d ran=%v prompt=%q out=%s", code, ran, promptBuf.String(), out)
	}
}

func localDiscovery(t *testing.T, eco, pkg, dir string, flags ...string) autoDiscoverReport {
	t.Helper()
	args := []string{"discover", "--json", "--ecosystem", eco, "--package", pkg, "--local", dir}
	code, out, stderr := cliOutput(t, append(args, flags...)...)
	var report autoDiscoverReport
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil {
		t.Fatalf("discover exited %d: %s %s", code, out, stderr)
	}
	return report
}

func rubyAppFiles() tree {
	return tree{
		"Gemfile":          regularFile([]byte("gem 'example-gem'\n")),
		"Gemfile.lock":     regularFile([]byte("GEM\n  specs:\n    example-gem (1.2.3)\n\nDEPENDENCIES\n  example-gem\n")),
		"test/app_test.rb": regularFile([]byte("class AppTest < Minitest::Test; end\n")),
	}
}

func TestDiscoverLocalWorkingTreeWithoutFilters(t *testing.T) {
	files := rubyAppFiles()
	files[".gitattributes"] = regularFile([]byte("Gemfile filter=example\n"))
	dir := releaseCheckout(t, files)
	t.Chdir(dir)
	mustGit(t, dir, "config", "filter.example.clean", "touch .git/filter-ran && cat")
	if err := os.WriteFile("Gemfile", []byte("gem 'example-gem', '~> 1.2'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// The current repository is a consumer of the explicit package.
	report := localDiscovery(t, "ruby", "example-gem", ".")
	if _, err := os.Stat(".git/filter-ran"); !os.IsNotExist(err) {
		t.Fatalf("Git filter was invoked: %v", err)
	}
	if report.Summary.Supported != 1 || !report.Consumers[0].DirtyUnknown || report.Consumers[0].Dependency.Requirement != "~> 1.2" {
		t.Fatalf("wrong checkout evidence: %+v", report)
	}
	if err := os.Remove("test/app_test.rb"); err != nil {
		t.Fatal(err)
	}
	report = localDiscovery(t, "ruby", "example-gem", ".")
	if report.Summary.WithTests != 0 || report.Summary.Insufficient != 1 || !report.Consumers[0].Dirty {
		t.Fatalf("deleted test counted: %+v", report)
	}
}

func TestDiscoverUncommittedDirectoriesAndInspectionErrors(t *testing.T) {
	dir := t.TempDir()
	files := rubyAppFiles()
	if err := files.write(dir); err != nil {
		t.Fatal(err)
	}
	for _, git := range []bool{false, true} {
		if git {
			mustGit(t, dir, "init", "-q")
		}
		report := localDiscovery(t, "ruby", "example-gem", dir)
		if report.Summary.Insufficient != 1 || report.Summary.Supported != 0 || len(report.Consumers[0].Gaps) == 0 || report.Consumers[0].suggestedCheck() != "" {
			t.Fatalf("uncommitted checkout: %+v", report)
		}
	}
	stale := t.TempDir()
	if err := os.WriteFile(filepath.Join(stale, ".git"), []byte("gitdir: missing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"discover", "--json", "--ecosystem", "ruby", "--package", "example-gem", "--local", stale}
	code, out, _ := cliOutput(t, args...)
	var report autoDiscoverReport
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || report.Verdict != "incomplete" || report.Sources[0].Status != "unavailable" || !strings.Contains(report.Error, "cannot list Git files") {
		t.Fatalf("failed inspection treated as success: %d %s", code, out)
	}
	report = localDiscovery(t, "ruby", "example-gem", releaseCheckout(t, files), "--local", stale)
	if report.Verdict != "partial" || report.Sources[0].Status != "partial" || report.Summary.Supported != 1 {
		t.Fatalf("lost evidence from good checkout: %+v", report)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	code, out, _ = cliOutputContext(t, ctx, args...)
	if code != 2 || json.Unmarshal([]byte(out), &report) != nil || report.Verdict != "incomplete" || !strings.Contains(report.Error, "canceled") || report.Sources[0].Status == "ok" {
		t.Fatalf("interrupted discovery: %d %s", code, out)
	}
}

func TestDiscoverLocalConfigIsAuthoritative(t *testing.T) {
	for _, tc := range []struct{ name, config, gap string }{
		{"empty", "", "invalid .commitkin.yml"},
		{"oversized", strings.Repeat(" ", discoverRawBodyLimit+1), "size limit"},
		{"different application", "version: 1\necosystem: ruby\nworkdir: sample\nsetup: [bundle install]\ndependencies:\n  example-gem: bundle exec ruby -Itest test/app_test.rb\n", "targets sample"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := rubyAppFiles()
			files[downstreamFile] = regularFile([]byte(tc.config))
			report := localDiscovery(t, "ruby", "example-gem", releaseCheckout(t, files))
			if report.Summary.Insufficient != 1 || report.Summary.Supported != 0 || report.Consumers[0].ConfigSource != "manifest" || !strings.Contains(strings.Join(report.Consumers[0].Gaps, " "), tc.gap) {
				t.Fatalf("maintained configuration bypassed: %+v", report)
			}
		})
	}
}

func TestDiscoverAndCheckSelectSameApplication(t *testing.T) {
	t.Chdir(releaseCheckout(t, tree{"example-gem.gemspec": regularFile([]byte("Gem::Specification.new\n"))}))
	files := tree{
		"apps/admin/spec/admin_spec.rb": regularFile(nil),
		"sample/Gemfile":                regularFile([]byte("gem 'other-gem'\n")),
		"sample/test/example_test.rb":   regularFile(nil),
		".github/workflows/ci.yml": regularFile([]byte(`jobs:
  test:
    defaults:
      run:
        working-directory: sample
    steps:
      - run: bundle install
      - run: bundle exec ruby -Itest test/example_test.rb
`)),
	}
	for file, data := range rubyAppFiles() {
		files["apps/web/"+file] = data
		if !strings.HasPrefix(file, "test/") && file != "Gemfile.lock" {
			files["apps/admin/"+file] = data
		}
	}
	dir := releaseCheckout(t, files)
	check := func(flags ...string) downstreamReport {
		t.Helper()
		code, out, _ := cliOutput(t, append([]string{"check", dir, "--json"}, flags...)...)
		var report downstreamReport
		if code != 2 || json.Unmarshal([]byte(out), &report) != nil || len(report.Targets) != 1 || report.Execution != nil {
			t.Fatalf("unexpected check result: %d %s", code, out)
		}
		return report
	}
	web := localDiscovery(t, "ruby", "example-gem", dir).Consumers[0]
	if web.Workdir != "apps/web" || web.Status != "inferred" || !strings.Contains(web.suggestedCheck(), "--expect-config "+web.ConfigSHA256) {
		t.Fatalf("wrong recommendation: %+v", web)
	}
	if got := check(); got.Targets[0].Manifest != web.ConfigSHA256 || got.Targets[0].Config.Workdir != "apps/web" {
		t.Fatalf("wrong app: %+v", got)
	}
	if err := rubyAppFiles().write(dir); err != nil {
		t.Fatal(err)
	}
	root := localDiscovery(t, "ruby", "example-gem", dir).Consumers[0]
	if root.Workdir != "." || root.Config.Workdir != "." || root.ConfigSource != "fallback" || root.TestCommand != "bundle exec ruby -Itest test/*_test.rb" {
		t.Fatalf("root inherited unrelated CI job: %+v", root)
	}
	if got := check(); !strings.Contains(got.Error, "multiple supported applications") || got.Targets[0].Config != nil {
		t.Fatalf("ambiguous selection: %+v", got)
	}
	for _, app := range []discoveredConsumer{root, web} {
		got := check("--expect-config", app.ConfigSHA256)
		if got.Targets[0].Config == nil || got.Targets[0].Config.Workdir != app.Workdir || got.Targets[0].Manifest != app.ConfigSHA256 {
			t.Fatalf("wrong digest selected: %+v", got)
		}
	}
	if got := check("--expect-config", strings.Repeat("0", 64)); !strings.Contains(got.Error, "stale verification") {
		t.Fatalf("stale digest accepted: %+v", got)
	}
}

func TestDiscoverAndCheckRequireAdapterInputs(t *testing.T) {
	for _, tc := range []struct{ eco, pkg, file, contents, test, missing string }{
		{"npm", "example-lib", "package.json", `{"scripts":{"test":"node --test"},"dependencies":{"example-lib":"^1"}}`, "test/app.test.js", "package-lock.json"},
		{"go", "example.com/lib", "go.mod", "module example.com/app\nrequire example.com/lib v1.0.0\n", "app_test.go", "go.sum"},
		{"rust", "example-lib", "Cargo.toml", "[package]\nname=\"app\"\n[dependencies]\nexample-lib=\"1\"\n", "tests/app.rs", "Cargo.lock"},
		{"ruby", "example-gem", "Gemfile", "gem 'example-gem'\n", "test/app_test.rb", "Gemfile.lock"},
	} {
		t.Run(tc.eco, func(t *testing.T) {
			dir := releaseCheckout(t, tree{tc.file: regularFile([]byte(tc.contents)), tc.test: regularFile(nil)})
			report := localDiscovery(t, tc.eco, tc.pkg, dir)
			if report.Summary.Supported != 0 || report.Summary.Unsupported != 1 || !strings.Contains(report.Consumers[0].Unsupported, tc.missing) {
				t.Fatalf("missing input: %+v", report)
			}
			source, err := localDownstream(t.Context(), dir, "")
			if err != nil {
				t.Fatal(err)
			}
			target := downstreamTarget{downstreamSource: source}
			err = inferCheckTargetConfig(&target, downstreamOptions{eco: tc.eco, pkg: tc.pkg})
			if err == nil || !strings.Contains(err.Error(), tc.missing) || target.Config != nil {
				t.Fatalf("check accepted missing input: %+v %v", target, err)
			}
		})
	}
}

func TestDiscoverPythonRequirementsAndInspectionLimit(t *testing.T) {
	var dirs []string
	for _, name := range []string{"requirements.txt", "requirements-test.txt", "requirements-dev.txt"} {
		dir := releaseCheckout(t, tree{name: regularFile([]byte("Example_Measures==1.0\n")), "test_app.py": regularFile(nil)})
		dirs = append(dirs, dir)
		got := localDiscovery(t, "python", "example-measures", dir)
		if got.Summary.Inferred != 1 || got.Consumers[0].Dependency.ResolvedVersion != "1.0" || !slices.Contains(got.Consumers[0].Setup, "pip install -r "+name) {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	flags := []string{"--local", dirs[1], "--local", dirs[2], "--limit", "1"}
	got := localDiscovery(t, "python", "example-measures", dirs[0], flags...)
	if got.Sources[0].Inspected != 1 || !got.Sources[0].Incomplete || len(got.Consumers) != 1 {
		t.Fatalf("default budget: %+v", got)
	}
	got = localDiscovery(t, "python", "example-measures", dirs[0], append(flags, "--inspect-limit", "2")...)
	if got.Sources[0].Inspected != 2 || got.Summary.UniqueConsumers != 2 || len(got.Consumers) != 1 {
		t.Fatalf("explicit budget: %+v", got)
	}
}

func TestDiscoverRustRequiresTestEvidence(t *testing.T) {
	dir := releaseCheckout(t, tree{
		"Cargo.toml":  regularFile([]byte("[package]\nname='app'\n")),
		"Cargo.lock":  regularFile([]byte("[[package]]\nname='example-lib'\nversion='1.2.3'\n")),
		"src/main.rs": regularFile([]byte("fn main() {}\n// #[test]\n")),
	})
	got := localDiscovery(t, "rust", "example-lib", dir)
	if got.Summary.Insufficient != 1 || got.Summary.WithTests != 0 || got.Consumers[0].Dependency.Direct || got.Consumers[0].Dependency.ResolvedVersion != "1.2.3" {
		t.Fatalf("wrong lockfile or test evidence: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "src/main.rs"), []byte("fn main() {}\n#[test]\nfn works() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got = localDiscovery(t, "rust", "example-lib", dir)
	if got.Summary.Inferred != 1 || got.Summary.WithTests != 1 {
		t.Fatalf("missed inline test: %+v", got)
	}
}

func TestDiscoverSnapshotSelectionAndCheckCommands(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	local := discoveredConsumer{
		Repository: "example/app", LocalPath: filepath.Join(home, "my projects", "app"),
		Dirty: true, Revision: strings.Repeat("a", 40), Sources: []string{"local"}, Workdir: ".",
		Status: "inferred", ConfigSHA256: "local", TestFramework: "Minitest",
		Dependency: dependencyEvidence{Found: true, ResolvedVersion: "1.2.3"},
		Gaps:       []string{"local only"},
	}
	if got := local.suggestedCheck(); got != "commitkin check "+shellQuoteArg(local.LocalPath)+" --expect-config local" {
		t.Fatalf("quoted home path: %s", got)
	}
	for _, revision := range []string{local.Revision, strings.Repeat("b", 40)} {
		public := discoveredConsumer{Repository: "example/app", Revision: revision, Sources: []string{"github"}, Workdir: ".", Status: "configured", ConfigSHA256: "public"}
		for _, pair := range [][]discoveredConsumer{{local, public}, {public, local}} {
			merged := mergeAndRankConsumers(pair)
			if len(merged) != 1 || merged[0].suggestedCheck() != "commitkin check example/app --consumer-sha "+revision+" --expect-config public" ||
				merged[0].Dirty || merged[0].Dependency.Found || merged[0].TestFramework != "" || len(merged[0].Gaps) != 0 {
				t.Fatalf("combined different snapshots: %+v", merged)
			}
		}
	}
}

func discoveryTestHTTP(t *testing.T, handler http.HandlerFunc) *discoveryHTTPClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	h := newDiscoveryHTTPClient(srv.Client(), "test-token", "", true)
	h.RubyGemsBase, h.GitHubBase, h.GitHubRawBase = srv.URL, srv.URL, srv.URL
	h.EcosysteMsBase, h.CratesIOBase = srv.URL, srv.URL
	h.AllowInsecureTestHosts = true
	h.RubyGemsMinSpacing = 0
	return h
}

func TestDiscoverPublicSourcesBoundInspectionsAndReportErrors(t *testing.T) {
	sha := strings.Repeat("b", 40)
	h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/gems/example-gem/reverse_dependencies.json":
			fmt.Fprint(w, `["widget","other"]`)
		case "/api/v1/gems/widget.json":
			fmt.Fprint(w, `{"name":"widget","version":"1.2.3","source_code_uri":"https://github.com/example/widget"}`)
		case "/search/code":
			fmt.Fprint(w, `{"total_count":2,"items":[{"path":"Gemfile","repository":{"full_name":"example/blog"}},{"path":"Gemfile","repository":{"full_name":"example/other"}}]}`)
		case "/search/repositories":
			fmt.Fprint(w, `{"total_count":2,"items":[{"full_name":"example/optin"},{"full_name":"example/other"}]}`)
		case "/repos/example/widget", "/repos/example/blog":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/example/widget/commits/main", "/repos/example/blog/commits/main":
			fmt.Fprint(w, sha)
		case "/repos/example/widget/git/trees/" + sha, "/repos/example/blog/git/trees/" + sha:
			fmt.Fprint(w, `{"tree":[{"type":"blob","path":"Gemfile"}]}`)
		case "/example/widget/" + sha + "/Gemfile":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/example/blog/" + sha + "/Gemfile", "/repos/example/optin/commits/HEAD":
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			t.Errorf("unexpected lookup beyond budget: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	report, err := executeAutoDiscover(t.Context(), h.Client, autoDiscoverOptions{eco: "ruby", pkg: "example-gem", limit: 1}, h)
	if err != nil || report.Verdict != "partial" || len(report.Sources) != 3 || len(report.Consumers) != 1 || report.Consumers[0].Dependency.SourceMismatch != "" {
		t.Fatalf("failed inspection: %+v %v", report, err)
	}
	for _, source := range report.Sources {
		want := "429"
		if source.Source == "rubygems" {
			want = "503"
		}
		if source.Status != "partial" || !source.Incomplete || source.Inspected != 1 || !strings.Contains(source.Error, want) {
			t.Fatalf("missing inspection error or limit: %+v", source)
		}
	}
}

func TestDiscoverPublicLockfilesBeforeWorkflows(t *testing.T) {
	for _, tc := range []struct{ eco, manifest, contents, lock, locked, test string }{
		{"npm", "package.json", `{"scripts":{"test":"node --test"}}`, "package-lock.json", `{"lockfileVersion":3,"packages":{"node_modules/example-lib":{"version":"1.2.3"}}}`, "test/app.test.js"},
		{"rust", "Cargo.toml", "[package]\nname='app'\n", "Cargo.lock", "[[package]]\nname='example-lib'\nversion='1.2.3'\n", "tests/app.rs"},
	} {
		t.Run(tc.eco, func(t *testing.T) {
			sha := strings.Repeat("c", 40)
			var rawReads atomic.Int32
			h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/search/repositories":
					fmt.Fprint(w, `{"items":[]}`)
				case "/search/code":
					if strings.Contains(r.URL.Query().Get("q"), "filename:"+tc.lock) {
						fmt.Fprintf(w, `{"items":[{"path":%q,"repository":{"full_name":"example/app"}}]}`, tc.lock)
					} else {
						fmt.Fprint(w, `{"items":[]}`)
					}
				case "/repos/example/app":
					fmt.Fprint(w, `{"default_branch":"main"}`)
				case "/repos/example/app/commits/main":
					fmt.Fprint(w, sha)
				case "/repos/example/app/git/trees/" + sha:
					var entries []map[string]string
					for i := range maxGitHubMetadataFiles {
						entries = append(entries, map[string]string{"type": "blob", "path": fmt.Sprintf(".github/workflows/job-%d.yml", i)})
					}
					for _, name := range []string{tc.manifest, tc.lock, tc.test} {
						entries = append(entries, map[string]string{"type": "blob", "path": name})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"tree": entries})
				default:
					rawReads.Add(1)
					name := strings.TrimPrefix(r.URL.Path, "/example/app/"+sha+"/")
					switch name {
					case tc.manifest:
						fmt.Fprint(w, tc.contents)
					case tc.lock:
						fmt.Fprint(w, tc.locked)
					default:
						if !strings.HasPrefix(name, ".github/workflows/") {
							t.Errorf("unexpected read: %q", name)
						}
						fmt.Fprint(w, "jobs: {}\n")
					}
				}
			})
			report, err := executeAutoDiscover(t.Context(), h.Client, autoDiscoverOptions{eco: tc.eco, pkg: "example-lib", github: true}, h)
			if err != nil || report.Verdict != "partial" || !report.Sources[0].Incomplete || !strings.Contains(report.Sources[0].Error, "truncated") || rawReads.Load() != maxGitHubMetadataFiles || report.Summary.Inferred != 1 {
				t.Fatalf("unexpected fetch budget result: %+v %v (%d reads)", report, err, rawReads.Load())
			}
			if dep := report.Consumers[0].Dependency; dep.Direct || dep.ManifestPath != tc.lock || dep.ResolvedVersion != "1.2.3" {
				t.Fatalf("wrong lockfile evidence: %+v", dep)
			}
		})
	}
}

func TestCheckPublicInferenceRemainsAnonymous(t *testing.T) {
	t.Chdir(releaseCheckout(t, tree{"example-gem.gemspec": regularFile([]byte("Gem::Specification.new\n"))}))
	t.Setenv("GH_TOKEN", "")
	origLookup, origResolve, origExecute := lookupGHToken, resolveDownstreamEnv, executeDownstreamRun
	t.Cleanup(func() {
		lookupGHToken, resolveDownstreamEnv, executeDownstreamRun = origLookup, origResolve, origExecute
	})
	lookupGHToken = func(context.Context) string {
		t.Fatal("public check attempted to resolve a GitHub token")
		return ""
	}
	sha := strings.Repeat("d", 40)
	apps := map[string]string{}
	for _, app := range []string{"apps/admin", "apps/web"} {
		for name, file := range rubyAppFiles() {
			apps[app+"/"+name] = string(file.data)
		}
	}
	archive := testTarGzArchive(t, "example/app", sha, apps)
	var entries []map[string]string
	for name := range apps {
		entries = append(entries, map[string]string{"type": "blob", "path": name})
	}
	listing, err := json.Marshal(map[string]any{"tree": entries})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "" {
			t.Fatal("public inference sent Authorization")
		}
		status, body := http.StatusOK, ""
		switch path := req.URL.Host + req.URL.Path; path {
		case "raw.githubusercontent.com/example/app/" + sha + "/.commitkin.yml":
			status = http.StatusNotFound
		case "api.github.com/repos/example/app":
			body = `{"default_branch":"main"}`
		case "api.github.com/repos/example/app/git/trees/" + sha:
			body = string(listing)
		case "codeload.github.com/example/app/tar.gz/" + sha:
			body = string(archive)
		default:
			var ok bool
			body, ok = apps[strings.TrimPrefix(path, "raw.githubusercontent.com/example/app/"+sha+"/")]
			if !ok {
				t.Fatalf("unexpected lookup: %s", req.URL)
			}
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	// Get the reviewed digest from the same application in local discovery.
	files := tree{}
	for name, content := range apps {
		files[name] = regularFile([]byte(content))
	}
	discovery := localDiscovery(t, "ruby", "example-gem", releaseCheckout(t, files))
	if len(discovery.Consumers) != 2 || discovery.Consumers[1].Workdir != "apps/web" {
		t.Fatal(discovery)
	}
	digest := discovery.Consumers[1].ConfigSHA256
	args := []string{"check", "example/app", "--consumer-sha", sha, "--expect-config", digest}
	t.Setenv("GITHUB_TOKEN", "")
	code, out, _ := runDownstreamWithClient(t, client, args...)
	if code != 2 || !strings.Contains(out, "--allow-setup") || !strings.Contains(out, "apps/web") {
		t.Fatalf("public proposal: %d %s", code, out)
	}
	t.Setenv("GITHUB_TOKEN", "expired-test-token")
	resolveDownstreamEnv = func(context.Context, string, *downstreamConfig, string) (environment, error) {
		return environment{}, nil
	}
	executed := false
	executeDownstreamRun = func(run *downstreamRun, _ context.Context, _ downstreamOptions, target downstreamTarget, _ *downstreamProducer, _ environment) error {
		executed = true
		if target.Config.Workdir != "apps/web" || target.Manifest != digest || target.Digest == "" {
			t.Fatalf("wrong application after archive verification: %+v", target)
		}
		run.Attempts = []downstreamAttempt{{Side: "base", Status: "pass", Passed: 1}, {Side: "candidate", Status: "pass", Passed: 1}}
		return nil
	}
	code, out, _ = runDownstreamWithClient(t, client, append(args, "--allow-setup")...)
	if code != 0 || !executed {
		t.Fatalf("public recheck: %d %s", code, out)
	}
}

func TestDiscoverPublicUnreadableMaintainedConfigBlocksInference(t *testing.T) {
	sha := strings.Repeat("e", 40)
	h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/code":
			fmt.Fprint(w, `{"items":[{"path":"Gemfile","repository":{"full_name":"example/app"}}]}`)
		case "/search/repositories":
			fmt.Fprint(w, `{"items":[]}`)
		case "/repos/example/app":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/example/app/commits/main":
			fmt.Fprint(w, sha)
		case "/repos/example/app/git/trees/" + sha:
			fmt.Fprint(w, `{"tree":[{"path":"Gemfile","type":"blob"},{"path":"Gemfile.lock","type":"blob"},{"path":"test/app_test.rb","type":"blob"},{"path":".commitkin.yml","type":"blob"}]}`)
		case "/example/app/" + sha + "/.commitkin.yml":
			w.WriteHeader(http.StatusNotFound)
		case "/example/app/" + sha + "/Gemfile", "/example/app/" + sha + "/Gemfile.lock":
			_, _ = w.Write(rubyAppFiles()[filepath.Base(r.URL.Path)].data)
		default:
			t.Errorf("unexpected lookup: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	report, err := executeAutoDiscover(t.Context(), h.Client, autoDiscoverOptions{eco: "ruby", pkg: "example-gem", github: true, limit: 1}, h)
	if err != nil || report.Verdict != "partial" || report.Summary.Insufficient != 1 || !strings.Contains(report.Sources[0].Error, "404") {
		t.Fatalf("missing inspection gap: %+v %v", report, err)
	}
	c := report.Consumers[0]
	if !c.Dependency.Found || c.ConfigSource != "manifest" || c.Config != nil || c.ConfigSHA256 != "" || c.suggestedCheck() != "" {
		t.Fatalf("inferred despite listed configuration: %+v", c)
	}
}

func TestDiscoverInterruptedScanRetainsEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sha := strings.Repeat("f", 40)
	var lookups, configReads atomic.Int32
	h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/repositories":
			fmt.Fprint(w, `{"items":[{"full_name":"example/app"},{"full_name":"example/interrupted"}]}`)
		case "/repos/example/app/commits/HEAD":
			lookups.Add(1)
			fmt.Fprint(w, sha)
		case "/repos/example/app":
			fmt.Fprint(w, `{"full_name":"example/app"}`)
		case "/repos/example/app/git/trees/" + sha:
			fmt.Fprint(w, `{"tree":[{"path":".commitkin.yml","type":"blob"},{"path":"Gemfile","type":"blob"}]}`)
		case "/example/app/" + sha + "/.commitkin.yml":
			configReads.Add(1)
			fmt.Fprint(w, "version: 1\necosystem: ruby\nsetup: [bundle install]\ndependencies:\n  example-gem: bundle exec ruby -Itest test/app_test.rb\n")
		case "/example/app/" + sha + "/Gemfile":
			fmt.Fprint(w, "gem 'example-gem'\n")
		case "/repos/example/interrupted/commits/HEAD":
			cancel()
		default:
			t.Errorf("unexpected lookup: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	h.GitHubToken = ""
	report, err := executeAutoDiscover(ctx, h.Client, autoDiscoverOptions{eco: "ruby", pkg: "example-gem", github: true}, h)
	if err != context.Canceled || report.Verdict != "incomplete" || report.Summary.Configured != 1 || report.Consumers[0].Revision != sha || lookups.Load() != 1 || configReads.Load() != 1 {
		t.Fatalf("interrupted scan: %+v %v, %d commit lookups, %d config reads", report, err, lookups.Load(), configReads.Load())
	}
}

func TestDiscoverRegistryMatchesPublishedPackageInMonorepo(t *testing.T) {
	sha := strings.Repeat("c", 40)
	h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/registries/pypi.org/packages/example-lib/dependent_packages":
			fmt.Fprint(w, `[{"name":"pkg-b","latest_release_number":"2.1","repository_url":"https://github.com/example/mono"},
				{"name":"missing","repository_url":"https://github.com/example/mono"}]`)
		case "/repos/example/mono":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/example/mono/commits/main":
			fmt.Fprint(w, sha)
		case "/repos/example/mono/git/trees/" + sha:
			fmt.Fprint(w, `{"tree":[{"path":"a/pyproject.toml","type":"blob"},{"path":"a/test_unit.py","type":"blob"},
				{"path":"b/pyproject.toml","type":"blob"},{"path":"b/test_unit.py","type":"blob"}]}`)
		case "/example/mono/" + sha + "/a/pyproject.toml":
			fmt.Fprint(w, "[project]\nname='pkg-a'\ndependencies=['example-lib==1']\n")
		case "/example/mono/" + sha + "/b/pyproject.toml":
			fmt.Fprint(w, "[project]\nname='Pkg_B'\ndependencies=['example-lib==2']\n")
		default:
			t.Errorf("unexpected lookup: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	report, err := executeAutoDiscover(t.Context(), h.Client, autoDiscoverOptions{eco: "python", pkg: "example-lib", registry: true}, h)
	if err != nil || len(report.Consumers) != 2 || report.Sources[0].Matched != 1 {
		t.Fatalf("unexpected registry matches: %+v %v", report, err)
	}
	match, missing := report.Consumers[0], report.Consumers[1]
	if match.PackageName != "pkg-b" || match.PackageVersion != "2.1" || match.Workdir != "b" || match.Config == nil ||
		match.Config.Workdir != "b" || match.Dependency.Requirement != "==2" || match.ConfigSHA256 == "" {
		t.Fatalf("release attached to wrong application: %+v", match)
	}
	if missing.PackageName != "missing" || missing.Status != "insufficient" || missing.Dependency.Found ||
		missing.ConfigSHA256 != "" || missing.TestCommand != "" || len(missing.Gaps) == 0 {
		t.Fatalf("unresolved release inherited application evidence: %+v", missing)
	}
}

func TestDiscoverRegistryPaginationAndCachedTotals(t *testing.T) {
	h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 || page > 4 || r.URL.Query().Get("per_page") != "25" {
			t.Errorf("unexpected page %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Total-Count", "99")
		var packages []map[string]string
		for i := (page - 1) * 25; i < min(page*25, 99); i++ {
			packages = append(packages, map[string]string{"name": fmt.Sprintf("consumer-%d", i)})
		}
		_ = json.NewEncoder(w).Encode(packages)
	})
	h.CacheDir, h.NoCache = t.TempDir(), false
	for _, tc := range []struct{ budget, requests, inspected int }{
		{50, 2, 50}, {50, 0, 50}, {100, 2, 99}, {100, 0, 99},
	} {
		report, err := executeAutoDiscover(t.Context(), h.Client, autoDiscoverOptions{
			eco: "npm", pkg: "example-lib", registry: true, limit: 10, inspectLimit: tc.budget,
		}, h)
		if err != nil || len(report.Consumers) != 10 || report.Summary.UniqueConsumers != tc.inspected {
			t.Fatalf("unexpected result for %+v: %+v %v", tc, report, err)
		}
		src := report.Sources[0]
		if src.Candidates != 99 || src.Inspected != tc.inspected || src.APIRequests != tc.requests || src.Incomplete != (tc.inspected < 99) {
			t.Fatalf("unexpected coverage for %+v: %+v", tc, src)
		}
	}
}

func TestDiscoverCratesInspectionBudgetAndMetadataFailures(t *testing.T) {
	h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/crates/example-lib/reverse_dependencies":
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page != 1 && page != 2 {
				t.Errorf("unexpected page %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var deps, versions []map[string]any
			for id := (page - 1) * 50; id < page*50; id++ {
				deps = append(deps, map[string]any{"version_id": id, "req": "^1"})
				versions = append(versions, map[string]any{"id": id, "crate": fmt.Sprintf("consumer-%d", id), "num": "2.0.0"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"dependencies": deps, "versions": versions, "meta": map[string]int{"total": 123}})
		case "/api/v1/crates/consumer-0":
			w.WriteHeader(http.StatusInternalServerError)
		case "/api/v1/crates/consumer-1":
			fmt.Fprint(w, "{")
		case "/api/v1/crates/consumer-2":
			panic(http.ErrAbortHandler)
		case "/api/v1/crates/consumer-3":
			fmt.Fprint(w, `{"crate":null}`)
		default:
			fmt.Fprint(w, `{"crate":{"downloads":42}}`)
		}
	})
	res := registryProviderForEcosystem("rust").Discover(t.Context(), h, "example-lib", "", 100)
	src := res.Summary
	if src.Status != "partial" || !src.Incomplete || src.Candidates != 123 || src.Inspected != 100 ||
		!strings.Contains(src.Error, "HTTP 500") || len(res.Consumers) != 100 {
		t.Fatalf("missing inspection gaps or truncated budget: %+v consumers=%d", src, len(res.Consumers))
	}
	for _, c := range res.Consumers[:4] {
		if c.Status != "insufficient" || c.PackageVersion != "2.0.0" || c.Dependency.Requirement != "^1" ||
			len(c.Gaps) != 1 || !strings.Contains(c.Gaps[0], c.PackageName) {
			t.Fatalf("missing crate metadata gap: %+v", c)
		}
	}
}

func TestDiscoverRegistryKeepsInspectedPageAfterNextPageFails(t *testing.T) {
	h := discoveryTestHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("Total-Count", "99")
			fmt.Fprint(w, `[{"name":"example-invoices"}]`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	result := registryProviderForEcosystem("npm").Discover(t.Context(), h, "example-lib", "", 50)
	src := result.Summary
	if src.Status != "partial" || !src.Incomplete || src.Candidates != 99 || src.Inspected != 1 ||
		!strings.Contains(src.Error, "503") || len(result.Consumers) != 1 || result.Consumers[0].PackageName != "example-invoices" {
		t.Fatalf("lost earlier registry results: %+v", result)
	}
}

func TestDiscoverCratesIOAndEcosysteMsProviders(t *testing.T) {
	shaRust := strings.Repeat("a", 40)
	shaPy := strings.Repeat("b", 40)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/crates/example-crate/reverse_dependencies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dependencies": []map[string]any{{"version_id": 10, "req": "^1.0", "kind": "normal"}},
				"versions":     []map[string]any{{"id": 10, "crate": "consumer-crate", "num": "0.4.0", "downloads": 9000, "yanked": false}},
				"meta":         map[string]int{"total": 1},
			})
		case "/api/v1/crates/consumer-crate":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"crate": map[string]any{"repository": "https://github.com/example/rust-app", "downloads": 9000},
			})
		case "/api/v1/registries/pypi.org/packages/example-lib/dependent_packages":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"name":                  "py-consumer",
				"latest_release_number": "1.2.0",
				"repository_url":        "https://github.com/example/py-app",
				"downloads":             4000,
			}})
		case "/repos/example/rust-app":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/rust-app", "default_branch": "main", "stargazers_count": 30})
		case "/repos/example/rust-app/commits/main":
			fmt.Fprint(w, shaRust)
		case "/repos/example/rust-app/git/trees/" + shaRust:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{
				{"path": "Cargo.toml", "type": "blob"},
				{"path": "Cargo.lock", "type": "blob"},
				{"path": "tests/basic.rs", "type": "blob"},
			}})
		case "/example/rust-app/" + shaRust + "/Cargo.toml":
			fmt.Fprint(w, "[package]\nname = \"consumer-crate\"\nversion = \"0.4.0\"\n[dependencies]\nexample-crate = \"^1.0\"\n")
		case "/example/rust-app/" + shaRust + "/Cargo.lock":
			fmt.Fprint(w, "version = 3\n[[package]]\nname = \"example-crate\"\nversion = \"1.0.2\"\n")
		case "/repos/example/py-app":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "example/py-app", "default_branch": "main", "stargazers_count": 15})
		case "/repos/example/py-app/commits/main":
			fmt.Fprint(w, shaPy)
		case "/repos/example/py-app/git/trees/" + shaPy:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{
				{"path": "pyproject.toml", "type": "blob"},
				{"path": "tests/test_app.py", "type": "blob"},
			}})
		case "/example/py-app/" + shaPy + "/pyproject.toml":
			fmt.Fprint(w, "[project]\nname = \"py-consumer\"\ndependencies = [\"example-lib>=1.0\"]\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h := newDiscoveryHTTPClient(srv.Client(), "test-token", "", true)
	h.CratesIOBase, h.EcosysteMsBase, h.GitHubBase, h.GitHubRawBase = srv.URL, srv.URL, srv.URL, srv.URL
	h.AllowInsecureTestHosts = true
	h.CratesIOMinSpacing = 0

	rustReport, err := executeAutoDiscover(t.Context(), srv.Client(), autoDiscoverOptions{eco: "rust", pkg: "example-crate", registry: true, limit: 10}, h)
	if err != nil || len(rustReport.Consumers) != 1 || rustReport.Consumers[0].Repository != "example/rust-app" ||
		rustReport.Consumers[0].Status != "inferred" || !slices.Equal(rustReport.Consumers[0].Sources, []string{"crates_io"}) {
		t.Fatalf("unexpected crates.io discovery result: err=%v report=%+v", err, rustReport)
	}

	pyReport, err := executeAutoDiscover(t.Context(), srv.Client(), autoDiscoverOptions{eco: "python", pkg: "example-lib", registry: true, limit: 10}, h)
	if err != nil || len(pyReport.Consumers) != 1 || pyReport.Consumers[0].Repository != "example/py-app" ||
		pyReport.Consumers[0].Status != "inferred" || !slices.Equal(pyReport.Consumers[0].Sources, []string{"ecosystems"}) {
		t.Fatalf("unexpected ecosyste.ms discovery result: err=%v report=%+v", err, pyReport)
	}

	// Verify inline status reason formatting.
	if got := consumerStatusLabel(discoveredConsumer{Status: "unsupported", Unsupported: "no Gemfile.lock found; frozen bundle is required"}); got != "Unsupported (no Gemfile.lock)" {
		t.Fatalf("unexpected inline unsupported label: %q", got)
	}
	if got := consumerStatusLabel(discoveredConsumer{Status: "insufficient", Gaps: []string{"repository is archived"}}); got != "Insufficient (archived)" {
		t.Fatalf("unexpected inline insufficient label: %q", got)
	}
	if got := consumerStatusLabel(discoveredConsumer{Status: "inferred", ConfigSource: "ci"}); got != "Setup inferred (CI)" {
		t.Fatalf("unexpected inline CI label: %q", got)
	}
}
