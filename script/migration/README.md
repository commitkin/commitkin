# Comparing migration recordings

These local experiments are separate from the public migration CLI. The comparator reads two recordings per version from disk. An optional second pass uses native Codex to generate follow-up tests from the original application's recordings.

Run from the checkout with the project toolchain.

```sh
mise exec -- node script/migration/compare.mjs before-1.json before-2.json after-1.json after-2.json > comparison.json
mise exec -- node --test test/script/migration/*.test.mjs
mise exec -- python3 test/script/migration/test_generate_followups.py
```

Each file is one run, with a JSON object keyed by stable scenario names. Use synthetic data and omit credentials. The report includes raw values and should stay private.

```json
{
  "create-item": {
    "inputs": { "text": "New item" },
    "outputs": { "client": { "status": "done", "messages": ["Saved"] } },
    "calls": [
      { "boundary": "db", "operation": "insert Item", "value": { "text": "New item" } }
    ]
  }
}
```

Supply complete inputs, including fixture settings. Keep clocks, generated values and request order deterministic. Use `db` for writes, `blob` for file writes and `effect` for other durable changes. Use `http` for external requests, with `headers` and `body` inside `value`. Put stable user-visible outcomes under `outputs.client` and intermediate client events in `outputs.client.events`. An HTTP response can include status, headers and body under a named output. A raw event stream stays in the primary comparison unless a client end state is present. Use the same scenario set and capture code for all runs.

## Generate follow-up workflows

Use this second pass after capturing two original runs. The planner groups scenarios by their distinct durable operations and non-transport output keys. It suggests other scenarios with overlapping output keys as possible consumers of that state. A shared key alone cannot establish a relationship. The task asks the generator to trace real writes and reads, exercise a subsequent action after reloading, trigger automatic transitions when available, and retain an ordinary control.

Preview the task without running a model.

```sh
mise exec -- node script/migration/followups.mjs before-1.json before-2.json
```

The task contains scenario names, output keys and operation labels. Keep those free of sensitive information. Recorded payloads stay out of the task. An empty, incomplete or unstable baseline, or a baseline without durable effects, stops generation.

To generate tests, prepare an authorized, sanitized copy of the original Vitest application. Include the original `tests/characterization/` and self-contained installed `node_modules` for the Node version in use. Use regular source files and keep secrets, solutions, candidate versions and grading probes outside the copy. Use Python 3.12 or newer, the native Codex CLI and an approved model. Choose a new output directory outside the app.

```sh
mise exec -- python3 script/migration/generate_followups.py \
  /path/to/prepared-app before-1.json before-2.json /path/to/new-output --model "$MODEL"
```

This command invokes the model and can incur usage charges. The model can see application files through its tools. It works in a disposable copy with restricted filesystem access, shell networking disabled and a 15-minute time limit. The command saves the task and private event log. It exports new characterization files under `additions/` with SHA-256 hashes in `files.json`. An existing source edit, a new file outside the characterization directory or an empty test addition fails generation. Installed dependencies are disposable and excluded from source checks.

Review the additions and run the same files in isolated, offline test environments on each version. Capture derived intermediate state as observations. Reserve `inputs` for fixed starting data, scripted responses and actions. Check that the original runs are stable, the intended state is actually consumed, and missing or failed tests are accounted for before interpreting a comparison. Generation alone cannot verify a migration.

## Interpreting the result

| Verdict | Meaning |
| --- | --- |
| behavior | A persisted value, durable effect or visible result changed. Inspect before calling it a defect. |
| compatibility | A new error coincides with provider protocol changes. Verify fixture compatibility and investigate the error. |
| review | Other outgoing calls or intermediate stream details changed. |
| metadata | Only SDK or transport metadata and possibly representation details changed. |
| representation | Raw data changed but the normalized projections matched. |
| unchanged | Records matched. |
| inconclusive | An observation was missing, malformed, unstable or had different inputs. |

Exit 1 indicates at least one behavior change. Otherwise exit 2 indicates at least one compatibility or inconclusive result. Exit 0 permits lower-priority differences. Command errors may also exit nonzero. Check the JSON output and the original capture process statuses before interpreting the result.

## Assess a change in user outcomes

Use `assess.mjs` on the same four recordings for a narrow assessment of client completion and saved chat history. Its JSON adds `outcomes.counts` and `outcomes.results` to the full comparison. Each assessment applies only to the named check. A retained reply says nothing about billing, tool side effects, other fields or overall migration safety. Original findings, exit codes, compatibility flags and test failures still require review.

```sh
mise exec -- node script/migration/assess.mjs before-1.json before-2.json after-1.json after-2.json > assessment.json
```

| Outcome | Evidence |
| --- | --- |
| `regression` | A successful client now reports an error or failure status, the answer is missing from storage, or the new answer overwrites a previously retained reply. |
| `possible_improvement` | Both answers now survive an otherwise matching follow-up. Intent is unknown. |
| `expected_improvement` | The retention gain also matches a supplied expectation for this scenario. |
| `review` | Other differences, insufficient evidence for a direction, or a compatibility warning. |
| `unchanged` | The raw recordings match. |
| `inconclusive` | Invalid, missing or unstable recordings, or unequal inputs. |

For `client-completion`, capture `outputs.client.status` and any `error`. A successful client is `ready`, `done` or `success` without an error. A change to `error` or `failed` is a regression signal on the recorded inputs. Check whether the changed behavior was intended.

For `reply-retention` and `saved-answer`, record three ordered message arrays. Put the history as reloaded in `outputs.reloaded.messages`, the final client state in `outputs.client.messages` and the final persisted rows in `outputs.conversation.messages`. Each message needs a string `id`, `role` and an array of typed `parts`, optionally serialized as JSON. Record successful client statuses at reload and completion. Include `outputs.unusedReplies` when using a response script.

The follow-up must append one user question and one assistant answer. The last prior assistant reply, question and new answer must have matching parts across versions. The check recognizes a specific overwrite where the new answer takes the previous reply's ID. Retention requires an exact match between the final displayed and saved sequences with unique, nonblank IDs. The gain check also requires the earlier reloaded text to remain in order. A different generated ID or a larger row count alone is insufficient.

If a reviewer has a documented reason to expect retention, pass a JSON file as the fifth path. Key it by the exact scenario name. For example, a reviewed change request might specify the following expectation.

```json
{
  "reopen-chat": {
    "check": "reply-retention",
    "reason": "Keep the prior answer visible after sending a second message."
  }
}
```

This file records supplied intent. The tool cannot authenticate its source. Only a measured gain can match the declaration. It cannot waive a regression or convert a failing suite to a pass.

## Reading field changes

Start with `findings`. Each entry gives the scenario, its verdict, the projection (`group`), the JSON Pointer within that projection, and the recorded values. Missing `before` or `after` means the field was absent. A whole object or array added or removed appears as a single change at that path. Priorities are a suggested review order. They do not establish whether a change is a bug.

| Priority | Review first |
| --- | --- |
| 1 | New client errors, changes to visible status fields, and added, removed or numeric writes |
| 2 | Other persisted or visible differences |
| 3 | Compatibility cases, requests and intermediate transport changes |
| 4 | SDK metadata |

Within a priority, a failing `/client/status` comes first, followed by other failing status fields and newly present `/client/error` values. This keeps a failed workflow ahead of a long sequence of changed writes. Compatibility cases stay in priority 3. All field differences remain in the report.

For example, if a saved token count halved and the SDK changed its user agent, the two entries have priorities 1 and 4. Both retain the scenario verdict. Protocol differences are also available under `results[scenario].protocol`. Inconclusive scenarios have a reason instead of ranked changes. Check `counts` before relying on an empty list.

## Normalization and limits

The `raw` list under each comparable result keeps the unmodified paths and values. Writes and other calls retain their order within each group. Differences in cross-group order remain in the raw comparison. The tool separates SDK request headers, handles a rejected tool argument moving between `input` and `rawInput`, and treats an exact `{"$undefined":true}` marker in object properties as omitted. It expands serialized database `messages` arrays under `$serializedMessages`. It checks response arrays as well as individual event streams. With a terminal client view, it compares intermediate events and stream bodies separately, including single-line JSON data frames. Status and headers remain visible.

The tool recognizes version 4 UUIDs and long mixed-case alphanumeric IDs in create, insert or save operations, assistant messages, selected parts, approvals and stream starts. It also recognizes filenames containing `generated-<uuid>.`. It keeps IDs found in the inputs or declared at the same boundary on both sides literal. Other IDs receive distinct names in declaration order within each scenario. The same name follows references in `id`, `…Id`, `…ID` and `…_id` fields and generated filenames. A split, merge or reference pointing to a different generated row can therefore produce a change. Inspect `identities.before` and `identities.after` to trace a name back to its original value.

This heuristic assumes the capture declares all pre-existing identifiers in `inputs` and that declaration order is meaningful. A stable business ID that looks generated can be misclassified. Reordering or adding a declaration may produce extra differences. Arbitrary serialized payloads, prose and other reference formats need manual review. Replay stability is checked on raw values before normalization. Matching recordings only describe the exercised inputs and observed boundaries.
