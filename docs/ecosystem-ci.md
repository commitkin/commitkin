# Commitkin Ecosystem CI

Commitkin Ecosystem CI runs a producer-owned matrix of downstream repositories against unreleased changes, pull requests, branches, tags, commits, or npm releases — without requiring downstream repositories to install Commitkin, create an account, or modify their CI workflows.

## Architecture

1. **Declarative ecosystem configuration (`commitkin.ecosystem.yml`)**:
   - Declares `producer` (repository, published package directories, build commands, prebuilt artifact providers such as `pkg.svelte.dev` or `pkg.pr.new`, and package-manager hints such as Yarn `npmPreapprovedPackages`).
   - Declares `companions` (related ecosystem repositories built in topological dependency order with cycle detection and content-addressed artifact reuse).
   - Declares `defaults` and per-suite overrides (`suites.<name>`): repository, branch/revision, runtime version, package manager, lifecycle phases (`before_install`, `before_build`, `build`, `before_test`, `test`), dependency override policies (`true`, `false`, or explicit version/path), browser requirements, timeouts, resource limits, and isolated checkout directories.
   - Declares optional `schedule` and `notifications` (Discord webhooks and PR comment comparison targets).
2. **First-class JavaScript package manager & workspace driver**:
   - Supports **npm**, **pnpm** (v8–v11+, including pnpm 11 multi-document `pnpm-lock.yaml` and `pnpm-workspace.yaml` overrides + `minimumReleaseAge` handling), **Yarn** (Classic & Berry `resolutions`, `YARN_ENABLE_IMMUTABLE_INSTALLS=false`, `.yarnrc.yml#npmPreapprovedPackages`), and **Corepack**.
   - Automatically resolves monorepo workspaces, expands sibling `workspace:*` dependencies across linked companion packages, and rewrites them to `file:` paths inside per-run staged copies without mutating cached artifacts.
3. **Cryptographic dependency substitution verification**:
   - Every suite verifies both before and after tests that lockfiles and installed `node_modules` / pnpm virtual store / Yarn PnP copies match the candidate artifact's SHA-256 file digests and were not tampered with during test execution.
   - Missing verification evidence or fallback to an unmodified registry tarball fails explicitly as `dependency_resolution_failure`.
4. **Isolated execution & caching**:
   - Local runs default to hardened **Docker** containers (`ubuntu:24.04`, Node 24/26, Corepack, Playwright OS dependencies, `--cap-drop=ALL`, `--security-opt=no-new-privileges`, configurable `--memory`, `--shm-size`, `--pids-limit`, no Docker socket, no host secrets).
   - Ephemeral CI runners (such as GitHub Actions `ubuntu-24.04`) can also use `--runtime host` for zero nested-container overhead while keeping secrets isolated from untrusted test steps.
   - Content-addressed caches reuse upstream builds, companion builds, package manager stores, and Playwright browsers across suites.
5. **Differential comparison & classification**:
   - `--mode differential` (or `--base`/`--head`/`--local`) tests the exact same pinned downstream revision against both base and candidate artifacts, classifying: `passed`, `confirmed_regression`, `build_regression`, `existing_downstream_failure`, `fixed_downstream_failure`, `flaky`, `dependency_resolution_failure`, `timeout`, `infra_failure`, and `inconclusive`.
   - `--mode single` provides fast single-candidate execution equivalent to scheduled `ecosystem-ci` runs (with optional `--verify` frozen baseline verification).

## CLI Quick Reference

```sh
commitkin ecosystem init [--write]
commitkin ecosystem import <owner/repo | dir> [--out PATH] [--write]
commitkin ecosystem validate [--config PATH]
commitkin ecosystem list [--config PATH]
commitkin ecosystem plan [suites...] [--config PATH]
commitkin ecosystem build [--branch main | --commit SHA | --local]
commitkin ecosystem run [suites...] [--all] [--branch main | --commit SHA | --tag TAG | --release VER]
commitkin ecosystem run --base main --head HEAD --mode differential
commitkin ecosystem run --local --all
commitkin ecosystem run --failed
commitkin ecosystem run --resume <run-id>
commitkin ecosystem bisect --good <ref> [--bad <ref>] [suites...]
commitkin ecosystem report [run-id] [--format human|json|markdown|summary|pr-comment] [--discord]
```

## Adding a New Downstream Suite or Ecosystem

- Adding a 20th downstream suite to an existing ecosystem requires only adding an entry under `suites:` in `commitkin.ecosystem.yml` and running `commitkin ecosystem validate`.
- Adding a new ecosystem (Vite, Vue, Nuxt, Vitest, Ruby, Python, Go, Rust, PHP) requires only creating a `commitkin.ecosystem.yml` — no core runner code changes are required.
