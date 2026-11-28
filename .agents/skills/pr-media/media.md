# Screenshots and clips for a PR

## Prepare the checkout

Use the existing [worktree setup](../../../README.md#worktrees). Wait for
`bin/worktree --skip-server` to succeed before capturing in a fresh worktree. Do not point
this checkout at another checkout's database.

Start the app with `bin/dev`, or reuse this checkout's running server. Use the exact Portless
URL it prints as `baseUrl`, including its scheme and port. The hostname follows the checkout
identity, not the branch name. Portless is required; do not assume port 3000.
See [worktrees](../../../README.md#worktrees) for Portless setup. Stop only servers you started
for this capture.

## Use demo data

`db/seeds.rb` creates a synthetic maintainer called `demo` in development. If that user is missing,
run `bin/rails db:seed` in this checkout.

- GitHub sign-in cannot run headlessly. Run `bin/rails commitkin:pr_media:session_cookie` and put
  its printed `{"name", "value"}` object in the shot list's `cookies`. It signs in as the seeded
  maintainer by default. Set `GITHUB_ID` to select another local demo user. It works in development only. Do not
  commit or share the value.
- The task also marks the user's installations as just synced, so `/installations` does not
  queue a GitHub sync with the seeded placeholder token. Rerun it if a capture starts an hour
  or more later.
- Use a separate shot-list run for each user. Record IDs vary between checkouts; follow the
  application's links and record the paths you observe.

Capture only synthetic development records. Repository visibility is checked against GitHub. Use a disposable test installation for captures that need verified consumer data.

## Write a shot list

Save a JSON shot list under `tmp/pr_media/`. This public example records the path from the landing page to sign-in.

```json
{
  "baseUrl": "http://YOUR-CHECKOUT.commitkin-checks.localhost:1355",
  "shots": [
    { "name": "compatibility-home", "caption": "Downstream compatibility checks for Ruby gems.", "steps": [{ "goto": "/" }] }
  ],
  "clips": [
    { "name": "set-up-coverage", "caption": "Open GitHub sign-in to set up coverage.", "steps": [
      { "goto": "/" }, { "click": "a:has-text('Set up coverage')" }
    ] }
  ]
}
```

Use the cookie name the task prints; linked worktrees append their identity to it. Replace
`baseUrl` with the printed URL. For record pages, follow the application's links and use the
paths you observe. Change the shots and interactions to show the actual PR changes.

## Capture and inspect

From the repository root, install the locked CLI and its matching Chromium, then run the example.

```sh
npm ci
npx playwright install chromium
npm run pr-media -- tmp/pr_media/user.json
```

On Linux, install Chromium with `npx playwright install --with-deps chromium`.
Open the PNG and play the WebM before attaching them. See the [PR media v0.1.0 guide](https://github.com/justinko/pr-media/tree/v0.1.0#readme) for the shot-list format, output paths, and GitHub attachment instructions.
