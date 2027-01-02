package main

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
)

func consumerVersionLabel(c discoveredConsumer) string {
	if c.Dependency.ResolvedVersion != "" {
		return c.Dependency.ResolvedVersion
	}
	if c.Dependency.Requirement != "" {
		return c.Dependency.Requirement
	}
	return "-"
}

func consumerSourcesLabel(sources []string) string {
	labels := make([]string, 0, len(sources))
	for _, s := range sources {
		switch s {
		case "local":
			labels = append(labels, "Local")
		case "github":
			labels = append(labels, "GitHub")
		case "github_topic":
			labels = append(labels, "Topic")
		case "rubygems":
			labels = append(labels, "RubyGems")
		case "crates_io":
			labels = append(labels, "crates.io")
		case "ecosystems":
			labels = append(labels, "Registry")
		default:
			labels = append(labels, s)
		}
	}
	if len(labels) == 0 {
		return "-"
	}
	return strings.Join(labels, ", ")
}

func consumerStatusLabel(c discoveredConsumer) string {
	switch c.Status {
	case "configured":
		return "Configured"
	case "inferred":
		if c.ConfigSource == "ci" {
			return "Setup inferred (CI)"
		}
		return "Setup inferred"
	case "unsupported":
		if r := shortStatusReason(c.Unsupported, c.Gaps); r != "" {
			return "Unsupported (" + r + ")"
		}
		return "Unsupported"
	default:
		if r := shortStatusReason("", c.Gaps); r != "" {
			return "Insufficient (" + r + ")"
		}
		return "Insufficient"
	}
}

func shortStatusReason(primary string, gaps []string) string {
	raw := strings.TrimSpace(primary)
	if raw == "" && len(gaps) > 0 {
		raw = strings.TrimSpace(gaps[0])
	}
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "no gemfile.lock"):
		return "no Gemfile.lock"
	case strings.Contains(lower, "cargo.lock"):
		return "no Cargo.lock"
	case strings.Contains(lower, "package-lock.json"):
		return "no package-lock.json"
	case strings.Contains(lower, "go.sum"):
		return "no go.sum"
	case strings.Contains(lower, "system test"):
		return "system tests only"
	case strings.Contains(lower, "mysql2"):
		return "mysql2"
	case strings.Contains(lower, "trilogy"):
		return "trilogy"
	case strings.Contains(lower, "unsupported service"):
		if start := strings.IndexByte(raw, '"'); start >= 0 {
			if end := strings.IndexByte(raw[start+1:], '"'); end > 0 {
				return "service " + raw[start+1:start+1+end]
			}
		}
		return "unsupported service"
	case strings.Contains(lower, "archived"):
		return "archived"
	case strings.Contains(lower, "not found (http 404)"):
		return "repo not found"
	case strings.Contains(lower, "no github source repository"):
		return "no GitHub URL"
	case strings.Contains(lower, "no test files") || strings.Contains(lower, "no minitest or rspec"):
		return "no tests"
	case strings.Contains(lower, "default branch at"):
		return "default branch mismatch"
	case strings.Contains(lower, "workspaces"):
		return "workspaces"
	case strings.Contains(lower, "vendor/"):
		return "vendored"
	case strings.Contains(lower, "replace directive"):
		return "go.mod replace"
	case strings.Contains(lower, "nightly"):
		return "nightly Rust"
	case strings.Contains(lower, "vitest"):
		return "vitest"
	case strings.Contains(lower, "jest"):
		return "jest"
	case strings.Contains(lower, "mocha"):
		return "mocha"
	}
	if len(raw) > 36 {
		return raw[:33] + "..."
	}
	return raw
}

func (r autoDiscoverReport) printHuman() {
	if r.Package != "" {
		fmt.Printf("Discovering consumers of %s...\n\n", r.Package)
	}
	for _, s := range r.Sources {
		note := ""
		switch s.Status {
		case "unavailable":
			if s.Error != "" {
				note = fmt.Sprintf(" (%s)", s.Error)
			}
		case "partial":
			if s.Error != "" {
				note = fmt.Sprintf(" (partial: %s)", s.Error)
			} else {
				note = " (partial)"
			}
		default:
			if s.Incomplete {
				note = fmt.Sprintf(" (%d inspected, incomplete)", s.Inspected)
			}
		}
		if s.Status == "unavailable" {
			fmt.Printf("%-14s unavailable%s\n", s.Label, note)
		} else {
			fmt.Printf("%-14s %4d candidates%s\n", s.Label, s.Candidates, note)
		}
	}
	if len(r.Sources) > 0 {
		fmt.Println()
	}

	if r.Error != "" && len(r.Consumers) == 0 {
		fmt.Fprintln(os.Stderr, r.Error)
		return
	}

	fmt.Printf("%d unique consumers\n", r.Summary.UniqueConsumers)
	if len(r.Consumers) > 0 {
		fmt.Println()
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Repository\tVersion\tTests\tSource\tStatus")
		for _, c := range r.Consumers {
			tests := c.TestFramework
			if tests == "" {
				tests = "-"
			}
			name := consumerDisplayName(c)
			if c.LocalPath != "" && c.Repository == "" {
				name = shortenHomePath(name)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
				name,
				consumerVersionLabel(c),
				tests,
				consumerSourcesLabel(c.Sources),
				consumerStatusLabel(c),
			)
		}
		tw.Flush()
	}

	fmt.Println()
	fmt.Printf("%d consumers have supported test configurations.\n", r.Summary.Supported)
	fmt.Println(r.Note)

	for _, c := range r.Consumers {
		if cmd := c.suggestedCheck(r.Package); supportedWorkerEcosystem(r.Ecosystem) && cmd != "" {
			fmt.Printf("\nNext:\n  %s\n", cmd)
			break
		}
	}
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, r.Error)
	}
}

func (c discoveredConsumer) suggestedCheck(pkg string) string {
	if (c.Status != "configured" && c.Status != "inferred") || c.Revision == "" || c.ConfigSHA256 == "" {
		return ""
	}
	target := c.LocalPath
	if target == "" {
		target = c.Repository
	}
	if target == "" {
		return ""
	}
	return "commitkin check " + shellQuoteArg(target) + " --consumer-sha " + shellQuoteArg(c.Revision) + " --consumer-workdir " + shellQuoteArg(c.Workdir) + " --expect-config " + shellQuoteArg(c.ConfigSHA256) + " --package " + shellQuoteArg(pkg)
}

func shortenHomePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}
