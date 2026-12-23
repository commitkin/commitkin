package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zalando/go-keyring"
)

const (
	keyringService = "Commitkin CLI"
	loginHint      = "run commitkin login or set COMMITKIN_TOKEN"
)

var deviceTokenPattern = regexp.MustCompile(`^commitkin_cli_[0-9a-f]{64}$`)
var keyringUnavailable = errors.New("system keyring unavailable. Unlock it or run commitkin login --store-file to use a private plaintext file")

type credential struct {
	token, source string
}

func cliOrigin() (string, error) {
	raw := os.Getenv("COMMITKIN_URL")
	if raw == "" {
		return "https://app.commitkin.com", nil
	}
	return parseServiceURL(raw, true)
}

func validVerificationURL(origin, raw string) bool {
	expected, err := url.Parse(origin + "/cli/login")
	if err != nil {
		return false
	}
	actual, err := url.Parse(raw)
	if err != nil || actual.User != nil || actual.ForceQuery || actual.RawQuery != "" || strings.Contains(raw, "#") {
		return false
	}
	for _, u := range []*url.URL{expected, actual} {
		if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
			u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
		}
	}
	return actual.Scheme == expected.Scheme && strings.EqualFold(actual.Host, expected.Host) &&
		actual.EscapedPath() == expected.EscapedPath()
}

func localPreview(u *url.URL) bool {
	return u.Scheme == "http" && strings.HasSuffix(u.Hostname(), ".localhost") && u.Port() != ""
}

func cliCredential() (string, string, error) {
	origin, err := cliOrigin()
	if err != nil {
		return "", "", err
	}
	c, err := loadCredential(origin)
	if err != nil {
		return "", "", err
	}
	if c.token == "" {
		return "", "", errors.New(loginHint)
	}
	return origin, c.token, nil
}

func credentialPath(origin string) (string, error) {
	config, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(config) {
		return "", errors.New("cannot locate user configuration directory")
	}
	return filepath.Join(config, "commitkin", fmt.Sprintf("%x", sha256.Sum256([]byte(origin)))), nil
}

func loadCredential(origin string) (credential, error) {
	if token := os.Getenv("COMMITKIN_TOKEN"); token != "" {
		return credential{token, "COMMITKIN_TOKEN"}, nil
	}
	path, err := credentialPath(origin)
	if err != nil {
		return credential{}, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return credential{}, nil
	}
	if err != nil {
		return credential{}, err
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 256 {
		return credential{}, errors.New("unsafe Commitkin credential file or directory permissions")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return credential{}, err
	}
	c := credential{string(data), "private file"}
	// A non-secret marker avoids unlocking the keyring on machines without a login.
	if c.token == "keyring" {
		c.source = "system keyring"
		c.token, err = keyring.Get(keyringService, filepath.Base(path))
		if errors.Is(err, keyring.ErrNotFound) {
			return credential{}, nil
		}
		if err != nil {
			return credential{}, keyringUnavailable
		}
	}
	if !deviceTokenPattern.MatchString(c.token) {
		return credential{}, errors.New("invalid saved Commitkin credential")
	}
	return c, nil
}

func saveCredential(origin, token string, storeFile bool) error {
	path, err := credentialPath(origin)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("Commitkin configuration directory must be private (0700)")
	}
	f, err := os.CreateTemp(dir, ".login-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	value := token
	if !storeFile {
		value = "keyring"
	}
	_, err = f.WriteString(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	key := filepath.Base(path)
	if !storeFile {
		if err := keyring.Set(keyringService, key, token); err != nil {
			return keyringUnavailable
		}
		if saved, err := keyring.Get(keyringService, key); err != nil || saved != token {
			keyring.Delete(keyringService, key)
			return keyringUnavailable
		}
	}
	if err := os.Rename(f.Name(), path); err != nil {
		if !storeFile {
			keyring.Delete(keyringService, key)
		}
		return err
	}
	return nil
}

func (c credential) remove(origin string) error {
	path, err := credentialPath(origin)
	if err != nil {
		return err
	}
	if c.source == "system keyring" {
		if err := keyring.Delete(keyringService, filepath.Base(path)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return errors.New("could not remove credential from system keyring")
		}
	}
	return os.Remove(path)
}
