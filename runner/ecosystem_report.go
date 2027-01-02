package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func executeEcosystemReportCLI(ctx context.Context, client *http.Client, args []string) int {
	fs := flag.NewFlagSet("ecosystem report", flag.ContinueOnError)
	format := fs.String("format", "", "output format: human, json, markdown, summary, pr-comment")
	runFile := fs.String("file", "", "read run report from explicit JSON file")
	baselineFile := fs.String("baseline", "", "optional scheduled baseline JSON file for PR comment comparison")
	runURL := fs.String("run-url", "", "GitHub Actions run URL to link in reports")
	baselineURL := fs.String("baseline-url", "", "URL of the latest scheduled baseline run")
	discord := fs.Bool("discord", false, "post report embed(s) to DISCORD_WEBHOOK_URL")
	webhookEnv := fs.String("discord-env", "DISCORD_WEBHOOK_URL", "environment variable holding Discord webhook URL")
	workflowName := fs.String("workflow-name", "ecosystem-ci", "workflow label for Discord username")
	writeSummary := fs.Bool("github-summary", false, "append Markdown report to GITHUB_STEP_SUMMARY")

	orderedArgs, pos := splitFlagsAndPositionals(args, map[string]bool{
		"format": true, "file": true, "baseline": true, "run-url": true,
		"baseline-url": true, "discord-env": true, "workflow-name": true,
	})
	if err := fs.Parse(orderedArgs); err != nil {
		return 2
	}

	var report ecosystemRunReport
	var err error
	if *runFile != "" {
		data, rerr := os.ReadFile(*runFile)
		if rerr != nil {
			fmt.Fprintln(os.Stderr, rerr)
			return 2
		}
		err = json.Unmarshal(data, &report)
	} else {
		runID := ""
		if len(pos) > 0 {
			runID = pos[0]
		}
		report, err = loadEcosystemRunReport(runID)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	var baseline *ecosystemRunReport
	if *baselineFile != "" {
		if data, berr := os.ReadFile(*baselineFile); berr == nil {
			var b ecosystemRunReport
			if json.Unmarshal(data, &b) == nil {
				baseline = &b
			}
		}
	}

	fmtMode := *format
	if fmtMode == "" {
		if ecosystemPreferHuman(false, false) {
			fmtMode = "human"
		} else {
			fmtMode = "json"
		}
	}

	var rendered string
	switch fmtMode {
	case "human":
		printEcosystemRunHuman(report)
	case "json":
		printEcosystemJSON(report)
	case "markdown", "summary":
		rendered = formatEcosystemMarkdown(report, *runURL)
		fmt.Print(rendered)
	case "pr-comment":
		rendered = formatEcosystemPRComment(report, baseline, *runURL, *baselineURL)
		fmt.Print(rendered)
	default:
		fmt.Fprintf(os.Stderr, "unsupported format %q\n", fmtMode)
		return 2
	}

	if *writeSummary || fmtMode == "summary" {
		if summaryPath := os.Getenv("GITHUB_STEP_SUMMARY"); summaryPath != "" {
			if rendered == "" {
				rendered = formatEcosystemMarkdown(report, *runURL)
			}
			f, err := os.OpenFile(summaryPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
			if err == nil {
				_, _ = f.WriteString(rendered + "\n")
				_ = f.Close()
			}
		}
	}

	if *discord {
		webhookURL := strings.TrimSpace(os.Getenv(*webhookEnv))
		if webhookURL == "" {
			fmt.Fprintf(os.Stderr, "skipped Discord notification: %s is empty\n", *webhookEnv)
		} else if err := sendEcosystemDiscordReport(ctx, client, webhookURL, *workflowName, report, *runURL); err != nil {
			fmt.Fprintf(os.Stderr, "Discord notification failed: %v\n", err)
			return 2
		}
	}

	return 0
}

func verdictEmoji(verdict string) string {
	switch verdict {
	case "passed", "fixed_downstream_failure":
		return ":white_check_mark:"
	case "skipped":
		return ":fast_forward:"
	case "test_failure", "build_failure", "confirmed_regression", "build_regression", "existing_downstream_failure", "dependency_resolution_failure":
		return ":x:"
	case "timeout":
		return ":hourglass:"
	case "flaky":
		return ":warning:"
	default:
		return ":stop_button:"
	}
}

func formatEcosystemMarkdown(r ecosystemRunReport, runURL string) string {
	var b strings.Builder
	title := fmt.Sprintf("## Commitkin Ecosystem CI — `%s`", r.EcosystemName)
	if runURL != "" {
		title += fmt.Sprintf(" ([Open run](%s))", runURL)
	}
	b.WriteString(title + "\n\n")
	if r.Release != "" {
		fmt.Fprintf(&b, "- **Target:** `%s` release `%s`\n", r.ProducerRepo, r.Release)
	} else if r.BaseSHA != "" {
		fmt.Fprintf(&b, "- **Target:** `%s` (`%s` → `%s`)\n", r.ProducerRepo, shortSHA(r.BaseSHA), shortSHA(r.CandidateSHA))
	} else {
		fmt.Fprintf(&b, "- **Target:** `%s` @ `%s`\n", r.ProducerRepo, shortSHA(r.CandidateSHA))
	}
	fmt.Fprintf(&b, "- **Mode:** `%s` (`%s`) • **Verdict:** %s `%s` • **Duration:** %s\n\n",
		r.Mode, r.Runtime, verdictEmoji(r.Verdict), r.Verdict, (time.Duration(r.DurationMS) * time.Millisecond).Round(time.Second))

	b.WriteString("| Suite | Revision | Verdict | Artifact | Duration | Notes |\n")
	b.WriteString("|---|---|---|---|---|---|\n")
	for _, s := range r.Suites {
		art := "unverified"
		if s.ArtifactVerified {
			art = "verified"
		}
		note := strings.ReplaceAll(s.Error, "|", "\\|")
		note = strings.ReplaceAll(note, "\n", " ")
		if len(note) > 100 {
			note = note[:97] + "..."
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | %s `%s` | %s | %s | %s |\n",
			s.Suite, shortSHA(s.Revision), verdictEmoji(s.Verdict), s.Verdict, art,
			(time.Duration(s.DurationMS) * time.Millisecond).Round(time.Second), note)
	}
	return b.String()
}

// formatEcosystemPRComment produces a consolidated PR comment matching
// svelte-ecosystem-ci's comparison table against the latest scheduled run.
func formatEcosystemPRComment(r ecosystemRunReport, baseline *ecosystemRunReport, runURL, baselineURL string) string {
	var b strings.Builder
	ref := shortSHA(r.CandidateSHA)
	if r.Release != "" {
		ref = r.Release
	}
	header := fmt.Sprintf("📝 Ran Commitkin ecosystem CI on `%s`", ref)
	if runURL != "" {
		header += fmt.Sprintf(": [Open](%s)", runURL)
	}
	b.WriteString(header + "\n\n")

	baseBySuite := map[string]ecosystemSuiteResult{}
	if baseline != nil {
		for _, s := range baseline.Suites {
			baseBySuite[s.Suite] = s
		}
	}

	var rows []string
	var unchangedPass []string
	for _, cur := range r.Suites {
		base, hasBase := baseBySuite[cur.Suite]
		if cur.Verdict == "passed" && (!hasBase || base.Verdict == "passed") {
			unchangedPass = append(unchangedPass, fmt.Sprintf("`%s`", cur.Suite))
			continue
		}
		baseCol := "-"
		if hasBase {
			baseCol = fmt.Sprintf("%s `%s`", verdictEmoji(base.Verdict), base.Verdict)
		}
		rows = append(rows, fmt.Sprintf("| `%s` | %s `%s` | %s |",
			cur.Suite, verdictEmoji(cur.Verdict), cur.Verdict, baseCol))
	}

	if len(rows) > 0 {
		schedHeader := "latest scheduled"
		if baselineURL != "" {
			schedHeader = fmt.Sprintf("[latest scheduled](%s)", baselineURL)
		}
		fmt.Fprintf(&b, "| suite | result | %s |\n", schedHeader)
		b.WriteString("|-------|--------|----------------|\n")
		for _, row := range rows {
			b.WriteString(row + "\n")
		}
		b.WriteString("\n")
	}
	if len(unchangedPass) > 0 {
		fmt.Fprintf(&b, ":white_check_mark: %s\n", strings.Join(unchangedPass, ", "))
	}
	return b.String()
}

func validateDiscordWebhookURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid Discord webhook URL")
	}
	if u.Scheme != "https" {
		return errors.New("Discord webhook URL must use https")
	}
	host := strings.ToLower(u.Hostname())
	if host != "discord.com" && host != "discordapp.com" && host != "ptb.discord.com" && host != "canary.discord.com" {
		return fmt.Errorf("disallowed Discord webhook host %q", host)
	}
	if !strings.HasPrefix(u.Path, "/api/webhooks/") {
		return errors.New("Discord webhook URL path must start with /api/webhooks/")
	}
	return nil
}

func sendEcosystemDiscordReport(ctx context.Context, client *http.Client, webhookURL, workflowName string, r ecosystemRunReport, runURL string) error {
	if err := validateDiscordWebhookURL(webhookURL); err != nil {
		return err
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	for _, s := range r.Suites {
		color := 0x768390
		emoji := verdictEmoji(s.Verdict)
		switch s.Verdict {
		case "passed", "fixed_downstream_failure":
			color = 0x57ab5a
		case "test_failure", "build_failure", "confirmed_regression", "build_regression", "existing_downstream_failure", "dependency_resolution_failure":
			color = 0xe5534b
			if s.ExpectedFailureReason != "" {
				color = 0xc69026
				emoji = ":construction:"
			}
		}

		openLink := "Local run"
		if runURL != "" {
			openLink = fmt.Sprintf("[Open](%s)", runURL)
		}
		refText := shortSHA(r.CandidateSHA)
		if r.Release != "" {
			refText = r.Release + " (release)"
		}
		desc := fmt.Sprintf(":scroll:\u00a0\u00a0%s\u3000\u3000:zap:\u00a0\u00a0`%s@%s`", openLink, r.ProducerRepo, refText)
		if s.ExpectedFailureReason != "" {
			desc += "\n:bulb:\u00a0\u00a0" + s.ExpectedFailureReason
		}

		payload := map[string]any{
			"username": fmt.Sprintf("commitkin-ecosystem-ci (%s)", workflowName),
			"embeds": []map[string]any{{
				"title":       fmt.Sprintf("%s  %s", emoji, s.Suite),
				"description": desc,
				"color":       color,
			}},
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("Discord webhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
	}
	return nil
}
