# Adopting Commitkin Ecosystem CI for Nuxt

Replaces `nuxt/ecosystem-ci` (pinned snapshot `1ecc92bba9715165aaafe88f5c165a37d542e1cb`) with producer-owned configuration inside `nuxt/nuxt` while keeping all **26 active `tests/*.ts` and 2 gated `builds/*.ts` (`nitro`, `h3`) modules byte-identical**.

## What lives in `nuxt/nuxt`

Copy [`ecosystems/nuxt/`](../../ecosystems/nuxt/) into `.commitkin/ecosystem/` and copy the workflow templates into `.github/workflows/`:

- `ecosystem.yml` — minimal manifest (Node 24 default, 30m timeout, Bun + Deno available, dual schedules: `nuxt-4` on `4.x` MWF 05:00 UTC and `nuxt-5-main` on `main` MWF 07:00 UTC, 4 disabled suites tracked separately).
- `tests/*.ts` (26 active suites) & `builds/*.ts` (`nitro.ts`, `h3.ts`) — byte-identical to upstream.
- `PROVENANCE.json` & `LICENSE`.
- `workflows/commitkin-ecosystem-ci.yml` & `workflows/commitkin-ecosystem-pr.yml`.

## Multi-major gating (`export const skip`)

Upstream `export const skip` annotations are evaluated directly inside the worker against the resolved Nuxt major version:
- **Nuxt 4 (`--branch 4.x`):** 23 suites execute; 3 suites (`bridge`, `example-layers-monorepo`, `nuxt-com`) report `verdict: "skipped"` cleanly.
- **Nuxt 5 (`--branch main`):** 20 suites execute; 6 suites (`bridge`, `devtools`, `elk`, `examples`, `sanity-module`, `storybook`) report `verdict: "skipped"` cleanly.
- **Legacy Nuxt 3 (`--branch 3.x`):** `bridge` executes when targeting Nuxt 3 (or `--major 3`).

## Local verification

```sh
commitkin ecosystem validate --config ecosystems/nuxt/ecosystem.yml
commitkin ecosystem run icon bridge --config ecosystems/nuxt/ecosystem.yml --branch 4.x --mode single
commitkin ecosystem run icon bridge --config ecosystems/nuxt/ecosystem.yml --branch main --mode single
commitkin ecosystem run --config ecosystems/nuxt/ecosystem.yml --branch 4.x --nitro-ref main --mode single icon
```

## Refresh, Cutover & Rollback

- **Refresh:** `commitkin ecosystem refresh --config ecosystems/nuxt/ecosystem.yml --to <sha>`.
- **Cutover:** Enable the dual `4.x` / `main` scheduled workflow and PR comment trigger in `nuxt/nuxt`, then disable `nuxt/ecosystem-ci`.
- **Rollback:** Re-enable `nuxt/ecosystem-ci` workflows and disable `commitkin-ecosystem-*.yml`; all 26 `tests/*.ts` and 2 `builds/*.ts` stay byte-identical.
