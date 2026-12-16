package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type imageBuild struct {
	Dockerfile string   `json:"dockerfile"`
	Digest     string   `json:"dockerfile_sha256,omitempty"`
	Context    string   `json:"context_sha256,omitempty"`
	Skipped    []string `json:"skipped_scripts,omitempty"`
}

var pinnedBase = regexp.MustCompile(`^FROM [a-zA-Z0-9./_:-]+@sha256:[a-f0-9]{64}$`)

// Keep the reviewed subset small. In particular, no alternative frontends,
// additional stages, external COPY sources, build mounts or remote ADDs.
func supportedDockerfile(data []byte) bool {
	if bytes.ContainsAny(data, "\x00\r") || bytes.Contains(data, []byte(`\\`)) || bytes.Contains(data, []byte("<<")) {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\\\n", " "), "\n")
	if !pinnedBase.MatchString(lines[0]) {
		return false
	}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		instruction, value, ok := strings.Cut(line, " ")
		if !ok || strings.HasPrefix(strings.TrimSpace(value), "--") {
			return false
		}
		switch instruction {
		case "COPY", "ENV", "RUN":
		default:
			return false
		}
	}
	return true
}

// Strip only Git's source/ prefix. Never unpack a repository on the host or
// let Docker use the caller's working directory as a build context.
func (b *imageBuild) writeContext(source string, out io.Writer) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > 512<<20 {
		return errors.New("consumer build context exceeds 512 MiB or is unreadable")
	}
	hash := sha256.New()
	dst := tar.NewWriter(io.MultiWriter(out, hash))
	src := tar.NewReader(file)
	var found bool
	for {
		h, err := src.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader || h.Typeflag == tar.TypeDir {
			continue
		}
		name, ok := strings.CutPrefix(h.Name, "source/")
		if !ok || !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") || h.Typeflag != tar.TypeReg {
			return errors.New("image context requires regular files with local paths and no symlinks")
		}
		if err := dst.WriteHeader(&tar.Header{Name: name, Size: h.Size, Mode: h.Mode, ModTime: h.ModTime}); err != nil {
			return err
		}
		if name == b.Dockerfile {
			data, err := io.ReadAll(io.LimitReader(src, (128<<10)+1))
			if err != nil || found || len(data) > 128<<10 || !supportedDockerfile(data) {
				return errors.New("expected one reviewed Dockerfile up to 128 KiB starting with a digest-pinned FROM followed by ENV, COPY or RUN without instruction flags")
			}
			found = true
			digest := fmt.Sprintf("%x", sha256.Sum256(data))
			if b.Digest != "" && b.Digest != digest {
				return errors.New("archived Dockerfile differs from the pinned source")
			}
			b.Digest = digest
			if _, err = dst.Write(data); err != nil {
				return err
			}
		} else if _, err := io.Copy(dst, src); err != nil {
			return err
		}
	}
	if !found {
		return errors.New("reviewed Dockerfile missing from the pinned consumer archive")
	}
	if err := dst.Close(); err != nil {
		return err
	}
	b.Context = fmt.Sprintf("%x", hash.Sum(nil))
	return nil
}

// Use only the local daemon. A fresh Docker home prevents proxy injection and
// registry authentication. An empty search path disables credential helpers.
func (r *runtime) buildImage(ctx context.Context, consumer, tag string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	archive, err := os.CreateTemp(r.work, "context-*.tar")
	if err != nil {
		return err
	}
	defer archive.Close()
	b := r.settings.Build
	if err = b.writeContext(consumer, archive); err != nil {
		return err
	}
	if _, err = archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	host, err := exec.CommandContext(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
	endpoint := strings.TrimSpace(string(host))
	if err != nil || !strings.HasPrefix(endpoint, "unix:///") {
		return errors.New("reviewed image builds require a local Docker Unix socket")
	}
	plugin, err := exec.CommandContext(ctx, "docker", "info", "--format", `{{range .ClientInfo.Plugins}}{{if eq .Name "buildx"}}{{.Path}}{{end}}{{end}}`).Output()
	buildx := strings.TrimSpace(string(plugin))
	if err != nil || !filepath.IsAbs(buildx) {
		return errors.New("reviewed image builds require the Docker Buildx plugin")
	}
	home, err := os.MkdirTemp(r.work, "docker-")
	if err != nil {
		return err
	}
	r.dockerEnv = []string{"HOME=" + home, "DOCKER_CONFIG=" + home, "DOCKER_HOST=" + endpoint, "PATH=" + home}
	cmd := exec.CommandContext(ctx, buildx, "build", "--builder", "default", "--platform", "linux/amd64", "--load", "--tag", tag,
		"--ulimit", "cpu=600", "--ulimit", "data=4294967296", "--ulimit", "nproc=512", "--ulimit", "fsize=1073741824",
		"--file", b.Dockerfile, "-")
	cmd.Dir, cmd.Env, cmd.Stdin = home, r.dockerEnv, archive
	fmt.Fprintf(os.Stderr, "Building reviewed %s (%s) from the pinned consumer archive for linux/amd64\n", b.Dockerfile, b.Digest)
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("reviewed image build failed, check Buildx, linux/amd64 support and public dependencies: %w", err)
	}
	id, err := r.dockerCommand(ctx, "image", "inspect", "--format", "{{.Id}}", tag).Output()
	r.image = strings.TrimSpace(string(id))
	if err != nil || !imageDigest.MatchString(r.image) {
		return errors.New("could not resolve the built image to an immutable ID")
	}
	return nil
}

func (r runtime) dockerCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = r.dockerEnv
	return cmd
}
