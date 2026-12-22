---
name: add-findings
description: >-
  Find and reproduce historical downstream regressions with Commitkin and add
  verified case studies to the public Findings page. Use for new findings,
  upstream issues, existing demo PRs, or drafting a comment to share an
  existing finding with upstream maintainers. Excludes code review findings.
---

# Add downstream findings

For maintainer outreach, read [Draft an upstream comment](evidence.md#draft-an-upstream-comment).
If asked only to share an existing finding, use its evidence and skip the
demo and site work below. Draft only unless the owner explicitly authorizes
posting to that thread.

Default to one verified case. Honor the requested count, ecosystem, package,
or starting URL. For example, `$add-findings find three npm regressions` selects
three cases, while `$add-findings <issue-url>` investigates that incident.
With a demo PR, audit the existing evidence first and fill only the gaps.

## Choose a real incident

- Read `config/locales/views/findings.en.yml` and search the Commitkin
  organization's demo repositories. Match the upstream change, consumer and
  symptom to avoid duplicates. Reuse an unpublished replay when possible.
  If the checkout predates Findings, inspect the current default branch and
  base site edits on a checkout containing the feature.
- Search upstream issues, merged PRs, release notes and downstream fixes for
  a concrete failure in an existing test or build. Prefer reproducible cases
  that fill coverage gaps across npm, Python, PHP, Go, Rust and Ruby.
- Trace the actual introducing commit and its parent, including backports.
  Pin the affected consumer and identify a fix or revert. A release comparison
  alone cannot establish which commit caused a regression.
- For an open search, move on from weak candidates. For a specified incident,
  report missing proof instead of silently substituting another case.

## Reproduce and verify

Read [Evidence and worked example](evidence.md) before building or reusing a demo.
Use `DOCS.md` for current ecosystem requirements and `script/compatibility/`
for local replay techniques. Some acceptance tests deliberately introduce
breakage. Never present those changes as historical incidents.

1. Reproduce locally with the original downstream test or build. Keep the
   consumer, dependencies, environment and command fixed across attempts.
   Confirm which packaged producer each attempt actually loads.
2. Use dedicated public `commitkin/demo-*` repositories. Check authorization
   before creating or editing public artifacts or changing production
   configuration. Work locally if blocked. Leave upstream projects untouched
   and never imply endorsement. This skill grants no outreach permission.
   For new and reused demos, follow the [maintainer checklist](evidence.md#explain-the-demo-to-maintainers)
   for both repositories and the PR. Update only missing or outdated fields
   in place. Preserve context, provenance, evidence, revisions, checks and
   visibility.
3. Follow **Connect a library** in `DOCS.md`. Confirm App installation,
   producer registration, consumer lockfile discovery, the generated workflow
   and successful command verification. Use an open, non-draft PR from a branch
   in the producer demo repository targeting its default branch.
4. Verify the production check, separate passing control and all public links
   against the [publication checklist](evidence.md#publication-checklist).
   If any requirement fails, withhold the site entry and report the specific
   gap. Stop once the requested count is verified or viable leads are exhausted.

## Add and check the case

- Add each verified case to `findings.cases` using the reference field guide.
  Keep existing IDs and anchors stable. Group by language, then package, in
  the project's ecosystem order. Update the index description if coverage changes.
- Update the controller test's expected count, ordered groups and related links.
  Related cases prioritize the same package, then others in the same language,
  up to two. Keep explicit expectations for real demo URLs if a repository
  name or PR number differs from the original convention. Preserve evidence
  assertions. Check the view and system tests for affected navigation.
- Run the focused checks from the repo root.

  ```sh
  mise exec -- bin/rails test test/controllers/findings_controller_test.rb test/views/findings_test.rb
  mise exec -- bin/rails test test/system/public_pages_test.rb test/system/navigation_test.rb
  ```

- Follow `AGENTS.md` for local preview. Confirm HTTP 200 on `/findings` and
  each new `/findings/<id>`. Inspect desktop and mobile grouping, anchor links,
  related cases and long diagnostic lines. Use the shared `pr-media` skill with the [local guide](../../../docs/pr-media.md)
  when preparing or updating a PR.
- Follow the [case link checklist](evidence.md#link-the-live-case) for each
  demo PR, including any pending release handoff.
- Report completed cases with evidence, checks run, rejected leads and blockers.
  Distinguish local edits from live publication. Leave merging and deployment
  to an explicit request. End with links to the changed local pages.
