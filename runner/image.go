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
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var imageDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var platformName = regexp.MustCompile(`^[a-z0-9_]+/[a-z0-9_]+(/[a-z0-9_.-]+)?$`)

type imagePlatform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

func (p imagePlatform) name() string {
	name := p.OS + "/" + p.Architecture
	if p.Variant != "" {
		name += "/" + p.Variant
	}
	if !platformName.MatchString(name) {
		return ""
	}
	return name
}

type descriptor struct {
	MediaType string        `json:"mediaType"`
	Digest    string        `json:"digest"`
	Platform  imagePlatform `json:"platform"`
}

type imageInspection struct {
	Os, Architecture, Variant string
	ID                        string `json:"Id"`
	Descriptor                *descriptor
	GraphDriver               struct{ Name string }
	Config                    jsontext.Value
}

// Inspect the immutable ID used for execution. For replay select the recorded
// platform explicitly, even if the Docker client now defaults to another one.
func (r runtime) localImage(ctx context.Context, id, platform string) (imageInspection, string) {
	var img imageInspection
	if !imageDigest.MatchString(id) {
		return img, ""
	}
	args := []string{"image", "inspect", "--format", "{{json .}}"}
	if platform != "" {
		args = append(args, "--platform="+platform)
	}
	data, err := r.dockerCommand(ctx, append(args, id)...).Output()
	if err != nil || json.Unmarshal(data, &img) != nil || img.ID != id || img.Os == "unknown" || img.Architecture == "unknown" {
		return img, ""
	}
	return img, (imagePlatform{img.Os, img.Architecture, img.Variant}).name()
}

// A registry lookup is only needed for descriptor IDs, and never resolves a mutable tag.
func (r runtime) inspectImage(ctx context.Context, ref, id string) (platform, config, settings string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	img, platform := r.localImage(ctx, id, "")
	if platform == "" {
		return "", "", ""
	}
	settings = r.preparedRuntime(img.Config)
	if img.Descriptor == nil {
		// Classic graph drivers expose the config digest directly. An
		// unknown store or old API may instead have omitted a descriptor.
		switch img.GraphDriver.Name {
		case "overlay2", "aufs", "btrfs", "zfs", "vfs", "devicemapper", "fuse-overlayfs":
			return platform, id, settings
		}
		return platform, "", ""
	}
	if img.Descriptor.Digest != id {
		return platform, "", ""
	}
	if strings.HasPrefix(ref, "sha256:") {
		return platform, r.savedConfig(ctx, *img.Descriptor, platform), settings
	}
	repo, _, _ := strings.Cut(ref, "@")
	if tag := strings.LastIndex(repo, ":"); tag > strings.LastIndex(repo, "/") {
		repo = repo[:tag]
	}
	return platform, configDigest(*img.Descriptor, platform, func(digest string) []byte {
		cmd := exec.CommandContext(ctx, "docker", "buildx", "imagetools", "inspect", "--raw", repo+"@"+digest)
		var out limitedLog
		cmd.Stdout = &out
		if cmd.Run() != nil || out.overflow {
			return nil
		}
		return out.Bytes()
	}), settings
}

const (
	ociIndex       = "application/vnd.oci.image.index.v1+json"
	dockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	ociManifest    = "application/vnd.oci.image.manifest.v1+json"
	dockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
)

// Follow only a unique platform match and authenticate every manifest
// against its parent. Unknown formats and unavailable metadata stay unknown.
func configDigest(d descriptor, platform string, fetch func(string) []byte) string {
	for depth := 0; depth < 2; depth++ {
		if !imageDigest.MatchString(d.Digest) || !platformName.MatchString(platform) ||
			(d.Platform != (imagePlatform{}) && d.Platform.name() != platform) {
			return ""
		}
		data := fetch(d.Digest)
		var doc struct {
			SchemaVersion int          `json:"schemaVersion"`
			MediaType     string       `json:"mediaType"`
			Manifests     []descriptor `json:"manifests"`
			Config        descriptor   `json:"config"`
		}
		if fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != d.Digest || json.Unmarshal(data, &doc) != nil ||
			doc.SchemaVersion != 2 || doc.MediaType != d.MediaType {
			return ""
		}
		switch doc.MediaType {
		case ociIndex, dockerList:
			var matches []descriptor
			for _, child := range doc.Manifests {
				if !imageDigest.MatchString(child.Digest) || child.Platform.name() == "" || (child.MediaType != ociManifest && child.MediaType != dockerManifest) {
					return ""
				}
				if child.Platform.name() == platform {
					matches = append(matches, child)
				}
			}
			if len(matches) != 1 {
				return ""
			}
			d = matches[0]
		case ociManifest, dockerManifest:
			if imageDigest.MatchString(doc.Config.Digest) && (doc.Config.MediaType == "application/vnd.oci.image.config.v1+json" ||
				doc.Config.MediaType == "application/vnd.docker.container.image.v1+json") {
				return doc.Config.Digest
			}
			return ""
		default:
			return ""
		}
	}
	return ""
}

// Locally built images may have no registry copy. Stream the daemon's OCI
// export by immutable ID. Never extract files or resolve an archive tag.
func (r runtime) savedConfig(ctx context.Context, root descriptor, platform string) string {
	cmd := r.dockerCommand(ctx, "image", "save", root.Digest)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	config := archiveConfig(out, root, platform)
	if config != "" {
		// Drain trailing tar padding before waiting for the CLI to finish.
		if _, err := io.Copy(io.Discard, out); err != nil {
			config = ""
		}
	}
	out.Close()
	if cmd.Wait() != nil {
		return ""
	}
	return config
}

func archiveConfig(stream io.Reader, root descriptor, platform string) string {
	// Blobs can arrive in any order. Bound retained JSON, skipping layers.
	tr := tar.NewReader(stream)
	blobs := make(map[string][]byte)
	remaining := 16 << 20
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ""
		}
		hex, ok := strings.CutPrefix(h.Name, "blobs/sha256/")
		if !ok || !digestPattern.MatchString(hex) || h.Typeflag != tar.TypeReg || h.Size > 1<<20 {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return ""
		}
		if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
			continue
		}
		digest := "sha256:" + hex
		remaining -= len(data)
		if remaining < 0 || len(blobs) >= 4096 || blobs[digest] != nil {
			return ""
		}
		blobs[digest] = data
	}
	digest := configDigest(root, platform, func(digest string) []byte { return blobs[digest] })
	data := blobs[digest]
	var config struct {
		imagePlatform
		RootFS struct {
			Type    string   `json:"type"`
			DiffIDs []string `json:"diff_ids"`
		} `json:"rootfs"`
	}
	if fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != digest || json.Unmarshal(data, &config) != nil ||
		config.name() != platform || config.RootFS.Type != "layers" || config.RootFS.DiffIDs == nil {
		return ""
	}
	for _, id := range config.RootFS.DiffIDs {
		if !imageDigest.MatchString(id) {
			return ""
		}
	}
	return digest
}
