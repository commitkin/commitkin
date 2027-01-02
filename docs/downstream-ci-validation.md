# Downstream CI Validation Report (32 Pinned Reference Repositories)

This report records factual inspection, unchanged-source reuse, and isolated execution results across all **32 pinned reference repositories**, strictly separating:

1. **Group A — 13 Indexed Ecosystem Repositories** (293 indexed entries across stacks)
2. **Group B — 19 Mixed Workloads, Inventories, Catalogs & Tools**
3. **Discovery counts** vs. **unchanged source reuse counts** (evaluated via Commitkin's `--network=none` isolated `run_in_repo_bridge.mjs` or declarative YAML/JSON inventory loader) vs. **verified isolated Docker execution counts**.

> [!IMPORTANT]
> These results describe the original validation run. The stricter worker now requires test identities, test-phase load evidence and final installation verification. The historical pass counts below have not been revalidated against those requirements. `verified replacement` is awarded **only** when Commitkin's shared engine preserves required workloads and selection rules and the original execution infrastructure can be retired.

---

## Summary Counts (Kept Strictly Separate)

| Metric | Group A (13 Indexed Repos) | Group B (19 Mixed Repos) |
| --- | ---: | ---: |
| Pinned repositories evaluated | 13 | 19 |
| Reachable at pinned revision on GitHub API | 12 (1 HTTP 404: `volarjs/ecosystem-ci`) | 18 (1 HTTP 404: `vite-plus-ecosystem-ci/.github`) |
| Static discovery — indexed entries / files inspected | 293 indexed entries (244 TS suite files discovered in reachable `tests/` trees) | 12 Puma `apps.yml` targets + 56 Oxc matrix entries + 21 GramIO suites + 7 Jotai suites + others |
| Unchanged source reuse (isolated `--network=none` `runInRepo` bridge or declarative YAML/JSON load) | **228** unchanged TS suite files resolved cleanly across 10 repos | **12/12** Puma `apps.yml` targets loaded declaratively; **56/56** Oxc JSON matrix entries (29 `oxlint` + 27 `oxfmt`, 8 overlapping repos) |
| Verified isolated Docker executions (end-to-end real producer + consumer tests) | Deterministic local fixtures + isolated bridge resolutions verified; upstream monorepo builds untested/blocked by upstream runtime/network size | **2** real Puma targets executed & passed end-to-end (`sinatra` 24/24 tests + `solid-queue` fixture, verified `puma_http11.so` binary); `rackup` honestly reported `setup_error` |
| Verdicts: `verified replacement` | 0 (full upstream retirements require live CI execution of every suite in each repo) | 0 (Puma has 12 targets; 2 verified end-to-end, multi-runtime targets like Go `thruster` / Bun `turbo-rails` require multi-toolchain images) |
| Verdicts: `partial support` | 10 (`svelte`, `vitest`, `vite`, `vue`, `nuxt`, `rstack`, `nx`, `webcontainer`, `astro`, `qwik`, plus `mf` = 11) | 7 (`puma`, `oxc`, `estjs`, `biome`, `ember`, `utoo`, `markless`) |
| Verdicts: `unsupported behavior` | 1 (`CPunisher/swc-next-ecosystem-ci`) | 6 (`gramiojs`, `jotaijs`, `bun`, `prisma`, `robusta`, `quarkus`) |
| Verdicts: `untested / blocked` | 1 (`volarjs/ecosystem-ci` — HTTP 404 at pinned SHA) | 1 (`vite-plus-ecosystem-ci/.github` — HTTP 404 at pinned SHA) |
| Verdicts: `reference only` (tools/catalogs) | 0 | 5 (`nodejs/citgm`, `rust-lang/crater`, `r-lib/revdepcheck`, `JuliaCI/PkgEval.jl`, `Gugustinette/ecosystem-ci`) |

*(Exact per-repo totals: Group A = 11 `partial support`, 1 `unsupported behavior`, 1 `blocked (HTTP 404)` = 13. Group B = 7 `partial support`, 6 `unsupported behavior`, 1 `blocked (HTTP 404)`, 5 `reference only` = 19.)*

---

## Stage 3 & Stage 4 Highlight Results

### 1. Puma (`puma/puma-ecosystem` @ `2c99980a5e41217c694efe54eace53553440ba61`)
- **Static discovery (`commitkin plan`):** Loaded all **12/12** targets from `apps.yml` (`thruster`, `capybara`, `turbo-rails`, `sinatra`, `rackup`, `solid-queue`, `lobsters`, `rails`, `once-campfire`, `fizzy`, `mastodon`, `danbooru`) using pure declarative `inventory_yaml` field mapping (**zero Puma-specific Go code**).
- **Verified isolated Docker executions against live `puma/puma` (`HEAD~1` vs `HEAD` on `ruby:3.4-bookworm`):**
  - **`sinatra` (`sinatra/sinatra@2e3f7913`, external consumer with `apt_packages: [libxml2-dev, libxslt-dev, libyaml-dev, pkg-config]`):** **PASS** — compiled Puma 8.2.1's native C extension (`puma_http11.so`), ran 24 real TCP integration tests on both base and candidate (`24 passed, 0 failed`), and verified loaded `puma_http11.so` binary SHA-256.
  - **`solid-queue` (`fixtures/solid-queue`, in-repo fixture):** **PASS** — compiled `puma_http11.so`, booted Rails + Solid Queue Puma plugin (2 forked workers) + clean `pumactl stop`, and verified loaded `puma_http11.so` binary SHA-256 across 4 loaded process records on both base and candidate.
  - **`rackup` (`rack/rackup@f3fa1d6a`, `gemfile: gems.rb`):** Honestly reported **`setup_error`** (`bundle install --local` exit 7) because `rackup`'s `gems.rb` does not include Puma's runtime dependencies before override, so offline lockfile update cannot fetch missing transitive gems during `--network=none` attempts.
- **Comparison with Puma's own baseline handling:** Puma's `.github/workflows/ecosystem.yml` runs candidate-only by default and only runs a single optional `baseline_ref` check on failure (without clean repeat or rollback verification and without compiled binary SHA-256 verification). Commitkin always runs passing baseline → candidate → clean repeat → clean rollback with verified `puma_http11.so` SHA-256 and unrelated gem fingerprinting.
- **Why `partial support` rather than `verified replacement`:** Full retirement of `puma-ecosystem` requires multi-runtime images for `thruster` (Go + Ruby), `turbo-rails` (Bun + Chrome + Ruby), and full Playwright/Postgres/Redis images for `mastodon` and `danbooru`.

### 2. Rstack Shared Modern.js (`rstackjs/rstack-ecosystem-ci` @ `894735afe9f08cb019c9c4c8c44de9ee01cc52be`)
- Isolated `--network=none` bridge resolved **56/60** suite files, including **both** `tests/rsbuild/modernjs.ts` and `tests/rspack/modernjs.ts` pointing at the shared Modern.js helper (`repo: "web-infra-dev/modern.js"`, `branch: "main"`, `test: ["test:framework"]`, `callbacks: {"beforeInstall": true}`) during resolution. The consumer tests were not executed in that check.
- 3 remaining files (`tests/rslint/*`) require stack-specific env variables (`stack`) at module evaluation time and cleanly report `unsupported`.

### 3. Vite & Vue Separate `vite-plugin-vue` Entries
- `vitejs/vite-ecosystem-ci` @ `d476c356` (`tests/vite-plugin-vue.ts`): resolved cleanly (`repo: "vitejs/vite-plugin-vue"`, `build: ["build"]`, `before_test: ["pnpm playwright install chromium"]`, `test: ["test"]`).
- `vuejs/ecosystem-ci` @ `0196c3c8` (`tests/vite-plugin-vue.ts`): resolved cleanly with identical downstream spec under Vue's separate producer context; 2 other Vue suites (`language-tools.ts`, `vueuse.ts`) directly embed a local Verdaccio registry server and are accurately classified `unsupported`.

### 4. WebContainer Browser Setup (`stackblitz/webcontainer-ecosystem-ci` @ `0b50b79fce7f7f82cf56d6528157bba50eef421c`)
- Isolated bridge resolved **4/4** suites (`starters.ts`, `tutorialkit.ts`, etc.).
- **Exact operational constraint documented:** WebContainer's `beforeTest` commands run `npx playwright install chromium firefox --with-deps` at test time (requiring root + live internet). Commitkin's hardened test containers run non-root with `--network=none`, so running WebContainer browser tests cleanly requires pinning a Playwright/Chromium image (or `apt_packages`) and omitting runtime `--with-deps` installation from `before_test`.

---

## Group A: 13 Indexed Ecosystem Repositories (293 Indexed Entries)

| Repository | Pinned Revision | Indexed | Unchanged Bridge Reuse | Executed | Verdict | Evidence / Exact Blockers |
| --- | --- | ---: | ---: | ---: | --- | --- |
| `sveltejs/svelte-ecosystem-ci` | `277890a4` | 19 | 19 / 19 | 0 | **partial support** | 100% unchanged `runInRepo` resolution in isolated worker; full upstream execution not run locally due to upstream monorepo build/install footprint. |
| `vitest-dev/vitest-ecosystem-ci` | `6ae64bd3` | 14 | 14 / 14 | 0 | **partial support** | 100% unchanged `runInRepo` resolution (including `.d.ts` type imports); live upstream suite execution untested locally. |
| `vitejs/vite-ecosystem-ci` | `d476c356` | 32 | 37 / 37 files | 0 | **partial support** | 100% unchanged `runInRepo` resolution (including `vite-plugin-vue` and `iles.ts` `$` helper); live upstream suites untested locally. |
| `vuejs/ecosystem-ci` | `0196c3c8` | 16 | 15 / 17 files | 0 | **partial support** | `vite-plugin-vue` and 14 other suites resolve unchanged; 2 suites (`language-tools`, `vueuse`) require embedded `verdaccio` registry orchestration (`unsupported`). |
| `nuxt/ecosystem-ci` | `1ecc92bb` | 26 | 29 / 29 files | 0 | **partial support** | 100% unchanged `runInRepo` resolution in isolated worker; live upstream execution untested locally. |
| `rstackjs/rstack-ecosystem-ci` | `894735af` | 54 | 56 / 60 files | 0 | **partial support** | Shared Modern.js resolves cleanly under both `rsbuild` and `rspack`; 4 files require bespoke stack env/orchestration (`unsupported`). |
| `nrwl/nx-ecosystem-ci` | `7b2937b1` | 9 | 9 / 9 | 0 | **partial support** | 100% unchanged `runInRepo` resolution; live Nx/Rust builds untested locally. |
| `volarjs/ecosystem-ci` | `f1ca5450` | 4 | 0 (blocked) | 0 | **untested / blocked** | Exact blocker: GitHub API returned `HTTP 404: Not Found` for pinned repo/SHA `f1ca5450a78419a1799e75c29e8f5cec9dab`. |
| `stackblitz/webcontainer-ecosystem-ci` | `0b50b79f` | 4 | 4 / 4 | 0 | **partial support** | 100% unchanged `runInRepo` resolution; `beforeTest` calls `playwright install --with-deps` (requires root + network), needing pre-baked browser image override in hardened offline containers. |
| `withastro/astro-ecosystem-ci` | `d6b88a45` | 3 | 5 / 5 files | 0 | **partial support** | All 3 selectable suites (`starlight`, etc.) resolve cleanly unchanged; live Astro monorepo build untested locally. |
| `QwikDev/qwik-ecosystem-ci` | `0094a19e` | 2 | 2 / 2 | 0 | **partial support** | Both entries (`qwik-e-commerce`, `qwik-ui-headless`) resolve cleanly unchanged; live Qwik monorepo build untested locally. |
| `module-federation/mf-ecosystem-ci` | `1bfadd6c` | 62 | 52 / 52 test files | 0 | **partial support** | All 52 real test modules resolve unchanged (12 other files under `tests/_shared/` are helper modules); live upstream execution untested locally. |
| `CPunisher/swc-next-ecosystem-ci` | `298fd6d9` | 48 | 0 / 48 | 0 | **unsupported behavior** | Uses custom per-bundler runner (`node/`, `rollup/`, `rsbuild/`, `vite/`, `vitest/`, `webpack/` with bespoke `run.ts` / `shared.ts` orchestration rather than `runInRepo`). |

---

## Group B: 19 Mixed Workloads, Inventories, Catalogs & Tools

| Repository | Pinned Revision | Kind | Unchanged Reuse | Executed | Verdict | Evidence / Exact Blockers |
| --- | --- | --- | --- | --- | --- | --- |
| `puma/puma-ecosystem` | `2c99980a` | YAML inventory (`apps.yml`) + fixtures | 12 / 12 planned | **2 PASS**, 1 `setup_error` | **partial support** | `sinatra` (24/24 tests) and `solid-queue` fixture verified end-to-end with compiled `puma_http11.so` binary SHA-256; `rackup` returned honest `setup_error`; multi-toolchain apps (`thruster`, `turbo-rails`, `mastodon`, `danbooru`) need combined Go/Bun/Node/Playwright images. |
| `gramiojs/ecosystem-ci` | `21bffdb0` | Custom TS suites (`suites/*.ts`, `src/packages.ts`) | 0 / 21 | 0 | **unsupported behavior** | Suites in `suites/*.ts` use bespoke entry points + `src/packages.ts` package map rather than standard `export async function test(options)` + `runInRepo`. |
| `jotaijs/jotai-ecosystem-ci` | `dfbda29f` | Custom `defineTest` modules (`src/tests/`) | 0 / 7 | 0 | **unsupported behavior** | Uses custom `defineTest({ cloneCmd, installCmd, overrideCmd, testCmd })` invoking `curl` tarballs and live `playwright install` per test. |
| `estjs/ecosystem-ci` | `dd114045` | TS `config.ts` (`SUITES` array) + local registry | 0 (requires registry) | 0 | **partial support** | Declarative `SUITES` list is straightforward to map into `.commitkin.yml`, but upstream uses a custom local registry server setup. |
| `vite-plus-ecosystem-ci/.github` | `ec1faf99` | Fork metadata (`ecosystem.json`) | 0 (blocked) | 0 | **untested / blocked** | Exact blocker: GitHub API returned `HTTP 404: Not Found` for pinned repo/SHA `ec1faf9979884cd7b39395a1ef3530062ca785`. |
| `oxc-project/oxc-ecosystem-ci` | `879bc955` | JSON matrices (`oxlint-matrix.json`: 29, `oxfmt-matrix.json`: 27, 8 overlap) | 56 / 56 JSON entries | 0 | **partial support** | Both JSON matrices map cleanly via declarative `inventory_json` (`repository`, `ref`, `setup`, `command`); full execution requires Oxc Rust/CLI binary producer builds. |
| `biomejs/ecosystem-ci` | `46267aa0` | Workflow project matrix + repeated timings | 0 | 0 | **partial support** | Matrix targets map declaratively into `.commitkin.yml`, but repeated performance/benchmark timing comparisons are outside pass/fail regression checking. |
| `oven-sh/bun-ecosystem-ci` | `deeb2bfd` | Bun runtime compatibility suite | 0 | 0 | **unsupported behavior** | Tests runtime binary compatibility (`bun`) rather than package-manager dependency substitution. |
| `compiled-run/markless-ecosystem-ci` | `8eb3ce6c` | Migrated-site builds + nightly comparisons (`migrate.json`) | 0 | 0 | **partial support** | Build-only site checks fit Commitkin's `build_only` mode, while nightly historical diff storage/dashboards remain outside Commitkin's scope. |
| `utooland/utoo-ecosystem-ci` | `2915109c` | Browser + package consumer tests | 0 | 0 | **partial support** | Package consumer and headless browser workloads fit `.commitkin.yml`, while benchmark workflows (`web-bench.yml`) are out of scope. |
| `NullVoxPopuli/ember-ecosystem-ci` | `8ef5e1c7` | Nightly Ember workloads (`ecosystem-config.ts`) | 0 | 0 | **partial support** | Targets can be configured declaratively in `.commitkin.yml`; custom TS `ecosystem-config.ts` runner is not `runInRepo`. |
| `prisma/ecosystem-tests` | `c7decf44` | Multi-DB / cloud / serverless / framework matrix (1,750 files) | 0 | 0 | **unsupported behavior** | Embeds cloud/serverless deployment targets (Vercel, Cloudflare, AWS Lambda, MongoDB, CockroachDB, MySQL, MSSQL) beyond local disposable Postgres/Redis containers. |
| `robusta-rs/robusta-ecosystem-ci` | `15e4e7b0` | Java project matrix (`robusta-matrix.json`) across 3 builds | 0 | 0 | **unsupported behavior** | Java/Maven/Gradle multi-build ecosystem is outside the Downstream CI worker’s npm and Ruby ecosystems. |
| `quarkusio/quarkus-ecosystem-ci` | `c22f24b4` | Java extension builds (`context.yaml`, Maven repo deploy) | 0 | 0 | **unsupported behavior** | Java/Maven extension ecosystem and staged Maven repository deployment are outside Commitkin's scope. |
| `nodejs/citgm` | `81861c75` | Node.js smoke-testing tool (`lookup.json` catalog) | — | — | **reference only** | Standalone Node.js runtime canary tool & module catalog, not a producer library's downstream CI repo. |
| `rust-lang/crater` | `fb7d5145` | Rust compiler/ecosystem experiment runner | — | — | **reference only** | Full-ecosystem Rust compiler experiment runner (comparison architecture reference). |
| `r-lib/revdepcheck` | `fe363843` | R reverse-dependency check tool | — | — | **reference only** | R CRAN reverse-dependency comparative check tool (two-version comparison reference). |
| `JuliaCI/PkgEval.jl` | `195285a4` | Julia runtime package evaluation tool | — | — | **reference only** | Julia runtime comparative evaluation harness (reference only). |
| `Gugustinette/ecosystem-ci` | `dff68122` | Reusable TS dependency-substitution library | — | — | **reference only** | Reusable TypeScript library for dependency substitution (its `tests/fixtures/` are unit test fixtures for the library itself, not a producer's downstream suites). |
