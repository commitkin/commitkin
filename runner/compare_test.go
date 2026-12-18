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
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const readOne = `{"name":"read","method":"GET","path":"/?token=SECRET","expect":200}`

func comparisonServer(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func exerciseComparison(t *testing.T, ctx context.Context, left, right, suite string, want int, args ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "SECRET.json")
	if err := os.WriteFile(path, []byte(suite), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	flags := []string{"--reference", left, "--candidate", right, "--suite", path}
	got := compareApps(ctx, append(flags, args...), &out)
	if got != want || strings.Contains(out.String(), "SECRET") {
		t.Fatalf("exit %d, want %d, output %s", got, want, out.String())
	}
	if !slices.Contains(args, "--human") {
		var r appReport
		if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Version != 1 || r.Verdict != []string{"match", "different", "inconclusive"}[want] || len(r.Checks) != r.Matched+r.Different+r.Inconclusive+r.Skipped {
			t.Fatalf("invalid report %s: %v", out.String(), err)
		}
	}
	return out.String()
}

func TestCompareSuitePreflight(t *testing.T) {
	var requests atomic.Int32
	count := func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }
	left, right := comparisonServer(t, count), comparisonServer(t, count)
	for _, origin := range []string{left, "", "http://localhost:9000", "http://[::1]:9000", "https://127.0.0.1:1", "http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:01", "http://SECRET@127.0.0.1:80", "http://example.org:80", right + "/", right + "?SECRET", right + "#SECRET", right + "@example.org"} {
		if !strings.Contains(exerciseComparison(t, t.Context(), left, origin, "["+readOne+"]", 2), "distinct") {
			t.Fatalf("origin accepted %q", origin)
		}
	}
	write := `{"name":"send","method":"POST","path":"/","expect":200}`
	exerciseComparison(t, t.Context(), left, right, "["+write+"]", 2)
	for _, suite := range []string{"null", "[null]", "[]", "{SECRET", "[1]", "[" + readOne + "] {}", "[" + readOne + "," + readOne + "]", strings.Repeat(" ", comparisonLimit+1), "[" + readOne + ",{}]"} {
		exerciseComparison(t, t.Context(), left, right, suite, 2)
	}
	for _, path := range []string{
		"//example.org", "http://example.org", "/%2Fexample.org", "/x#SECRET",
		"/x?a=%", "/\\example.org", "/a\r\n",
	} {
		invalid := strings.Replace(write, `"/"`, fmt.Sprintf("%q", path), 1)
		exerciseComparison(t, t.Context(), left, right, "["+readOne+","+invalid+"]", 2, "--allow-writes")
	}
	for _, invalid := range []string{
		strings.Replace(write, "POST", "CONNECT", 1),
		strings.Replace(write, "200", "500", 1),
		strings.Replace(write, "200", "0", 1),
		strings.Replace(write, "expect", "Expect", 1),
	} {
		exerciseComparison(t, t.Context(), left, right, "["+readOne+","+invalid+"]", 2, "--allow-writes")
	}
	for _, field := range []string{
		`"expect":201`, `"exec":"SECRET"`, `"headers":{"Host":"example.org"}`,
		`"headers":{"X-Forwarded-Host":"example.org"}`, `"headers":{"Bad Name":"v"}`,
		`"headers":{"X":"x\nSECRET"}`, `"headers":{"X":"a","x":"b"}`,
		`"headers":{"Transfer-Encoding":"chunked"}`, `"headers":{"Proxy-Authorization":"SECRET"}`,
		`"compare_headers":["X","x"]`, `"body":{"a":1,"a":2}`, `"ignore":[""]`,
		`"ignore":["/*"]`, `"ignore":["/a","/a"]`, `"concurrent":5`, `"concurrent":2`,
		`"concurrent":null`, `"ignore":null`, `"headers":null`,
	} {
		invalid := strings.TrimSuffix(write, "}") + "," + field + "}"
		out := exerciseComparison(t, t.Context(), left, right, "["+readOne+","+invalid+"]", 2, "--allow-writes")
		if !strings.Contains(out, `"checks":[]`) {
			t.Fatal(field, out)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("%d requests before validation", requests.Load())
	}
}

func TestCompareJSON(t *testing.T) {
	for _, tt := range []struct {
		a, b  string
		count int
	}{
		{`{"a":[1,2],"b":null}`, `{"b": null, "a":[1.0,0.2e1]}`, 0},
		{`[1,2]`, `[2,1]`, 2}, {`[1]`, `[1,2]`, 1}, {`{"a":null}`, `{}`, 1},
		{`[null,false,"1",1]`, `[0,"false",1,true]`, 4},
		{"9007199254740992", "9007199254740993", 1}, {"0.123456789012345678901", "0.123456789012345678902", 1},
		{"-0.00", "0e999999999999999999999", 0}, {"-0.0100", "-1E-2", 0},
		{"10e999999999999999999999", "1e1000000000000000000000", 0},
	} {
		a, ok := parseDocument([]byte(tt.a))
		if !ok {
			t.Fatal(tt.a)
		}
		b, ok := parseDocument([]byte(tt.b))
		if !ok {
			t.Fatal(tt.b)
		}
		var d differences
		d.document("$", a, b, nil)
		if d.Count != tt.count {
			t.Errorf("%s vs %s: %+v", tt.a, tt.b, d)
		}
	}
	for _, bad := range []string{"", "1 2", "null\v", `"\ud800"`, `{"a":1,"\u0061":1}`, strings.Repeat("[", 65) + strings.Repeat("]", 65), strings.Repeat("9", 1025)} {
		if _, ok := parseDocument([]byte(bad)); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestCompareStateAndRedaction(t *testing.T) {
	suite, err := os.ReadFile("testdata/compare/checks.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COMMITKIN_TOKEN", "SECRET")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("COMMITKIN_URL", "http://127.0.0.1:2")
	app := func(candidate bool) string {
		var writes atomic.Int32
		return comparisonServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json; charset=UTF-8")
			if r.Header.Get("Authorization") != "" {
				t.Error("inherited token")
			}
			switch r.Method + " " + r.RequestURI {
			case "PATCH /customers/1":
				b, _ := io.ReadAll(r.Body)
				if r.Header.Get("X-Test-Tenant") != "fixture" || r.Header.Get("Content-Type") != "application/json" || string(b) != `{"name": "Grace"}` {
					t.Error("unexpected input", string(b))
				}
				writes.Add(1)
				fmt.Fprint(w, `{"saved":true}`)
			case "GET /customers/1":
				if writes.Load() != 1 {
					t.Error("wrong write count")
				}
				if candidate {
					fmt.Fprint(w, `{"email":null,"updated_at":"candidate","SECRET":"hidden"}`)
				} else {
					fmt.Fprint(w, `{"SECRET":"SECRET","updated_at":"reference","email":"SECRET"}`)
				}
			case "GET /test/audit?customer=1":
				w.Header().Set("X-Test-Tenant", "SECRET")
				if candidate {
					fmt.Fprint(w, `{"events":[1,1]}`)
				} else {
					fmt.Fprint(w, `{"events":[1]}`)
				}
			default:
				t.Error("unexpected request")
			}
		})
	}
	for _, args := range [][]string{{"--allow-writes"}, {"--human", "--allow-writes"}} {
		out := exerciseComparison(t, t.Context(), app(false), app(true), string(suite), 1, args...)
		for _, part := range []string{"$/email: string", "null", "$/events: array length 1", "/updated_at", "$/@0: string changed", "Rename customer"} {
			if !strings.Contains(out, part) {
				t.Error(out)
			}
		}
	}
}

func TestCompareResponses(t *testing.T) {
	serve := func(status int, media, body, header string) string {
		return comparisonServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer SECRET" || r.URL.RawQuery != "token=SECRET" {
				t.Error("input changed")
			}
			w.Header().Set("Content-Type", media)
			if header != "" {
				w.Header().Add("Set-Cookie", header)
			}
			w.WriteHeader(status)
			io.WriteString(w, body)
		})
	}
	const suite = `[{"name":"one","path":"/?token=SECRET","method":"GET","expect":200,"headers":{"Authorization":"Bearer SECRET"}`
	run := func(a, b, extra string, code int) string {
		return exerciseComparison(t, t.Context(), a, b, suite+extra+"}]", code)
	}
	plain := serve(200, "text/plain", "SECRET", "SECRET")
	run(plain, serve(200, "text/plain", "SECRET", "other"), "", 0)
	run(plain, serve(200, "text/plain", "other", "SECRET"), "", 1)
	run(plain, serve(500, "application/json", "oops", ""), "", 1)
	run(plain, serve(200, "text/plain", "SECRET", "other"), `,"compare_headers":["set-cookie"]`, 1)
	run(serve(200, "text/plain", "SECRET", ""), plain, `,"compare_headers":["Set-Cookie"]`, 2)
	run(plain, serve(200, "text/plain", strings.Repeat("x", comparisonLimit+1), ""), "", 2)
	doc := func(body string) string { return serve(200, "application/json", body, "") }
	const ignore = `,"ignore":["/nested/0/time"]`
	a := doc(`{"nested":[{"time":1,"keep":true}]}`)
	run(a, doc(`{"nested":[{"time":2,"keep":true}]}`), ignore, 0)
	for _, v := range []string{`{"keep":true}`, `{"time":null,"keep":true}`, `{"time":"1","keep":true}`, `{"time":2,"keep":false}`} {
		run(a, doc(`{"nested":[`+v+`]}`), ignore, 1)
	}
	run(a, plain, `,"ignore":["/nested"]`, 2)
	run(doc("{}"), plain, ignore, 2)
	run(doc("{"), doc("{"), "", 2)
	run(a, doc("{"), "", 2)
	run(doc("1"), serve(200, "text/plain", "1", ""), "", 1)
	many := func(element string) string {
		return doc("[" + strings.Repeat(element+",", 19) + element + "]")
	}
	left, right := many("1"), many("2")
	out := run(left, right, "", 1)
	if out != run(left, right, "", 1) || !strings.Contains(out, `"difference_count":20`) || strings.Count(out, "number changed") != 12 {
		t.Fatal(out)
	}
}

func TestCompareStatusDifferenceSurvivesUnreadableBody(t *testing.T) {
	const suite = "[" + readOne + `,{"name":"follow-up","method":"GET","path":"/later","expect":200}]`
	reference := comparisonServer(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	})
	for _, body := range []string{"oversized", "truncated", "stalled"} {
		t.Run(body, func(t *testing.T) {
			candidate := comparisonServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/later" {
					io.WriteString(w, "ok")
					return
				}
				if body == "truncated" {
					w.Header().Set("Content-Length", "100")
				}
				w.WriteHeader(500)
				io.WriteString(w, "SECRET")
				switch body {
				case "oversized":
					io.WriteString(w, strings.Repeat("x", comparisonLimit))
				case "stalled":
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				}
			})
			out := exerciseComparison(t, t.Context(), reference, candidate, suite, 1)
			var report appReport
			if err := json.Unmarshal([]byte(out), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Checks) != 2 || report.Checks[1].Verdict != "match" {
				t.Fatal(out)
			}
			first := report.Checks[0]
			if first.Verdict != "different" || !slices.Equal(first.Reference, []int{200}) ||
				!slices.Equal(first.Candidate, []int{500}) || !slices.Equal(first.Details, []string{"status changed"}) {
				t.Fatal(out)
			}
		})
	}
}

func TestCompareStopsOnUncertainState(t *testing.T) {
	var calls atomic.Int32
	server := func(candidate bool) string {
		return comparisonServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path == "/bad" {
				w.WriteHeader(500)
				return
			}
			fmt.Fprint(w, candidate)
		})
	}
	a, b := server(false), server(true)
	suite := "[" + readOne + `,{"name":"broken","method":"GET","path":"/bad","expect":200},{"name":"later","method":"GET","path":"/later","expect":200}]`
	out := exerciseComparison(t, t.Context(), a, b, suite, 2)
	if calls.Load() != 3 || !strings.Contains(out, `"different":1,"inconclusive":1,"skipped":1`) {
		t.Fatal(out)
	}
	slow := comparisonServer(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	exerciseComparison(t, ctx, a, slow, "["+readOne+"]", 2)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	exerciseComparison(t, t.Context(), a, closed.URL, "["+readOne+"]", 2)
	exerciseComparison(t, t.Context(), a, b, "["+readOne+"]", 2, "--SECRET")
}

func TestCompareRedirectsAndConcurrency(t *testing.T) {
	var redirected atomic.Bool
	trap := comparisonServer(t, func(w http.ResponseWriter, r *http.Request) { redirected.Store(true) })
	redirect := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", trap+"/SECRET")
		w.WriteHeader(302)
	}
	exerciseComparison(t, t.Context(), comparisonServer(t, redirect), comparisonServer(t, redirect), "["+strings.Replace(readOne, "200", "302", 1)+"]", 0)
	if redirected.Load() {
		t.Fatal("followed redirect")
	}
	app := func(reverse, loss bool) string {
		var n atomic.Int32
		both := make(chan struct{})
		return comparisonServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" {
				fmt.Fprint(w, n.Load(), loss)
				return
			}
			id := n.Add(1)
			if id == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-time.After(time.Second):
				t.Error("requests did not overlap")
			}
			if reverse {
				id = 3 - id
			}
			fmt.Fprint(w, id)
		})
	}
	suite := `[{"name":"race","method":"POST","path":"/","expect":200,"concurrent":2},` + readOne + "]"
	exerciseComparison(t, t.Context(), app(false, false), app(true, false), suite, 0, "--allow-writes")
	out := exerciseComparison(t, t.Context(), app(false, false), app(true, true), suite, 1, "--allow-writes")
	if !strings.Contains(out, `"matched":1,"different":1`) {
		t.Fatal(out)
	}
}
