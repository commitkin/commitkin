# Migrating from `sveltejs/svelte-ecosystem-ci` to Commitkin

This guide explains how to retire a dedicated `svelte-ecosystem-ci` repository and run all 19 Svelte downstream suites directly from `sveltejs/svelte` using Commitkin.

## 1. Generate or copy `commitkin.ecosystem.yml`

Commitkin ships a complete, validated configuration for all 19 Svelte suites and all 4 companion builds (`language-tools`, `rollup-plugin-svelte`, `vite-plugin-svelte`, `sveltekit`) at [`ecosystems/svelte/commitkin.ecosystem.yml`](../ecosystems/svelte/commitkin.ecosystem.yml).

You can also regenerate it statically (without executing any untrusted TypeScript) from any Vite/Vue/Nuxt/Vitest/Svelte-style `ecosystem-ci` repository:

```sh
commitkin ecosystem import sveltejs/svelte-ecosystem-ci --out commitkin.ecosystem.yml --write
commitkin ecosystem validate --config commitkin.ecosystem.yml
commitkin ecosystem plan --config commitkin.ecosystem.yml
```

## 2. Run suites locally (no account required)

```sh
# Test a single suite against sveltejs/svelte@main in an isolated Ubuntu 24.04 Docker container
commitkin ecosystem run rollup-plugin-svelte --config commitkin.ecosystem.yml --branch main

# Test local uncommitted changes differentially against HEAD
commitkin ecosystem run bits-ui vite-plugin-svelte --config commitkin.ecosystem.yml --local

# Run all 19 suites against a specific commit or release
commitkin ecosystem run --all --config commitkin.ecosystem.yml --commit <sha>
commitkin ecosystem run --all --config commitkin.ecosystem.yml --release 5.x.y

# Bisect a downstream regression across producer commits
commitkin ecosystem bisect --good v5.0.0 --bad main rollup-plugin-svelte
```

## 3. Replace GitHub Actions workflows in `sveltejs/svelte`

Copy the two drop-in workflows into `sveltejs/svelte/.github/workflows/`:

1. [`ecosystems/svelte/workflows/commitkin-ecosystem-ci.yml`](../ecosystems/svelte/workflows/commitkin-ecosystem-ci.yml):
   - Scheduled Monday, Wednesday, and Friday at 05:00 UTC (`0 5 * * 1,3,5`).
   - Supports manual `workflow_dispatch` (single suite or all 19, `branch`/`tag`/`commit`/`release`, `suiteBranch`, `single`/`differential`, Discord toggle) and `repository_dispatch` (`ecosystem-ci`).
   - Builds or fetches Svelte once via `pkg.svelte.dev` (with source-build fallback), shares the verified artifact across all matrix jobs, runs Node 24 for `storybook` and `svelte-loader`, Node 26 for all other suites, 60-minute timeout for `sveltia-cms`, and posts optional Discord notifications in a separate isolated step.
2. [`ecosystems/svelte/workflows/commitkin-ecosystem-pr.yml`](../ecosystems/svelte/workflows/commitkin-ecosystem-pr.yml):
   - Supports both `/ecosystem-ci run [suite...]` and `/commitkin run [suite...]` PR comments.
   - Verifies commenter `triage`+ permission, reacts `+1`/`-1`, enforces the `pushed_at <= comment.created_at` anti-code-injection guard, pins `pr.head.sha`, compares results against the latest completed scheduled run, and posts a consolidated PR comment without needing a second repository or external GitHub App.

## 4. Optional hosted Commitkin management

If you connect your repository to hosted Commitkin, you can import `commitkin.ecosystem.yml` directly on `/packages/<id>`, configure recurring schedules and Discord webhooks, trigger manual or `/ecosystem-ci run` / `/commitkin run` PR-comment runs, inspect substitution evidence, identify flaky or persistently failing suites, and retry failed suites from `/runs/<id>`.
