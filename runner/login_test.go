package main

import (
	"context"
	"encoding/json"
	"errors"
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
	"testing/synctest"
	"time"

	"github.com/zalando/go-keyring"
)

var testLoginToken = "commitkin_cli_" + strings.Repeat("a", 64)

func loginHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("COMMITKIN_TOKEN", "")
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
}

func TestLoginStores(t *testing.T) {
	for _, file := range []bool{true, false} {
		t.Run(fmt.Sprint("file=", file), func(t *testing.T) {
			loginHome(t)
			origin := "https://example.org"
			t.Setenv("COMMITKIN_URL", origin+"/")
			if err := saveCredential(origin, testLoginToken, file); err != nil {
				t.Fatal(err)
			}
			path, err := credentialPath(origin)
			if err != nil {
				t.Fatal(err)
			}
			for name, mode := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
				if info, err := os.Stat(name); err != nil || info.Mode().Perm() != mode {
					t.Fatal("unsafe permissions", name)
				}
			}
			data, err := os.ReadFile(path)
			if err != nil || strings.Contains(string(data), testLoginToken) != file {
				t.Fatal("wrong storage backend")
			}
			if host, token, err := cliCredential(); err != nil || host != origin || token != testLoginToken {
				t.Fatal("login was not resolved", err)
			}
			if other, err := loadCredential(origin + ":443"); err != nil || other.token != "" {
				t.Fatal("credential crossed servers")
			}
			t.Setenv("COMMITKIN_TOKEN", "automation")
			if _, token, err := cliCredential(); err != nil || token != "automation" {
				t.Fatal("environment token did not win")
			}
			for _, cmd := range []string{"login", "logout"} {
				if exit, _, diag := cliOutput(t, cmd); exit != 2 || !strings.Contains(diag, "COMMITKIN_TOKEN") {
					t.Fatal("environment token should block", cmd)
				}
			}
			t.Setenv("COMMITKIN_TOKEN", "")
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := loadCredential(origin); err == nil {
				t.Fatal("accepted nonprivate file")
			}
		})
	}
}

func TestDeviceLogin(t *testing.T) {
	loginHome(t)
	var polls, revocations atomic.Int32
	secret := strings.Repeat("b", 64)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/cli/device/code":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["device_name"] == "" || r.Header.Get("Authorization") != "" {
				t.Error("invalid start")
			}
			fmt.Fprintf(w, `{"verification_uri":"http://%s/cli/login","user_code":"WDJB-MJHT","device_code":"%s","expires_in":30,"interval":1}`, r.Host, secret)
		case "POST /api/cli/device/token":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["device_code"] != secret || r.URL.RawQuery != "" {
				t.Error("invalid poll")
			}
			if polls.Add(1) == 1 {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
				return
			}
			fmt.Fprintf(w, `{"login":"demo","access_token":"%s","token_type":"Bearer"}`, testLoginToken)
		case "GET /api/cli/session", "DELETE /api/cli/session":
			if r.Header.Get("Authorization") != "Bearer "+testLoginToken {
				t.Error("missing credential")
			}
			if r.Method == "DELETE" {
				revocations.Add(1)
				w.WriteHeader(204)
				return
			}
			fmt.Fprint(w, `{"login":"demo"}`)
		default:
			t.Error("unexpected login request")
		}
	}))
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	for _, args := range [][]string{{"login", "--no-browser"}, {"login", "status"}, {"login"}, {"logout"}} {
		code, out, diag := cliOutput(t, args...)
		if code != 0 || strings.Contains(out+diag, testLoginToken) || strings.Contains(out+diag, secret) {
			t.Fatal("login failed or disclosed credential", args)
		}
		if args[0] == "login" && !strings.Contains(out, "@demo") {
			t.Fatal("account missing")
		}
		if strings.Contains(diag, "WDJB-MJHT") != (len(args) == 2 && args[1] == "--no-browser") {
			t.Fatal("unexpected approval prompt")
		}
	}
	if polls.Load() != 2 || revocations.Load() != 1 {
		t.Fatal("wrong number of device requests")
	}
	if code, _, _ := cliOutput(t, "login", "status"); code != 2 {
		t.Fatal("still signed in")
	}
	keyring.MockInitWithError(errors.New("locked"))
	if code, _, diag := cliOutput(t, "login", "--no-browser"); code != 2 || !strings.Contains(diag, "--store-file") || revocations.Load() != 2 {
		t.Fatal("unsaved device was not revoked")
	}
	if _, _, err := cliCredential(); err == nil {
		t.Fatal("unexpected plaintext fallback")
	}
}

func TestLoginErrors(t *testing.T) {
	loginHome(t)
	for _, invalid := range []string{"http://example.org", "https://user@example.org", "http://example.localhost.evil:123", "https://example.org?query"} {
		t.Setenv("COMMITKIN_URL", invalid)
		if _, err := cliOrigin(); err == nil {
			t.Fatal("invalid server accepted")
		}
	}
	for _, reason := range []string{"access_denied", "expired_token"} {
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":"%s"}`, reason)
		}))
		codes := deviceCodes{DeviceCode: strings.Repeat("a", 64)}
		_, err := codes.poll(t.Context(), httpClient(), api.URL)
		api.Close()
		if err == nil || !strings.Contains(err.Error(), map[string]string{"access_denied": "denied", "expired_token": "expired"}[reason]) {
			t.Fatal("wrong poll result", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (deviceCodes{Interval: 5}).poll(ctx, httpClient(), ""); !errors.Is(err, context.Canceled) {
		t.Fatal("poll ignored cancellation")
	}
}

func TestLoginRejectsRedirectsAndStaleCredentials(t *testing.T) {
	loginHome(t)
	var status atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cli/session" {
			t.Error("followed redirect")
		}
		w.Header().Set("Location", "/other")
		w.WriteHeader(int(status.Load()))
	}))
	defer api.Close()
	t.Setenv("COMMITKIN_URL", api.URL)
	if err := saveCredential(api.URL, testLoginToken, true); err != nil {
		t.Fatal(err)
	}
	status.Store(302)
	if code, _, _ := cliOutput(t, "logout"); code != 2 {
		t.Fatal("redirect accepted")
	}
	if _, _, err := cliCredential(); err != nil {
		t.Fatal("failed logout discarded credential")
	}
	status.Store(401)
	if code, _, _ := cliOutput(t, "login", "status"); code != 2 {
		t.Fatal("accepted revoked token")
	}
	if _, _, err := cliCredential(); err == nil {
		t.Fatal("kept revoked credential")
	}
}

func TestLoginBrowserAndPolling(t *testing.T) {
	loginHome(t)
	synctest.Test(t, func(t *testing.T) {
		const origin = "http://demo.localhost:1355"
		t.Setenv("COMMITKIN_URL", origin)
		if host, err := cliOrigin(); err != nil || host != origin {
			t.Fatal("preview origin rejected")
		}
		if _, err := serviceURL(origin); err == nil {
			t.Fatal("CI accepted preview host")
		}
		var opened string
		var times []int
		start := time.Now()
		client := httpClient()
		client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "127.0.0.1:1355" || r.Host != "demo.localhost:1355" {
				t.Fatal("preview connection must use loopback")
			}
			status := 200
			var body string
			switch r.URL.Path {
			case "/api/cli/device/code":
				body = fmt.Sprintf(`{"verification_uri":"%s/cli/login","user_code":"WDJB-MJHT","device_code":"%s","expires_in":60,"interval":5}`, origin, strings.Repeat("c", 64))
			case "/api/cli/device/token":
				times = append(times, int(time.Since(start).Seconds()))
				switch len(times) {
				case 1:
					status = 429
				case 2:
					status = 400
					body = `{"error":"slow_down"}`
				default:
					body = fmt.Sprintf(`{"access_token":"%s","login":"demo"}`, testLoginToken)
				}
			default:
				t.Fatal("unexpected request")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		if err := loginDevice(t.Context(), client, origin, func(url string) { opened = url }, true); err != nil {
			t.Fatal(err)
		}
		if opened != origin+"/cli/login" || !slices.Equal(times, []int{5, 15, 30}) {
			t.Fatal("incorrect browser URL or polling schedule", opened, times)
		}
	})
}

func TestLoginRecovery(t *testing.T) {
	for _, reason := range []string{"expired GitHub authorization", "locked keyring"} {
		t.Run(reason, func(t *testing.T) {
			loginHome(t)
			locked := reason == "locked keyring"
			replacement := "commitkin_cli_" + strings.Repeat("c", 64)
			var revoked atomic.Bool
			var attempts atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/cli/session":
					if locked || r.Header.Get("Authorization") != "Bearer "+testLoginToken {
						t.Error("unexpected credential lookup")
					}
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{"error":"github_authorization_expired"}`)
				case "POST /api/cli/device/code":
					if r.Header.Get("Authorization") != "" {
						t.Error("sent old credential during authorization")
					}
					if attempts.Add(1) == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					fmt.Fprintf(w, `{"verification_uri":"http://%s/cli/login","user_code":"WDJB-MJHT","device_code":"%s","expires_in":30,"interval":1}`, r.Host, strings.Repeat("b", 64))
				case "POST /api/cli/device/token":
					fmt.Fprintf(w, `{"login":"demo","access_token":"%s","token_type":"Bearer"}`, replacement)
				case "DELETE /api/cli/session":
					if locked || r.Header.Get("Authorization") != "Bearer "+testLoginToken {
						t.Error("revoked wrong credential")
					}
					revoked.Store(true)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Error("unexpected request")
				}
			}))
			defer api.Close()
			t.Setenv("COMMITKIN_URL", api.URL)
			if err := saveCredential(api.URL, testLoginToken, false); err != nil {
				t.Fatal(err)
			}
			path, err := credentialPath(api.URL)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"login", "--no-browser"}
			if locked {
				keyring.MockInitWithError(errors.New("unavailable"))
				for _, cmd := range [][]string{args, {"login", "status"}, {"logout"}} {
					if exit, _, diag := cliOutput(t, cmd...); exit != 2 || !strings.Contains(diag, "--store-file") || attempts.Load() != 0 {
						t.Fatal("keyring bypass without opt-in")
					}
				}
				args = append(args, "--store-file")
			} else {
				if exit, _, diag := cliOutput(t, "login", "status"); exit != 2 || !strings.Contains(diag, "GitHub authorization expired") || !strings.Contains(diag, "commitkin login") {
					t.Fatal("missing reauthentication guidance")
				}
			}
			if exit, _, _ := cliOutput(t, args...); exit != 2 || revoked.Load() {
				t.Fatal("failed recovery discarded old login")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "keyring" {
				t.Fatal("failed recovery changed saved credential")
			}
			if exit, out, diag := cliOutput(t, args...); exit != 0 || !strings.Contains(out, "@demo") || !strings.Contains(diag, "WDJB-MJHT") || strings.Contains(diag+out, replacement) {
				t.Fatal("device reauthorization failed")
			}
			saved, err := loadCredential(api.URL)
			if err != nil || saved.token != replacement || (saved.source == "private file") != locked || revoked.Load() == locked {
				t.Fatal("wrong storage or revocation after recovery")
			}
		})
	}
}

func TestVerificationURL(t *testing.T) {
	for _, tc := range []struct {
		origin, verification string
		valid                bool
	}{
		{"https://example.test:443", "https://example.test/cli/login", true},
		{"https://example.test", "https://EXAMPLE.test:443/cli/login", true},
		{"http://localhost:80", "http://localhost/cli/login", true},
		{"http://[::1]:80", "http://[::1]/cli/login", true},
		{"https://example.test:8443/app", "https://example.test:8443/app/cli/login", true},
		{"https://example.test:8443", "https://example.test/cli/login", false},
		{"https://example.test", "http://example.test/cli/login", false},
		{"https://example.test", "https://example.test.other/cli/login", false},
		{"https://example.test", "https://user@example.test/cli/login", false},
		{"https://example.test", "https://example.test/cli/login?next=other", false},
		{"https://example.test", "https://example.test/cli/login#", false},
		{"https://example.test", "https://example.test/cli/login/", false},
		{"https://example.test", "https://example.test/cli%2flogin", false},
		{"https://example.test", "https://example.test/cli/other", false},
	} {
		if validVerificationURL(tc.origin, tc.verification) != tc.valid {
			t.Errorf("unexpected verification result for %s at %s", tc.verification, tc.origin)
		}
	}
}
