# Commitkin Ecosystem CI

Commitkin runs existing ecosystem CI definitions unchanged through **one language-independent runner** — without requiring downstream repositories to install Commitkin, create an account, or modify their CI workflows.

Original suite manifests, TypeScript `runInRepo` modules, fixtures, callbacks, and helper scripts remain the sole source of truth. A project can point Commitkin directly at its existing pinned ecosystem CI repository (or local checkout) and opt in for a single suite while everything else keeps running on existing CI. The exact same configuration also works if definitions have already been moved into the producer repository (for example under `.commitkin/ecosystem/`).

## Architecture: One Language-Independent Runner

1. **Declarative configuration (`ecosystem.yml`) + untouched suite source:**
   - `source:` (or `--source <owner/repo|dir> [--source-sha <sha>]`) points at an untouched upstream ecosystem CI repository or local directory. When omitted, the directory containing `ecosystem.yml` is the source (working identically for definitions moved into a producer repo).
   - `producer:` holds all producer-specific build, package, override, and preview settings in normal YAML configuration — no per-repo adapters or hardcoded project lists in Commitkin.
   - Individual suites can override `producer:` (so a shared module such as `tests/rsbuild/modernjs.ts` and `tests/rspack/modernjs.ts` keeps distinct producer and suite identities and never shares candidate artifacts).
2. **One isolated worker lifecycle (`ecosystemEngine` + `ecosystemRuntimeRunner`):**
   - **Command-mode suites** (such as Ruby/Bundler targets from `puma/puma-ecosystem`) run inside the configured Docker image (`image: ruby:3.4-bookworm`, optional `apt_packages:`) via a small POSIX command wrapper, executing the upstream helper or test command and independent substitution verification.
   - **TypeScript `runInRepo` module suites** run inside the Node Docker image via a single shared compatibility layer (`compat/loader.mjs`, `compat/runtime.ts`, `compat/producer.ts`, `compat/utils.ts`, `compat/registry.ts`). Path-aware module resolution preserves re-exports (`../shared/*` -> `../../utils`), sibling delegation (`./sveltekit-dev`), `export default defineTest(...)` wrappers (`../src/test` -> `./utils`), `afterInstall`, and `e2e` phases.
3. **Cryptographic & runtime substitution verification:**
   - Every executed suite verifies that the candidate actually reached the downstream application, workspace, CLI, runtime, or bundle (SHA-256 digests of installed `node_modules` / pnpm store copies + lockfile verification for npm/TS; loaded feature path + candidate digests for Ruby/command suites).
   - Missing verification evidence or fallback to an unmodified registry package fails explicitly as `dependency_resolution_failure`.
4. **Isolated execution & content-addressed caching:**
   - Local runs execute inside hardened disposable Docker containers (`--cap-drop=ALL`, `--security-opt=no-new-privileges`, configurable memory/shm/pids/timeout limits, no Docker socket, no host credentials).
   - Producer artifacts are built once and cached content-addressed by producer identity, runtime/image, and build inputs.
5. **Differential comparison & confirmation:**
   - `--mode differential` (or `--base` / `--head` / `--local`) runs `base`, pins exact downstream/companion revisions observed on `base`, replays `candidate`, and confirms suspected regressions with matching `repeat` failure + passing `rollback` on `base`.
   - Verdicts distinguish `passed`, `skipped`, `confirmed_regression`, `build_regression`, `existing_downstream_failure`, `fixed_downstream_failure`, `flaky`, `dependency_resolution_failure`, `timeout`, `infra_failure`, and `inconclusive`.

## Adopting Commitkin Without Code Changes

### Option 1: Point at an existing pinned ecosystem CI repository (TypeScript `runInRepo`)

```yaml
version: 1
kind: ecosystem
name: volar
source:
  repo: volarjs/ecosystem-ci
  sha: f1ca5450a78419a1799e75c29e8f70985cec9dab
producer:
  repo: volarjs/volar.js
  ecosystem: npm
  default_branch: master
  packages_dir: packages
  primary_packages:
    - "@volar/language-core"
  install_command: pnpm install --frozen-lockfile
  build_commands:
    - pnpm run build
  path_option: volarPath
defaults:
  runtime: "24"
  timeout_minutes: 30
  mode: differential
suites:
  vue: {}
```

Run locally with no Commitkin account or migration:

```sh
commitkin ecosystem run vue --config volar.ecosystem.yml --base master --head HEAD --mode differential
```

### Option 2: Point at an existing Ruby/Bundler suite (`puma/puma-ecosystem`)

```yaml
version: 1
kind: ecosystem
name: puma
source:
  repo: puma/puma-ecosystem
  sha: 2c99980a5e41217c694efe54eace53553440ba61
producer:
  repo: puma/puma
  ecosystem: ruby
  default_branch: main
  build_commands:
    - ruby -C ext/puma_http11 extconf.rb
    - make -C ext/puma_http11
    - cp ext/puma_http11/puma_http11.so lib/puma/puma_http11.so
defaults:
  image: ruby:3.4-bookworm
  timeout_minutes: 15
  mode: differential
  command: ./bin/run-app "$COMMITKIN_SUITE" --puma-path "$COMMITKIN_PRODUCER_DIR"
suites:
  sinatra:
    repo: sinatra/sinatra
    apt_packages: [libxml2-dev, libxslt-dev, libyaml-dev, pkg-config]
  solid-queue: {}
```

### Option 3: Definitions already moved into a producer repository

Place `ecosystem.yml` alongside `tests/` (and optional `builds/` or `fixtures/`) inside the producer repository (for example `.commitkin/ecosystem/ecosystem.yml`) and omit `source:`. Run the exact same CLI command with `--config .commitkin/ecosystem/ecosystem.yml --local`.

## CLI Reference

```sh
# Inspect & validate
commitkin ecosystem list --config ecosystem.yml [--bulk] [--json|--human]
commitkin ecosystem validate --config ecosystem.yml
commitkin ecosystem plan [suites...] --config ecosystem.yml [--bulk]

# Build producer artifact once (reused across suites)
commitkin ecosystem build --config ecosystem.yml [--source <owner/repo|dir>] [--source-sha SHA] [--branch REF|--commit SHA|--tag TAG|--local]

# Run suites (single-candidate or differential)
commitkin ecosystem run [suites...] --config ecosystem.yml [--source <owner/repo|dir>] [--source-sha SHA] [--all|--bulk] [--mode single|differential] [--base REF --head REF|--local] [--override pkg=ref]

# Bisect & report
commitkin ecosystem bisect --good <ref> [--bad <ref>] [suites...] --config ecosystem.yml
commitkin ecosystem report [run-id] [--format human|json|markdown|summary|pr-comment] [--discord]
```

## Hosted suites

Install the Commitkin compatibility workflow on the producer's default branch. For a module-backed matrix, commit the snapshot under `.commitkin/ecosystem/`, including `ecosystem.yml`, the modules, and companion builds, and import its manifest into the hosted library. For a command-based npm suite, configure a downstream repository, branch, and test command.

Each suite dispatches a separate job to that producer workflow. The runner obtains the snapshot at the authenticated workflow revision and downloads the producer archives for the requested commits. Docker builds and tests them on the GitHub Actions runner. The hosted service accepts results only from that workflow run.
