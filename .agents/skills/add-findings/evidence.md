# Evidence for a public finding

## Draft an upstream comment

Read the conversation, the downstream project’s description, the report or
fix and the replay. Respect requests to avoid promotion or further contact.
Write in the first person as the owner. Assume the reader knows neither the
downstream project nor Commitkin.

- Explain what the downstream project does and how it uses the library.
  Describe what stopped working in plain language. Say who fixed it and
  whether the reader needs to do anything. If it’s still open, say what help
  is needed or what’s uncertain. A passing control alone doesn’t prove a fix
  shipped.
- Explain why you’re sharing this particular result. Show how Commitkin
  can run the project’s tests against a library PR and what that could have
  revealed before merging. Distinguish a later replay from a check on the
  original PR.
- Keep proof brief and last. Give the relevant comparison, any limits that
  affect the claim and a direct link to the evidence. Leave logs and revision
  details in the demo.

Adapt the explanation to the thread. For example, in the
[Composer exchange](https://github.com/composer/composer/pull/13100#issuecomment-7699038907)
the fix was already in lockrot.

> lockrot is a Composer plugin that flags unmaintained dependencies. It uses
> Composer to predict what an update would install. This change removed
> internal methods lockrot relied on, so it crashed before showing the plan.
> The lockrot maintainers fixed it on their side. No Composer change is needed.
>
> I’m sharing this because lockrot’s test for an ordinary update caught
> the break. I’m building Commitkin to run tests like that on a library PR
> so you can spot affected plugins before merging.
>
> I [replayed that test offline](https://github.com/commitkin/demo-composer/pull/1)
> with a reconstructed lockfile. It passed before the change, failed twice
> with it and passed again with lockrot’s fix.

## Explain the demo to maintainers

- [ ] Set the GitHub About website on both demo repositories to
  `https://www.commitkin.com`. In each description, name Commitkin, the
  intended maintainers, the library and the downstream project. Say which
  repo supplies the library change and which runs the downstream test or build.
- [ ] Start the PR title with “Commitkin demo” and name the upstream change
  and downstream test or build for readers on the Checks tab. For example,
  [Commitkin demo · Laravel #62805 against MongoDB Laravel’s whereNot test](https://github.com/commitkin/demo-laravel-framework/pull/1).
- [ ] Start the PR body with a brief explanation before the evidence, such as
  “[Commitkin](https://www.commitkin.com) runs downstream tests against a
  library PR so maintainers can spot breakage before merging.” Include the
  homepage link from the start. Edit existing copy without duplicating it.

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
- [ ] Only after verifying the production comparison and passing control,
  update the PR introduction to explain the historical change, its observed
  downstream impact and why the red check is expected.
- [ ] Signed out, read both About descriptions and the PR introduction.
  Follow all three homepage links and confirm the PR title appears on the
  Checks tab at the specific check URL.
- [ ] Review logs for secrets and private data before publishing. Open all five
  links signed out. Confirm the intended content is visible after redirects,
  including the specific check and both logs. A login page returning 200 fails
  this check. Replace transient Actions URLs with public commit permalinks
  for the recorded output and control.

## Link the live case

- [ ] Open `https://www.commitkin.com/findings/<id>` signed out. If the case
  isn't live yet, keep the homepage link. In the release handoff, list the
  demo PR and intended case URLs and flag verification and linking as pending
  after publication. This follow-up does not block the site PR.
- [ ] Once the public page shows the right comparison and editing is authorized,
  add the exact case link alongside the homepage in the PR introduction,
  avoiding duplicates. Follow it signed out from the PR to verify the case.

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
