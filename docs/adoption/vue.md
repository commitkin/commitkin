# Adopting Commitkin Ecosystem CI for Vue

Replaces `vuejs/ecosystem-ci` (pinned snapshot `0196c3c8fa10dd6dc7ef0a73626ee75137b4cf86`) with producer-owned configuration inside `vuejs/core` while keeping all **16 active `tests/*.ts` modules byte-identical** (`naive-ui` and `_selftest` excluded outside the active set).

## What lives in `vuejs/core`

Copy [`ecosystems/vue/`](../../ecosystems/vue/) into `.commitkin/ecosystem/` and copy the workflow templates into `.github/workflows/`:

- `ecosystem.yml` — minimal manifest (Node 24 default, 60m timeout, `COREPACK_ENABLE_STRICT=0`, `ECOSYSTEM_CI=vue`, MWF 05:00 UTC schedule).
- `tests/*.ts` (16 active suites, preserving upstream `patchFiles` and `overrideVueVersion` hooks) — byte-identical to upstream.
- `PROVENANCE.json` & `LICENSE`.
- `workflows/commitkin-ecosystem-ci.yml` & `workflows/commitkin-ecosystem-pr.yml`.

## Producer modes & isolated Verdaccio fallback

- **Preview mode (default for commits on `vuejs/core`):** Probes `https://pkg.pr.new/vuejs/core/vue@<sha7>` and overrides all public `packages/*` from `pkg.pr.new`.
- **Source build + isolated Verdaccio (`--no-registry` or `--local`):** Builds `vuejs/core` once (`pnpm run build --release && pnpm run build-dts`), caches `dist/`, and publishes hashed versions (`<version>-<sha7>`) into an on-demand ephemeral Verdaccio instance bound strictly to `http://localhost:6173` inside each isolated suite container (torn down automatically on exit).
- **Release mode (`--release <version>`):** Overrides all public `packages/*` to the published npm version.

## Local verification

```sh
commitkin ecosystem validate --config ecosystems/vue/ecosystem.yml
commitkin ecosystem run vite-plugin-vue --config ecosystems/vue/ecosystem.yml --branch main --mode single
commitkin ecosystem run vite-plugin-vue --config ecosystems/vue/ecosystem.yml --branch main --no-registry --mode single
commitkin ecosystem run --config ecosystems/vue/ecosystem.yml --base main --head HEAD --mode differential pinia
```

## Refresh, Cutover & Rollback

- **Refresh:** `commitkin ecosystem refresh --config ecosystems/vue/ecosystem.yml --to <sha>`.
- **Cutover:** Enable MWF 05:00 UTC schedule + `DISCORD_WEBHOOK_URL` secret in `vuejs/core`, switch PR comments to `commitkin-ecosystem-pr.yml`, and pause `vuejs/ecosystem-ci`.
- **Rollback:** Re-enable `vuejs/ecosystem-ci` workflows and disable `commitkin-ecosystem-*.yml`; all 16 `tests/*.ts` remain byte-identical.
