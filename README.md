# Commitkin

Commitkin tests pull requests for Ruby gems, npm packages, Python distributions, Go modules, Rust crates and PHP Composer packages against the apps that use them. It finds consumers in your organization’s lockfiles and lets independently owned public or private apps opt in to public packages. Each app runs its existing tests in its own GitHub Actions account.

Register a package and verify the test command in a consuming app to run your first check. Each package's page shows which apps use it and which have verified test commands. The PR check distinguishes a reproducible new break from an existing failure, a flaky test, or incomplete coverage. [Setup, result interpretation, and deployment](DOCS.md)

Run `commitkin check` from a package checkout to test uncommitted edits against verified consumers. The CLI fetches the consumer repositories automatically and uses the same Go runner as the current GitHub Actions workflow. [Install and run the CLI](DOCS.md#check-a-working-tree-locally)

## Run it locally

Install mise, PostgreSQL 18 and Git. On macOS, `brew bundle install` installs the system dependencies. Start PostgreSQL with a local user that can create databases. Install Firefox for the browser tests and Docker for running downstream checks.

```sh
mise install
mise exec -- bundle install
mise exec -- bin/setup --skip-server
mise exec -- bin/rails test
mise exec -- bin/dev
```

Setup builds the CLI for Linux and macOS, installs the binaries for download, and prepares the local databases. To explore the demo gems, consumers, enrollments and runs, run `mise exec -- bin/rails db:seed`. Open `/session/new` at the local URL printed by the server, choose **Sign in as demo**, and select **Sign In** with the prefilled login. The demo works without GitHub credentials. Configure a GitHub App to sign in with GitHub and use real repositories.

## Example

Suppose your organization owns a `pricing` gem and a Rails application that lists it in its lockfile. Register the gem, add the generated workflow to the app, and verify its existing pricing test command. When a gem PR changes how discounts are rounded, Commitkin runs those tests against both packaged versions at the same app revision. A passing baseline followed by the same failure twice on the candidate produces a failing GitHub Check. Independent projects can use **Enrollments → Request testing for a public gem** or **Invite a consumer**. Both maintainers approve. Their separate advisory check names public apps and reports private apps only as counts, such as **1 private app · New regression**. Only the private app’s team sees its repository, command, and logs.

## GitHub App

Configure GitHub sign-in with callback `/auth/github/callback` and signed deliveries at `/webhooks/github`. Grant repository metadata, contents, and pull requests read access, Actions and Checks write access, and organization members read access to verify administrator privileges. Subscribe to installation and installation-repository updates, repository, push, pull request, workflow run, installation target, and GitHub App authorization events as applicable. Commitkin reads each user's installations and repositories live from GitHub, caching them for two minutes. Select only the producer and consumer repositories to be covered.

Each environment's app ID, client ID and slug live in `config/github_app.yml`. Its client secret, private key and webhook secret live in Rails credentials under `github_app.<environment>`, alongside the PostgreSQL, encryption and session secrets. Runner OIDC credentials and installation tokens stay outside the test containers. Customer code executes on the customer’s runners.

## Worktrees

Run `mise exec -- bin/worktree` for an isolated checkout. It provisions separate databases, session cookies, and a Portless URL. Use `bin/worktree --skip-server` for setup only. A linked worktree must use its own databases.

## Tests

```sh
mise exec -- go -C runner test -race ./...
mise exec -- bin/rails test
mise exec -- bin/rails test:system
mise exec -- bin/rubocop
mise exec -- bin/brakeman --quiet --no-pager
```

Run the [historical acceptance test](DOCS.md#verify-and-deploy) to exercise package builds and real downstream tests in Docker. UI pull requests use the repository’s [PR media workflow](.agents/skills/pr-media/SKILL.md).


## Contributing

Fork the repository, create a branch from `master`, and open a pull request describing the change and how you tested it. CI runs the Rails, browser, Go, and static checks. See [AGENTS.md](AGENTS.md) for project conventions. For a security issue, use [private vulnerability reporting](https://github.com/commitkin/commitkin/security/advisories/new).

Commitkin is [MIT licensed](LICENSE). Bundled fonts and icons have [separate notices](licenses/README.md).
