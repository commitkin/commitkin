# Adopting Commitkin Ecosystem CI for Vite

Replaces `vitejs/vite-ecosystem-ci` (pinned snapshot `d476c356210268ca6ebc4fe50a383851641d3507`) with producer-owned configuration inside `vitejs/vite` while keeping all **32 active `tests/*.ts` (29 scheduled bulk + 3 manual-only: `histoire`, `iles`, `nx`) and 3 `builds/*.ts` modules byte-identical**.

## What lives in `vitejs/vite`

Copy [`ecosystems/vite/`](../../ecosystems/vite/) into `.commitkin/ecosystem/` and copy the workflow templates into `.github/workflows/`:

- `ecosystem.yml` — minimal manifest (Node 26 default, 30m timeout, 29 bulk + 3 manual-only suites, MWF 05:00 UTC default schedule + Mon–Fri 04:00 UTC Rolldown preview schedule, 6 disabled suites tracked separately).
- `tests/*.ts` (32 active suites) & `builds/*.ts` (3 companions: `vite-plugin-react`, `vite-plugin-svelte`, `vite-plugin-vue`) — byte-identical to upstream.
- `PROVENANCE.json` & `LICENSE`.
- `workflows/commitkin-ecosystem-ci.yml`, `workflows/commitkin-ecosystem-rolldown.yml`, & `workflows/commitkin-ecosystem-pr.yml`.

## Producer overrides & Rolldown preview

- Automatically probes `https://pkg.pr.new/vite@<sha>` with fallback to source builds (`vite` + `@vitejs/plugin-legacy`), propagates Vite's `rollup` pin, guards `vitest@<3.2.0>vite` unless `overrides.vitest === false`, and passes through Vite dependencies requested with `true`.
- Pass `--rolldown-ref main` (or an explicit `pkg.pr.new` URL) to run the Rolldown preview workflow, surfacing `rolldownViteExpectedFailureReason` exports on Discord/reports.

## Local verification

```sh
commitkin ecosystem validate --config ecosystems/vite/ecosystem.yml
commitkin ecosystem run vite-plugin-vue --config ecosystems/vite/ecosystem.yml --branch main --mode single
commitkin ecosystem run vite-plugin-vue --config ecosystems/vite/ecosystem.yml --branch main --rolldown-ref main --mode single
commitkin ecosystem run --config ecosystems/vite/ecosystem.yml --bulk --base main --head HEAD --mode differential
```

## Refresh, Cutover & Rollback

- **Refresh:** `commitkin ecosystem refresh --config ecosystems/vite/ecosystem.yml --to <sha>`.
- **Cutover:** Enable scheduled & Rolldown workflows in `vitejs/vite`, switch `/ecosystem-ci run` handling to `commitkin-ecosystem-pr.yml`, and pause `vitejs/vite-ecosystem-ci`.
- **Rollback:** Re-enable `vitejs/vite-ecosystem-ci` and disable `commitkin-ecosystem-*.yml`; all 32 `tests/*.ts` and 3 `builds/*.ts` files stay byte-identical.
