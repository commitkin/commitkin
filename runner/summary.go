package main

import "strings"

// Project only after replay has validated the complete, access-scoped v1 evidence.
func (d investigation) summary(o investigationOptions) any {
	d.Version = 2
	if d.Run == "" {
		return map[string]any{"version": d.Version, "error": d.Error}
	}
	if o.diff || o.source != "" {
		text := map[string]any{"version": d.Version, "run": d.Run, "producer": d.Producer, "status": d.Status}
		if o.diff {
			text["base"], text["candidate"], text["diff"] = d.Base, d.Candidate, d.Diff
		} else {
			side, path, _ := strings.Cut(o.source, ":")
			text["side"], text["path"], text["source"] = side, path, d.Source
			switch side {
			case "base":
				text["revision"] = d.Base
			case "candidate":
				text["revision"] = d.Candidate
			case "consumer":
				if len(d.Consumers) == 1 {
					c := d.Consumers[0]
					text["execution"], text["repository"], text["revision"] = c.Execution, c.Repository, c.Revision
				}
			}
		}
		if d.Truncated {
			text["truncated"] = true
		}
		if d.Error != "" {
			text["error"] = d.Error
		}
		return text
	}
	entries := make([]investigationEntry, len(d.Consumers))
	for i, c := range d.Consumers {
		c.PackageInputs, c.Reproduce, c.Runner = nil, "", ""
		c.evidence = c.evidence.summary()
		entries[i] = c
	}
	d.Consumers = entries
	if d.Local != nil {
		local := *d.Local
		if local.Outcome == "incomplete" {
			local.Verdict = "incomplete"
		} else {
			local.Verdict, local.Reason = local.verdict()
		}
		local.evidence = local.evidence.summary()
		if local.Build != nil {
			b := local.Build
			local.Build = &imageBuild{ContextType: b.ContextType, Platform: b.Platform, Dockerfile: b.Dockerfile, Revision: b.Revision, Repository: b.Repository, Reused: b.Reused, Skipped: b.Skipped}
		}
		d.Local = &local
	}
	return d
}

func (e evidence) summary() evidence {
	return evidence{Base: summarizeAttempts(e.Base), Candidate: summarizeAttempts(e.Candidate), Patched: summarizeAttempts(e.Patched), Retries: e.Retries, StaticRisk: e.StaticRisk}
}

func summarizeAttempts(runs []attempt) []attempt {
	out := make([]attempt, len(runs))
	for i, a := range runs {
		out[i] = attempt{Status: a.Status, Tests: a.Tests, Skipped: a.Skipped, Assertions: a.Assertions, SelectedVersion: a.SelectedVersion}
		if i == 0 || runs[i-1].Failure != a.Failure {
			out[i].Failure, out[i].Locations = a.Failure, a.Locations
		}
	}
	return out
}
