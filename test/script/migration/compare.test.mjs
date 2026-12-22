import test from "node:test";
import assert from "node:assert/strict";
import { compare } from "../../../script/migration/compare.mjs";

const record = (outputs = {}, calls = []) => ({ inputs: { id: 12 }, outputs, calls });
const write = value => ({ boundary: "db", operation: "save", value });
const request = (version, data = {}) => ({
  boundary: "http", operation: "POST",
  value: { headers: { "ai-model-specification-version": version }, body: data },
});
function run(before, after, repeat = after) {
  const wrap = scenario => ({ scenario });
  return compare(wrap(before), wrap(before), wrap(after), wrap(repeat)).results.scenario;
}

test("preserves zero, false, null, missing and array order in saved data", () => {
  const saved = value => record({}, [write(value)]);
  const result = run(saved({ "a/b": 0, active: false, x: null, list: [1, 2] }),
                     saved({ active: 0, list: [2, 1] }));
  assert.equal(result.verdict, "behavior");
  assert.deepEqual(result.writes[0], { path: "/0/value/a~1b", before: 0 });
  assert.equal(result.writes.length, 5);
  assert.equal(run(saved({ a: 1, b: 2 }), saved({ b: 2, a: 1 })).verdict, "unchanged");
});

test("keeps writes prominent alongside network and SDK changes", () => {
  const capture = (version, n) => record({}, [request(version), write({ n })]);
  assert.equal(run(capture(3, 2), capture(4, 2)).verdict, "metadata");
  const result = run(capture(3, 2), capture(4, 3));
  assert.equal(result.verdict, "behavior");
  assert.equal(result.metadata.length, 1);
  assert.equal(result.writes[0].after, 3);
  assert.equal(run(capture(3, 2), record({}, [request(3)])).verdict, "behavior");
});

test("a visible failure flags behavior or a protocol compatibility check, never a pass", () => {
  const capture = (version, status) => record({ client: { status } }, [request(version)]);
  assert.equal(run(capture(3, "done"), capture(3, "error")).verdict, "behavior");
  const result = run(capture(3, "done"), capture(4, "error"));
  assert.equal(result.verdict, "compatibility");
  assert.equal(result.visible[0].after, "error");
});

test("raw streams remain primary without a terminal client view", () => {
  const capture = (body, client) => record({ client, post: {
    body, status: 200, headers: { "content-type": "text/event-stream" }
  } });
  const events = { events: [] };
  const snapshot = { ...events, messages: ["ok"] };
  assert.equal(run(capture("a", events), capture("b", events)).verdict, "behavior");
  const repeat = run(capture("a", snapshot), capture("b", snapshot));
  assert.equal(repeat.verdict, "review");
  assert.equal(repeat.transport.length, 1);
  assert.equal(run(capture("a", snapshot), capture("a", { messages: ["no"] })).verdict, "behavior");
});

test("generated identifiers preserve cross-references and raw evidence", () => {
  const a = "11111111-1111-4111-8111-111111111111";
  const b = "22222222-2222-4222-8222-222222222222";
  const capture = (id, linked) => record({ client: { id: linked } }, [write({ id })]);
  const same = run(capture(a, a), capture(b, b));
  assert.equal(same.verdict, "representation");
  assert.equal(same.raw.length, 2);
  assert.equal(run(capture(a, a), capture(b, a)).verdict, "behavior");
  const fixed = id => ({ ...capture(id, id), inputs: { id: a } });
  assert.equal(run(fixed(a), fixed(b)).verdict, "behavior");
});

test("input mismatch, missing scenarios, malformed captures and unstable replay are inconclusive", () => {
  const before = record({ text: "hi" });
  for (const after of [{ ...before, inputs: {} }, null, record(), { ...before, calls: [{}] }])
    assert.equal(run(before, after).verdict, "inconclusive");
  assert.equal(run(before, before, record({ text: "bye" })).verdict, "inconclusive");
  assert.equal(compare({ x: before }, { x: before }, {}, {}).counts.inconclusive, 1);
  assert.throws(() => compare({}, {}, {}, {}));
});

test("failed tool input moves retain changed payloads and raw structure", () => {
  const failed = props => record({ client: { state: "output-error", ...props } });
  assert.equal(run(failed({ rawInput: 1 }), failed({ input: 1 })).verdict, "representation");
  assert.equal(run(failed({ rawInput: 1 }), failed({ input: 0 })).verdict, "behavior");
});

test("an existing record ID cannot change silently", () => {
  const row = id => record({}, [{ boundary: "db", operation: "update", value: { id } }]);
  assert.equal(run(row("11111111-1111-4111-8111-111111111111"),
                   row("22222222-2222-4222-8222-222222222222")).verdict, "behavior");
});

const ids = ["AbCDefGHijklmN01", "AbCDefGHijklmN02", "AbCDefGHijklmN03", "AbCDefGHijklmN04"];

test("declarations preserve aliases, merges, splits, forward references and target order", () => {
  const [a, b, c, d] = ids;
  const rows = (first, second, target) => record({ client: { selectedId: target } }, [
    write({ parent_id: target }),
    { boundary: "db", operation: "Item.create", value: { data: { id: first } } },
    write({ id: second }),
  ]);
  const before = rows(a, b, b);
  const renamed = run(before, rows(c, d, d));
  assert.equal(renamed.verdict, "representation");
  assert.equal(renamed.identities.before[b], renamed.identities.after[d]);
  assert.notEqual(renamed.identities.before[a], renamed.identities.after[d]);
  for (const after of [rows(c, c, c), rows(c, d, c), rows(c, d, b), rows(b, a, a)])
    assert.equal(run(before, after).verdict, "behavior");
  assert.equal(run(rows(a, a, a), rows(c, d, d)).verdict, "behavior");
  assert.equal(run(rows(a, b, b), rows(c, d, "#generated-2")).verdict, "behavior");
});

test("IDs from inputs, business keys and user-authored strings stay literal", () => {
  const [a, b] = ids;
  const saved = id => record({ message: id, client: { id } }, [write({ id })]);
  assert.deepEqual(run(saved(a), saved(b)).visible, [{ path: "/message", before: a, after: b }]);
  const existing = id => ({ ...record({}, [write({ id })]), inputs: { nested: [a] } });
  assert.equal(run(existing(a), existing(b)).verdict, "behavior");
  const customer = id => record({}, [write({ id })]);
  assert.equal(run(customer("1234567890123456"), customer("1234567890123457")).verdict, "behavior");
  const user = id => record({ client: { messages: [{ role: "user", id, parts: [] }] } });
  assert.equal(run(user(a), user(b)).verdict, "behavior");
});

test("stored messages, client approvals and stream references share the same mapping", () => {
  function capture(id, approval, linked = approval, text = "hello") {
    const messages = [{ role: "assistant", id, parts: [
      { type: "text", text }, { type: "tool-write", approval: { id: approval } },
    ] }];
    const data = { type: "tool-approval-request", approvalId: linked };
    const responses = [{
      headers: { "content-type": "text/event-stream; charset=utf-8" },
      status: 200, body: "data: " + JSON.stringify(data) + "\n\ndata: [DONE]\n\n",
    }];
    return record({ client: { messages, events: [{ data }] }, responses }, [
      write({ create: { messages: JSON.stringify(messages) } }),
    ]);
  }
  const [a, b, c, d] = ids;
  const before = capture(a, b);
  const after = capture(c, d);
  assert.equal(run(before, after).verdict, "representation");
  assert.equal(run(before, capture(c, d, b)).verdict, "review");
  const text = run(before, capture(c, d, d, "edited"));
  assert.equal(text.verdict, "behavior");
  assert.equal(text.writes[0].path, "/0/value/create/messages/$serializedMessages/0/parts/0/text");
  after.outputs.responses[0].status = 500;
  assert.equal(run(before, after).verdict, "behavior");
  assert.ok(after.outputs.responses[0].body.includes(d));
  assert.equal(typeof after.calls[0].value.create.messages, "string");
});

test("invalid stored JSON and response arrays without terminal observations remain visible", () => {
  const stored = messages => record({}, [write({ messages })]);
  assert.equal(run(stored("[]"), stored("[")).verdict, "behavior");
  assert.equal(run(stored("[]"), stored([])).verdict, "behavior");
  const stream = body => record({ responses: [{ body, headers: { "content-type": "text/event-stream" } }] });
  assert.equal(run(stream("a"), stream("b")).verdict, "behavior");
});

test("rank individual changes across workflows, retaining compatibility and raw evidence", () => {
  const capture = (version, id, input, output) => ({
    a: record({ client: { text: String(version) } }, [request(version, { flag: version })]),
    b: record({ client: { id } }, [write({ id, input, output })]),
    c: record({ status: version === 3 ? 200 : 500 }, [request(version)]),
  });
  const before = capture(3, ids[0], 146, 38), after = capture(4, ids[1], 73, 19);
  const { findings, results } = compare(before, before, after, after);
  assert.deepEqual(findings.map(f => f.priority), [1, 1, 2, 3, 3, 4, 4]);
  assert.deepEqual(findings.slice(0, 2).map(f => [f.scenario, f.path, f.before, f.after]), [
    ["b", "/0/value/input", 146, 73], ["b", "/0/value/output", 38, 19],
  ]);
  assert.equal(findings.find(f => f.path === "/status").verdict, "compatibility");
  assert.equal(results.b.raw.length, 4);
  assert.ok(!findings.some(f => f.path.endsWith("/id")));
});

test("generated file links retain names, extensions and reference identity", () => {
  const a = "11111111-1111-4111-8111-111111111111";
  const b = "22222222-2222-4222-8222-222222222222";
  const blob = (id, linked, suffix = "png") => record(
    { url: "/images/generated-" + linked + "." + suffix },
    [{ boundary: "blob", operation: "put", value: { pathname: "generated-" + id + ".png" } }]
  );
  assert.equal(run(blob(a, a), blob(b, b)).verdict, "representation");
  assert.equal(run(blob(a, a), blob(b, a)).verdict, "behavior");
  assert.equal(run(blob(a, a), blob(b, b, "jpg")).verdict, "behavior");
});

test("terminal failures across scenarios precede positional writes, with evidence intact", () => {
  const rows = Array.from({ length: 90 }, (_, index) => write({ params: [index] }));
  const before = {
    bulk: record({ status: "pending" }, rows),
    http: record({ response: { status: 200 } }),
    reopened: record({ client: { status: "ready", error: null } }, rows),
    automatic: record({ client: { status: "ready" } }, rows),
  };
  const after = {
    bulk: record({ status: "done" }, rows.slice(1)),
    http: record({ response: { status: 503 } }),
    reopened: record({ client: { status: "error", error: "No reply" } }, rows.slice(1)),
    automatic: record({ client: { status: "failed" } }, rows.slice(1)),
  };
  const { findings, results } = compare(before, before, after, after);
  assert.deepEqual(findings.slice(0, 4).map(d => [d.scenario, d.path, d.after]), [
    ["automatic", "/client/status", "failed"],
    ["reopened", "/client/status", "error"],
    ["http", "/response/status", 503],
    ["reopened", "/client/error", "No reply"],
  ]);
  assert.equal(findings.filter(f => f.group === "writes").length, 270);
  assert.equal(results.reopened.raw.length, 92);
  assert.equal(results.reopened.writes.length, 90);
});

test("a compatibility warning keeps its tier and client errors coming back to normal stay secondary", () => {
  const state = (status, error, version) =>
    record({ client: { status, error } }, [request(version), write({ version })]);
  const before = { api: state("done", null, 3), ok: state("failed", "problem", 3) };
  const after = { api: state("failed", "problem", 4), ok: state("done", null, 3) };
  const { findings, results } = compare(before, before, after, after);
  assert.equal(results.api.verdict, "compatibility");
  assert.equal(findings.find(d => d.scenario === "api").path, "/client/status");
  assert.equal(findings.find(d => d.scenario === "api").priority, 3);
  assert.equal(findings.find(d => d.scenario === "ok" && d.path === "/client/error").priority, 2);
});
