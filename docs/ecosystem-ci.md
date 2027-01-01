# Commitkin Ecosystem CI

Commitkin Ecosystem CI runs a producer-owned matrix of downstream repositories against unreleased changes, pull requests, branches, tags, commits, or npm releases — without requiring downstream repositories to install Commitkin, create an account, or modify their CI workflows.

Maintainers can retire their dedicated `*-ecosystem-ci` repository while keeping **all original `tests/*.ts` and `builds/*.ts` suite modules byte-identical** as the sole source of truth for suite commands, hooks, and overrides.

## Architecture: One Shared Execution Path

1. **Minimal producer manifest (`ecosystem.yml`) + byte-identical `tests/*.ts` & `builds/*.ts`:**
   - Each producer owns a self-contained directory (`ecosystems/<name>/`) containing:
     - `ecosystem.yml`: adapter name (`svelte`, `vitest`, `vite`, `vue`, `nuxt`), producer repo, defaults, schedules, and minimal suite registration (runtime/timeout/bulk metadata only — zero duplicated commands).
     - `tests/*.ts` & `builds/*.ts`: byte-identical copies of upstream suite & companion build modules.
     - `PROVENANCE.json` & upstream `LICENSE`: pinned source repo, commit SHA, and SHA-256 digests of every vendored file.
2. **Unified container worker (`compat/`):**
   - A single ESM loader (`compat/loader.mjs`) and shared execution layer (`compat/utils.ts`, `compat/runtime.ts`, `compat/registry.ts`, `compat/types.mjs`) transparently resolves `../utils`, `../types`, and `../registry` for all 5 ecosystems inside an isolated disposable worker.
   - Five small framework adapters (`compat/adapters/{svelte,vitest,vite,vue,nuxt}.ts`) supply only genuine producer-specific behavior:
     - **Svelte:** `pkg.svelte.dev` commit tarball lookup (503 retry + source build fallback), `PUBLISH=1`, `SVELTE_PACKAGES` Yarn preapproval.
     - **Vitest:** 14 monorepo packages (`vitest` + 13 `@vitest/*`), `pnpm pack` tarball overrides for pnpm/Yarn, Node 22 + Deno v2.
     - **Vite:** `vite` + `@vitejs/plugin-legacy`, `pkg.pr.new`, automatic `rollup` & `vitest@<3.2.0>vite` pins, Vite dep pass-through, `--rolldown-ref` preview overrides, Git LFS.
     - **Vue:** Dynamic public `packages/*`, `pkg.pr.new`, `--release`, `--local`, and on-demand isolated Verdaccio registry (`localhost:6173`) fallback, `patchFiles` & `overrideVueVersion`.
     - **Nuxt:** 7 core + 5 optional packages, `pkg.pr.new` + `pnpm pack` fallback, resolution pins, `.nuxtrc` Nuxt 4 workaround, `installDirs`, gated `nitro`/`h3` companions, `export const skip` major gating across Nuxt 4 (`4.x`) and Nuxt 5 (`main`).
3. **Cryptographic dependency substitution verification:**
   - Every executed suite verifies installed `node_modules` / pnpm virtual store / Yarn PnP copies (and lockfile override application where applicable) against the candidate artifact's SHA-256 digests, preview URL, or exact registry version.
   - Missing verification evidence or fallback to an unmodified registry package fails explicitly as `dependency_resolution_failure`.
   - Explicitly skipped suites (such as Nuxt's `bridge` or major-gated suites) report `verdict: "skipped"` and are never miscounted as `passed`.
4. **Isolated execution & caching:**
   - Local runs default to hardened **Docker** containers (`ubuntu:24.04`, Node 22/24/26, Git ≥ 2.45, Git LFS, Deno v2, Bun, Corepack, Playwright OS dependencies, `--cap-drop=ALL`, `--security-opt=no-new-privileges`, configurable memory/shm/pids limits, no Docker socket, no host secrets).
   - Ephemeral CI runners (GitHub Actions `ubuntu-24.04`) can use `--runtime host` while keeping secrets strictly isolated from untrusted test steps.
   - Producer builds and preview resolutions are cached content-addressed across suites.
5. **Differential comparison & classification:**
   - `--mode differential` (or `--base`/`--head`/`--local`) pins exact downstream and companion SHAs observed on `base` and replays `candidate` (plus optional `repeat` and `rollback` confirmation) against those exact revisions.
   - Classifies: `passed`, `skipped`, `confirmed_regression`, `build_regression`, `existing_downstream_failure`, `fixed_downstream_failure`, `flaky`, `dependency_resolution_failure`, `timeout`, `infra_failure`, and `inconclusive`.

## CLI Reference

```sh
# Export or refresh a self-contained producer snapshot (preserves local edits on refresh)
commitkin ecosystem snapshot <owner/repo | dir> --adapter <svelte|vitest|vite|vue|nuxt> --out ecosystems/<name> [--pin SHA]
commitkin ecosystem refresh --config ecosystems/<name>/ecosystem.yml [--to SHA]

# Inspect & validate
commitkin ecosystem list --config ecosystems/<name>/ecosystem.yml [--bulk] [--json|--human]
commitkin ecosystem validate --config ecosystems/<name>/ecosystem.yml
commitkin ecosystem plan [suites...] --config ecosystems/<name>/ecosystem.yml [--bulk]

# Build producer artifact once (reused across suites)
commitkin ecosystem build --config ecosystems/<name>/ecosystem.yml [--branch REF|--commit SHA|--tag TAG|--local]

# Run suites (single-candidate or differential)
commitkin ecosystem run [suites...] --config ecosystems/<name>/ecosystem.yml [--all|--bulk] [--mode single|differential]
commitkin ecosystem run --config ecosystems/vite/ecosystem.yml --rolldown-ref main --bulk
commitkin ecosystem run --config ecosystems/nuxt/ecosystem.yml --branch 4.x --all
commitkin ecosystem run --config ecosystems/nuxt/ecosystem.yml --branch main --all
commitkin ecosystem run --config ecosystems/svelte/ecosystem.yml --base main --head HEAD --mode differential

# Bisect & report
commitkin ecosystem bisect --good <ref> [--bad <ref>] [suites...] --config ecosystems/<name>/ecosystem.yml
commitkin ecosystem report [run-id] [--format human|json|markdown|summary|pr-comment] [--discord]
```

## Adding a New Downstream Suite

Adding a conventional new downstream suite requires **zero core runner changes**:
1. Add `tests/<suite-name>.ts` calling `runInRepo(...)`.
2. Register `<suite-name>: {}` under `suites:` in `ecosystem.yml`.
3. Run `commitkin ecosystem validate --config ecosystem.yml`.

## Producer Adoption Guides

- [Svelte adoption, cutover & rollback](adoption/svelte.md)
- [Vitest adoption, cutover & rollback](adoption/vitest.md)
- [Vite adoption, cutover & rollback](adoption/vite.md)
- [Vue adoption, cutover & rollback](adoption/vue.md)
- [Nuxt adoption, cutover & rollback](adoption/nuxt.md)
