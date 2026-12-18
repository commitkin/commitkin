# Compare two local apps

Use `commitkin compare` to check a port or refactor against an independently seeded reference. The command sends the same requests to both apps, then compares observable responses. Supply your own follow-up reads to check persisted state and side effects. A match covers only those observations and inputs.

## Try the example

From the repository root with the project's Go toolchain, Python 3 with SQLite and Node.js, run

```sh
mise exec -- go -C runner build -o ../tmp/commitkin .
mise exec -- python3 runner/testdata/compare/example.py ./tmp/commitkin
```

The script starts fresh loopback servers on dynamic ports for each case, runs the built binary, checks each exit code and shuts down both servers. The [Python reference](testdata/compare/example.py) commits a name change and an audit event in SQLite. The [Node candidate](testdata/compare/candidate.mjs) keeps its own in-memory state. Neither requires an account, a Commitkin run or a hosted service.

| Case | Observations | Exit |
| --- | --- | --- |
| match | All three responses agree after excluding the timestamp | 0 |
| status | Reference PATCH 200, candidate PATCH 500 | 1 |
| loss | Both PATCH requests return 200. The next GET reports `$/email: string -> null` | 1 |
| duplicate | Both writes and customer reads agree. The audit GET reports `$/events: array length 1 -> 2` | 1 |
| baseline | Reference PATCH 500. The candidate request and both subsequent checks are withheld | 2 |

## Run against your own apps

1. Start two **disposable test instances** on distinct ports at `127.0.0.1`. Verify the processes, disable real outbound integrations and isolate databases, queues, caches and files. Never point either port at a production tunnel or a proxy. Loopback cannot establish what an app connects to.
2. Restore separate copies of the same fixture before **every** run, including after an interruption. Seed stable IDs, clocks, tenant data and empty event logs. Check the starting state with a GET if needed. The CLI never seeds, rolls back or retries writes. A timeout can leave a change committed.
3. Review the suite as a set of real requests. Even GET endpoints can mutate data. Use synthetic credentials and data. For the sample routes, copy [checks.json](testdata/compare/checks.json) or save the following as `checks.json`.

```json
[
  {
    "name": "Rename customer", "method": "PATCH", "path": "/customers/1",
    "headers": {"X-Test-Tenant": "fixture"},
    "body": {"name": "Grace"}, "expect": 200
  },
  {
    "name": "Read saved customer", "method": "GET", "path": "/customers/1",
    "expect": 200, "show_keys": ["name", "email"], "ignore": ["/updated_at"]
  },
  {
    "name": "Read audit events", "method": "GET", "path": "/test/audit?customer=1",
    "expect": 200, "compare_headers": ["X-Test-Tenant"], "show_keys": ["events"]
  }
]
```

Run once from the repository root using the binary built above. Add `--human` for terminal output. Omit `--allow-writes` for read-only suites.

```sh
./tmp/commitkin compare --reference http://127.0.0.1:8101 \
  --candidate http://127.0.0.1:8102 --suite checks.json --allow-writes
```

For a database-backed app, expose a fixed, read-only route **only in the test environment**. For example, return the event names for customer 1 from the committed audit table in a stable order. Use a fresh read after the write and drain asynchronous jobs deterministically before responding. Avoid arbitrary SQL or code execution endpoints. Queued work, database columns and effects absent from the responses remain unverified. Two implementations can share a bug.

## Suite contract

Use a regular file containing a strict JSON array of 1–100 checks. Field names are case-sensitive. Unknown fields, duplicate keys and trailing documents are invalid. There are no scripts, substitutions, environment lookups or cookie sessions. The entire suite is validated before sending requests.

- Each check requires a unique public `name` (1–80 ASCII characters, starting with a letter or digit, then letters, digits, spaces, dots, underscores or hyphens), `method`, `path` and integer `expect`. Set the expected reference status explicitly from 200 to 499. Use a 4xx only for an intentional negative case. Reference 5xx responses always invalidate the check.
- Use `GET`, or opt into `POST`, `PATCH`, `PUT` and `DELETE` with `--allow-writes`. The optional `body` is a JSON value for non-GET requests. The CLI sets `Content-Type: application/json`. Use a root-relative ASCII path up to 8192 bytes with an optional encoded query. Only distinct literal `http://127.0.0.1:PORT` origins are accepted. No DNS, ambient proxies, redirects or automatic retries.
- Optional `headers` supplies up to 32 request headers with one printable ASCII string per name. Routing, framing, encoding and proxy headers are reserved. Optional `compare_headers` lists up to 32 response headers required on the reference. Values are compared in received order. Other headers are ignored except for body interpretation.
- JSON media types (`application/json` and `+json`) use exact decimal numbers, unordered object keys and ordered arrays. Types, missing fields and nulls are distinct. Other bodies compare byte for byte. Unsupported content encoding or malformed declared JSON makes the comparison inconclusive.
- Optional `ignore` lists up to 32 exact JSON pointers of at most 256 bytes each. Each must resolve to a non-null scalar on the reference. Only its value is ignored. Missing fields, nulls and type changes still differ. Use simple names or zero-based indexes like `/items/0/time`. No wildcards or whole-object exclusions.
- Optional `show_keys` names up to 64 public JSON keys to reveal in diagnostics at any depth. Keys here and pointer components use 1–64 ASCII letters, digits, underscores or hyphens. Other keys appear as `@0`, `@1`, etc., indexed in the sorted union of the two objects. Array indexes are zero-based. Keep check names, selected header names, exclusion paths and public keys free of secrets. The CLI omits URLs, request and response values and raw errors. Applications may log their own requests.
- Optional `concurrent` intentionally sends 2–4 identical copies per side. All reference copies must satisfy the same expectations. The next check must be a single GET. Compare competing updates using an ordered suite such as

```json
[
  {"name":"Two increments","method":"POST","path":"/counter/increment","expect":204,"concurrent":2},
  {"name":"Final count","method":"GET","path":"/counter","expect":200,"show_keys":["count"]}
]
```

Concurrent responses compare as an unordered multiset, retaining duplicates. The report gives the number of unmatched responses and sorted statuses. One run cannot guarantee simultaneous execution in the application or rule out races.

The suite and each response body are limited to 1 MiB. JSON documents allow up to 64 levels, 50,000 tokens and 1,024 bytes per number. Response headers are bounded at 64 KiB. Each request has five seconds and the sequence has one minute.

## Read the result

JSON is the default. Version 1 includes `verdict`, counts (`matched`, `different`, `inconclusive`, `skipped`) and ordered `checks`. Each check includes its name, method, expected status, copies, observed statuses, exclusions and selected headers when set, verdict and difference count. The first 12 details identify changed fields, types, lengths or other differences. A status mismatch alone establishes a difference and skips body and header comparison for that response.

| Exit | Verdict | Meaning |
| --- | --- | --- |
| 0 | `match` | Every check completed and matched |
| 1 | `different` | All checks completed and at least one differed |
| 2 | `inconclusive` | Invalid input, invalid reference, network failure, timeout or incomplete evidence |

Each step runs on the reference first. A failed reference prerequisite prevents the corresponding candidate request. Any inconclusive step stops the sequence and marks later checks skipped. **Exit 2 takes precedence** even when earlier differences were confirmed. Those differences remain in the report. After a confirmed difference, later observations continue and can reflect the earlier divergence. The output makes no claim about its cause.
