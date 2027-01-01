# Adopting Commitkin Ecosystem CI for Vitest

Replaces `vitest-dev/vitest-ecosystem-ci` (pinned snapshot `6ae64bd3293e908786c4209436d043cd0176391a`) with producer-owned configuration inside `vitest-dev/vitest` while keeping all **14 active `tests/*.ts` modules byte-identical**.

## What lives in `vitest-dev/vitest`

Copy [`ecosystems/vitest/`](../../ecosystems/vitest/) into `.commitkin/ecosystem/` and copy the workflow templates into `.github/workflows/`:

- `ecosystem.yml` — minimal manifest (Node 22 default, 60m timeout, MWF 05:00 UTC schedule).
- `tests/*.ts` (14 active suites, including paired browser/node suites and Deno-backed `vitest-vscode`) — byte-identical to upstream.
- `PROVENANCE.json` & `LICENSE` — pinned SHA-256 provenance.
- `workflows/commitkin-ecosystem-ci.yml` & `workflows/commitkin-ecosystem-pr.yml`.

## Producer build & overrides

The Vitest adapter builds `vitest` and all 13 `@vitest/*` workspace packages once (`pnpm install --frozen-lockfile && pnpm run build && pnpm -r --filter=./packages/** exec -- pnpm pack`), caches the packed tarballs across suites, and applies tarball overrides for pnpm/Yarn (or directory overrides for npm).

## Local verification

```sh
commitkin ecosystem validate --config ecosystems/vitest/ecosystem.yml
commitkin ecosystem run vitest-coverage-large-node vitest-coverage-large-browser --config ecosystems/vitest/ecosystem.yml --branch main --mode single
commitkin ecosystem run --config ecosystems/vitest/ecosystem.yml --base main --head HEAD --mode differential vitest-pool-example
```

## Refresh, Cutover & Rollback

- **Refresh:** `commitkin ecosystem refresh --config ecosystems/vitest/ecosystem.yml --to <sha>` (preserves any local edits).
- **Cutover:** Enable MWF 05:00 UTC schedule + `DISCORD_WEBHOOK_URL` secret in `vitest-dev/vitest`, enable `commitkin-ecosystem-pr.yml`, and pause `vitest-dev/vitest-ecosystem-ci`.
- **Rollback:** Re-enable `vitest-dev/vitest-ecosystem-ci` workflows and disable `commitkin-ecosystem-*.yml`; all `tests/*.ts` remain byte-identical.
