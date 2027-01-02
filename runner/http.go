package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func serviceURL(raw string) (string, error) {
	return parseServiceURL(raw, false)
}

func parseServiceURL(raw string, preview bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return "", errors.New("invalid service URL")
	}
	loopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) && !(preview && localPreview(u)) {
		return "", errors.New("service URL requires HTTPS")
	}
	return strings.TrimRight(raw, "/"), nil
}

func httpClient() *http.Client {
	return &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type httpStatusError struct {
	host string
	code int
}

func (e httpStatusError) Error() string {
	return fmt.Sprintf("%s returned HTTP %d", e.host, e.code)
}

func request(ctx context.Context, client *http.Client, method, addr, token string, body any, accepted ...int) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, addr, reader)
	if err != nil {
		return nil, errors.New("invalid request URL")
	}
	// Portless routes by Host. Pin the connection to loopback regardless of DNS.
	if localPreview(req.URL) {
		req.Host = req.URL.Host
		req.URL.Host = net.JoinHostPort("127.0.0.1", req.URL.Port())
	}
	req.Header.Set("User-Agent", "commitkin/"+version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s request to %s failed: %w", method, req.URL.Host, err)
	}
	if (resp.StatusCode < 200 || resp.StatusCode >= 300) && !slices.Contains(accepted, resp.StatusCode) {
		resp.Body.Close()
		return nil, httpStatusError{req.Host, resp.StatusCode}
	}
	return resp, nil
}

type ciSession struct {
	client     *http.Client
	origin, id string
}

func (s ciSession) api(ctx context.Context, action string, body, target any) error {
	u, err := url.Parse(os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"))
	if err != nil || u.Scheme == "" {
		return errors.New("missing Actions identity URL")
	}
	q := u.Query()
	q.Set("audience", "commitkin-compatibility")
	u.RawQuery = q.Encode()
	resp, err := request(ctx, s.client, "GET", u.String(), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN"), nil)
	if err != nil {
		return err
	}
	var identity struct{ Value string }
	err = json.NewDecoder(resp.Body).Decode(&identity)
	resp.Body.Close()
	if err != nil {
		return fmt.Errorf("reading Actions identity: %w", err)
	}
	if identity.Value == "" {
		return errors.New("missing Actions identity")
	}
	resp, err = request(ctx, s.client, "POST", s.origin+"/runner/"+url.PathEscape(s.id)+"/"+action, identity.Value, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if target != nil {
		return json.NewDecoder(resp.Body).Decode(target)
	}
	return nil
}

func (s ciSession) heartbeat(ctx context.Context) error {
	delays := [...]time.Duration{time.Second, 3 * time.Second}
	for attempt := 0; ; attempt++ {
		call, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := s.api(call, "heartbeat", struct{}{}, nil)
		cancel()
		if err == nil || attempt == len(delays) || !retryableHeartbeat(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delays[attempt]):
		}
	}
}

func retryableHeartbeat(err error) bool {
	var status httpStatusError
	if errors.As(err, &status) {
		return status.code == http.StatusRequestTimeout || status.code == http.StatusTooManyRequests ||
			(status.code >= 500 && status.code < 600)
	}
	var network net.Error
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		(errors.As(err, &network) && network.Timeout())
}

func downloadArchive(ctx context.Context, client *http.Client, addr, path string) error {
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "https" || u.Host != "codeload.github.com" || u.User != nil {
		return fail("archive_unavailable", errors.New("expected a GitHub source archive"))
	}
	resp, err := request(ctx, client, "GET", addr, "", nil)
	if err != nil {
		return fail("archive_unavailable", err)
	}
	defer resp.Body.Close()
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, resp.Body)
	if err == nil {
		err = f.Chmod(0444)
	}
	return errors.Join(err, f.Close())
}

func (s ciSession) execute(ctx context.Context) (e evidence, err error) {
	var in struct {
		inputs
		Base, Candidate, Consumer string
		EcosystemRun              *hostedEcosystemRun `json:"ecosystem_run,omitempty"`
	}
	if err = s.api(ctx, "inputs", struct{}{}, &in); err != nil {
		return
	}
	work, err := os.MkdirTemp("", "commitkin-ci-")
	if err != nil {
		return
	}
	defer os.RemoveAll(work)
	if in.EcosystemRun != nil {
		return in.EcosystemRun.execute(ctx, s.client, work, in.packageFields)
	}
	src := sources{filepath.Join(work, "base.tar"), filepath.Join(work, "candidate.tar"), filepath.Join(work, "consumer.tar")}
	for _, item := range [][2]string{{in.Base, src.Base}, {in.Candidate, src.Candidate}, {in.Consumer, src.Consumer}} {
		if err = downloadArchive(ctx, s.client, item[0], item[1]); err != nil {
			return
		}
	}
	runtime, err := readSettings(os.Getenv, in.Ecosystem, nil)
	if err != nil {
		err = fail("invalid_settings", err)
		return
	}
	return compare(ctx, in.inputs, runtime, src)
}

// executionBudget stays inside the workflow's 90 minute job timeout so a slow run still reports.
const executionBudget = 85 * time.Minute

func runCI(ctx context.Context, s ciSession, interval time.Duration) error {
	marker := randomName()
	fmt.Fprintln(os.Stderr, "::stop-commands::"+marker)
	defer fmt.Fprintln(os.Stderr, "::"+marker+"::")
	active, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	monitor, stop := context.WithCancel(active)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-monitor.Done():
				return
			case <-ticker.C:
				if err := s.heartbeat(monitor); err != nil {
					if monitor.Err() == nil {
						cancel(err)
					}
					return
				}
			}
		}
	}()
	budget, expire := context.WithTimeout(active, executionBudget)
	e, err := s.execute(budget)
	expire()
	stop()
	<-done
	if active.Err() != nil {
		return context.Cause(active)
	}
	if err != nil {
		e.Error, e.Detail = errorCode(err), errorDetail(err)
	}
	if reportErr := s.api(ctx, "result", boundedReport(e), nil); reportErr != nil {
		return reportErr
	}
	return err
}

// Preserve the verdict and the digest of each complete failure within the runner endpoint's limit.
func boundedReport(e evidence) map[string]any {
	e.StaticRisk = compactStaticRisk(e.StaticRisk)
	body := map[string]any{"report": e}
	data, _ := json.Marshal(body)
	if len(data) <= 32<<10 {
		return body
	}
	for _, side := range [][]attempt{e.Base, e.Candidate} {
		for i, a := range side {
			side[i].Locations = nil
			if len(a.SelectedVersion) > 256 {
				side[i].SelectedVersion = ""
			}
			if chars := []rune(a.Failure); len(chars) > 320 {
				const suffixLength = len(" []") + 2*sha256.Size
				side[i].Failure = string(chars[:240]) + "…" + string(chars[len(chars)-suffixLength:])
			}
		}
	}
	e.Detail = string([]rune(e.Detail)[:min(256, len([]rune(e.Detail)))])
	body["report"] = e
	data, _ = json.Marshal(body)
	if len(data) > 32<<10 {
		e.StaticRisk = nil
		body["report"] = e
	}
	return body
}
