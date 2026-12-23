package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	goruntime "runtime"
	"time"
)

type deviceCodes struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	URL        string `json:"verification_uri"`
	Expires    int    `json:"expires_in"`
	Interval   int    `json:"interval"`
}

type loginResponse struct {
	Login string `json:"login"`
	Token string `json:"access_token"`
	Error string `json:"error"`
}

var githubExpired = errors.New("GitHub authorization expired")
var loginName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)
var userCode = regexp.MustCompile(`^[A-Z]{4}-[A-Z]{4}$`)
var deviceCode = regexp.MustCompile(`^[0-9a-f]{64}$`)
var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,59}$`)

func runLogin(ctx context.Context, client *http.Client, args []string) error {
	action := args[0]
	args = args[1:]
	if action == "login" && len(args) > 0 && args[0] == "status" {
		action = "login status"
		args = args[1:]
	}
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	var manual, file bool
	if action == "login" {
		fs.BoolVar(&manual, "no-browser", false, "print the approval URL without opening a browser")
		fs.BoolVar(&file, "store-file", false, "save in a private plaintext file instead of the system keyring")
	}
	fs.Usage = func() {
		if action == "login" {
			fmt.Fprintln(fs.Output(), "Usage: commitkin login [--no-browser] [--store-file]\n       commitkin login status")
			fs.PrintDefaults()
		} else {
			fmt.Fprintln(fs.Output(), "Usage: commitkin "+action)
		}
		fmt.Fprintln(fs.Output(), "COMMITKIN_TOKEN overrides saved logins. Use commitkin logout to revoke the saved login.")
	}
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected arguments to commitkin " + action)
	}
	origin, err := cliOrigin()
	if err != nil {
		return err
	}
	c, err := loadCredential(origin)
	replacingLockedKeyring := file && errors.Is(err, keyringUnavailable)
	if err != nil && !replacingLockedKeyring {
		return err
	}
	if c.source == "COMMITKIN_TOKEN" && action != "login status" {
		return errors.New("COMMITKIN_TOKEN overrides saved logins. Unset it before running commitkin " + action)
	}
	if action == "logout" {
		return c.logout(ctx, client, origin)
	}
	var previousToken string
	if c.token != "" {
		login, err := c.account(ctx, client, origin)
		if errors.Is(err, githubExpired) {
			if c.source == "COMMITKIN_TOKEN" {
				return fmt.Errorf("%w. Sign in to %s/cli/login with the token owner's GitHub account", err, origin)
			}
			if action == "login status" {
				return fmt.Errorf("%w. Run commitkin login to sign in again", err)
			}
			fmt.Fprintln(os.Stderr, "GitHub authorization expired. Sign in again to approve this device.")
			previousToken = c.token
		} else if err != nil {
			return err
		}
		if login != "" {
			fmt.Printf("Logged in as @%s on %s using %s\n", login, origin, c.source)
			if action == "login" {
				fmt.Println("Run commitkin logout to switch accounts.")
			}
			return nil
		}
	}
	if action == "login status" {
		return fmt.Errorf("not logged in to %s. %s", origin, loginHint)
	}
	launch := openBrowser
	if manual {
		launch = nil
	}
	if err := loginDevice(ctx, client, origin, launch, file); err != nil {
		return err
	}
	if replacingLockedKeyring {
		fmt.Fprintln(os.Stderr, "The previous keyring login may still be active. Revoke it at", origin+"/cli#cli-devices")
	} else if previousToken != "" && revokeDevice(ctx, client, origin, previousToken) != nil {
		fmt.Fprintln(os.Stderr, "Could not revoke the previous login. Revoke it at", origin+"/cli#cli-devices")
	}
	return nil
}

func (c credential) logout(ctx context.Context, client *http.Client, origin string) error {
	if c.token == "" {
		fmt.Println("No saved login for", origin)
		return nil
	}
	if err := revokeDevice(ctx, client, origin, c.token); err != nil {
		return fmt.Errorf("could not revoke device. Saved login retained: %w", err)
	}
	if err := c.remove(origin); err != nil {
		return err
	}
	fmt.Println("Logged out of", origin)
	return nil
}

func (c credential) account(ctx context.Context, client *http.Client, origin string) (string, error) {
	resp, err := request(ctx, client, "GET", origin+"/api/cli/session", c.token, nil, http.StatusForbidden)
	if unauthorized(err) {
		if c.source == "COMMITKIN_TOKEN" {
			return "", errors.New("COMMITKIN_TOKEN rejected. Check your automation token")
		}
		return "", c.remove(origin)
	}
	if err != nil {
		return "", err
	}
	var account loginResponse
	if err := decodeLogin(resp, &account); err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusForbidden && account.Error == "github_authorization_expired" {
		return "", githubExpired
	}
	if resp.StatusCode != http.StatusOK || !loginName.MatchString(account.Login) {
		return "", errors.New("invalid login status response")
	}
	return account.Login, nil
}

func unauthorized(err error) bool {
	var status httpStatusError
	return errors.As(err, &status) && status.code == http.StatusUnauthorized
}

func revokeDevice(ctx context.Context, client *http.Client, origin, token string) error {
	resp, err := request(ctx, client, "DELETE", origin+"/api/cli/session", token, nil)
	if unauthorized(err) {
		return nil
	}
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func decodeLogin(resp *http.Response, target any) error {
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(target); err != nil {
		return errors.New("invalid login response")
	}
	return nil
}

func loginDevice(ctx context.Context, client *http.Client, origin string, launch func(string), file bool) error {
	name, _ := os.Hostname()
	if !hostLabel.MatchString(name) {
		name = "Commitkin CLI"
	}
	name += " (" + goruntime.GOOS + " " + goruntime.GOARCH + ")"
	resp, err := request(ctx, client, "POST", origin+"/api/cli/device/code", "", map[string]string{"device_name": name})
	if err != nil {
		return err
	}
	var codes deviceCodes
	if err := decodeLogin(resp, &codes); err != nil {
		return err
	}
	if !validVerificationURL(origin, codes.URL) || !userCode.MatchString(codes.UserCode) || !deviceCode.MatchString(codes.DeviceCode) ||
		codes.Interval < 1 || codes.Interval > 60 || codes.Expires < 1 || codes.Expires > 600 {
		return errors.New("invalid device authorization response")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(codes.Expires)*time.Second)
	defer cancel()
	fmt.Fprintf(os.Stderr, "Open %s\nEnter this code to authorize this device: %s\n", codes.URL, codes.UserCode)
	if launch != nil {
		launch(codes.URL)
	}
	fmt.Fprintln(os.Stderr, "Waiting for approval…")
	approved, err := codes.poll(ctx, client, origin)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && err != nil {
		return errors.New("login expired. Run commitkin login again")
	}
	if err != nil {
		return err
	}
	if err := saveCredential(origin, approved.Token, file); err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if revokeDevice(cleanup, client, origin, approved.Token) != nil {
			fmt.Fprintln(os.Stderr, "Could not revoke the unsaved login. Revoke it at", origin+"/cli#cli-devices")
		}
		return err
	}
	store := "system keyring"
	if file {
		store = "private plaintext file"
	}
	fmt.Printf("Logged in as @%s on %s\nCredentials saved to %s\n", approved.Login, origin, store)
	return nil
}

func openBrowser(url string) {
	opener := "xdg-open"
	if goruntime.GOOS == "darwin" {
		opener = "/usr/bin/open"
	}
	cmd := exec.Command(opener, url)
	if cmd.Start() != nil {
		fmt.Fprintln(os.Stderr, "Open the URL above in your browser to continue.")
		return
	}
	go cmd.Wait()
}

func (codes deviceCodes) poll(ctx context.Context, client *http.Client, origin string) (loginResponse, error) {
	interval := time.Duration(codes.Interval) * time.Second
	for {
		select {
		case <-ctx.Done():
			return loginResponse{}, ctx.Err()
		case <-time.After(interval):
		}
		resp, err := request(ctx, client, "POST", origin+"/api/cli/device/token", "",
			map[string]string{"device_code": codes.DeviceCode}, http.StatusBadRequest, http.StatusTooManyRequests)
		if err != nil {
			var network net.Error
			if errors.As(err, &network) && network.Timeout() {
				interval = min(interval*2, time.Minute)
				continue
			}
			return loginResponse{}, err
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			resp.Body.Close()
			interval += 5 * time.Second
			continue
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
			resp.Body.Close()
			return loginResponse{}, errors.New("unexpected device approval status")
		}
		var result loginResponse
		if err := decodeLogin(resp, &result); err != nil {
			return loginResponse{}, err
		}
		if resp.StatusCode == http.StatusOK && result.Error == "" && deviceTokenPattern.MatchString(result.Token) && loginName.MatchString(result.Login) {
			return result, nil
		}
		switch result.Error {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
		case "access_denied":
			return loginResponse{}, errors.New("device approval denied")
		case "expired_token":
			return loginResponse{}, errors.New("login expired. Run commitkin login again")
		default:
			return loginResponse{}, errors.New("invalid device approval response")
		}
	}
}
