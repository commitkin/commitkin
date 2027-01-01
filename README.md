# Commitkin

**Your tests pass. What about theirs?**

Commitkin runs the existing tests of connected apps with and without your package change. See which tests or builds start failing before you merge a pull request, or check your edits locally before you push.

- **Check compatibility.** Commitkin reads lockfiles to find apps that use your package. See the failing test, exact revisions and gaps in coverage. [Explore historical regressions](https://www.commitkin.com/findings).
- **Review a PR with your agent.** [Connect to the MCP server](https://www.commitkin.com/mcp-server) and ask which apps passed on the base branch and failed on the proposed merge.
- **Test a release.** [Try a dependency upgrade across local apps](DOCS.md#check-a-release-across-applications). In the [Rack example](DOCS.md#try-the-ruby-rack-example), the test still passes but the exported order ID goes missing.
- **Verify a fix.** Check a human or Codex repair against the original tests and an independent workflow check. [Compare migration guides](DOCS.md#compare-migration-guides-across-a-release) on the same confirmed failures with each app owner’s permission.

Commitkin is free and open source. It supports npm packages, Python distributions, PHP Composer packages, Go modules, Rust crates and Ruby gems. You can build the local migration preview from source and try it without a Commitkin account.

## Get started

[Run downstream tests without an account](docs/reusable-downstream.md) for npm (including TypeScript), Python, Go, Rust or Ruby. A consumer can offer existing tests to several producers in one `.commitkin.yml`. Each producer supplies the compute.

For connected checks on pull requests, follow these steps.

1. [Sign in](https://app.commitkin.com/session/new), [register your package](DOCS.md#connect-a-library) and connect a downstream app. For public packages, [independently owned apps can opt in](DOCS.md#connect-independently-owned-repositories) to a separate advisory check with both maintainers’ approval.
2. Review the generated workflow in the app and verify its existing test command. The [PR check](DOCS.md#read-a-pr-check) uses the app’s own GitHub Actions minutes. Commitkin runs each side once by default. If the baseline passes and the proposed merge fails a test or downstream compilation with stable dependencies, the check reports a regression.

## Connect an agent with MCP

[Set up Codex or Claude Code](DOCS.md#connect-an-agent-with-mcp) to search public Findings without signing in. For connected repositories, approve read access in your browser. Your agent can check which apps have verified test commands and read existing PR results. Failure excerpts require separate consent.

## Check edits with the CLI

Install the latest CLI on macOS or Linux.

```sh
curl -fsSL https://app.commitkin.com/install.sh | sh
```

Run `commitkin login` and enter the code from your terminal in the browser. Approve the device to save a read-only login in your system keyring.

See [CLI sign-in](DOCS.md#sign-in-to-the-cli) for SSH and device revocation.

From your package checkout, choose a command.

| Task | JSON (default) | Terminal summary |
| --- | --- | --- |
| [Discover available downstream suites and setup gaps before editing](DOCS.md#discover-downstream-tests-before-editing) | `commitkin consumers` | `commitkin consumers --human` |
| [Test uncommitted changes in Docker](DOCS.md#check-a-working-tree-locally) | `commitkin check` | `commitkin check --human` |
| [Read the current PR’s evidence](DOCS.md#investigate-a-failed-check) | `commitkin investigate` | `commitkin investigate --human` |

### Install the CLI skill for your agent

[Install the `commitkin-check` skill](DOCS.md#give-your-agent-the-skill) for Codex, Claude Code or Cursor. It also handles questions about failed PRs.

Use `commitkin consumers` for discovery alone. `commitkin check` already includes discovery. Ask “Check my edits against the downstream apps. Which tests failed and what couldn’t run?”

## Investigate a regression

The GitHub check shows the results. For more detail, copy its `commitkin investigate` command to retrieve the recorded failures, revisions and workflow links without rerunning tests.

In the [Rails Action Cable investigation](https://www.commitkin.com/findings/websocket-driver-actioncable#investigation), a change in websocket-driver exposed two missing headers in a mock request. Updating the Rails fixture restored the selected test locally. The driver needed no change for that case. [Explore the historical findings](https://www.commitkin.com/findings).

You can optionally [verify a package or app patch](DOCS.md#reproduce-and-verify-a-patch) in disposable Docker containers without editing your checkout. You provide the compute and any AI subscription. Compatibility checks and investigations send no code to AI providers. Local results leave the GitHub check unchanged.

## Verify a migration

Can a human or Codex upgrade an existing app without changing what it does? The [local migration preview](DOCS.md#verify-a-migration) runs selected npm (Vitest), Python (pytest), PHP (PHPUnit), Go (`go test`), Rust (Cargo integration) or Ruby (Minitest) tests and an independent workflow check against the original app, the dependency upgrade alone and each submitted change. Inspect the differences in a private HTML report. Try the JobSync, Click, Monolog, godotenv, unicode-width and Rack examples from source without a Commitkin account. Only an explicitly authorized Codex run shares inputs with an AI provider.

Use `commitkin migrate run --upgrade-only` with a prepared scenario to test the dependency change alone. [Check a release across applications](DOCS.md#check-a-release-across-applications) to see which workflows changed and which apps still need setup. For npm and Ruby, you can inspect version constraints even before preparing a target lockfile.

With authorization for every selected app, [compare migration guides across a release](DOCS.md#compare-migration-guides-across-a-release). Commitkin runs Codex only for confirmed upgrade failures and verifies each repair against the original tests and protected workflows. The release verdict still describes the upgrade alone.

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

### MCP availability

For a public-only rollout, run the migrations and set `MCP_CONNECTED=false` in the web environment. Restart with `MCP_CONNECTED=true` (the default) to enable signed-in discovery, investigations and OAuth. Existing connections can still be revoked when signed-in tools are disabled.

## Example

A change to `rails_worktree` broke Commitkin’s sign-in test. [See the passing baseline, confirmed regression, and passing revert.](https://github.com/justinko/rails_worktree/pull/1)

Suppose your organization owns a `pricing` gem and a Rails application that lists it in its lockfile. Register the gem, add the generated workflow to the app, and verify its existing pricing test command. When a gem PR changes how discounts are rounded, Commitkin runs those tests against both packaged versions at the same app revision. A passing baseline followed by a recognized candidate failure produces a failing GitHub Check. Independent projects can use **Enrollments → Request testing for a public package** or **Invite a consumer**. Both maintainers approve. Their separate advisory check names public apps and reports private apps only as counts, such as **1 private app · New regression**. Only the private app’s team sees its repository, command, and logs.

## GitHub App

Install the Commitkin GitHub App on the repositories you want to check. It reads repository metadata, contents, pull requests and organization membership, and uses write access to Actions and Checks to run tests and report results. Customer code runs on the consumer’s GitHub Actions runners.

## Worktrees

[Railtree](https://github.com/justinko/railtree) isolates local Rails state by checkout path.

Run `mise exec -- bin/worktree` in a linked checkout to set it up and start Rails. Each checkout gets its own session cookies, Portless URL, development databases (primary, queue and cable) and test database. Keep them on one local PostgreSQL cluster. Setup and cleanup need access to the `postgres` database and permission to read `pg_control_system()`.

**Background jobs** run automatically with `bin/dev` in the main checkout. Linked worktrees start the web server alone so idle previews don't keep polling PostgreSQL. Jobs stay queued until you run `mise exec -- bin/jobs` in another terminal in the same checkout. Stop it when finished. To start the web server and workers together, use `SOLID_QUEUE_IN_PUMA=1 mise exec -- bin/dev` instead. Restart existing previews after updating to pick up this change.

Railtree prefixes Active Job queues by checkout and environment. Development workers
listen to all queues in their own checkout’s isolated queue database. Restart the web
server and workers together after upgrading.

Use `config/railtree.yml` for worktree settings. Database cloning is disabled.

Keep the database names in `config/database.yml` static. Railtree adds the checkout identity
during development and test boot. `mise exec -- bin/dev` runs `bin/worktree server`
without setup. For example, `mise exec -- bin/dev --binding 127.0.0.1` forwards the binding
to Rails. Railtree keeps the server in development and Portless assigns the port.
The first agent hook after upgrading may repeat setup because Railtree uses a new setup marker.

**Existing worktrees.** Railtree 1.0 shortens the checkout slug from 12 to 8 characters.
Database names, URLs and cookie names may change. Before starting an upgraded checkout,
stop its server and workers, run `mise exec -- bin/worktree info` and compare the reported
identity and database names with your existing data. Use a fresh path if ownership is
unclear. Railtree does not migrate old databases or registrations.

Run `mise exec -- bin/worktree setup` in the linked checkout against its original local
PostgreSQL cluster to record ownership. Railtree discovers development roles from
`config/database.yml`. Check isolation with `mise exec -- bin/worktree doctor` and preview
cleanup with `mise exec -- bin/worktree prune --dry-run`. Preserve the Git registry and
checkout markers. Review unregistered databases manually.

- **Planned removal** — Orca’s archive hook runs `bin/worktree archive --force` to disconnect active sessions on verified databases after safety checks pass. For manual removal, stop the checkout’s server, workers and database clients and run `mise exec -- bin/worktree archive` inside the linked checkout first (or pass `--force` if a client is still connected). It drops the checkout’s databases, including parallel test databases, and leaves the files in place.
- **Skipped archive hook** — The next linked worktree setup automatically prunes registered databases once the old checkout is absent from both Git and disk. To clean up immediately, run `mise exec -- bin/worktree prune` from any checkout of the same clone.
- **Recovery** — Check `git worktree list --porcelain`, close open connections and verify the original cluster before retrying. Databases without a verified registration need manual review, including checkouts removed before setup recorded their cluster.

## AppSignal monitoring

Both uptime monitors run every minute from four regions. The AppSignal Rails integration already excludes `Rails::HealthController#show` (`/up`) from APM. Commitkin adds two exclusions for successful operations.

- `Uptime#homepage` covers successful AppSignalBot GETs to `https://www.commitkin.com/` with no query string. Other homepage requests keep their usual action.
- `Maintenance#success` covers successful queued runs of `ExpireExecutionsJob` and `ResumeErasuresJob` every five minutes and `RetryStaleWebhooksJob` every ten minutes. The erasure and webhook jobs they enqueue remain monitored.

[AppSignal ignores errors on excluded actions](https://docs.appsignal.com/guides/filter-data/ignore-actions), so raised exceptions and `Rails.error` reports must keep the original action. Custom metrics, logs, browser monitoring and uptime alerts stay enabled.

In the 24 hours ending December 19, 2026 at 15:00 UTC, production recorded 7,056 APM requests. At that rate, filtering 5,760 successful homepage checks and 720 maintenance runs per day saves about **194,400 requests over 30 days**, leaving **17,280**. The seven days ending at the same time included heavier discovery and broadcast activity. About 36,200 requests would have remained in that week alone. Compare AppSignal's `site_throughput` with the 30,000 monthly allowance and use `transaction_duration` counts by namespace and action to investigate spikes.

## Tests

```sh
mise exec -- go -C runner test -race ./...
mise exec -- bin/rails test
mise exec -- bin/rails test:system
mise exec -- bin/rubocop
mise exec -- bin/brakeman --quiet --no-pager
```

After editing `.agents/skills/commitkin-check/SKILL.md`, run `mise exec -- go -C runner generate assets.go` and include the refreshed Markdown in `runner/assets/`. The Go tests compare the installed skill with its source.

For the local release report, run `COMMITKIN_RELEASE=1 mise exec -- go -C runner test -run '^TestRelease(Repair)?Docker$' -count=1`. It needs Docker and registry access and checks npm version ranges, a mixed Rack release and a simulated Nokogiri version change. A deterministic Codex stand-in exercises paired repairs without sending code to an AI provider.

Run the [historical acceptance test](DOCS.md#verification) to exercise package builds and real downstream tests in Docker. UI pull requests use the repository’s [PR media workflow](docs/pr-media.md).

## Product analytics

See [Web analytics and onboarding totals](ANALYTICS.md) for the weekly digest, event definitions, referral tags, opt-out limits and read-only rollout checks.

## Contributing

Fork the repository, create a branch from `master`, and open a pull request describing the change and how you tested it. CI runs the Rails, browser, Go, and static checks. See [AGENTS.md](AGENTS.md) for project conventions. For a security issue, use [private vulnerability reporting](https://github.com/commitkin/commitkin/security/advisories/new).

Commitkin is [MIT licensed](LICENSE). Bundled fonts and icons have [separate notices](licenses/README.md).
