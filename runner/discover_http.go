package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultRubyGemsBase     = "https://rubygems.org"
	defaultCratesIOBase     = "https://crates.io"
	defaultEcosysteMsBase   = "https://packages.ecosyste.ms"
	defaultGitHubRawBase    = "https://raw.githubusercontent.com"
	discoverHTTPTimeout     = 20 * time.Second
	discoverAPIBodyLimit    = 4 << 20
	discoverRawBodyLimit    = 256 << 10
	discoverCacheSearchTTL  = 6 * time.Hour
	discoverCacheRepoTTL    = 1 * time.Hour
	discoverRubyGemsSpacing = 120 * time.Millisecond
	discoverCratesIOSpacing = time.Second
)

var discoverAllowedHosts = map[string]bool{
	"rubygems.org":              true,
	"api.github.com":            true,
	"raw.githubusercontent.com": true,
	"crates.io":                 true,
	"api.deps.dev":              true,
	"packagist.org":             true,
	"packages.ecosyste.ms":      true,
}

type rateLimitError struct {
	Source     string
	StatusCode int
	RetryAfter time.Duration
	Message    string
}

func (e *rateLimitError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("%s rate limited (HTTP %d)", e.Source, e.StatusCode)
}

type discoverCacheEntry struct {
	StatusCode int               `json:"status_code"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       []byte            `json:"body,omitempty"`
	FinalURL   string            `json:"final_url,omitempty"`
	FetchedAt  int64             `json:"fetched_at"`
}

type discoveryHTTPClient struct {
	Client                 *http.Client
	RubyGemsBase           string
	CratesIOBase           string
	EcosysteMsBase         string
	GitHubBase             string
	GitHubRawBase          string
	GitHubToken            string
	CacheDir               string
	NoCache                bool
	AllowInsecureTestHosts bool
	RubyGemsMinSpacing     time.Duration
	CratesIOMinSpacing     time.Duration

	mu               sync.Mutex
	rubyGemsLastReq  time.Time
	cratesIOLastReq  time.Time
	githubSearchLast time.Time
	sourceRequests   map[string]*atomic.Int64
	sourceCacheHits  map[string]*atomic.Int64
}

func newDiscoveryHTTPClient(client *http.Client, token, cacheDir string, noCache bool) *discoveryHTTPClient {
	if client == nil {
		client = &http.Client{
			Timeout:       discoverHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &discoveryHTTPClient{
		Client:             client,
		RubyGemsBase:       defaultRubyGemsBase,
		CratesIOBase:       defaultCratesIOBase,
		EcosysteMsBase:     defaultEcosysteMsBase,
		GitHubBase:         defaultGitHubAPIBase,
		GitHubRawBase:      defaultGitHubRawBase,
		GitHubToken:        token,
		CacheDir:           cacheDir,
		NoCache:            noCache,
		RubyGemsMinSpacing: discoverRubyGemsSpacing,
		CratesIOMinSpacing: discoverCratesIOSpacing,
		sourceRequests:     map[string]*atomic.Int64{},
		sourceCacheHits:    map[string]*atomic.Int64{},
	}
}

func defaultDiscoverCacheDir() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "commitkin", "discovery")
}

func (c *discoveryHTTPClient) withDefaults() *discoveryHTTPClient {
	if c.RubyGemsBase == "" {
		c.RubyGemsBase = defaultRubyGemsBase
	}
	if c.CratesIOBase == "" {
		c.CratesIOBase = defaultCratesIOBase
	}
	if c.EcosysteMsBase == "" {
		c.EcosysteMsBase = defaultEcosysteMsBase
	}
	if c.GitHubBase == "" {
		c.GitHubBase = defaultGitHubAPIBase
	}
	if c.GitHubRawBase == "" {
		c.GitHubRawBase = defaultGitHubRawBase
	}
	if c.Client == nil {
		c.Client = &http.Client{
			Timeout:       discoverHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if c.sourceRequests == nil {
		c.sourceRequests = map[string]*atomic.Int64{}
	}
	if c.sourceCacheHits == nil {
		c.sourceCacheHits = map[string]*atomic.Int64{}
	}
	return c
}

func (c *discoveryHTTPClient) counter(m map[string]*atomic.Int64, key string) *atomic.Int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctr := m[key]
	if ctr == nil {
		ctr = &atomic.Int64{}
		m[key] = ctr
	}
	return ctr
}

func (c *discoveryHTTPClient) requestCount(source string) int {
	c.mu.Lock()
	ctr := c.sourceRequests[source]
	c.mu.Unlock()
	if ctr == nil {
		return 0
	}
	return int(ctr.Load())
}

func (c *discoveryHTTPClient) allowedHost(u *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Host)
	hostname := strings.ToLower(u.Hostname())
	if !c.AllowInsecureTestHosts && u.Scheme != "https" {
		return false
	}
	if discoverAllowedHosts[hostname] || discoverAllowedHosts[host] {
		return true
	}
	if c.AllowInsecureTestHosts {
		for _, base := range []string{c.RubyGemsBase, c.CratesIOBase, c.EcosysteMsBase, c.GitHubBase, c.GitHubRawBase} {
			if parsed, err := url.Parse(base); err == nil && strings.EqualFold(parsed.Host, u.Host) {
				return true
			}
		}
	}
	return false
}

func (c *discoveryHTTPClient) paceRubyGems(ctx context.Context) error {
	spacing := c.RubyGemsMinSpacing
	if spacing <= 0 {
		return nil
	}
	c.mu.Lock()
	wait := time.Until(c.rubyGemsLastReq.Add(spacing))
	if wait <= 0 {
		c.rubyGemsLastReq = time.Now()
		c.mu.Unlock()
		return nil
	}
	c.rubyGemsLastReq = c.rubyGemsLastReq.Add(spacing)
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

func (c *discoveryHTTPClient) paceCratesIO(ctx context.Context) error {
	spacing := c.CratesIOMinSpacing
	if spacing <= 0 {
		return nil
	}
	c.mu.Lock()
	wait := time.Until(c.cratesIOLastReq.Add(spacing))
	if wait <= 0 {
		c.cratesIOLastReq = time.Now()
		c.mu.Unlock()
		return nil
	}
	c.cratesIOLastReq = c.cratesIOLastReq.Add(spacing)
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

func (c *discoveryHTTPClient) cacheKey(source, rawURL string) string {
	h := sha256.Sum256([]byte(source + "\x00" + rawURL))
	return hex.EncodeToString(h[:16])
}

func (c *discoveryHTTPClient) cacheRead(key string, ttl time.Duration) (discoverCacheEntry, bool) {
	var zero discoverCacheEntry
	if c.NoCache || c.CacheDir == "" || ttl <= 0 {
		return zero, false
	}
	p := filepath.Join(c.CacheDir, key+".json")
	data, err := os.ReadFile(p)
	if err != nil {
		return zero, false
	}
	var entry discoverCacheEntry
	if json.Unmarshal(data, &entry) != nil {
		return zero, false
	}
	if time.Since(time.Unix(entry.FetchedAt, 0)) > ttl {
		return zero, false
	}
	return entry, true
}

func (c *discoveryHTTPClient) cacheWrite(key string, entry discoverCacheEntry) {
	if c.NoCache || c.CacheDir == "" {
		return
	}
	if err := os.MkdirAll(c.CacheDir, 0o700); err != nil {
		return
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(c.CacheDir, ".disc-*")
	if err != nil {
		return
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return
	}
	_ = os.Chmod(name, 0o600)
	_ = os.Rename(name, filepath.Join(c.CacheDir, key+".json"))
}

func (c *discoveryHTTPClient) isGitHubAPIHost(u *url.URL) bool {
	if u == nil {
		return false
	}
	if strings.EqualFold(u.Hostname(), "api.github.com") {
		return true
	}
	if c.AllowInsecureTestHosts {
		if parsed, err := url.Parse(c.GitHubBase); err == nil && strings.EqualFold(parsed.Host, u.Host) {
			return true
		}
	}
	return false
}

func (c *discoveryHTTPClient) get(ctx context.Context, source, rawURL string, extraHeaders map[string]string, maxBytes int64, cacheTTL time.Duration) (int, http.Header, []byte, string, error) {
	c.withDefaults()
	cacheKey := c.cacheKey(source, rawURL)
	if cached, ok := c.cacheRead(cacheKey, cacheTTL); ok {
		c.counter(c.sourceCacheHits, source).Add(1)
		h := http.Header{}
		for k, v := range cached.Headers {
			h.Set(k, v)
		}
		return cached.StatusCode, h, cached.Body, cached.FinalURL, nil
	}

	curURL := rawURL
	for redirects := 0; redirects <= 2; redirects++ {
		parsed, err := url.Parse(curURL)
		if err != nil || !c.allowedHost(parsed) {
			return 0, nil, nil, "", fmt.Errorf("disallowed discovery host for %q", curURL)
		}
		if strings.EqualFold(parsed.Hostname(), "rubygems.org") {
			if err := c.paceRubyGems(ctx); err != nil {
				return 0, nil, nil, "", err
			}
		} else if strings.EqualFold(parsed.Hostname(), "crates.io") {
			if err := c.paceCratesIO(ctx); err != nil {
				return 0, nil, nil, "", err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, curURL, nil)
		if err != nil {
			return 0, nil, nil, "", err
		}
		req.Header.Set("User-Agent", "commitkin/"+version+" (+https://github.com/commitkin/commitkin)")
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		if c.GitHubToken != "" && c.isGitHubAPIHost(parsed) {
			req.Header.Set("Authorization", "Bearer "+c.GitHubToken)
		}

		c.counter(c.sourceRequests, source).Add(1)
		resp, err := c.Client.Do(req)
		if err != nil {
			return 0, nil, nil, "", err
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			if loc == "" {
				return resp.StatusCode, resp.Header, nil, curURL, nil
			}
			next, err := parsed.Parse(loc)
			if err != nil || !c.allowedHost(next) {
				return 0, nil, nil, "", fmt.Errorf("disallowed redirect target %q", loc)
			}
			curURL = next.String()
			continue
		}
		if maxBytes <= 0 {
			maxBytes = discoverAPIBodyLimit
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		resp.Body.Close()
		if readErr != nil {
			return resp.StatusCode, resp.Header, nil, curURL, readErr
		}
		if int64(len(body)) > maxBytes {
			return resp.StatusCode, resp.Header, nil, curURL, fmt.Errorf("response from %s exceeded %d bytes", parsed.Host, maxBytes)
		}

		if resp.StatusCode == http.StatusTooManyRequests ||
			(resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "")) {
			retryAfter := parseRetryAfterHeader(resp.Header)
			msg := fmt.Sprintf("%s rate limited (HTTP %d)", parsed.Host, resp.StatusCode)
			if c.isGitHubAPIHost(parsed) && c.GitHubToken == "" {
				msg += " (unauthenticated GitHub API limit is 60 req/hr; set GITHUB_TOKEN or run gh auth login)"
			}
			return resp.StatusCode, resp.Header, body, curURL, &rateLimitError{
				Source:     source,
				StatusCode: resp.StatusCode,
				RetryAfter: retryAfter,
				Message:    msg,
			}
		}

		if cacheTTL > 0 && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound) {
			savedHeaders := map[string]string{}
			for _, k := range []string{"Content-Type", "Total-Count", "X-RateLimit-Remaining", "X-RateLimit-Reset"} {
				if v := resp.Header.Get(k); v != "" {
					savedHeaders[k] = v
				}
			}
			c.cacheWrite(cacheKey, discoverCacheEntry{
				StatusCode: resp.StatusCode,
				Headers:    savedHeaders,
				Body:       body,
				FinalURL:   curURL,
				FetchedAt:  time.Now().Unix(),
			})
		}
		return resp.StatusCode, resp.Header, body, curURL, nil
	}
	return 0, nil, nil, curURL, errors.New("too many redirects")
}

func parseRetryAfterHeader(h http.Header) time.Duration {
	if raw := strings.TrimSpace(h.Get("Retry-After")); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	if raw := strings.TrimSpace(h.Get("X-RateLimit-Reset")); raw != "" {
		if ts, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if d := time.Until(time.Unix(ts, 0)); d > 0 {
				return d
			}
		}
	}
	return 0
}

var lookupGHToken = defaultLookupGHToken

func defaultLookupGHToken(ctx context.Context) string {
	seen := map[string]bool{}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "gh")
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		out, err := exec.CommandContext(tctx, candidate, "auth", "token").Output()
		cancel()
		if err == nil {
			if tok := strings.TrimSpace(string(out)); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func resolveGitHubToken(ctx context.Context) (string, string) {
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		return tok, "GITHUB_TOKEN"
	}
	if tok := strings.TrimSpace(os.Getenv("GH_TOKEN")); tok != "" {
		return tok, "GH_TOKEN"
	}
	if tok := strings.TrimSpace(lookupGHToken(ctx)); tok != "" {
		return tok, "gh"
	}
	return "", ""
}
