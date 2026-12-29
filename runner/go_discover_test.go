package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestGoZip(t *testing.T, prefix string, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		hdr := &zip.FileHeader{
			Name:   prefix + name,
			Method: zip.Deflate,
		}
		if strings.HasSuffix(name, ".bin") {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func serveBytesWithRange(data []byte, rangeReqs *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			return
		}
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
		if rangeReqs != nil {
			rangeReqs.Add(1)
		}
		spec := strings.TrimPrefix(rng, "bytes=")
		loStr, hiStr, ok := strings.Cut(spec, "-")
		if !ok {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		lo, _ := strconv.Atoi(loStr)
		hi, _ := strconv.Atoi(hiStr)
		if lo < 0 || hi >= len(data) || lo > hi {
			http.Error(w, "range bounds", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		chunk := data[lo : hi+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", lo, hi, len(data)))
		w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(chunk)
	}
}

func TestGoRangeZipLargeArchiveSkipsNonGoPayload(t *testing.T) {
	modPath := "github.com/acme/largeapp"
	ver := "v1.2.3"
	prefix := modPath + "@" + ver + "/"
	// 2.6 MiB stored binary blob pushes total ZIP past the 2 MiB full-GET threshold,
	// proving Range-CD inspection succeeds without downloading the large asset.
	bigBlob := bytes.Repeat([]byte{0x42}, 2600*1024)
	zipData := buildTestGoZip(t, prefix, map[string][]byte{
		"go.mod":                   []byte("module github.com/acme/largeapp\n\ngo 1.24\n\nrequire github.com/spf13/cobra v1.8.0\n"),
		"main.go":                  []byte("package main\n\nimport \"github.com/spf13/cobra\"\n\nfunc main() { _ = &cobra.Command{} }\n"),
		"vendor/dep/dep.go":        []byte("package dep\n"),
		"testdata/sample.go":       []byte("package testdata\n"),
		"nested/go.mod":            []byte("module github.com/acme/largeapp/nested\n"),
		"nested/sub.go":            []byte("package nested\n"),
		"assets/huge_fixture.bin":  bigBlob,
		".hidden/ignored.go":       []byte("package ignored\n"),
		"_scratch/also_ignored.go": []byte("package alsoignored\n"),
	})
	if len(zipData) <= goRangeFullGetThreshold {
		t.Fatalf("expected test ZIP > 2 MiB, got %d bytes", len(zipData))
	}

	var rangeReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/github.com/acme/largeapp/@v/v1.2.3.zip" {
			serveBytesWithRange(zipData, &rangeReqs)(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cfg := goDiscoveryHTTPConfig{
		Client:                 srv.Client(),
		ProxyBase:              srv.URL,
		AllowInsecureTestHosts: true,
	}
	src, stats, err := fetchGoModuleSourcesRange(context.Background(), modPath, ver, cfg)
	if err != nil {
		t.Fatalf("fetchGoModuleSourcesRange failed: %v", err)
	}
	if !stats.UsedRangeCD {
		t.Fatalf("expected UsedRangeCD=true for >2 MiB archive, stats=%+v", stats)
	}
	if rangeReqs.Load() == 0 {
		t.Fatalf("expected HTTP Range requests to be issued")
	}
	if stats.BytesTransferred >= int64(len(zipData))/2 {
		t.Fatalf("expected Range transfer to skip large binary asset: transferred=%d total=%d", stats.BytesTransferred, len(zipData))
	}
	if src.Module != modPath {
		t.Fatalf("expected module %q, got %q", modPath, src.Module)
	}
	if _, ok := src.Files["main.go"]; !ok {
		t.Fatalf("expected main.go in extracted files, got %v", src.Files)
	}
	for _, excluded := range []string{"vendor/dep/dep.go", "testdata/sample.go", "nested/sub.go", ".hidden/ignored.go", "_scratch/also_ignored.go"} {
		if _, ok := src.Files[excluded]; ok {
			t.Fatalf("expected %s to be excluded from Go sources", excluded)
		}
	}
}

func TestGoRangeZipSmallArchiveUsesSingleGet(t *testing.T) {
	modPath := "github.com/acme/smallapp"
	ver := "v0.1.0"
	zipData := buildTestGoZip(t, modPath+"@"+ver+"/", map[string][]byte{
		"go.mod": []byte("module github.com/acme/smallapp\n\ngo 1.24\n"),
		"app.go": []byte("package smallapp\n"),
	})
	var rangeReqs atomic.Int32
	srv := httptest.NewServer(serveBytesWithRange(zipData, &rangeReqs))
	defer srv.Close()

	cfg := goDiscoveryHTTPConfig{
		Client:                 srv.Client(),
		ProxyBase:              srv.URL,
		AllowInsecureTestHosts: true,
	}
	src, stats, err := fetchGoModuleSourcesRange(context.Background(), modPath, ver, cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stats.UsedRangeCD || rangeReqs.Load() != 0 {
		t.Fatalf("expected small ZIP to use full GET, stats=%+v rangeReqs=%d", stats, rangeReqs.Load())
	}
	if _, ok := src.Files["app.go"]; !ok {
		t.Fatalf("expected app.go in small archive")
	}
}

func TestGoRangeZip64EOCDAndCDParsing(t *testing.T) {
	// Construct a synthetic ZIP64 EOCD record + locator + standard EOCD in a tail buffer.
	tail := make([]byte, 128)
	totalSize := int64(5_000_000_000)
	tailStart := totalSize - int64(len(tail))
	z64Off := tailStart + 10

	// ZIP64 EOCD at rel=10 (56 bytes)
	copy(tail[10:14], []byte("PK\x06\x06"))
	binary.LittleEndian.PutUint64(tail[10+40:10+48], 4096)        // cdSize
	binary.LittleEndian.PutUint64(tail[10+48:10+56], 4_500_000_0) // cdOffset

	// ZIP64 EOCD locator at rel=70 (20 bytes)
	copy(tail[70:74], []byte("PK\x06\x07"))
	binary.LittleEndian.PutUint64(tail[70+8:70+16], uint64(z64Off))

	// Standard EOCD at rel=96 (22 bytes) with 0xFFFFFFFF sentinels
	copy(tail[96:100], []byte("PK\x05\x06"))
	binary.LittleEndian.PutUint32(tail[96+12:96+16], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(tail[96+16:96+20], 0xFFFFFFFF)

	cdOff, cdSize, err := parseZipEOCDRange(tail, totalSize)
	if err != nil {
		t.Fatalf("parseZipEOCDRange ZIP64 failed: %v", err)
	}
	if cdOff != 4_500_000_0 || cdSize != 4096 {
		t.Fatalf("unexpected ZIP64 CD bounds: off=%d size=%d", cdOff, cdSize)
	}

	// Verify ZIP64 extra field decoding inside parseZipCentralDirectory.
	name := "mod@v1.0.0/main.go"
	extra := make([]byte, 4+24)
	binary.LittleEndian.PutUint16(extra[0:2], 0x0001)
	binary.LittleEndian.PutUint16(extra[2:4], 24)
	binary.LittleEndian.PutUint64(extra[4:12], 1234)
	binary.LittleEndian.PutUint64(extra[12:20], 567)
	binary.LittleEndian.PutUint64(extra[20:28], 4_300_000_000)

	cd := make([]byte, 46+len(name)+len(extra))
	copy(cd[0:4], []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint16(cd[10:12], zip.Deflate)
	binary.LittleEndian.PutUint32(cd[20:24], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(cd[24:28], 0xFFFFFFFF)
	binary.LittleEndian.PutUint16(cd[28:30], uint16(len(name)))
	binary.LittleEndian.PutUint16(cd[30:32], uint16(len(extra)))
	binary.LittleEndian.PutUint32(cd[42:46], 0xFFFFFFFF)
	copy(cd[46:], name)
	copy(cd[46+len(name):], extra)

	entries, err := parseZipCentralDirectory(cd)
	if err != nil {
		t.Fatalf("parseZipCentralDirectory ZIP64 failed: %v", err)
	}
	if len(entries) != 1 || entries[0].UncompSize != 1234 || entries[0].CompSize != 567 || entries[0].LocalHeaderOffset != 4_300_000_000 {
		t.Fatalf("unexpected ZIP64 entry: %+v", entries)
	}
}

func TestGoVanityResolutionAndSSRFValidation(t *testing.T) {
	// 1. Direct github.com path
	repo, src, err := resolveGoVanityRepo(context.Background(), "github.com/Spf13/Cobra/v2", "v2.0.0", goDiscoveryHTTPConfig{})
	if err != nil || repo != "spf13/cobra" || src != "github_path" {
		t.Fatalf("direct github path resolution failed: repo=%q src=%q err=%v", repo, src, err)
	}

	// 2. Proxy .info Origin.URL resolution
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/go.uber.org/zap/@v/v1.27.0.info" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Version": "v1.27.0",
				"Origin":  map[string]any{"VCS": "git", "URL": "https://github.com/uber-go/zap"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer proxySrv.Close()

	cfg := goDiscoveryHTTPConfig{
		Client:                 proxySrv.Client(),
		ProxyBase:              proxySrv.URL,
		AllowInsecureTestHosts: true,
	}
	repo, src, err = resolveGoVanityRepo(context.Background(), "go.uber.org/zap", "v1.27.0", cfg)
	if err != nil || repo != "uber-go/zap" || src != "proxy_origin" {
		t.Fatalf("proxy origin resolution failed: repo=%q src=%q err=%v", repo, src, err)
	}

	// 3. ?go-get=1 meta tag parser (both attribute orders & single quotes)
	html := `<html><head><meta content='k8s.io/client-go git https://github.com/kubernetes/client-go.git' name='go-import'></head></html>`
	if got := parseGoImportMeta("k8s.io/client-go", html); got != "kubernetes/client-go" {
		t.Fatalf("parseGoImportMeta got %q, want kubernetes/client-go", got)
	}

	// 4. SSRF IP & host checks
	blockedIPs := []string{
		"127.0.0.1", "10.0.0.1", "172.16.5.1", "192.168.1.10",
		"169.254.169.254", "100.64.0.5", "0.0.0.0", "::1", "fc00::1", "fe80::1",
	}
	for _, s := range blockedIPs {
		if isPublicIP(net.ParseIP(s)) {
			t.Fatalf("expected %s to be rejected by isPublicIP", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if !isPublicIP(net.ParseIP(s)) {
			t.Fatalf("expected %s to be accepted by isPublicIP", s)
		}
	}
	for _, badHost := range []string{"localhost", "foo.localhost", "169.254.169.254", "metadata.google.internal", "127.0.0.1", "example.com:8443", "nodot"} {
		if err := validateVanityHost(badHost); err == nil {
			t.Fatalf("expected validateVanityHost(%q) to fail", badHost)
		}
	}
	if err := validateVanityHost("go.uber.org"); err != nil {
		t.Fatalf("expected validateVanityHost(go.uber.org) to succeed: %v", err)
	}

	// 5. Disallowed redirect host is rejected
	badRedirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/payload", http.StatusFound)
	}))
	defer badRedirectSrv.Close()
	cfgBad := goDiscoveryHTTPConfig{
		Client:                 badRedirectSrv.Client(),
		ProxyBase:              badRedirectSrv.URL,
		AllowInsecureTestHosts: true,
	}
	if _, _, _, _, err := cfgBad.doAllowedRequest(context.Background(), http.MethodGet, badRedirectSrv.URL+"/x", nil, 1024); err == nil {
		t.Fatalf("expected redirect to disallowed host to fail")
	}
}

func TestGoPublicConsumerExtractionReusesASTTypesAnalyzer(t *testing.T) {
	producerMod := "example.com/mylib"
	producerSrc := &goModuleSource{
		Module: producerMod,
		Files: map[string]string{
			"lib.go": `package mylib
type Config struct {
	Timeout int
}
type Client struct{}
func New(cfg Config) *Client { return &Client{} }
func (c *Client) Do(name string) error { return nil }
func RegisterDefault() {}
`,
		},
	}
	consumerSrc := &goModuleSource{
		Module:   "github.com/acme/widget",
		Requires: 120, // > 100 requires: must NOT be hard-rejected!
		Files: map[string]string{
			"internal/helper/helper.go": `package helper
import "example.com/mylib"
var DefaultCfg = mylib.Config{Timeout: 5}
func init() { mylib.RegisterDefault() }
func Run() error {
	c := mylib.New(DefaultCfg)
	return c.Do("ok")
}
`,
			"app_test.go": `package widget
import (
	"testing"
	"github.com/acme/widget/internal/helper"
)
func TestWidgetRun(t *testing.T) {
	_ = helper.Run()
}
func TestUnrelated(t *testing.T) {}
`,
		},
	}

	usage := extractGoUpstreamUsage(producerMod, producerSrc, consumerSrc)
	if usage.SelfCopy {
		t.Fatalf("unexpected SelfCopy=true")
	}
	if usage.Requires != 120 {
		t.Fatalf("expected Requires=120, got %d", usage.Requires)
	}
	if usage.LinkedTests != 1 {
		t.Fatalf("expected LinkedTests=1, got %d", usage.LinkedTests)
	}
	wantSyms := []string{
		"example.com/mylib.Client.Do",
		"example.com/mylib.Config",
		"example.com/mylib.Config.Timeout",
		"example.com/mylib.New",
		"example.com/mylib.RegisterDefault",
	}
	symSet := map[string]bool{}
	for _, s := range usage.Symbols {
		symSet[s] = true
	}
	for _, w := range wantSyms {
		if !symSet[w] {
			t.Fatalf("expected extracted symbols to contain %q, got %v", w, usage.Symbols)
		}
	}
	if len(usage.TestNames) != 2 {
		t.Fatalf("expected 2 uncapped test names, got %v", usage.TestNames)
	}
}

func TestGoDeduplicateAndDiversitySelection(t *testing.T) {
	producerMod := "github.com/spf13/cobra"
	sharedTests := []string{"TestAlpha", "TestBeta", "TestGamma", "TestDelta", "TestEpsilon", "TestZeta"}

	candidates := []goPublicCandidate{
		// Producer self-copy must be rejected
		{
			Repository:      "mirror/cobra-copy",
			CanonicalModule: "github.com/spf13/cobra",
			Stars:           9999,
			Symbols:         []string{"github.com/spf13/cobra.Command"},
		},
		// Detached mirror with more stars than canonical owner -> canonical owner must win!
		{
			Repository:      "forker/mirror-cli",
			CanonicalModule: "github.com/owner/real-cli",
			Stars:           5000,
			Symbols:         []string{"github.com/spf13/cobra.Command.Execute"},
			TestNames:       sharedTests,
		},
		{
			Repository:      "owner/real-cli",
			CanonicalModule: "github.com/owner/real-cli",
			Stars:           400,
			Symbols:         []string{"github.com/spf13/cobra.Command.Execute", "github.com/spf13/cobra.Command.AddCommand"},
			TestNames:       sharedTests,
		},
		// Test-name Jaccard clone (>0.70 with >=5 tests) under a renamed module path -> must be dropped!
		{
			Repository:      "cloner/renamed-cli",
			CanonicalModule: "github.com/cloner/renamed-cli",
			Stars:           300,
			Symbols:         []string{"github.com/spf13/cobra.Command.Execute"},
			TestNames:       []string{"TestAlpha", "TestBeta", "TestGamma", "TestDelta", "TestEpsilon", "TestOther"},
		},
		// 5 lookalike high-star repos only calling Execute & AddCommand
		{
			Repository:      "big/lookalike-1",
			CanonicalModule: "github.com/big/lookalike-1",
			Stars:           2000,
			Symbols:         []string{"github.com/spf13/cobra.Command.Execute", "github.com/spf13/cobra.Command.AddCommand"},
		},
		{
			Repository:      "big/lookalike-2",
			CanonicalModule: "github.com/big/lookalike-2",
			Stars:           1900,
			Symbols:         []string{"github.com/spf13/cobra.Command.Execute", "github.com/spf13/cobra.Command.AddCommand"},
		},
		// Niche consumer with >100 requires covering distinct completion & doc symbols!
		{
			Repository:      "niche/doc-completer",
			CanonicalModule: "github.com/niche/doc-completer",
			Stars:           180,
			Requires:        140,
			LinkedTests:     12,
			Symbols: []string{
				"github.com/spf13/cobra.Command.GenBashCompletionV2",
				"github.com/spf13/cobra.Command.RegisterFlagCompletionFunc",
				"github.com/spf13/cobra/doc.GenMarkdownTree",
				"github.com/spf13/cobra/doc.GenManTree",
			},
		},
	}

	kept, dropped := deduplicatePublicGoConsumers(producerMod, candidates)
	if len(dropped) != 3 {
		t.Fatalf("expected 3 dropped (self-copy, duplicate module mirror, Jaccard clone), got %d: %+v", len(dropped), dropped)
	}
	dropReasons := map[string]string{}
	for _, d := range dropped {
		dropReasons[d.Repository] = d.DropReason
	}
	if dropReasons["mirror/cobra-copy"] != "producer_module_copy" {
		t.Fatalf("expected producer_module_copy, got %q", dropReasons["mirror/cobra-copy"])
	}
	if !strings.HasPrefix(dropReasons["forker/mirror-cli"], "duplicate_module:owner/real-cli") {
		t.Fatalf("expected canonical owner to beat mirror, got %q", dropReasons["forker/mirror-cli"])
	}
	if !strings.HasPrefix(dropReasons["cloner/renamed-cli"], "clone_jaccard:owner/real-cli:") {
		t.Fatalf("expected clone_jaccard drop, got %q", dropReasons["cloner/renamed-cli"])
	}

	selected := selectDiversePublicGoConsumers(kept, 2, nil)
	if len(selected) != 2 {
		t.Fatalf("expected 2 selected, got %d", len(selected))
	}
	// Diversity selector must pick niche/doc-completer in top 2 rather than two identical lookalikes!
	foundNiche := false
	for _, s := range selected {
		if s.Repository == "niche/doc-completer" {
			foundNiche = true
		}
		if s.AdmissionRank <= 0 || s.DiversityScore <= 0 || len(s.Reasons) == 0 {
			t.Fatalf("expected populated transparency metadata, got %+v", s)
		}
	}
	if !foundNiche {
		t.Fatalf("expected niche/doc-completer in top 2 diverse selection, got %+v", selected)
	}
}

func TestGoSymbolGapLookupCachesAndRespectsBounds(t *testing.T) {
	var searchCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/code":
			searchCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					// Producer owner -> excluded
					{"path": "cmd_test.go", "repository": map[string]any{"full_name": "spf13/other", "fork": false, "private": false}},
					// Fork -> excluded
					{"path": "cmd_test.go", "repository": map[string]any{"full_name": "fork/app", "fork": true, "private": false}},
					// Vendor -> excluded
					{"path": "vendor/a/b_test.go", "repository": map[string]any{"full_name": "vend/app", "fork": false, "private": false}},
					// Already enrolled -> excluded
					{"path": "pkg/run_test.go", "repository": map[string]any{"full_name": "already/enrolled", "fork": false, "private": false}},
					// Valid public test caller!
					{"path": "cli/exec_test.go", "repository": map[string]any{"full_name": "acme/cli-tool", "fork": false, "private": false}},
				},
			})
		case "/repos/acme/cli-tool":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"full_name":        "acme/cli-tool",
				"stargazers_count": 420,
				"archived":         false,
				"fork":             false,
				"private":          false,
				"default_branch":   "main",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "gap_cache.json")
	cache := newGoSymbolLookupCache(cachePath, time.Hour)
	cfg := goDiscoveryHTTPConfig{
		Client:                 srv.Client(),
		GitHubBase:             srv.URL,
		AllowInsecureTestHosts: true,
	}
	exclude := map[string]bool{"already/enrolled": true}
	syms := []string{"github.com/spf13/cobra.Command.ExecuteContext"}

	first := lookupGoSymbolGapCallers(context.Background(), "github.com/spf13/cobra", "spf13", syms, exclude, 3, cfg, cache)
	if len(first) != 1 || first[0].Repository != "acme/cli-tool" || !first[0].HasTestMatch || first[0].Stars != 420 {
		t.Fatalf("unexpected gap lookup result: %+v", first)
	}
	if searchCalls.Load() != 1 {
		t.Fatalf("expected 1 search call, got %d", searchCalls.Load())
	}

	// Second call using persisted cache must make 0 additional search API calls.
	cacheReloaded := newGoSymbolLookupCache(cachePath, time.Hour)
	second := lookupGoSymbolGapCallers(context.Background(), "github.com/spf13/cobra", "spf13", syms, exclude, 3, cfg, cacheReloaded)
	if len(second) != 1 || searchCalls.Load() != 1 {
		t.Fatalf("expected cached lookup with 0 extra API calls, got calls=%d results=%+v", searchCalls.Load(), second)
	}
}

func TestGoDiscoverAnalyzeStdinOffline(t *testing.T) {
	req := analyzeGoDiscoveryStdinRequest{
		ProducerModule: "example.com/lib",
		ProducerFiles: map[string]string{
			"lib.go": "package lib\nfunc Alpha() {}\nfunc Beta() {}\n",
		},
		Limit: 5,
		Candidates: []analyzeGoStdinCandidate{
			{
				Repository: "org/app-a",
				Version:    "v1.0.0",
				Stars:      150,
				Dependents: 10,
				GoMod:      "module github.com/org/app-a\n\ngo 1.24\n\nrequire example.com/lib v1.0.0\n",
				Files: map[string]string{
					"main.go":      "package main\nimport \"example.com/lib\"\nfunc Run() { lib.Alpha() }\n",
					"main_test.go": "package main\nimport \"testing\"\nfunc TestRun(t *testing.T) { Run() }\n",
				},
			},
			{
				Repository: "org/app-b",
				Version:    "v2.0.0",
				Stars:      90,
				GoMod:      "module github.com/org/app-b\n\ngo 1.24\n\nrequire example.com/lib v1.0.0\n",
				Files: map[string]string{
					"main.go": "package main\nimport \"example.com/lib\"\nfunc Run() { lib.Beta() }\n",
				},
			},
		},
	}
	payload, _ := json.Marshal(req)
	report := analyzeGoDiscoveryFromStdin(bytes.NewReader(payload))
	if report.Error != "" {
		t.Fatalf("unexpected error: %s", report.Error)
	}
	if len(report.Selected) != 2 {
		t.Fatalf("expected 2 selected consumers, got %d: %+v", len(report.Selected), report.Selected)
	}
	if report.Selected[0].AdmissionRank != 1 || report.Selected[1].AdmissionRank != 2 {
		t.Fatalf("expected sequential admission ranks, got %+v", report.Selected)
	}
}

func TestGoDiscoverEndToEndWithDepsDevRangeZipAndGapFill(t *testing.T) {
	producerMod := "example.org/mylib"
	producerZip := buildTestGoZip(t, producerMod+"@v1.0.0/", map[string][]byte{
		"go.mod": []byte("module example.org/mylib\n\ngo 1.24\n"),
		"lib.go": []byte("package mylib\nfunc Alpha() {}\nfunc RareFeature() {}\n"),
	})
	consumerGoMod := "module vanity.example/App/v2\n\ngo 1.24\n\nrequire example.org/mylib v1.0.0\n"
	consumerZip := buildTestGoZip(t, "vanity.example/App/v2@v2.5.0/", map[string][]byte{
		"go.mod":       []byte(consumerGoMod),
		"main.go":      []byte("package main\nimport \"example.org/mylib\"\nfunc Run() { mylib.Alpha() }\n"),
		"main_test.go": []byte("package main\nimport \"testing\"\nfunc TestRun(t *testing.T) { Run() }\n"),
	})

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/example.org/mylib/@latest":
			_ = json.NewEncoder(w).Encode(map[string]string{"Version": "v1.0.0"})
		case "/example.org/mylib/@v/v1.0.0.zip":
			serveBytesWithRange(producerZip, nil)(w, r)
		case "/vanity.example/!app/v2/@latest":
			_ = json.NewEncoder(w).Encode(map[string]string{"Version": "v2.5.0"})
		case "/vanity.example/!app/v2/@v/v2.5.0.info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Version": "v2.5.0",
				"Origin":  map[string]any{"URL": "https://github.com/acme/vanity-app"},
			})
		case "/vanity.example/!app/v2/@v/v2.5.0.zip":
			serveBytesWithRange(consumerZip, nil)(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer proxySrv.Close()

	depsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.EscapedPath()
		switch {
		case strings.Contains(raw, "/v3/systems/go/packages/") && strings.Contains(raw, "/versions/v2.5.0"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"relatedProjects": []map[string]any{
					{"projectKey": map[string]string{"id": "github.com/acme/vanity-app"}, "relationType": "SOURCE_REPO"},
				},
			})
		case strings.Contains(raw, "/v3/projects/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"starsCount": 320,
				"forksCount": 40,
				"scorecard":  map[string]any{"overallScore": 7.4},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer depsSrv.Close()

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/code":
			q := r.URL.Query().Get("q")
			if strings.Contains(q, "RareFeature") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{
						{"path": "rare_test.go", "repository": map[string]any{"full_name": "niche/rare-caller", "fork": false, "private": false}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"path": "v2/go.mod", "repository": map[string]any{"full_name": "acme/vanity-app", "fork": false, "private": false}},
				},
			})
		case "/repos/acme/vanity-app/contents/v2/go.mod":
			_, _ = w.Write([]byte(consumerGoMod))
		case "/repos/acme/vanity-app":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "acme/vanity-app", "stargazers_count": 320, "default_branch": "main"})
		case "/repos/niche/rare-caller":
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "niche/rare-caller", "stargazers_count": 85, "default_branch": "main"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	cfg := goDiscoveryHTTPConfig{
		Client:                 proxySrv.Client(),
		ProxyBase:              proxySrv.URL,
		DepsDevBase:            depsSrv.URL,
		GitHubBase:             ghSrv.URL,
		AllowInsecureTestHosts: true,
	}
	report := discoverPublicGoConsumers(
		context.Background(),
		producerMod,
		"example-owner",
		5,
		[]string{"example.org/mylib.RareFeature"},
		cfg,
	)
	if report.Error != "" {
		t.Fatalf("unexpected report error: %s", report.Error)
	}
	if len(report.Selected) != 1 || report.Selected[0].Repository != "acme/vanity-app" {
		t.Fatalf("expected acme/vanity-app selected via matched v2/go.mod module path, got %+v", report.Selected)
	}
	if report.Selected[0].CanonicalModule != "vanity.example/App/v2" || report.Selected[0].VanitySource != "proxy_origin" || report.Selected[0].Scorecard != 7.4 {
		t.Fatalf("expected canonical module vanity.example/App/v2, proxy_origin, and scorecard=7.4, got %+v", report.Selected[0])
	}
	if len(report.GapSuggestions) != 1 || report.GapSuggestions[0].Repository != "niche/rare-caller" {
		t.Fatalf("expected gap suggestion niche/rare-caller for uncovered RareFeature, got %+v", report.GapSuggestions)
	}
}

func TestGoSymbolGapLookupRateLimitAndUncoveredFilter(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	cfg := goDiscoveryHTTPConfig{
		Client:                 srv.Client(),
		GitHubBase:             srv.URL,
		AllowInsecureTestHosts: true,
	}
	got := lookupGoSymbolGapCallers(
		context.Background(),
		"example.com/lib",
		"owner",
		[]string{"example.com/lib.One", "example.com/lib.Two", "example.com/lib.Three"},
		nil,
		3,
		cfg,
		nil,
	)
	if len(got) != 0 {
		t.Fatalf("expected 0 results on rate limit, got %+v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected rate limit to stop immediately after 1 call, got %d", calls.Load())
	}

	diff := &goAPIDiff{
		Module: "example.com/lib",
		Changes: []goAPIChange{
			{Symbol: "example.com/lib.Covered", Kind: "func", Action: "changed"},
			{Symbol: "example.com/lib.Uncovered", Kind: "func", Action: "changed"},
			{Symbol: "example.com/lib.BrandNew", Kind: "func", Action: "added"},
		},
	}
	risks := []*goStaticRisk{
		{MatchedChanges: []string{"example.com/lib.Covered"}},
	}
	uncovered := collectUncoveredModifiedGoSymbols(diff, risks)
	if len(uncovered) != 1 || uncovered[0] != "example.com/lib.Uncovered" {
		t.Fatalf("expected only example.com/lib.Uncovered, got %v", uncovered)
	}
}
