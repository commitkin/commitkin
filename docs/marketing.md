# Commitkin messaging brief

Write for the maintainer looking at a green pull request and wondering which apps will break. Start with the question they cannot answer from that repository alone. Then show a failing test in a connected app, the same test passing before the change, and where the fix belongs.

## Choosing the headline

- **Your tests pass. What about theirs?** Use this with a concrete subheading about running connected apps’ tests before merge. It explains why another test suite matters and leaves room for the app developer’s perspective.
- **Find breaking changes before your users do.** Good timing, but it leaves the testing method unclear and suggests broader coverage than an opt-in check provides.
- **Know what breaks. Prove what fixes it.** Too strong for selected tests. A change that restores a build can still break a workflow.

## What maintainers report

These 29 original reports and pull requests were selected from Findings for the different symptoms they describe. They give us examples and vocabulary. They cannot establish how frequently regressions happen.

- **npm** — An unrelated build goes red, a menu disappears, or two packages need to move together. See [mui-x](https://github.com/mui/mui-x/pull/23302), [portikus](https://github.com/toddawhittaker/portikus/pull/356), [uppy](https://github.com/transloadit/uppy/pull/7065), [typescript-eslint](https://github.com/typescript-eslint/typescript-eslint/issues/12980), [fyrden](https://github.com/nabobery/fyrden/pull/268).
- **Python** — Help repeats, error messages vanish, or the app fails on startup. See [typer](https://github.com/fastapi/typer/pull/1278), [kedro](https://github.com/kedro-org/kedro/pull/5847), [pytest](https://github.com/pytest-dev/pytest/issues/15287#issuecomment-6915102048), [streamlit](https://github.com/streamlit/streamlit/issues/16341), [sphinx](https://github.com/sphinx-doc/sphinx/issues/14680).
- **PHP** — The first log write fails, a query changes meaning, or the admin page returns 500. See [filesystem](https://github.com/zenstruck/filesystem/pull/129), [laravel-mongodb](https://github.com/mongodb/laravel-mongodb/pull/3704), [import](https://github.com/le-phare/import/issues/46), [shopware](https://github.com/shopware/shopware/issues/18028), [ui](https://github.com/laravel/ui/pull/301).
- **Go** — An interface gains a method, the build fails, or generated CLI output changes. See [ocm](https://github.com/open-component-model/ocm/pull/2167), [pgxmock](https://github.com/pashagolub/pgxmock/issues/341), [templ](https://github.com/a-h/templ/issues/1489), [cli](https://github.com/cli/cli/pull/14148).
- **Rust** — A new method conflicts with an existing one, or generated code stops compiling. See [arrow-rs](https://github.com/apache/arrow-rs/issues/7196), [rpgp](https://github.com/rpgp/rpgp/issues/881), [rust-bindgen](https://github.com/rust-lang/rust-bindgen/issues/3454), [object](https://github.com/gimli-rs/object/issues/1002), [aws-sdk-rust](https://github.com/awslabs/aws-sdk-rust/issues/1459).
- **Ruby** — A nightly build fails, a process won’t stop, or a fixture needs updating. See [puma](https://github.com/puma/puma/issues/4133#issuecomment-6889299439), [rails](https://github.com/rails/rails/pull/59835), [markup](https://github.com/github/markup/pull/2109), [ruby-sdk](https://github.com/transloadit/ruby-sdk/issues/95), [rspec-rails](https://github.com/rspec/rspec-rails/pull/2915).

## How to explain the difference

[Dependabot](https://docs.github.com/en/code-security/concepts/supply-chain-security/dependabot-version-updates) and [Renovate](https://docs.renovatebot.com/) start with updating dependencies. Start our story one step earlier, while the package author can still change the PR. [Vite Ecosystem CI](https://github.com/vitejs/vite-ecosystem-ci) and [Crater](https://github.com/rust-lang/crater) illustrate why testing other projects helps. Show exactly which connected apps ran and what changed between the two builds.

When breaking changes are intentional, switch to the person doing the upgrade. A [missing migration instruction](https://github.com/vercel/ai/issues/12215) can leave a developer stuck. A [migration map](https://github.com/pydantic/pydantic-ai/blob/main/docs/migration.md) can explain a rename. Use the Rack example to show how to check the result, then explain how a maintainer can compare two guides with Codex. Keep the upgrade verdict separate from repair attempts and identify the behavior each check covers. [Evaluation pitfalls](https://openai.com/index/why-we-no-longer-evaluate-swe-bench-verified/) are a reason to show the evidence behind a result.

Follow Evil Martians’ [developer copywriting advice](https://evilmartians.com/chronicles/hey-developer-tool-teams-dont-copy-these-copywriting-cliches) and [landing page study](https://evilmartians.com/chronicles/we-studied-100-devtool-landing-pages-here-is-what-actually-works-in-2025). Use plain verbs, put a real result beside the headline and name the next action. Distinguish historical replays from local examples and label fictional conversations.
