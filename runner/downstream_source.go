package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Leave room for scientific test data while bounding memory per checkout.
const downstreamSourceLimit = 384 << 20

type downstreamSource struct {
	Repository string `json:"repository,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Digest     string `json:"tree_sha256,omitempty"`
	Local      bool   `json:"local,omitempty"`
	Overlay    bool   `json:"overlay,omitempty"`
	files      tree
	links      map[string]bool
}

func (s downstreamSource) digest() string {
	if len(s.links) == 0 {
		return s.files.digest()
	}
	return checksum([]byte(s.files.digest() + "\x00" + strings.Join(slices.Sorted(maps.Keys(s.links)), "\x00")))
}

func (s *downstreamSource) applyOverlay(data []byte) {
	s.Overlay = true
	s.files[downstreamFile] = regularFile(data)
	// Public metadata has no tree digest until the full archive is available.
	if s.Digest != "" {
		s.Digest = s.digest()
	}
}

func (s downstreamSource) validateLink(name, target string) error {
	dest := path.Join(path.Dir(name), target)
	switch path.Base(name) {
	case downstreamFile, "pyproject.toml", "package.json", "package-lock.json", "go.mod", "go.sum", "Cargo.toml", "Cargo.lock", "Gemfile", "Gemfile.lock":
		return fmt.Errorf("unsafe source link %q", name)
	}
	if path.IsAbs(target) || !safeSource(dest) || strings.HasSuffix(name, ".gemspec") {
		return fmt.Errorf("unsafe source link %q", name)
	}
	s.links[name] = true
	return nil
}

func committedDownstream(ctx context.Context, dir, rev string) (downstreamSource, error) {
	s := downstreamSource{Revision: rev, links: map[string]bool{}}
	files, err := readCommittedSource(ctx, dir, rev, s.links, excludedSource)
	if err != nil {
		return s, err
	}
	s.files = files
	for name := range s.links {
		if err := s.validateLink(name, string(files[name].data)); err != nil {
			return s, err
		}
	}
	s.Digest = s.digest()
	return s, nil
}

func localDownstream(ctx context.Context, dir, repo string) (downstreamSource, error) {
	s := downstreamSource{Repository: repo, Local: true, links: map[string]bool{}}
	prefix, err := git(ctx, dir, nil, "rev-parse", "--show-prefix")
	if err != nil || len(strings.TrimSpace(string(prefix))) > 0 {
		return s, errors.New("use the root of a local Git checkout")
	}
	if raw, err := git(ctx, dir, nil, "config", "--get", "remote.origin.url"); err == nil {
		name, _, err := remoteName(strings.TrimSpace(string(raw)))
		if repo != "" && (err != nil || !strings.EqualFold(name, repo)) {
			return s, errors.New("--consumer does not match the local GitHub origin")
		}
		if err == nil {
			s.Repository = name
		}
	}
	rev, err := git(ctx, dir, nil, "rev-parse", "HEAD")
	if err != nil {
		return s, errors.New("expected a committed checkout")
	}
	s.Revision = strings.TrimSpace(string(rev))
	conflicts, err := git(ctx, dir, nil, "-c", "core.fsmonitor=false", "ls-files", "--unmerged", "-z")
	if err != nil || len(conflicts) > 0 {
		return s, errors.New("resolve Git index conflicts first")
	}
	var listing limitedLog
	cmd := gitCommand(ctx, dir, nil, "-c", "core.fsmonitor=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Stdout = &listing
	if err := cmd.Run(); err != nil || listing.overflow {
		return s, errors.New("cannot read Git file list")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return s, err
	}
	defer root.Close()
	s.files = tree{}
	left := int64(downstreamSourceLimit)
	for file := range strings.SplitSeq(strings.TrimSuffix(listing.String(), "\x00"), "\x00") {
		if file == "" || excludedSource(file) {
			continue
		}
		info, err := root.Lstat(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !safeSource(file) || info.Size() > left || len(s.files) >= 50000 {
			return s, fmt.Errorf("unsupported or oversized source %q", file)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			dest, err := root.Readlink(file)
			if err != nil || s.validateLink(file, dest) != nil {
				return s, fmt.Errorf("unsupported source link %q", file)
			}
			s.files[file] = regularFile([]byte(dest))
			left -= info.Size()
			continue
		}
		if !info.Mode().IsRegular() {
			return s, fmt.Errorf("unsupported source %q", file)
		}
		data, err := root.ReadFile(file)
		if err != nil || int64(len(data)) != info.Size() {
			return s, fmt.Errorf("cannot snapshot %q", file)
		}
		left -= info.Size()
		s.files[file] = sourceFile{data, info.Mode()&0111 != 0}
	}
	s.Digest = s.digest()
	return s, nil
}

// No local Git transports, credential helpers or repository-controlled URLs.
func publicDownstreamMetadata(ctx context.Context, client *http.Client, repo, sha string, fetchConfig, allowMissingConfig bool) (downstreamSource, error) {
	s := downstreamSource{Repository: repo, Revision: sha, files: tree{}, links: map[string]bool{}}
	if !validRepo(repo) {
		return s, errors.New("expected --consumer owner/repo")
	}
	if sha == "" {
		resp, err := request(ctx, client, "GET", "https://api.github.com/repos/"+repo+"/commits/HEAD", "", nil)
		if err != nil {
			return s, err
		}
		defer resp.Body.Close()
		var head struct{ SHA string }
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&head); err != nil {
			return s, errors.New("cannot resolve the public default branch")
		}
		sha, s.Revision = head.SHA, head.SHA
	}
	if !revisionPattern.MatchString(sha) {
		return s, errors.New("review and supply --consumer-sha with a full commit SHA")
	}
	if !fetchConfig {
		return s, nil
	}
	resp, err := request(ctx, client, "GET", "https://raw.githubusercontent.com/"+repo+"/"+sha+"/"+downstreamFile, "", nil, http.StatusNotFound)
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		if allowMissingConfig {
			return s, nil
		}
		return s, errors.New("no public .commitkin.yml found at this revision or revision unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownstreamConfig+1))
	if err != nil {
		return s, err
	}
	s.files[downstreamFile] = regularFile(data)
	return s, nil
}

// No local Git transports, credential helpers or repository-controlled URLs.
func publicDownstream(ctx context.Context, client *http.Client, repo, sha string, discover bool) (downstreamSource, error) {
	if discover {
		return publicDownstreamMetadata(ctx, client, repo, sha, true, false)
	}
	s := downstreamSource{Repository: repo, Revision: sha, files: tree{}, links: map[string]bool{}}
	if !validRepo(repo) {
		return s, errors.New("expected --consumer owner/repo")
	}
	if !revisionPattern.MatchString(sha) {
		return s, errors.New("review and supply --consumer-sha with a full commit SHA")
	}
	// Large fixture archives can take longer than a metadata request.
	archiveClient := *client
	archiveClient.Timeout = 5 * time.Minute
	resp, err := request(ctx, &archiveClient, "GET", "https://codeload.github.com/"+repo+"/tar.gz/"+sha, "", nil)
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	gz, err := gzip.NewReader(io.LimitReader(resp.Body, downstreamSourceLimit))
	if err != nil {
		return s, err
	}
	defer gz.Close()
	stream := &io.LimitedReader{R: gz, N: downstreamSourceLimit + (32 << 20)}
	archive := tar.NewReader(stream)
	left := int64(downstreamSourceLimit)
	for {
		h, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return s, err
		}
		if h.Typeflag == tar.TypeXGlobalHeader && h.PAXRecords["comment"] == sha {
			continue
		}
		root, name, ok := strings.Cut(h.Name, "/")
		if !ok || !strings.EqualFold(root, path.Base(repo)+"-"+sha) {
			return s, errors.New("archive revision mismatch")
		}
		if h.Typeflag == tar.TypeDir || excludedSource(name) {
			continue
		}
		_, duplicate := s.files[name]
		if duplicate || !safeSource(name) || len(s.files) >= 50000 || h.Size > left {
			return s, fmt.Errorf("unsupported or oversized archive entry %q", name)
		}
		if h.Typeflag == tar.TypeSymlink {
			if err := s.validateLink(name, h.Linkname); err != nil {
				return s, err
			}
			s.files[name] = regularFile([]byte(h.Linkname))
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return s, fmt.Errorf("unsupported archive entry %q", name)
		}
		data := make([]byte, h.Size)
		if _, err := io.ReadFull(archive, data); err != nil {
			return s, err
		}
		left -= h.Size
		s.files[name] = sourceFile{data, h.Mode&0111 != 0}
	}
	if _, err := io.Copy(io.Discard, stream); err != nil || stream.N == 0 || len(s.files) == 0 {
		return s, errors.New("empty, corrupt or oversized public source")
	}
	s.Digest = s.digest()
	return s, nil
}

type downstreamRevision struct {
	downstreamSource
	Build    []string `json:"build_requirements"`
	Backends string   `json:"backends_sha256,omitempty"`
}

type downstreamProducer struct {
	Base      downstreamRevision `json:"base"`
	Candidate downstreamRevision `json:"candidate"`
}

func producerBaseRevision(ctx context.Context, o downstreamOptions) (string, error) {
	if o.head != "" && o.base == "" {
		return "", errors.New("supply both --base and --head for a pinned comparison")
	}
	if o.head == "" {
		prefix, err := git(ctx, ".", nil, "rev-parse", "--show-prefix")
		if err != nil || len(strings.TrimSpace(string(prefix))) > 0 {
			return "", errors.New("use the root of a local Git checkout")
		}
	}
	if o.base != "" {
		return o.base, nil
	}
	sha, err := git(ctx, ".", nil, "rev-parse", "HEAD")
	if err != nil {
		return "", errors.New("expected a committed checkout")
	}
	return strings.TrimSpace(string(sha)), nil
}

func producerBaseFiles(ctx context.Context, o downstreamOptions) (tree, error) {
	base, err := producerBaseRevision(ctx, o)
	if err != nil {
		return nil, err
	}
	s, err := committedDownstream(ctx, ".", base)
	return s.files, err
}

// Compare names against the selected base before relying on filtered tree
// digests. Disable rename detection so both the old and new paths are checked.
func checkProducerExclusions(ctx context.Context, base, head string) error {
	diff := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-relative", "--name-only", "-z", base}
	if head != "" {
		diff = append(diff, head)
	}
	commands := [][]string{append(diff, "--")}
	if head == "" {
		commands = append(commands, []string{"ls-files", "-z", "--others", "--exclude-standard"})
	}
	for _, args := range commands {
		var names limitedLog
		cmd := gitCommand(ctx, ".", nil, append([]string{"--no-replace-objects", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Stdout = &names
		if err := cmd.Run(); err != nil || names.overflow {
			return errors.New("cannot verify producer changes against snapshot exclusions")
		}
		for name := range strings.SplitSeq(names.String(), "\x00") {
			if excludedSource(name) {
				return fmt.Errorf("producer change includes %q, which is excluded from the tested snapshot", name)
			}
		}
	}
	return nil
}

func producerInputs(ctx context.Context, o downstreamOptions) (downstreamProducer, string, error) {
	var p downstreamProducer
	base, err := producerBaseRevision(ctx, o)
	if err != nil {
		return p, "", err
	}
	o.base = base
	pkg := o.pkg
	if !slices.Contains(setupRecipeEcosystems, o.eco) {
		return p, "", errors.New("supply --ecosystem npm, python, go, rust or ruby")
	}
	if o.eco == "python" {
		pkg = distributionKey(o.pkg)
	}
	for i, revision := range []*downstreamRevision{&p.Base, &p.Candidate} {
		side := &revision.downstreamSource
		sha := []string{o.base, o.head}[i]
		var err error
		if sha == "" {
			*side, err = localDownstream(ctx, ".", "")
		} else {
			*side, err = committedDownstream(ctx, ".", sha)
		}
		if err != nil {
			return p, pkg, err
		}
		if o.eco != "python" {
			name, err := downstreamPackage(o.eco, side.files)
			if err != nil {
				return p, pkg, err
			}
			if pkg != "" && pkg != name {
				return p, pkg, errors.New("producer package mismatch")
			}
			pkg = name
			if o.eco == "npm" {
				if lock, ok := side.files["package-lock.json"]; ok {
					revision.Build = []string{checksum(side.files["package.json"].data), checksum(lock.data)}
				}
			}
			continue
		}
		var manifest struct {
			Project struct{ Name string }
			Build   struct{ Requires []string } `toml:"build-system"`
		}
		if toml.Unmarshal(side.files["pyproject.toml"].data, &manifest) != nil || !pythonPackage.MatchString(manifest.Project.Name) {
			return p, pkg, errors.New("expected [project].name in producer pyproject.toml")
		}
		name := distributionKey(manifest.Project.Name)
		if pkg != "" && name != pkg {
			return p, pkg, errors.New("producer distribution mismatch")
		}
		pkg = name
		if len(manifest.Build.Requires) == 0 {
			manifest.Build.Requires = []string{"setuptools>=68"}
		}
		for _, dep := range manifest.Build.Requires {
			if len(dep) > 512 || hasControlChars(dep) || strings.ContainsAny(dep, "@/:\\") || strings.HasPrefix(dep, "-") {
				return p, pkg, errors.New("expected registry build requirements")
			}
		}
		revision.Build = manifest.Build.Requires
	}
	return p, pkg, checkProducerExclusions(ctx, o.base, o.head)
}
