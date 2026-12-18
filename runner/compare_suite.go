package main

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const comparisonLimit = 1 << 20

type appCheck struct {
	Name           string             `json:"name"`
	Method         string             `json:"method"`
	Path           string             `json:"path"`
	Headers        map[string]string  `json:"headers"`
	Body           jsontext.Value     `json:"body"`
	Expect         int                `json:"expect"`
	CompareHeaders []string           `json:"compare_headers"`
	Ignore         []jsontext.Pointer `json:"ignore"`
	ShowKeys       []string           `json:"show_keys"`
	Concurrent     *int               `json:"concurrent"`
}

var (
	loopbackOrigin = regexp.MustCompile(`^http://127\.0\.0\.1:([1-9][0-9]{0,4})$`)
	checkLabel     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._-]{0,79}$`)
	publicKey      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	headerName     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{0,63}$`)
	headerValue    = regexp.MustCompile(`^[ -~]+$`)
)

func validOrigin(s string) bool {
	match := loopbackOrigin.FindStringSubmatch(s)
	if match == nil {
		return false
	}
	port, _ := strconv.Atoi(match[1])
	return port <= 65535
}

func readChecks(path string, writes bool) ([]appCheck, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > comparisonLimit {
		return nil, errors.New("provide a regular suite file up to 1 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open suite")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, comparisonLimit+1))
	var checks []appCheck
	if err != nil || len(data) > comparisonLimit || !boundedJSON(data, true) || jsonv2.Unmarshal(data, &checks, jsonv2.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("expected a strict JSON array of checks with known fields within document limits")
	}
	if len(checks) == 0 || len(checks) > 100 {
		return nil, errors.New("provide 1 to 100 checks")
	}
	names := map[string]bool{}
	for i := range checks {
		c := &checks[i]
		if !checkLabel.MatchString(c.Name) || names[c.Name] {
			return nil, fmt.Errorf("check %d needs a unique, public name", i+1)
		}
		names[c.Name] = true
		if err := c.validate(writes); err != nil {
			return nil, fmt.Errorf("check %d: %w", i+1, err)
		}
		if c.Concurrent != nil && (i+1 == len(checks) || checks[i+1].Method != "GET" || checks[i+1].Concurrent != nil) {
			return nil, fmt.Errorf("check %d: follow concurrent requests with a GET observation", i+1)
		}
	}
	return checks, nil
}

func (c *appCheck) validate(writes bool) error {
	switch c.Method {
	case "GET":
		if c.Body != nil {
			return errors.New("GET cannot include a body")
		}
	case "POST", "PATCH", "PUT", "DELETE":
		if !writes {
			return errors.New("reset both disposable apps and pass --allow-writes")
		}
	default:
		return errors.New("use GET, POST, PATCH, PUT or DELETE")
	}
	if c.Concurrent != nil && (*c.Concurrent < 2 || *c.Concurrent > 4) {
		return errors.New("concurrent must be 2 to 4")
	}
	if c.Expect < 200 || c.Expect >= 500 {
		return errors.New("expect must be a reference status from 200 to 499")
	}
	if len(c.Path) > 8192 || !strings.HasPrefix(c.Path, "/") || !headerValue.MatchString(c.Path) || strings.ContainsAny(c.Path, " #\\") {
		return errors.New("use a root-relative encoded path with optional query")
	}
	u, err := url.ParseRequestURI(c.Path)
	if err != nil || strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\\r\n\x00") {
		return errors.New("use a root-relative encoded path with optional query")
	}
	if _, err := url.ParseQuery(u.RawQuery); err != nil {
		return errors.New("invalid query encoding")
	}
	if len(c.Headers) > 32 || len(c.CompareHeaders) > 32 || len(c.ShowKeys) > 64 || len(c.Ignore) > 32 {
		return errors.New("too many headers, keys or exclusions")
	}
	canonical := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(c.Headers)) {
		value := c.Headers[name]
		key := http.CanonicalHeaderKey(name)
		if !headerName.MatchString(name) || !headerValue.MatchString(value) || strings.TrimSpace(value) != value || canonical[key] != "" {
			return errors.New("invalid or duplicate request header")
		}
		switch key {
		case "Host", "Content-Length", "Content-Type", "Content-Encoding", "Transfer-Encoding", "Connection",
			"Upgrade", "Trailer", "Te", "Expect", "Accept-Encoding", "Forwarded", "Via",
			"X-Http-Method-Override", "X-Http-Method", "X-Method-Override":
			return errors.New("reserved request header")
		}
		if strings.HasPrefix(key, "Proxy-") || strings.HasPrefix(key, "X-Forwarded-") {
			return errors.New("reserved request header")
		}
		canonical[key] = value
	}
	c.Headers = canonical
	for i, name := range c.CompareHeaders {
		key := http.CanonicalHeaderKey(name)
		if !headerName.MatchString(name) || slices.Contains(c.CompareHeaders[:i], key) {
			return errors.New("invalid or duplicate response header selection")
		}
		c.CompareHeaders[i] = key
	}
	for _, key := range c.ShowKeys {
		if !publicKey.MatchString(key) {
			return errors.New("invalid public field name")
		}
	}
	for i, p := range c.Ignore {
		if p == "" || len(p) > 256 || !p.IsValid() || slices.Contains(c.Ignore[:i], p) {
			return errors.New("invalid or duplicate exclusion")
		}
		for key := range p.Tokens() {
			if !publicKey.MatchString(key) {
				return errors.New("use exact nonempty field names or indexes in exclusions")
			}
		}
	}
	return nil
}

func (c appCheck) requestBody() io.Reader {
	if c.Body == nil {
		return nil
	}
	return bytes.NewReader(c.Body)
}
