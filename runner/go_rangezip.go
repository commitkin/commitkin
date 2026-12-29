package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

const (
	defaultGoProxyBase        = "https://proxy.golang.org"
	defaultDepsDevBase        = "https://api.deps.dev"
	defaultGitHubAPIBase      = "https://api.github.com"
	goDiscoverySourceCap      = 6 << 20    // 6 MiB uncompressed go.mod + *.go source cap
	goDiscoverySingleFileCap  = 1 << 20    // 1 MiB per single .go / go.mod file
	goRangeFullGetThreshold   = 2 << 20    // Full GET if total ZIP <= 2 MiB; else HTTP Range CD
	goRangeTailSize           = 65_536     // Last 64 KiB for ZIP EOCD lookup
	goRangeMergeGap           = 32 << 10   // Coalesce adjacent Range spans within 32 KiB
	goRangeMaxSpan            = 1536 << 10 // Cap single HTTP Range span at 1.5 MiB
	goRangeMaxCDEntries       = 50_000
	goRangeMaxCDBytes         = 16 << 20
	goRangeMaxNonRangeZIP     = 25 << 20
	goVanityMaxBodyBytes      = 32 << 10
	goRangeMaxRedirects       = 4
	goVanityMaxRedirects      = 2
	goDiscoveryDefaultTimeout = 15 * time.Second
	goVanityDefaultTimeout    = 6 * time.Second
)

var (
	goVersionPattern    = regexp.MustCompile(`^v[0-9A-Za-z.+~-]+$`)
	githubRepoURLRegexp = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
	githubPathRegexp    = regexp.MustCompile(`^github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:/.*)?$`)
	goImportMetaTagRe   = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	goImportAttrRe      = regexp.MustCompile(`(?is)([a-zA-Z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	contentRangeTotalRe = regexp.MustCompile(`/(\d+)$`)
	goProxyAllowedHosts = map[string]bool{
		"proxy.golang.org":       true,
		"storage.googleapis.com": true,
		"api.deps.dev":           true,
		"api.github.com":         true,
	}
)

type goDiscoveryHTTPConfig struct {
	Client                 *http.Client
	VanityClient           *http.Client
	ProxyBase              string
	DepsDevBase            string
	GitHubBase             string
	GitHubToken            string
	AllowInsecureTestHosts bool
}

func (c goDiscoveryHTTPConfig) withDefaults() goDiscoveryHTTPConfig {
	if c.ProxyBase == "" {
		c.ProxyBase = defaultGoProxyBase
	}
	if c.DepsDevBase == "" {
		c.DepsDevBase = defaultDepsDevBase
	}
	if c.GitHubBase == "" {
		c.GitHubBase = defaultGitHubAPIBase
	}
	if c.Client == nil {
		c.Client = &http.Client{
			Timeout:       goDiscoveryDefaultTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if c.VanityClient == nil {
		c.VanityClient = safeVanityHTTPClient(goVanityDefaultTimeout)
	}
	return c
}

func (c goDiscoveryHTTPConfig) allowedHosts() map[string]bool {
	hosts := make(map[string]bool, len(goProxyAllowedHosts)+3)
	for k := range goProxyAllowedHosts {
		hosts[k] = true
	}
	if c.AllowInsecureTestHosts {
		for _, base := range []string{c.ProxyBase, c.DepsDevBase, c.GitHubBase} {
			if u, err := url.Parse(base); err == nil && u.Host != "" {
				hosts[strings.ToLower(u.Host)] = true
			}
		}
	}
	return hosts
}

// isPublicIP returns true only for globally routable unicast IPs, rejecting loopback,
// private RFC1918/ULA, link-local (including cloud metadata 169.254.169.254), CGNAT,
// multicast, unspecified, and reserved ranges.
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() ||
		addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || addr.IsInterfaceLocalMulticast() {
		return false
	}
	// Reject CGNAT (100.64.0.0/10), benchmark (198.18.0.0/15), and IPv6 documentation/unique-local/mapped ranges.
	blocked := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("100::/64"),
	}
	for _, p := range blocked {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

func validateVanityHost(host string) error {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || strings.Contains(h, ":") || !strings.Contains(h, ".") {
		return errors.New("invalid vanity host")
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return errors.New("disallowed vanity host")
	}
	if net.ParseIP(h) != nil {
		return errors.New("IP literal disallowed for vanity host")
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return errors.New("malformed vanity host")
		}
		for _, r := range label {
			if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
				return errors.New("invalid character in vanity host")
			}
		}
	}
	return nil
}

func safePublicDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if port != "443" {
			return nil, fmt.Errorf("disallowed port %q for vanity fetch", port)
		}
		if err := validateVanityHost(host); err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("vanity DNS lookup failed for %s", host)
		}
		for _, ip := range ips {
			if !isPublicIP(ip) {
				return nil, fmt.Errorf("vanity host %s resolved to non-public IP", host)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
	}
}

func safeVanityHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 0}
	transport := &http.Transport{
		DialContext:           safePublicDialContext(dialer),
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func escapeGoModulePath(modPath string) (string, error) {
	if err := module.CheckPath(modPath); err != nil {
		return "", fmt.Errorf("invalid module path %q: %w", modPath, err)
	}
	return module.EscapePath(modPath)
}

func validateGoModuleVersion(ver string) error {
	if strings.Contains(ver, "/") || !goVersionPattern.MatchString(ver) {
		return fmt.Errorf("invalid module version %q", ver)
	}
	return nil
}

func buildGoProxyURL(baseURL, modPath, ver, suffix string) (string, error) {
	escapedMod, err := escapeGoModulePath(modPath)
	if err != nil {
		return "", err
	}
	base := strings.TrimRight(baseURL, "/")
	if suffix == "@latest" {
		return base + "/" + escapedMod + "/@latest", nil
	}
	if err := validateGoModuleVersion(ver); err != nil {
		return "", err
	}
	escapedVer, err := module.EscapeVersion(ver)
	if err != nil {
		return "", err
	}
	return base + "/" + escapedMod + "/@v/" + escapedVer + suffix, nil
}

func (c goDiscoveryHTTPConfig) validateAllowedURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("invalid URL")
	}
	if u.Scheme != "https" && !(c.AllowInsecureTestHosts && u.Scheme == "http") {
		return nil, fmt.Errorf("disallowed scheme %q", u.Scheme)
	}
	hosts := c.allowedHosts()
	if !hosts[strings.ToLower(u.Host)] && !hosts[strings.ToLower(u.Hostname())] {
		return nil, fmt.Errorf("disallowed host %q", u.Host)
	}
	return u, nil
}

func (c goDiscoveryHTTPConfig) doAllowedRequest(ctx context.Context, method, rawURL string, headers map[string]string, maxBody int64) (int, http.Header, []byte, string, error) {
	addr := rawURL
	for redirects := 0; redirects <= goRangeMaxRedirects; redirects++ {
		if _, err := c.validateAllowedURL(addr); err != nil {
			return 0, nil, nil, addr, err
		}
		req, err := http.NewRequestWithContext(ctx, method, addr, nil)
		if err != nil {
			return 0, nil, nil, addr, err
		}
		req.Header.Set("User-Agent", "commitkin/"+version)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.Client.Do(req)
		if err != nil {
			return 0, nil, nil, addr, err
		}
		if resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound ||
			resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			if loc == "" {
				return resp.StatusCode, resp.Header, nil, addr, errors.New("redirect without location")
			}
			base, err := url.Parse(addr)
			if err != nil {
				return 0, nil, nil, addr, err
			}
			next, err := base.Parse(loc)
			if err != nil {
				return 0, nil, nil, addr, err
			}
			addr = next.String()
			continue
		}
		var body []byte
		if method != http.MethodHead {
			limit := maxBody
			if limit <= 0 {
				limit = goRangeMaxNonRangeZIP
			}
			body, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
			resp.Body.Close()
			if err != nil {
				return resp.StatusCode, resp.Header, nil, addr, err
			}
			if int64(len(body)) > limit {
				return resp.StatusCode, resp.Header, nil, addr, errors.New("response exceeds size limit")
			}
		} else {
			resp.Body.Close()
		}
		return resp.StatusCode, resp.Header, body, addr, nil
	}
	return 0, nil, nil, addr, errors.New("too many redirects")
}

// parseGoImportMeta parses `<meta name="go-import" content="prefix vcs repoRoot">` tags
// from a `?go-get=1` HTML document and returns the matching GitHub owner/repo if present.
func parseGoImportMeta(modPath, htmlDoc string) string {
	for _, tag := range goImportMetaTagRe.FindAllString(htmlDoc, 64) {
		var nameVal, contentVal string
		for _, m := range goImportAttrRe.FindAllStringSubmatch(tag, -1) {
			attr := strings.ToLower(m[1])
			val := m[2]
			if val == "" {
				val = m[3]
			}
			switch attr {
			case "name":
				nameVal = strings.ToLower(strings.TrimSpace(val))
			case "content":
				contentVal = strings.TrimSpace(val)
			}
		}
		if nameVal != "go-import" || contentVal == "" {
			continue
		}
		fields := strings.Fields(contentVal)
		if len(fields) < 3 || fields[1] != "git" {
			continue
		}
		prefix := strings.TrimRight(fields[0], "/")
		if modPath != prefix && !strings.HasPrefix(modPath, prefix+"/") {
			continue
		}
		if repo := extractGitHubRepoFromURL(fields[2]); repo != "" {
			return repo
		}
	}
	return ""
}

func extractGitHubRepoFromURL(rawURL string) string {
	m := githubRepoURLRegexp.FindStringSubmatch(strings.TrimSpace(rawURL))
	if len(m) != 2 {
		return ""
	}
	repo := strings.ToLower(m[1])
	if !validRepo(repo) {
		return ""
	}
	return repo
}

// resolveGoVanityRepo resolves a Go module path to a GitHub owner/repo via:
// 1. Direct github.com/<owner>/<repo> module path
// 2. proxy.golang.org .info Origin.URL
// 3. Official Go `?go-get=1` vanity meta tag with strict SSRF/DNS validation & bounded timeout
func resolveGoVanityRepo(ctx context.Context, modPath, ver string, cfg goDiscoveryHTTPConfig) (repo, source string, err error) {
	cfg = cfg.withDefaults()
	if err := module.CheckPath(modPath); err != nil {
		return "", "", err
	}
	if m := githubPathRegexp.FindStringSubmatch(modPath); len(m) == 2 {
		candidate := strings.ToLower(m[1])
		if validRepo(candidate) {
			return candidate, "github_path", nil
		}
	}

	if ver != "" {
		if infoURL, err := buildGoProxyURL(cfg.ProxyBase, modPath, ver, ".info"); err == nil {
			status, _, body, _, reqErr := cfg.doAllowedRequest(ctx, http.MethodGet, infoURL, nil, 64<<10)
			if reqErr == nil && status == http.StatusOK {
				var info struct {
					Origin *struct {
						URL string `json:"URL"`
					} `json:"Origin"`
				}
				if json.Unmarshal(body, &info) == nil && info.Origin != nil {
					if r := extractGitHubRepoFromURL(info.Origin.URL); r != "" {
						return r, "proxy_origin", nil
					}
				}
			}
		}
	}

	// Official Go vanity protocol: GET https://<module>?go-get=1
	host, pathPart, hasSlash := strings.Cut(modPath, "/")
	if !hasSlash || host == "" || pathPart == "" {
		return "", "", nil
	}
	if !cfg.AllowInsecureTestHosts {
		if err := validateVanityHost(host); err != nil {
			return "", "", nil
		}
	}
	scheme := "https"
	if cfg.AllowInsecureTestHosts && strings.HasPrefix(host, "127.0.0.1") {
		scheme = "http"
	}
	addr := fmt.Sprintf("%s://%s/%s?go-get=1", scheme, host, pathPart)
	for redirects := 0; redirects <= goVanityMaxRedirects; redirects++ {
		u, err := url.Parse(addr)
		if err != nil || u.User != nil {
			return "", "", nil
		}
		if !cfg.AllowInsecureTestHosts {
			if u.Scheme != "https" || u.Port() != "" {
				return "", "", nil
			}
			if err := validateVanityHost(u.Hostname()); err != nil {
				return "", "", nil
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, goVanityDefaultTimeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, addr, nil)
		if err != nil {
			cancel()
			return "", "", nil
		}
		req.Header.Set("User-Agent", "commitkin/"+version)
		resp, err := cfg.VanityClient.Do(req)
		if err != nil {
			cancel()
			return "", "", nil
		}
		if resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound ||
			resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			cancel()
			if loc == "" {
				return "", "", nil
			}
			next, err := u.Parse(loc)
			if err != nil {
				return "", "", nil
			}
			addr = next.String()
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, goVanityMaxBodyBytes))
		resp.Body.Close()
		cancel()
		if readErr == nil && resp.StatusCode == http.StatusOK {
			if r := parseGoImportMeta(modPath, string(body)); r != "" {
				return r, "go_get_meta", nil
			}
		}
		return "", "", nil
	}
	return "", "", nil
}

type zipCDEntry struct {
	Filename          string
	CompressType      uint16
	CompSize          int64
	UncompSize        int64
	LocalHeaderOffset int64
	ExternalAttr      uint32
}

type zipFilteredEntry struct {
	RelPath string
	Entry   zipCDEntry
}

type goRangeZipStats struct {
	ZipBytesTotal    int64 `json:"zip_bytes_total"`
	BytesTransferred int64 `json:"bytes_transferred"`
	RangeRequests    int   `json:"range_requests"`
	UsedRangeCD      bool  `json:"used_range_cd"`
	GoFiles          int   `json:"go_files"`
}

// parseZipEOCDRange locates the Central Directory (offset, size) from ZIP tail bytes,
// supporting both standard ZIP and ZIP64 records.
func parseZipEOCDRange(tail []byte, totalSize int64) (cdOffset, cdSize int64, err error) {
	eocdPos := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if eocdPos < 0 || len(tail)-eocdPos < 22 {
		return 0, 0, errors.New("missing ZIP EOCD")
	}
	cdSize32 := binary.LittleEndian.Uint32(tail[eocdPos+12 : eocdPos+16])
	cdOff32 := binary.LittleEndian.Uint32(tail[eocdPos+16 : eocdPos+20])
	cdSize = int64(cdSize32)
	cdOffset = int64(cdOff32)

	if cdSize32 == 0xFFFFFFFF || cdOff32 == 0xFFFFFFFF {
		locPos := bytes.LastIndex(tail[:eocdPos], []byte("PK\x06\x07"))
		if locPos < 0 || eocdPos-locPos < 20 {
			return 0, 0, errors.New("missing ZIP64 EOCD locator")
		}
		z64Off := int64(binary.LittleEndian.Uint64(tail[locPos+8 : locPos+16]))
		tailStart := totalSize - int64(len(tail))
		rel := z64Off - tailStart
		if rel < 0 || rel+56 > int64(len(tail)) || !bytes.Equal(tail[rel:rel+4], []byte("PK\x06\x06")) {
			return 0, 0, errors.New("ZIP64 EOCD outside tail buffer")
		}
		cdSize = int64(binary.LittleEndian.Uint64(tail[rel+40 : rel+48]))
		cdOffset = int64(binary.LittleEndian.Uint64(tail[rel+48 : rel+56]))
	}
	if cdOffset < 0 || cdSize < 0 || cdOffset+cdSize > totalSize || cdSize > goRangeMaxCDBytes {
		return 0, 0, errors.New("invalid ZIP central directory bounds")
	}
	return cdOffset, cdSize, nil
}

// parseZipCentralDirectory parses Central Directory headers directly without downloading the full ZIP.
func parseZipCentralDirectory(cd []byte) ([]zipCDEntry, error) {
	var entries []zipCDEntry
	pos := 0
	n := len(cd)
	for pos+46 <= n {
		if !bytes.Equal(cd[pos:pos+4], []byte("PK\x01\x02")) {
			break
		}
		compType := binary.LittleEndian.Uint16(cd[pos+10 : pos+12])
		compSize32 := binary.LittleEndian.Uint32(cd[pos+20 : pos+24])
		uncompSize32 := binary.LittleEndian.Uint32(cd[pos+24 : pos+28])
		nameLen := int(binary.LittleEndian.Uint16(cd[pos+28 : pos+30]))
		extraLen := int(binary.LittleEndian.Uint16(cd[pos+30 : pos+32]))
		commentLen := int(binary.LittleEndian.Uint16(cd[pos+32 : pos+34]))
		extAttr := binary.LittleEndian.Uint32(cd[pos+38 : pos+42])
		localOff32 := binary.LittleEndian.Uint32(cd[pos+42 : pos+46])

		nameStart := pos + 46
		nameEnd := nameStart + nameLen
		extraEnd := nameEnd + extraLen
		nextPos := extraEnd + commentLen
		if nextPos > n {
			return nil, errors.New("truncated ZIP central directory entry")
		}

		compSize := int64(compSize32)
		uncompSize := int64(uncompSize32)
		localOff := int64(localOff32)

		if compSize32 == 0xFFFFFFFF || uncompSize32 == 0xFFFFFFFF || localOff32 == 0xFFFFFFFF {
			extra := cd[nameEnd:extraEnd]
			for ep := 0; ep+4 <= len(extra); {
				eid := binary.LittleEndian.Uint16(extra[ep : ep+2])
				esz := int(binary.LittleEndian.Uint16(extra[ep+2 : ep+4]))
				ep += 4
				if ep+esz > len(extra) {
					break
				}
				if eid == 0x0001 {
					zp := ep
					if uncompSize32 == 0xFFFFFFFF && zp+8 <= ep+esz {
						uncompSize = int64(binary.LittleEndian.Uint64(extra[zp : zp+8]))
						zp += 8
					}
					if compSize32 == 0xFFFFFFFF && zp+8 <= ep+esz {
						compSize = int64(binary.LittleEndian.Uint64(extra[zp : zp+8]))
						zp += 8
					}
					if localOff32 == 0xFFFFFFFF && zp+8 <= ep+esz {
						localOff = int64(binary.LittleEndian.Uint64(extra[zp : zp+8]))
					}
					break
				}
				ep += esz
			}
		}

		if compSize < 0 || uncompSize < 0 || localOff < 0 {
			return nil, errors.New("invalid ZIP entry size or offset")
		}
		entries = append(entries, zipCDEntry{
			Filename:          string(cd[nameStart:nameEnd]),
			CompressType:      compType,
			CompSize:          compSize,
			UncompSize:        uncompSize,
			LocalHeaderOffset: localOff,
			ExternalAttr:      extAttr,
		})
		if len(entries) > goRangeMaxCDEntries {
			return nil, errors.New("ZIP exceeds entry limit")
		}
		pos = nextPos
	}
	return entries, nil
}

// filterGoZipEntries selects only root go.mod and non-vendor, non-testdata, non-nested-module *.go
// files up to goDiscoverySourceCap (6 MiB uncompressed).
func filterGoZipEntries(entries []zipCDEntry, prefix string) ([]zipFilteredEntry, error) {
	seen := map[string]bool{}
	nestedMods := map[string]bool{}
	type rawCandidate struct {
		rel   string
		entry zipCDEntry
	}
	var candidates []rawCandidate

	for _, e := range entries {
		if strings.HasSuffix(e.Filename, "/") {
			continue
		}
		if !strings.HasPrefix(e.Filename, prefix) {
			return nil, errors.New("invalid ZIP archive prefix")
		}
		rel := strings.TrimPrefix(e.Filename, prefix)
		if rel == "" || path.Clean(rel) != rel || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "../") || strings.Contains(rel, `\`) || seen[rel] {
			return nil, errors.New("invalid ZIP archive path")
		}
		mode := (e.ExternalAttr >> 16) & 0o170000
		if mode != 0 && mode != 0o100000 {
			continue
		}
		seen[rel] = true

		if rel != "go.mod" && path.Base(rel) == "go.mod" {
			nestedMods[path.Dir(rel)] = true
			continue
		}
		if rel != "go.mod" && !strings.HasSuffix(rel, ".go") {
			continue
		}
		if rel != "go.mod" && shouldSkipGoPath(rel) {
			continue
		}
		if e.UncompSize > goDiscoverySingleFileCap {
			continue
		}
		candidates = append(candidates, rawCandidate{rel: rel, entry: e})
	}

	var selected []zipFilteredEntry
	var totalUncomp int64
	for _, c := range candidates {
		if c.rel != "go.mod" && inNestedModule(c.rel, nestedMods) {
			continue
		}
		if totalUncomp+c.entry.UncompSize > goDiscoverySourceCap {
			return nil, errors.New("module exceeds 6 MiB Go source cap")
		}
		totalUncomp += c.entry.UncompSize
		selected = append(selected, zipFilteredEntry{RelPath: c.rel, Entry: c.entry})
	}
	return selected, nil
}

func decompressZipLocalEntry(buf []byte, relOff int64, entry zipCDEntry) ([]byte, error) {
	if relOff < 0 || relOff+30 > int64(len(buf)) || !bytes.Equal(buf[relOff:relOff+4], []byte("PK\x03\x04")) {
		return nil, errors.New("invalid local ZIP header")
	}
	nameLen := int64(binary.LittleEndian.Uint16(buf[relOff+26 : relOff+28]))
	extraLen := int64(binary.LittleEndian.Uint16(buf[relOff+28 : relOff+30]))
	dataStart := relOff + 30 + nameLen + extraLen
	dataEnd := dataStart + entry.CompSize
	if dataStart < 0 || dataEnd > int64(len(buf)) {
		return nil, errors.New("truncated local ZIP payload")
	}
	raw := buf[dataStart:dataEnd]
	switch entry.CompressType {
	case zip.Store:
		if int64(len(raw)) > goDiscoverySingleFileCap {
			return nil, errors.New("ZIP file exceeds single-file cap")
		}
		out := make([]byte, len(raw))
		copy(out, raw)
		return out, nil
	case zip.Deflate:
		r := flate.NewReader(bytes.NewReader(raw))
		defer r.Close()
		out, err := io.ReadAll(io.LimitReader(r, goDiscoverySingleFileCap+1))
		if err != nil {
			return nil, err
		}
		if int64(len(out)) > goDiscoverySingleFileCap {
			return nil, errors.New("inflated ZIP file exceeds single-file cap")
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported ZIP compression %d", entry.CompressType)
	}
}

func extractGoSourceFromFullZip(data []byte, prefix string) (*goModuleSource, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	entries := make([]zipCDEntry, 0, len(zr.File))
	byName := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entries = append(entries, zipCDEntry{
			Filename:     f.Name,
			CompressType: f.Method,
			CompSize:     int64(f.CompressedSize64),
			UncompSize:   int64(f.UncompressedSize64),
			ExternalAttr: f.ExternalAttrs,
		})
		byName[f.Name] = f
	}
	selected, err := filterGoZipEntries(entries, prefix)
	if err != nil {
		return nil, err
	}
	rawFiles := make(map[string][]byte, len(selected))
	for _, s := range selected {
		zf := byName[s.Entry.Filename]
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, goDiscoverySingleFileCap+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > goDiscoverySingleFileCap {
			continue
		}
		rawFiles[s.RelPath] = b
	}
	return buildGoModuleSourceFromFiles(rawFiles)
}

func buildGoModuleSourceFromFiles(rawFiles map[string][]byte) (*goModuleSource, error) {
	modData, ok := rawFiles["go.mod"]
	if !ok || len(modData) == 0 {
		return nil, errors.New("missing go.mod in module archive")
	}
	mf, err := modfile.Parse("go.mod", modData, nil)
	if err != nil || mf.Module == nil || mf.Module.Mod.Path == "" {
		return nil, fmt.Errorf("invalid go.mod: %w", err)
	}
	files := make(map[string]string, len(rawFiles))
	for name, b := range rawFiles {
		if name == "go.mod" {
			continue
		}
		files[name] = string(b)
	}
	return &goModuleSource{
		Module:   mf.Module.Mod.Path,
		Requires: len(mf.Require),
		Files:    files,
	}, nil
}

// fetchGoModuleSourcesRange fetches only go.mod and non-vendor/non-testdata *.go files
// from proxy.golang.org using HTTP Range ZIP central-directory inspection when the
// archive exceeds 2 MiB (eliminating any hard 2 MiB full-ZIP rejection).
func fetchGoModuleSourcesRange(ctx context.Context, modPath, ver string, cfg goDiscoveryHTTPConfig) (*goModuleSource, goRangeZipStats, error) {
	cfg = cfg.withDefaults()
	var stats goRangeZipStats
	zipURL, err := buildGoProxyURL(cfg.ProxyBase, modPath, ver, ".zip")
	if err != nil {
		return nil, stats, err
	}
	prefix := modPath + "@" + ver + "/"

	// Step 1: HEAD to determine total archive size.
	status, hdrs, _, finalURL, err := cfg.doAllowedRequest(ctx, http.MethodHead, zipURL, nil, 0)
	if err != nil {
		return nil, stats, err
	}
	if status != http.StatusOK {
		return nil, stats, fmt.Errorf("proxy HEAD returned HTTP %d", status)
	}
	totalSize, _ := strconv.ParseInt(hdrs.Get("Content-Length"), 10, 64)
	stats.ZipBytesTotal = totalSize

	// Small archive (<= 2 MiB): single full GET.
	if totalSize > 0 && totalSize <= goRangeFullGetThreshold {
		st, _, data, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, finalURL, nil, goRangeFullGetThreshold)
		if err != nil {
			return nil, stats, err
		}
		if st != http.StatusOK {
			return nil, stats, fmt.Errorf("proxy GET returned HTTP %d", st)
		}
		stats.BytesTransferred += int64(len(data))
		src, err := extractGoSourceFromFullZip(data, prefix)
		if err != nil {
			return nil, stats, err
		}
		stats.GoFiles = len(src.Files)
		return src, stats, nil
	}

	// Step 2: Fetch ZIP tail (last 64 KiB) via HTTP Range to locate EOCD.
	rangeHdr := fmt.Sprintf("bytes=-%d", goRangeTailSize)
	if totalSize > 0 {
		tailLen := min(int64(goRangeTailSize), totalSize)
		rangeHdr = fmt.Sprintf("bytes=%d-%d", totalSize-tailLen, totalSize-1)
	}
	st, rhdrs, tail, finalURL, err := cfg.doAllowedRequest(ctx, http.MethodGet, finalURL, map[string]string{"Range": rangeHdr}, goRangeMaxNonRangeZIP)
	if err != nil {
		return nil, stats, err
	}
	stats.RangeRequests++
	stats.BytesTransferred += int64(len(tail))

	if st == http.StatusOK {
		// Server ignored Range and returned the full ZIP (bounded by goRangeMaxNonRangeZIP).
		src, err := extractGoSourceFromFullZip(tail, prefix)
		if err != nil {
			return nil, stats, err
		}
		stats.GoFiles = len(src.Files)
		return src, stats, nil
	}
	if st != http.StatusPartialContent {
		return nil, stats, fmt.Errorf("proxy Range tail returned HTTP %d", st)
	}

	if totalSize == 0 {
		m := contentRangeTotalRe.FindStringSubmatch(rhdrs.Get("Content-Range"))
		if len(m) != 2 {
			return nil, stats, errors.New("missing Content-Range total size")
		}
		totalSize, err = strconv.ParseInt(m[1], 10, 64)
		if err != nil || totalSize <= 0 {
			return nil, stats, errors.New("invalid Content-Range total size")
		}
		stats.ZipBytesTotal = totalSize
	}

	stats.UsedRangeCD = true
	cdOffset, cdSize, err := parseZipEOCDRange(tail, totalSize)
	if err != nil {
		return nil, stats, err
	}

	// Step 3: Read Central Directory (reuse tail buffer if already contained).
	actualTailStart := totalSize - int64(len(tail))
	var cdBytes []byte
	if cdOffset >= actualTailStart && cdOffset+cdSize <= totalSize {
		start := cdOffset - actualTailStart
		cdBytes = tail[start : start+cdSize]
	} else {
		cdRange := fmt.Sprintf("bytes=%d-%d", cdOffset, cdOffset+cdSize-1)
		st, _, cdBytes, _, err = cfg.doAllowedRequest(ctx, http.MethodGet, finalURL, map[string]string{"Range": cdRange}, goRangeMaxCDBytes)
		if err != nil {
			return nil, stats, err
		}
		stats.RangeRequests++
		stats.BytesTransferred += int64(len(cdBytes))
		if st != http.StatusPartialContent {
			return nil, stats, fmt.Errorf("proxy Range CD returned HTTP %d", st)
		}
	}

	entries, err := parseZipCentralDirectory(cdBytes)
	if err != nil {
		return nil, stats, err
	}
	selected, err := filterGoZipEntries(entries, prefix)
	if err != nil {
		return nil, stats, err
	}
	if len(selected) == 0 {
		return nil, stats, errors.New("no Go source files found in archive")
	}

	// Step 4: Coalesce adjacent byte spans for selected entries and fetch only those spans.
	offsetSet := make(map[int64]bool, len(entries)+1)
	for _, e := range entries {
		offsetSet[e.LocalHeaderOffset] = true
	}
	offsetSet[cdOffset] = true
	allOffsets := make([]int64, 0, len(offsetSet))
	for off := range offsetSet {
		allOffsets = append(allOffsets, off)
	}
	sort.Slice(allOffsets, func(i, j int) bool { return allOffsets[i] < allOffsets[j] })
	nextOffset := make(map[int64]int64, len(allOffsets))
	for i := 0; i < len(allOffsets)-1; i++ {
		nextOffset[allOffsets[i]] = allOffsets[i+1]
	}

	type entrySpan struct {
		start, end int64
		item       zipFilteredEntry
	}
	spans := make([]entrySpan, 0, len(selected))
	for _, item := range selected {
		start := item.Entry.LocalHeaderOffset
		end, ok := nextOffset[start]
		if !ok || end <= start {
			end = min(cdOffset, start+512+int64(len(item.Entry.Filename))+item.Entry.CompSize)
		}
		spans = append(spans, entrySpan{start: start, end: end, item: item})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })

	type spanGroup struct {
		start, end int64
		items      []zipFilteredEntry
	}
	var groups []spanGroup
	for _, sp := range spans {
		if len(groups) > 0 {
			last := &groups[len(groups)-1]
			if sp.start-last.end <= goRangeMergeGap && sp.end-last.start <= goRangeMaxSpan {
				if sp.end > last.end {
					last.end = sp.end
				}
				last.items = append(last.items, sp.item)
				continue
			}
		}
		groups = append(groups, spanGroup{start: sp.start, end: sp.end, items: []zipFilteredEntry{sp.item}})
	}

	rawFiles := make(map[string][]byte, len(selected))
	for _, g := range groups {
		if g.end <= g.start {
			continue
		}
		spanRange := fmt.Sprintf("bytes=%d-%d", g.start, g.end-1)
		st, _, chunk, _, err := cfg.doAllowedRequest(ctx, http.MethodGet, finalURL, map[string]string{"Range": spanRange}, goRangeMaxSpan+64<<10)
		if err != nil {
			return nil, stats, err
		}
		stats.RangeRequests++
		stats.BytesTransferred += int64(len(chunk))
		if st != http.StatusPartialContent {
			return nil, stats, fmt.Errorf("proxy Range payload returned HTTP %d", st)
		}
		for _, item := range g.items {
			data, err := decompressZipLocalEntry(chunk, item.Entry.LocalHeaderOffset-g.start, item.Entry)
			if err != nil {
				return nil, stats, err
			}
			rawFiles[item.RelPath] = data
		}
	}

	src, err := buildGoModuleSourceFromFiles(rawFiles)
	if err != nil {
		return nil, stats, err
	}
	stats.GoFiles = len(src.Files)
	return src, stats, nil
}
