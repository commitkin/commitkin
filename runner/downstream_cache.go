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
	identity, err := json.Marshal([]any{run.Stage, checksum(PythonSuite), checksum(downstreamPython), run.adapter, checksum(RustSuite), checksum(NpmSuite), checksum(RubySuite), r.image, r.platform, treeDigest, input, scm})
	if err != nil {
		return "", err
	}
	prefix := filepath.Join(o.cache, checksum(identity))
	local := filepath.Join(r.work, name)
	data, err := readBoundedFile(prefix+".sha256", 64)
	if err == nil {
		digest := string(data)
		if !digestPattern.MatchString(digest) {
			return "", errors.New("invalid dependency cache record")
		}
		if err = copyDependencyArchive(prefix+".tar", local, digest); err != nil {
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
	temp, err := os.MkdirTemp(o.cache, ".prepare-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	archive := filepath.Join(temp, name)
	if err = copyDependencyArchive(local, archive, digest); err != nil {
		return "", err
	}
	if err = os.Link(archive, prefix+".tar"); err != nil {
		if errors.Is(err, os.ErrExist) {
			return digest, nil
		}
		return "", err
	}
	return digest, saveSnapshot(prefix+".sha256", []byte(digest))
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
	if err = errors.Join(err, target.Close()); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return errors.New("dependency cache integrity mismatch")
	}
	return nil
}
