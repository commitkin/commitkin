# Downstream compatibility checks

Commitkin runs a consumer’s existing tests twice for a pull request that changes an npm package, Python distribution, PHP Composer package, Go module, Rust crate or Ruby gem. The first run uses a package built from the current target branch. The second uses the proposed merge. The GitHub Check belongs to the PR head for same-repository branches. Fork advisories use GitHub’s test merge commit in the producer repository once that commit is available. The comparison freezes the consumer source and test runtime so the result can be attributed to the package change.

## Connect a library

1. Sign in with GitHub and install the Commitkin GitHub App on the organization’s producer and consumer repositories. An active organization admin chooses **Packages → Register a package** and selects the repository and ecosystem. For npm, select the standalone package’s `package.json`. Commitkin reads its name, including any scope. For Python, select a standalone `pyproject.toml` with a distribution name in `[project].name`. For PHP, select the library’s `composer.json`. Its `name` supplies the published vendor and package name. For Go, select the module’s `go.mod`. Its `module` directive supplies the identity, including a major-version suffix such as `/v3`. For Rust, select the standalone crate’s `Cargo.toml`. Commitkin reads `[package].name`. For RubyGems, enter the published name and gemspec path.
2. Open the package page. A setup checklist shows what is left to do. Commitkin reads default-branch lockfiles in installed repositories and lists the resolved version, lockfile path, and direct or transitive relationship. npm apps use a committed v2 or v3 `package-lock.json` and sibling `package.json`. Python apps use a committed `uv.lock` with a sibling `pyproject.toml`, or a fully pinned and hashed `requirements.txt`. PHP consumers commit a `composer.lock` beside their `composer.json`. Both production and development requirements count as direct dependencies. Go apps use a `go.mod` requirement and a committed sibling `go.sum`. Discovery records the required version and the `// indirect` annotation. Verification reports the version Go actually selects. Rust consumers commit a `Cargo.lock` beside their `Cargo.toml`; discovery checks renamed, development, build and target-specific dependencies. Ruby apps use a committed `Gemfile.lock` and sibling `Gemfile`. Nested standalone apps are supported. An installation or default-branch push updates the inventory.
3. Open a consumer and download its workflow. Commit it through normal review at `.github/workflows/commitkin-compatibility.yml` on each selected consumer’s default branch. It downloads the Go executable from your Commitkin installation, checks its pinned SHA-256 digest, and runs `commitkin ci`. A consumer that committed the workflow before multi-ecosystem support must download it again and move any customized values from the older `CK_*` settings to the matching `COMMITKIN_<ECOSYSTEM>_*` names, for example `CK_IMAGE` to `COMMITKIN_RUBYGEMS_IMAGE`.
4. For npm, Python, PHP, Go or Rust setup, follow the ecosystem instructions below. For Ruby, set `COMMITKIN_RUBYGEMS_IMAGE` to the consumer’s Linux Ruby image. The default preparation installs dependencies from the trusted consumer snapshot once, before the producer code is available. For private dependencies, supply a test image with the locked bundle installed and set `COMMITKIN_RUBYGEMS_PREPARED: "true"`. Use a customer-owned registry login step before the runner for private images. Credentials must stay out of image layers and test containers.
5. For Ruby apps whose Rails tests use PostgreSQL, set `COMMITKIN_RUBYGEMS_POSTGRES` to the PostgreSQL image and `COMMITKIN_RUBYGEMS_SETUP` to the application’s test database preparation command, for example `bundle exec rails db:prepare`. Every ecosystem’s settings carry its prefix, such as `COMMITKIN_NPM_POSTGRES` and `COMMITKIN_NPM_SETUP`. Each attempt gets its own database and internal-only Docker network. With no database configured, tests run with networking disabled. Commands needing external services require local equivalents in the test image.
6. Enter the existing command and choose **Verify command**. For Ruby, that might be `bundle exec rspec spec/billing`, `bin/rails test test/models`, or `bundle exec rake test`. The ecosystem sections below give other examples. Commitkin enables the consumer after the app’s package manager selects the current packaged build and a nonempty suite passes. Setup failures show the cause and link to the consumer workflow, and the page updates when the workflow reports. Reverify after editing the command. **Stop testing this app** removes it from future checks.

The reviewed workflow owns the build environment. Each ecosystem’s build setup, such as `COMMITKIN_NPM_BUILD_SETUP` or `COMMITKIN_RUBYGEMS_BUILD_SETUP`, runs inside the isolated producer build. For Ruby, it can generate files needed by the gemspec, and the two test bundles use the same packaged-gem override, preserve the consumer’s declared version requirements, and compare all other resolved specs. Each Ruby arm verifies Bundler’s selected gem directory and cached archive digest. Unresolvable versions, missing native tools, unavailable package caches, missing workflows, and timeouts produce incomplete evidence. The runner reports which step failed, such as an unavailable image or a failed package build, and the consumer's team sees the cause next to the workflow logs. A job has 90 minutes, and a runner that stops sending heartbeats for five minutes is marked lost.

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

The downloaded workflow sets `COMMITKIN_GO_IMAGE` to `golang:1.27.4-bookworm`. Preparation downloads the trusted consumer’s dependencies and verifies its committed checksums. Both producer revisions are packaged offline using the Go module ZIP rules. Each attempt extracts its ZIP into a fresh directory, adds a temporary local replacement, and verifies the selected copy against the ZIP. Commitkin compares the other selected modules and their checksums across attempts. A repeated downstream compiler error can establish a regression when the baseline passed. Missing dependencies, unconfirmed build errors and changes to other dependencies give an incomplete result.

Use a standalone module outside `go.work` membership, with module resolution enabled and a published target dependency. An active vendor directory or an existing replacement for the target prevents verification. For private dependencies, populate `/opt/commitkin/go-mod` in a credential-free image with the consumer dependencies. Cache the helper’s pinned `golang.org/x/mod` dependency separately under `/opt/commitkin/go-helper-mod`, then set `COMMITKIN_GO_PREPARED` to `true`. Use Go 1.26 or later, which the runner helper’s `golang.org/x/mod` dependency requires. Toolchain downloads are disabled. The optional `COMMITKIN_GO_SETUP`, `COMMITKIN_GO_BUILD_SETUP` and `COMMITKIN_GO_POSTGRES` settings apply only to Go runs.

### Configure a Rust consumer

Select a root or nested standalone Cargo package with a committed lockfile and one checksummed crates.io copy of the target. Shared workspaces, existing overrides of the target, multiple locked copies, and Git or path targets appear with a setup explanation. External enrollment uses the exact lockfile the app owner approved.

Verify the app’s existing command, for example `cargo test`, `cargo test --lib --features payments`, or `cargo test --test checkout calculates_total -- --exact`. Standard unit and integration tests supply named pass and failure evidence. An ignored-only selection, an inactive target dependency, or a custom harness that cannot be verified gives an incomplete result.

The downloaded workflow sets `COMMITKIN_RUST_IMAGE: rust:1.100.1-bookworm`. Custom images need Rust, Cargo, tar and Python 3.11 or later. Commitkin fetches the trusted app’s dependencies with `cargo fetch --locked`, builds a distributable crate for each revision offline, and applies a temporary crates.io patch to a disposable copy of the downstream checkout. Cargo must select the extracted artifact at its declared version. Comparison checks the other resolved packages, sources, checksums, features and dependency relationships. After selection, testing uses Cargo’s frozen mode. The app’s committed lockfile stays intact.

Use `COMMITKIN_RUST_PREPARED` for an image with the locked dependencies in `/opt/commitkin/cargo`. `COMMITKIN_RUST_BUILD_SETUP` and `COMMITKIN_RUST_SETUP` run offline in the producer and consumer respectively. Set `COMMITKIN_RUST_POSTGRES` when the app needs its own database.

## Connect independently owned repositories

Either side can start in **Enrollments**. An app maintainer chooses **Request testing for a public package**, selects their app, enters the public producer as `owner/repository`, selects a lockfile, and shares the enrollment link. A package maintainer chooses **Invite a consumer** on the package page and invites a named public repository or a GitHub owner who chooses their own private repository. Sign in as the personal owner or an active organization admin. Install the app on the relevant repository and register the producer package before approving. Both sides can disconnect from the enrollment page.

After both approvals, the enrollment page links to the matched consumer, where the app maintainer reviews the workflow and verifies the command. The consumer supplies the Actions allocation. Its private repository name, revision, command, failure text, and logs are visible only to its team. The producer sees the owner at enrollment. The separate **Commitkin / opted-in consumers** check lists public runs and counts private apps by verdict. If only one private app participates, the producer may infer its result. Completed advisory checks are neutral, including confirmed regressions.

Fork tests are off by default. Consumers may allow them at enrollment. A producer admin must then open the check details and approve the exact base and head revision. Each new revision requires approval. A visibility change requires renewed app consent, and transfers require fresh enrollment.

## Read a PR check

Commitkin automatically checks open, non-draft, same-repository PRs into the library’s default branch. The producer’s normal CI continues to run independently. Opening a PR or updating either side schedules a comparison. A conflicting or unavailable merge, a stale dispatch, or absence of verified coverage cannot produce a successful check.

| Finding | GitHub Check | Meaning |
|---|---|---|
| No new regression | Success | Every verified app's selected test command ran and passed on the parent and proposed merge. |
| New regression | Failure | The parent passed. The candidate produced the same test failure or confirmed downstream compiler diagnostic twice. |
| Baseline failure or changed failure | Neutral if there is no confirmed regression | The parent also failed, so the result does not establish a new break. |
| Flaky, incomplete, or no coverage | Neutral if there is no confirmed regression | The attempts disagreed, setup failed, inputs changed, or the command did not produce a test result. |
| Superseded | Cancelled | A newer revision, closed PR, or change to eligibility replaced this comparison. |

A Success means no regression was found in the apps that ran. It is not a guarantee that the change is safe. The check does not cover apps without a verified test command, public projects that have not opted in, behavior the selected tests don't assert, the parts of an app a narrow command skips (for example a single `-run` filter), or performance and runtime-only paths. Success and Neutral summaries give the number of verified apps tested and the number of apps in your installation that use the package but were not tested. The opted-in consumers check notes that it covers opted-in apps only.

The public check contains a generic summary with counts but no repository names. Its details page verifies the viewer’s GitHub access and shows only visible consumer repositories, their test commands, and their evidence. Full logs live in the consumer’s Actions run. An agent can inspect the standard GitHub Check. Branch protection is an organization decision.

## Check a working tree locally

On macOS and Linux, `curl -fsSL https://app.commitkin.com/install.sh | sh` installs the latest public CLI in `~/.local/bin` after verifying its SHA-256 checksum. Run it again to upgrade. For a self-hosted installation, download the matching binary from its **CLI** page, verify the displayed digest, and put it on your PATH as `commitkin`. The machine needs Git 2.38 or later, Docker with Linux containers, and Git credentials that can fetch the repositories. The package toolchain runs inside Docker.

Choose **Create token** on the CLI page. Set `COMMITKIN_TOKEN` in your shell or agent's secret store. Replacing or revoking it takes effect on the next discovery request. Set `COMMITKIN_URL` to your installation's HTTPS origin if you self-host.

```sh
commitkin check
commitkin check --consumer acme/billing-app
commitkin check --json
```

Run these from the package checkout. Commitkin looks up its GitHub origin, obtains enabled test commands visible to your account, and fetches each consumer once with your own Git credentials. For each command it compares the producer's remote default branch against a temporary merge of your working tree, including non-ignored new files. Both builds run against the same consumer revision. Local code and results stay on your machine.

The local runner reads literal `COMMITKIN_<ECOSYSTEM>_*` settings from the consumer's reviewed Commitkin workflow. A custom Actions step, an expression needed for setup, or an unavailable private image can make that consumer CI only. Docker uses its local Linux architecture by default. On an ARM machine, set `DOCKER_DEFAULT_PLATFORM=linux/amd64` to match the generated GitHub Actions workflow. A local pass covers the listed suites. The official PR check runs separately in GitHub Actions.

With `--json`, stdout contains a single versioned result with the base commit, candidate tree, consumer revisions, verdicts, and failure details. Progress and test logs go to stderr. Exit status 0 means all selected checks passed, 1 means at least one confirmed regression, and 2 means coverage was empty or inconclusive.

## Verify and deploy

Run the Go and Rails suites, browser tests, the npm, Python and Rust Docker tests, and all six acceptance replays. The replay exercises the packaged local command and the hosted command using frozen GitHub inputs, runs the consumer tests in Docker, and checks the reported evidence with Rails.

```sh
mise exec -- go -C runner test -race ./...
mise exec -- bin/rails test
mise exec -- bin/rails test:system
COMMITKIN_NPM_DOCKER=1 mise exec -- go -C runner test -run TestNpmFrameworksInDocker -timeout 15m
COMMITKIN_PYTHON_DOCKER=1 mise exec -- go -C runner test -run TestPythonFrameworksInDocker -timeout 15m
COMMITKIN_RUST_DOCKER=1 mise exec -- go -C runner test -run TestRustCargoInDocker -timeout 15m
mise exec -- python3 script/compatibility/npm_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/python_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/php_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/go_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/rust_acceptance.py --cache tmp/downstream-acceptance
mise exec -- python3 script/compatibility/acceptance.py --cache tmp/downstream-acceptance
```

The Ruby replay builds a `linux/amd64` image to match GitHub Actions runners. On Apple silicon, add `--platform linux/arm64` to `acceptance.py` for a faster native run. Its frozen image uses Ruby 3.2.5 on purpose: that was the current release when the incident happened, so the historical gems resolve as they did then.

For local development, `mise exec -- bin/build-runner` builds all four platforms and their checksum manifest. `mise exec -- bin/install-runner` installs them in the application's persistent storage. `bin/setup` runs both steps. Production builds the artifacts in a separate Docker build stage and adds each new digest to the installation's storage volume on startup.

To release the public CLI, set `runner/VERSION` to the new stable version and push the matching `vX.Y.Z` tag on the reviewed commit. The release workflow tests the installer, then publishes four binaries and `checksums.txt` to GitHub Releases. Deployment builds continue to supply the digest-pinned runner for each installation.

The PHP replay runs Guzzle 7.9.2’s original `testAddsTransferEncodingWhenNoContentLength` against guzzlehttp/psr7 2.7.0. The fixture supplies a lockfile and restores the upstream test excluded from the Guzzle distribution archive. The control changes a comment. The regression removes `Utils::streamFor()`.

The Rust replay runs serde_json 1.0.145’s original `test_write_u64` integration test against packaged itoa 1.0.15. Its replay lockfile pins that dependency. A comment-only edit passes and removing `Buffer::format` produces a repeatable compiler error in serde_json.

The Go replay runs Commitkin’s own workflow-settings test against the YAML v3 module. A comment-only change passes. Removing the exported `Unmarshal` function produces the same downstream compiler diagnostic on two fresh candidate attempts.

The Python replay builds HTTPX 0.27.2 and 0.28.0 and runs Starlette 0.36.3’s original TestClient test against each. The earlier release passes. The change removes the `app` constructor argument and causes a repeatable failure.

The npm replay runs wrap-ansi 10.0.2’s existing Node tests against the parent and proposed change that added underline styles to ansi-styles. Both revisions pass. Its frozen lockfile contains the runtime and test dependencies used by that suite.

The expected Ruby result across three changes and three downstream consumers is one new regression in Active Support 7.0.8.4 on concurrent-ruby PR 1062. Active Support 7.1.3.4, i18n, and both control changes pass. [Pinned replay inputs](script/compatibility/manifest.json) · [Upstream change](https://github.com/ruby-concurrency/concurrent-ruby/pull/1062)

### Deploy from a clean checkout

Install the repository's Ruby version and bundle, Docker with Buildx, and the Doppler CLI. The deploying computer needs SSH access to `root@128.140.123.211` and read access to the Commitkin workplace's `commitkin/prd`. Verify the server's SSH fingerprint. From the checkout:

```sh
mise install
mise exec -- bundle install
doppler login --scope "$PWD"
mise exec -- bin/kamal deploy
```

With mise activated, the deployment command is `bin/kamal deploy`. A scoped Doppler login selects the workplace when a computer belongs to multiple workplaces. The deployment explicitly selects the project and config. Kamal builds the runner and precompiles assets without secrets, then supplies the web role (Puma and Solid Queue) with the session signing secret, three Active Record Encryption values, PostgreSQL password and GitHub App credentials. The database accessory receives only the existing PostgreSQL password. The GitHub private key is stored as strict, single-line Base64 of the full PEM, including its final newline. Secrets are literal values in Doppler. Keep them out of command arguments and shell traces.

To enable optional AppSignal monitoring, store `APPSIGNAL_PUSH_API_KEY` in `commitkin/prd` and enable its entries in `.kamal/secrets` and `config/deploy.yml`. The post-deploy hook checks `https://app.commitkin.com/up` and the GitHub sign-in form. The same proxy serves the marketing homepage at `www.commitkin.com` and redirects the bare domain there.

For a rollback across the credentials cutover, use a separate checkout of `830d355aa5b6ab88a37c24a04a780e789a1e6d58`, its locked bundle, and its original mode-0600 `config/master.key`. The provisioning computer retains that checkout under `~/.local/share/commitkin/recovery/830d355/checkout`. Run `mise exec -- bin/kamal rollback 830d355aa5b6ab88a37c24a04a780e789a1e6d58` there while the matching container is retained. If pruned, deploy that checkout with the original image or rebuild it. Leave the database accessory and persistent volumes in place. Confirm sign-in, encrypted-token access and queue operation. A restricted pre-cutover cluster dump is under `/var/backups/commitkin/` on the host.

Register the GitHub App with its OAuth callback at `/auth/github/callback` and its webhook at `/webhooks/github` on `app.commitkin.com`. The app can start with zero enrolled repositories. Follow **Connect a library** when you’re ready to register the first package. Commitkin learns about installations from webhooks. If deliveries were missed, for example while the app was down for longer than GitHub retries, run `bin/kamal app exec bin/rails commitkin:github:sync` to re-read every installation and its repositories.

[rails-query-command](https://github.com/lazaronixon/rails-query-command) backports Rails 8.2's `bin/rails query`, which runs read-only queries in any environment and prints JSON:

```sh
mise exec -- bin/rails query "Library.count"
mise exec -- bin/rails query "Repository.order(created_at: :desc).limit(5)" | jq
mise exec -- bin/rails query --sql "SELECT id, name FROM libraries LIMIT 5"
mise exec -- bin/rails query schema               # tables; `schema repositories` for columns, indexes, associations
mise exec -- bin/rails query models
RAILS_ENV=test mise exec -- bin/rails query schema
```

Queries run inside `while_preventing_writes`, which rejects a statement by its leading keyword only. A multi-statement string such as `SELECT 1; DELETE FROM libraries; SELECT 1` or a data-modifying `WITH` query still writes, even with `--sql`. Expressions are evaluated as Ruby, so nothing stops arbitrary code. Query production with `mise exec -- bin/kamal query`, which runs the command in the live container with `PGOPTIONS` starting every Postgres transaction read-only. That stops accidental writes, but a query can still `SET transaction_read_only = off`, so only a read-only database role makes it safe against a hostile query. Kamal prints only the JSON on success. On failure, it reports an `SSHKit::Command::Failed` error with the JSON in its `docker stderr` line, and stdout stays empty. Kamal passes the arguments through the remote shell, so quote an expression twice: `mise exec -- bin/kamal query "'Library.count'" | jq`. Remove the gem when upgrading to Rails 8.2, which includes the command.
