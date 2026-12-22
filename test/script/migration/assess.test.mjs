import test from "node:test";
import assert from "node:assert/strict";
import { assess } from "../../../script/migration/assess.mjs";
import { compare } from "../../../script/migration/compare.mjs";

const message = (role, id, text) => ({ role, id, parts: [{ type: "text", text }] });
const store = m => ({ ...m, parts: JSON.stringify(m.parts) });
const intent = { chat: { check: "reply-retention", reason: "Keep both answers after a follow-up." } };

function chat(retain) {
  const history = [
    message("user", "first", "Which station?"),
    message("assistant", retain ? "saved" : "", "Central"),
  ];
  const question = message("user", "second", "What time?");
  const answer = message("assistant", "next", "Five");
  const messages = [...history, question, answer];
  const saved = retain ? messages : [history[0], question, { ...answer, id: "" }];
  return structuredClone({
    inputs: { destination: "Central" }, calls: [],
    outputs: {
      reloaded: { status: "ready", messages: history },
      client: { status: "ready", messages },
      conversation: { messages: saved.map(store) },
      unusedReplies: [],
    },
  });
}

function run(a, b, declared, repeat = b) {
  return assess({ chat: a }, { chat: a }, { chat: b }, { chat: repeat }, declared).outcomes.results.chat;
}

test("compares actual retention and requires an explicit matching reason for intent", () => {
  const before = chat(false), after = chat(true);
  const gain = run(before, after);
  assert.equal(gain.verdict, "possible_improvement");
  assert.equal(gain.check, "reply-retention");
  assert.equal(gain.before.retention, "overwritten");
  assert.equal(gain.after.retention, "retained");
  assert.equal(gain.after.saved, 4);
  const expected = run(before, after, intent);
  assert.equal(expected.verdict, "expected_improvement");
  assert.deepEqual(expected.intent, intent.chat);
  assert.throws(() => run(before, after, { unknown: intent.chat }), /Invalid/);
  assert.throws(() => run(before, after, { chat: { check: "reply-retention", reason: " " } }), /Invalid/);
  assert.equal(run(before, before, intent).verdict, "unchanged");
});

test("a reverse change and a missing saved answer are regressions despite declared intent", () => {
  const good = chat(true);
  assert.equal(run(good, chat(false), intent).verdict, "regression");
  const missing = chat(true);
  missing.outputs.conversation.messages.pop();
  const result = run(good, missing, intent);
  assert.equal(result.check, "saved-answer");
  assert.equal(result.verdict, "regression");
  assert.equal(result.after.savedAnswerId, null);
});

test("more rows cannot compensate for changed content, broken identities or failed steps", () => {
  for (const change of [
    o => { o.conversation.messages[0].parts = "malformed"; },
    o => { o.conversation.messages[1].id = "wrong"; },
    o => { o.client.messages[1].id = o.conversation.messages[1].id = "first"; },
    o => { o.client.messages[0].parts[0].text = "different"; o.conversation.messages[0] = store(o.client.messages[0]); },
    o => { o.client.messages[1].parts[0].text = "different"; o.conversation.messages[1] = store(o.client.messages[1]); },
    o => { o.client.messages[3].parts[0].text = "Six"; o.conversation.messages[3] = store(o.client.messages[3]); },
    o => { o.conversation.messages.reverse(); },
    o => { o.unusedReplies.push("skipped"); },
    o => { o.http = [{ status: 503 }]; },
  ]) {
    const before = chat(false), after = chat(true);
    before.outputs.http = after.outputs.http = [{ status: 200 }];
    change(after.outputs);
    assert.equal(run(before, after, intent).verdict, "review");
  }
});

test("a new identifier by itself provides no evidence of retaining history", () => {
  const before = chat(false), after = chat(false);
  after.outputs.conversation.messages.at(-1).id = "new";
  assert.equal(run(before, after, intent).verdict, "review");
});

test("terminal errors outrank gains while unstable and protocol cases stay unresolved", () => {
  const before = chat(false), after = chat(true);
  after.outputs.client.status = "error";
  const lost = run(before, after, intent);
  assert.equal(lost.check, "client-completion");
  assert.equal(lost.verdict, "regression");
  assert.equal(run(before, after, intent, before).verdict, "inconclusive");
  assert.equal(assess({ chat: before }, { chat: before }, {}, {}).outcomes.counts.inconclusive, 1);
  const call = version => ({ operation: "POST", boundary: "http",
    value: { headers: { "ai-model-specification-version": version } } });
  before.calls.push(call(3));
  after.calls.push(call(4));
  assert.equal(run(before, after, intent).verdict, "review");
});

test("scoped assessments leave other changes, raw findings and original verdicts intact", () => {
  const before = { chat: chat(false) }, after = { chat: chat(true) };
  const charge = amount => ({ boundary: "db", operation: "save", value: { amount } });
  before.chat.calls.push(charge(100));
  after.chat.calls.push(charge(200));
  const { outcomes, ...raw } = assess(before, before, after, after, intent);
  assert.deepEqual(raw, compare(before, before, after, after));
  assert.equal(raw.counts.behavior, 1);
  assert.ok(raw.findings.some(d => d.path.endsWith("/amount") && d.after === 200));
  assert.equal(outcomes.results.chat.check, "reply-retention");
});
