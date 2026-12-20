# Anonymous onboarding totals

Each row counts events for a UTC day, metric and optional referral category. Sum `total` across categories for the daily metric. A person can contribute many events. Stages have different units and can happen on different days or in a different order. These totals cannot measure unique visitors, cohorts or individual conversion.

## What counts

| Stage | Events | Interpretation |
| --- | --- | --- |
| Homepage | `homepage_viewed`, `get_started_clicked`, `connect_clicked`, `homepage_sign_in_clicked`, `homepage_cli_clicked`, `homepage_example_clicked`, `homepage_findings_clicked` | Get started and the lower Connect link go to app sign-in. Existing sessions go to Packages. Example clicks include investigation and ecosystem links. Older Connect events have no category. |
| Findings | `findings_index_viewed`, `findings_index_detail_clicked`, `findings_index_sign_in_clicked`, `finding_viewed`, `finding_check_clicked`, `finding_cli_clicked`, `finding_connect_clicked`, `finding_sign_in_clicked` | Index links to findings and investigations share one counter. All detail pages share the same counters. |
| CLI guide | `cli_viewed`, `cli_sign_in_clicked`, `cli_download_clicked` | Includes the token section’s sign-in link and binary download clicks. Shell downloads and CLI usage are outside this measurement. |
| GitHub sign-in | `sign_in_started`, `signed_in`, `signed_up`, `returning_login` | A sign-in form submission is an attempt. Each successful session counts as signed in. Only a GitHub callback that inserted the user counts as a signup. Further successful sessions for that account count as returning logins. Reverification for deletion is excluded. |
| GitHub App | `install_clicked`, `manage_access_clicked`, `installation_created` | Install and Manage access clicks indicate intent. Only a GitHub installation `created` webhook that inserts the installation counts as success. Replays, permission changes and syncs add nothing. A reinstall with a new ID can count. A missed webhook or a sync that imported the installation first can leave a gap. |
| Activation | `package_registered`, `first_package_check_completed` | A counted registration creates a pending marker for that package. Its first settled comparison with at least one execution beyond pending or incomplete consumes the marker once. A regression qualifies. |

For future GitHub outreach use a shared link such as `https://www.commitkin.com/findings?ref=github-outreach`. Only that exact tag overrides the broad referrer (`github`, `search`, `direct` for no referrer, or `other`). The page view and its instrumented actions use that page’s source. A directly tagged sign-in page can attribute the form submission. No tag follows navigation or OAuth. Successful callbacks, installation actions and activation counts have no source. Do not put personal or repository details in links.

Browser events depend on JavaScript and best-effort delivery. Reloads, repeat clicks and bots can inflate them. The same-origin endpoint limits requests to 120 per minute per IP using the existing rate limiter. Analytics rows carry no IP, URL, query, session or user identifier. The server checks the existing opt-out on both hosts. It excludes future browser actions, sign-ins and registrations from that browser. A previously counted registration can still contribute its first check. GitHub webhooks have no browser preference and count independently when analytics is enabled. Counter failures are reported and can lose events.

Local demo sign-in contributes to `signed_in` only. Seeding installations bypasses the webhook. Preview traffic and demo actions can affect local totals. Hosted demos that use real flows contribute like any other activity and cannot be separated later.

## Read-only checks

For the last seven UTC dates, including today, run this in the isolated checkout. Use `--page 2` and subsequent pages if `meta.has_more` is true.

```sh
mise exec -- bin/rails query 'AnalyticsCounter.where(day: (Time.now.utc.to_date - 6)..).order(:day, :metric, :referrer_category).select(:day, :metric, :referrer_category, :total, :exported)'
```

For an authorized production check use the read-only wrapper. This example selects yesterday.

```sh
mise exec -- bin/kamal query "'AnalyticsCounter.where(day: Time.now.utc.to_date - 1).order(:metric, :referrer_category).select(:day, :metric, :referrer_category, :total, :exported)'"
```

1. Before rollout, use a local tagged URL. Check the view and click categories, both homepage destinations and the opt-out at `/privacy#analytics`. Use the integration and system suites for synthetic GitHub callbacks and deliveries.
2. After rollout, verify the app and worker have analytics enabled. Check the first complete UTC day for expected names and bounded categories. Empty buckets have no rows. Compare sign-ins with the sum of signups and returning logins, allowing for demos and the rollout boundary.
3. The existing hourly job at minute five exports closed days. Check that closed rows become exported and compare the sum of PostHog’s `count` property for each `daily_<metric>` with the database total. Each exported event represents a bucket. Retries reuse its UUID. Check reported errors and worker health for missing totals.
