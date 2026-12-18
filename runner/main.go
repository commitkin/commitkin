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
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type consumer struct {
	Framework  string   `json:"framework,omitempty"`
	Repository string   `json:"repository"`
	Branch     string   `json:"default_branch"`
	Lockfile   string   `json:"lockfile"`
	Command    []string `json:"command"`
}

type discovery struct {
	packageFields
	Branch    string     `json:"default_branch"`
	Consumers []consumer `json:"consumers"`
	Gaps      []setupGap `json:"gaps,omitempty"`

	root, producer string
	ssh            bool
}

type finding struct {
	SelectedVersion string `json:"selected_version,omitempty"`
	Repository      string `json:"repository"`
	Revision        string `json:"revision,omitempty"`
	Lockfile        string `json:"lockfile"`
	Verdict         string `json:"verdict"`
	Reason          string `json:"reason,omitempty"`
	Failure         string `json:"failure,omitempty"`
}

type result struct {
	Version   int       `json:"version"`
	Producer  string    `json:"producer,omitempty"`
	Base      string    `json:"base,omitempty"`
	Candidate string    `json:"candidate_tree,omitempty"`
	Consumers []finding `json:"consumers"`
	Error     string    `json:"error,omitempty"`
}

func (r result) exitCode() int {
	code := 0
	if r.Error != "" || len(r.Consumers) == 0 {
		code = 2
	}
	for _, f := range r.Consumers {
		if f.Verdict == "regression" {
			return 1
		}
		if f.Verdict != "pass" {
			code = 2
		}
	}
	return code
}

func (d *discovery) load(ctx context.Context, client *http.Client, selection string, includeGaps bool) error {
	rootOut, err := git(ctx, "", nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return errors.New("run this command inside the producer repository")
	}
	root := strings.TrimSpace(string(rootOut))
	origin, err := git(ctx, root, nil, "config", "--get", "remote.origin.url")
	if err != nil {
		return errors.New("missing Git origin")
	}
	name, ssh, err := remoteName(strings.TrimSpace(string(origin)))
	if err != nil {
		return err
	}
	d.root, d.producer, d.ssh = root, name, ssh
	addr := os.Getenv("COMMITKIN_URL")
	if addr == "" {
		addr = "https://app.commitkin.com"
	}
	addr, err = serviceURL(addr)
	if err != nil {
		return err
	}
	token := os.Getenv("COMMITKIN_TOKEN")
	if token == "" {
		return errors.New("set COMMITKIN_TOKEN from " + addr + "/cli")
	}
	params := url.Values{"producer": {name}}
	if includeGaps {
		params.Set("include_gaps", "true")
	}
	if selection != "" {
		if !validRepo(selection) {
			return errors.New("use --consumer owner/repo")
		}
		params.Set("consumer", selection)
	}
	resp, err := request(ctx, client, "GET", addr+"/api/cli/consumers?"+params.Encode(), token, nil)
	if err != nil {
		var status httpStatusError
		if errors.As(err, &status) {
			switch status.code {
			case http.StatusUnauthorized:
				return errors.New("check your read-only CLI token at " + addr + "/cli")
			case http.StatusNotFound:
				return errors.New("no visible package for this origin, check registration and access")
			}
		}
		return err
	}
	defer resp.Body.Close()
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, d) != nil || d.Consumers == nil {
		return errors.New("invalid consumer discovery response")
	}
	return nil
}

func check(ctx context.Context, d discovery, r *result) error {
	if len(d.Consumers) == 0 {
		return errors.New("no verified consumers available for this selection")
	}
	work, err := os.MkdirTemp("", "commitkin-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	src, base, tree, err := producerSnapshot(ctx, d.root, work, d.Branch)
	if err != nil {
		return err
	}
	r.Base = base
	r.Candidate = tree
	type snapshot struct {
		revision, archive string
		settings          settings
		err               error
	}
	fetched := map[string]snapshot{}
	for _, c := range d.Consumers {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		snap, ok := fetched[c.Repository]
		if !ok {
			dir, err := os.MkdirTemp(work, "consumer-")
			if err != nil {
				return err
			}
			var workflow []byte
			snap.revision, snap.archive, workflow, snap.err = fetchConsumer(ctx, dir, c.Repository, c.Branch, d.ssh)
			if snap.err == nil {
				snap.settings, snap.err = workflowSettings(workflow, d.Ecosystem)
			}
			fetched[c.Repository] = snap
		}
		f := finding{Repository: c.Repository, Lockfile: c.Lockfile, Revision: snap.revision}
		if snap.err != nil {
			f.Verdict = "ci_only"
			f.Reason = snap.err.Error()
		} else {
			src.Consumer = snap.archive
			e, err := compare(ctx, inputs{packageFields: d.packageFields, Framework: c.Framework, Lockfile: c.Lockfile, Command: c.Command}, snap.settings, src)
			if err != nil {
				f.Verdict = "incomplete"
				if errors.Is(err, errImageUnavailable) {
					f.Verdict = "ci_only"
				}
				f.Reason = err.Error()
			} else {
				f.Verdict, f.Reason = e.verdict()
				f.SelectedVersion = e.Base[0].SelectedVersion
				for _, side := range [][]attempt{e.Candidate, e.Base} {
					for _, a := range side {
						if f.Failure == "" {
							f.Failure = a.Failure
						}
					}
				}
			}
		}
		r.Consumers = append(r.Consumers, f)
	}
	return nil
}

const usage = "Usage: commitkin consumers [--consumer owner/repo] [--human] | commitkin check [--consumer owner/repo] [--human] | commitkin investigate [--run UUID | --pr URL] [--human] | " + skillsUsage + " | commitkin ci | commitkin version"

// version is set at build time from runner/VERSION.
var version = "dev"

func run(ctx context.Context, args []string, client *http.Client) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "version", "--version":
		fmt.Println("commitkin " + version)
		return 0
	case "-h", "--help", "help":
		fmt.Println(usage)
		return 0
	case "skills":
		return skills(args[1:])
	case "ci":
		origin, err := serviceURL(os.Getenv("COMMITKIN_URL"))
		id := os.Getenv("EXECUTION_ID")
		if err == nil && (id == "" || len(args) != 1) {
			err = errors.New("ci requires a dispatched execution")
		}
		if err == nil {
			err = runCI(ctx, ciSession{client, origin, id}, 30*time.Second)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	case "investigate":
		return investigate(ctx, client, args[1:])
	case "consumers", "check":
		listConsumers := args[0] == "consumers"
		fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
		filter := fs.String("consumer", "", "select one owner/repo")
		human := fs.Bool("human", false, "show a readable summary instead of the default versioned JSON document")
		if listConsumers {
			fs.Usage = func() {
				fmt.Fprintln(fs.Output(), "Usage: commitkin consumers [--consumer owner/repo] [--human]")
				fmt.Fprintln(fs.Output(), "List visible downstream test targets and setup gaps without checking local readiness or running tests.")
				fmt.Fprintln(fs.Output(), "Exit 0 for available targets without known gaps, 2 for partial, unavailable, empty or failed discovery.")
				fs.PrintDefaults()
			}
		}
		err := fs.Parse(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		var d discovery
		if err == nil && fs.NArg() != 0 {
			err = errors.New(usage)
		}
		if err == nil {
			err = d.load(ctx, client, *filter, listConsumers)
		}
		if listConsumers {
			return reportConsumers(d, *filter, *human, err)
		}
		r := result{Version: 1, Producer: d.producer, Consumers: []finding{}}
		if err == nil {
			err = check(ctx, d, &r)
		}
		if err != nil {
			r.Error = err.Error()
		}
		if *human {
			for _, f := range r.Consumers {
				fmt.Printf("%s (%s): %s %s\n", f.Repository, f.Lockfile, f.Verdict, strings.TrimSpace(f.Reason+" "+f.Failure))
			}
			if r.Error != "" {
				fmt.Fprintln(os.Stderr, r.Error)
			}
		} else if json.NewEncoder(os.Stdout).Encode(r) != nil {
			return 2
		}
		return r.exitCode()
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], httpClient()))
}
