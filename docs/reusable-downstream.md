# Run downstream tests without a Commitkin account

An app can offer its existing tests to several dependencies in one `.commitkin.yml`. A producer can then run those tests in Docker against two builds of its library. The app needs no CI changes, GitHub App, runner or AI service. The CLI does not publish results.

## Try the examples

Use Git, Python 3, Linux containers in Docker and the Go toolchain in [runner/go.mod](../runner/go.mod). Build from this checkout. Read the [native examples](../script/compatibility/reusable_native.py), [lockfiles](../script/compatibility/downstream) and [Python example](../script/compatibility/reusable_python.py) before running them. Preparation downloads registry dependencies. Pull only the images you intend to use.

```sh
mkdir -p tmp
mise exec -- go -C runner build -o ../tmp/commitkin .
docker pull node:24-bookworm
python3 script/compatibility/reusable_native.py tmp/commitkin --ecosystem npm
```

For Go, Rust or Ruby, pull the image below and replace `npm` with `go`, `rust` or `ruby`. For [the two-dependency Python example](reusable-python.md), pull `python:3.13-bookworm` and run `python3 script/compatibility/reusable_python.py tmp/commitkin --edge-cases`.

Each demo creates temporary Git checkouts and prints JSON for each command. A successful script exits 0 after checking the expected outcomes, including a deliberate break. The fictional invoice app keeps the same test during the comparison. The four native examples use small synthetic implementations under real registry names to exercise substitution. They are only local fixtures. The npm producer recompiles a TypeScript file, replacing deliberately stale JavaScript, and the consumer runs a TypeScript test.

## Offer tests from a consumer

From a committed app's Git root, preview a proposal for the upstream dependencies this app wants to test. Review it before creating the file. Existing files are never overwritten. Commitkin detects the ecosystem from root manifests (`package.json`, `pyproject.toml`/`requirements.txt`, `go.mod`, `Cargo.toml`, `Gemfile`), including target-specific Cargo dependencies. If the requested packages point to different ecosystems, the selection is ambiguous or the manifests are elsewhere, choose one ecosystem with `--ecosystem`.

```sh
commitkin init @example/measures example-rates --human
commitkin init @example/measures example-rates --write
```

(The explicit `--ecosystem TYPE --package NAME` form also works.)

For example, offer one TypeScript file to the measures package and the full suite to the rates package.

```yaml
version: 1
ecosystem: npm
runtime: "24"
workdir: .
setup:
  - npm ci
dependencies:
  "@example/measures": node --test test/quantity.test.ts
  example-rates: npm test
```

Use one ecosystem, one shared setup and one test command per package. Pass `--ecosystem` with `npm`, `python`, `go`, `rust` or `ruby`. Quote numeric runtime strings and scoped package keys. The optional `workdir` is relative to the consumer root and applies to installation and tests. The optional `services` list supports `postgres:14`–`postgres:18` (adding a fresh database with `DATABASE_URL`, `PGHOST`, `PGPORT`, `PGUSER`, and `PGPASSWORD`) and `redis:7` / `valkey:8` (adding `REDIS_URL=redis://redis:6379/0`) for each test attempt. Review and pull service images separately; setup runs without services. The optional `apt_packages` list installs validated Debian Bookworm system packages (such as `libpq-dev`, `libvips`, or `postgresql-client` for `db/structure.sql`) into a locally layered image built from the reviewed base image with an empty build context; setup and tests still run as non-root on a read-only root filesystem.

| Ecosystem | Default image | Setup | Full suite or scoped command |
| --- | --- | --- | --- |
| npm | `node:24-bookworm` | `npm ci` | `npm test` or `node --test test/quantity.test.ts` |
| Python | `python:3.12-bookworm` | `pip install -e ".[test]"` | `pytest` or `python -m pytest tests/test_invoice.py` |
| Go | `golang:1.27.5-bookworm` | `go mod download` | `go test ./...` or `go test -run TestInvoice ./billing` |
| Rust | `rust:1.100.1-bookworm` | `cargo fetch --locked` | `cargo test` or `cargo test --test invoice` |
| Ruby | `ruby:4.0.10-bookworm` | `bundle install` | `bin/rails db:test:prepare test`, `bundle exec rspec`, `bin/rspec`, or `bundle exec ruby -Ilib:test test/**/*_test.rb` |

Use literal commands. The file accepts up to 128 dependencies, one setup command (up to 32 for pip) and 512 bytes per command. Unknown fields, expressions, chained commands and unsupported options are errors. For Rails apps, `bin/rails [db:test:prepare] test [selectors...]` (or `bundle exec rails ...`) runs `db:test:prepare` when requested and executes non-system Minitest files under `test/` (excluding `test/system/`). For RSpec, Commitkin runs the selected `bundle exec rspec` or `bin/rspec` entry point. Selectors can be files, directories or globs such as `spec/models/*_spec.rb`. Rails apps with a database run `db:test:prepare` first. A dry run produces an inconclusive result because it executes no examples.

The maintained file takes priority, even if invalid or missing the selected dependency. Without it, `--recipes FILE` can supply a [verified setup recipe](../DOCS.md#shared-setup-registry) for that repository, package and exact revision. A stale match is a gap. If a recipe matches any requested package, review that package separately. Otherwise `init` prefers existing GitHub Actions workflows (including `services`, `apt_packages`, and runtime version settings), then fills in runtime versions and test commands from project manifests and directory structure (`.nvmrc`, `.python-version`, `go.mod`, `rust-toolchain.toml`, `.ruby-version`, `Gemfile.lock`, `config/database.yml`, `db/structure.sql`, `test/`, `spec/`). Unsupported requirements—such as unsupported CI services, browser-system-test-only Ruby suites, non-`node --test` npm runners, or workspace/vendored manifests—are reported directly instead of generating broken defaults. Review the directory, runtime, matrix, dependency versions and test selection. Suggestions alone never authorize a run.

## Discover and verify

From inside a library repository, run `commitkin discover` to find downstream consumers automatically without requiring them to adopt Commitkin or maintain a `.commitkin.yml`. Commitkin infers the ecosystem and package name from the current repository (or accepts explicit `--ecosystem` and `--package` from any directory).

```sh
commitkin discover
commitkin discover --registry
commitkin discover --github
commitkin discover --local ~/projects
commitkin discover --github --local ~/projects
commitkin discover --ecosystem ruby --package example-gem
```

With no source flags, Commitkin queries the package registry (RubyGems for Ruby, crates.io for Rust, and ecosyste.ms for npm, Python, and Go) and GitHub. GitHub code search uses `GITHUB_TOKEN`, `GH_TOKEN` or the signed-in GitHub CLI. The GitHub topic search for `topic:commitkin` can also run anonymously. Using only `--local DIR` keeps discovery offline. Commitkin respects Git ignore rules and snapshot exclusions, and inspects one checkout per Git worktree group.

`--limit N` returns up to N ranked consumers (default 25). Each source inspects up to N candidates unless you set `--inspect-limit M`. Both limits accept 1–100. The inspection budget applies separately to registry packages, GitHub code results grouped by repository, GitHub topic repositories and local projects. A single repository can contain several applications. The summary counts all inspected matches before the output limit. Inspect each source’s `inspected` and `incomplete` fields for coverage. GitHub inspection prioritizes configuration and dependency files within a budget of 24 metadata reads per repository.

Unavailable sources, failed reads and truncated metadata appear in source summaries. Interrupted discovery returns `incomplete` and exits with code 2, retaining results collected so far.

Commitkin groups results by repository and application directory. If a registry package cannot be matched to a unique application in a monorepo, it appears as insufficient without a proposed test command. It lists contributing sources and keeps the dependency, setup and revision from one snapshot. Local results describe the working tree at the reported HEAD. Discovery reports `dirty: true` for observed changes such as untracked files and deletions. Otherwise it reports `dirty_unknown: true` to avoid invoking Git checkout filters. A local checkout needs a commit before Commitkin can recommend a check.

- **Configured** — valid maintained `.commitkin.yml` covering the package.
- **Setup inferred** — verified dependency, test evidence and a proposed configuration for the same application, awaiting review. Inference checks for required inputs including `package-lock.json`, `go.sum`, `Cargo.lock` and `Gemfile.lock` in the relevant ecosystem.
- **Unsupported** — verified dependency, but an explicit unsupported requirement was detected (such as unsupported services or missing `Gemfile.lock`).
- **Insufficient** — missing/inaccessible source repository, archived project, default-branch mismatch, invalid `.commitkin.yml`, or no detected tests.

Discovery never executes tests or authorizes setup.

Review the selected revision, setup, tests, dependency code and images before running anything. Set `CONSUMER_SHA` and `CONFIG_SHA256` from the reviewed target's `revision` and `config_sha256`. Use the exact release that the consumer should install.

```sh
commitkin verify example/invoices --package @example/measures --release 1.2.3 \
  --consumer-sha "$CONSUMER_SHA" --expect-config "$CONFIG_SHA256" --allow-setup
```

(`--ecosystem` is inferred from `.commitkin.yml` on `verify`, or can be passed explicitly to verify it matches.)

Pass a local directory (or omit the target to default to `.`) instead of `example/invoices --consumer-sha "$CONSUMER_SHA"` for a local checkout. When `owner/repo` is also an existing directory, `--consumer-sha` selects the public repository. Use `./owner/repo` without a SHA to select the directory explicitly. Local inputs include tracked and unignored working changes. Use `--config FILE` to try a reviewed local overlay on either source. Report it as a local proposal. A changed config digest stops selection. The optional `--release` checks what setup actually installed. It never adds a missing dependency.

## Check a producer change

Run from the producer Git root. The ecosystem is inferred from the consumer's `.commitkin.yml` (falling back to the producer checkout if needed), and the package is inferred from both revisions. An explicit `--ecosystem` or `--package` must match. The default compares HEAD with the working tree. Use `--base "$BASE_SHA"` to compare an earlier commit with the working tree. Add `--head "$HEAD_SHA"` to compare two exact commits available locally.

In an interactive terminal, pass a public GitHub `owner/repo` or a local consumer checkout path directly:

```sh
commitkin check example/invoices
commitkin check ../invoices
```

When several applications declare the dependency, `check` selects the only supported application or uses `--expect-config` to select the reviewed configuration. If several are supported, choose a `config_sha256` from `discover --json`. The suggested check command includes that digest and pins the revision for public repositories.

Public checks use anonymous GitHub requests throughout. Commitkin resolves the default branch commit unless you supply `--consumer-sha` and fetches `.commitkin.yml` for review. If the repository has no `.commitkin.yml`, Commitkin infers a proposed configuration from its CI workflows and manifests at that exact revision, marks it as inferred in the review prompt, and downloads the full source archive only after approval (re-verifying the config digest on the downloaded archive). A maintained `.commitkin.yml` always remains authoritative and is never silently bypassed when invalid or missing the package. You can also supply a reusable local override with `--config FILE` without modifying the downstream repository. For a local checkout, the prompt shows the directory, HEAD and a digest of the snapshot, including eligible uncommitted changes and new files that Git doesn't ignore.

Downstream snapshots omit agent settings, caches and common credential paths such as `.agents/`, `node_modules/`, `auth.json` and `*.pem`. If a producer change touches an excluded path, `check` names the path and exits with code 2 before setup. This applies to working trees and pinned commits.

Commitkin checks the local Docker images and shows the config SHA-256, image ID, setup mode and test command before asking for approval. With `--offline-setup`, dependency preparation requires a cache hit. Public source downloads still contact GitHub. Interactive terminals print a human-readable summary by default. Pass `--json` for versioned JSON or pipe stdout.

For non-interactive shells, CI, and agents, pin the reviewed public revision and config digest explicitly with `--allow-setup`. If you omit approval, Commitkin suggests a pinned command that preserves your execution options.

```sh
commitkin check example/invoices --consumer-sha "$CONSUMER_SHA" \
  --expect-config "$CONFIG_SHA256" --release 1.2.3 --allow-setup
```

Connected `check --connected` (or bare `check` when signed in), `go-discover --module`, and `migrate` remain available as dedicated commands.

### What the adapters verify

- **npm** requires a standalone package, a v2 or v3 npm lockfile and checksummed npm registry dependencies. Setup includes dev dependencies and disables install scripts. The selected package must be unique and top-level with no nested dependencies or changed dependency declarations. The producer uses `npm pack` after an optional explicit offline build. Include the producer lockfile for build tools. TypeScript producers must rebuild fresh JavaScript outputs. The test script must be a literal `node --test` command, optionally with file selectors. Use a Node version supporting synchronous module hooks and, for TypeScript tests, built-in type stripping. The adapter matches package loads to the entry file of a completed test, including tests registered by imported helpers. Test identities include the enclosing suites and source locations. Hook failures and cancelled tests leave the result inconclusive.
- **Python** supports 3.11–3.14, pip and pytest. The producer needs `[project].name` in `pyproject.toml`. Each revision builds a wheel offline with its own prepared build requirements. Installed files and observed imports must agree. See [Python details and SCM version overrides](reusable-python.md).
- **Go** requires one unvendored module, `go.sum`, and no existing replacements. Use the module path including any major version suffix and a release such as `v2.0.0`. A disposable modfile replaces the module with the selected source. The selected version remains the consumer's version label. The source digest identifies the replacement. Uncached tests must execute statements in that module according to Go coverage. Nested target modules and changes to the rest of the module graph are unsupported.
- **Rust** requires a standalone package with a locked, checksummed crates.io library. The adapter packages the producer, patches a disposable consumer and runs frozen Cargo tests. It checks resolution and compiler inputs. A test binary must produce named libtest results and contain a linked symbol whose debug location points into the selected crate. Inlining, missing line information, custom harnesses and doctest-only suites can leave insufficient evidence.
- **Ruby** requires a frozen bundle, a RubyGems release, Minitest or RSpec, and a pure Ruby producer with a single root gemspec named after the gem. The adapter builds and extracts a gem, resolves a temporary Gemfile offline, preserves the consumer’s groups and `require` options, checks Bundler’s selected path and fingerprints the other gems. Tests must load files under the selected gem.

Load, execution and linkage evidence cannot establish that a particular changed line ran. A compile error alone cannot confirm a regression.

### Isolation and replay

Use reviewed repositories and dependencies without secrets. Networked setup can execute project or dependency code. The CLI uses local Linux images by ID, never pulls images, and accepts a reviewed `--image sha256:…` matching the selected runtime. Use full Bookworm images with Python 3.11 or later for the native adapters. Each stage uses disposable copies, a non-root user, a read-only root filesystem, two CPUs, 4 GiB of memory, a 3 GiB temporary filesystem and a 15-minute deadline. The host checkout, credentials and Docker socket are never mounted. Producer builds and comparison attempts have no external network.

Use `--cache-dir DIR` outside both checkouts with mode 0700. Only prepared dependencies are cached. Inputs include the image, platform, adapter code and preparation inputs. Run a complete check before adding `--offline-setup` so build dependencies are available too. A miss or corrupt entry stops offline replay. Public source downloads still require GitHub access. Use local checkouts for a fully offline run.

### Read the result

Non-TTY stdout (pipes, scripts and agents) prints versioned JSON on every exit; pass `--json` to force JSON on a terminal. Interactive terminals default to a readable summary (`--human` forces it on non-TTY stdout). Inspect target and producer digests, the execution stage, image, runtime, selected versions, artifact and dependency hashes, test identities by digest, counts, skips and observed files or binaries. Keep `--verbose` logs private.

| Exit | Meaning |
| --- | --- |
| 0 | Preview, write, automatic discovery with a `discovered` or `partial` verdict, successful targeted discovery or passing measured tests. Only verify and check run tests. |
| 1 | Regression. Both the artifact and installed files differed between builds. The same consumer, test selection and other dependencies produced a green base, two matching candidate failures and a green rollback. |
| 2 | Inspect the verdict, gaps, stage and error. Examples include stale inputs, setup failure, timeout, failed verification or base, all skipped, no observed load, empty tests or an inconclusive comparison. |
