package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exercise the same Docker CLI boundary used by CI and by the local replay.
// The fake daemon stops at the first container so no source is executed.
func localDescriptor(t *testing.T) (id, config, log string) {
	t.Helper()
	blobs := map[string]string{}
	blob := func(data string) string {
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		blobs[key] = data
		return "sha256:" + key
	}
	config = blob(`{"os":"linux","architecture":"amd64","rootfs":{"type":"layers","diff_ids":[]}}`)
	manifest := blob(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q},"layers":[]}`, ociManifest, config))
	id = blob(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},{"mediaType":%q,"digest":%q,"platform":{"os":"unknown","architecture":"unknown"}}]}`, ociIndex, ociManifest, manifest, ociManifest, rubyManifest))
	original := strings.TrimPrefix(config, "sha256:")
	dir := t.TempDir()
	log = filepath.Join(dir, "commands")
	save := func(name string) {
		if err := os.Rename(prefixedArchive(t, "blobs/sha256/", blobs), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	save("valid")
	blobs[original] += " "
	save("corrupt")
	delete(blobs, original)
	save("missing")
	script := fmt.Sprintf(`#!/bin/sh
cd "${0%%/*}"
echo "$@" >> commands
case "$*" in
 "context inspect "*) echo unix:///fixture ;;
 "image inspect --format {{.Id}} %s") echo %s ;;
 "image inspect --format {{json .}} %s")
 echo '{"Id":"%s","Os":"linux","Architecture":"amd64","Descriptor":{"digest":"%s","mediaType":"%s"}}' ;;
 "image save %s") /bin/cat "${EXPORT:-valid}"; exit "${STATUS:-0}" ;;
 *) exit 1 ;;
esac
`, id, id, id, id, id, ociIndex, id)
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return
}

func TestLocalDescriptorEvidence(t *testing.T) {
	id, config, _ := localDescriptor(t)
	if got, err := resolveImage(t.Context(), id); err != nil || got != id {
		t.Fatal(got, err)
	}
	for _, tc := range []struct{ archive, status, want string }{
		{"valid", "0", config}, {"missing", "0", ""}, {"corrupt", "0", ""}, {"valid", "1", ""},
	} {
		t.Setenv("EXPORT", tc.archive)
		t.Setenv("STATUS", tc.status)
		platform, got, _ := (runtime{}).inspectImage(t.Context(), id, id)
		if platform != buildPlatform || got != tc.want {
			t.Fatal(tc, platform, got)
		}
	}
}

func TestReuseReviewedWorkflows(t *testing.T) {
	for _, name := range []string{"checkout", "wrapped", "mesa", "ios", "scalar", "doctrine-orm", "laravel-framework", "monolog"} {
		t.Run(name, func(t *testing.T) {
			id, config, log := localDescriptor(t)
			input := inputs{packageFields: packageFields{Package: "sample"}, Command: []string{"run"}}
			workflow, doc := buildWorkflow(name == "wrapped"), testBase
			switch name {
			case "checkout", "wrapped":
				input.Ecosystem, input.Manifest, input.Lockfile, input.Framework = "python", "pyproject.toml", "requirements.txt", "unittest"
			case "mesa", "ios", "scalar":
				input.Ecosystem, input.Manifest, input.Lockfile = "rust", "Cargo.toml", "Cargo.lock"
				workflow, doc = stdinWorkflow(t, name), stdinFixture(t, name+".Dockerfile")
			default:
				input.Ecosystem, input.Manifest, input.Lockfile = "php", "composer.json", "composer.lock"
				workflow, doc = stdinFixture(t, name+".yml"), stdinFixture(t, name+".Dockerfile")
			}
			s, err := parseWorkflow([]byte(workflow), input.Ecosystem, true)
			if err != nil {
				t.Fatal(err)
			}
			b := s.Build
			b.prefix, b.stdin = consumerPrefix, doc
			if b.Digest == "" {
				b.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))
			}
			src := sources{Consumer: prefixedArchive(t, consumerPrefix, map[string]string{b.Dockerfile: doc})}
			ci := &environment{Image: rubyIndex, ImageConfig: rubyConfig, Platform: buildPlatform}
			if err := b.requestReuse(id, ci); err != nil {
				t.Fatal(err)
			}
			e, err := compare(t.Context(), input, s, src)
			if err == nil || !strings.Contains(err.Error(), "image_or_platform") || b.Reused || e.Environment.ImageConfig != config {
				t.Fatal(err, e, b)
			}
			calls, _ := os.ReadFile(log)
			if strings.Contains(string(calls), "run ") {
				t.Fatal(string(calls))
			}
			ci.ImageConfig = config
			e, err = compare(t.Context(), input, s, src)
			want, network := "prepare_failed", "default"
			if s.Prepared {
				want, network = "build_failed", "none"
			}
			if errorCode(err) != want || !b.Reused || ci.difference(e.Environment) != "" {
				t.Fatal(err, e, b)
			}
			calls, _ = os.ReadFile(log)
			for _, fragment := range []string{"run --pull=never --platform=linux/amd64", "--network " + network, " " + id + " "} {
				if !strings.Contains(string(calls), fragment) {
					t.Fatal(string(calls))
				}
			}
			v := verification{Differences: []string{"rebuilt_package_bytes"}}
			v.recordBuild(b)
			if slices.Contains(v.Differences, "reconstructed_image") || !slices.Contains(v.Differences, "rebuilt_package_bytes") || slices.Contains(v.Differences, "skipped_workflow_steps") != (name == "wrapped") {
				t.Fatal(v)
			}
			b.Digest = strings.Repeat("0", 64)
			if _, err = compare(t.Context(), input, s, src); errorCode(err) != "image_build_failed" {
				t.Fatal(err)
			}
		})
	}
}

func TestRejectUnverifiedReuse(t *testing.T) {
	for _, ci := range []*environment{nil, {}, {Image: rubyIndex, Platform: buildPlatform}, {Image: rubyIndex, ImageConfig: "tag", Platform: buildPlatform}, {Image: rubyIndex, ImageConfig: rubyConfig, Platform: "linux/arm64"}} {
		if err := (&imageBuild{}).requestReuse(rubyConfig, ci); err == nil {
			t.Fatal(ci)
		}
	}
	for _, args := range [][]string{{"--reuse-image=", "--build-image", strings.Repeat("a", 40), "--reproduce"}, {"--reuse-image", rubyConfig, "--reproduce"}, {"--build-image", strings.Repeat("a", 40), "--reuse-image", "tag", "--reproduce"}} {
		if code, out, _ := investigationOutput(t, args...); code != 2 || !strings.Contains(out, "reuse-image") {
			t.Fatal(code, out)
		}
	}
	v := verification{}
	v.recordBuild(&imageBuild{})
	if !slices.Equal(v.Differences, []string{"reconstructed_image"}) {
		t.Fatal(v)
	}
}

func TestBuildKitIdentityInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_IMAGE_DOCKER") != "1" {
		t.Skip("set COMMITKIN_IMAGE_DOCKER=1 for Docker image identity checks")
	}
	ctx := t.Context()
	build := func() *environment {
		t.Helper()
		dir := t.TempDir()
		for file, data := range map[string]string{"Dockerfile": "FROM scratch\nCOPY file /file\n", "file": randomName()} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		iid := filepath.Join(t.TempDir(), "iid")
		tag := randomName()
		t.Cleanup(func() { cleanupDocker("image", "rm", "--no-prune", tag) })
		cmd := exec.CommandContext(ctx, "docker", "build", "--platform", buildPlatform, "--iidfile", iid, "--tag", tag, dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		data, err := os.ReadFile(iid)
		if err != nil {
			t.Fatal(err)
		}
		id, err := resolveImage(ctx, strings.TrimSpace(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		platform, config, _ := (runtime{}).inspectImage(ctx, id, id)
		if platform != buildPlatform || !imageDigest.MatchString(config) {
			t.Fatal(id, platform, config)
		}
		t.Logf("%s %s config %s", platform, id, config)
		return &environment{Image: id, Platform: platform, ImageConfig: config}
	}
	ci := build()
	platform, config, _ := (runtime{}).inspectImage(ctx, ci.Image, ci.Image)
	if diff := ci.difference(&environment{Image: ci.Image, Platform: platform, ImageConfig: config}); diff != "" {
		t.Fatal(diff)
	}
	if diff := ci.difference(build()); diff != "image_or_platform" {
		t.Fatal(diff)
	}
}
