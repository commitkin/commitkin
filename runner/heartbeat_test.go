package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestCIHeartbeat(t *testing.T) {
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://actions.example/token")
	for _, tc := range []struct {
		name        string
		statuses    []int
		finish      time.Duration
		cancel      bool
		wantTimes   []int
		wantReports int
	}{
		{"recovers", []int{500, 204}, 35 * time.Second, false, []int{30, 31}, 1},
		{"exhausted", []int{503, 503, 503}, time.Minute, false, []int{30, 31, 34}, 0},
		{"unauthorized", []int{401}, time.Minute, false, []int{30}, 0},
		{"revoked on retry", []int{500, 403}, time.Minute, false, []int{30, 31}, 0},
		{"finishes during backoff", []int{500}, 30500 * time.Millisecond, false, []int{30}, 1},
		{"cancelled during backoff", []int{500}, 30500 * time.Millisecond, true, []int{30}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var times []int
				var tokens atomic.Int32
				var reports int
				client := httpClient()
				client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
					status, body := 200, ""
					switch r.URL.Path {
					case "/token":
						body = fmt.Sprintf(`{"value":"token%d"}`, tokens.Add(1))
					case "/runner/id/inputs":
						select {
						case <-r.Context().Done():
							return nil, r.Context().Err()
						case <-time.After(tc.finish):
							if tc.cancel {
								cancel()
							}
							// Invalid archives exercise the normal failure report without Docker.
							body = "{}"
						}
					case "/runner/id/heartbeat":
						times = append(times, int(time.Since(start)/time.Second))
						if got := r.Header.Get("Authorization"); got != fmt.Sprintf("Bearer token%d", len(times)+1) {
							t.Errorf("unexpected identity %q", got)
						}
						if len(times) > len(tc.statuses) {
							return nil, errors.New("unexpected extra heartbeat")
						}
						status = tc.statuses[len(times)-1]
					case "/runner/id/result":
						reports++
					default:
						t.Errorf("unexpected request %s", r.URL.Path)
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
				})
				err := runCI(ctx, ciSession{client, "https://app.example", "id"}, 30*time.Second)
				if !slices.Equal(times, tc.wantTimes) || reports != tc.wantReports {
					t.Fatalf("heartbeats %v, reports %d, error %v", times, reports, err)
				}
				if tc.wantReports == 1 || tc.cancel {
					if time.Since(start) != tc.finish {
						t.Errorf("did not stop promptly: %s", time.Since(start))
					}
				}
				switch {
				case tc.cancel:
					if !errors.Is(err, context.Canceled) {
						t.Errorf("expected cancellation, got %v", err)
					}
				case tc.wantReports == 1:
					if errorCode(err) != "archive_unavailable" {
						t.Errorf("expected archive failure, got %v", err)
					}
				default:
					var status httpStatusError
					if !errors.As(err, &status) || status.code != tc.statuses[len(tc.statuses)-1] {
						t.Errorf("unexpected heartbeat error: %v", err)
					}
				}
			})
		})
	}
}

func TestHeartbeatRetriesTruncatedIdentity(t *testing.T) {
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://actions.example/token")
	synctest.Test(t, func(t *testing.T) {
		var tokens, posts int
		client := httpClient()
		client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/token" {
				tokens++
				body := `{"value":"oidc"}`
				if tokens == 1 {
					body = `{"value":`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			posts++
			return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
		})
		session := ciSession{client, "https://app.example", "id"}
		if err := session.heartbeat(t.Context()); err != nil || tokens != 2 || posts != 1 {
			t.Fatalf("tokens %d, heartbeat posts %d, error %v", tokens, posts, err)
		}
	})
}

func TestHeartbeatAttemptTimeout(t *testing.T) {
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://actions.example/token")
	synctest.Test(t, func(t *testing.T) {
		client := httpClient()
		client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/token" {
				time.Sleep(2 * time.Second)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"value":"oidc"}`))}, nil
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		start := time.Now()
		session := ciSession{client, "https://app.example", "id"}
		err := session.heartbeat(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 64*time.Second {
			t.Fatalf("heartbeat took %s: %v", time.Since(start), err)
		}
	})
}

func TestRetryableHeartbeat(t *testing.T) {
	for _, err := range []error{syscall.ECONNRESET, io.ErrUnexpectedEOF, httpStatusError{code: 408}, httpStatusError{code: 429}} {
		if !retryableHeartbeat(fmt.Errorf("request failed: %w", err)) {
			t.Errorf("did not retry %v", err)
		}
	}
	for _, err := range []error{context.Canceled, errors.New("missing Actions identity"), httpStatusError{code: 404}} {
		if retryableHeartbeat(err) {
			t.Errorf("retried %v", err)
		}
	}
}
