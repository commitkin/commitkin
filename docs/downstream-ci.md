# Commitkin Downstream CI

Commitkin Downstream CI answers one question for package maintainers:

> **“Which downstream projects pass with my current package and fail because of this change?”**

Downstream repositories need **zero edits**. A maintainer adds one small `.commitkin.yml` and one small `.github/workflows/downstream-ci.yml` to the **producer** repository (or runs locally against their working tree) and gets confirmed regression detection powered by one execution engine.

## Quickstart: Opening a Downstream CI PR on a Producer Repository

From a producer repository checkout (npm, pnpm, Yarn, TypeScript monorepo, or Ruby gem including native C extensions):

```sh
# 1. Generate a minimal .commitkin.yml + safe .github/workflows/downstream-ci.yml
#    (preview first; add --write to create without ever overwriting existing files)
commitkin init --suite owner/consumer-a@main --suite owner/consumer-b@main --workflow --human
commitkin init --suite owner/consumer-a@main --suite owner/consumer-b@main --workflow --write

# 2. Inspect resolved consumers, builds, substitutions, services, commands, and assumptions
#    (strictly static: never imports or executes third-party code)
commitkin plan --base main --candidate HEAD --human

# 3. Run the comparison locally or in CI
commitkin check \
  --base main \
  --candidate HEAD \
  --concurrency 2 \
  --pull-images \
  --result-out downstream-ci-result.json \
  --summary-file summary.md \
  --allow-setup

# 4. Replay any recorded run at its exact resolved inputs
commitkin replay downstream-ci-result.json --allow-setup
```

### Add a Brand-New Consumer With Zero Production Code Changes

Adding a new downstream consumer requires **only** editing `.commitkin.yml`—no runner changes, no repository-specific adapter, and no release:

```yaml
version: 1
suites:
  existing-app:
    repo: owner/existing-app
    ref: main
    test: npm test
  new-app:
    repo: owner/new-app
    ref: main
    test: pnpm test
```

Run just the new suite with `commitkin check --suite new-app --base main --candidate WORKTREE --allow-setup`.

## Coverage and replay limits

The Downstream CI worker accepts npm and Ruby producers. For JavaScript, use an installation with `node_modules`. Yarn Plug’n’Play returns `unsupported`. Pin pnpm in `package.json` with `packageManager`. The default Node image provisions it through Corepack during preparation and retains it for offline attempts.

By default each suite substitutes the producer packages already installed by that consumer. Use `packages` on a suite to require particular packages. The worker rejects changes to JavaScript runtime, peer, bundled or optional dependency declarations when the prepared installation cannot establish the new graph. TypeScript producers must regenerate all packed JavaScript outputs.

A test comparison needs identifiable executed tests and load evidence from the test phase. Node’s spec and TAP reporters, Minitest and RSpec provide this evidence. Use a reporter that lists individual tests when running other frameworks. Summary-only output and RSpec dry runs cannot establish a pass. A build-only suite reports `build_only` separately.

Use the suite names printed by `commitkin plan` for `--suite` in checks and replays. External suites include the source name and relative file stem or inventory entry, for example `shared:tests/web/shop` or `catalog:shop`. Each supported suite module must call `runInRepo` once. A callback that depends on an unavailable source helper returns `unsupported`. The bridge executes installation callbacks during preparation and runs build and test callbacks in each attempt.

The recommendation from `commitkin discover` pins the consumer revision, application directory, package and configuration digest. Run that command to preview the selection. Add `--allow-setup` after review. A changed configuration requires another review.

Keep reports and caches private. Reports contain configured environment values, so keep secrets out of configuration. `--offline-setup` requires `--cache-dir` and locally available images. Remote sources and consumers still need access to their pinned archives. Use a cache directory outside the producer checkout. For `WORKTREE` comparisons the recorded result and summary paths are excluded from the snapshot. Other untracked, non-ignored source files still count toward its digest.

## Shipped CLI Interface

| Command | Purpose | Exit Codes |
| --- | --- | --- |
| `commitkin init [--dir DIR] [--suite target[@ref]] [--source repo@ref\|path] [--workflow] [--write]` | Infers producer ecosystem/packages and previews or writes `.commitkin.yml` (and `.github/workflows/downstream-ci.yml` with `--workflow`) without overwriting existing files. | `0` preview/written, `2` error or existing file |
| `commitkin plan [--config FILE] [--base REF] [--candidate REF\|WORKTREE] [--suite NAME...] [--source NAME...] [--human\|--json]` | Strictly static plan showing resolved producer commits/worktree digest, packages, builds, selected suites, sources, package substitutions, services, commands, assumptions, and `unresolved` markers for dynamic `runInRepo` fields. | `0` planned, `2` error or empty selection |
| `commitkin check [--base main] [--candidate HEAD\|WORKTREE] [--suite NAME...] [--concurrency N] [--config FILE] [--result-out FILE] [--summary-file FILE] [--cache-dir DIR] [--pull-images] [--offline-setup] [--allow-setup] [--human\|--json] [--verbose]` | Runs the full isolated comparison engine, prints concise human output or versioned JSON, writes optional replayable result JSON and GitHub Actions Step Summary Markdown. Also accepts an ad-hoc positional `commitkin check <owner/repo\|dir> --allow-setup`. | `0` all `pass`/`fixed`, `1` confirmed `regression` or `build_regression`, `2` empty/`base_failed`/`flaky`/`unsupported`/`skipped`/`inconclusive`/`setup_error`/`timeout` |
| `commitkin replay <result.json\|-> [--suite NAME...] [--concurrency N] [--cache-dir DIR] [--offline-setup] [--allow-setup] [--human\|--json]` | Verifies that all recorded immutable inputs (commits, working-tree digest, source file hashes, consumer snapshots, worker and service image `sha256:...` digests) are available and unchanged, then reruns through the same engine and compares verdicts. | Same as `check`; `2` if any recorded input is unavailable or mutated |

## Architecture: One Engine, Zero Repo-Specific Adapters

| Layer | Owns | Implementation |
| --- | --- | --- |
| **Shared Execution Engine** | Config validation, static inference & planning, ref pinning, Docker isolation, optional image pull + digest pinning, service lifecycle & readiness, deduplicated producer builds, immutable Artifact Manifests, ordered phase execution & timeouts, 4-attempt confirmation rules, verdict classification, signal-safe cleanup, JSON/human/Markdown reporting, and pinned replay | `runner/downstream_config.go`, `runner/downstream_sources.go`, `runner/downstream_plan.go`, `runner/downstream_build.go`, `runner/downstream_engine.go`, `runner/downstream_verdict.go`, `runner/downstream_replay.go`, `runner/assets/downstream/worker.py`, `runner/assets/downstream/run_in_repo_bridge.mjs` |
| **Package-Manager Helpers** | Small stateless prepare, coordinated family override, resolution verification, and unrelated dependency fingerprinting for **npm**, **pnpm**, **Yarn with `node_modules`**, and **Bundler** (including native C/C++ extension compilation & binary SHA-256 verification). Never schedule work or own a comparison loop. | `runner/assets/downstream/pm_js.py`, `runner/assets/downstream/verify_node_load.mjs`, `runner/assets/downstream/pm_ruby.py`, `runner/assets/downstream/verify_ruby_load.rb` |
| **Maintainer-Owned** | Producer `.commitkin.yml` (suite list or pinned external `sources:` with `include:` opt-in), optional `.github/workflows/downstream-ci.yml`, and each downstream project's existing build/test scripts. | Producer repository + [examples/downstream-ci/](../examples/downstream-ci/) |

## Four Reusable Capabilities

1. **Coordinated package overrides.** Successful producer builds are shared per compatible `(revision, image_digest, platform, runtime_abi, toolchain)` and recorded in an immutable `artifact_manifest.json`. All matched packages in a workspace or multi-gem family are applied together before the first consuming step; every installed copy (including nested workspace copies) is verified against its manifest hash. Partial overrides, stale/mixed artifacts, registry fallback, and unrelated dependency drift are rejected explicitly.
2. **Configurable commands.** Ordered `setup`, `before_build`, `build`, `before_test`, `test`, and `after_test` phases preserve arguments (shell string or argv list), working directories, environment variables, timeouts, exit codes, and output. Build-only checks (`build:` without `test:`) are tracked distinctly (`check_kind: "build_only"`) and compilation failures (`build_regression`) are never reported as executed test failures.
3. **Native compilation.** Pinned images and standard build commands compile native extensions (such as Ruby C extensions via `extconf.rb` / `gem install --local`) against the target runtime ABI and compiler toolchain. Loaded `.so`/`.bundle` binaries are verified at runtime by realpath and SHA-256 against the compiled build output.
4. **Reproducible environments.** Pinned worker images (`sha256:...`), cached Debian Bookworm `apt_packages` layers, browser settings (`shm_size`, `pids_limit`), and disposable per-attempt `postgres` and `redis`/`valkey` services on `--internal` Docker networks with readiness polling and guaranteed cleanup on success, failure, timeout, or `SIGINT`/`SIGTERM`.

## Trustworthy Comparison & Isolation

- **Confirmation rules:** Passing `base` → `candidate`. On candidate failure, Commitkin runs a clean `repeat` (fresh container + fresh services) and a `rollback` control (`base` in a fresh container + fresh services). A consumer `regression` is confirmed **only** with two matching candidate failures between passing controls, distinct base vs. candidate artifact & installed hashes, verified load/binary provenance, matching unrelated dependency fingerprints, and comparable test selection. A producer `build_regression` requires the same build command failure twice between successful base builds with matching manifests. Setup, packaging and timeout errors cannot confirm a regression. A failing baseline followed by passing candidate runs `repeat_candidate` + `repeat_base` to confirm `fixed` vs. `flaky`.
- **No silent green results:** Missing load/binary proof, empty selections, skipped-only runs, changed test sets, partial overrides, unrelated dependency drift, unavailable services, and timeouts never produce `pass` or exit `0`.
- **Isolation & local limitations:**
  - Host planning (`commitkin plan`) never imports or executes third-party JS/TS/Ruby code.
  - All executable stages run inside disposable containers with `--pull=never` (after digest resolution), `--cap-drop=ALL`, `--security-opt=no-new-privileges`, `--read-only` rootfs with bounded writable `--tmpfs`, `--user=65534:65534`, `--cpus=2`, `--memory`, `--pids-limit`, proxy env scrubbing, zero host credentials, zero Docker socket mounts, and zero writable host checkout mounts.
  - Dependency preparation (`producer_prepare`, `consumer_prepare`) is isolated from attempt execution (`--network=none` by default, or `--internal` service-only network when services are configured; `network.test: explicit_online` must be declared explicitly).
  - **Local execution limit:** Local runs share the developer's Docker daemon kernel. For untrusted external PRs in CI, run Downstream CI on ephemeral GitHub-hosted runners (or isolated microVM workers) and keep fork PR triggers manual/opt-in rather than automatic.

## Reproducing All Verification Results

```sh
# Build the CLI
mise exec -- go -C runner build -o ../tmp/commitkin .

# Run the entire Commitkin Go runner test suite (existing + all Downstream CI unit & Docker integration tests)
mise exec -- go -C runner test ./...

# Run focused Downstream CI tests verbosely (JS lifecycle, Ruby compiled C extension,
# two coordinated packages, PostgreSQL service, headless Chromium browser,
# negative/reliability cases, YAML inventory, and isolated runInRepo bridge)
mise exec -- go -C runner test -v -timeout 10m -run 'TestDownstream' .
```

See [examples/downstream-ci/](../examples/downstream-ci/) for ready-to-copy producer configurations and [github-actions-downstream-ci.yml](../examples/downstream-ci/github-actions-downstream-ci.yml), and see [downstream-ci-validation.md](downstream-ci-validation.md) for the complete 32-repository pinned validation report.
