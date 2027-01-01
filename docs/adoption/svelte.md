# Adopting Commitkin Ecosystem CI for Svelte

Replaces `sveltejs/svelte-ecosystem-ci` (pinned snapshot `277890a4b14dbfc27298bc9cd1e7d1a4220f236c`) with producer-owned configuration inside `sveltejs/svelte` while keeping all **19 active `tests/*.ts` and 4 `builds/*.ts` modules byte-identical**.

## What lives in `sveltejs/svelte`

Copy [`ecosystems/svelte/`](../../ecosystems/svelte/) into `.commitkin/ecosystem/` (or `ecosystem-ci/`) and copy the two workflow templates into `.github/workflows/`:

- `ecosystem.yml` — minimal manifest (Node 26 default, Node 24 for `storybook` and `svelte-loader`, 60m timeout for `sveltia-cms`, MWF 05:00 UTC schedule).
- `tests/*.ts` (19 active suites) & `builds/*.ts` (4 companions: `language-tools`, `rollup-plugin-svelte`, `sveltekit`, `vite-plugin-svelte`) — byte-identical to upstream.
- `PROVENANCE.json` & `LICENSE` — pinned SHA-256 provenance.
- `workflows/commitkin-ecosystem-ci.yml` & `workflows/commitkin-ecosystem-pr.yml`.

## Local verification (no Commitkin account required)

```sh
commitkin ecosystem validate --config ecosystems/svelte/ecosystem.yml
commitkin ecosystem run rollup-plugin-svelte --config ecosystems/svelte/ecosystem.yml --branch main --mode single
commitkin ecosystem run --config ecosystems/svelte/ecosystem.yml --base main --head HEAD --mode differential bits-ui
```

## Refreshing from upstream during shadow period

```sh
commitkin ecosystem refresh --config ecosystems/svelte/ecosystem.yml --to <new-sha>
```

Any local edits made to `tests/*.ts` or `builds/*.ts` are detected via `PROVENANCE.json` SHA-256 hashes and preserved automatically.

## Cutover & Rollback

1. **Shadow period:** Keep `sveltejs/svelte-ecosystem-ci` scheduled runs active while running `commitkin-ecosystem-ci.yml` manually (leave `sendDiscordReport: false` and `schedule` commented or gated until parity is confirmed).
2. **Cutover:** Enable the MWF 05:00 UTC schedule and `DISCORD_WEBHOOK_URL` secret in `sveltejs/svelte`, switch PR comments to `commitkin-ecosystem-pr.yml` (accepts both `/ecosystem-ci run` and `/commitkin run`), and disable scheduled workflows in `sveltejs/svelte-ecosystem-ci`.
3. **Rollback:** Re-enable the workflows in `sveltejs/svelte-ecosystem-ci` and disable `commitkin-ecosystem-*.yml` in `sveltejs/svelte`. Because all `tests/*.ts` and `builds/*.ts` files stay byte-identical, diffs can be copied back cleanly with zero translation.
