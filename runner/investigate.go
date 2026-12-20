package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

type investigation struct {
	packageFields
	Version       int                  `json:"version"`
	Run           string               `json:"run,omitempty"`
	URL           string               `json:"url,omitempty"`
	PR            string               `json:"pr,omitempty"`
	Producer      string               `json:"producer,omitempty"`
	Base          string               `json:"base,omitempty"`
	Head          string               `json:"head,omitempty"`
	Candidate     string               `json:"candidate,omitempty"`
	Status        string               `json:"status,omitempty"`
	Conclusion    string               `json:"conclusion,omitempty"`
	Check         string               `json:"check,omitempty"`
	AdvisoryCheck string               `json:"advisory_check,omitempty"`
	PrivateCounts map[string]int       `json:"private_counts,omitempty"`
	Consumers     []investigationEntry `json:"consumers"`
	Diff          string               `json:"diff,omitempty"`
	Source        string               `json:"source,omitempty"`
	Truncated     bool                 `json:"truncated,omitempty"`
	Local         *verification        `json:"local,omitempty"`
	Error         string               `json:"error,omitempty"`
}

type investigationEntry struct {
	Execution     string         `json:"execution"`
	Repository    string         `json:"repository"`
	Revision      string         `json:"revision,omitempty"`
	Verdict       string         `json:"verdict"`
	Advisory      bool           `json:"advisory"`
	Log           string         `json:"log,omitempty"`
	Reason        string         `json:"reason,omitempty"`
	Detail        string         `json:"detail,omitempty"`
	Runner        string         `json:"runner,omitempty"`
	LockedVersion string         `json:"locked_version,omitempty"`
	Command       []string       `json:"command,omitempty"`
	Lockfile      string         `json:"lockfile,omitempty"`
	Framework     string         `json:"framework,omitempty"`
	PackageInputs *packageFields `json:"package_inputs,omitempty"`
	Reproduce     string         `json:"reproduce,omitempty"`
	Missing       []string       `json:"missing"`
	evidence
}

type investigationOptions struct {
	buildImage, reuseImage                                             string
	run, pr, consumer, execution, source, producerPatch, consumerPatch string
	diff, reproduce, ssh                                               bool
}

var prURL = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/pull/([1-9][0-9]*)/?$`)
var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (o *investigationOptions) lookup(ctx context.Context) (url.Values, error) {
	q := url.Values{}
	if o.run != "" {
		if !uuid.MatchString(o.run) || o.pr != "" {
			return nil, errors.New("use --run with a comparison UUID or --pr with a GitHub PR URL")
		}
		q.Set("run", o.run)
	} else if o.pr != "" {
		parts := prURL.FindStringSubmatch(o.pr)
		if parts == nil || !validRepo(parts[1]) {
			return nil, errors.New("expected https://github.com/owner/repo/pull/123")
		}
		q.Set("producer", parts[1])
		q.Set("number", parts[2])
	} else {
		origin, err := git(ctx, "", nil, "config", "--get", "remote.origin.url")
		if err != nil {
			return nil, errors.New("use --run or --pr outside the producer checkout")
		}
		name, ssh, err := remoteName(strings.TrimSpace(string(origin)))
		if err != nil {
			return nil, err
		}
		o.ssh = o.ssh || ssh
		head, err := git(ctx, "", nil, "rev-parse", "HEAD")
		if err != nil {
			return nil, errors.New("cannot resolve HEAD, use --pr")
		}
		q.Set("producer", name)
		q.Set("head", strings.TrimSpace(string(head)))
	}
	return q, nil
}

func investigate(ctx context.Context, client *http.Client, args []string) int {
	var o investigationOptions
	f := flag.NewFlagSet("investigate", flag.ContinueOnError)
	f.StringVar(&o.run, "run", "", "comparison UUID from the Commitkin check")
	f.StringVar(&o.pr, "pr", "", "GitHub pull request URL (default: origin and HEAD)")
	f.StringVar(&o.consumer, "consumer", "", "filter by owner/repo")
	f.StringVar(&o.execution, "execution", "", "select a single execution UUID")
	human := f.Bool("human", false, "show a readable summary instead of the default versioned JSON document")
	full := f.Bool("full", false, "return the full version 1 evidence JSON instead of the concise version 2 report")
	verbose := f.Bool("verbose", false, "stream full local logs to stderr")
	f.BoolVar(&o.ssh, "ssh", false, "use SSH for GitHub fetches")
	f.BoolVar(&o.diff, "diff", false, "include the tested producer diff")
	f.StringVar(&o.source, "source", "", "read base:path, candidate:path or consumer:path")
	f.StringVar(&o.buildImage, "build-image", "", "allow a networked checkout or stdin Docker build (including combined PHP) at this full reviewed consumer commit SHA with --reproduce or a patch")
	f.Func("reuse-image", "with --build-image, use this local `sha256:ID` only if its config and platform match the hosted image", func(value string) error {
		if !imageDigest.MatchString(value) || o.reuseImage != "" {
			return errors.New("specify exactly one full local sha256:ID")
		}
		o.reuseImage = value
		return nil
	})
	f.BoolVar(&o.reproduce, "reproduce", false, "replay the comparison locally in Docker")
	f.StringVar(&o.producerPatch, "producer-patch", "", "verify a producer unified diff")
	f.StringVar(&o.consumerPatch, "consumer-patch", "", "verify a consumer unified diff")
	f.Usage = func() {
		fmt.Fprintln(f.Output(), "Usage: commitkin investigate [--run UUID | --pr URL] [options]")
		fmt.Fprintln(f.Output(), "Read evidence from a hosted check. Only reproduction and patch checks run tests.")
		f.PrintDefaults()
	}
	d := investigation{Version: 1}
	err := f.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err == nil {
		actions := 0
		for _, v := range []bool{o.diff, o.source != "", o.reproduce, o.producerPatch != "", o.consumerPatch != ""} {
			if v {
				actions++
			}
		}
		if *human && *full {
			err = errors.New("choose either --human or --full")
		} else if o.buildImage != "" && (!revisionPattern.MatchString(o.buildImage) || !o.reproduce && o.producerPatch == "" && o.consumerPatch == "") {
			err = errors.New("--build-image requires the full reviewed consumer commit SHA and a replay or patch action")
		} else if o.reuseImage != "" && o.buildImage == "" {
			err = errors.New("--reuse-image requires a full local sha256:ID and --build-image CONSUMER_SHA")
		} else if f.NArg() != 0 || actions > 1 || o.consumer != "" && !validRepo(o.consumer) || o.execution != "" && !uuid.MatchString(o.execution) {
			err = errors.New("choose one investigation action and valid selectors, see investigate --help")
		} else {
			err = d.load(localOutput(ctx, *verbose), client, o)
		}
	}
	code := 0
	if err != nil {
		d.Error = err.Error()
		code = 2
	} else if d.Local != nil {
		code = d.Local.exitCode()
	}
	if *human {
		d.print()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	} else {
		var output any = d
		if !*full {
			output = d.summary(o)
		}
		if json.NewEncoder(os.Stdout).Encode(output) != nil {
			return 2
		}
	}
	return code
}

func (d *investigation) load(ctx context.Context, client *http.Client, o investigationOptions) error {
	q, err := o.lookup(ctx)
	if err != nil {
		return err
	}
	origin := os.Getenv("COMMITKIN_URL")
	if origin == "" {
		origin = "https://app.commitkin.com"
	}
	origin, err = serviceURL(origin)
	if err != nil {
		return err
	}
	token := os.Getenv("COMMITKIN_TOKEN")
	if token == "" {
		return errors.New("set COMMITKIN_TOKEN from " + origin + "/cli")
	}
	resp, err := request(ctx, client, "GET", origin+"/api/cli/investigations?"+q.Encode(), token, nil)
	if err != nil {
		var status httpStatusError
		if !errors.As(err, &status) {
			return err
		}
		switch status.code {
		case http.StatusUnauthorized:
			return errors.New("check your read-only CLI token at " + origin + "/cli")
		case http.StatusNotFound:
			return errors.New("no matching visible run, check your access or use --run from the check")
		case http.StatusConflict:
			return errors.New("multiple PRs match, specify --pr or --run")
		}
		return err
	}
	defer resp.Body.Close()
	var doc investigation
	if err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&doc); err != nil || doc.Version != 1 || !uuid.MatchString(doc.Run) || !validRepo(doc.Producer) {
		return errors.New("invalid or unsupported investigation response")
	}
	if o.run != "" && doc.Run != o.run || q.Has("producer") && !strings.EqualFold(q.Get("producer"), doc.Producer) || q.Has("head") && doc.Head != q.Get("head") {
		return errors.New("investigation does not match the requested revision")
	}
	*d = doc
	if o.consumer != "" || o.execution != "" {
		d.Consumers = nil
		for _, a := range doc.Consumers {
			if (o.consumer == "" || strings.EqualFold(a.Repository, o.consumer)) && (o.execution == "" || a.Execution == o.execution) {
				d.Consumers = append(d.Consumers, a)
			}
		}
		if len(d.Consumers) == 0 {
			return errors.New("no visible execution matches the selection")
		}
	}
	if !o.diff && o.source == "" && !o.reproduce && o.consumerPatch == "" && o.producerPatch == "" {
		return nil
	}
	return d.retrieve(ctx, o)
}

func (d investigation) print() {
	if d.Run == "" {
		return
	}
	fmt.Printf("%s · %s · %s\n%s\nBase %s\nHead %s\nTested merge %s\n", d.Producer, d.Package, d.Status, d.URL, d.Base, d.Head, d.Candidate)
	for k, n := range d.PrivateCounts {
		fmt.Printf("%d private app(s) · %s\n", n, k)
	}
	if len(d.Consumers) == 0 {
		fmt.Println("No app details visible. Check repository access.")
	}
	for _, a := range d.Consumers {
		label := ""
		if a.Advisory {
			label = " (advisory)"
		}
		fmt.Printf("\n%s%s %s · %s\nExecution %s\n", a.Repository, label, a.Revision, a.Verdict, a.Execution)
		if len(a.Command) > 0 {
			fmt.Printf("Command %q\n", a.Command)
		}
		for _, side := range []struct {
			name     string
			attempts []attempt
		}{{"Base", a.Base}, {"Candidate", a.Candidate}} {
			for i, r := range side.attempts {
				fmt.Printf("%s %d · %s", side.name, i+1, r.Status)
				if r.Failure != "" && (i == 0 || r.Failure != side.attempts[i-1].Failure) {
					fmt.Printf(" %q", r.Failure)
				}
				fmt.Println()
			}
		}
		printRetries(a.Retries)
		if a.Reason != "" {
			fmt.Printf("%s %q\n", a.Reason, a.Detail)
		}
		if len(a.Missing) > 0 {
			fmt.Println("Unavailable:", strings.Join(a.Missing, ", "))
		}
		if a.Log != "" {
			fmt.Println(a.Log)
		}
		if a.Reproduce != "" {
			fmt.Println(a.Reproduce)
		}
	}
	if d.Local != nil {
		if b := d.Local.Build; b != nil {
			fmt.Printf("Reviewed workflow for %s from %s (SHA-256 %s), context %s\n", b.Platform, b.Dockerfile, b.Digest, b.ContextType)
			if b.Revision != "" {
				fmt.Printf("Dockerfile source %s@%s\n", b.Repository, b.Revision)
			}
			if b.Context != "" {
				fmt.Printf("Context SHA-256 %s\n", b.Context)
			}
			if e := d.Local.Environment; e != nil {
				fmt.Printf("Input image %s (config %s, platform %s)\n", e.Image, e.ImageConfig, e.Platform)
			}
			if b.PreparedImage != "" {
				fmt.Printf("Prepared image %s\n", b.PreparedImage)
			}
			if len(b.Skipped) > 0 {
				fmt.Printf("Skipped wrapper and separate control: %s\n", strings.Join(b.Skipped, ", "))
			}
		}
		if p := d.Local.Prepared; p != nil {
			fmt.Printf("Prepared image vs CI · config %s · platform %s · files %s · runtime %s\n", p.Config, p.Platform, p.Files, p.Runtime)
		}
		fmt.Printf("Local result: %s %s\n", d.Local.Outcome, d.Local.Note)
		printRetries(d.Local.Retries)
		for _, a := range d.Local.Patched {
			fmt.Printf("Patched %s · %s", d.Local.Side, a.Status)
			if a.Tests > 0 {
				fmt.Printf(" · %d tests", a.Tests)
			}
			if a.Failure != "" {
				fmt.Printf(" %q", a.Failure)
			}
			fmt.Println()
		}
	}
	if d.Source != "" || d.Diff != "" {
		fmt.Println(strings.Map(func(r rune) rune {
			if r < 32 && r != '\n' && r != '\t' || r == 127 {
				return -1
			}
			return r
		}, d.Source+d.Diff))
	}
	if d.Truncated {
		fmt.Println("[truncated]")
	}
}
