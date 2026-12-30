# Commitkin Package Override Action

Run downstream tests inside your repository's **own native GitHub Actions CI environment**—preserving your exact OS runners, database service containers, native toolchains, and test commands—while deterministically swapping a single upstream dependency across **npm, Python, Go, Rust, and Ruby**.

## 3-Line Quickstart

Add `commitkin/commitkin/actions/override` right before your existing test step:

```yaml
- uses: commitkin/commitkin/actions/override@master
  with:
    ecosystem: go
    package: github.com/owner/pkg
    repo: owner/pkg
    ref: ${{ inputs.upstream_ref }}
```

Or point to a local checkout with `source-path`:

```yaml
- uses: commitkin/commitkin/actions/override@master
  with:
    ecosystem: npm
    package: my-library
    source-path: ../my-library
```

## Inputs

| Input | Required | Default | Description |
| --- | --- | --- | --- |
| `ecosystem` | Yes | — | Target ecosystem: `npm`, `python`, `go`, `rust`, or `ruby`. |
| `package` | Yes | — | Upstream package, module, crate, or gem name. |
| `source-path` | No* | `""` | Local directory containing the checked-out upstream package source. |
| `repo` | No* | `""` | Upstream GitHub `owner/repo` to checkout when `source-path` is omitted. |
| `ref` | No | `""` | Git ref, branch, tag, or commit SHA to checkout with `repo`. |
| `workdir` | No | `.` | Consumer directory containing manifests and lockfiles. |
| `verify-load` | No | `true` | Verify that the ecosystem resolves and loads the overridden package. |
| `skip-build` | No | `false` | Skip running the upstream `build` script for npm packages. |
| `commitkin-bin` | No | `""` | Path to a pre-installed `commitkin` binary. |
| `commitkin-version` | No | `""` | Pinned Commitkin release tag (e.g. `v0.2.0`) or `source`. |
| `github-token` | No | `${{ github.token }}` | Token used when fetching a private upstream `repo`. |

\* Provide either `source-path` or `repo`.

## Outputs

| Output | Description |
| --- | --- |
| `source-path` | Resolved absolute path to the upstream package source. |
| `state-file` | Path to the reversible override state JSON for `commitkin override revert`. |
| `verified` | `"true"` when load verification succeeded, `"false"` when skipped. |
| `resolved-path` | File or directory path verified by the ecosystem toolchain. |

## How Each Ecosystem Override Works

All override logic lives in the tested Go CLI (`commitkin override`), not fragile shell scripts:

- **npm / TypeScript:** Runs `npm run build` if the upstream defines a `build` script, injects `overrides` (and `resolutions` when `yarn.lock` is present) into `package.json`, swaps installed copies in `node_modules/<pkg>`, and verifies via `require.resolve` (with ESM fallback) plus SHA-256 content matching.
- **Python:** Installs upstream with `pip install --no-deps --no-build-isolation` (or `uv pip`, falling back to a high-priority `.pth` + `PYTHONPATH` hook exported to `GITHUB_ENV`), and verifies `import <module>` `__file__`.
- **Go:** Runs `go mod edit -replace <mod>=<path>` (or `go work edit -replace` when `go.work` is present) and verifies via `go list -m -json`.
- **Rust:** Writes or merges `[patch.crates-io]` in `.cargo/config.toml` (resolving single crates or workspace members) and verifies via `cargo metadata --format-version 1`.
- **Ruby:** Uses `bundle config set --local local.<gem> <path>` for git-sourced gems or a scoped `.commitkin.Gemfile` + `BUNDLE_GEMFILE` path override (exported to `GITHUB_ENV`) for registry gems, and verifies via Bundler specs and `$LOADED_FEATURES`.

Every override records backups in `state-file` and can be cleanly undone with:

```sh
commitkin override revert --state-file "$STATE_FILE"
```

## Shadowing Existing CI Workflows

To generate a safe, ready-to-run `workflow_dispatch` shadow workflow from any repository's existing `.github/workflows/*.yml`, run:

```sh
commitkin shadow-workflow \
  --ecosystem go \
  --package github.com/owner/pkg \
  --output .github/workflows/commitkin-shadow.yml
```
