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

const buildPlatform = "linux/amd64"

type imageBuild struct {
	ContextType   string   `json:"context_type"`
	Platform      string   `json:"platform"`
	Dockerfile    string   `json:"dockerfile"`
	Repository    string   `json:"dockerfile_repository,omitempty"`
	Revision      string   `json:"dockerfile_revision,omitempty"`
	Digest        string   `json:"dockerfile_sha256,omitempty"`
	Context       string   `json:"context_sha256,omitempty"`
	Skipped       []string `json:"skipped_scripts,omitempty"`
	PreparedImage string   `json:"prepared_image,omitempty"`
	Reused        bool     `json:"reused,omitempty"`
	reuseID       string
	recorded      *environment
	prefix        string
	stdin         string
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

var stageName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
var stagePath = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+$`)

// Stdin has no filesystem context. Permit one optional named source stage,
// and only literal copies from that stage into the final pinned image.
func supportedStdinDockerfile(data string) bool {
	if strings.ContainsAny(data, "\x00\r\\") || strings.Contains(data, "<<") {
		return false
	}
	lines := strings.Split(strings.TrimRight(data, "\n"), "\n")
	base, stage, named := strings.Cut(lines[0], " AS ")
	if !pinnedBase.MatchString(base) {
		return false
	}
	lines = lines[1:]
	if named {
		if !stageName.MatchString(stage) || len(lines) == 0 || !pinnedBase.MatchString(lines[0]) {
			return false
		}
		lines = lines[1:]
	}
	copied := false
	for i, line := range lines {
		instruction, value, ok := strings.Cut(line, " ")
		if !ok || strings.TrimSpace(value) == "" {
			return false
		}
		switch instruction {
		case "ENV", "RUN":
			if strings.HasPrefix(strings.TrimSpace(value), "--") {
				return false
			}
		case "ENTRYPOINT":
			if value != "[]" || i != len(lines)-1 {
				return false
			}
		case "COPY":
			args := strings.Split(value, " ")
			if !named || len(args) != 3 || args[0] != "--from="+stage || !stagePath.MatchString(args[1]) || !stagePath.MatchString(args[2]) {
				return false
			}
			copied = true
		default:
			return false
		}
	}
	return !named || copied
}

// Validate continuations only in plain RUN bodies. Send the original bytes
// to Buildx, never the joined representation used for instruction checks.
func (b imageBuild) supportedStdin() bool {
	if b.Revision == "" {
		return supportedStdinDockerfile(b.stdin)
	}
	lines := strings.Split(b.stdin, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		body, run := strings.CutPrefix(line, "RUN ")
		for strings.HasSuffix(line, " \\") {
			if !run || strings.TrimSpace(strings.TrimSuffix(body, " \\")) == "" || i+1 >= len(lines) {
				return false
			}
			i++
			line = lines[i]
			body = strings.TrimLeft(line, " \t")
			if body == line || body == "" || strings.HasPrefix(body, "#") || strings.HasPrefix(body, "--") {
				return false
			}
		}
	}
	return supportedStdinDockerfile(strings.ReplaceAll(b.stdin, " \\\n", " "))
}

// Strip only the pinned consumer prefix. Never unpack a repository on the host or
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
		name, ok := strings.CutPrefix(h.Name, b.prefix)
		if b.prefix == "" || !ok || !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") || h.Typeflag != tar.TypeReg {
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

func (b *imageBuild) requestReuse(id string, recorded *environment) error {
	if !imageDigest.MatchString(id) || !recorded.comparable() || recorded.Platform != buildPlatform || recorded.Postgres != "" {
		return errors.New("--reuse-image requires a local sha256:ID and a recorded linux/amd64 image and config without a database")
	}
	b.reuseID, b.recorded = id, recorded
	return nil
}

// Use only the local daemon. A fresh Docker home prevents proxy injection and
// registry authentication. An empty search path disables credential helpers.
func (r *runtime) buildImage(ctx context.Context, consumer, tag string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	b := r.settings.Build
	b.Reused, b.PreparedImage = false, ""
	var input io.Reader
	var fileArgs []string
	switch b.ContextType {
	case "empty":
		if b.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(b.stdin))) {
			return errors.New("stdin Dockerfile differs from the pinned source")
		}
		if !b.supportedStdin() {
			return errors.New("expected the reviewed stdin Dockerfile with digest-pinned FROM, optional named source stage and matching COPY --from, plain ENV or RUN and optional final ENTRYPOINT []")
		}
		input = strings.NewReader(b.stdin)
	case "consumer_archive":
		archive, err := os.CreateTemp(r.work, "context-*.tar")
		if err != nil {
			return err
		}
		defer archive.Close()
		if err = b.writeContext(consumer, archive); err != nil {
			return err
		}
		if _, err = archive.Seek(0, io.SeekStart); err != nil {
			return err
		}
		input = archive
		fileArgs = []string{"--file", b.Dockerfile}
	default:
		return errors.New("unknown image build context")
	}
	host, err := exec.CommandContext(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
	endpoint := strings.TrimSpace(string(host))
	if err != nil || !strings.HasPrefix(endpoint, "unix:///") {
		return errors.New("reviewed image builds require a local Docker Unix socket")
	}
	home, err := os.MkdirTemp(r.work, "docker-")
	if err != nil {
		return err
	}
	r.dockerEnv = []string{"HOME=" + home, "DOCKER_CONFIG=" + home, "DOCKER_HOST=" + endpoint, "PATH=" + home}
	if b.reuseID != "" {
		r.image = b.reuseID
		return nil
	}
	plugin, err := exec.CommandContext(ctx, "docker", "info", "--format", `{{range .ClientInfo.Plugins}}{{if eq .Name "buildx"}}{{.Path}}{{end}}{{end}}`).Output()
	buildx := strings.TrimSpace(string(plugin))
	if err != nil || !filepath.IsAbs(buildx) {
		return errors.New("reviewed image builds require the Docker Buildx plugin")
	}
	args := []string{"build", "--builder", "default", "--platform", buildPlatform, "--load", "--tag", tag,
		"--ulimit", "cpu=600", "--ulimit", "data=4294967296", "--ulimit", "nproc=512", "--ulimit", "fsize=1073741824"}
	args = append(args, fileArgs...)
	cmd := exec.CommandContext(ctx, buildx, append(args, "-")...)
	cmd.Dir, cmd.Env, cmd.Stdin = home, r.dockerEnv, input
	fmt.Fprintf(os.Stderr, "Building reviewed %s (%s) with %s context for %s\n", b.Dockerfile, b.Digest, b.ContextType, buildPlatform)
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
