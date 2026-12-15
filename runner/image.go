package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var imageDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var platformName = regexp.MustCompile(`^[a-z0-9_]+/[a-z0-9_]+(/[a-z0-9_.-]+)?$`)

type imagePlatform struct {
	OS, Architecture, Variant string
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
	MediaType, Digest string
	Platform          imagePlatform
}

type imageInspection struct {
	imagePlatform
	ID          string
	Descriptor  *descriptor
	GraphDriver struct{ Name string }
}

// Inspect the immutable ID used for execution. A registry lookup is only
// needed for descriptor IDs, and never resolves a mutable tag.
func inspectImage(ctx context.Context, ref, id string) (platform, config string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{json .}}", id).Output()
	var img imageInspection
	if err != nil || json.Unmarshal(data, &img) != nil || img.ID != id || !imageDigest.MatchString(id) {
		return "", ""
	}
	platform = img.name()
	if platform == "" {
		return "", ""
	}
	if img.Descriptor == nil {
		// Classic graph drivers expose the config digest directly. An
		// unknown store or old API may instead have omitted a descriptor.
		switch img.GraphDriver.Name {
		case "overlay2", "aufs", "btrfs", "zfs", "vfs", "devicemapper", "fuse-overlayfs":
			return platform, id
		}
		return platform, ""
	}
	if img.Descriptor.Digest != id || strings.HasPrefix(ref, "sha256:") {
		return platform, ""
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
	})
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
			SchemaVersion int
			MediaType     string
			Manifests     []descriptor
			Config        descriptor
		}
		if fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != d.Digest || json.Unmarshal(data, &doc) != nil ||
			doc.SchemaVersion != 2 || doc.MediaType != d.MediaType {
			return ""
		}
		switch doc.MediaType {
		case ociIndex, dockerList:
			var matches []descriptor
			for _, child := range doc.Manifests {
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
