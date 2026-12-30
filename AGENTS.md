# AGENTS

Commitkin checks pull requests for npm packages, Python distributions, PHP Composer packages, Go modules, Rust crates and Ruby gems against the existing tests of confirmed downstream applications. Rails coordinates installations, discovery and GitHub Checks. Customer GitHub Actions runners build and test repository code.

## Naming

- Always write `Commitkin` / `commitkin` in full across code, identifiers, docs, and user-facing copy; do not abbreviate it as `ck`.

## Commitkin MCP

The optional `commitkin` server reads hosted evidence. Development and tests
work without it. To connect, review the project configuration and run
`codex mcp login commitkin` or `claude mcp login commitkin`. Approve your own
account in the browser. The project requests only `commitkin:read`, which
excludes diagnostic excerpts. Keep credentials out of the repository.

- For downstream discovery, use `list_consumers` and stop. Report setup gaps
  separately and make clear that discovery ran no tests.
- For an existing PR check, use `investigate_pr` and follow up with `get_run`
  using the returned run ID. Follow pagination or report any unread pages.
- For historical regressions, use `search_findings` and `get_finding`. Cite
  the Finding and distinguish hosted evidence from local verification.

## Ruby and Rails practices

### Domain ownership

- Put business rules, workflows, and state transitions on the model that owns them.
  Plain Ruby domain objects belong in `app/models` alongside database-backed
  `ApplicationRecord` classes. Do not introduce `app/services`.
- Put new product-independent code in `lib`. A reusable vendor client belongs there
  if another app could use it unchanged. Pass it plain Ruby values and let it handle
  the vendor's wire format. Mirror source paths and namespaces under `test/`.
- Keep controllers, jobs, and Rake tasks thin. Jobs own queue selection, scheduling,
  concurrency, and retries. Delegate eligibility, cleanup, and recording the final
  outcome to the domain owner. Use the default queue unless the job needs another.
  Prefer passing records when Active Job's serialization and behavior on deletion
  fit the operation. Keep app tasks in their existing namespace and let them handle
  arguments, environment restrictions, and output.

### Ruby style and method design

- Write direct, readable Ruby, ERB, CSS, and JavaScript. Follow the project's
  RuboCop configuration and inflections. Use bare `return` for an early nil result.
  Omit new `frozen_string_literal` comments.
- Prefer instance methods when several operations share a subject. Give the instance
  that context, pass varying inputs per call, and keep instance helpers private.
  Read internal state through instance variables. Expose an `attr_reader` when a
  caller needs it. Memoize a query or expensive calculation only when the same
  instance needs the result repeatedly.
- Use `def self.name` for named constructors, collection queries, framework entry
  points, and deliberately shared clients. Keep useful class-level shortcuts by
  delegating to an instance. Use `private_class_method` or `singleton_class.delegate`
  where appropriate. Avoid `class << self`. For an existing module API, follow its
  `module_function` or `extend self` convention.
- Keep simple operations in the caller. Extract meaningful reuse, a domain rule,
  a substantial operation, or a transaction, error-handling, or resource boundary.
  A single caller can justify a method. Avoid forwarding classes, permission
  aliases, and classes or modules created solely to hold one singleton method.
- When a method, block, or template carries too much state, simplify its data flow.
  Keep temporary values local. Avoid arbitrary method-length or variable-count
  limits. Before changing an interface, check callbacks, overrides, delegation,
  templates, and queued arguments. Update callers and test doubles together.
  Preserve behavior, architecture, public entry points, and security guarantees
  when simplifying an implementation.
- Prefer clear names and control flow. Add comments sparingly for a non-obvious
  reason, workaround, or known trap. Skip narration, section dividers, commented-out
  code, and comments on untouched code. Update comments a change makes inaccurate.
  Regenerate schema annotations with the configured tool when applicable.

### Contracts and exceptions

- Validate untrusted input at system boundaries. Trust established schema,
  framework, and domain guarantees. Use nil checks, safe navigation, `Array()`,
  defaults, compatibility paths, and retries only for concrete cases. If a test
  double breaks a required response contract, correct the double.
- Let internal contract violations and unexpected library or database errors
  surface. Rescue specific exceptions when the caller can recover. Avoid silent
  rescues and redundant error wrappers. Reserve broad rescue for a deliberate
  boundary that must report, clean up, or retry. Inside a rescue, use bare `raise`
  to re-raise. When re-raising from a `rescue_from` callback, pass the exception
  Rails supplied because it can be a matched cause.
- Preserve authorization, tenant scope, transaction boundaries, lock order,
  token revalidation, and stale-input checks when moving behavior.

### Controllers and Active Record

- Prefer `params.expect` for strong parameters. Let Rails reject malformed input,
  models report validation failures, and the app's authorization mechanism decide
  access. Authorize the parent once and scope its children through it. Check child
  permissions separately when their access rules differ.
- Find, build, and create through the owner's associations. Add a direct or
  `through:` association when callers reconstruct a relationship with foreign
  keys or joins. Top-level queries fit entry-point lookups and deliberate global
  scans. Preserve row locks and atomic find-or-create behavior.
- Use `find`, `find_by!`, or `find_signed!` for required records. Use a nullable
  finder when absence is expected. Express required relationships in the authorized
  relation before calling `find`, and preload associations the caller will read.
  Preserve optional relationships and the endpoint's intended HTTP response,
  including how it handles an invalid signature.

### Views and user-facing text

- List ecosystems by popularity: npm, Python, PHP, Go, Rust, Ruby. This applies to
  copy, docs, form options, links, and workflow settings.
- Pass partials explicit inputs declared with strict locals. Load, filter, and sort
  records before rendering. Keep simple formatting near the markup, extract coherent
  UI into partials, and put repeated presentation in a focused helper or presenter.
  Place shared partials in `app/views/application` and render them by name.
- Put static interface and email copy in Rails I18n. Use relative keys for
  controller and view messages, explicit scopes for shared and model translations,
  interpolation and pluralization, model attribute names, and symbolic validation
  errors. Pass translated JavaScript labels through data attributes. Preserve
  user-authored, stored, and generated content.
- Use Hotwire for interactive UI. Prefer Turbo's built-ins and use Stimulus for
  client-side behavior Turbo does not supply.

### Testing

- Test public behavior and custom rules. Skip direct calls to private methods and
  tests that only repeat a built-in validation or association declaration. Keep
  shared fixtures small and use an existing fixture for simple attribute changes.
  Persist test records when the behavior depends on a database lookup or write.
- Test a job's delegation and any selection, argument handling, or retry behavior
  it owns. Cover downstream state changes in the domain owner's tests. Use the
  suite's stubs and call assertions in place of redefining methods. Use `stub_const`
  for a temporary constant override where available.
- Run focused tests and relevant project checks. Cover changed templates, partials,
  and layouts with rendering tests, and changed interactions with system tests.

### Rails loading and dependencies

- Rely on Rails autoloading and the gems Bundler loads for the active groups.
  Require a gem declared `require: false` at its point of use, and explicitly load
  a standard library if only an unrelated dependency happens to supply it. Check
  the load state at the actual entry point and explain non-obvious dependencies.
  Standalone scripts and early boot code may need explicit loads. Keep
  `require "test_helper"` in standalone tests and retain generated boot boilerplate.
- Inspect comparable code, configuration, and lockfiles before changing framework
  behavior. Consult version-matched official documentation through Context7,
  including for familiar APIs. Use the versioned official docs or installed source
  if Context7 lacks coverage. Prefer built-ins over custom machinery.
- For upgrades, check changelogs and upgrade guides from the locked release to the
  target. Trace changes to actual callers, remove obsolete workarounds, and cover
  changed behavior with focused tests. Review the diff for unnecessary configuration
  or reimplementations of framework features.

## GitHub webhooks

- Preserve the `GitHub` acronym configured in `config/initializers/inflections.rb`.
- `GitHub::WebhookJob` routes payloads to event-specific handlers and marks
  deliveries as processed.

## Styling

- Plain CSS in `app/assets/stylesheets`, served by Propshaft with no build step; `stylesheet_link_tag :app` links every file
- Layer order is declared in `application.css`: `reset, base, components, layout, pages, utilities`; wrap every rule in its layer
- Use semantic class names (`.card`, `.repo-row__name`); don't reintroduce utility classes beyond the few in `utilities.css`
- Use tokens from `tokens.css`; dark mode comes from `light-dark()` in semantic tokens, not separate dark rules
- Size and space with the role-based tokens (`--font-size-*`, `--space-*`, `--radius`, `--duration-fast`). `body` sets the font size and line height once; set `font-size` only where a role differs, and `line-height` only for tight headings or relaxed prose
- Name modifiers by role, not size (`.avatar--profile`, `.stack--loose`, `.icon--control`)
- Toggle visibility with the `hidden` attribute (`element.hidden = true`); the reset's `[hidden]` rule beats component `display` values

## Testing

Use `ActiveSupport::Testing::MethodCallAssertions` for delegation, including
`assert_called`, `assert_called_on_instance_of`, and their negative forms.
Use `Minitest::Mock` with `stub` when the test needs to inspect arguments.

### Test Data

- Fixtures remain the primary test data source; keep the shared fixture set small but comprehensive and augment gaps with FactoryBot factories.
- Prefer factories over direct ActiveRecord `.create` calls in tests so required attributes are filled automatically, but only override factory attributes when assertions depend on them.
- For simple attribute changes in tests, update existing fixtures instead of creating new records with FactoryBot (e.g., `repositories(:one).update!(archived: true)` instead of `create(:repository, archived: true)`).
- Use appropriate FactoryBot build strategies based on what the code under test needs:
  - `build` — constructs an in-memory object without persisting; use when the code only reads attributes from the object and doesn't query the database for it. Improves test performance by avoiding database writes.
  - `create` — constructs and persists the object to the database; use when the tested code calls `find`, `where`, traverses associations, or otherwise queries the database for the record.
  - `build_stubbed` — constructs a fake ActiveRecord object with stubbed methods (`id`, `persisted?`, etc.) without hitting the database; use when the code checks `id` or `persisted?` but doesn't actually query the database. Useful for objects passed to methods that need IDs but don't need actual DB records.
  - `attributes_for` — returns a Hash of attributes; use when you only need attribute values, not an object instance.

### HTTP Stubs

- Prefer WebMock for stubbing external HTTP requests in tests rather than rolling custom mocks.
- Use `to_return_json` for WebMock stubs that return JSON responses; it automatically handles JSON serialization and sets the `Content-Type: application/json` header.

## Development

- Run commands via `mise exec --` so the project toolchain is activated for every invocation.
- On macOS, install system deps with `brew bundle install` (see [Brewfile](Brewfile)).
- Keep development and test database names static. Railtree isolates them during boot.
- Linked worktrees get their own databases, session cookie, and Portless URL; see [Worktrees](README.md#worktrees). Do not point a worktree at another checkout's database.
- Check `mise exec -- bin/worktree info` before starting an older checkout. Railtree 1.0
  can change its identity. Run `mise exec -- bin/worktree setup` on its original cluster
  to register the discovered roles. Preserve ownership records and review old databases manually.
- Orca's archive hook runs `bin/worktree archive --force` inside the linked checkout to
  disconnect active sessions on verified databases after safety checks pass. For manual
  removal, stop the checkout's server, workers and clients and run `mise exec -- bin/worktree archive`
  (or pass `--force`). If Orca skips the hook, the next linked setup prunes verified orphans
  automatically. For immediate recovery, run `mise exec -- bin/worktree prune` from the same
  clone. Investigate verification failures before retrying.
- Use `mise exec -- bin/kamal query` whenever you need to inspect the production database,
  including during planning, debugging, and deployment verification. It runs `bin/rails query`
  in the live application container inside a read-only Postgres transaction. That guards
  against accidental writes, not deliberate ones: send one plain `SELECT` or a side-effect-free
  expression, never multiple statements or a data-modifying `WITH`. Scope the query to the
  question and quote the expression for the remote shell, for example
  `mise exec -- bin/kamal query "'Library.count'" | jq`.

## Deployment configuration

- Run approved deploys with `(umask 022 && mise exec -- bin/kamal deploy)`. For private
  logs, redirect output to a file created by `mktemp`. The deploy process also creates
  Kamal's build checkout, so its umask affects permissions on copied assets.
- Check the vendor's documentation for what a key authorizes and whether it is
  designed to be public. Put public deployment values in `env.clear` in `config/deploy.yml`.
- Store private credentials in Doppler and pass them through Kamal's `env.secret`.

## Local preview of UI changes

- One Rails app serves every page from a single Portless host per checkout; there is no
  separate marketing or admin host. Get this checkout's URL with
  `mise exec -- bin/rails runner 'puts Railtree.app_url'`: `http://commitkin.localhost:1355`
  in the main checkout, `http://<identity>.commitkin.localhost:1355` in a linked worktree. Don't
  use `portless get commitkin` in a linked worktree; it guesses a branch-based name that Rails
  doesn't serve.
- After a change to rendered UI, make sure this checkout's server is running. Reuse one first:
  `portless list` shows the route with a pid. If the URL returns Portless's `404` "No app
  registered", start `mise exec -- bin/dev` in the background. Linked previews start without
  Solid Queue workers. For flows that need background jobs, run `mise exec -- bin/jobs` in
  the same checkout and stop it when finished. Alternatively, start a new preview with
  `SOLID_QUEUE_IN_PUMA=1 mise exec -- bin/dev`. Use only one worker supervisor per checkout.
  The main checkout runs Solid Queue automatically.
- Request the exact URL of the changed page and confirm it returns `200` before reporting it.
  Signed-in pages such as `/runs` redirect to `/session/new`; pass the cookie printed by
  `mise exec -- bin/rails commitkin:pr_media:session_cookie` (needs `db:seed`) with
  `curl -b name=value`. On any other result, fix the cause instead of reporting a broken link:
  a stopped server, another checkout's host, or a stale route. `portless doctor` flags routes and
  aliases whose port has nothing listening; drop a stale alias with `portless alias --remove <name>`.
- End the report with a link to the specific page that changed, even when the server was already
  running.
- In Orca (`ORCA_WORKTREE_ID` or `ORCA_TERMINAL_HANDLE` is set), also show the page in the
  worktree's built-in browser. If `orca tab list --json` has a tab on that URL, run
  `orca tab switch --page <browserPageId>` and `orca reload`; otherwise run
  `orca tab create --url <url> --json`. Don't open duplicate tabs and don't pass `--focus`.

## Pull Request Media

When preparing or updating a PR with rendered UI changes, use the
shared `pr-media` skill with the [local guide](docs/pr-media.md). Include screenshots of changed screens or
states and clips of changed interactions in the PR description. Capture only local synthetic
demo data. For a PR without rendered changes, state that media is not applicable and why.
