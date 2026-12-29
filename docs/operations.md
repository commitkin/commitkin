# Commitkin Operations Runbook

Internal maintainer procedures for publishing CLI/runner releases, validating offline historical investigations, and restoring production.

## Publish and deploy the CLI

1. Set `runner/VERSION` to the new stable version without the `v` prefix. Run `mise exec -- go -C runner generate .` to sync the bundled skill and design tokens, then `mise exec -- go -C runner test -race -count=1 ./...`. Review the full diff and commit messages before publishing.
2. Push the reviewed changes to `master`. Wait for both **CI** and **CLI release** to pass on that commit. From a clean, up-to-date checkout, create a new annotated tag with `git tag -a vX.Y.Z -m "Commitkin CLI vX.Y.Z"` and push it with `git push origin refs/tags/vX.Y.Z`. Substitute the release version throughout. Never move an existing tag.
3. Wait for the tag’s **CLI release** workflow to publish the four macOS and Linux binaries and `checksums.txt`. Check the release notes, including any upgrade instructions. The installer follows the latest stable GitHub release immediately.
4. Before advancing `master`, run the following command from the same checkout with authenticated GitHub CLI, push access and the usual Kamal deployment credentials.

```sh
mise exec -- bin/release-cli vX.Y.Z
```

This command deploys the tagged application to production. It checks the tag, push workflows, release assets and checksums first. After deployment it verifies the live revision, health checks, four downloads, generated workflow and previously pinned Linux runner. Only then does it push a checksum-only commit to `master` and wait for CI. Existing customer workflows keep their pins.

If a check fails, inspect the reported failure and any private deployment log before retrying. Rerun the same command from a clean checkout. It verifies completed steps, skips an already deployed revision and can retry an interrupted push of the exact checksum commit. If CI fails after the push, the commit remains on `master`. Resolve the failure and check CI again. Ordinary application deploys do not require this command.

For a native macOS check, open **Actions → CLI release → Run workflow** and select the branch to test. The manual run builds the same targets and executes the installed macOS binary. It cannot publish a release. Automatic checks and releases do not wait for a macOS runner.

## Validate historical investigations

Use an isolated copy of the offline Ruby evaluation archive. Keep each agent limited to one sanitized case, the skill and no network, repository history, earlier submissions or published explanations. Seal its diagnosis and proposed patch before grading. Run the unchanged harness independently with the pinned inputs and record each attempt. Keep logs and submissions outside Git.

The optional Go replay test consumes two newline-delimited JSON ledgers in `COMMITKIN_INVESTIGATION_REPLAY_DIR`. Use `prior.jsonl` for the previous comparison and `measurements.jsonl` for the fresh base, two candidate attempts and patched candidate for each of the 15 cases. Each verification row records `case`, `phase` (verification), `side`, `exit`, `monotonic_seconds`, a relative `log` path and `patch_sha256` when patched. The offline harness logs mark the changed side with `OVERLAY consumer` or `OVERLAY candidate`. Run `mise exec -- go -C runner test -count=1 -v -run TestInvestigationReplays`. This tests result interpretation against earlier failures. Exercise the packaged CLI separately with real pinned revisions.

Record investigation and verification times separately. Keep model and token usage, any estimated cost and measured billing in distinct fields. Treat missing measurements as unknown. Never give the agent the scoring key or use earlier success rates to describe a new run.

## Restoring production

For the first deployment of self-service deletion, create `/mnt/commitkin/rails_storage/erasures/` and `/var/backups/commitkin/erasures/` with the same owner and permissions as the Rails storage directory and create an empty `.initialized` file inside each directory. The application writes and syncs both copies before marking a receipt complete. Include the backup directory and marker in off-host backups. On a restore, recover that file with the current journal. Startup stops if the marker or a journal entry for a completed database receipt is missing.

Keep the current `storage/erasures/` journal on persistent storage and retain its independent copy under `/var/backups/commitkin/erasures/`. Journal files contain keyed owner and installation fingerprints and local record IDs. Preserve the key material for the environment. Before restoring, stop web and job processes, recover the latest journal from outside the restore set, and restore the database. Never replace the current journal with an older snapshot. If its completeness cannot be verified, keep traffic and workers offline. Start the current release with its normal entrypoint, which migrates, reapplies completed erasures, and scrubs legacy deliveries and detached evidence before starting Rails. Restore the cache, queue and cable databases empty so stale access entries and jobs cannot be replayed.

## Hetzner Cloud firewall

Production (`commitkin-production`, server ID `178384677`, `128.140.123.211`) is protected by the `commitkin-production` Hetzner Cloud Firewall (`12525148`), which keeps SSH (`tcp/22`) and ICMP open while restricting HTTP (`tcp/80`) and HTTPS (`tcp/443`) exclusively to Cloudflare’s published IPv4 and IPv6 ranges (`https://www.cloudflare.com/ips-v4`, `https://www.cloudflare.com/ips-v6`).

If Cloudflare publishes new edge IP ranges, refresh the firewall rules with `hcloud --context commitkin`:

```sh
python3 - <<'PY' > /tmp/commitkin-firewall-rules.json
import json, urllib.request
ips = []
for url in ("https://www.cloudflare.com/ips-v4", "https://www.cloudflare.com/ips-v6"):
    ips.extend(line.strip() for line in urllib.request.urlopen(url).read().decode().splitlines() if line.strip())
rules = [
    {"description": "SSH", "direction": "in", "protocol": "tcp", "port": "22", "source_ips": ["0.0.0.0/0", "::/0"]},
    {"description": "ICMP", "direction": "in", "protocol": "icmp", "source_ips": ["0.0.0.0/0", "::/0"]},
    {"description": "HTTP (Cloudflare)", "direction": "in", "protocol": "tcp", "port": "80", "source_ips": ips},
    {"description": "HTTPS (Cloudflare)", "direction": "in", "protocol": "tcp", "port": "443", "source_ips": ips},
]
print(json.dumps(rules, indent=2))
PY
hcloud --context commitkin firewall replace-rules commitkin-production --rules-file /tmp/commitkin-firewall-rules.json
rm -f /tmp/commitkin-firewall-rules.json
```
