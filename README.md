# Commitkin

Commitkin tests pull requests for npm packages, Python distributions, PHP Composer packages, Go modules, Rust crates and Ruby gems against the apps that use them. It finds consumers in your organization’s lockfiles and lets independently owned public or private apps opt in to public packages. Each app runs its existing tests in its own GitHub Actions account.

[Sign in to Commitkin](https://app.commitkin.com/session/new), register a package, and verify the test command in a consuming app to run your first check. Each package's page shows which apps use it and which have verified test commands. The PR check distinguishes a reproducible new break from an existing failure, a flaky test, or incomplete coverage. [Setup and check results](DOCS.md)

Install the CLI on macOS or Linux:

```sh
curl -fsSL https://app.commitkin.com/install.sh | sh
```

Run `commitkin check` from a package checkout to test uncommitted edits against verified consumers. [Configure and run the CLI](DOCS.md#check-a-working-tree-locally)

For a failed PR check, run `commitkin investigate` from the PR branch or copy the command from the check. The CLI returns JSON by default. Add `--human` for a readable summary. [Install the investigation skill](DOCS.md#investigate-a-failed-check) to have your coding agent trace the failure and verify a proposed fix locally.

## Local development

Install mise, PostgreSQL 18 and Git. On macOS, `brew bundle install` installs the system dependencies. Start PostgreSQL with a local user that can create databases. Install Firefox for the browser tests and Docker for running downstream checks.

```sh
mise install
mise exec -- npm install -g portless@0.19.0
mise exec -- bundle install
mise exec -- bin/setup --skip-server
mise exec -- bin/rails test
mise exec -- bin/dev
```

Setup builds the CLI for Linux and macOS, installs the binaries for download, and prepares the local databases. To explore the demo packages, consumers, enrollments and runs, run `mise exec -- bin/rails db:seed`. Open `/session/new` at the local URL printed by the server, choose **Sign in as demo**, and select **Sign In** with the prefilled login. The demo works without GitHub credentials.

## Example

A change to `rails_worktree` broke Commitkin’s sign-in test. [See the passing baseline, confirmed regression, and passing revert.](https://github.com/justinko/rails_worktree/pull/1)

Suppose your organization owns a `pricing` gem and a Rails application that lists it in its lockfile. Register the gem, add the generated workflow to the app, and verify its existing pricing test command. When a gem PR changes how discounts are rounded, Commitkin runs those tests against both packaged versions at the same app revision. A passing baseline followed by the same failure twice on the candidate produces a failing GitHub Check. Independent projects can use **Enrollments → Request testing for a public package** or **Invite a consumer**. Both maintainers approve. Their separate advisory check names public apps and reports private apps only as counts, such as **1 private app · New regression**. Only the private app’s team sees its repository, command, and logs.

## GitHub App

Install the Commitkin GitHub App on the repositories you want to check. It reads repository metadata, contents, pull requests and organization membership, and uses write access to Actions and Checks to run tests and report results. Customer code runs on the consumer’s GitHub Actions runners.

## Worktrees

Run `mise exec -- bin/worktree` in a linked checkout to set it up and start Rails. Each checkout gets its own session cookies, Portless URL, development databases (primary, queue and cable) and test database. Keep them on one local PostgreSQL cluster. Setup and cleanup need access to the `postgres` database and permission to read `pg_control_system()`.

**Background jobs** run automatically with `bin/dev` in the main checkout. Linked worktrees start the web server alone so idle previews don't keep polling PostgreSQL. Jobs stay queued until you run `mise exec -- bin/jobs` in another terminal in the same checkout. Stop it when finished. To start the web server and workers together, use `SOLID_QUEUE_IN_PUMA=1 mise exec -- bin/dev` instead. Restart existing previews after updating to pick up this change.

**Existing worktrees** need one setup run with the upgraded gem and `prune: true` before removal. Run `mise exec -- bin/worktree --skip-server` in each linked checkout against its original cluster. This records the cluster and roles without starting the server. Running `bin/setup` directly or repeating a completed agent hook skips registration.

- **Planned removal** — Stop the checkout’s server, workers and database clients. Orca’s archive hook runs `bin/worktree archive`. For manual removal, run `mise exec -- bin/worktree archive` inside the linked checkout first. It drops the checkout’s databases, including parallel test databases, and leaves the files in place.
- **Skipped archive hook** — The next linked worktree setup automatically prunes registered databases once the old checkout is absent from both Git and disk. To clean up immediately, run `mise exec -- bin/worktree prune` from any checkout of the same clone.
- **Recovery** — Check `git worktree list --porcelain`, close open connections and verify the original cluster before retrying. Preserve `commitkin-worktrees.json` and the `commitkin-instance` markers in Git’s directories. Databases without a verified registration need manual review, including checkouts removed before setup recorded their cluster.

## Tests

```sh
mise exec -- go -C runner test -race ./...
mise exec -- bin/rails test
mise exec -- bin/rails test:system
mise exec -- bin/rubocop
mise exec -- bin/brakeman --quiet --no-pager
```

Run the [historical acceptance test](DOCS.md#verification) to exercise package builds and real downstream tests in Docker. UI pull requests use the repository’s [PR media workflow](.agents/skills/pr-media/SKILL.md).


## Contributing

Fork the repository, create a branch from `master`, and open a pull request describing the change and how you tested it. CI runs the Rails, browser, Go, and static checks. See [AGENTS.md](AGENTS.md) for project conventions. For a security issue, use [private vulnerability reporting](https://github.com/commitkin/commitkin/security/advisories/new).

Commitkin is [MIT licensed](LICENSE). Bundled fonts and icons have [separate notices](licenses/README.md).
