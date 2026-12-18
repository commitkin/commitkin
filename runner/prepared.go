package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"
)

// Docker commits the execution label and, on Desktop, metadata for our two
// temporary mounts. Neither mount is part of the committed filesystem.
func (r runtime) preparedRuntime(raw jsontext.Value) string {
	var config map[string]jsontext.Value
	var labels map[string]string
	if r.label == "" || json.Unmarshal(raw, &config) != nil ||
		config["Cmd"].Kind() != '[' || config["Entrypoint"].Kind() != '[' ||
		json.Unmarshal(config["Labels"], &labels) != nil || labels["commitkin.execution"] != r.label {
		return ""
	}
	delete(labels, "commitkin.execution")
	for _, prefix := range []string{"desktop.docker.io/binds/0/", "desktop.docker.io/binds/1/"} {
		target := labels[prefix+"Target"]
		if target != "" && (target == r.eco().mount || target == "/inputs/source.tar") {
			delete(labels, prefix+"Source")
			delete(labels, prefix+"SourceKind")
			delete(labels, prefix+"Target")
		}
	}
	if labels["desktop.docker.io/ports.scheme"] == "v2" {
		delete(labels, "desktop.docker.io/ports.scheme")
	}
	var err error
	config["Labels"], err = json.Marshal(labels, json.Deterministic(true))
	if err != nil {
		return ""
	}
	data, err := json.Marshal(config, json.Deterministic(true), jsontext.ReorderRawObjects(true))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

// Export the stopped container used for commit before cleanup. No archive
// entries are extracted and only the aggregate digest leaves the runner.
func (r runtime) preparedFiles(ctx context.Context, name string) string {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := r.dockerCommand(ctx, "export", name)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	digest := preparedDigest(out)
	out.Close()
	if digest == "" {
		cancel()
	}
	if cmd.Wait() != nil {
		return ""
	}
	return digest
}

func preparedDigest(stream io.Reader) string {
	const limit = 4 << 30
	input := &io.LimitedReader{R: stream, N: limit + 1}
	tr := tar.NewReader(input)
	entries := make(map[[32]byte][32]byte)
	buf := make([]byte, 32<<10)
	remaining := int64(limit)
	for {
		before := input.N
		h, err := tr.Next()
		if err == io.EOF {
			// archive/tar accepts EOF without an end marker. Require both
			// zero blocks and reject additional data other than tar padding.
			if before-input.N < 1024 || len(entries) == 0 {
				return ""
			}
			padding, err := io.ReadAll(io.LimitReader(input, 64<<10))
			if err != nil || input.N == 0 || len(padding) == 64<<10 || len(bytes.Trim(padding, "\x00")) != 0 {
				return ""
			}
			break
		}
		if err != nil || len(entries) >= 250000 || h.Size > remaining {
			return ""
		}
		remaining -= h.Size
		key := sha256.Sum256([]byte(h.Name))
		if _, duplicate := entries[key]; duplicate {
			return ""
		}
		// Timestamps and archive order vary between preparations. Keep file
		// bytes, links, permissions, ownership, devices and exported xattrs.
		hash := sha256.New()
		fmt.Fprintf(hash, "%d %q %d %d %d %d %d ", h.Typeflag, h.Linkname, h.Mode, h.Uid, h.Gid, h.Devmajor, h.Devminor)
		for _, k := range slices.Sorted(maps.Keys(h.Xattrs)) {
			fmt.Fprintf(hash, "%q=%q ", k, h.Xattrs[k])
		}
		fmt.Fprintf(hash, "%d\n", h.Size)
		if n, err := io.CopyBuffer(hash, tr, buf); err != nil || n != h.Size {
			return ""
		}
		entries[key] = [32]byte(hash.Sum(nil))
	}
	hash := sha256.New()
	for _, key := range slices.SortedFunc(maps.Keys(entries), func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) }) {
		sum := entries[key]
		hash.Write(key[:])
		hash.Write(sum[:])
	}
	return fmt.Sprintf("sha256:%x", hash.Sum(nil))
}
