package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/mod/modfile"
)

const overrideUsage = `Usage:
  commitkin override [apply] --ecosystem <npm|python|go|rust|ruby> --package <name> (--source-path <dir> | --repo <owner/repo> [--ref <ref>]) [flags]
  commitkin override revert --state-file <path> [--human]

Apply or revert a deterministic local package override inside a downstream consumer's native CI environment.`

type overrideOptions struct {
	Ecosystem   string
	Package     string
	SourcePath  string
	Repo        string
	Ref         string
	Workdir     string
	VerifyLoad  bool
	SkipBuild   bool
	StateFile   string
	EnvFile     string
	OutputFile  string
	GitHubToken string
	// Override command binaries (primarily for testing).
	GoBin          string
	CargoBin       string
	NodeBin        string
	NpmBin         string
	PythonBin      string
	BundleBin      string
	GitRepoURLFunc func(repo string) string
}

type overrideFileBackup struct {
	Path        string   `json:"path"`
	Existed     bool     `json:"existed"`
	BackupPath  string   `json:"backup_path,omitempty"`
	IsDir       bool     `json:"is_dir,omitempty"`
	IsSymlink   bool     `json:"is_symlink,omitempty"`
	LinkTarget  string   `json:"link_target,omitempty"`
	Mode        uint32   `json:"mode,omitempty"`
	CreatedDirs []string `json:"created_dirs,omitempty"`
}

type overrideState struct {
	Version       int                  `json:"version"`
	Ecosystem     string               `json:"ecosystem"`
	Package       string               `json:"package"`
	Workdir       string               `json:"workdir"`
	SourcePath    string               `json:"source_path"`
	Method        string               `json:"method"`
	BackupDir     string               `json:"backup_dir"`
	CheckoutDir   string               `json:"checkout_dir,omitempty"`
	Backups       []overrideFileBackup `json:"backups"`
	ExtraPaths    []string             `json:"extra_paths,omitempty"`
	PythonRemoved []string             `json:"python_removed,omitempty"`
	Env           map[string]string    `json:"env,omitempty"`
}

type overrideResult struct {
	Version      int               `json:"version"`
	Action       string            `json:"action"`
	Ecosystem    string            `json:"ecosystem"`
	Package      string            `json:"package"`
	Workdir      string            `json:"workdir"`
	SourcePath   string            `json:"source_path"`
	Method       string            `json:"method"`
	Verified     bool              `json:"verified"`
	ResolvedPath string            `json:"resolved_path,omitempty"`
	StateFile    string            `json:"state_file"`
	Env          map[string]string `json:"env,omitempty"`
	Error        string            `json:"error,omitempty"`
}

type overrideRevertResult struct {
	Version   int      `json:"version"`
	Action    string   `json:"action"`
	Ecosystem string   `json:"ecosystem,omitempty"`
	Package   string   `json:"package,omitempty"`
	StateFile string   `json:"state_file"`
	Restored  []string `json:"restored,omitempty"`
	Removed   []string `json:"removed,omitempty"`
	Error     string   `json:"error,omitempty"`
}

func normalizeOverrideEcosystem(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "go", "golang":
		return "go", nil
	case "rust", "cargo":
		return "rust", nil
	case "npm", "node", "nodejs", "ts", "typescript", "js", "javascript":
		return "npm", nil
	case "python", "py", "pypi":
		return "python", nil
	case "ruby", "rubygems", "gem":
		return "ruby", nil
	default:
		return "", fmt.Errorf("unsupported ecosystem %q (expected one of: npm, python, go, rust, ruby)", raw)
	}
}

func runOverride(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, overrideUsage)
		return 2
	}
	sub := "apply"
	rest := args
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Println(overrideUsage)
		return 0
	case "apply":
		rest = args[1:]
	case "revert":
		sub = "revert"
		rest = args[1:]
	}

	if sub == "revert" {
		fs := flag.NewFlagSet("override revert", flag.ContinueOnError)
		stateFile := fs.String("state-file", "", "path to override state file produced by override apply")
		human := fs.Bool("human", false, "show a readable summary instead of JSON")
		fs.Usage = func() {
			fmt.Fprintln(fs.Output(), "Usage: commitkin override revert --state-file <path> [--human]")
			fs.PrintDefaults()
		}
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() != 0 || strings.TrimSpace(*stateFile) == "" {
			fmt.Fprintln(os.Stderr, "override revert requires --state-file")
			return 2
		}
		res, err := revertOverride(*stateFile)
		if err != nil {
			res.Error = err.Error()
		}
		if *human {
			if res.Error != "" {
				fmt.Fprintln(os.Stderr, res.Error)
				return 2
			}
			fmt.Printf("Reverted %s override for %s (%d restored, %d removed)\n", res.Ecosystem, res.Package, len(res.Restored), len(res.Removed))
			return 0
		}
		_ = json.NewEncoder(os.Stdout).Encode(res)
		if err != nil {
			return 2
		}
		return 0
	}

	fs := flag.NewFlagSet("override", flag.ContinueOnError)
	var opts overrideOptions
	human := fs.Bool("human", false, "show a readable summary instead of JSON")
	fs.StringVar(&opts.Ecosystem, "ecosystem", "", "target ecosystem (npm, python, go, rust, ruby)")
	fs.StringVar(&opts.Package, "package", "", "upstream package, module, crate, or gem name")
	fs.StringVar(&opts.SourcePath, "source-path", "", "local directory containing the upstream package source")
	fs.StringVar(&opts.Repo, "repo", "", "upstream GitHub repository (owner/repo) to fetch when --source-path is omitted")
	fs.StringVar(&opts.Ref, "ref", "", "upstream Git ref or commit SHA to checkout with --repo")
	fs.StringVar(&opts.Workdir, "workdir", ".", "consumer directory containing manifests/lockfiles")
	fs.BoolVar(&opts.VerifyLoad, "verify-load", true, "verify that the consumer loads the overridden package")
	fs.BoolVar(&opts.SkipBuild, "skip-build", false, "skip running upstream build script (npm)")
	fs.StringVar(&opts.StateFile, "state-file", "", "path to write reversible override state JSON")
	fs.StringVar(&opts.EnvFile, "env-file", "", "append exported environment variables (KEY=VALUE) to this file, e.g. $GITHUB_ENV")
	fs.StringVar(&opts.OutputFile, "output-file", "", "append GitHub Actions outputs (key=value) to this file, e.g. $GITHUB_OUTPUT")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), overrideUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, overrideUsage)
		return 2
	}
	opts.GitHubToken = os.Getenv("GITHUB_TOKEN")

	res, err := applyOverride(ctx, opts)
	if err != nil {
		res.Error = err.Error()
	}
	if *human {
		if res.Error != "" {
			fmt.Fprintln(os.Stderr, res.Error)
			return 2
		}
		verifiedText := "skipped"
		if res.Verified {
			verifiedText = "verified (" + res.ResolvedPath + ")"
		}
		fmt.Printf("Applied %s override for %s via %s [%s]\n  source: %s\n  state:  %s\n",
			res.Ecosystem, res.Package, res.Method, verifiedText, res.SourcePath, res.StateFile)
		for k, v := range res.Env {
			fmt.Printf("  env:    %s=%s\n", k, v)
		}
		return 0
	}
	_ = json.NewEncoder(os.Stdout).Encode(res)
	if err != nil {
		return 2
	}
	return 0
}

var safeGitRefPattern = regexp.MustCompile(`^[A-Za-z0-9._/@^{}~+-]+$`)

func validateGitRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	if strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") || !safeGitRefPattern.MatchString(ref) {
		return fmt.Errorf("invalid git ref %q", ref)
	}
	return nil
}

func validateOverridePackage(eco, pkg string) error {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return errors.New("package name is required")
	}
	if strings.HasPrefix(pkg, "-") || strings.ContainsAny(pkg, "\r\n\x00") {
		return fmt.Errorf("invalid package name %q", pkg)
	}
	switch eco {
	case "npm":
		if strings.Contains(pkg, "..") || strings.Contains(pkg, "\\") {
			return fmt.Errorf("invalid npm package name %q", pkg)
		}
		if strings.HasPrefix(pkg, "@") {
			parts := strings.Split(pkg, "/")
			if len(parts) != 2 || len(parts[0]) < 2 || parts[1] == "" {
				return fmt.Errorf("invalid scoped npm package name %q", pkg)
			}
		} else if strings.Contains(pkg, "/") {
			return fmt.Errorf("invalid npm package name %q", pkg)
		}
	case "rust":
		if !rustCrateName.MatchString(pkg) {
			return fmt.Errorf("invalid Rust crate name %q", pkg)
		}
	case "ruby":
		if !gemName.MatchString(pkg) {
			return fmt.Errorf("invalid Ruby gem name %q", pkg)
		}
	}
	return nil
}

func applyOverride(ctx context.Context, opts overrideOptions) (overrideResult, error) {
	res := overrideResult{Version: 1, Action: "apply"}
	eco, err := normalizeOverrideEcosystem(opts.Ecosystem)
	if err != nil {
		return res, err
	}
	res.Ecosystem = eco
	opts.Package = strings.TrimSpace(opts.Package)
	res.Package = opts.Package
	if err := validateOverridePackage(eco, opts.Package); err != nil {
		return res, err
	}

	workdir := opts.Workdir
	if strings.TrimSpace(workdir) == "" {
		workdir = "."
	}
	absWorkdir, err := filepath.Abs(workdir)
	if err != nil {
		return res, fmt.Errorf("resolve workdir: %w", err)
	}
	info, err := os.Stat(absWorkdir)
	if err != nil || !info.IsDir() {
		return res, fmt.Errorf("workdir %q is not an accessible directory", absWorkdir)
	}
	res.Workdir = absWorkdir

	if opts.SourcePath == "" && opts.Repo == "" {
		return res, errors.New("either --source-path or --repo must be provided")
	}
	if opts.SourcePath != "" && opts.Repo != "" {
		return res, errors.New("specify either --source-path or --repo, not both")
	}

	tempBase := os.Getenv("RUNNER_TEMP")
	if tempBase != "" {
		if st, err := os.Stat(tempBase); err != nil || !st.IsDir() {
			tempBase = ""
		}
	}
	stateDir, err := os.MkdirTemp(tempBase, "commitkin-override-")
	if err != nil {
		return res, fmt.Errorf("create override state directory: %w", err)
	}
	backupDir := filepath.Join(stateDir, "backups")
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return res, err
	}
	stateFile := opts.StateFile
	if strings.TrimSpace(stateFile) == "" {
		stateFile = filepath.Join(stateDir, "state.json")
	} else {
		stateFile, err = filepath.Abs(stateFile)
		if err != nil {
			return res, err
		}
		if err := os.MkdirAll(filepath.Dir(stateFile), 0755); err != nil {
			return res, err
		}
	}
	res.StateFile = stateFile

	state := &overrideState{
		Version:   1,
		Ecosystem: eco,
		Package:   opts.Package,
		Workdir:   absWorkdir,
		BackupDir: backupDir,
		Env:       map[string]string{},
	}

	var absSource string
	if opts.SourcePath != "" {
		absSource, err = filepath.Abs(opts.SourcePath)
		if err != nil {
			return res, fmt.Errorf("resolve source-path: %w", err)
		}
		st, statErr := os.Stat(absSource)
		if statErr != nil || !st.IsDir() {
			return res, fmt.Errorf("source-path %q is not an accessible directory", absSource)
		}
	} else {
		checkoutDir := filepath.Join(stateDir, "upstream")
		if err := checkoutUpstreamRepo(ctx, opts.Repo, opts.Ref, checkoutDir, opts.GitHubToken, opts.GitRepoURLFunc); err != nil {
			return res, err
		}
		state.CheckoutDir = checkoutDir
		absSource = checkoutDir
	}
	state.SourcePath = absSource
	res.SourcePath = absSource

	var resolvedPath string
	switch eco {
	case "go":
		resolvedPath, err = applyGoOverride(ctx, opts, state)
	case "rust":
		resolvedPath, err = applyRustOverride(ctx, opts, state)
	case "npm":
		resolvedPath, err = applyNpmOverride(ctx, opts, state)
	case "python":
		resolvedPath, err = applyPythonOverride(ctx, opts, state)
	case "ruby":
		resolvedPath, err = applyRubyOverride(ctx, opts, state)
	default:
		err = fmt.Errorf("unsupported ecosystem %q", eco)
	}
	if err != nil {
		// Roll back partial modifications so failed overrides leave the workspace clean.
		_ = restoreStateBackups(state)
		return res, err
	}

	if err := writeOverrideState(stateFile, state); err != nil {
		return res, err
	}

	res.Method = state.Method
	res.Verified = opts.VerifyLoad
	res.ResolvedPath = resolvedPath
	if len(state.Env) > 0 {
		res.Env = state.Env
	}

	if opts.EnvFile != "" && len(state.Env) > 0 {
		if err := appendGitHubKeyValues(opts.EnvFile, state.Env); err != nil {
			return res, fmt.Errorf("write env-file: %w", err)
		}
	}
	if opts.OutputFile != "" {
		outputs := map[string]string{
			"source-path":   res.SourcePath,
			"state-file":    res.StateFile,
			"verified":      fmt.Sprintf("%t", res.Verified),
			"resolved-path": res.ResolvedPath,
		}
		if err := appendGitHubKeyValues(opts.OutputFile, outputs); err != nil {
			return res, fmt.Errorf("write output-file: %w", err)
		}
	}
	return res, nil
}

func checkoutUpstreamRepo(ctx context.Context, repo, ref, dest, token string, urlFn func(string) string) error {
	repo = strings.TrimSpace(repo)
	ref = strings.TrimSpace(ref)
	if !validRepo(repo) {
		return fmt.Errorf("invalid upstream repo %q (expected owner/repo)", repo)
	}
	if err := validateGitRef(ref); err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	remoteURL := "https://github.com/" + repo + ".git"
	if urlFn != nil {
		remoteURL = urlFn(repo)
	}

	gitRun := func(args ...string) error {
		cmd := gitCommand(ctx, dest, nil, args...)
		if token != "" && strings.HasPrefix(remoteURL, "https://github.com/") {
			header := "AUTHORIZATION: basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
			cmd.Args = append([]string{"git", "-c", "http.https://github.com/.extraheader=" + header}, args...)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if token != "" {
				msg = strings.ReplaceAll(msg, token, "***")
			}
			if msg != "" {
				return fmt.Errorf("git %s: %s", args[0], msg)
			}
			return fmt.Errorf("git %s: %w", args[0], err)
		}
		return nil
	}

	if err := gitRun("init", "-q"); err != nil {
		return err
	}
	if err := gitRun("remote", "add", "origin", "--", remoteURL); err != nil {
		return err
	}
	if ref == "" {
		if err := gitRun("fetch", "--depth=1", "--no-tags", "origin", "HEAD"); err != nil {
			return err
		}
	} else {
		if err := gitRun("fetch", "--depth=1", "--no-tags", "origin", ref); err != nil {
			// Fallback to full fetch if the remote does not allow shallow fetch of an arbitrary SHA.
			if err2 := gitRun("fetch", "--no-tags", "origin"); err2 != nil {
				return err
			}
			if err2 := gitRun("checkout", "--detach", ref); err2 != nil {
				return err2
			}
			return nil
		}
	}
	return gitRun("checkout", "--detach", "FETCH_HEAD")
}

// --- Backup & Revert Helpers ---

func (s *overrideState) backupFile(absPath string) error {
	for _, b := range s.Backups {
		if b.Path == absPath {
			return nil
		}
	}
	info, err := os.Lstat(absPath)
	if errors.Is(err, os.ErrNotExist) {
		createdDirs := missingParentDirs(absPath, s.Workdir)
		s.Backups = append(s.Backups, overrideFileBackup{
			Path:        absPath,
			Existed:     false,
			CreatedDirs: createdDirs,
		})
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(absPath)
		if err != nil {
			return err
		}
		if st, stErr := os.Stat(absPath); stErr == nil && st.IsDir() {
			if err := os.Remove(absPath); err != nil {
				return err
			}
		}
		s.Backups = append(s.Backups, overrideFileBackup{
			Path:       absPath,
			Existed:    true,
			IsSymlink:  true,
			LinkTarget: target,
		})
		return nil
	}
	idx := len(s.Backups)
	backupPath := filepath.Join(s.BackupDir, fmt.Sprintf("entry-%03d-%s", idx, filepath.Base(absPath)))
	if info.IsDir() {
		if err := moveDir(absPath, backupPath); err != nil {
			return err
		}
		s.Backups = append(s.Backups, overrideFileBackup{
			Path:       absPath,
			Existed:    true,
			IsDir:      true,
			BackupPath: backupPath,
			Mode:       uint32(info.Mode().Perm()),
		})
		return nil
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(backupPath, data, 0600); err != nil {
		return err
	}
	s.Backups = append(s.Backups, overrideFileBackup{
		Path:       absPath,
		Existed:    true,
		BackupPath: backupPath,
		Mode:       uint32(info.Mode().Perm()),
	})
	return nil
}

func missingParentDirs(absPath, stopAt string) []string {
	var missing []string
	dir := filepath.Dir(absPath)
	stopClean := filepath.Clean(stopAt)
	for {
		dirClean := filepath.Clean(dir)
		if dirClean == stopClean || dirClean == filepath.Dir(dirClean) {
			break
		}
		if _, err := os.Stat(dirClean); errors.Is(err, os.ErrNotExist) {
			missing = append(missing, dirClean)
			dir = filepath.Dir(dirClean)
			continue
		}
		break
	}
	return missing
}

func moveDir(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyDirFiltered(src, dst, nil); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

func copyDirFiltered(src, dst string, skip func(rel string, d fs.DirEntry) bool) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel != "." && skip != nil && skip(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			return os.Symlink(linkTarget, target)
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0700)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return copyRegularFile(path, target, info.Mode().Perm())
	})
}

func copyRegularFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeOverrideState(path string, state *overrideState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func revertOverride(stateFile string) (overrideRevertResult, error) {
	res := overrideRevertResult{Version: 1, Action: "revert", StateFile: stateFile}
	data, err := os.ReadFile(stateFile)
	if err != nil {
		return res, fmt.Errorf("read state file: %w", err)
	}
	var state overrideState
	if err := json.Unmarshal(data, &state); err != nil {
		return res, fmt.Errorf("parse state file: %w", err)
	}
	res.Ecosystem = state.Ecosystem
	res.Package = state.Package

	restored, removed, err := restoreStateBackupsDetailed(&state)
	res.Restored = restored
	res.Removed = removed
	if err != nil {
		return res, err
	}
	if state.BackupDir != "" {
		_ = os.RemoveAll(state.BackupDir)
	}
	if state.CheckoutDir != "" {
		_ = os.RemoveAll(state.CheckoutDir)
	}
	_ = os.Remove(stateFile)
	return res, nil
}

func restoreStateBackups(state *overrideState) error {
	_, _, err := restoreStateBackupsDetailed(state)
	return err
}

func restoreStateBackupsDetailed(state *overrideState) (restored, removed []string, err error) {
	for _, p := range state.PythonRemoved {
		if rmErr := os.RemoveAll(p); rmErr == nil {
			removed = append(removed, p)
		}
	}
	for _, p := range state.ExtraPaths {
		if _, stErr := os.Lstat(p); stErr == nil {
			if rmErr := os.RemoveAll(p); rmErr != nil && err == nil {
				err = rmErr
			} else {
				removed = append(removed, p)
			}
		}
	}
	// Restore in reverse order so nested paths unwind cleanly.
	for i := len(state.Backups) - 1; i >= 0; i-- {
		b := state.Backups[i]
		if !b.Existed {
			if _, stErr := os.Lstat(b.Path); stErr == nil {
				if rmErr := os.RemoveAll(b.Path); rmErr != nil && err == nil {
					err = rmErr
				} else {
					removed = append(removed, b.Path)
				}
			}
			for _, dir := range b.CreatedDirs {
				_ = os.Remove(dir) // only removes if empty
			}
			continue
		}
		if b.IsSymlink {
			_ = os.RemoveAll(b.Path)
			if mkErr := os.MkdirAll(filepath.Dir(b.Path), 0755); mkErr != nil && err == nil {
				err = mkErr
				continue
			}
			if lnErr := os.Symlink(b.LinkTarget, b.Path); lnErr != nil && err == nil {
				err = lnErr
			} else {
				restored = append(restored, b.Path)
			}
			continue
		}
		if b.IsDir {
			_ = os.RemoveAll(b.Path)
			if mvErr := moveDir(b.BackupPath, b.Path); mvErr != nil && err == nil {
				err = mvErr
			} else {
				restored = append(restored, b.Path)
			}
			continue
		}
		data, rdErr := os.ReadFile(b.BackupPath)
		if rdErr != nil {
			if err == nil {
				err = rdErr
			}
			continue
		}
		if mkErr := os.MkdirAll(filepath.Dir(b.Path), 0755); mkErr != nil && err == nil {
			err = mkErr
			continue
		}
		perm := fs.FileMode(b.Mode)
		if perm == 0 {
			perm = 0644
		}
		if wrErr := os.WriteFile(b.Path, data, perm); wrErr != nil && err == nil {
			err = wrErr
		} else {
			restored = append(restored, b.Path)
		}
	}
	return restored, removed, err
}

func appendGitHubKeyValues(path string, values map[string]string) error {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	for _, k := range keys {
		v := values[k]
		if strings.ContainsAny(v, "\r\n") {
			delim := "COMMITKIN_EOF_" + hex.EncodeToString(sha256Sum([]byte(k + "=" + v))[:8])
			fmt.Fprintf(&buf, "%s<<%s\n%s\n%s\n", k, delim, v, delim)
		} else {
			fmt.Fprintf(&buf, "%s=%s\n", k, v)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(buf.Bytes())
	return err
}

func sha256Sum(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	// Resolve existing ancestor symlinks (e.g., /tmp -> /private/tmp on macOS) when leaf doesn't exist yet.
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{real}, tail...)
			return filepath.Clean(filepath.Join(parts...))
		}
	}
	return filepath.Clean(abs)
}

func isPathWithin(path, root string) bool {
	cPath := canonicalPath(path)
	cRoot := canonicalPath(root)
	if cPath == cRoot {
		return true
	}
	rel, err := filepath.Rel(cRoot, cPath)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func runToolCmd(ctx context.Context, dir string, extraEnv []string, bin string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.String(), stderr.String(), fmt.Errorf("%s %s: %w: %s", bin, strings.Join(args, " "), err, detail)
		}
		return stdout.String(), stderr.String(), fmt.Errorf("%s %s: %w", bin, strings.Join(args, " "), err)
	}
	return stdout.String(), stderr.String(), nil
}

func mergeEnv(base, overrides []string) []string {
	keys := map[string]string{}
	order := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, seen := keys[k]; !seen {
			order = append(order, k)
		}
		keys[k] = v
	}
	for _, kv := range overrides {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, seen := keys[k]; !seen {
			order = append(order, k)
		}
		keys[k] = v
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+keys[k])
	}
	return out
}

func binOrDefault(override, def string) string {
	if strings.TrimSpace(override) != "" {
		return override
	}
	return def
}

// --- 1. Go Override ---

func applyGoOverride(ctx context.Context, opts overrideOptions, state *overrideState) (string, error) {
	goBin := binOrDefault(opts.GoBin, "go")
	upstreamModPath := filepath.Join(state.SourcePath, "go.mod")
	upstreamData, err := os.ReadFile(upstreamModPath)
	if err != nil {
		return "", fmt.Errorf("upstream go.mod not found at %s: %w", upstreamModPath, err)
	}
	upstreamMod, err := modfile.Parse(upstreamModPath, upstreamData, nil)
	if err != nil {
		return "", fmt.Errorf("parse upstream go.mod: %w", err)
	}
	if upstreamMod.Module == nil || upstreamMod.Module.Mod.Path != state.Package {
		got := ""
		if upstreamMod.Module != nil {
			got = upstreamMod.Module.Mod.Path
		}
		return "", fmt.Errorf("upstream go.mod declares module %q, expected %q", got, state.Package)
	}

	goWorkPath := filepath.Join(state.Workdir, "go.work")
	goModPath := filepath.Join(state.Workdir, "go.mod")
	useWork := false
	if _, err := os.Stat(goWorkPath); err == nil {
		useWork = true
	} else if _, err := os.Stat(goModPath); err != nil {
		return "", fmt.Errorf("consumer go.mod or go.work not found in %s", state.Workdir)
	}

	if useWork {
		if err := state.backupFile(goWorkPath); err != nil {
			return "", err
		}
		goWorkSum := filepath.Join(state.Workdir, "go.work.sum")
		if _, err := os.Stat(goWorkSum); err == nil {
			if err := state.backupFile(goWorkSum); err != nil {
				return "", err
			}
		}
		if _, _, err := runToolCmd(ctx, state.Workdir, nil, goBin, "work", "edit", "-replace", state.Package+"="+state.SourcePath); err != nil {
			return "", err
		}
		state.Method = "go.work replace"
	} else {
		if err := state.backupFile(goModPath); err != nil {
			return "", err
		}
		goSumPath := filepath.Join(state.Workdir, "go.sum")
		if _, err := os.Stat(goSumPath); err == nil {
			if err := state.backupFile(goSumPath); err != nil {
				return "", err
			}
		}
		if _, _, err := runToolCmd(ctx, state.Workdir, nil, goBin, "mod", "edit", "-replace", state.Package+"="+state.SourcePath); err != nil {
			return "", err
		}
		state.Method = "go.mod replace"
	}

	if !opts.VerifyLoad {
		return "", nil
	}

	stdout, _, err := runToolCmd(ctx, state.Workdir, nil, goBin, "list", "-m", "-json", state.Package)
	if err != nil {
		return "", fmt.Errorf("verify Go override via go list -m: %w", err)
	}
	var listed struct {
		Path    string `json:"Path"`
		Dir     string `json:"Dir"`
		Replace *struct {
			Path string `json:"Path"`
			Dir  string `json:"Dir"`
		} `json:"Replace"`
	}
	if err := json.Unmarshal([]byte(stdout), &listed); err != nil {
		return "", fmt.Errorf("parse go list -m output: %w", err)
	}
	resolved := listed.Dir
	if listed.Replace != nil && listed.Replace.Dir != "" {
		resolved = listed.Replace.Dir
	}
	if resolved == "" || canonicalPath(resolved) != canonicalPath(state.SourcePath) {
		return "", fmt.Errorf("go list -m resolved %s to %q, expected %q", state.Package, resolved, state.SourcePath)
	}
	return resolved, nil
}

// --- 2. Rust Override ---

func applyRustOverride(ctx context.Context, opts overrideOptions, state *overrideState) (string, error) {
	cargoBin := binOrDefault(opts.CargoBin, "cargo")
	crateDir, err := resolveRustCrateDir(state.SourcePath, state.Package)
	if err != nil {
		return "", err
	}
	consumerManifest := filepath.Join(state.Workdir, "Cargo.toml")
	if _, err := os.Stat(consumerManifest); err != nil {
		return "", fmt.Errorf("consumer Cargo.toml not found in %s", state.Workdir)
	}

	cargoConfigPath := filepath.Join(state.Workdir, ".cargo", "config.toml")
	if err := state.backupFile(cargoConfigPath); err != nil {
		return "", err
	}
	cargoLockPath := filepath.Join(state.Workdir, "Cargo.lock")
	if _, err := os.Stat(cargoLockPath); err == nil {
		if err := state.backupFile(cargoLockPath); err != nil {
			return "", err
		}
	}

	cfg := map[string]any{}
	if existing, err := os.ReadFile(cargoConfigPath); err == nil {
		if err := toml.Unmarshal(existing, &cfg); err != nil {
			return "", fmt.Errorf("parse existing .cargo/config.toml: %w", err)
		}
	}
	patchTable, _ := cfg["patch"].(map[string]any)
	if patchTable == nil {
		patchTable = map[string]any{}
		cfg["patch"] = patchTable
	}
	cratesIO, _ := patchTable["crates-io"].(map[string]any)
	if cratesIO == nil {
		cratesIO = map[string]any{}
		patchTable["crates-io"] = cratesIO
	}
	cratesIO[state.Package] = map[string]any{
		"path": filepath.ToSlash(crateDir),
	}

	if err := os.MkdirAll(filepath.Dir(cargoConfigPath), 0755); err != nil {
		return "", err
	}
	var encoded bytes.Buffer
	if err := toml.NewEncoder(&encoded).Encode(cfg); err != nil {
		return "", fmt.Errorf("encode .cargo/config.toml: %w", err)
	}
	if err := os.WriteFile(cargoConfigPath, encoded.Bytes(), 0644); err != nil {
		return "", err
	}
	state.Method = "cargo .cargo/config.toml patch.crates-io"

	if !opts.VerifyLoad {
		return "", nil
	}

	stdout, _, err := runToolCmd(ctx, state.Workdir, nil, cargoBin, "metadata", "--format-version", "1")
	if err != nil {
		return "", fmt.Errorf("verify Rust override via cargo metadata: %w", err)
	}
	var meta struct {
		Packages []struct {
			ID           string  `json:"id"`
			Name         string  `json:"name"`
			Source       *string `json:"source"`
			ManifestPath string  `json:"manifest_path"`
		} `json:"packages"`
	}
	if err := json.Unmarshal([]byte(stdout), &meta); err != nil {
		return "", fmt.Errorf("parse cargo metadata output: %w", err)
	}
	wantNorm := normalizeRustName(state.Package)
	wantDir := canonicalPath(crateDir)
	for _, p := range meta.Packages {
		if normalizeRustName(p.Name) != wantNorm {
			continue
		}
		if p.Source != nil && *p.Source != "" {
			continue
		}
		manifestDir := filepath.Dir(p.ManifestPath)
		if canonicalPath(manifestDir) == wantDir {
			return manifestDir, nil
		}
	}
	return "", fmt.Errorf("cargo metadata did not resolve local crate %q from %s", state.Package, crateDir)
}

func normalizeRustName(name string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_")
}

func resolveRustCrateDir(sourcePath, pkg string) (string, error) {
	rootManifest := filepath.Join(sourcePath, "Cargo.toml")
	data, err := os.ReadFile(rootManifest)
	if err != nil {
		return "", fmt.Errorf("upstream Cargo.toml not found at %s: %w", rootManifest, err)
	}
	var manifest struct {
		Package struct {
			Name string `toml:"name"`
		} `toml:"package"`
		Workspace struct {
			Members []string `toml:"members"`
		} `toml:"workspace"`
	}
	if err := toml.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("parse upstream Cargo.toml: %w", err)
	}
	want := normalizeRustName(pkg)
	if manifest.Package.Name != "" && normalizeRustName(manifest.Package.Name) == want {
		return sourcePath, nil
	}
	for _, pattern := range manifest.Workspace.Members {
		matches, err := filepath.Glob(filepath.Join(sourcePath, pattern))
		if err != nil {
			continue
		}
		sort.Strings(matches)
		for _, m := range matches {
			memberToml := filepath.Join(m, "Cargo.toml")
			mData, err := os.ReadFile(memberToml)
			if err != nil {
				continue
			}
			var member struct {
				Package struct {
					Name string `toml:"name"`
				} `toml:"package"`
			}
			if toml.Unmarshal(mData, &member) == nil && normalizeRustName(member.Package.Name) == want {
				return m, nil
			}
		}
	}
	if manifest.Package.Name != "" {
		return "", fmt.Errorf("upstream Cargo.toml declares crate %q, expected %q", manifest.Package.Name, pkg)
	}
	return "", fmt.Errorf("crate %q not found in upstream workspace %s", pkg, sourcePath)
}

// --- 3. npm / TypeScript Override ---

func applyNpmOverride(ctx context.Context, opts overrideOptions, state *overrideState) (string, error) {
	nodeBin := binOrDefault(opts.NodeBin, "node")
	npmBin := binOrDefault(opts.NpmBin, "npm")

	upstreamPkgPath := filepath.Join(state.SourcePath, "package.json")
	upstreamBytes, err := os.ReadFile(upstreamPkgPath)
	if err != nil {
		return "", fmt.Errorf("upstream package.json not found at %s: %w", upstreamPkgPath, err)
	}
	var upstreamPkg struct {
		Name            string            `json:"name"`
		Version         string            `json:"version"`
		Main            string            `json:"main"`
		Scripts         map[string]string `json:"scripts"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(upstreamBytes, &upstreamPkg); err != nil {
		return "", fmt.Errorf("parse upstream package.json: %w", err)
	}
	if upstreamPkg.Name != state.Package {
		return "", fmt.Errorf("upstream package.json declares name %q, expected %q", upstreamPkg.Name, state.Package)
	}

	consumerPkgPath := filepath.Join(state.Workdir, "package.json")
	consumerBytes, err := os.ReadFile(consumerPkgPath)
	if err != nil {
		return "", fmt.Errorf("consumer package.json not found at %s: %w", consumerPkgPath, err)
	}
	var consumerPkg map[string]any
	if err := json.Unmarshal(consumerBytes, &consumerPkg); err != nil {
		return "", fmt.Errorf("parse consumer package.json: %w", err)
	}

	// Build upstream package if it defines a build script and --skip-build is not set.
	if !opts.SkipBuild && strings.TrimSpace(upstreamPkg.Scripts["build"]) != "" {
		if len(upstreamPkg.DevDependencies) > 0 {
			if _, err := os.Stat(filepath.Join(state.SourcePath, "node_modules")); errors.Is(err, os.ErrNotExist) {
				installCmd := []string{"install", "--no-audit", "--no-fund"}
				if _, lockErr := os.Stat(filepath.Join(state.SourcePath, "package-lock.json")); lockErr == nil {
					installCmd = []string{"ci", "--no-audit", "--no-fund"}
				}
				if _, _, err := runToolCmd(ctx, state.SourcePath, nil, npmBin, installCmd...); err != nil {
					return "", fmt.Errorf("install upstream build dependencies: %w", err)
				}
			}
		}
		if _, _, err := runToolCmd(ctx, state.SourcePath, nil, npmBin, "run", "build"); err != nil {
			return "", fmt.Errorf("build upstream npm package: %w", err)
		}
	}

	// Inject overrides (and resolutions if yarn.lock is present) into consumer package.json.
	if err := state.backupFile(consumerPkgPath); err != nil {
		return "", err
	}
	fileSpec := "file:" + filepath.ToSlash(state.SourcePath)
	overridesMap, _ := consumerPkg["overrides"].(map[string]any)
	if overridesMap == nil {
		overridesMap = map[string]any{}
		consumerPkg["overrides"] = overridesMap
	}
	overridesMap[state.Package] = fileSpec

	if _, err := os.Stat(filepath.Join(state.Workdir, "yarn.lock")); err == nil {
		resMap, _ := consumerPkg["resolutions"].(map[string]any)
		if resMap == nil {
			resMap = map[string]any{}
			consumerPkg["resolutions"] = resMap
		}
		resMap[state.Package] = fileSpec
	}

	updatedPkg, err := json.MarshalIndent(consumerPkg, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(consumerPkgPath, append(updatedPkg, '\n'), 0644); err != nil {
		return "", err
	}

	// Swap every installed copy in node_modules (or populate top-level node_modules/<pkg>).
	targets := findNpmInstalledTargets(state.Workdir, state.Package)
	for _, target := range targets {
		if err := state.backupFile(target); err != nil {
			return "", err
		}
		if err := os.MkdirAll(target, 0755); err != nil {
			return "", err
		}
		skip := func(rel string, d fs.DirEntry) bool {
			first := strings.Split(filepath.ToSlash(rel), "/")[0]
			return first == ".git" || first == "node_modules"
		}
		if err := copyDirFiltered(state.SourcePath, target, skip); err != nil {
			return "", fmt.Errorf("copy upstream package into %s: %w", target, err)
		}
		if err := restorePreservedNpmNodeModules(state, target); err != nil {
			return "", fmt.Errorf("preserve installed dependencies in %s: %w", target, err)
		}
	}
	state.Method = "npm overrides + node_modules swap"

	if !opts.VerifyLoad {
		return "", nil
	}

	// Use an ESM script with createRequire + import.meta.resolve fallback so both CJS and ESM-only packages resolve.
	esmVerify := `
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";

const pkg = process.env.COMMITKIN_VERIFY_PKG;
const req = createRequire(path.join(process.cwd(), "package.json"));
let resolved;
try {
  resolved = req.resolve(pkg);
} catch (err) {
  try {
    const url = import.meta.resolve(pkg);
    resolved = url.startsWith("file://") ? fileURLToPath(url) : url;
  } catch {
    throw err;
  }
}
process.stdout.write("\nCOMMITKIN_VERIFY_JSON:" + JSON.stringify({ resolved }) + "\n");
`
	stdout, _, err := runToolCmd(ctx, state.Workdir, []string{"COMMITKIN_VERIFY_PKG=" + state.Package}, nodeBin, "--input-type=module", "-e", esmVerify)
	if err != nil {
		return "", fmt.Errorf("verify npm override via require.resolve: %w", err)
	}
	payload, err := extractVerifyJSON(stdout)
	if err != nil {
		return "", fmt.Errorf("parse npm verification output: %w", err)
	}
	var verifiedNpm struct {
		Resolved string `json:"resolved"`
	}
	if err := json.Unmarshal([]byte(payload), &verifiedNpm); err != nil {
		return "", fmt.Errorf("parse npm verification JSON: %w", err)
	}
	resolved := strings.TrimSpace(verifiedNpm.Resolved)
	if resolved == "" {
		return "", fmt.Errorf("node resolved empty path for %q", state.Package)
	}
	matchedTarget := ""
	for _, t := range targets {
		if isPathWithin(resolved, t) {
			matchedTarget = t
			break
		}
	}
	if matchedTarget == "" && !isPathWithin(resolved, state.SourcePath) {
		return "", fmt.Errorf("node resolved %q to %q, outside overridden package", state.Package, resolved)
	}
	if matchedTarget != "" {
		rel, relErr := filepath.Rel(canonicalPath(matchedTarget), canonicalPath(resolved))
		if relErr != nil {
			return "", fmt.Errorf("compute relative resolved entrypoint: %w", relErr)
		}
		srcFile := filepath.Join(state.SourcePath, rel)
		srcHash, err1 := fileSHA256(srcFile)
		dstHash, err2 := fileSHA256(resolved)
		if err1 != nil || err2 != nil || srcHash != dstHash {
			return "", fmt.Errorf("resolved file %s does not match upstream source %s", resolved, srcFile)
		}
	}
	return resolved, nil
}

func findNpmInstalledTargets(workdir, pkg string) []string {
	nmRoot := filepath.Join(workdir, "node_modules")
	pkgRel := filepath.FromSlash(pkg)
	primary := filepath.Join(nmRoot, pkgRel)
	seen := map[string]bool{}
	var targets []string
	addTarget := func(cand string) {
		target := filepath.Clean(cand)
		if linfo, lerr := os.Lstat(target); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			// Preserve pnpm-style directory symlinks so Node keeps resolving sibling
			// dependencies from .pnpm/<pkg>/node_modules instead of the consumer root.
			if real, rerr := filepath.EvalSymlinks(target); rerr == nil {
				if rinfo, serr := os.Stat(real); serr == nil && rinfo.IsDir() &&
					(isPathWithin(real, workdir) || strings.Contains(filepath.ToSlash(real), "/node_modules/.pnpm/")) {
					target = filepath.Clean(real)
				}
			}
		}
		key := canonicalPath(target)
		if !seen[key] {
			seen[key] = true
			targets = append(targets, target)
		}
	}

	if st, err := os.Stat(nmRoot); err == nil && st.IsDir() {
		_ = filepath.WalkDir(nmRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if d.Name() == ".bin" || d.Name() == ".cache" {
				return filepath.SkipDir
			}
			if d.Name() == "node_modules" {
				cand := filepath.Join(path, pkgRel)
				if info, statErr := os.Stat(cand); statErr == nil && info.IsDir() {
					addTarget(cand)
				}
			}
			return nil
		})
	}
	if len(targets) == 0 {
		targets = append(targets, filepath.Clean(primary))
	}
	sort.Strings(targets)
	return targets
}

func (s *overrideState) backupForPath(absPath string) (overrideFileBackup, bool) {
	clean := filepath.Clean(absPath)
	for _, b := range s.Backups {
		if filepath.Clean(b.Path) == clean {
			return b, true
		}
	}
	return overrideFileBackup{}, false
}

func restorePreservedNpmNodeModules(state *overrideState, target string) error {
	b, ok := state.backupForPath(target)
	if !ok || !b.Existed {
		return nil
	}
	var origRoot string
	switch {
	case b.IsDir && b.BackupPath != "":
		origRoot = b.BackupPath
	case b.IsSymlink && b.LinkTarget != "":
		resolved := b.LinkTarget
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Clean(filepath.Join(filepath.Dir(target), resolved))
		}
		if linkedBackup, ok := state.backupForPath(resolved); ok && linkedBackup.IsDir && linkedBackup.BackupPath != "" {
			origRoot = linkedBackup.BackupPath
		} else {
			origRoot = resolved
		}
	default:
		return nil
	}
	origNM := filepath.Join(origRoot, "node_modules")
	info, err := os.Stat(origNM)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	return copyDirFiltered(origNM, filepath.Join(target, "node_modules"), nil)
}

// --- 4. Python Override ---

func applyPythonOverride(ctx context.Context, opts overrideOptions, state *overrideState) (string, error) {
	pyBin, err := resolvePythonBin(opts.PythonBin, state.Workdir)
	if err != nil {
		return "", err
	}
	importName := detectPythonImportName(state.SourcePath, state.Package)
	srcRoot := detectPythonSourceRoot(state.SourcePath, importName)

	hasManifest := fileExists(filepath.Join(state.SourcePath, "pyproject.toml")) ||
		fileExists(filepath.Join(state.SourcePath, "setup.py")) ||
		fileExists(filepath.Join(state.SourcePath, "setup.cfg"))

	// Snapshot any previously installed distribution files so pip install overrides can be reverted cleanly.
	prevFiles := snapshotPythonDistribution(ctx, pyBin, state.Package)
	for _, f := range prevFiles {
		if err := state.backupFile(f); err != nil {
			return "", err
		}
	}

	installedViaPip := false
	pipEditable := false
	if hasManifest && hasPythonPip(ctx, pyBin) {
		if _, _, err := runToolCmd(ctx, state.Workdir, nil, pyBin, "-m", "pip", "install", "--no-deps", "--no-build-isolation", "--editable", state.SourcePath); err == nil {
			installedViaPip = true
			pipEditable = true
			state.Method = "pip install --no-deps --no-build-isolation --editable"
		} else if _, _, err2 := runToolCmd(ctx, state.Workdir, nil, pyBin, "-m", "pip", "install", "--no-deps", "--no-build-isolation", "--force-reinstall", state.SourcePath); err2 == nil {
			installedViaPip = true
			state.Method = "pip install --no-deps --no-build-isolation"
		}
	} else if hasManifest {
		if uvBin, uvErr := exec.LookPath("uv"); uvErr == nil {
			if _, _, err := runToolCmd(ctx, state.Workdir, nil, uvBin, "pip", "install", "--python", pyBin, "--no-deps", "--no-build-isolation", "--editable", state.SourcePath); err == nil {
				installedViaPip = true
				pipEditable = true
				state.Method = "uv pip install --no-deps --no-build-isolation --editable"
			} else if _, _, err2 := runToolCmd(ctx, state.Workdir, nil, uvBin, "pip", "install", "--python", pyBin, "--no-deps", "--no-build-isolation", "--reinstall", state.SourcePath); err2 == nil {
				installedViaPip = true
				state.Method = "uv pip install --no-deps --no-build-isolation"
			}
		}
	}
	if installedViaPip {
		// Record newly added distribution files so revert can remove them cleanly.
		newFiles := snapshotPythonDistribution(ctx, pyBin, state.Package)
		prevSet := map[string]bool{}
		for _, p := range prevFiles {
			prevSet[p] = true
		}
		for _, p := range newFiles {
			if !prevSet[p] {
				state.PythonRemoved = append(state.PythonRemoved, p)
			}
		}
	}

	if !installedViaPip {
		if srcRoot == "" {
			return "", fmt.Errorf("could not install Python package %q via pip and no importable source layout found in %s", state.Package, state.SourcePath)
		}
		// Install a high-priority .pth hook in site-packages when writable, and export PYTHONPATH.
		if siteDir := detectPythonSitePackages(ctx, pyBin); siteDir != "" && dirWritable(siteDir) {
			pthPath := filepath.Join(siteDir, "_commitkin_override_"+normalizePythonFileSlug(state.Package)+".pth")
			if err := state.backupFile(pthPath); err != nil {
				return "", err
			}
			hook := fmt.Sprintf("import sys; p=%q; (sys.path.remove(p) if p in sys.path else None); sys.path.insert(0, p)\n", srcRoot)
			if err := os.WriteFile(pthPath, []byte(hook), 0644); err != nil {
				return "", err
			}
			state.Method = "python .pth + PYTHONPATH hook"
		} else {
			state.Method = "PYTHONPATH hook"
		}
		pythonPath := srcRoot
		if existing := os.Getenv("PYTHONPATH"); existing != "" {
			pythonPath = srcRoot + string(os.PathListSeparator) + existing
		}
		state.Env["PYTHONPATH"] = pythonPath
	}

	// Prevent subsequent `uv run` test invocations from re-syncing the environment
	// against uv.lock and overwriting our installed override.
	state.Env["UV_NO_SYNC"] = "1"

	if !opts.VerifyLoad {
		return "", nil
	}

	verifyCode := `
import importlib, importlib.metadata, json, os, sys
mod_name = os.environ["COMMITKIN_VERIFY_MOD"]
dist_name = os.environ["COMMITKIN_VERIFY_DIST"]
mod = importlib.import_module(mod_name)
mod_file = getattr(mod, "__file__", None)
if not mod_file:
    paths = list(getattr(mod, "__path__", []))
    mod_file = paths[0] if paths else ""
direct_url = ""
try:
    dist = importlib.metadata.distribution(dist_name)
    du = dist.read_text("direct_url.json")
    if du:
        direct_url = json.loads(du).get("url", "")
except Exception:
    pass
print("COMMITKIN_VERIFY_JSON:" + json.dumps({"file": os.path.realpath(mod_file) if mod_file else "", "direct_url": direct_url}))
`
	extraEnv := []string{
		"COMMITKIN_VERIFY_MOD=" + importName,
		"COMMITKIN_VERIFY_DIST=" + state.Package,
	}
	for k, v := range state.Env {
		extraEnv = append(extraEnv, k+"="+v)
	}
	stdout, _, err := runToolCmd(ctx, state.Workdir, extraEnv, pyBin, "-c", verifyCode)
	if err != nil {
		return "", fmt.Errorf("verify Python override via import %s: %w", importName, err)
	}
	payload, err := extractVerifyJSON(stdout)
	if err != nil {
		return "", fmt.Errorf("parse Python verification output: %w", err)
	}
	var verified struct {
		File      string `json:"file"`
		DirectURL string `json:"direct_url"`
	}
	if err := json.Unmarshal([]byte(payload), &verified); err != nil {
		return "", fmt.Errorf("parse Python verification JSON: %w", err)
	}
	if verified.File == "" {
		return "", fmt.Errorf("python module %q imported without __file__", importName)
	}
	if !installedViaPip || pipEditable {
		if !isPathWithin(verified.File, state.SourcePath) {
			return "", fmt.Errorf("python imported %q from %q, expected inside %q", importName, verified.File, state.SourcePath)
		}
	} else {
		wantURL := "file://" + canonicalPath(state.SourcePath)
		if verified.DirectURL != "" && !strings.HasPrefix(verified.DirectURL, wantURL) && !isPathWithin(verified.File, state.SourcePath) {
			return "", fmt.Errorf("python distribution %q direct_url=%q does not match %q", state.Package, verified.DirectURL, wantURL)
		}
	}
	return verified.File, nil
}

func resolvePythonBin(override, workdir string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return override, nil
	}
	var candidates []string
	if venv := os.Getenv("VIRTUAL_ENV"); venv != "" {
		candidates = append(candidates, filepath.Join(venv, "bin", "python"), filepath.Join(venv, "Scripts", "python.exe"))
	}
	candidates = append(candidates,
		filepath.Join(workdir, ".venv", "bin", "python"),
		filepath.Join(workdir, "venv", "bin", "python"),
	)
	for _, c := range candidates {
		if fileExists(c) {
			return c, nil
		}
	}
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("python interpreter not found on PATH or in virtualenv")
}

func hasPythonPip(ctx context.Context, pyBin string) bool {
	_, _, err := runToolCmd(ctx, "", nil, pyBin, "-m", "pip", "--version")
	return err == nil
}

func detectPythonSitePackages(ctx context.Context, pyBin string) string {
	out, _, err := runToolCmd(ctx, "", nil, pyBin, "-c", "import sysconfig; print(sysconfig.get_paths().get('purelib', ''))")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func snapshotPythonDistribution(ctx context.Context, pyBin, pkg string) []string {
	script := `
import importlib.metadata, json, os
pkg = os.environ["COMMITKIN_SNAP_PKG"]
files = []
try:
    dist = importlib.metadata.distribution(pkg)
    for f in (dist.files or []):
        p = str(dist.locate_file(f))
        if os.path.isfile(p) or os.path.islink(p):
            files.append(os.path.abspath(p))
except Exception:
    pass
print(json.dumps(files))
`
	out, _, err := runToolCmd(ctx, "", []string{"COMMITKIN_SNAP_PKG=" + pkg}, pyBin, "-c", script)
	if err != nil {
		return nil
	}
	var files []string
	_ = json.Unmarshal([]byte(strings.TrimSpace(out)), &files)
	sort.Strings(files)
	return files
}

func detectPythonImportName(sourcePath, pkg string) string {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(pkg)), "-", "_")
	norm = strings.ReplaceAll(norm, ".", "_")
	for _, root := range []string{filepath.Join(sourcePath, "src"), sourcePath} {
		if fileExists(filepath.Join(root, norm, "__init__.py")) || fileExists(filepath.Join(root, norm+".py")) {
			return norm
		}
	}
	// Fallback: inspect src/ for a single top-level package directory.
	for _, root := range []string{filepath.Join(sourcePath, "src"), sourcePath} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		var pkgs []string
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "tests" || name == "test" || name == "docs" || name == "scripts" || name == "build" || name == "dist" {
				continue
			}
			if e.IsDir() && fileExists(filepath.Join(root, name, "__init__.py")) {
				pkgs = append(pkgs, name)
			}
		}
		if len(pkgs) == 1 {
			return pkgs[0]
		}
	}
	return norm
}

func detectPythonSourceRoot(sourcePath, importName string) string {
	srcDir := filepath.Join(sourcePath, "src")
	if fileExists(filepath.Join(srcDir, importName, "__init__.py")) || fileExists(filepath.Join(srcDir, importName+".py")) {
		return srcDir
	}
	if fileExists(filepath.Join(sourcePath, importName, "__init__.py")) || fileExists(filepath.Join(sourcePath, importName+".py")) {
		return sourcePath
	}
	if st, err := os.Stat(srcDir); err == nil && st.IsDir() {
		return srcDir
	}
	return sourcePath
}

func normalizePythonFileSlug(pkg string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(pkg) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".commitkin-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// --- 5. Ruby Override ---

func applyRubyOverride(ctx context.Context, opts overrideOptions, state *overrideState) (string, error) {
	bundleBin := binOrDefault(opts.BundleBin, "bundle")
	gemspecs, err := filepath.Glob(filepath.Join(state.SourcePath, "*.gemspec"))
	if err != nil || len(gemspecs) == 0 {
		return "", fmt.Errorf("no *.gemspec found in upstream directory %s", state.SourcePath)
	}
	gemfilePath := filepath.Join(state.Workdir, "Gemfile")
	gemfileBytes, err := os.ReadFile(gemfilePath)
	if err != nil {
		return "", fmt.Errorf("consumer Gemfile not found at %s: %w", gemfilePath, err)
	}

	bundleConfigPath := filepath.Join(state.Workdir, ".bundle", "config")
	if err := state.backupFile(bundleConfigPath); err != nil {
		return "", err
	}
	gemfileLockPath := filepath.Join(state.Workdir, "Gemfile.lock")
	hasLock := fileExists(gemfileLockPath)
	if hasLock {
		if err := state.backupFile(gemfileLockPath); err != nil {
			return "", err
		}
	}

	gitGemPattern := regexp.MustCompile(`(?m)^\s*gem\s+["']` + regexp.QuoteMeta(state.Package) + `["'][^\n]*(?:git:|github:)`)
	useLocalConfig := gitGemPattern.Match(gemfileBytes)

	var bundleEnv []string
	if useLocalConfig {
		if _, _, err := runToolCmd(ctx, state.Workdir, nil, bundleBin, "config", "set", "--local", "local."+state.Package, state.SourcePath); err != nil {
			return "", fmt.Errorf("configure bundler local override: %w", err)
		}
		if _, _, err := runToolCmd(ctx, state.Workdir, nil, bundleBin, "config", "set", "--local", "disable_local_branch_check", "true"); err != nil {
			return "", fmt.Errorf("configure bundler disable_local_branch_check: %w", err)
		}
		state.Method = "bundle config local." + state.Package
	} else {
		scopedGemfile := filepath.Join(state.Workdir, ".commitkin.Gemfile")
		scopedLock := scopedGemfile + ".lock"
		if err := state.backupFile(scopedGemfile); err != nil {
			return "", err
		}
		if err := state.backupFile(scopedLock); err != nil {
			return "", err
		}
		gemfileContent := fmt.Sprintf("eval_gemfile %q\ndependencies.reject! { |dep| dep.name == %q }\ngem %q, path: %q\n",
			"Gemfile", state.Package, state.Package, state.SourcePath)
		if err := os.WriteFile(scopedGemfile, []byte(gemfileContent), 0644); err != nil {
			return "", err
		}
		if hasLock {
			if err := copyRegularFile(gemfileLockPath, scopedLock, 0644); err != nil {
				return "", err
			}
		}
		state.Env["BUNDLE_GEMFILE"] = scopedGemfile
		state.Env["BUNDLE_DEPLOYMENT"] = "false"
		state.Env["BUNDLE_FROZEN"] = "false"
		bundleEnv = []string{
			"BUNDLE_GEMFILE=" + scopedGemfile,
			"BUNDLE_DEPLOYMENT=false",
			"BUNDLE_FROZEN=false",
		}
		if _, _, err := runToolCmd(ctx, state.Workdir, nil, bundleBin, "config", "set", "--local", "gemfile", scopedGemfile); err != nil {
			return "", fmt.Errorf("configure bundler gemfile: %w", err)
		}
		if _, _, err := runToolCmd(ctx, state.Workdir, bundleEnv, bundleBin, "install", "--local"); err != nil {
			// Fallback to bundle lock --local if bundle install --local encounters preinstalled gems.
			if _, _, err2 := runToolCmd(ctx, state.Workdir, bundleEnv, bundleBin, "lock", "--local"); err2 != nil {
				return "", fmt.Errorf("resolve scoped bundle for %s: %w", state.Package, err)
			}
		}
		state.Method = "scoped BUNDLE_GEMFILE path override"
	}

	if !opts.VerifyLoad {
		return "", nil
	}

	verifyRuby := `
require "bundler"
require "json"
name = ENV.fetch("COMMITKIN_VERIFY_GEM")
root = File.realpath(ENV.fetch("COMMITKIN_VERIFY_SRC"))
spec = Bundler.load.specs.find { |s| s.name == name } or abort("Gem #{name} not found in active bundle")
gem_path = File.realpath(spec.full_gem_path)
abort("Expected #{root}, got #{gem_path}") unless gem_path == root

candidates = []
spec.require_paths.each do |rp|
  base = File.join(gem_path, rp)
  next unless File.directory?(base)
  [name, name.tr("-", "/"), name.tr("-", "_")].uniq.each do |req|
    candidates << req if File.file?(File.join(base, "#{req}.rb"))
  end
  Dir.glob("*.rb", base: base).sort.each do |file|
    candidates << File.basename(file, ".rb")
  end
end
candidates.uniq!

loaded_match = nil
candidates.each do |req|
  begin
    require req
    loaded_match = $LOADED_FEATURES.find { |f| f.start_with?(root + File::SEPARATOR) }
    break if loaded_match
  rescue LoadError
    next
  end
end
abort("No file under #{root} appeared in $LOADED_FEATURES") unless loaded_match
puts "COMMITKIN_VERIFY_JSON:" + JSON.generate({ gem_path: gem_path, loaded_feature: loaded_match })
`
	verifyEnv := append(append([]string(nil), bundleEnv...),
		"COMMITKIN_VERIFY_GEM="+state.Package,
		"COMMITKIN_VERIFY_SRC="+state.SourcePath,
	)
	stdout, _, err := runToolCmd(ctx, state.Workdir, verifyEnv, bundleBin, "exec", "ruby", "-e", verifyRuby)
	if err != nil {
		return "", fmt.Errorf("verify Ruby override via $LOADED_FEATURES: %w", err)
	}
	payload, err := extractVerifyJSON(stdout)
	if err != nil {
		return "", fmt.Errorf("parse Ruby verification output: %w", err)
	}
	var verified struct {
		GemPath       string `json:"gem_path"`
		LoadedFeature string `json:"loaded_feature"`
	}
	if err := json.Unmarshal([]byte(payload), &verified); err != nil {
		return "", fmt.Errorf("parse Ruby verification JSON: %w", err)
	}
	if verified.LoadedFeature == "" || !isPathWithin(verified.LoadedFeature, state.SourcePath) {
		return "", fmt.Errorf("ruby loaded feature %q is not inside %q", verified.LoadedFeature, state.SourcePath)
	}
	return verified.LoadedFeature, nil
}

func extractVerifyJSON(stdout string) (string, error) {
	const marker = "COMMITKIN_VERIFY_JSON:"
	lines := strings.Split(stdout, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if idx := strings.Index(line, marker); idx >= 0 {
			return strings.TrimSpace(line[idx+len(marker):]), nil
		}
	}
	return "", fmt.Errorf("verification marker not found in output %q", strings.TrimSpace(stdout))
}
