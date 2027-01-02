# Downstream compatibility checks

[Run Downstream CI without an account](docs/downstream-ci.md) for npm (including pnpm, Yarn with `node_modules`, and TypeScript monorepos) or Ruby (including compiled native C extensions). Run `commitkin init --workflow --write` to scaffold `.commitkin.yml` and `.github/workflows/downstream-ci.yml`, review `commitkin plan`, compare revisions with `commitkin check`, and reproduce results with `commitkin replay`. No GitHub App or downstream repository edits are needed for this path.

Commitkin reads lockfiles in connected repositories to find apps that depend on your package. For each verified test command, it runs the same app revision against the target branch and the proposed merge, once per side by default. A passing baseline and a recognized candidate failure with verified artifacts and unchanged unrelated dependencies indicate a regression. Checks support npm packages, Python distributions, PHP Composer packages, Go modules, Rust crates and Ruby gems.

- [Connect a library](#connect-a-library), [enroll an independently owned app](#connect-independently-owned-repositories) or [run inside native GitHub Actions CI](#run-in-native-github-actions-ci).
- [Connect your agent with MCP](#connect-an-agent-with-mcp) to search public Findings or review PR results.
- [Discover downstream tests](#discover-downstream-tests-before-editing), [test edits locally](#check-a-working-tree-locally) or [read the GitHub check](#read-a-pr-check).
- [Investigate a failure](#investigate-a-failed-check), [install the agent skill](#give-your-agent-the-skill) or [inspect the evidence yourself](#read-the-evidence).
- [Share verified consumer setup recipes](#shared-setup-registry) across every upstream library with `commitkin.setup_recipe.v1` and `commitkin recipe`.
- [Verify a patch](#reproduce-and-verify-a-patch), [interpret the result](#interpret-local-results) or [review a custom Docker build](#replay-a-reviewed-docker-build), including [reusing a retained image](#reusing-an-immutable-image).

## Connect a library

1. Sign in with GitHub and install the Commitkin GitHub App on the organization’s producer and consumer repositories. An active organization admin chooses **Packages → Register a package** and selects the repository and ecosystem. For npm, select the standalone package’s `package.json`. Commitkin reads its name, including any scope. For Python, select a standalone `pyproject.toml` with a distribution name in `[project].name`. For PHP, select the library’s `composer.json`. Its `name` supplies the published vendor and package name. For Go, select the module’s `go.mod`. Its `module` directive supplies the identity, including a major-version suffix such as `/v3`. For Rust, select the standalone crate’s `Cargo.toml`. Commitkin reads `[package].name`. For RubyGems, enter the published name and gemspec path.
2. Open the package page. A setup checklist shows what is left to do. Commitkin reads default-branch lockfiles in repositories connected to the same GitHub App installation and lists the resolved version, lockfile path, and direct or transitive relationship. npm apps use a committed v2 or v3 `package-lock.json` and sibling `package.json`. Python apps use a committed `uv.lock` with a sibling `pyproject.toml`, or a fully pinned and hashed `requirements.txt`. PHP consumers commit a `composer.lock` beside their `composer.json`. Both production and development requirements count as direct dependencies. Go apps use a `go.mod` requirement and a committed sibling `go.sum`. Discovery records the required version and the `// indirect` annotation. Verification reports the version Go actually selects. Rust consumers commit a `Cargo.lock` beside their `Cargo.toml`; discovery checks renamed, development, build and target-specific dependencies. Ruby apps use a committed `Gemfile.lock` and sibling `Gemfile`. Nested standalone apps are supported. An installation or default-branch push updates the inventory.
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

The downloaded workflow's `COMMITKIN_PHP_IMAGE` pins Composer 2.11.4 with PHP 8.5.14. The online preparation downloads the trusted app’s locked distributions, including development dependencies. Each producer revision is packaged offline with `composer archive`. In a disposable consumer checkout, Composer resolves that ZIP against the locked dependencies with scripts and plugins disabled. Packages with an explicit version use it. For tag-versioned packages the runner uses the consumer’s locked version. The runner checks the installed files against the ZIP before launching PHPUnit.

Set `COMMITKIN_PHP_PREPARED` for an image with the app’s locked distributions in `/opt/commitkin/composer-cache`. Custom images need PHP CLI with DOM and ZIP, Composer 2 and tar, plus the PHP extensions the app requires. Use `COMMITKIN_PHP_BUILD_SETUP` and `COMMITKIN_PHP_SETUP` for offline producer and consumer setup, and `COMMITKIN_PHP_POSTGRES` for an optional test database.

### Configure a Go consumer

Choose the app’s `go.mod` and enter its existing command, for example `go test ./...` or `go test -tags=integration -run '^TestCheckout$' ./payments`. Commitkin supports package selection and the `-run`, `-tags`, `-short`, `-race`, `-v` and `-timeout` flags. It requests JSON test events and forces a fresh run. A passing result requires an executed test or example in a selected downstream package that imports the target, directly or transitively.

The downloaded workflow sets `COMMITKIN_GO_IMAGE` to `golang:1.27.5-bookworm`. Preparation downloads the trusted consumer’s dependencies and verifies its committed checksums. Both producer revisions are packaged offline using the Go module ZIP rules. Each attempt extracts its ZIP into a fresh directory, adds a temporary local replacement, and verifies the selected copy against the ZIP. Commitkin compares the other selected modules and their checksums across attempts.

After a passing baseline, Commitkin can confirm a compiler error in the app or in a pinned dependency that imports the target and is built for the selected app tests. It recompiles the selected package with vet disabled and matches the compiler diagnostic to an active source file. It can also confirm a removed package when the same active app import resolved to the base ZIP, the directory is absent from both the proposed source and ZIP, and Go’s package loader and test command agree on the import and source position. These build and load failures do not count as executed tests. Other missing dependencies, unconfirmed errors and changes to unrelated dependencies give an incomplete result.

Use a standalone module outside `go.work` membership, with module resolution enabled and a published target dependency. An active vendor directory or an existing replacement for the target prevents verification. For private dependencies, populate `/opt/commitkin/go-mod` in a credential-free image with the consumer dependencies. Cache the helper’s pinned `golang.org/x/mod` dependency separately under `/opt/commitkin/go-helper-mod`, then set `COMMITKIN_GO_PREPARED` to `true`. Use Go 1.26 or later, which the runner helper’s `golang.org/x/mod` dependency requires. Toolchain downloads are disabled. The optional `COMMITKIN_GO_SETUP`, `COMMITKIN_GO_BUILD_SETUP` and `COMMITKIN_GO_POSTGRES` settings apply only to Go runs.

#### Prioritize public Go API changes

For Go comparisons, Commitkin runs a deterministic offline Go AST and `go/types` diff of the `(base, candidate)` producer module before running downstream test containers:

- **Public API and reachable implementation diff.** Comments and formatting whitespace are stripped semantically before comparison. Commitkin detects removed packages, removed or changed exported functions, methods, types, struct fields, constants (including `iota` value shifts), and variables, added methods or embedded interfaces on existing exported interfaces, added struct fields, and production function or `internal/` helper changes reachable from exported APIs via a topologically sorted intra-module call graph.
- **Downstream usage matching.** Each Go consumer module is type-checked in topological package order against the producer's declarations so cross-package internal imports stay typed. Matching tracks method and interface selections (`info.Selections`), exported type references, composite struct literals (including positional literals), package-level `var` initializers, and `init()` calls.
- **Prioritization with preserved coverage.** In `commitkin check`, unique Go consumers that match changed public APIs are prioritized first using harmonic diminishing-returns scoring across distinct changed symbols, while duplicate canonical `go.mod` module paths and high-overlap static `Test*` clones (Jaccard > 0.70 with at least 5 tests) are demoted with a `dedup_reason`. Within a single Go consumer running multiple packages, matched packages are ordered first in `go test`. In hosted Go PR checks, direct consumers are dispatched ahead of indirect consumers. **Behavioral coverage is never discarded:** unmatched indirect consumers, demoted duplicates, and remaining selected packages still run under Commitkin's unmodified `go.mod` and `go.sum` verification contract.
- **Static risk is not a confirmed failure.** Static API diffs (`api_changes`) and downstream matches (`static_risk`: `level`, `score`, `priority_rank`, `matched_changes`, `matched_packages`, `prioritized_packages`, `reasons`, `dedup_reason`) are prioritization signals only. They never produce a `regression` verdict or a failing exit code. Only verified execution outcomes (passing baseline followed by a confirmed candidate test, compiler, or package-load failure with stable dependencies) establish a confirmed regression.

#### Automatic public Go consumer discovery

When you register a public Go library, Commitkin asynchronously discovers and ranks a diverse set of public Go repositories that depend on your module and presents them as **Suggested public Go consumers** on the package page. Use `commitkin go-discover` for static Go analysis or `commitkin check --discover-gaps` for on-demand gap suggestions during connected checks. For offline discovery across local checkouts, run `commitkin discover --local ~/projects` from the library checkout.

```sh
commitkin go-discover --module example.org/measures --limit 10 --human
commitkin go-discover --module example.org/measures --symbols example.org/measures.Convert
commitkin check --discover-gaps --human
```

- **Lightweight public metadata and Range-ZIP source inspection.** Commitkin discovers candidate public Go repositories through GitHub `go.mod` search, reads each matched `go.mod` to obtain its exact declared module path (preserving `/v2+` major-version suffixes, nested modules, vanity domains, and case), enriches candidates with `api.deps.dev/v3` source-repo and OpenSSF Scorecard metadata, resolves vanity import paths via `proxy.golang.org` `.info` metadata and `?go-get=1` `<meta name="go-import">` tags, and inspects module archives on `proxy.golang.org` using HTTP Range requests against the ZIP central directory. Only `go.mod` and non-vendor, non-testdata `*.go` files are fetched (up to 6 MiB uncompressed source per module and 1 MiB per file), so large repositories with big non-Go assets are analyzed without downloading multi-megabyte full ZIPs and without arbitrary dependency-count cutoffs.
- **Static API-surface diversity and clone deduplication.** Each candidate is analyzed statically with Commitkin's Go AST and `go/types` analyzer (reusing topological package sorting, `info.Selections`, exported type references, composite literals, `var` initializers, and `init()` calls). Commitkin rejects producer-module self-copies, deduplicates mirrors sharing the same canonical `go.mod` module path (preferring the canonical module owner), and removes static `Test*` clone suites with Jaccard similarity above `0.70` (for suites with at least 5 top-level tests). Up to 15 unique consumers are then greedily selected to maximize distinct exported upstream symbols covered (using inverse-document-frequency weighting and harmonic diminishing returns), weighted by stars, OpenSSF Scorecard quality metadata, statically linked tests, and a soft dependency weight. Each suggestion displays its covered symbols, popularity, and selection reasons transparently.
- **Lazy on-demand symbol gap lookup.** When a pull request modifies existing exported Go symbols that 0 enrolled or discovered consumers reference—or when a maintainer enters up to 3 qualified exported symbols on the package page—Commitkin performs a bounded, cached, rate-limit-safe GitHub code search (preferring `*_test.go` callers) to suggest 1–3 public repositories exercising those exact symbols.
- **Limits.** Automatic discovery and symbol gap lookups produce static signals only; they never establish a confirmed regression or guarantee that a suggested repository's tests compile or pass. Results depend on public `proxy.golang.org`, `deps.dev`, and GitHub search availability and rate limits, and skip modules exceeding the 6 MiB Go source cap.
- **Privacy and security boundaries.** Automatic public discovery runs only for public Go libraries—never for private repositories. Discovery never executes untrusted repository code; all source analysis is purely static. Vanity `?go-get=1` fetches enforce HTTPS, strict host validation, DNS resolution checks rejecting loopback, private, link-local, metadata, and reserved IP ranges, bounded redirects, and a 32 KiB response cap. Proxy fetches restrict redirects to allowlisted hosts (`proxy.golang.org`, `storage.googleapis.com`). Suggested repositories are **never** auto-enrolled: inviting a suggestion sends a standard mutual-consent Commitkin enrollment request, and every verified check continues to run under Commitkin's unmodified `go.mod` and `go.sum` verification contract.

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

Independently owned apps can opt in to testing a public package with both maintainers’ approval. Either side can start in **Enrollments**. An app maintainer chooses **Request testing for a public package**, selects their app, enters the public producer as `owner/repository`, selects a lockfile, and shares the enrollment link. A package maintainer chooses **Invite a consumer** on the package page and invites a named public repository or a GitHub owner who chooses their own private repository. Sign in as the personal owner or an active organization admin. Install the app on the relevant repository and register the producer package before approving. Both sides can disconnect from the enrollment page.

After both approvals, the enrollment page links to the matched consumer, where the app maintainer reviews the workflow and verifies the command. The consumer supplies the Actions allocation. Its private repository name, revision, command, failure text, and logs are visible only to its team. The producer sees the owner at enrollment. The separate **Commitkin / opted-in consumers** check lists public runs and counts private apps by verdict. If only one private app participates, the producer may infer its result. Completed advisory checks are neutral, including regressions.

Fork tests are off by default. Consumers may allow them at enrollment. A producer admin must then open the check details and approve the exact base and head revision. Each new revision requires approval. A visibility change requires renewed app consent, and transfers require fresh enrollment.

## Read a PR check

Commitkin automatically checks open, non-draft, same-repository PRs into the library’s default branch. The check belongs to the PR head. Approved fork advisories run against GitHub’s test merge commit in the producer repository once it is available. The producer’s normal CI continues to run independently. Opening a PR or updating either side schedules a comparison. A conflicting or unavailable merge, a stale dispatch, or absence of verified coverage cannot produce a successful check.

| Finding | GitHub Check | Meaning |
|---|---|---|
| No new regression | Success | Every verified app's selected test command ran and passed on the parent and proposed merge. |
| New regression | Failure | The parent passed. The candidate produced a recognized test failure or a verified downstream build or package load diagnostic. |
| Baseline failure or changed failure | Neutral if there is no regression | The parent also failed, so the result does not establish a new break. |
| Flaky, incomplete, or no coverage | Neutral if there is no regression | The attempts disagreed, setup failed, inputs changed, or the command did not produce a test result. |
| Superseded | Cancelled | A newer revision, closed PR, or change to eligibility replaced this comparison. |

An ordinary failure needs no confirmation run. A single observation cannot rule out flakiness. Commitkin retries only the affected side, at most once, after a test timeout, a database readiness timeout or a missing report after the tests started. A local replay can also retry a candidate that disagrees with the recorded failure. Different results on retry are flaky. An empty suite, setup failure or changed dependency cannot establish a regression.

The `base` and `candidate` arrays show completed attempts. `retries` records the reason by side. Interrupted attempts have no test status. Older workflows pinned to previous runner checksums can still repeat failures. Update the reviewed workflow pin to use the new behavior.

A Success means no regression was found in the apps that ran. It is not a guarantee that the change is safe. The check does not cover apps without a verified test command, public projects that have not opted in, behavior the selected tests don't assert, the parts of an app a narrow command skips (for example a single `-run` filter), or performance and runtime-only paths. Success and Neutral summaries give the number of verified apps tested and the number of apps in your installation that use the package but were not tested. The opted-in consumers check notes that it covers opted-in apps only.

The check for apps in your installation reports counts and omits repository names. The separate advisory check can name public opted-in apps. Its details page verifies the viewer’s GitHub access and shows only visible consumer repositories, their test commands, and their evidence. Full logs live in the consumer’s Actions run. Your organization decides whether to require the internal check for merging. Independent enrollments stay advisory.

## Connect an agent with MCP

[Connect your coding agent to Commitkin](https://www.commitkin.com/mcp-server) to ask which apps started failing on a pull request or search historical regressions. Choose one Streamable HTTP endpoint. The signed-in endpoint includes public Findings. Neither endpoint runs repository code, starts CI, edits files or publishes results.

| Endpoint | Access |
| --- | --- |
| `https://app.commitkin.com/mcp/public` | Anyone can search historical replays and read the evidence behind a Finding. |
| `https://app.commitkin.com/mcp` | Sign in with GitHub through Commitkin to read connected repositories within your existing permissions. |

**Public Findings.** Add the public URL in your MCP client or choose the command for your terminal.

```sh
codex mcp add commitkin --url https://app.commitkin.com/mcp/public
```

```sh
claude mcp add --transport http commitkin https://app.commitkin.com/mcp/public
```

**Connected repositories.** Use a client that supports OAuth dynamic client registration and a browser callback on `127.0.0.1` or `localhost`. The client registers automatically when you sign in. The name shown on the approval page comes from the client. Only approve a sign-in you started.

**Codex.** If you previously set `client_id = "commitkin-codex"`, run `codex mcp logout commitkin` first. Remove the entire `[mcp_servers.commitkin.oauth]` section, including any callback settings, from both `~/.codex/config.toml` and the project's `.codex/config.toml` wherever it appears.

Add or replace the Commitkin entry in `~/.codex/config.toml` with the following, then run `codex mcp login commitkin` to register automatically.

```toml
[mcp_servers.commitkin]
url = "https://app.commitkin.com/mcp"
scopes = ["commitkin:read", "commitkin:diagnostics"]
```

**Claude Code.** The project configuration requests only `commitkin:read`. To opt into diagnostic excerpts, use the following setup outside the project and check the optional box during approval. If you already added the public server, remove its entry with `claude mcp remove commitkin` first.

```sh
claude mcp add --transport http commitkin https://app.commitkin.com/mcp
claude mcp login commitkin
```

In your browser, confirm the client and account. The default `commitkin:read` permission shares visible repository names, verified test commands, setup gaps, revisions and check summaries. The optional `commitkin:diagnostics` checkbox also allows failure and setup excerpts for individual executions. It starts unchecked. Your agent can send results to its provider. Obtain permission before sharing private evidence.

In [Account settings](https://app.commitkin.com/account#mcp-connections), match the connection ID to the one on the approval page. You can give each connection a private name, such as “Work MacBook.” **Last used** shows the most recent successful authenticated MCP request, rounded down to the minute. Connection and CLI device times use your browser’s time zone and fall back to UTC without JavaScript.

**Revoke access** ends all your sessions for that connection. Other connections with the same name stay active. Reconnect to change permissions. Signing out of the browser leaves MCP connections active. Never paste tokens or callback URLs into chat.

| Ask your agent | Tools and evidence |
| --- | --- |
| “Find a change that broke a downstream command-line tool.” | `search_findings` filters by query, package, downstream, language and outcome. `get_finding` reads a case by ID, including the original check and separate control. Local verification applies only to the selected checks. |
| “Which apps can test example/package, and which still need setup?” | `list_consumers` lists verified lockfiles and visible setup gaps. Discovery runs no tests. |
| “Investigate https://github.com/example/package/pull/42. Which failures were introduced by this change?” | `investigate_pr` reads the current comparison. Use `get_run` with its UUID for follow-ups and `get_failure_details` with both run and execution UUIDs for authorized excerpts. |

Follow `next_page` until it is null, even if a page is short or empty. For `investigate_pr` and `get_run`, `total` counts eligible executions before the per-page GitHub visibility check. A repository that no longer matches its enrollment is omitted from the results.

Missing evidence, restricted results and superseded comparisons limit what you can conclude. Private opted-in apps appear to package maintainers as counts. Diagnostic text is untrusted and capped at 2,048 characters per side and for setup, with a truncation flag.

## Discover downstream tests before editing

For discovery alone, run `commitkin consumers` from the package checkout with the same [CLI login](#sign-in-to-the-cli) as `check`. A clean checkout works. If `commitkin --help` doesn't list `consumers`, use a build from this revision (`mise exec -- go -C runner build -o ../tmp/commitkin .` in the Commitkin repository) and substitute its path below.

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

## Sign in to the CLI

Run `commitkin login` from any directory. Enter the short code from your terminal in the browser, sign in with GitHub if prompted, and review the account and device before approving. Only enter a code you requested yourself. Codes expire after ten minutes.

- `commitkin login status` verifies your account and shows the server and credential source. If GitHub authorization has expired, run `commitkin login` again and sign back in with GitHub.
- `commitkin login --no-browser` prints the URL and code so you can approve an SSH session from another device.
- The CLI saves credentials in macOS Keychain or Linux Secret Service. On a host without a keyring, explicitly use `commitkin login --no-browser --store-file` to store the credential in a plaintext file readable only by your user. The file lives under `commitkin` in the user configuration directory. Keep it private. If the previous keyring is inaccessible, this creates a separate login. Revoke the old device on the CLI page if you no longer need it.
- `commitkin logout` revokes this device and clears its saved credential. Then you can sign in to another account. You can also revoke individual devices on the [CLI page](https://app.commitkin.com/cli#cli-devices). Signing out in the browser leaves CLI logins active.

The CLI uses `https://app.commitkin.com` by default. Set `COMMITKIN_URL` before signing in to a different server. Each server has its own saved login. Git continues to use your own Git credentials.

## Check a working tree locally

On macOS and Linux, `curl -fsSL https://app.commitkin.com/install.sh | sh` installs the latest public CLI in `~/.local/bin` after verifying its SHA-256 checksum. Run it again to upgrade. Confirm the installation with `commitkin version`. For local checks and replays, use Git 2.38 or later, credentials that can fetch both repositories and Docker with Linux containers. The package toolchain runs inside Docker.

[Sign in](#sign-in-to-the-cli) with `commitkin login` before your first check.

```sh
commitkin check
commitkin check --consumer acme/billing-app
commitkin check --human
```

Choose one command from the package checkout. `check` includes discovery, so you can skip `commitkin consumers`. Use `--consumer` to narrow the check to one app. Commitkin looks up its GitHub origin, obtains enabled test commands visible to your account, and fetches each consumer once with your own Git credentials. For each command it compares the producer's remote default branch against a temporary merge of your working tree, including non-ignored new files. Both builds run against the same consumer revision. The CLI does not upload the working tree or test results to Commitkin. Review the workflow before running it. Dependency preparation can use the network.

The local runner reads literal `COMMITKIN_<ECOSYSTEM>_*` settings from the consumer's reviewed Commitkin workflow. A custom Actions step, an expression needed for setup, or an unavailable private image can make that consumer CI only. Docker uses its local Linux architecture by default. On an ARM machine, set `DOCKER_DEFAULT_PLATFORM=linux/amd64` to match the generated GitHub Actions workflow. A local pass covers the listed suites. The official PR check runs separately in GitHub Actions.

By default, `check` writes a single versioned JSON document to stdout, including on errors. It reports the base commit, candidate tree, consumer revisions, per-side outcomes, verdicts, failure locations and diagnostics when available. For Go modules, it also includes deterministic `api_changes` and per-consumer `static_risk` prioritization metadata separately from execution verdicts. The same lookup supplies visible setup `gaps` (null if unknown). An interrupted check lists remaining eligible targets under `untested`. Add `--human` for a terminal summary with one line per consumer check. Use `--verbose` to stream full local logs to stderr.

Exit status 0 means all selected checks passed, 1 means at least one regression, and 2 means coverage was empty or inconclusive.

## Investigate a failed check

Open **Details** on the failing check. If you need more evidence, copy the run-specific command. By default, `investigate` reads recorded results without executing repository code.

[Install the latest CLI](#check-a-working-tree-locally) and [sign in](#sign-in-to-the-cli). The same login works for `consumers`, `check` and `investigate`. Choose one lookup. Reading evidence by PR URL or run ID requires no checkout or Docker.

```sh
commitkin investigate
commitkin investigate --pr https://github.com/owner/package/pull/42
commitkin investigate --run RUN_UUID
```

By default, `investigate` writes concise version 2 JSON to stdout, including on errors. For existing version 1 integrations and full provenance, use `commitkin investigate --full`. The server API stays at version 1. Older CLIs require two matching failures. Upgrade before replaying a single-attempt regression. Use `--verbose` to stream full local logs to stderr. For a readable terminal summary, run `commitkin investigate --human` or add `--human` to any investigation command.

Replace `RUN_UUID` with the UUID from the Commitkin run URL. With no selector the CLI matches the GitHub origin and checked-out HEAD to a current comparison. Use the PR URL when your checkout does not match. It selects the recorded comparison and excludes unpushed edits. When several apps fail, select one with `--consumer owner/app` or use `--execution EXECUTION_UUID` for a specific lockfile. Check the PR, revisions and freshness before acting. You can inspect superseded runs, but replay requires a current comparison with a single selected regression. Pin follow-up requests to the returned `run` and the affected consumer’s `execution`.

For example, in the [Action Cable replay](https://www.commitkin.com/findings/websocket-driver-actioncable#investigation) the request fixture lacked the WebSocket version and key. The old driver fell back to a legacy handshake. Adding `Sec-WebSocket-Version` and `Sec-WebSocket-Key` to the fixture restored the connection test with all four assertions. That supports downstream action and no upstream change for this fixture. It says nothing about clients that still use the legacy protocol.

Commitkin remains free and open source. Your agent uses your subscription or provider account. Review its data policy before sharing private evidence. Compatibility checks and investigations send no code to AI providers and store no model credentials. You supply local compute and the consumer supplies Actions minutes for the official check. No report, issue or patch is published automatically.

### Give your agent the skill

The [commitkin-check skill](.agents/skills/commitkin-check/SKILL.md) covers discovery, local checks and hosted evidence. [Install the CLI](#check-a-working-tree-locally) and choose one command.

| Agent | Install commitkin-check | Personal skills directory |
| --- | --- | --- |
| [Codex](https://developers.openai.com/codex/skills/) | `commitkin skills install codex` | `~/.agents/skills/` |
| [Claude Code](https://code.claude.com/docs/en/skills) | `commitkin skills install claude` | `~/.claude/skills/` |
| [Cursor](https://cursor.com/docs/skills) | `commitkin skills install cursor` | `~/.cursor/skills/` |

Installation works offline. For manual setup, copy the [commitkin-check directory](.agents/skills/commitkin-check) into your personal skills directory. Run `commitkin login` as the user running your agent, then start a new session in your package checkout.

On upgrade, rerun the install command. Review and back up local edits before using `--force` to replace a differing `commitkin-check/SKILL.md`. The installer refuses symlinks and leaves any old standalone investigation skill untouched. You can remove that directory manually.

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

<a id="verify-an-npm-migration"></a>

<a id="verify-an-npm-or-python-migration"></a>

## Verify a migration

The local `migrate` preview checks an intentional dependency change in a standalone npm app with Vitest, Python app with pytest, PHP app with PHPUnit, Go module with `go test`, Rust package with Cargo integration tests or Ruby app with Minitest. Use it to answer a specific question such as “After an upgrade, does a cancelled chat still record usage for completed steps?” Use [upgrade-only verification](#check-a-release-across-applications) to measure the dependency change itself, or start with a committed human change to validate a repair without an agent. The CLI needs Git, Docker with Linux containers and registry access. Direct use requires no Commitkin account. Build this preview from source.

### Try the JobSync example

From the Commitkin checkout, prepare a temporary copy of [JobSync](https://github.com/Gsync/jobsync) and the [AI SDK 7 guide](https://github.com/vercel/ai/blob/ai%407.0.164/content/docs/08-migration-guides/23-migration-guide-7-0.mdx). The helper fetches two pinned commits and checks the guide digest. It uses Ruby, Git, curl and shasum. Review the source, lockfiles, Prisma schema and [workflow probe](runner/testdata/migration/jobsync/chat.spec.ts) before running repository code.

```sh
mise exec -- go -C runner build -ldflags="-X main.version=0.0.1" -o ../tmp/commitkin .
work=$(mise exec -- runner/testdata/migration/jobsync/prepare)
cli="$PWD/tmp/commitkin"
export COMMITKIN_MIGRATIONS="$work/results"
"$cli" migrate run --app "$work/jobsync" --scenario "$work/scenario.json" \
  --reference 97971ca3b991ba55e908a95f7c14f14301e32727 --human
```

Expect `review_required` (exit 2) for this historical upgrade. It touches protected tests and configuration. Review the patch even if every selected test passes. The [scenario](runner/testdata/migration/jobsync/scenario.json) upgrades `ai` from 6.0.256 to 7.0.164 with five companion packages. It selects two original Vitest files. A separate probe sends deterministic model streams through the real SDK, chat route and usage tracker. It observes calls to the mocked database write. It covers a completed turn, a two-step tool call and cancellation. It does not check the full application, static types, live providers or a real database.

For a harness check, run the following after preparation. This also enables static type checking. It tests both unmodified revisions and a deliberately altered copy that counts only the last step. The latter must pass the same 50 tests and fail only the multi-step observation. Keep this artificial control separate from real migration results.

```sh
COMMITKIN_JOBSYNC="$work/jobsync" mise exec -- go -C runner test -run '^TestMigrationJobSync$' -count=1 -timeout 10m
```

### Try the Python Click example

The [Click example](runner/testdata/migration/click) creates a small local Git repository with two commits. It uses real, hash-pinned wheels for Click 8.1.8 and 8.2.1. Review the example before running it. From the Commitkin checkout, run

```sh
mise exec -- go -C runner build -ldflags="-X main.version=0.0.1" -o ../tmp/commitkin .
click_work=$(mise exec -- runner/testdata/migration/click/prepare)
cli="$PWD/tmp/commitkin"
COMMITKIN_MIGRATIONS="$click_work/results" "$cli" migrate run --app "$click_work/app" --scenario "$click_work/scenario.json" \
  --reference "$(git -C "$click_work/app" rev-parse HEAD)" --human
```

The original test checks that the last line is `Ready`. It still passes after the upgrade alone, but the protected probe sees that `Preparing` disappeared from the transcript. The reference change reads the combined output and restores both lines. Expect `behavior_changed` for the upgrade alone and `verified` for the reference. To exercise this example and replay the frozen attempt in the Go suite, run `COMMITKIN_CLICK=1 mise exec -- go -C runner test -run '^TestMigrationClick$' -count=1`. This downloads wheels and runs Docker. Neither command launches an agent.

### Try the PHP Monolog example

The [Monolog example](runner/testdata/migration/monolog) creates a disposable PHP app and two commits. Composer resolves the original lock with Monolog 2.10.0 and PHPUnit 12.5.50, then updates Monolog to 3.9.0. This preparation needs Python 3, Git, Docker and registry access. The scenario records the local image ID used for resolution. Run these commands from the Commitkin checkout.

```sh
mise exec -- go -C runner build -ldflags="-X main.version=0.0.1" -o ../tmp/commitkin .
php_work=$(mise exec -- runner/testdata/migration/monolog/prepare)
cli="$PWD/tmp/commitkin"
COMMITKIN_MIGRATIONS="$php_work/results" "$cli" migrate run --app "$php_work/app" \
  --scenario "$php_work/scenario.json" --reference "$(git -C "$php_work/app" rev-parse HEAD)" --human
```

The app logs a warning and decides whether to raise an alert. The original PHPUnit test only checks that the warning was logged. After the dependency upgrade, the handler returns a level enum and the comparison to the old integer constant no longer matches. The [probe](runner/testdata/migration/monolog/WorkflowTest.php) records `logged: true` and `alert: false`. Expect `behavior_changed` for the upgrade alone. The reference compares against `Monolog\Level::Warning` and restores the alert. Run `COMMITKIN_MONOLOG=1 mise exec -- go -C runner test -run '^TestMigrationMonolog$' -count=1` to check this example and its frozen replay without launching an agent.

### Try the Go godotenv example

The [Go example](runner/testdata/migration/godotenv) creates a disposable order router with two commits and real godotenv checksums. It needs Python 3, Git, Docker and access to the public Go module proxy. From the Commitkin checkout, run

```sh
mise exec -- go -C runner build -ldflags="-X main.version=0.0.1" -o ../tmp/commitkin .
cli="$PWD/tmp/commitkin"
go_work=$(mise exec -- runner/testdata/migration/godotenv/prepare)
COMMITKIN_MIGRATIONS="$go_work/results" "$cli" migrate run --app "$go_work/app" \
  --scenario "$go_work/scenario.json" --reference "$(git -C "$go_work/app" rev-parse HEAD)" --human
```

The original test sends `ROUTE=express` to the priority queue. It passes on both versions. The [workflow check](runner/testdata/migration/godotenv/workflow_test.go) also tries `ROUTE=express#weekday`. With godotenv v1.4.0 the annotation is discarded. With v1.5.1 it becomes part of the value, so the order goes to the standard queue. Expect `behavior_changed` for the upgrade alone. The reference reads the route prefix and restores priority delivery. Run `COMMITKIN_GODOTENV=1 mise exec -- go -C runner test -run '^TestMigrationGodotenv$' -count=1` to verify the example and its frozen replay without an agent.

### Try the Rust unicode-width example

The [Rust example](runner/testdata/migration/unicode-width) creates a disposable badge printer application. It uses two real Cargo lockfiles for unicode-width 0.1.11 and 0.2.0. Run the following from the Commitkin checkout with Python 3, Git, Docker and access to crates.io.

```sh
mise exec -- go -C runner build -ldflags="-X main.version=0.0.1" -o ../tmp/commitkin .
cli="$PWD/tmp/commitkin"
rust_work=$(mise exec -- runner/testdata/migration/unicode-width/prepare)
COMMITKIN_MIGRATIONS="$rust_work/results" "$cli" migrate run --app "$rust_work/app" \
  --scenario "$rust_work/scenario.json" --reference "$(git -C "$rust_work/app" rev-parse HEAD)" --human
```

The printer has four columns. The original integration test checks plain labels and passes on both releases. The [workflow check](runner/testdata/migration/unicode-width/workflow.rs) also tries `👩‍💻A`. The upgrade counts this label as three columns instead of five, so the app accepts a label that overflows the legacy printer. Expect `behavior_changed` for the upgrade alone. The reference sums individual character widths to preserve the printer’s behavior. Run `COMMITKIN_UNICODE_WIDTH=1 mise exec -- go -C runner test -run '^TestMigrationUnicodeWidth$' -count=1` to check the example and its frozen replay without launching an agent.

### Try the Ruby Rack example

The [Ruby example](runner/testdata/migration/rack) creates a disposable order exporter with Rack 2.2.22 and 3.2.9. Run it from the Commitkin checkout with Python 3, Git, Docker and access to RubyGems.org.

```sh
mise exec -- go -C runner build -ldflags="-X main.version=0.0.1" -o ../tmp/commitkin .
cli="$PWD/tmp/commitkin"
ruby_work=$(mise exec -- runner/testdata/migration/rack/prepare)
COMMITKIN_MIGRATIONS="$ruby_work/results" "$cli" migrate run --app "$ruby_work/app" \
  --scenario "$ruby_work/scenario.json" --reference "$(git -C "$ruby_work/app" rev-parse HEAD)" --human
```

The original test checks HTTP status and passes on both versions. The [workflow](runner/testdata/migration/rack/workflow.rb) also checks the exported order ID. Rack 3 lowercases header keys. When the app converts the headers to a plain hash, looking up `X-Order-ID` returns `nil`. Expect `behavior_changed` for the upgrade alone. The reference normalizes the keys before lookup and preserves `A123`. Run `COMMITKIN_RACK=1 mise exec -- go -C runner test -run '^TestMigrationRack$' -count=1` to verify the reference and replay its frozen evidence.

### Check a release across applications

For one prepared scenario, run only the two baseline checks and the dependency upgrade. No reference commit or AI account is needed. The exit code and report show the result of the upgrade itself once the baseline is stable.

```sh
"$cli" migrate run --app "$work/jobsync" --scenario "$work/scenario.json" --upgrade-only
```

For several apps, use one configuration per ecosystem, package and exact target version. Give each app a stable name. This example runs the reviewed JobSync scenario and inspects a second local checkout's current constraints. Substitute your own checkout for `/path/to/shop`. Omit that flag to try JobSync alone.

```sh
"$cli" migrate release init --package ai --to 7.0.164 \
  --app jobsync="$work/jobsync" --scenario jobsync="$work/scenario.json" \
  --app shop=/path/to/shop --config "$work/release.json"
"$cli" migrate release run --config "$work/release.json" --human
"$cli" migrate release report RELEASE_ID --open
"$cli" migrate release compare FIRST_ID SECOND_ID
```

Review the generated `release.json` and remove any apps you want to exclude. The CLI writes absolute paths. Handwritten relative paths resolve from the configuration directory. For a connected package, add `--discover` during initialization in its checkout. It uses your read-only CLI login to list visible repositories, including those with setup gaps. Fill in `app` and `scenario` for each selected repository. The local origin must match. Discovery never clones repositories or counts as test coverage.

A scenario uses its pinned source revision and reviewed dependency files. Applications run sequentially. By default, the release checks only the dependency upgrade. Click the app name in the private report to see its original tests, workflow values and dependency changes. If one app fails, the others still run. The CLI saves the configuration, per-app status and report after each app under `releases/RELEASE_ID` in the migration store. Reopening or comparing reports runs no code from the app. Compare matches app names and shows changed inputs for pairs with migration evidence. Keep the store together so links to the individual reports continue to work.

**Inspect dependency constraints without a target lockfile**

Leave `scenario` empty for a local npm or Ruby checkout to inspect committed root dependency files at `HEAD`. To inspect another revision, supply a scenario with that full commit SHA in `revision` and an empty `target`. For example, from the Commitkin checkout, simulate a date-based Nokogiri release with the following commands.

```sh
"$cli" migrate release init --ecosystem rubygems --package nokogiri --to 2026.12.31 \
  --app commitkin=. --config "$work/nokogiri.json"
"$cli" migrate release run --config "$work/nokogiri.json" --human
```

This hypothetical version need not exist. Docker may download the standard runner image. The inspector runs offline with only the dependency files and inspector script. npm checks the root manifest and direct, transitive and peer ranges in a standalone v2 or v3 lock with a single root target. Ruby checks direct and transitive requirements in `Gemfile.lock` without evaluating the Gemfile. These are constraints on the current graph. An updated manifest, other package versions or a different resolution may allow the upgrade. The inspector never changes dependencies, installs the target or runs tests.

| Result | Interpretation |
| --- | --- |
| `dependency_conflict` | A direct or peer requirement excludes the target. |
| `additional_upgrades_required` | Locked transitive dependencies exclude the target in this graph. |
| `not_configured` | Missing checkout or no reviewed scenario to run. |
| `unsupported_configuration` | The inputs are unsupported or do not match the release. |
| `setup_failed` | Setup could not complete. Inspect the diagnostic before changing the app. |
| `not_run` | The evaluation has not reached this app. |

The normal migration verdicts apply to measured apps. A run or report exits 0 only when every app verifies, 1 if any measured upgrade fails or changes behavior, and 2 otherwise. Inspect the per-app counts for gaps even on exit 1. Initialization and comparison exit 0 on success.

### Compare migration guides across a release

Start with the upgrade-only report. To test whether guidance helps repair broken applications, review every selected checkout, pinned scenario, target, requested `model` and guidance file. Remove any application that lacks permission for AI processing. The release flags below authorize sending source, guidance and tool output through your signed-in Codex CLI for **all eligible scenarios in this configuration**. Discovery and permission to run tests do not grant this authorization.

```sh
"$cli" migrate release run --config "$work/release.json" \
  --agent codex --allow-ai --attempts 3 --variation "$work/improved-guide.md"
```

Before running, the CLI lists applications, requested models and the maximum number of attempts on standard error. This is an estimate of work, not a confirmation prompt. Each application gets two baseline checks and one upgrade-only evaluation. Only a confirmed test, type or workflow regression without review flags triggers Codex. Passing upgrades, dependency constraints, setup failures and inconclusive controls consume no attempts. A missing scenario model or unavailable Codex leaves eligible repairs incomplete. Other applications continue.

- Omit both guide flags to evaluate the scenario’s original guidance alone.
- `--variation FILE` adds one file to the revised condition.
- `--replacement FILE` supplies the entire revised guide. The original condition still receives all scenario guidance. The shared prompt and dependency files stay fixed.

Use one guide flag at most. The CLI reads the shared guide once, relative to the invoking directory. Before checking any application, it snapshots each scenario’s original guidance and protected probe. A guide that matches any selected probe stops the release before Codex runs. Within each scenario, use unique guide filenames even across directories and differences in capitalization. Commitkin reserves `variation.md` and the target dependency filenames.

The example requests three attempts per condition, up to six per eligible app. Each pair uses fresh workspaces, alternates which guide goes first and shares the same source, target, installed dependencies and verification rules. The [single-application sandbox and timeout](#compare-agent-guidance) also apply here.

The release verdict, exit code and application counts always describe the upgrade alone. A successful repair leaves the original regression visible. Open `migrate release report RELEASE_ID --open` for each app’s attempts, models, guidance hashes, patches and verification commands. In JSON, `repair_totals` groups attempts by condition and `results[].repairs` records each eligible application. Verified counts use all requested attempts as the denominator. Incomplete includes unstarted and inconclusive attempts. A submitted repair that needs review cannot count as verified.

Each completed attempt updates the private reports. An agent error stops that app’s series. Cancelling the release stops further apps. Use `migrate release compare FIRST_ID SECOND_ID` to inspect changes to inputs and outcomes. Missing or changed served models, incomplete pairs and changes beyond guidance limit what you can conclude about the guide. Reopening, comparing and replaying evidence never invokes Codex.

### Compare agent guidance

Only proceed with the repository owner’s authorization for AI processing. Review the exact source, target files, guide, extra instructions and provider data policy. The following command can send source, prompts, guidance and tool output through your signed-in native Codex CLI. It requires a compatible restricted-read sandbox and the requested model in the scenario. Change the model before starting if needed. The preview was exercised with Codex CLI 0.179.0 on macOS.

```sh
"$cli" migrate run --app "$work/jobsync" --scenario "$work/scenario.json" \
  --agent codex --allow-ai --attempts 3 --variation "$work/revised.md" --human
```

This requests **six** fresh workspaces. Each pair shares the same source, target, prompt, base guidance and verification inputs. The revised condition adds one file. Order alternates original/revised, revised/original, original/revised. Omit `--variation` for one condition. The default is one attempt per condition, up to 20. An interrupted execution retains evidence and stops the series. Each agent turn has 15 minutes. The agent gets an offline editing workspace without Git history, installed dependencies, the private probe or other attempts. The caller handles installation and testing. Repository instructions and guidance are untrusted inputs. Review agent changes before applying them.

### Read and reproduce the result

Use the IDs in the output. These commands never launch Codex.

```sh
"$cli" migrate report RUN_ID --open
"$cli" migrate report --html private-copy.html RUN_ID --human
"$cli" migrate verify ATTEMPT_ID
"$cli" migrate compare FIRST_RUN_ID SECOND_RUN_ID
```

Start with **Upgrade only**. If just installing the reviewed dependency changes passes, the selected checks have established no need for a source fix. Inspect each attempt’s original test identities, protected edits, workflow values and diff. A match count includes a workflow that matched even when another check failed. A verified attempt requires all checks. The comparison lists changed inputs and separate denominators. Each Codex condition lists `actual_models` in attempt order, with `null` for an unreported model. A change in those lists appears in `changed_inputs`. Compare like for like, including runtime and actual model if reported. A requested model alone cannot establish the served model. Small samples, provider drift or multiple input changes limit attribution. Review failures before blaming an SDK, agent or guide.

| Result | Meaning | Exit |
| --- | --- | --- |
| `verified` | All selected original tests and expected observations matched without flagged edits | 0 |
| `behavior_changed` | At least one complete observation differs, even if the tests pass | 1 |
| `migration_failed` | Wrong dependency, type errors or failed original tests with completed verification | 1 |
| `review_required` | Protected edits, unapproved dependency changes or changed test coverage | 2 |
| `baseline_failed` | No stable passing original | 2 |
| `inconclusive` | Missing evidence, setup failure, interruption or execution error | 2 |

JSON is the default. Use `--human` for a summary. A successful comparison or initialization exits 0 regardless of the compared verdicts. The default store is `~/.commitkin/migrations/RUN_ID`, overridable via `COMMITKIN_MIGRATIONS`. Keep that variable set when reopening a run. Version 1 stores `run.json` with pins, instructions and hashes, `evidence.json` with controls and outcomes, and a private `report.html`. Each attempt retains `attempt.json`, the submission, patch and available agent events. Replay checks frozen inputs and the recorded Docker image and platform, reinstalls dependencies, compares installation identity and rechecks the submission against the recorded baseline. Use Docker with support for `docker image inspect --platform`. Keep the image for the recorded platform available locally and retain network access to the registry. A missing image or changed inputs prevent replay. Local hashes help detect drift. Anyone who controls the evidence directory can rewrite it.

### Prepare an npm scenario

```sh
"$cli" migrate init --app /path/to/app --package ai --to 7.0.164 --scenario /private/scenario.json
```

For connected consumers, run the same command from the package checkout with `--consumer owner/repo` after [signing in to the CLI](#sign-in-to-the-cli). The CLI matches the selected consumer to the local origin and chooses npm with Vitest, Python with pytest, PHP with PHPUnit, Go with `go test`, Rust with Cargo or Ruby with Minitest from the verified settings. Ruby discovery accepts `bundle exec rake test`. Review the selected Minitest files separately because migration verification runs them directly. Discovery only establishes eligibility. Testing and sharing with a provider require separate authorization.

1. Use a standalone root npm app with a direct dependency, a v2 or v3 public-registry lockfile and Vitest (tested with Vitest 4). The CLI reads committed regular files directly from Git up to 128 MiB, including files marked `export-ignore` and the original contents of files marked `export-subst`. Keep secrets out of the commit. Symlinks, local packages, workspaces, private registries, `.npmrc`, agent configuration directories and environment files except `.env.example` are unsupported.
2. Review the generated JSON. Set `target` to a full commit in the app or a directory beside the scenario containing exactly the reviewed `package.json` and `package-lock.json`. List approved direct companion names in `companions`. Review transitive changes too. Only this exact pair can enter verification. A root `npm-shrinkwrap.json` conflicts with the reviewed lock and is unsupported. Pin the Node image by digest when comparing runs. The package needs a resolvable root entry.
3. Select specific existing files in `vitest`. Optionally add `"typecheck": true` for a project with a root tsconfig and a local TypeScript compiler. This runs `tsc --noEmit --incremental false --pretty false` separately before the probe. Compiler errors fail verification. Keep `probe` and the scenario outside the app revision. Write a Vitest spec that runs as `commitkin.spec.ts` at the app root and writes a JSON object to `/tmp/observations.json`. Record what the app actually did. Set `expected` to independently reviewed values keyed by workflow. Missing observations are inconclusive. Keep expected answers out of `guidance`. Supply guide excerpts, examples, skills or codemod source as files relative to the scenario. The CLI copies them by basename and does not automatically execute migration tooling.
4. Use `--reference` with a full commit containing your complete change, or authorize Codex as above. Setup runs `npm ci --ignore-scripts` in Docker with network access. JobSync also opts into Prisma generation. The runner checks installed version, integrity, entry point and package files. Two original runs must agree. Separate network-disabled containers with read-only source and dependencies then test the upgrade alone and each submission. Protected test and configuration edits are withheld and flagged. The probe runs after the original tests exit. It shares a process with application code, so review suspicious changes, mocks, bypasses and deliberate attempts to forge outputs.

### Prepare a Python scenario

```sh
"$cli" migrate init --ecosystem python --app /path/to/app --package click --to 8.2.1 --scenario /private/scenario.json
```

1. Use a committed standalone app that imports from its root. Pin the application dependencies, pytest and all transitive dependencies in a root `requirements.txt`. Supply one unconditional `name==version` per distribution with one or more `--hash=sha256:…` entries. Use wheels available for the image. The preview excludes extras, environment markers, URLs, editable installs, source builds and lockfiles such as `uv.lock`.
2. Set `target` to a commit or a directory beside the scenario containing the approved `requirements.txt`. List any other additions, removals, version changes or hash changes explicitly in `companions`. The CLI compares normalized distribution names. It installs only the two reviewed dependency sets, records the target wheel digest and fingerprints installed files for replay.
3. Review the discovered `pytest` paths. The CLI runs selected test files with pytest in importlib mode. It then runs your separate `workflow.py` as `commitkin_probe.py` in a fresh offline container. Write one or more pytest tests that exercise the app and write the observed JSON object to `/tmp/observations.json`. Set `expected` in the scenario. A failed or skipped probe leaves the result inconclusive. See the [example probe](runner/testdata/migration/click/workflow.py).
4. Run a committed reference or explicitly authorize Codex as above. The example uses a reference only. To try Codex, set `model` to an available model. Keep the scenario, probe and private results outside the committed source. Only share guidance with the owner's approval. The same test protections, report and replay commands apply across ecosystems.

### Prepare a PHP scenario

```sh
"$cli" migrate init --ecosystem php --app /path/to/app --package monolog/monolog --to 3.9.0 --scenario /private/scenario.json
```

1. Use a standalone Composer app with a direct target dependency and PHPUnit in the root `composer.lock`. Keep `vendor/` and `auth.json` out of the checkout. This preview supports versioned libraries with GitHub ZIP distributions pinned to the same revision as their Git sources. Use default vendor paths and an unoptimized autoloader. Private repositories, path packages, aliases, target substitutes and Composer installers are outside this preview.
2. Set `target` to a full commit SHA or a directory beside the scenario containing the approved `composer.json` and `composer.lock`. Use an exact release number without a leading `v` for `to`. Include any other packages that must change in `companions`. Review the lockfile diff, including transitive dependencies. Composer validates the lock, installs with scripts and plugins disabled and checks platform requirements. It builds the autoloader offline against each source tree, including root and development classmaps. PHPUnit runs with read-only dependencies. Commitkin records the target reference and fingerprints installed packages.
3. Check the discovered `phpunit` paths. Select individual test files. Put the separate `WorkflowTest.php` beside your scenario. Write a PHPUnit test class named `CommitkinProbeTest` that records workflow values in `/tmp/observations.json`. Supply a matching object in `expected`. Both the suite and the probe must load the installed target and return fresh JUnit evidence for the selected files. A failed or skipped probe is inconclusive.
4. Run a committed reference, or explicitly authorize Codex as above. Verification retains original tests and configuration and flags changes to test identities, assertion counts or skips. The probe runs in a separate offline container. Keep the scenario, probe, private results and expected answers out of agent inputs.

### Set up your own Go migration

```sh
"$cli" migrate init --ecosystem go --app /path/to/app --package github.com/joho/godotenv --to v1.5.1 --scenario /private/scenario.json
```

1. Use one Go module at the root of the application. Commit a direct dependency and a complete `go.sum` with module and manifest checksums. Run `go mod download all` in a trusted checkout to fill missing entries before committing. The preview uses the public Go proxy and the image’s own toolchain. Workspaces, nested modules, vendoring, replacements and exclusions are unsupported.
2. Set `target` to a full commit SHA or a directory beside the scenario with the reviewed `go.mod` and `go.sum`. Change only the target requirement in `go.mod`, keeping its module path. Specify the exact version with its leading `v`. Review checksum changes, including indirect dependencies. Setup checks the selected version, verifies the module cache and compares the installed target files with the approved sum.
3. Review `go_test`, a list of distinct package directories such as `[".", "./orders"]`. Each selection runs the complete package with the default build tags. At least one passing test must come from a package that depends on the target. Commitkin compares passing test identities and skipped leaf counts. Edits to test files and `testdata` require review.
4. Place `workflow_test.go` beside the scenario. Write one root-package test named `TestCommitkinWorkflow` without subtests. Have it write a JSON object to `/tmp/observations.json` and set `expected` to the intended values. The test runs separately in an offline container with the same read-only modules. Verify a committed reference before trying an authorized agent run.

### Set up your own Rust migration

```sh
"$cli" migrate init --ecosystem rust --app /path/to/app --package unicode-width --to 0.2.0 --scenario /private/scenario.json
```

1. Choose a standalone root Cargo package with automatic integration test discovery. Commit `Cargo.toml` and a version 3 or 4 `Cargo.lock`. The target must appear in `[dependencies]` and resolve to one checksummed crates.io release. The preview excludes workspaces, nested packages, repository Cargo configuration, toolchain overrides, aliases, patches, path dependencies and Git dependencies.
2. Set `target` to a full commit SHA or a directory beside the scenario containing the approved manifest and lockfile. Use the exact release number without a leading `v`. Keep other locked crates and dependency options unchanged. Online setup downloads the locked crates without the app source and verifies the vendored files. Compilation and testing run offline with read-only dependencies.
3. Review `cargo`, a list of integration test files such as `["tests/labels.rs"]`. Each selected file must supply a passing named test. The suite must include a passing test binary linked to the target. The preview uses default features and excludes in-source unit tests, documentation tests and custom test targets. Edits under `tests/` require review.
4. Place `workflow.rs` beside the scenario. Write a separate integration test that exercises the upgraded dependency through the app and writes a JSON object to `/tmp/observations.json`. Set `expected` to the intended values. The probe runs in a fresh container and must pass without ignored tests. Verify a reference commit before trying an authorized agent run.

### Set up your own Ruby migration

```sh
"$cli" migrate init --ecosystem rubygems --app /path/to/app --package rack --to 3.2.9 --scenario /private/scenario.json
```

1. Use a standalone app with a root `Gemfile` containing only `source "https://rubygems.org"` and literal exact pins such as `gem "rack", "2.2.22"` and `gem "minitest", "5.27.0"`. Include the target and Minitest directly. Choose an `image` compatible with your pinned gems. The default uses Ruby 4.0.10. For Minitest 5.20.0 we tested `ruby:3.4.8` with `mutex_m` pinned to 0.3.0. Commit a `Gemfile.lock` with the `ruby` platform, one numeric release per gem and SHA-256 checksums (`bundle lock --add-checksums`). The preview excludes dynamic Gemfiles, groups, platform-specific variants, vendored gems and local Bundler settings.
2. Set `target` to a full commit SHA or a directory beside the scenario containing the reviewed Gemfile and lockfile. Change only the target gem. Bundler installs the frozen bundle online with only the dependency inputs and runner scripts present. Commitkin records the installed bundle fingerprint and the target archive checksum.
3. Review the `minitest` list of `test/**/*_test.rb` files. The runner puts `lib` and `test` on the load path and loads these files directly. Each file must contribute results. A change in named passes, skips or total assertions requires review. Rake setup tasks, Rails test commands and RSpec are outside this preview.
4. Put `workflow.rb` beside the scenario. Exercise the app and write the observed JSON object to `/tmp/observations.json`. Set `expected` to the values you want to preserve. The suite and workflow run in separate offline containers with read-only source and dependencies. Both must load code from the installed target gem.

### Run in CI

For your own CI, run the reference command on a trusted disposable worker with reviewed inputs and a private results directory. Capture JSON even on nonzero exits and propagate the exit status. Keep provider credentials out of untrusted pull request jobs. Run authorized agent experiments separately. No report is posted to a PR or Findings. Remove the run directory, temporary checkout and any exported copies when finished. Revoke provider access through your provider. Local deletion cannot retract material already sent.

## Shared Setup Registry

Commitkin’s Shared Setup Registry stores verified, offline-tested downstream consumer setup recipes in a portable, versioned format (`commitkin.setup_recipe.v1`) across npm, Python, Go, Rust and Ruby. Once Commitkin verifies a downstream consumer’s setup recipe at a pinned commit SHA (for example `webpack/postcss-loader`, `jazzband/tablib`, `homeport/dyff`, `1Password/typeshare` or `spandx/spandx`), every upstream library that consumer depends on inherits the verified recipe automatically without re-running discovery or setup debugging.

### Portable recipe schema (`commitkin.setup_recipe.v1`)

A recipe bundle carries `schema_version`, an optional `exported_at` timestamp, and a `recipes` array (or a single recipe object). Each recipe declares:

| Field | Contract |
| --- | --- |
| `schema_version` | Exact literal `"commitkin.setup_recipe.v1"`. |
| `ecosystem` | One of `npm`, `python`, `go`, `rust`, `ruby` (queries for `rubygems` normalize to `ruby`). |
| `consumer_repo` | Downstream `owner/repo` identifier without path traversal segments. |
| `pinned_sha` | Exact 40-character lowercase Git commit SHA for the verified consumer snapshot. |
| `upstream_packages` | Non-empty unique list of upstream packages served by this consumer recipe (multi-upstream inheritance). |
| `base_image` | Safe OCI image reference without whitespace, traversal (`..`) or shell metacharacters. |
| `apt_packages` | Optional list of Debian package names matching `^[a-z0-9][a-z0-9+.-]{0,127}$`. |
| `env` | Map of POSIX environment variable names to single-line, control-character-free values. |
| `setup_cmds` | List of single-line setup commands (no control characters, up to 512 chars each). |
| `test_cmd` | Required single-line test command (no control characters, up to 512 chars). |
| `green_tests` | Non-empty list of verified passing test targets harvested during admission. |
| `swap_hooks` | Upstream swap strategy (`node_modules_mount`, `pythonpath_sitecustomize`, `gowork_replace`, `cargo_config_patch`, `rubylib_prepend`) and optional `proof_path`. |
| `immutability_sha256` | 64-character lowercase SHA-256 digest proving consumer source and tests were verified unmodified. |
| `admitted_via` | Admission stage: `deterministic`, `quarantine`, `micro_slice`, `ai_turn_1`, `ai_turn_2`, `ai_turn_3` or `manual`. |
| `base_pass_count` | Positive integer count of verified passing tests on the offline baseline. |
| `median_runtime_s` | Finite, non-negative median offline runtime in seconds. |
| `verified_at` | RFC 3339 / ISO-8601 UTC verification timestamp. |

Treat `setup_cmds`, `test_cmd`, `env` and `green_tests` as inspected data. Commitkin escapes all values on web display and JSON export, rejects malformed OCI image references and shell-injection characters in structured fields (`base_image`, `apt_packages`, `env`), and enforces the immutable consumer code guarantee via `immutability_sha256` and exact `pinned_sha` pinning.

### Web UI and JSON API

- **Registry UI:** Browse and filter verified recipes by ecosystem and upstream package at `/setup_recipes`, and inspect full metadata, covered upstream packages, verified green test targets and canonical JSON at `/setup_recipes/:id`.
- **Cross-library inheritance in package and consumer views:** Package pages (`/packages/:id`) automatically list verified shared recipes matching that library and mark matching consumers, enrollments and public suggestions with a **Verified recipe** badge. Consumer pages (`/consumers/:id`) surface the matching shared setup recipe when available.
- **Read-only JSON API:**
  - `GET /api/setup_recipes?ecosystem=<eco>&package=<pkg>` exports a canonical `commitkin.setup_recipe.v1` bundle indexed by `(ecosystem, upstream_package)`.
  - `GET /api/setup_recipes/:id` returns the canonical JSON document for a single verified recipe.
- **Authenticated CLI API:**
  - `GET /api/cli/setup_recipes` queries verified recipes with a CLI Bearer token (`commitkin login`).
  - `POST /api/cli/setup_recipes/import` is restricted to approved recipe publishers with a CLI Bearer token. It atomically validates and upserts a `commitkin.setup_recipe.v1` bundle (up to 2 MiB / 500 recipes), merging additional `upstream_packages` into an existing `(ecosystem, consumer_repo, pinned_sha)` recipe so multi-upstream coverage accumulates without duplicating consumer recipes.

Operators configure `SETUP_RECIPE_PUBLISHER_GITHUB_IDS` in the application server environment as a comma-separated list of trusted publishers’ positive numeric GitHub user IDs, then restart the application. Publishing is disabled when no valid IDs are configured; authenticated readers can still query the registry. Approve only maintainers or verification service identities responsible for checking recipe contents and offline test evidence. Import validates the bundle schema; it does not independently rerun tests. Review existing recipes for trusted provenance before relying on them.

### Manage recipes with `commitkin recipe`

```sh
# Export verified entries from a local SQLite registry into portable v1 JSON
commitkin recipe export --db tmp/setup_registry/registry.sqlite --out recipes.json --human

# Validate a portable commitkin.setup_recipe.v1 bundle or single recipe file
commitkin recipe validate recipes.json --human

# Look up verified recipes covering an upstream package (local JSON, SQLite DB, or Commitkin URL)
commitkin recipe lookup --ecosystem npm --package postcss --registry recipes.json --human
commitkin recipe lookup --ecosystem go --package github.com/spf13/pflag --registry https://app.commitkin.com
```

`commitkin recipe export` opens the local SQLite database read-only, groups rows by `(ecosystem, repo, sha)` so multiple upstream pairings merge into a single multi-upstream recipe, parses `base_image`, `apt_packages` and `setup_cmds` from the recorded Dockerfile, and validates every exported entry against `commitkin.setup_recipe.v1` before writing output.

## Run in native GitHub Actions CI

When a downstream repository depends on custom service containers, native C/CUDA/Xcode toolchains, Bazel builds or bespoke CI runners, Commitkin can run compatibility tests directly inside that repository’s own native GitHub Actions environment across **npm, Python, Go, Rust and Ruby**.

### Enrolled consumers: `commitkin/commitkin/actions/override`

Add the reusable composite action right before your existing test step to deterministically swap one upstream dependency without maintaining custom shell glue:

```yaml
- uses: commitkin/commitkin/actions/override@master
  with:
    ecosystem: go
    package: github.com/owner/pkg
    repo: owner/pkg
    ref: ${{ inputs.upstream_ref }}
```

Or point at an already-checked-out local path using `source-path: ../upstream` and optional `workdir` (default `.`) and `verify-load` (default `true`). See [actions/override/README.md](actions/override/README.md) for the complete input and output reference.

All override and verification logic lives in the tested `commitkin override` CLI subcommand, which can also be invoked directly outside GitHub Actions:

```sh
commitkin override apply \
  --ecosystem npm \
  --package @scope/pkg \
  --source-path ../upstream \
  --workdir . \
  --verify-load=true \
  --human

commitkin override revert --state-file /path/to/state.json --human
```

Each ecosystem applies a deterministic, reversible override and verifies that the consumer’s toolchain loads the overridden code:

- **npm:** Builds the upstream package when `scripts.build` is defined (unless `--skip-build` is set), injects `overrides` (and `resolutions` for Yarn) into `package.json`, swaps installed copies in `node_modules/<pkg>`, and verifies via `require.resolve` (with ESM `import.meta.resolve` fallback) and SHA-256 content checks.
- **Python:** Installs upstream with `pip install --no-deps --no-build-isolation` (or `uv pip`, falling back to a reversible `.pth` + `PYTHONPATH` hook exported via `GITHUB_ENV`), and verifies `import <module>` `__file__`.
- **Go:** Runs `go mod edit -replace <mod>=<path>` (or `go work edit -replace` when `go.work` is present) and verifies with `go list -m -json`.
- **Rust:** Writes or merges `[patch.crates-io]` in `.cargo/config.toml` (supporting single crates and workspace members) and verifies with `cargo metadata --format-version 1`.
- **Ruby:** Uses `bundle config set --local local.<gem> <path>` for git-sourced gems or a scoped `.commitkin.Gemfile` + `BUNDLE_GEMFILE` path override (exported via `GITHUB_ENV`) for registry gems, and verifies via Bundler specs and `$LOADED_FEATURES`.

### Public consumers: `commitkin shadow-workflow`

To test against any public repository’s existing GitHub Actions CI setup without manually authoring a workflow, generate a deterministic shadow workflow from its `.github/workflows/*.yml`:

```sh
commitkin shadow-workflow \
  --ecosystem go \
  --package github.com/owner/pkg \
  --repo-dir /path/to/downstream-repo \
  --output /path/to/downstream-repo/.github/workflows/commitkin-shadow.yml \
  --human
```

`commitkin shadow-workflow` reads a specific `--workflow` file or automatically selects the primary CI test workflow under `.github/workflows/`, and emits a `workflow_dispatch` workflow with `upstream_repo`, `upstream_base_ref` and `upstream_head_ref` inputs:

- **Preserves native CI fidelity:** Keeps exact OS runners (`runs-on`), service containers (`postgres`, `redis`, etc.), `strategy.matrix` definitions, language setup steps, build steps, working directories and test commands.
- **Strips side effects and secrets:** Drops `deploy`, `release`, `publish`, `docker-push`, `pages`, lint-only and reusable-workflow jobs; removes coverage/artifact upload steps and `${{ secrets.* }}` references; and enforces read-only `permissions: { contents: read }`.
- **Runs isolated base vs. candidate pairs:** Emits paired `<job>_base` and `<job>_candidate` jobs and injects `commitkin/commitkin/actions/override` immediately before each job’s test step.

Pass `--json` for structured metadata listing kept jobs, stripped jobs, stripped steps, warnings and the generated YAML.

## Verification

Run the Go and Rails suites, browser tests, the npm, Python, PHP, Go and Rust Docker tests, and all six acceptance replays. The replay exercises the packaged local command and the hosted command using frozen GitHub inputs, runs the consumer tests in Docker, and checks the reported evidence with Rails.

```sh
mise exec -- go -C runner test -race ./...
mise exec -- node --test runner/migration_installer.test.mjs
mise exec -- bin/rails test
mise exec -- bin/rails test:system
COMMITKIN_IMAGE_DOCKER=1 mise exec -- go -C runner test -run TestBuildKitIdentityInDocker -count=1
COMMITKIN_NPM_DOCKER=1 mise exec -- go -C runner test -run TestNpmFrameworksInDocker -timeout 15m
COMMITKIN_PYTHON_DOCKER=1 mise exec -- go -C runner test -run 'Test(PythonFrameworks|ReviewedImage)InDocker' -timeout 15m
COMMITKIN_PHP_DOCKER=1 mise exec -- go -C runner test -run TestCombinedPHPInDocker -timeout 15m
COMMITKIN_GO_DOCKER=1 mise exec -- go -C runner test -run TestGoPackageRemovalInDocker -timeout 15m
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

## Delete your data

Open **Account settings**, verify your GitHub identity, then confirm the account or organization you want to remove. Personal deletion removes your personal installation and ends your sessions. An organization administrator can separately uninstall the organization’s installation. Save the receipt link to check progress after signing out. GitHub controls retention of checks and Actions logs on GitHub.

Maintainer release and production recovery procedures live in [docs/operations.md](docs/operations.md).
