# Evidence for a public finding

## Publication checklist

- [ ] Trace the original report or fix to the upstream revisions. Record the
  mapping from upstream source to demo commits, including any changes needed
  to package a subproject, reconstruct a lockfile or isolate a test.
- [ ] Record the consumer SHA, command, toolchain, platform and dependency
  selection. Check package-manager output, installed paths or artifact digests
  to exclude a cached release or unrelated dependency update.
- [ ] Inspect the GitHub check run's App identity and head SHA against the
  production Commitkin App and current demo PR. Confirm the check reports a
  new regression for this comparison. Correlate the consumer workflow logs
  with the same run, base and proposed merge. A local replay, generic failed
  check or stale head is insufficient.
- [ ] Verify a passing base and two fresh candidate failures with the same
  test failure or downstream compiler diagnostic. Reject setup failures,
  timeouts, flaky results and empty suites. Capture the actual diagnostic.
- [ ] Run a separate control with the documented fix or revert. Keep everything
  else fixed when possible and disclose any other differences. Preserve its
  passing output separately from the three Commitkin attempts.
- [ ] Review logs for secrets and private data before publishing. Open all five
  links signed out. Confirm the intended content is visible after redirects,
  including the specific check and both logs. A login page returning 200 fails
  this check. Replace transient Actions URLs with public commit permalinks
  for the recorded output and control.

## Field guide

Use an adjacent entry in `config/locales/views/findings.en.yml` as the template.

| Fields | What to record |
| --- | --- |
| `id`, `language`, `package`, `downstream` | Unique stable slug and exact grouping labels. Reuse existing spelling. |
| `headline`, `impact`, `change` | Name the change and affected project, describe the observed consequence, then explain the mechanism. |
| `observations` | Write specific outcomes for `base`, `candidate`, `retry` and `control`. The page renders fixed pass/fail/fail/pass badges. |
| `excerpt` | Quote a short verbatim failure using a YAML literal block. |
| `revisions`, `environment`, `test` | Demo PR base → head, relevant toolchain and target, consumer revision and test or build. |
| `scope`, `fix` | What actually ran, reconstruction limits and the change proven by the control. |
| `links` | `demo` PR, `check` GitHub check run, `output` pinned comparison log, `control` pinned passing evidence, `report` upstream issue or fix. |

## Worked example — Cython and pandas

The existing `cython` entry connects [pandas #66939](https://github.com/pandas-dev/pandas/issues/66939)
to [the demo PR](https://github.com/commitkin/demo-cython/pull/1)
and [its Commitkin check](https://github.com/commitkin/demo-cython/pull/1/checks?check_run_id=150376583305).
The demo compared `db7a3968724f → 290d5c726b54` against pandas `1026aa1ba6d0`.

The [recorded comparison](https://github.com/commitkin/demo-pandas-cython-build/blob/9b5814f9cbc4278b402c6bd759ae40a88202c403/demo/evidence/commitkin.log)
covers two extensions on musl Linux. Both built on the base. GCC 14 rejected
generated C for `tzconversion` under `-Werror=array-bounds` on both candidate
attempts. The [control](https://github.com/commitkin/demo-pandas-cython-build/blob/9b5814f9cbc4278b402c6bd759ae40a88202c403/demo/evidence/candidate-with-fix.log)
kept the candidate Cython wheel and applied the downstream pandas patch.
Both extensions built. Limit the claim to those builds and disclose the pinned
image used in place of the original floating CI image.
