# Downstream compatibility checks

Commitkin compares a package built from the current target branch with one built from the proposed merge. It runs the same downstream tests once per side at the same app revision. A passing baseline and a recognized candidate failure with verified artifacts and unchanged unrelated dependencies indicate a regression. Checks support npm packages, Python distributions, PHP Composer packages, Go modules, Rust crates and Ruby gems.

- [Connect a library](#connect-a-library) or [enroll an independently owned app](#connect-independently-owned-repositories).
- [Discover downstream tests](#discover-downstream-tests-before-editing), [test edits locally](#check-a-working-tree-locally) or [read the GitHub check](#read-a-pr-check).
- [Investigate a failure](#investigate-a-failed-check), [install the agent skills](#give-your-agent-the-skill) or [inspect the evidence yourself](#read-the-evidence).
- [Verify a patch](#reproduce-and-verify-a-patch), [interpret the result](#interpret-local-results) or [review a custom Docker build](#replay-a-reviewed-docker-build), including [reusing a retained image](#reusing-an-immutable-image).

## Connect a library

1. Sign in with GitHub and install the Commitkin GitHub App on the organization’s producer and consumer repositories. An active organization admin chooses **Packages → Register a package** and selects the repository and ecosystem. For npm, select the standalone package’s `package.json`. Commitkin reads its name, including any scope. For Python, select a standalone `pyproject.toml` with a distribution name in `[project].name`. For PHP, select the library’s `composer.json`. Its `name` supplies the published vendor and package name. For Go, select the module’s `go.mod`. Its `module` directive supplies the identity, including a major-version suffix such as `/v3`. For Rust, select the standalone crate’s `Cargo.toml`. Commitkin reads `[package].name`. For RubyGems, enter the published name and gemspec path.
2. Open the package page. A setup checklist shows what is left to do. Commitkin reads default-branch lockfiles in installed repositories and lists the resolved version, lockfile path, and direct or transitive relationship. npm apps use a committed v2 or v3 `package-lock.json` and sibling `package.json`. Python apps use a committed `uv.lock` with a sibling `pyproject.toml`, or a fully pinned and hashed `requirements.txt`. PHP consumers commit a `composer.lock` beside their `composer.json`. Both production and development requirements count as direct dependencies. Go apps use a `go.mod` requirement and a committed sibling `go.sum`. Discovery records the required version and the `// indirect` annotation. Verification reports the version Go actually selects. Rust consumers commit a `Cargo.lock` beside their `Cargo.toml`; discovery checks renamed, development, build and target-specific dependencies. Ruby apps use a committed `Gemfile.lock` and sibling `Gemfile`. Nested standalone apps are supported. An installation or default-branch push updates the inventory.
3. Open a consumer and download its workflow. The workflow downloads the Go executable from Commitkin, checks its pinned SHA-256 digest, and runs `commitkin ci`.
4. Follow the setup instructions below for the consumer’s ecosystem. Each setting uses the ecosystem’s prefix, such as `COMMITKIN_NPM_IMAGE` or `COMMITKIN_PYTHON_SETUP`. For private images, add a registry login step before the runner. Keep credentials out of image layers and test containers.
5. Review and commit the configured workflow at `.github/workflows/commitkin-compatibility.yml` on the consumer’s default branch.
6. Enter the app’s existing test command and choose **Verify command**. Commitkin enables the consumer after the app’s package manager selects the current packaged build and a nonempty suite passes. The page updates when the workflow reports. Setup failures show the cause and link to the consumer workflow. Verify again after editing the command. **Stop testing this app** removes it from future checks.

The workflow defines the build environment. Build setup runs inside the isolated producer build. Each test attempt gets its own database and internal Docker network when PostgreSQL is configured. Otherwise, tests run with networking disabled. Provide local equivalents for external services in the test image.

Unresolvable versions, missing native tools, unavailable package caches, missing workflows and timeouts produce incomplete evidence. The runner reports which step failed, and the consumer’s team sees the cause next to the workflow logs. A job has 90 minutes. Commitkin marks the runner as lost after five minutes without a heartbeat.

### Configure an npm consumer

Set `COMMITKIN_NPM_IMAGE` to the Node.js image for this app (the downloaded workflow sets `node:26-bookworm`). For private registry dependencies, provide a credential-free image with the locked tarballs already in npm’s cache and set `COMMITKIN_NPM_PREPARED` to `true`. Each test attempt installs offline from the cache. The optional `COMMITKIN_NPM_POSTGRES`, `COMMITKIN_NPM_SETUP` and `COMMITKIN_NPM_BUILD_SETUP` settings apply only to npm checks.

Commitkin runs `npm pack` offline on each producer revision, including its packing lifecycle. For TypeScript packages, include the compiler or a populated producer cache in the image. Set `COMMITKIN_NPM_BUILD_SETUP` to `npm ci --offline` when packing needs the producer’s locked dev dependencies. Each app attempt installs the exact resulting tarball at the dependency’s locked location.

Select **Node.js built-in test runner**, **Jest**, or **Vitest** and enter the app command, such as `node --test test.js`, `npm test` or `npm run test:unit`. Jest and Vitest scripts must forward npm’s extra arguments to the test runner so it can write a JSON report. Select **Verify command**. A single ordinary registry copy of the target is required, including when it is transitive. npm workspaces, aliases and multiple installed copies cannot be verified. A test file that fails to load, for example because the target no longer exports a name it uses, counts as a failure of that file.

### Configure a Python consumer

The downloaded workflow's `COMMITKIN_PYTHON_IMAGE` includes Python 3.14, pip and uv. Commitkin prefers `uv.lock` when the app commits both supported files. An externally enrolled app always uses the path its owner approved. For pip, Commitkin shows **direct** for dependencies named in a sibling project manifest and **locked** when the file alone cannot establish the relationship.

For uv, Commitkin exports the app's locked default dependency groups and checks that the lock is current. Include test dependencies in those groups. For pip, commit exact registry pins with SHA-256 hashes for the wheels for your platform. Shared uv workspaces, editable targets and source-only dependencies require a different setup. Commitkin fetches the trusted consumer’s wheels once, builds each producer revision offline, and installs the resulting wheel into a fresh environment for every attempt.

Set `COMMITKIN_PYTHON_IMAGE` to a reviewed image with any extra compiler or backend wheels your package needs. The default preparation downloads setuptools, wheel, hatchling, flit-core and uv-build. Additional backend wheels belong in `/opt/commitkin/wheels`. For private dependencies, prepopulate the entire wheelhouse without credentials and set `COMMITKIN_PYTHON_PREPARED` to `true`. Optional `COMMITKIN_PYTHON_POSTGRES`, `COMMITKIN_PYTHON_SETUP` and `COMMITKIN_PYTHON_BUILD_SETUP` apply only to Python.

Choose **pytest** or **unittest** and verify the app's command, for example `pytest tests`, `python -m pytest tests/test_checkout.py` or `python -m unittest discover -s tests`. A test module that fails to import, for example because the target no longer defines a name it uses, counts as a failure of that module.

### Configure a PHP consumer

Commit the app’s `composer.json` and `composer.lock`, including PHPUnit in the locked dependencies. Choose the exact lockfile for a nested or independently enrolled app. Verification supports a single Composer library installed from a versioned distribution ZIP. Path installations, custom installers and targets satisfied through `replace` or `provide` need a different setup.

Verify the app’s existing PHPUnit command, such as `vendor/bin/phpunit tests/CheckoutTest.php` or `php vendor/bin/phpunit --testsuite unit --filter calculatesTotal`. The selected tests must be present in the repository source archive and load PHP code from the installed target. Commitkin reads named test results from a fresh JUnit report. A skipped-only run, an unresolved install or a changed dependency graph gives an incomplete result.

The downloaded workflow's `COMMITKIN_PHP_IMAGE` pins Composer 2.11.3 with PHP 8.5.13. The online preparation downloads the trusted app’s locked distributions, including development dependencies. Each producer revision is packaged offline with `composer archive`. In a disposable consumer checkout, Composer resolves that ZIP against the locked dependencies with scripts and plugins disabled. Packages with an explicit version use it. For tag-versioned packages the runner uses the consumer’s locked version. The runner checks the installed files against the ZIP before launching PHPUnit.

Set `COMMITKIN_PHP_PREPARED` for an image with the app’s locked distributions in `/opt/commitkin/composer-cache`. Custom images need PHP CLI with DOM and ZIP, Composer 2 and tar, plus the PHP extensions the app requires. Use `COMMITKIN_PHP_BUILD_SETUP` and `COMMITKIN_PHP_SETUP` for offline producer and consumer setup, and `COMMITKIN_PHP_POSTGRES` for an optional test database.

### Configure a Go consumer

Choose the app’s `go.mod` and enter its existing command, for example `go test ./...` or `go test -tags=integration -run '^TestCheckout$' ./payments`. Commitkin supports package selection and the `-run`, `-tags`, `-short`, `-race`, `-v` and `-timeout` flags. It requests JSON test events and forces a fresh run. A passing result requires an executed test or example in a selected downstream package that imports the target, directly or transitively.

The downloaded workflow sets `COMMITKIN_GO_IMAGE` to `golang:1.27.5-bookworm`. Preparation downloads the trusted consumer’s dependencies and verifies its committed checksums. Both producer revisions are packaged offline using the Go module ZIP rules. Each attempt extracts its ZIP into a fresh directory, adds a temporary local replacement, and verifies the selected copy against the ZIP. Commitkin compares the other selected modules and their checksums across attempts. A repeated downstream compiler error can establish a regression when the baseline passed. Missing dependencies, unconfirmed build errors and changes to other dependencies give an incomplete result.

Use a standalone module outside `go.work` membership, with module resolution enabled and a published target dependency. An active vendor directory or an existing replacement for the target prevents verification. For private dependencies, populate `/opt/commitkin/go-mod` in a credential-free image with the consumer dependencies. Cache the helper’s pinned `golang.org/x/mod` dependency separately under `/opt/commitkin/go-helper-mod`, then set `COMMITKIN_GO_PREPARED` to `true`. Use Go 1.26 or later, which the runner helper’s `golang.org/x/mod` dependency requires. Toolchain downloads are disabled. The optional `COMMITKIN_GO_SETUP`, `COMMITKIN_GO_BUILD_SETUP` and `COMMITKIN_GO_POSTGRES` settings apply only to Go runs.

### Configure a Rust consumer

Select a root or nested standalone Cargo package with a committed lockfile and one checksummed crates.io copy of the target. Shared workspaces, existing overrides of the target, multiple locked copies, and Git or path targets appear with a setup explanation. External enrollment uses the exact lockfile the app owner approved.

Verify the app’s existing command, for example `cargo test`, `cargo test --lib --features payments`, or `cargo test --test checkout calculates_total -- --exact`. Standard unit and integration tests supply named pass and failure evidence. An ignored-only selection, an inactive target dependency, or a custom harness that cannot be verified gives an incomplete result.

The downloaded workflow sets `COMMITKIN_RUST_IMAGE: rust:1.100.1-bookworm`. Custom images need Rust, Cargo, tar and Python 3.11 or later. Commitkin fetches the trusted app’s dependencies with `cargo fetch --locked`, builds a distributable crate for each revision offline, and applies a temporary crates.io patch to a disposable copy of the downstream checkout. Cargo must select the extracted artifact at its declared version. Comparison checks the other resolved packages, sources, checksums, features and dependency relationships. After selection, testing uses Cargo’s frozen mode. The app’s committed lockfile stays intact.

Use `COMMITKIN_RUST_PREPARED` for an image with the locked dependencies in `/opt/commitkin/cargo`. `COMMITKIN_RUST_BUILD_SETUP` and `COMMITKIN_RUST_SETUP` run offline in the producer and consumer respectively. Set `COMMITKIN_RUST_POSTGRES` when the app needs its own database.

### Configure a Ruby consumer

Set `COMMITKIN_RUBYGEMS_IMAGE` to the app’s Linux image with Ruby and Bundler. By default, Commitkin installs dependencies from the trusted consumer snapshot once, before the producer code is available. For private dependencies, provide an image with the locked bundle installed and set `COMMITKIN_RUBYGEMS_PREPARED` to `true`.

Use `COMMITKIN_RUBYGEMS_BUILD_SETUP` to generate any files the gemspec needs before building the gem. For Rails tests that use PostgreSQL, set `COMMITKIN_RUBYGEMS_POSTGRES` to the PostgreSQL image and `COMMITKIN_RUBYGEMS_SETUP` to the app’s test database preparation command, such as `bundle exec rails db:prepare`.

Verify the app’s existing command, such as `bundle exec rspec spec/billing`, `bin/rails test test/models`, `bundle exec rails test` or `bundle exec rake test`.

Commitkin overrides the target gem in both test bundles while preserving the app’s declared version requirements. For each build it verifies the gem directory Bundler selected and the digest of the cached gem archive. It compares the other resolved dependencies across both runs.

## Connect independently owned repositories

Either side can start in **Enrollments**. An app maintainer chooses **Request testing for a public package**, selects their app, enters the public producer as `owner/repository`, selects a lockfile, and shares the enrollment link. A package maintainer chooses **Invite a consumer** on the package page and invites a named public repository or a GitHub owner who chooses their own private repository. Sign in as the personal owner or an active organization admin. Install the app on the relevant repository and register the producer package before approving. Both sides can disconnect from the enrollment page.

After both approvals, the enrollment page links to the matched consumer, where the app maintainer reviews the workflow and verifies the command. The consumer supplies the Actions allocation. Its private repository name, revision, command, failure text, and logs are visible only to its team. The producer sees the owner at enrollment. The separate **Commitkin / opted-in consumers** check lists public runs and counts private apps by verdict. If only one private app participates, the producer may infer its result. Completed advisory checks are neutral, including regressions.

Fork tests are off by default. Consumers may allow them at enrollment. A producer admin must then open the check details and approve the exact base and head revision. Each new revision requires approval. A visibility change requires renewed app consent, and transfers require fresh enrollment.

## Read a PR check

Commitkin automatically checks open, non-draft, same-repository PRs into the library’s default branch. The check belongs to the PR head. Approved fork advisories run against GitHub’s test merge commit in the producer repository once it is available. The producer’s normal CI continues to run independently. Opening a PR or updating either side schedules a comparison. A conflicting or unavailable merge, a stale dispatch, or absence of verified coverage cannot produce a successful check.

| Finding | GitHub Check | Meaning |
|---|---|---|
| No new regression | Success | Every verified app's selected test command ran and passed on the parent and proposed merge. |
| New regression | Failure | The parent passed. The candidate produced a recognized test failure or a verified downstream compiler diagnostic. |
| Baseline failure or changed failure | Neutral if there is no regression | The parent also failed, so the result does not establish a new break. |
| Flaky, incomplete, or no coverage | Neutral if there is no regression | The attempts disagreed, setup failed, inputs changed, or the command did not produce a test result. |
| Superseded | Cancelled | A newer revision, closed PR, or change to eligibility replaced this comparison. |

An ordinary failure needs no confirmation run. A single observation cannot rule out flakiness. Commitkin retries only the affected side, at most once, after a test timeout, a database readiness timeout or a missing report after the tests started. A local replay can also retry a candidate that disagrees with the recorded failure. Different results on retry are flaky. An empty suite, setup failure or changed dependency cannot establish a regression.

The `base` and `candidate` arrays show completed attempts. `retries` records the reason by side. Interrupted attempts have no test status. Older workflows pinned to previous runner checksums can still repeat failures. Update the reviewed workflow pin to use the new behavior.

A Success means no regression was found in the apps that ran. It is not a guarantee that the change is safe. The check does not cover apps without a verified test command, public projects that have not opted in, behavior the selected tests don't assert, the parts of an app a narrow command skips (for example a single `-run` filter), or performance and runtime-only paths. Success and Neutral summaries give the number of verified apps tested and the number of apps in your installation that use the package but were not tested. The opted-in consumers check notes that it covers opted-in apps only.

The check for apps in your installation reports counts and omits repository names. The separate advisory check can name public opted-in apps. Its details page verifies the viewer’s GitHub access and shows only visible consumer repositories, their test commands, and their evidence. Full logs live in the consumer’s Actions run. Your organization decides whether to require the internal check for merging. Independent enrollments stay advisory.

## Discover downstream tests before editing

From anywhere in the package checkout, run `commitkin consumers` with the same [read-only token](#check-a-working-tree-locally) as `check`. A clean checkout works. If `commitkin --help` doesn't list `consumers`, use a build from this revision (`mise exec -- go -C runner build -o ../tmp/commitkin .` in the Commitkin repository) and substitute its path below.

```sh
commitkin consumers
commitkin consumers --consumer acme/billing-app
commitkin consumers --human
```

The CLI reads the GitHub origin and makes one authenticated discovery request. It sends the producer name and optional app filter. It never reads your diff, fetches source, starts Docker, runs project code, uploads changes or triggers a run.

JSON version 1 reports the registered package, default branch and a summary of **visible** apps and test targets. Each `consumers` entry identifies one enabled lockfile, its branch, verified command arguments and framework where configured. Entries are sorted by repository and lockfile. Treat `command` and `check` as data for inspection. Review the workflow before running tests.

`--human` groups targets under each app. For example, if `acme/store` has both `package-lock.json` and `web/package-lock.json`, one `commitkin check --consumer acme/store` covers both. To test all eligible apps, run `commitkin check` once. The [commitkin-check skill](#give-your-agent-the-skill) follows the same selection rules.

Eligibility follows `check`, including verified public enrollments. Setup gaps appear only for apps you can access. A gap can mean the command needs verification (`discovered`), verification is in progress (`verifying`), setup failed (`setup_failed`) or the dependency layout prevents verification (`unsupported_dependency`). Review the app's setup in Commitkin to address it. An empty filtered result cannot distinguish a hidden app from a nonexistent one.

| `status` | Exit | Meaning |
| --- | --- | --- |
| `available` | 0 | At least one eligible target and no reported gaps or missing branch information. |
| `partial` | 2 | Eligible targets exist alongside gaps, missing branch information or unknown setup state. |
| `unavailable` | 2 | Only visible setup gaps were found. |
| `empty` | 2 | No eligible targets or reported gaps for this selection. Check access and enrollment. |
| `failed` | 2 | Review `error` for an invalid request, origin, access or service problem. No target counts are reported. |

The `unknowns` list always includes code path coverage, runtime readiness and breakage. Discovery reflects recorded setup. It cannot establish whether a suite exercises your change, whether today's workflow, credentials and images will work locally, or whether tests will pass. Older servers omit setup state. In that case `gaps` and `summary.unavailable_targets` are `null` and `setup_gaps` is unknown. Exit 1 is reserved for a regression in `check`.

## Check a working tree locally

On macOS and Linux, `curl -fsSL https://app.commitkin.com/install.sh | sh` installs the latest public CLI in `~/.local/bin` after verifying its SHA-256 checksum. Run it again to upgrade. Confirm the installation with `commitkin version`. For local checks and replays, use Git 2.38 or later, credentials that can fetch both repositories and Docker with Linux containers. The package toolchain runs inside Docker.

Choose **Create token** on the [Commitkin CLI page](https://app.commitkin.com/cli). Set `COMMITKIN_TOKEN` in your shell or agent's secret store. Replacing or revoking it takes effect on the next CLI request.

```sh
commitkin check
commitkin check --consumer acme/billing-app
commitkin check --human
```

Choose one command from the package checkout. Use `--consumer` to narrow the check to one app. Commitkin looks up its GitHub origin, obtains enabled test commands visible to your account, and fetches each consumer once with your own Git credentials. For each command it compares the producer's remote default branch against a temporary merge of your working tree, including non-ignored new files. Both builds run against the same consumer revision. The CLI does not upload the working tree or test results to Commitkin. Review the workflow before running it. Dependency preparation can use the network.

The local runner reads literal `COMMITKIN_<ECOSYSTEM>_*` settings from the consumer's reviewed Commitkin workflow. A custom Actions step, an expression needed for setup, or an unavailable private image can make that consumer CI only. Docker uses its local Linux architecture by default. On an ARM machine, set `DOCKER_DEFAULT_PLATFORM=linux/amd64` to match the generated GitHub Actions workflow. A local pass covers the listed suites. The official PR check runs separately in GitHub Actions.

By default, `check` writes a single versioned JSON document to stdout, including on errors. It reports the base commit, candidate tree, consumer revisions, per-side outcomes, verdicts, failure locations and diagnostics when available. The same lookup supplies visible setup `gaps` (null if unknown). An interrupted check lists remaining eligible targets under `untested`. A separate discovery call is optional. Add `--human` for a terminal summary with one line per consumer check. Use `--verbose` to stream full local logs to stderr.

Exit status 0 means all selected checks passed, 1 means at least one regression, and 2 means coverage was empty or inconclusive.

## Investigate a failed check

Open **Details** on the failing check. Copy the run-specific command to inspect the evidence yourself or with your coding agent. Investigation is optional. The check itself needs no AI.

[Install the latest CLI](#check-a-working-tree-locally) and set `COMMITKIN_TOKEN` to your [read-only token](https://app.commitkin.com/cli). The same token works for `consumers`, `check` and `investigate`. Choose one lookup. Reading evidence by PR URL or run ID requires no checkout or Docker.

```sh
commitkin investigate
commitkin investigate --pr https://github.com/owner/package/pull/42
commitkin investigate --run RUN_UUID
```

By default, `investigate` writes concise version 2 JSON to stdout, including on errors. For existing version 1 integrations and full provenance, use `commitkin investigate --full`. The server API stays at version 1. Older CLIs require two matching failures. Upgrade before replaying a single-attempt regression. Use `--verbose` to stream full local logs to stderr. For a readable terminal summary, run `commitkin investigate --human` or add `--human` to any investigation command.

Replace `RUN_UUID` with the UUID from the Commitkin run URL. With no selector the CLI matches the GitHub origin and checked-out HEAD to a current comparison. Use the PR URL when your checkout does not match. It selects the recorded comparison and excludes unpushed edits. When several apps fail, select one with `--consumer owner/app` or use `--execution EXECUTION_UUID` for a specific lockfile. Check the PR, revisions and freshness before acting. You can inspect superseded runs, but replay requires a current comparison with a single selected regression. Pin follow-up requests to the returned `run` and the affected consumer’s `execution`.

For example, in the [Action Cable replay](https://www.commitkin.com/findings/websocket-driver-actioncable#investigation) the request fixture lacked the WebSocket version and key. The old driver fell back to a legacy handshake. Adding `Sec-WebSocket-Version` and `Sec-WebSocket-Key` to the fixture restored the connection test with all four assertions. That supports downstream action and no upstream change for this fixture. It says nothing about clients that still use the legacy protocol.

Commitkin remains free and open source. Your agent uses your subscription or provider account. Review its data policy before sharing private evidence. Commitkin never sends code to an AI provider or stores model credentials. You supply local compute and the consumer supplies Actions minutes for the official check. No report, issue or patch is published automatically.

### Give your agent the skill

[Install the CLI](#check-a-working-tree-locally), then run the command for your agent. It installs both `commitkin-check` and `commitkin-investigate` for your user account. Start a new session in your package checkout afterward.

| Agent | Install both skills | Personal skills directory |
| --- | --- | --- |
| [Codex](https://developers.openai.com/codex/skills/) | `commitkin skills install codex` | `~/.agents/skills/` |
| [Claude Code](https://code.claude.com/docs/en/skills) | `commitkin skills install claude` | `~/.claude/skills/` |
| [Cursor](https://cursor.com/docs/skills) | `commitkin skills install cursor` | `~/.cursor/skills/` |

The CLI bundles the skills. Installation works offline without a checkout, Docker or credentials. Set `COMMITKIN_TOKEN` separately in your agent’s environment before asking it to use Commitkin.

Rerun the command after upgrading the CLI. Identical files stay untouched. If a skill differs, review and back up your edits before replacing it with the bundled version, for example `commitkin skills install codex --force`. This can replace both skill files. The installer refuses symbolic links in the destination under your home directory.

For manual installation, including when `commitkin --help` lacks `skills`, copy either or both skill directories linked below from a reviewed checkout into your personal skills directory. Keep each directory name and its `SKILL.md` file together and start a new session.

- Use [commitkin-check](.agents/skills/commitkin-check) in the package checkout. Try “List the downstream apps and setup gaps without running tests.” After editing, try “Check my edits against acme/store only and report any untested lockfiles.” A local check includes [discovery](#discover-downstream-tests-before-editing). Local checks require workflow review and permission to run repository code and access the network.
- Use [commitkin-investigate](.agents/skills/commitkin-investigate) for a hosted failure. Try “Which downstream test failed on this PR? Show the evidence and any gaps.”

For other agents, paste the [local check instructions](.agents/skills/commitkin-check/SKILL.md) or [investigation instructions](.agents/skills/commitkin-investigate/SKILL.md).

### Read the evidence

The concise report identifies the run, PR, package, base, PR head, tested merge (`candidate`), checks and visible consumers. Each consumer has a verdict, advisory flag, available attempts and a `missing` list. Identical failure diagnostics appear once per side. Source and diff requests return only the requested content, pinned identifiers and status. Add `--full` to include the surrounding report. Each full attempt includes the built and installed artifact fingerprints and a fingerprint of unrelated dependencies. Counts, versions and diagnostics depend on the runner. Local verification requires the package inputs, lockfile and command recorded for that execution. If the configuration is missing, you can still inspect the available evidence.

```sh
commitkin investigate --run RUN_UUID --diff
commitkin investigate --run RUN_UUID --source candidate:lib/example.rb
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --source consumer:Gemfile.lock
```

Choose one action per invocation. Source selectors are `base`, `candidate` and `consumer`. Use repository-relative paths. Source and diffs are limited to 128 KiB per request with a truncation flag. Git uses your own GitHub access over HTTPS or `--ssh`. Use the pinned lockfile for versions and the workflow link for fuller traces. GitHub controls log access and retention. If a merge commit has expired, the CLI cannot substitute today's branch.

Private opted-in apps appear to producers as counts. Public opted-in apps can share outcomes, workflow links and matching verified commands. Full diagnostic evidence requires access to the app. Without it, ask an authorized teammate to investigate privately. Opted-in results stay advisory.

### Reproduce and verify a patch

Review the [pinned source](#read-the-evidence), especially the consumer workflow and any scripts it calls, before authorizing execution or network access. Only run code you are authorized to execute. Docker fetches images and the original consumer can install dependencies with network access during preparation. Package builds and tests run offline apart from an optional isolated database. The CLI uses temporary bare Git repositories and disposable containers. It never applies a patch to your checkout.

```sh
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --reproduce
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --consumer-patch /tmp/app.diff
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --producer-patch /tmp/package.diff
```

Replace the IDs and example file paths with your own. Supply one regular file up to 1 MiB containing a unified diff with `a/` and `b/` paths relative to the consumer or tested producer merge. Choose one command. A patch check includes reproduction, so it needs no separate `--reproduce` run. After a passing baseline and a candidate failure matching the hosted diagnostic, the original command runs once with the patch. Consumer fixes reuse the candidate package. Producer fixes rebuild it. Changes to the workflow or dependency inputs are unsupported.

### Interpret local results

For `investigate`, a successful evidence lookup exits 0 even when the check failed. Inspect `error`, the consumer verdicts and `missing`. For a replay or patch, also read `local.outcome`, the attempts and `local.ci_differences`.

| Local outcome | Exit | Meaning |
| --- | --- | --- |
| `reproduced` | 0 | The local baseline passed and the candidate matched the recorded failure. |
| `verified_local` | 0 | The selected tests passed with the patch. Passing tests cannot establish semantic equivalence. |
| `patch_failed` | 1 | The patched attempt did not pass. |
| `not_reproduced` | 2 | The local comparison did not reproduce the recorded regression. No patch was tested. |
| `review_required` | 2 | The tested artifact, patch contents or test counts require review despite a pass. |
| `provenance_changed` | 2 | The installed package or dependency evidence no longer supports an isolated comparison. |
| `incomplete` or an error | 2 | Access, inputs, workflow support or execution prevented verification. |

A local pass leaves the hosted check unchanged. Disclose any differences from CI, even for `verified_local`. Counts and fingerprints cannot prove that assertions still cover the same behavior. [Compare replay evidence](#comparing-replay-evidence) before claiming the environments match.

### Replay a reviewed Docker build

Only use `--build-image` when investigation requires one of the reviewed builds below. The CLI supports checkout builds, a separate Dockerfile step on stdin and a combined PHP build and runner step. First inspect the selected consumer's `revision`, workflow, Dockerfile, base images and any setup, wrapper or control scripts. Review the entire consumer archive before authorizing network access. Depending on the workflow, either the image build or subsequent dependency preparation can read it and send data to external services. Don't rely on ignore rules to hide sensitive files.

```sh
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --source consumer:.github/workflows/commitkin-compatibility.yml
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --source consumer:ci/Dockerfile
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --build-image CONSUMER_SHA --reproduce
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --build-image CONSUMER_SHA --consumer-patch /tmp/app.diff
```

Use the actual Dockerfile path and the full reviewed consumer commit SHA. The same flag works with `--producer-patch`. Standard workflows need no flag. The CLI rejects mismatched revisions and unsupported steps. It never invokes Actions scripts on the host. This opt-in applies only to investigation.

Supported jobs use `ubuntu-latest` and finish with the standard Bash runner.

**Checkout with a prepared image.** Use a commit-pinned `actions/checkout` with `persist-credentials: false`, and a literal image handoff like the following. The selected ecosystem must have an empty image setting, prepared mode enabled, no database and literal setup settings. Both orders of `-f` and `--iidfile` work.

```sh
docker build -f ci/Dockerfile --iidfile "$RUNNER_TEMP/image-id" .
echo "COMMITKIN_PYTHON_IMAGE=$(cat "$RUNNER_TEMP/image-id")" >> "$GITHUB_ENV"
```

The CLI streams the original consumer Git archive as the root context, without the local checkout, Git metadata or patches. It accepts regular files up to 512 MiB total and a Dockerfile up to 128 KiB starting with one digest-pinned `FROM`, followed by plain `ENV`, `COPY` and `RUN` instructions without flags.

**Dockerfile on stdin with an empty context.** Use one Bash or default-shell step like this before the runner. The selected ecosystem's image must be `built-in-previous-step`, prepared mode must be `false`, and database and setup settings must be empty. The first line can also be `set -eu`.

```sh
set -euo pipefail
curl -fsSL "https://raw.githubusercontent.com/$GITHUB_REPOSITORY/$GITHUB_SHA/ci/Dockerfile" -o "$RUNNER_TEMP/toolchain.Dockerfile"
docker build --platform linux/amd64 --iidfile "$RUNNER_TEMP/image-id" - < "$RUNNER_TEMP/toolchain.Dockerfile"
echo "COMMITKIN_RUST_IMAGE=$(cat "$RUNNER_TEMP/image-id")" >> "$GITHUB_ENV"
```

The CLI reads the regular file directly from the reviewed Git commit. Only the original Dockerfile goes to Buildx on stdin. Use a literal path and distinct temporary filenames. The 128 KiB limit applies. Start with a digest-pinned `FROM` and use plain single-line `ENV` or `RUN` instructions. An optional first pinned stage named with `AS` can supply files via `COPY --from=stage /source /destination`. A final `ENTRYPOINT []` is allowed. The CLI then prepares dependencies with network access using the original consumer archive. Patches apply only to the later offline comparison.

**Combined PHP build and runner.** One Bash step can insert these four lines between the standard runner's `chmod +x commitkin` and `./commitkin ci`. Replace the repository, commit and SHA-256 placeholders with literal values. Keep the standard runner download and checksum check. The local CLI reconstructs the build without executing the downloaded runner or the workflow shell.

```sh
curl -fsSL --retry 3 https://raw.githubusercontent.com/OWNER/REPO/FULL_COMMIT/demo/Dockerfile -o Dockerfile
echo "SHA256  Dockerfile" | sha256sum --check
docker build --iidfile image-id - < Dockerfile
export COMMITKIN_PHP_IMAGE="$(cat image-id)"
```

The download may pin an earlier commit in the same consumer repository. Both commits must contain the same regular file at that path, matching the workflow checksum. Review both pins and pass the **consumer execution revision** to `--build-image`. The build requires a recorded `linux/amd64` platform and uses an empty context. The stdin Dockerfile rules above apply, with indented backslash continuations also allowed inside plain `RUN` instructions.

Leave the PHP image and PostgreSQL settings empty and set `COMMITKIN_PHP_PREPARED` to `"false"`. Use `COMMITKIN_PHP_BUILD_SETUP: find . -exec touch -t 202611160000 {} +` with a literal 12-digit date and time, and `COMMITKIN_PHP_SETUP: sh demo/setup.sh` with a literal path relative to the lockfile directory. Other shell commands are unsupported. Networked preparation receives only the original consumer archive. Offline producer builds apply the timestamp before Composer creates the ZIP. Each offline test container runs the reviewed script after installing the target and before checking installed files and running PHPUnit. The script must be a regular file up to 128 KiB and remain unchanged in a consumer patch. This replay reads test, assertion and skip counts from PHPUnit's JUnit report. It rejects missing assertion counts.

Use local Docker with a Unix socket, Buildx and Linux amd64 support. Buildx uses a fresh client configuration without registry credentials, proxy settings, secrets or SSH forwarding. The networked build has a 20-minute timeout and per-process CPU, data, process-count and file-size limits. Docker retains its normal layer cache. Package builds and tests use the same immutable image offline with two CPUs and the usual memory and process limits. Temporary tags are removed on exit.

Use `--full` and read `local.image_build` for the Dockerfile path and SHA-256, platform, `context_type` (`consumer_archive` or `empty`), and any skipped scripts. The checkout form includes `context_sha256` for the tar. Both stdin forms include `prepared_image` after dependency preparation. The combined PHP form also records `dockerfile_repository` and `dockerfile_revision`. `local.environment.image` identifies the input image before preparation. A recognized Python wheel-retention wrapper and its separate offline control are omitted. Review both before relying on the recorded command. The local patch attempt is independent of any hosted control. A reconstructed image does not establish CI parity. Check `local.ci_differences` alongside the image, package and dependency evidence.

#### Reusing an immutable image

For a standard single-step workflow, build once under the consumer's control and set the ecosystem image to a reviewed literal `registry/repository@sha256:…`. Give both Docker clients read access. Use the ordinary replay commands without build flags. To share the final test image, include the locked dependency cache in that image and enable prepared mode after validating the offline setup.

For the custom workflows above, check that `commitkin investigate --help` lists `--reuse-image` and that the hosted run recorded the input image configuration and platform. Update the pinned runner checksum in the workflow **before** recording a new comparison. Arrange authorized retention of the exact, credential-free **input** image outside Commitkin before the CI machine disappears. For example, an operator with daemon access can save it by immutable ID with `docker image save` and transfer the archive privately. Inspect the contents and verify its origin before loading it into a trusted local Docker daemon. Use an isolated store if loading could replace existing tags. Commitkin never uploads, publishes or downloads such archives. Extra workflow steps can prevent recognition of the reviewed workflow.

After the same source and context review, set `LOCAL_ID` to the full local ID reported by Docker. For example, if you pulled a retained copy by an independently verified registry digest, get the ID with `docker image inspect --format '{{.Id}}' "$PINNED_REFERENCE"`.

```sh
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --build-image CONSUMER_SHA --reuse-image "$LOCAL_ID" --reproduce
commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --build-image CONSUMER_SHA --reuse-image "$LOCAL_ID" --producer-patch /tmp/package.diff
```

`--build-image` still approves the exact consumer revision. With `--reuse-image` the CLI validates the same workflow, Dockerfile, context and setup, skips Buildx construction and requires a match against the runner's recorded configuration digest and Linux amd64 platform before running anything in the image. It accepts only a full local `sha256:` ID. Missing evidence or a mismatch stops the replay without pulling or rebuilding. Never supply a log line as proof. When `local.image_build.reused` is true, the input matched. A new build always gets `reconstructed_image`, even if its config matches. Wrapper omissions still get `skipped_workflow_steps`.

Both stdin forms still prepare the original consumer's dependencies with network access. The resulting image runs the offline package builds and tests. Its ID, config and platform appear separately as `prepared_image`, `prepared_config` and `prepared_platform` in the environment. Preparation can change the config even when dependencies match. Check for `prepared_image_unknown` and `prepared_image_changed` alongside `rebuilt_package_bytes`, dependency differences and any patch review requirement. An input match alone cannot establish full replay parity.

### Comparing replay evidence

The `--full` v1 document keeps Docker's raw `image` and optional `postgres` IDs. The runner also records `image_config` and, for a database, `postgres_config` and `postgres_platform`. Commitkin compares each image's configuration digest and platform, including any reported variant. The configuration identifies the runtime settings and uncompressed layer digests. Different tags, index metadata or layer compression alone can describe the same content.

Classic Docker stores expose the configuration ID directly. For a local descriptor ID, the runner streams Docker's OCI export by ID without extracting it, hashes the index, manifest and config against their parent digests, and checks the config platform. It bounds inspection to two minutes and retains up to 16 MiB of candidate metadata with a 1 MiB limit per blob. For registry references the runner uses Docker Buildx to read metadata by digest. Both paths verify manifest hashes and require a unique platform match in an index. Missing Buildx, inaccessible metadata, unsupported stores or ambiguous platforms can leave the config unknown. A matching tag or raw ID alone never establishes parity. Check for `original_image_unknown`, `local_image_unknown` or `image_or_platform`.

When the runner prepares a separate test image, its config can change even if the tests see the same dependencies. For example, Docker records a creation time and Commitkin's unique execution label. Newer runners include two optional SHA-256 fingerprints in `environment`. Both the pinned workflow runner and the local CLI must record a fingerprint to compare it.

- `prepared_files_v1` covers the stopped preparation container's exported filesystem, including file paths, bytes, links, permissions, ownership, devices and exported extended attributes. It includes caches and build logs. Timestamps and archive order are excluded. The runner streams the export locally without extracting files or including mounted content. It allows one minute, 4 GiB each of archive and logical file data, and 250,000 entries. Failed or oversized exports leave the fingerprint unavailable and tests can still run.
- `prepared_runtime_v1` covers Docker's inspected image settings, including environment, user, working directory and startup command. It omits the execution label and Docker Desktop's metadata for the two temporary binds and port scheme. Only aggregate hashes go into the report. The original image IDs, config digests and platforms remain available separately.

After a successful reproduction, read `local.prepared_comparison` alongside `local.ci_differences`. Each of `config`, `platform`, `files` and `runtime` can be `match`, `changed` or `unknown`. The comparison is absent when neither run prepared a separate image.

| Observation | How to interpret it |
| --- | --- |
| Config and platform match | Docker identifies the same image configuration and platform. Conflicting measurements require review. |
| Config changed while platform, files and runtime match | Report that the measured contents match. Metadata could explain the change. Keep the `prepared_image_changed` warning. |
| Files, runtime or platform changed | Review dependency preparation, cache contents, environment settings or architecture as indicated. A difference alone cannot identify the cause of a failure. |
| Evidence is unknown | Report the gap. Older runs cannot establish which files or settings changed. Collect fresh evidence with an updated runner if needed. |

Ruby attempts use `dependency_schema: rubygems-v2`. The hash covers the consumer lockfile, unrelated package names, versions, sources, Git revisions where available, and installed files and symlinks for registry and Git gems. Path dependencies represent application code and their trees are excluded. For completed native extensions, only the contents of regular `gem_make.out` and `mkmf.log` files directly in the extension output directory are omitted. Their presence, compiled files, and same-named files elsewhere still count. The target package is checked separately by artifact and installed SHA-256.

The CLI flags a missing or incompatible Ruby schema as `dependency_schema` even if hashes match. Unequal hashes still produce `dependency_fingerprint`. Mixed schemas within a comparison make its dependency evidence inconsistent. Historical runs are never upgraded by inference. Matching evidence covers the recorded inputs and files only, leaving host kernels, CPU features and external services outside this comparison.

## Verification

Run the Go and Rails suites, browser tests, the npm, Python, PHP and Rust Docker tests, and all six acceptance replays. The replay exercises the packaged local command and the hosted command using frozen GitHub inputs, runs the consumer tests in Docker, and checks the reported evidence with Rails.

```sh
mise exec -- go -C runner test -race ./...
mise exec -- bin/rails test
mise exec -- bin/rails test:system
COMMITKIN_IMAGE_DOCKER=1 mise exec -- go -C runner test -run TestBuildKitIdentityInDocker -count=1
COMMITKIN_NPM_DOCKER=1 mise exec -- go -C runner test -run TestNpmFrameworksInDocker -timeout 15m
COMMITKIN_PYTHON_DOCKER=1 mise exec -- go -C runner test -run 'Test(PythonFrameworks|ReviewedImage)InDocker' -timeout 15m
COMMITKIN_PHP_DOCKER=1 mise exec -- go -C runner test -run TestCombinedPHPInDocker -timeout 15m
COMMITKIN_RUST_DOCKER=1 mise exec -- go -C runner test -run 'Test(RustCargo|StdinImage)InDocker' -timeout 15m
mise exec -- python3 script/compatibility/npm_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/python_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/php_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/go_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/rust_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/acceptance.py --cache tmp/downstream-acceptance
```

The npm replay runs wrap-ansi 10.0.2’s existing Node tests against the parent and proposed change that added underline styles to ansi-styles. Both revisions pass. Its frozen lockfile contains the runtime and test dependencies used by that suite.

The Python replay builds HTTPX 0.27.2 and 0.28.0 and runs Starlette 0.36.3’s original TestClient test against each. The earlier release passes. The change removes the `app` constructor argument and causes a test failure.

The PHP replay runs Guzzle 7.9.2’s original `testAddsTransferEncodingWhenNoContentLength` against guzzlehttp/psr7 2.7.0. The fixture supplies a lockfile and restores the upstream test excluded from the Guzzle distribution archive. The control changes a comment. The regression removes `Utils::streamFor()`.

The Go replay runs Commitkin’s own workflow-settings test against the YAML v3 module. A comment-only change passes. Removing the exported `Unmarshal` function produces a downstream compiler diagnostic.

The Rust replay runs serde_json 1.0.145’s original `test_write_u64` integration test against packaged itoa 1.0.15. Its replay lockfile pins that dependency. A comment-only edit passes and removing `Buffer::format` produces a compiler error in serde_json.

The Ruby replay builds a `linux/amd64` image to match GitHub Actions runners. On Apple silicon, add `--platform linux/arm64` to `acceptance.py` for a faster native run. Its frozen image uses Ruby 3.2.5 on purpose: that was the current release when the incident happened, so the historical gems resolve as they did then.

The expected Ruby result across three changes and three downstream consumers is one new regression in Active Support 7.0.8.4 on concurrent-ruby PR 1062. Active Support 7.1.3.4, i18n, and both control changes pass. [Pinned replay inputs](script/compatibility/manifest.json) · [Upstream change](https://github.com/ruby-concurrency/concurrent-ruby/pull/1062)

For local development, `mise exec -- bin/build-runner` builds all four platforms and their checksum manifest. `mise exec -- bin/install-runner` installs them in the application's persistent storage. `bin/setup` runs both steps.

To release the public CLI, set `runner/VERSION` to the new stable version and push the matching `vX.Y.Z` tag on the reviewed commit. The release workflow builds all four binaries on Ubuntu, tests installer selection and checksums for every platform, and runs the installed Linux binary. Only a tag push can publish the binaries and `checksums.txt` to GitHub Releases.

For a native macOS check, open **Actions → CLI release → Run workflow** and select the branch to test. The manual run builds the same targets and executes the installed macOS binary. It cannot publish a release. Automatic checks and releases do not wait for a macOS runner.

### Validate historical investigations

Use an isolated copy of the offline Ruby evaluation archive. Keep each agent limited to one sanitized case, the skill and no network, repository history, earlier submissions or published explanations. Seal its diagnosis and proposed patch before grading. Run the unchanged harness independently with the pinned inputs and record each attempt. Keep logs and submissions outside Git.

The optional Go replay test consumes two newline-delimited JSON ledgers in `COMMITKIN_INVESTIGATION_REPLAY_DIR`. Use `prior.jsonl` for the previous comparison and `measurements.jsonl` for the fresh base, two candidate attempts and patched candidate for each of the 15 cases. Each verification row records `case`, `phase` (verification), `side`, `exit`, `monotonic_seconds`, a relative `log` path and `patch_sha256` when patched. The offline harness logs mark the changed side with `OVERLAY consumer` or `OVERLAY candidate`. Run `mise exec -- go -C runner test -count=1 -v -run TestInvestigationReplays`. This tests result interpretation against earlier failures. Exercise the packaged CLI separately with real pinned revisions.

Record investigation and verification times separately. Keep model and token usage, any estimated cost and measured billing in distinct fields. Treat missing measurements as unknown. Never give the agent the scoring key or use earlier success rates to describe a new run.

## Delete your data

Open **Account settings**, verify your GitHub identity, then confirm the account or organization you want to remove. Personal deletion removes your personal installation and ends your sessions. An organization administrator can separately uninstall the organization’s installation. Save the receipt link to check progress after signing out. GitHub controls retention of checks and Actions logs on GitHub.

### Restoring production

For the first deployment of self-service deletion, create `/mnt/commitkin/rails_storage/erasures/` and `/var/backups/commitkin/erasures/` with the same owner and permissions as the Rails storage directory and create an empty `.initialized` file inside each directory. The application writes and syncs both copies before marking a receipt complete. Include the backup directory and marker in off-host backups. On a restore, recover that file with the current journal. Startup stops if the marker or a journal entry for a completed database receipt is missing.

Keep the current `storage/erasures/` journal on persistent storage and retain its independent copy under `/var/backups/commitkin/erasures/`. Journal files contain keyed owner and installation fingerprints and local record IDs. Preserve the key material for the environment. Before restoring, stop web and job processes, recover the latest journal from outside the restore set, and restore the database. Never replace the current journal with an older snapshot. If its completeness cannot be verified, keep traffic and workers offline. Start the current release with its normal entrypoint, which migrates, reapplies completed erasures, and scrubs legacy deliveries and detached evidence before starting Rails. Restore the cache, queue and cable databases empty so stale access entries and jobs cannot be replayed.
