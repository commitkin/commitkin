package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

var isTerminal = defaultIsTerminal
var isInteractive = defaultIsInteractive
var promptInput io.Reader = os.Stdin
var promptOutput io.Writer = os.Stderr

func defaultIsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	return err == nil
}

func defaultIsInteractive() bool {
	return isTerminal(os.Stdin) && isTerminal(os.Stderr)
}

func shortRev(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func shortImageID(id string) string {
	if strings.HasPrefix(id, "sha256:") && len(id) > len("sha256:")+12 {
		return id[:len("sha256:")+12]
	}
	return id
}

func confirmDownstreamSetup(ctx context.Context, r downstreamReport, t downstreamTarget, env environment, o downstreamOptions) (bool, error) {
	c := t.Config
	adapter := downstreamAdapters[r.Ecosystem]
	imageRef := adapter.image + ":" + c.Runtime + "-bookworm"
	if o.image != "" {
		imageRef = o.image
	}

	origin := "public, default branch"
	if t.Local {
		origin = "local working tree"
	} else if o.sha != "" {
		origin = "public, pinned"
	}
	if t.Overlay {
		origin += " + local config"
	}
	if t.Local {
		fmt.Fprintf(promptOutput, "Consumer:      %q (%s)\n", o.dir, origin)
		if t.Repository != "" {
			fmt.Fprintf(promptOutput, "Repository:    %s\n", t.Repository)
		}
		fmt.Fprintf(promptOutput, "Checkout HEAD: %s\n", t.Revision)
		fmt.Fprintf(promptOutput, "Tree SHA256:   %s\n", t.Digest)
		fmt.Fprintln(promptOutput, "               Includes uncommitted changes and unignored new files outside excluded paths.")
	} else {
		fmt.Fprintf(promptOutput, "Consumer:      %s @ %s (%s)\n", t.Repository, t.Revision, origin)
		if !t.Overlay && t.Source == "manifest" {
			fmt.Fprintf(promptOutput, "Config URL:    https://github.com/%s/blob/%s/%s\n", t.Repository, t.Revision, downstreamFile)
		}
	}
	if t.Source == "ci" {
		fmt.Fprintln(promptOutput, "Config source: inferred from CI (no .commitkin.yml)")
	} else if t.Source == "fallback" {
		fmt.Fprintln(promptOutput, "Config source: inferred from project manifests (no .commitkin.yml)")
	}
	if t.Gap != "" {
		fmt.Fprintf(promptOutput, "Gap:           %s\n", t.Gap)
	}
	if t.Manifest != "" {
		fmt.Fprintf(promptOutput, "Config SHA256: %s\n", t.Manifest)
	}
	if env.Image != "" && env.Image != imageRef {
		fmt.Fprintf(promptOutput, "Ecosystem:     %s %s (%s, %s)\n", adapter.label, c.Runtime, imageRef, shortImageID(env.Image))
	} else {
		fmt.Fprintf(promptOutput, "Ecosystem:     %s %s (%s)\n", adapter.label, c.Runtime, imageRef)
	}
	if len(c.Services) > 0 {
		var labels []string
		for _, svc := range c.Services {
			switch {
			case slices.Contains(supportedPostgresServices, svc) && env.Postgres != "":
				labels = append(labels, fmt.Sprintf("%s (%s)", svc, shortImageID(env.Postgres)))
			case slices.Contains(supportedRedisServices, svc) && env.Redis != "":
				labels = append(labels, fmt.Sprintf("%s (%s)", svc, shortImageID(env.Redis)))
			default:
				labels = append(labels, svc)
			}
		}
		fmt.Fprintf(promptOutput, "Services:      %s\n", strings.Join(labels, ", "))
	}
	if len(c.AptPackages) > 0 {
		fmt.Fprintf(promptOutput, "Apt packages:  %s (layered locally on base image)\n", strings.Join(c.AptPackages, ", "))
	}
	fmt.Fprintf(promptOutput, "Package:       %s\n", r.Package)
	if c.Workdir != "" && c.Workdir != "." {
		fmt.Fprintf(promptOutput, "Workdir:       %s\n", c.Workdir)
	}
	if o.offline {
		fmt.Fprintf(promptOutput, "Setup:         cache only (%q)\n", o.cache)
	} else {
		fmt.Fprintf(promptOutput, "Setup:         %s (networked in Docker)\n", strings.Join(c.Setup, "\n               "))
	}
	fmt.Fprintf(promptOutput, "Test:          %s (offline in Docker)\n", c.Dependencies[r.Package])
	if p := r.Producer; p != nil {
		base, candidate := shortRev(p.Base.Revision), shortRev(p.Candidate.Revision)
		switch {
		case o.head != "":
			fmt.Fprintf(promptOutput, "Producer:      %s vs %s\n", base, candidate)
		case p.Base.Revision != p.Candidate.Revision:
			fmt.Fprintf(promptOutput, "Producer:      base %s vs working tree (HEAD %s)\n", base, candidate)
		case p.Base.Digest == p.Candidate.Digest:
			fmt.Fprintf(promptOutput, "Producer:      HEAD (%s) vs working tree (no uncommitted changes)\n", base)
		default:
			fmt.Fprintf(promptOutput, "Producer:      HEAD (%s) vs working tree (uncommitted changes)\n", base)
		}
	}
	fmt.Fprintln(promptOutput)
	fmt.Fprintln(promptOutput, "Review the repository and commands above before continuing.")
	if o.offline {
		fmt.Fprintln(promptOutput, "Setup uses cached dependencies only and stops on a cache miss.")
		if !t.Local {
			fmt.Fprintln(promptOutput, "Commitkin still downloads the public source from GitHub.")
		}
		fmt.Fprint(promptOutput, "Use cached dependencies and run tests in Docker? [y/N]: ")
	} else {
		fmt.Fprintln(promptOutput, "Networked setup can execute project and dependency code in Docker.")
		fmt.Fprint(promptOutput, "Run setup and tests in Docker? [y/N]: ")
	}

	type lineResult struct {
		line string
		err  error
	}
	in := promptInput
	ch := make(chan lineResult, 1)
	go func() {
		reader := bufio.NewReader(in)
		line, err := reader.ReadString('\n')
		ch <- lineResult{line, err}
	}()

	select {
	case <-ctx.Done():
		fmt.Fprintln(promptOutput)
		return false, ctx.Err()
	case res := <-ch:
		if res.err != nil && !errors.Is(res.err, io.EOF) {
			return false, res.err
		}
		answer := strings.ToLower(strings.TrimSpace(res.line))
		return answer == "y" || answer == "yes", nil
	}
}
