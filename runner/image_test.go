package main

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	rubyIndex    = "sha256:414d93f64867bcb587aefa61cb77141a2464f0bb9cff30a05044c6341c0a9450"
	rubyManifest = "sha256:b02edfdea7fbaa5ae8e31d6798549aa2d8970fa50e1699d625066172840d3f56"
	rubyConfig   = "sha256:873c9a6c25d9f52526e87dd26efd0bb3101e46428925e23f521be83f1ce7ca20"
)

func TestConfigDigest(t *testing.T) {
	blobs := make(map[string][]byte)
	fetch := func(digest string) []byte { return blobs[digest] }
	store := func(media, body string) descriptor {
		b := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,%s}`, media, body))
		d := descriptor{MediaType: media, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(b))}
		blobs[d.Digest] = b
		return d
	}
	manifest := store(ociManifest, fmt.Sprintf(`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q}`, rubyConfig))
	child := fmt.Sprintf(`{"platform":{"os":"linux","architecture":"amd64"},"mediaType":%q,"digest":%q}`, ociManifest, manifest.Digest)
	index := store(ociIndex, `"manifests":[`+child+`,`+strings.Replace(child, "amd64", "arm64", 1)+`]`)
	for _, d := range []descriptor{index, manifest} {
		if got := configDigest(d, "linux/amd64", fetch); got != rubyConfig {
			t.Fatalf("%s returned %q", d.MediaType, got)
		}
	}
	for _, tc := range []struct {
		name     string
		root     descriptor
		platform string
	}{
		{"ambiguous", store(ociIndex, `"manifests":[`+child+`,`+child+`]`), "linux/amd64"},
		{"wrong platform", index, "linux/s390x"},
		{"wrong variant", index, "linux/arm64/v8"},
		{"missing platform", index, ""},
		{"not a digest", store(ociManifest, `"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"ruby:latest"}`), "linux/amd64"},
		{"missing descriptor", descriptor{}, "linux/amd64"},
		{"wrong type", descriptor{Digest: index.Digest, MediaType: ociManifest}, "linux/amd64"},
		{"duplicate key", store(ociIndex, `"manifests":[],"manifests":[`+child+`]`), "linux/amd64"},
		{"unlabelled sibling", store(ociIndex, `"manifests":[{},`+child+`]`), "linux/amd64"},
		{"unavailable", descriptor{Digest: rubyIndex, MediaType: ociIndex}, "linux/amd64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := configDigest(tc.root, tc.platform, fetch); got != "" {
				t.Fatal(got)
			}
		})
	}
	for _, d := range []descriptor{index, manifest} {
		original := blobs[d.Digest]
		blobs[d.Digest] = append(original, ' ')
		if got := configDigest(index, "linux/amd64", fetch); got != "" {
			t.Fatalf("trusted altered %s", d.MediaType)
		}
		blobs[d.Digest] = original
	}
}

func TestParityRequiresComparableEvidence(t *testing.T) {
	sum := strings.Repeat("a", 64)
	pass := attempt{Status: "pass", Artifact: sum, Installed: sum, Dependencies: sum, DependencySchema: "rubygems-v2"}
	fail := pass
	fail.Status, fail.Failure = "fail", "original failure"
	sample := func(id string) evidence {
		return evidence{Environment: &environment{Image: id, ImageConfig: rubyConfig, Platform: "linux/amd64"}, Base: []attempt{pass}, Candidate: []attempt{fail, fail}}
	}
	for _, tc := range []struct {
		name   string
		change func(*evidence, *evidence)
		want   []string
	}{
		{"index vs config", func(ci, local *evidence) {}, nil},
		{"manifest vs config", func(ci, local *evidence) { ci.Environment.Image = rubyManifest }, nil},
		{"changed config", func(ci, local *evidence) { local.Environment.ImageConfig = "sha256:" + sum }, []string{"image_or_platform"}},
		{"changed platform", func(ci, local *evidence) { local.Environment.Platform = "linux/arm64" }, []string{"image_or_platform"}},
		{"different preparation", func(ci, local *evidence) {
			ci.Environment.PreparedImage, ci.Environment.PreparedConfig, ci.Environment.PreparedPlatform = rubyManifest, rubyConfig, buildPlatform
			local.Environment.PreparedImage, local.Environment.PreparedConfig, local.Environment.PreparedPlatform = rubyIndex, "sha256:"+sum, buildPlatform
		}, []string{"prepared_image_changed"}},
		{"missing preparation", func(ci, local *evidence) {
			local.Environment.PreparedImage = rubyIndex
		}, []string{"prepared_image_unknown"}},
		{"postgres added", func(ci, local *evidence) {
			local.Environment.Postgres, local.Environment.PostgresConfig, local.Environment.PostgresPlatform = rubyIndex, rubyConfig, "linux/amd64"
		}, []string{"image_or_platform"}},
		{"legacy image", func(ci, local *evidence) { ci.Environment.Image = rubyConfig; ci.Environment.ImageConfig = "" }, []string{"original_image_unknown"}},
		{"absent", func(ci, local *evidence) { ci.Environment = nil }, []string{"original_image_unknown"}},
		{"missing platform", func(ci, local *evidence) { ci.Environment.Platform = "" }, []string{"original_image_unknown"}},
		{"unverified postgres", func(ci, local *evidence) { local.Environment.Postgres = rubyIndex }, []string{"local_image_unknown"}},
		{"invalid digest", func(ci, local *evidence) { local.Environment.ImageConfig = "ruby:latest" }, []string{"local_image_unknown"}},
		{"legacy dependencies", func(ci, local *evidence) {
			ci.Base[0].DependencySchema = ""
			for i := range ci.Candidate {
				ci.Candidate[i].DependencySchema = ""
			}
		}, []string{"dependency_schema"}},
		{"different dependencies", func(ci, local *evidence) {
			ci.Base[0].Dependencies = strings.Repeat("c", 64)
			for i := range ci.Candidate {
				ci.Candidate[i].Dependencies = ci.Base[0].Dependencies
			}
		}, []string{"dependency_fingerprint"}},
		{"package drift", func(ci, local *evidence) {
			ci.Base[0].Artifact = strings.Repeat("d", 64)
			ci.Base[0].Installed = ci.Base[0].Artifact
		}, []string{"rebuilt_package_bytes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ci, local := sample(rubyIndex), sample(rubyConfig)
			tc.change(&ci, &local)
			v := verify(ci, local, patch{failure: fail.Failure}, "rubygems")
			if v.Outcome != "reproduced" || !slices.Equal(tc.want, v.Differences) {
				t.Fatal(v)
			}
		})
	}
	mixed := sample(rubyIndex)
	mixed.Candidate[1].DependencySchema = ""
	if _, reason := mixed.verdict(); reason != "dependencies_changed" {
		t.Fatal(reason)
	}
}
