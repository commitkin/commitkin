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
		return "Setup inferred"
	case "unsupported":
		return "Unsupported"
	default:
		return "Insufficient"
	}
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
				note = " (truncated to inspection limit)"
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
		if cmd := c.suggestedCheck(); cmd != "" {
			fmt.Printf("\nNext:\n  %s\n", cmd)
			break
		}
	}
	if r.Error != "" {
		fmt.Fprintln(os.Stderr, r.Error)
	}
}

func (c discoveredConsumer) suggestedCheck() string {
	if (c.Status != "configured" && c.Status != "inferred") || c.Revision == "" || c.ConfigSHA256 == "" {
		return ""
	}
	var target string
	if c.LocalPath != "" {
		target = shellQuoteArg(c.LocalPath)
	} else if c.Repository != "" {
		target = "--public --consumer " + shellQuoteArg(c.Repository) + " --consumer-sha " + shellQuoteArg(c.Revision)
	} else {
		return ""
	}
	return "commitkin check " + target + " --expect-config " + shellQuoteArg(c.ConfigSHA256)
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
