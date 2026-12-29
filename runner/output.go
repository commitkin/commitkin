package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func printRetries(retries map[string]string) {
	for _, side := range []string{"base", "candidate", "patched"} {
		if reason := retries[side]; reason != "" {
			fmt.Printf("  Retried %s: %s\n", side, reason)
		}
	}
}

func printStaticRisk(risk *goStaticRisk) {
	if risk == nil {
		return
	}
	var details []string
	if risk.PriorityRank > 0 {
		details = append(details, fmt.Sprintf("rank #%d", risk.PriorityRank))
	}
	if risk.Score > 0 {
		details = append(details, fmt.Sprintf("score %.2f", risk.Score))
	}
	if len(risk.MatchedChanges) > 0 {
		details = append(details, "matched "+strings.Join(risk.MatchedChanges, ", "))
	}
	if risk.DedupReason != "" {
		details = append(details, "demoted "+risk.DedupReason)
	}
	suffix := ""
	if len(details) > 0 {
		suffix = " (" + strings.Join(details, "; ") + ")"
	}
	fmt.Printf("  Static risk: %s%s\n", risk.Level, suffix)
}

type quietOutput struct{}

func localOutput(ctx context.Context, verbose bool) context.Context {
	return context.WithValue(ctx, quietOutput{}, !verbose)
}

// Hosted Actions keep their complete log. Local commands can opt into the same stream.
func progress(ctx context.Context) io.Writer {
	if ctx.Value(quietOutput{}) == true {
		return io.Discard
	}
	return os.Stderr
}

type logTail []byte

func (tail *logTail) Write(p []byte) (int, error) {
	const limit = 2048
	n := len(p)
	if n >= limit {
		*tail = append((*tail)[:0], p[n-limit:]...)
	} else {
		*tail = append((*tail)[max(0, len(*tail)+n-limit):], p...)
	}
	return n, nil
}

func runLogged(ctx context.Context, cmd *exec.Cmd) error {
	var tail logTail
	out := progress(ctx)
	if out == io.Discard {
		out = &tail
	}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if err != nil && len(tail) > 0 {
		fmt.Fprintln(os.Stderr, strings.TrimSpace(string(tail)))
	}
	return err
}
