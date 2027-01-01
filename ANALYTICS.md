# Web analytics and onboarding totals

## Weekly Web Analytics digest

PostHog uses individual `$pageview` and `$pageleave` events for its built-in Web Analytics reports. The browser sends these events on signed-out visits to the homepage, Findings index and details, Why Commitkin, the MCP guide and the CLI guide. Turbo previews, prefetches and fragment changes, including Back and Forward between topics, do not count. Returning from a different page counts again. While the SDK loads, completed visits keep their original timestamps and sources. Sign-in, device and account pages, signed-in views, legal pages and downloads are excluded.

The browser sends the canonical page address without queries or fragments. Recognized referrals map to GitHub, Google, Bing or DuckDuckGo. The exact `?ref=github-outreach` tag sets the GitHub source and outreach campaign. Other referring sites are omitted and may appear as direct traffic. No account details, repository data from signed-in pages or arbitrary referral paths are sent.

PostHog uses the connection IP, browser user agent, [root domain](https://github.com/PostHog/posthog/blob/91bf421c3992a75773e7b2a5194978f76b57fa22/nodejs/src/ingestion/common/cookieless/cookieless-manager.ts#L260-L263) and a daily salt to estimate visitors. Both hosts share `commitkin.com`, so PostHog can associate same-day visits across the marketing site and the app. Returning on another day can count as another visitor. Visitors sharing a network and browser configuration can count as one.

The SDK uses no persistent browser identifier. The app keeps its session cookie host-only and sets a separate, non-identifying flag to pause web analytics across hosts while signed in. Existing sessions pick up the flag on their next app request. Signing out clears the pause. Opting out at `/privacy#analytics` sets an independent signed HttpOnly preference and a browser-readable flag. Open tabs, cached pages and pending events check these flags before sending.

### Configuration and verification

1. Use the existing public `POSTHOG_PROJECT_TOKEN` and `POSTHOG_INGESTION_HOST` in production. Enable [cookieless tracking](https://posthog.com/tutorials/cookieless-tracking) in that project's Web Analytics settings before rollout. Disabled projects discard cookieless events. Development and test leave the browser integration off unless a test supplies synthetic settings.
2. The import map pins the npm package's `dist/module.slim.no-external.js` in `vendor/javascript/posthog-js.js`. Refresh its license and pin together, omit the source map reference and run the web analytics system tests to inspect the outgoing payloads. The SDK must load no remote code.
3. After deployment, check persisted pageviews, page leaves, populated web sessions and ingestion warnings. Verify the hosts, paths and sources. Check the digest after a complete UTC week. Delivery is best effort, and browser blocking and bot filtering can affect totals.
4. Separately reconcile the daily counters below. Keep these reports separate. The daily totals include different pages and signed-in activity and cannot reconstruct historical sessions.

## Anonymous onboarding totals

Each row counts events for a UTC day, metric and optional referral category. Sum `total` across categories for the daily metric. A person can contribute many events. Stages have different units and can happen on different days or in a different order. These totals cannot measure unique visitors, cohorts or individual conversion.

### What counts

| Stage | Events | Interpretation |
| --- | --- | --- |
| Homepage | `homepage_viewed`, `get_started_clicked`, `connect_clicked`, `homepage_sign_in_clicked`, `homepage_cli_clicked`, `homepage_example_clicked`, `homepage_findings_clicked` | Get started and the lower Connect link go to app sign-in. Existing sessions go to Packages. Example clicks include investigation and ecosystem links. Older Connect events have no category. |
| Findings | `findings_index_viewed`, `findings_index_detail_clicked`, `findings_index_sign_in_clicked`, `finding_viewed`, `finding_check_clicked`, `finding_cli_clicked`, `finding_connect_clicked`, `finding_sign_in_clicked` | Index links to findings and investigations share one counter. All detail pages share the same counters. |
| CLI guide | `cli_viewed`, `cli_sign_in_clicked`, `cli_download_clicked` | Includes the device code entry link and binary download clicks. Shell downloads and CLI usage are outside this measurement. |
| GitHub sign-in | `sign_in_started`, `signed_in`, `signed_up`, `returning_login` | A sign-in form submission is an attempt. Each successful session counts as signed in. Only a GitHub callback that inserted the user counts as a signup. Further successful sessions for that account count as returning logins. Reverification for deletion is excluded. |
| GitHub App | `install_clicked`, `manage_access_clicked`, `installation_created` | Install and Manage access clicks indicate intent. Only a GitHub installation `created` webhook that inserts the installation counts as success. Replays, permission changes and syncs add nothing. A reinstall with a new ID can count. A missed webhook or a sync that imported the installation first can leave a gap. |
| Activation | `package_registered`, `first_package_check_completed` | A counted registration creates a pending marker for that package. Its first settled comparison with at least one execution beyond pending or incomplete consumes the marker once. A regression qualifies. |

For future GitHub outreach use a shared link such as `https://www.commitkin.com/findings?ref=github-outreach`. Only that exact tag overrides the broad referrer (`github`, `search`, `direct` for no referrer, or `other`). The page view and its instrumented actions use that page’s source. A directly tagged sign-in page can attribute the form submission. No tag follows navigation or OAuth. Successful callbacks, installation actions and activation counts have no source. Do not put personal or repository details in links.

Browser events depend on JavaScript and best-effort delivery. Reloads, repeat clicks and bots can inflate them. The same-origin endpoint limits requests to 120 per minute per IP using the existing rate limiter. Analytics rows carry no IP, URL, query, session or user identifier. The server checks the existing opt-out on both hosts. It excludes future browser actions, sign-ins and registrations from that browser. A previously counted registration can still contribute its first check. GitHub webhooks have no browser preference and count independently when analytics is enabled. Counter failures are reported and can lose events.

Local demo sign-in contributes to `signed_in` only. Seeding installations bypasses the webhook. Preview traffic and demo actions can affect local totals. Hosted demos that use real flows contribute like any other activity and cannot be separated later.

### Read-only checks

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
