# Commitkin Downstream CI Action

Add trustworthy, zero-maintenance **Downstream CI** to any producer repository in ~25 lines of YAML—with zero edits required in downstream repositories.

## Quickstart

1. Add a minimal `.commitkin.yml` to your producer repository (or generate both files with `commitkin init --suite owner/consumer --workflow --write`):

   ```yaml
   version: 1
   suites:
     my-consumer:
       repo: owner/my-consumer
       ref: main
       test: pnpm test
   ```

2. Add `.github/workflows/downstream-ci.yml`:

   ```yaml
   name: Downstream CI

   on:
     workflow_dispatch:
       inputs:
         suite:
           description: Optional single suite name to run
           required: false
           default: ""
         base:
           description: Base Git ref
           required: false
           default: main
         candidate:
           description: Candidate Git ref
           required: false
           default: HEAD

   permissions:
     contents: read

   jobs:
     downstream:
       runs-on: ubuntu-latest
       steps:
         - uses: actions/checkout@v4
           with:
             fetch-depth: 0

         - uses: commitkin/commitkin/actions/downstream-ci@master
           with:
             base: ${{ inputs.base || 'main' }}
             candidate: ${{ inputs.candidate || 'HEAD' }}
             suite: ${{ inputs.suite || '' }}
             concurrency: "2"
             result-out: downstream-ci-result.json

         - if: always()
           uses: actions/upload-artifact@v4
           with:
             name: downstream-ci-result
             path: downstream-ci-result.json
             if-no-files-found: ignore
   ```

The action writes a Markdown verdict table directly to the GitHub Actions Step Summary (including pinned SHAs, verified loaded packages/compiled binaries, collapsible error diffs by failing phase, and an exact `commitkin replay` command).
