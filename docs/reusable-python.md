# Reuse downstream Python tests locally

An application maintainer lists the existing pytest command for each distribution in a single file. Any producer can use the CLI and its own Docker installation to compare builds. This path needs no Commitkin login, GitHub App, hosted service, CI changes or downstream runner. It runs no agent and publishes nothing.

## Try it from a clean checkout

Use Git, Python 3, Docker with Linux containers and the Go version in [runner/go.mod](../runner/go.mod). Build the CLI from this revision. Review the [fictional fixture and setup](../script/compatibility/reusable_python.py) before running it. Dependency preparation downloads public packages from PyPI.

```sh
mkdir -p tmp
mise exec -- go -C runner build -o ../tmp/commitkin .
docker pull python:3.13-bookworm
python3 script/compatibility/reusable_python.py tmp/commitkin > tmp/reusable-demo.jsonl
```

With Go already on PATH, omit `mise exec --`. To use a reviewed Python 3.13 image already on disk, omit the pull and pass `--image sha256:…` to the script. The CLI uses local image IDs and never pulls or builds an image. The demo creates two disposable Git checkouts, verifies both dependencies of the fictional invoice app and checks the unchanged working tree. It then changes a fixture producer from two units to four. The original invoice assertion passes on base, fails twice on the candidate and passes on rollback. A stale config and an invalid file produce two final gaps. Each line is independent JSON. A successful demo exits 0 after checking the expected command exit codes.

Add `--edge-cases` to the script to exercise missing and wrong installations, all tests skipped, no observed import and no tests collected. It compares revisions with different build dependency pins, replays the comparison offline and checks that a module already loaded by pytest counts only when the consumer explicitly imports it.

## Offer tests from an application

From the consumer Git root, preview what Commitkin can infer from literal install and pytest steps in GitHub Actions. It never runs workflows. Review the proposal, then use `--write` to create a new file. Both commands refuse to replace an existing file. Use `--human` for a terminal summary or omit it for JSON including the preview.

```sh
commitkin init --ecosystem python --package example-measures --package example-rates --human
commitkin init --ecosystem python --package example-measures --package example-rates --write
```

Edit and review `.commitkin.yml` at the repository root. A complete version 1 example follows.

```yaml
version: 1
ecosystem: python
runtime: "3.12"
workdir: .
setup:
  - pip install -e ".[test]"
dependencies:
  example-measures: pytest
  example-rates: python -m pytest -q tests/test_invoice.py::test_total
```

- Required fields are integer `version: 1`, `ecosystem: python`, a nonempty list of `setup` steps and a nonempty `dependencies` map. Distribution names ignore case and normalize runs of periods, underscores and hyphens. A duplicate after normalization is invalid. Each distribution has one command. Bare pytest respects the project’s suite configuration. Paths, node IDs and quoted selectors can narrow the suite.
- Optional `workdir` defaults to the root. Use a clean relative directory without parent traversal. Optional `runtime` is the Python minor version from `"3.11"` through `"3.14"`, default `"3.12"`. Pull the corresponding `python:3.12-bookworm` image, or supply an existing trusted Python image by immutable `--image` ID. The adapter checks the interpreter version.
- Optional `services: [postgres:18]` provides a new isolated database and `DATABASE_URL` for each attempt. Review and pull `postgres:18` locally first. Other services, environments, system package installs and custom image builds are unsupported. No services are started during setup.
- Use `pip install` or `python -m pip install`. Use the project’s own requirements and pin releases, for example `pip install -r requirements.txt`. Use `pytest` or `python -m pytest` for tests. Commands are literal arguments with simple single or double quotes. Shell expressions, expansions, pipes and chained commands are rejected. The file allows 32 setup steps, 128 dependencies and 512 bytes per command. Unsupported options and unknown fields stop selection.
- CI inference proposes one job. Check its working directory, extras, runtime, services, matrix choices and test scope manually. Conditional steps, credentials, task wrappers and custom workflow logic can require manual setup. The fallback suggests a test extra and pytest. No proposal itself constitutes opt-in.

After reviewing the files, verify that setup installs the intended distribution and that the selected tests actually import it. Run once for each distribution.

```sh
commitkin verify --ecosystem python --package example-measures --release 1.0 --allow-setup --human
commitkin verify --ecosystem python --package example-rates --allow-setup
```

`--release` requires that exact PyPI release to have been installed by the declared setup. It never adds a missing dependency. Without it, the result records the selected version, including local fixture packages. SCM-derived version metadata can be missing in archives. Use `--consumer-version 1.2.0` or `--producer-version 2.0.0.dev0` only when the reviewed backend accepts `SETUPTOOLS_SCM_PRETEND_VERSION`. The producer override applies to both builds. Report any supplied values alongside the SHAs.

## Find tests and compare a producer change

```sh
commitkin discover --ecosystem python --package example-measures
commitkin discover --ecosystem python --package example-measures --consumer example/invoices --human
```

Without names, discovery examines up to 25 public GitHub repositories tagged with the optional `commitkin` topic. This is a bounded search and may miss consumers. Alternatively repeat `--consumer owner/repo` up to 25 times. It resolves public HEADs, reads the pinned files and reports targets and gaps without running code, checking Docker readiness or using credentials. GitHub’s anonymous request limits apply. A repository name, topic or setup recipe alone cannot authorize execution.

From the producer Git root, in an interactive terminal you can pass the public repository or local checkout directly (`commitkin check example/invoices` or `commitkin check ../invoices`) to infer the ecosystem, review the pinned revision and `.commitkin.yml`, verify the local Docker image, and approve setup interactively. For non-interactive runs, use the returned full consumer SHA and config SHA-256. Review that exact checkout, file, dependency inputs, test code and producer changes before granting `--allow-setup`. The following names are fictional. Substitute the actual values.

```sh
commitkin check example/invoices --consumer-sha "$CONSUMER_SHA" \
  --expect-config "$CONFIG_SHA256" --allow-setup
commitkin check example/invoices --consumer-sha "$CONSUMER_SHA" \
  --expect-config "$CONFIG_SHA256" --base "$BASE_SHA" --head "$HEAD_SHA" --allow-setup
```

The default base is local HEAD. The candidate is the current working tree including non-ignored new files. A pinned pair uses full lowercase 40-character commit IDs available in the local repository. The producer must have a root `pyproject.toml` with the same `[project].name` on both sides. An explicit `--package` must agree. Use a fresh checkout with no credentials, sensitive files, uncommitted conflicts, submodules or sparse paths. Inputs are bounded to 50,000 files per checkout, 384 MiB per consumer and 128 MiB per committed producer. Unsupported paths and unavailable commits produce gaps. A public source uses GitHub’s archive for the selected SHA. Git export rules can affect its contents.

### Try an unmerged file

Use an explicit local consumer checkout, or overlay one local file on a reviewed public pin. Both paths mark the inputs as local or overlaid. They provide no evidence of published opt-in. An existing origin must agree with the requested owner and name. In a Git checkout with no origin the supplied name is a local label.

```sh
commitkin discover --ecosystem python --package example-measures --consumer-dir ../invoices
commitkin check --ecosystem python --consumer example/invoices --consumer-dir ../invoices --allow-setup
commitkin verify --ecosystem python --package example-measures --public --consumer example/invoices \
  --consumer-sha "$CONSUMER_SHA" --config ../proposal/.commitkin.yml --allow-setup
```

Use `--expect-config` to reject a changed config even before setup. Local evidence includes the HEAD and a digest of the actual source files. It covers only those inputs. Every execution measures tests again. Running `commitkin check --consumer owner/repo` without anonymous options retains [connected discovery and check behavior](../DOCS.md#check-a-working-tree-locally). Go’s `discover --module`, `migrate init` and `migrate verify` are unchanged.

## Trust, cost and evidence

Use only reviewed code and dependency sources. Pip, build backends, pytest plugins and tests can run arbitrary code. Networked preparation receives a read-only consumer snapshot. A separate preparation step downloads binary build dependencies from the producer manifests without receiving producer files. The runner mounts private scratch copies, never a checkout or Git history. It passes no host credentials. Use a trusted local Docker installation and images without embedded secrets. Container isolation limits access. Untrusted code running in a test process can still influence its own reports.

Producer wheels build offline. Identical build requirements share one download. When requirements differ, each revision gets its own set of build dependencies. The report records each revision’s requirements and archive digest. Fresh non-root containers install one wheel at a time with dependency resolution disabled, check its digest and installed files, run `pip check`, and observe imports during collection and test execution. A collection-time import counts only when a test from that module runs through its call phase. Imports confined to modules deselected by `-k` or `-m` do not count. The test network is disabled except for the optional internal database network. Original consumer files and unrelated installed distributions are checked for changes. Builds needing additional dynamic downloads or modified consumer files can fail setup. Import evidence alone does not establish coverage of changed lines.

By default temporary inputs are removed. Use `--cache-dir DIR` to retain prepared dependencies outside all checkouts, in a dedicated private directory with mode 0700. It can hold source and installed code. Keep it private and trusted. The cache checks content hashes and keys the prepared environment to the source, config, selected package, image, platform, relevant options and adapter. Use `--offline-setup` with the same cache to reject a miss. Public source retrieval still contacts GitHub. For offline replay use local checkouts, local images and a matching cache. Fresh resolution of unpinned packages can drift.

Read the JSON on every exit. Keep it separate from the maintained config and [verified setup recipes](../DOCS.md#shared-setup-registry). It records revisions, digests, environment, timing, actual versions and loaded files, selected test identities by digest, counts and failures per attempt. Use `--verbose` only for private local logs.

| Exit | Meaning |
| --- | --- |
| 0 | Preview, created file, complete discovery or a passing measured suite. Discovery runs no tests. |
| 1 | Regression. Both the wheel and installed files differed between builds. A passing base, two matching candidate test failures and a passing rollback used the same test identities and other dependencies. |
| 2 | Review the gap or incomplete evidence. Includes malformed or stale config, missing setup, failed verification, failed base, all skipped, no observed import and inconclusive comparisons. |

Run one complete `check` with networked preparation before using `check --offline-setup`. A consumer-only `verify` prepares the app but has no producer build requirements to download.

## Discover setup recipes

To compare a consumer with an exported setup recipe, select one pinned revision at a time. Use `--ecosystem` with `npm`, `python`, `go`, `rust` or `ruby` and a local exported `commitkin.setup_recipe.v1` JSON bundle. The example assumes a reviewed local checkout.

```sh
commitkin discover --ecosystem python --package example-measures \
  --consumer example/invoices --consumer-dir ../invoices --registry ../recipes.json
```

Read `targets[0].source`, `gap`, `revision`, `config_sha256` and the optional recipe. A maintained manifest takes priority, including when malformed or missing the selected distribution. Otherwise an exact matching recipe takes priority over a CI suggestion and the existing fallback. Stale recipes are gaps. Registry defaults are review inputs for `init --registry FILE`. A proposal from CI or a recipe is never silently executed as a public opt-in.

For a reviewed Python target, verify its release against the same consumer revision and config digest before checking pinned producer commits. Review the inputs again if the revision or config changes. See [the shared workflow](reusable-downstream.md) for supported commands, examples and limits across ecosystems.
