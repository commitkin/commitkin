# Downstream compatibility checks

Commitkin runs a consumer’s existing Ruby tests twice for a Ruby library PR. The first run uses a gem built from the current target branch. The second uses the proposed merge. The GitHub Check belongs to the PR head for same-repository branches. Fork advisories use GitHub’s test merge commit in the producer repository once that commit is available. The comparison freezes the consumer source and test runtime so the result can be attributed to the gem change.

## Connect a library

1. Sign in with GitHub and install the Commitkin GitHub App on the organization’s producer and consumer repositories. An active organization admin chooses **Gems → Register a gem** and enters the producer repository, the gem’s published name, and its gemspec path.
2. Open the gem's page. A setup checklist shows what is left to do. Commitkin reads default-branch lockfiles in installed repositories and lists the resolved version, lockfile path, and direct or transitive relationship. A committed `Gemfile.lock` and sibling `Gemfile` are required. Nested application directories are supported. An installation or default-branch push updates the inventory.
3. Open a consumer and download its workflow. Commit it through normal review at `.github/workflows/commitkin-compatibility.yml` on each selected consumer’s default branch. It downloads the Go executable from your Commitkin installation, checks its pinned SHA-256 digest, and runs `commitkin ci`. Review and commit a newly downloaded workflow to upgrade. Each Go release remains available at its pinned URL.
4. Set `CK_IMAGE` to the consumer’s Linux Ruby image. The default preparation installs dependencies from the trusted consumer snapshot once, before the producer code is available. For private dependencies, supply a test image with the locked bundle installed and set `CK_PREPARED: "true"`. Use a customer-owned registry login step before the runner for private images. Credentials must stay out of image layers and test containers.
5. For Rails tests with PostgreSQL, set `CK_POSTGRES` to the PostgreSQL image and `CK_SETUP` to the application’s test database preparation command, for example `bundle exec rails db:prepare`. Each attempt gets its own database and internal-only Docker network. With no database configured, tests run with networking disabled. Commands needing external services require local equivalents in the test image.
6. Enter the existing command, such as `bundle exec rspec spec/billing`, `bin/rails test test/models`, or `bundle exec rake test`, and choose **Verify command**. Commitkin enables the consumer after the current packaged gem is selected by Bundler and a nonempty suite passes. Setup failures show the cause and link to the consumer workflow, and the page updates when the workflow reports. Reverify after editing the command. **Stop testing this app** removes it from future checks.

The reviewed workflow owns the build environment. `CK_BUILD_SETUP` can generate files needed by the gemspec inside the isolated producer build. The two test bundles use the same packaged-gem override, preserve the consumer’s declared version requirements, and compare all other resolved specs. Each arm verifies Bundler’s selected gem directory and cached archive digest. Unresolvable versions, missing native tools, unavailable gem caches, missing workflows, and timeouts produce incomplete evidence. The runner reports which step failed, such as an unavailable image or a failed gem build, and the consumer's team sees the cause next to the workflow logs. A job has 90 minutes, and a runner that stops sending heartbeats for five minutes is marked lost.

## Connect independently owned repositories

Either side can start in **Enrollments**. An app maintainer chooses **Request testing for a public gem**, selects their app, enters the public producer as `owner/repository`, selects a lockfile, and shares the enrollment link. A gem maintainer chooses **Invite a consumer** on the gem's page and invites a named public repository or a GitHub owner who chooses their own private repository. Sign in as the personal owner or an active organization admin. Install the app on the relevant repository and register the producer gem before approving. Both sides can disconnect from the enrollment page.

After both approvals, the enrollment page links to the matched consumer, where the app maintainer reviews the workflow and verifies the command. The consumer supplies the Actions allocation. Its private repository name, revision, command, failure text, and logs are visible only to its team. The producer sees the owner at enrollment. The separate **Commitkin / opted-in consumers** check lists public runs and counts private apps by verdict. If only one private app participates, the producer may infer its result. Completed advisory checks are neutral, including confirmed regressions.

Fork tests are off by default. Consumers may allow them at enrollment. A producer admin must then open the check details and approve the exact base and head revision. Each new revision requires approval. A visibility change requires renewed app consent, and transfers require fresh enrollment.

## Read a PR check

Commitkin automatically checks open, non-draft, same-repository PRs into the library’s default branch. The producer’s normal CI continues to run independently. Opening a PR or updating either side schedules a comparison. A conflicting or unavailable merge, a stale dispatch, or absence of verified coverage cannot produce a successful check.

| Finding | GitHub Check | Meaning |
|---|---|---|
| All consumers pass | Success | Every selected suite ran and passed on the parent and proposed merge. |
| New regression | Failure | The parent passed. The candidate failed twice with the same test and cause. |
| Baseline failure or changed failure | Neutral if there is no confirmed regression | The parent also failed, so the result does not establish a new break. |
| Flaky, incomplete, or no coverage | Neutral if there is no confirmed regression | The attempts disagreed, setup failed, inputs changed, or the command did not produce a test result. |
| Superseded | Cancelled | A newer revision, closed PR, or change to eligibility replaced this comparison. |

The public check contains a generic summary. Its details page verifies the viewer’s GitHub access and shows only visible consumer repositories, their test commands, and their evidence. Full logs live in the consumer’s Actions run. An agent can inspect the standard GitHub Check. Branch protection is an organization decision.

## Check a working tree locally

From **CLI**, download the binary for your OS and CPU. Compare its SHA-256 digest with the one shown beside it, make it executable, and put it on your PATH as `commitkin`. The machine needs Git 2.38 or later, Docker with Linux containers, and Git credentials that can fetch the repositories. Ruby and Bundler run inside Docker.

Choose **Create token** on the CLI page. Set `COMMITKIN_TOKEN` in your shell or agent's secret store. Replacing or revoking it takes effect on the next discovery request. Set `COMMITKIN_URL` to your installation's HTTPS origin if you self-host.

```sh
commitkin check
commitkin check --consumer acme/billing-app
commitkin check --json
```

Run these from the gem checkout. Commitkin looks up its GitHub origin, obtains enabled test commands visible to your account, and fetches each consumer once with your own Git credentials. For each command it compares the producer's remote default branch against a temporary merge of your working tree, including non-ignored new files. Both builds run against the same consumer revision. Local code and results stay on your machine.

The local runner reads literal `CK_*` settings from the consumer's reviewed Commitkin workflow. A custom Actions step, an expression needed for setup, or an unavailable private image can make that consumer CI only. Docker uses its local Linux architecture by default. On an ARM machine, set `DOCKER_DEFAULT_PLATFORM=linux/amd64` to match the generated GitHub Actions workflow. A local pass covers the listed suites. The official PR check runs separately in GitHub Actions.

With `--json`, stdout contains a single versioned result with the base commit, candidate tree, consumer revisions, verdicts, and failure details. Progress and test logs go to stderr. Exit status 0 means all selected checks passed, 1 means at least one confirmed regression, and 2 means coverage was empty or inconclusive.

## Verify and deploy

Run the Go suite, Rails suite, browser test, and historical Ruby acceptance replay. The replay exercises the packaged local command and the hosted command using frozen GitHub inputs, runs the consumer tests in Docker, and checks the reported evidence with Rails.

```sh
mise exec -- go -C runner test -race ./...
mise exec -- bin/rails test
mise exec -- bin/rails test:system
mise exec -- python3 script/compatibility/acceptance.py --cache tmp/downstream-acceptance
```

The replay builds a `linux/amd64` image to match GitHub Actions runners. On Apple silicon, add `--platform linux/arm64` for a faster native run. Its frozen image uses Ruby 3.2.5 on purpose: that was the current release when the incident happened, so the historical gems resolve as they did then.

For local development, `mise exec -- bin/build-runner` builds all four platforms and their checksum manifest. `mise exec -- bin/install-runner` installs them in the application's persistent storage. `bin/setup` runs both steps. Production builds the artifacts in a separate Docker build stage and adds each new digest to the installation's storage volume on startup. Preserve that volume when deploying so pinned workflows can still download their release.

The expected result across three changes and three downstream consumers is one new regression in Active Support 7.0.8.4 on concurrent-ruby PR 1062. Active Support 7.1.3.4, i18n, and both control changes pass. [Pinned replay inputs](script/compatibility/manifest.json) · [Upstream change](https://github.com/ruby-concurrency/concurrent-ruby/pull/1062)

The server in `config/deploy.yml` serves the marketing homepage at `www.commitkin.com` and the application at `app.commitkin.com`. The bare domain `commitkin.com` permanently redirects to `www.commitkin.com`, preserving the path and query string. Secrets live in the shared Rails credentials (`config/credentials.yml.enc`), so a deployment needs only `config/master.key`. Kamal passes it to the app as `RAILS_MASTER_KEY` and reads the Postgres password from the credentials for the database accessory. Edit secrets with `bin/rails credentials:edit`. Do not add environment-specific credential files: they replace the shared file rather than merging with it. Error monitoring is optional: add `appsignal.push_api_key` to the credentials to enable AppSignal. Register the GitHub App with its OAuth callback at `/auth/github/callback` and its webhook at `/webhooks/github` on `app.commitkin.com`. The app can start with zero enrolled repositories. Follow **Connect a library** when you’re ready to register the first gem. Commitkin learns about installations from webhooks. If deliveries were missed, for example while the app was down for longer than GitHub retries, run `bin/kamal app exec bin/rails commitkin:github:sync` to re-read every installation and its repositories.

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
