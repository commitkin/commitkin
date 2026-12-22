# Screenshots and clips for a PR

Use the shared `pr-media` skill with this local setup. For manual capture, see the
[CLI guide](https://github.com/justinko/pr-media/tree/v0.2.0#readme). Keep the shot list and
media in ignored `tmp/pr_media/` and inspect every PNG and WebM before attaching it.

## Prepare the checkout

Use the existing [worktree setup](../README.md#worktrees). Wait for
`bin/worktree --skip-server` to succeed before capturing in a fresh worktree. Do not point
this checkout at another checkout's database.

Start the app with `bin/dev`, or reuse this checkout's running server. Use the exact Portless
URL it prints as `baseUrl`, including its scheme and port. The hostname follows the checkout
identity, not the branch name. Use Portless and the assigned port.
See [worktrees](../README.md#worktrees) for Portless setup. Stop only servers you started
for this capture.

## Use demo data

`db/seeds.rb` creates a synthetic maintainer called `demo` in development. If that user is missing,
run `bin/rails db:seed` in this checkout.

- For a headless signed-in capture, use the development cookie. Run `bin/rails commitkin:pr_media:session_cookie` and put
  the printed object in the shot list's `cookies` array. Use the exact cookie name from this
  worktree. The task signs in as the seeded
  maintainer by default. Set `GITHUB_ID` to select another local demo user. It works in development only. Do not
  commit or share the value.
- The task also grants that user access to every local demo installation and repository for
  12 hours, because the seeded user has no GitHub token. Rerun it if a capture starts later.
- Use a separate shot-list run for each user. Record IDs vary between checkouts; follow the
  application's links and record the paths you observe.

Capture only synthetic development records. Repository visibility is checked against GitHub. Use a disposable test installation for captures that need verified consumer data.

## Example shot list

The public example shows the setup action on desktop and mobile, then opens sign-in.

```json
{
  "baseUrl": "http://YOUR-CHECKOUT.commitkin.localhost:1355",
  "shots": [
    {
      "name": "compatibility-home",
      "caption": "Downstream compatibility checks for packages.",
      "steps": [
        { "goto": "/" },
        { "highlight": "a:has-text('Get started')", "label": "Start setup" }
      ]
    },
    {
      "name": "mobile",
      "caption": "The setup action on a narrow screen.",
      "steps": [
        { "goto": "/" },
        { "highlight": "a:has-text('Get started')", "label": "Start setup" }
      ],
      "viewport": "mobile"
    }
  ],
  "clips": [
    {
      "name": "set-up-coverage",
      "caption": "Get started opens the sign-in page.",
      "steps": [
        { "goto": "/" },
        { "highlight": "a:has-text('Get started')", "label": "Start setup" },
        { "click": "a:has-text('Get started')" }
      ]
    }
  ]
}
```

## Run the example

Run `mkdir -p tmp/pr_media`, replace `baseUrl` with the URL from `bin/dev`, and save the
edited list as `tmp/pr_media/user.json`. In a fresh checkout, install the locked CLI
with `npm ci` and Chromium with `npx playwright install chromium`.

```sh
npm run pr-media -- --validate tmp/pr_media/user.json
npm run pr-media -- tmp/pr_media/user.json
```
