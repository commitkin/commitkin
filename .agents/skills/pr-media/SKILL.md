---
name: pr-media
description: >-
  Capture and attach Commitkin screenshots and video clips when preparing or
  updating a pull request with rendered UI changes, or when PR media is requested.
  Does not cover PR review or general PR writing conventions.
---

# PR media

Show rendered changes in the PR description under `## Screenshots`:

- Include a screenshot for each changed screen or state.
- Include a short clip for each changed interaction, such as a form submit, tab switch, or toggle.
- Consider visible copy, views, styles, and JavaScript behavior when deciding what changed.
  Backend changes can also affect a rendered screen.
- For no rendered change, state `N/A` with the reason. If capture is blocked, report the blocker
  and missing evidence instead of marking it not applicable.

Use only local synthetic demo data. Capture with `npm run pr-media -- <shot-list.json>` and inspect
every PNG and WebM before uploading. Keep generated media and shot lists under ignored
`tmp/pr_media/`; attach media to GitHub instead of committing it.

Follow [media.md](media.md) for setup, Commitkin sign-in, an example shot list, and the shared capture guide.
When creating or updating a PR is already authorized, attach the inspected files as part of that
operation. A request for local media alone does not authorize creating or editing a PR.
