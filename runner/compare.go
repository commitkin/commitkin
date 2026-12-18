package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type appReport struct {
	Version      int         `json:"version"`
	Verdict      string      `json:"verdict"`
	Checks       []appResult `json:"checks"`
	Matched      int         `json:"matched"`
	Different    int         `json:"different"`
	Inconclusive int         `json:"inconclusive"`
	Skipped      int         `json:"skipped"`
	Error        string      `json:"error,omitempty"`
}

type appResult struct {
	Name      string             `json:"name"`
	Method    string             `json:"method"`
	Expect    int                `json:"expect"`
	Copies    int                `json:"copies"`
	Headers   []string           `json:"compare_headers,omitempty"`
	Ignore    []jsontext.Pointer `json:"ignore,omitempty"`
	Reference []int              `json:"reference_status,omitempty"`
	Candidate []int              `json:"candidate_status,omitempty"`
	Verdict   string             `json:"verdict"`
	Reason    string             `json:"reason,omitempty"`
	differences
}

func compareApps(ctx context.Context, args []string, out io.Writer) int {
	flags := flag.NewFlagSet("compare", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // flag errors can echo sensitive arguments
	ref := flags.String("reference", "", "disposable reference origin (http://127.0.0.1:PORT)")
	candidate := flags.String("candidate", "", "separately seeded disposable candidate origin")
	suite := flags.String("suite", "", "local JSON array of ordered checks (name, method, path, expect)")
	writes := flags.Bool("allow-writes", false, "allow POST, PATCH, PUT and DELETE on both disposable apps")
	human := flags.Bool("human", false, "print a readable summary instead of JSON")
	report := appReport{Version: 1, Verdict: "inconclusive", Checks: []appResult{}}
	code := 2
	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		flags.SetOutput(out)
		flags.Usage()
		return 0
	case err != nil || flags.NArg() != 0:
		report.Error = "invalid arguments, see compare --help"
	case !validOrigin(*ref) || !validOrigin(*candidate) || *ref == *candidate:
		report.Error = "use distinct --reference and --candidate origins of the form http://127.0.0.1:PORT"
	default:
		checks, err := readChecks(*suite, *writes)
		if err != nil {
			report.Error = err.Error()
		} else {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			code = report.run(ctx, checks, *ref, *candidate)
		}
	}
	if *human {
		if report.print(out) != nil {
			return 2
		}
	} else if json.NewEncoder(out).Encode(report) != nil {
		return 2
	}
	return code
}

func (r appReport) print(out io.Writer) error {
	var b strings.Builder
	if r.Error != "" {
		fmt.Fprintln(&b, r.Error)
	}
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "%s %s (%s x%d, expect %d): reference %v candidate %v", c.Verdict, c.Name, c.Method, c.Copies, c.Expect, c.Reference, c.Candidate)
		if c.Reason != "" {
			fmt.Fprintf(&b, " — %s", c.Reason)
		}
		if len(c.Headers) > 0 {
			fmt.Fprintf(&b, " headers %v", c.Headers)
		}
		if len(c.Ignore) > 0 {
			fmt.Fprintf(&b, " ignore %v", c.Ignore)
		}
		if c.Count > 0 {
			fmt.Fprintf(&b, " (%d differences)", c.Count)
		}
		fmt.Fprintln(&b)
		for _, detail := range c.Details {
			fmt.Fprintln(&b, "  ", detail)
		}
	}
	fmt.Fprintf(&b, "%s: %d matched, %d different, %d inconclusive, %d skipped\n", r.Verdict, r.Matched, r.Different, r.Inconclusive, r.Skipped)
	_, err := io.WriteString(out, b.String())
	return err
}

func (r *appReport) run(ctx context.Context, checks []appCheck, ref, candidate string) int {
	// Direct RoundTrip avoids redirects and ambient proxies. Fresh connections
	// also prevent Transport from replaying requests on stale pooled connections.
	transport := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
	for _, c := range checks {
		result := appResult{Name: c.Name, Method: c.Method, Expect: c.Expect, Headers: c.CompareHeaders, Ignore: c.Ignore, Copies: 1}
		if c.Concurrent != nil {
			result.Copies = *c.Concurrent
		}
		if r.Inconclusive > 0 {
			result.Verdict = "skipped"
			r.Skipped++
		} else {
			result.evaluate(ctx, transport, c, ref, candidate)
			switch {
			case result.Reason != "":
				result.Verdict = "inconclusive"
				r.Inconclusive++
			case result.Count > 0:
				result.Verdict = "different"
				r.Different++
			default:
				result.Verdict = "match"
				r.Matched++
			}
		}
		r.Checks = append(r.Checks, result)
	}
	if r.Inconclusive > 0 {
		return 2
	}
	if r.Different > 0 {
		r.Verdict = "different"
		return 1
	}
	r.Verdict = "match"
	return 0
}

type observation struct {
	status           int
	headers          http.Header
	body             []byte
	json             bool
	document         any
	problem          string
	invalidExclusion bool
}

func (c appCheck) observe(ctx context.Context, t *http.Transport, origin string) observation {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, c.Method, origin+c.Path, c.requestBody())
	if err != nil {
		return observation{problem: "invalid request"}
	}
	for key, value := range c.Headers {
		req.Header.Set(key, value)
	}
	if c.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := t.RoundTrip(req)
	if err != nil {
		return observation{problem: "request failed or timed out"}
	}
	defer resp.Body.Close()
	o := observation{status: resp.StatusCode, headers: resp.Header}
	if resp.StatusCode == 101 {
		o.problem = "unexpected protocol switch"
		return o
	}
	o.body, err = io.ReadAll(io.LimitReader(resp.Body, comparisonLimit+1))
	if err != nil || len(o.body) > comparisonLimit {
		o.problem = "incomplete or oversized response"
		return o
	}
	if resp.StatusCode != c.Expect {
		return o
	}
	if encodings := resp.Header.Values("Content-Encoding"); len(encodings) > 1 || len(encodings) == 1 && !strings.EqualFold(encodings[0], "identity") {
		o.problem = "unsupported response encoding"
		return o
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if len(resp.Header.Values("Content-Type")) > 1 || err != nil && resp.Header.Get("Content-Type") != "" {
		o.problem = "invalid response media type"
		return o
	}
	o.json = (media == "application/json" || strings.HasSuffix(media, "+json")) && o.status != 204 && o.status != 304 && o.status != 205
	if o.json {
		var ok bool
		o.document, ok = parseDocument(o.body)
		if !ok {
			o.problem = "invalid JSON or document limit exceeded"
			return o
		}
	}
	for _, p := range c.Ignore {
		if !excludeScalar(o.document, p) {
			o.invalidExclusion = true
		}
	}
	return o
}

func (c appCheck) batch(ctx context.Context, t *http.Transport, origin string, n int) ([]observation, []int, string) {
	responses := make([]observation, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { responses[i] = c.observe(ctx, t, origin) })
	}
	wg.Wait()
	var statuses []int
	var problems []string
	for _, o := range responses {
		if o.status != 0 {
			statuses = append(statuses, o.status)
		}
		if o.problem != "" {
			problems = append(problems, o.problem)
		}
	}
	slices.Sort(statuses)
	if len(problems) > 0 {
		return nil, statuses, slices.Min(problems)
	}
	return responses, statuses, ""
}

func (r *appResult) evaluate(ctx context.Context, t *http.Transport, c appCheck, ref, candidate string) {
	left, statuses, problem := c.batch(ctx, t, ref, r.Copies)
	r.Reference = statuses
	if problem != "" {
		r.Reason = "reference: " + problem
		return
	}
	for _, o := range left {
		if o.status != c.Expect {
			r.Reason = "unexpected reference status"
			return
		}
		for _, key := range c.CompareHeaders {
			if len(o.headers.Values(key)) == 0 {
				r.Reason = "missing reference header " + key
				return
			}
		}
		if o.invalidExclusion {
			r.Reason = "reference exclusion must resolve to a non-null scalar"
			return
		}
	}
	right, statuses, problem := c.batch(ctx, t, candidate, r.Copies)
	r.Candidate = statuses
	if problem != "" {
		r.Reason = "candidate: " + problem
		return
	}
	if r.Copies == 1 {
		r.differences = c.diff(left[0], right[0])
		return
	}
	// Consume each equal response once. There is no meaningful pairing for
	// unmatched responses, so report their count without guessing an order.
	for _, a := range left {
		i := slices.IndexFunc(right, func(b observation) bool { return c.diff(a, b).Count == 0 })
		if i >= 0 {
			right = slices.Delete(right, i, i+1)
		}
	}
	if len(right) > 0 {
		r.Count = len(right)
		r.Details = []string{fmt.Sprintf("%d unmatched concurrent responses", len(right))}
	}
}

func (c appCheck) diff(a, b observation) differences {
	var d differences
	if a.status != b.status {
		d.add("status changed")
		return d
	}
	for _, key := range c.CompareHeaders {
		if !slices.Equal(a.headers.Values(key), b.headers.Values(key)) {
			d.add("header " + key + " changed")
		}
	}
	switch {
	case a.json != b.json:
		d.add("body format changed")
	case a.json:
		d.document("$", a.document, b.document, c.ShowKeys)
	case !bytes.Equal(a.body, b.body):
		d.add("body bytes changed")
	}
	return d
}
