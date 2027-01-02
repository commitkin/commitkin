package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The cache holds isolated immutable dependency preparation inputs ONLY.
// Never cache producer builds across revisions, verification outcomes, or test results.
func runCachedStage(ctx context.Context, cacheDir string, offline bool, key, dstPath string, buildFn func(dst string) error) (bool, error) {
	if cacheDir == "" {
		if offline {
			return false, errors.New("--offline-setup requires --cache-dir")
		}
		return false, buildFn(dstPath)
	}
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		return false, err
	}
	info, err := os.Lstat(cacheDir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return false, errors.New("use a private cache directory (mode 0700)")
	}
	entry := filepath.Join(cacheDir, key)
	data, err := readBoundedFile(filepath.Join(entry, "archive.sha256"), 64)
	if err == nil {
		digest := string(data)
		if !digestPattern.MatchString(digest) {
			return false, errors.New("invalid dependency cache record")
		}
		if err := copyDependencyArchive(filepath.Join(entry, "archive.tar"), dstPath, digest); err != nil {
			return false, err
		}
		return true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if offline {
		return false, errors.New("no matching cached dependency inputs (--offline-setup)")
	}
	if err := buildFn(dstPath); err != nil {
		return false, err
	}
	digest, err := fileSHA256(dstPath)
	if err != nil {
		return false, err
	}
	return false, publishDependencyArchive(entry, dstPath, digest)
}

// Publish both files in one atomic rename. Concurrent preparations can produce
// different bytes for the same inputs, so the first complete entry wins.
func publishDependencyArchive(entry, local, digest string) error {
	temp, err := os.MkdirTemp(filepath.Dir(entry), ".prepare-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	if err = copyDependencyArchive(local, filepath.Join(temp, "archive.tar"), digest); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(temp, "archive.sha256"), []byte(digest), 0600); err != nil {
		return err
	}
	if err = os.Rename(temp, entry); errors.Is(err, os.ErrExist) {
		_, err = os.Stat(filepath.Join(entry, "archive.sha256"))
	}
	return err
}

func copyDependencyArchive(src, dst, digest string) error {
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<30 {
		return errors.New("invalid dependency cache archive")
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	target, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0444)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(h, target), io.LimitReader(f, 2<<30))
	if err == nil {
		err = target.Chmod(0444)
	}
	if err = errors.Join(err, target.Close()); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return errors.New("dependency cache integrity mismatch")
	}
	return nil
}
