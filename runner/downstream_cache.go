package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The cache holds isolated dependency inputs only. Never cache verification,
// wheels built from producer source, test outcomes or authorizations.
func (run *downstreamRun) prepare(ctx context.Context, r runtime, o downstreamOptions, treeDigest string, input downstreamInput, scm string, mounts map[string]string, name string) (string, error) {
	if o.cache == "" {
		return r.downstreamArtifact(ctx, run.Stage, input, scm, mounts, name)
	}
	if err := os.MkdirAll(o.cache, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(o.cache)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("use a private cache directory (mode 0700)")
	}
	identity, err := json.Marshal([]any{run.Stage, checksum(PythonSuite), checksum(downstreamPython), run.adapter, checksum(RustSuite), checksum(RubySuite), r.image, r.platform, treeDigest, input, scm})
	if err != nil {
		return "", err
	}
	entry := filepath.Join(o.cache, checksum(identity))
	local := filepath.Join(r.work, name)
	data, err := readBoundedFile(filepath.Join(entry, "archive.sha256"), 64)
	if err == nil {
		digest := string(data)
		if !digestPattern.MatchString(digest) {
			return "", errors.New("invalid dependency cache record")
		}
		if err = copyDependencyArchive(filepath.Join(entry, "archive.tar"), local, digest); err != nil {
			return "", err
		}
		run.Reused = append(run.Reused, run.Stage)
		return digest, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if o.offline {
		return "", fmt.Errorf("no matching cached %s inputs", run.Stage)
	}
	digest, err := r.downstreamArtifact(ctx, run.Stage, input, scm, mounts, name)
	if err != nil {
		return "", err
	}
	return digest, publishDependencyArchive(entry, local, digest)
}

// Publish both files in one rename. Concurrent preparations can produce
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
	target, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444)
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
