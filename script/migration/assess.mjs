// Add outcome evidence without changing the comparison or its exit status.
import { readFileSync } from "node:fs";
import { isDeepStrictEqual as equal } from "node:util";
import { compare } from "./compare.mjs";

const object = v => v !== null && typeof v === "object" && !Array.isArray(v);

function messages(list) {
  if (!Array.isArray(list)) return;
  const rows = [];
  for (const message of list) {
    if (!object(message) || typeof message.id !== "string" || typeof message.role !== "string") return;
    let { parts } = message;
    if (typeof parts === "string") {
      try {
        parts = JSON.parse(parts);
      } catch (error) {
        if (error instanceof SyntaxError) return;
        throw error;
      }
    }
    if (!Array.isArray(parts) || !parts.every(part => object(part) && typeof part.type === "string")) return;
    rows.push({ id: message.id, role: message.role, parts });
  }
  return rows;
}

function hasText(message) {
  return message?.parts.some(p => p.type === "text" && typeof p.text === "string" && p.text.trim());
}

function successful(client) {
  return ["ready", "done", "success"].includes(client?.status) && !client.error;
}

function transcript({ client, reloaded, conversation, unusedReplies }) {
  if (!successful(client) || !successful(reloaded)) return;
  if (unusedReplies !== undefined && !equal(unusedReplies, [])) return;

  const history = messages(reloaded.messages);
  const shown = messages(client.messages);
  const saved = messages(conversation?.messages);
  if (!history?.length || !shown || !saved || shown.length !== history.length + 2 ||
      !equal(shown.slice(0, -2), history)) return;

  const previous = history.at(-1), question = shown.at(-2), answer = shown.at(-1);
  if (previous.role !== "assistant" || question.role !== "user" || answer.role !== "assistant" ||
      ![previous, question, answer].every(hasText)) return;

  // A new row count or nonempty ID alone cannot demonstrate retention. Match
  // the entire reloaded prefix and both new messages within the same run.
  const ids = saved.map(m => m.id);
  if (new Set(ids).size !== ids.length || new Set(shown.map(m => m.id)).size !== shown.length) return;
  let retention;
  if (equal(saved, shown) && ids.every(id => id.trim())) {
    retention = "retained";
  } else if (equal(saved, shown.slice(0, -1))) {
    retention = "missing-answer";
  } else if (!equal(previous.parts, answer.parts) &&
             equal(saved, [...history.slice(0, -1), question, { ...answer, id: previous.id }])) {
    retention = "overwritten";
  } else {
    return;
  }
  return {
    retention,
    turn: [previous.parts, question.parts, answer.parts],
    priorText: history.slice(0, -1).map(({ role, parts }) =>
      [role, parts.filter(p => p.type === "text").map(p => p.text)]),
    evidence: { retention, reloaded: history.length, saved: saved.length,
      previousId: previous.id, savedAnswerId: retention === "missing-answer" ? null : saved.at(-1).id }
  };
}

// Compaction can leave extra messages. Refuse a gain if earlier text was
// dropped or rearranged to make room for the newly retained reply.
function preservesText(before, after) {
  let index = 0;
  for (const entry of after) {
    if (equal(entry, before[index])) index++;
  }
  return index === before.length;
}

function outcome(result, before, after, intent) {
  if (result.verdict === "inconclusive") return { verdict: "inconclusive", reason: result.reason };
  if (result.verdict === "compatibility") return { verdict: "review", reason: "Check provider compatibility" };
  if (result.verdict === "unchanged") return { verdict: "unchanged" };

  const a = before.outputs, b = after.outputs;
  if (successful(a.client) && ["error", "failed"].includes(b.client?.status)) {
    return { verdict: "regression", check: "client-completion",
      before: { status: a.client.status }, after: { status: b.client.status, error: b.client.error } };
  }

  const left = transcript(a), right = transcript(b);
  if (left && right && equal(left.turn, right.turn)) {
    const evidence = { before: left.evidence, after: right.evidence };
    if (right.retention === "missing-answer" && left.retention !== "missing-answer")
      return { verdict: "regression", check: "saved-answer", ...evidence };
    if (left.retention === "retained" && right.retention === "overwritten")
      return { verdict: "regression", check: "reply-retention", ...evidence };
    if (left.retention === "overwritten" && right.retention === "retained" &&
        preservesText(left.priorText, right.priorText) &&
        !result.visible.some(d => d.path.endsWith("/status") &&
          (["error", "failed"].includes(d.after) || d.after >= 400))) {
      return { verdict: intent ? "expected_improvement" : "possible_improvement",
        check: "reply-retention", ...evidence, ...(intent ? { intent } : {}) };
    }
  }
  return { verdict: "review", reason: "No supported directional change" };
}

export function assess(first, repeat, candidate, replay, intents = {}) {
  const comparison = compare(first, repeat, candidate, replay);
  if (!object(intents)) throw Error("Expected an intent map");
  for (const [name, intent] of Object.entries(intents)) {
    if (!Object.hasOwn(comparison.results, name) || intent?.check !== "reply-retention" ||
        typeof intent.reason !== "string" || !intent.reason.trim())
      throw Error("Invalid retention intent for " + name);
  }
  const counts = {};
  const entries = Object.entries(comparison.results).map(([name, result]) => {
    const intent = Object.hasOwn(intents, name) ? intents[name] : undefined;
    const assessment = outcome(result, first[name], candidate[name], intent);
    counts[assessment.verdict] = (counts[assessment.verdict] ?? 0) + 1;
    return [name, assessment];
  });
  return { outcomes: { counts, results: Object.fromEntries(entries) }, ...comparison };
}

if (import.meta.main) {
  const paths = process.argv.slice(2);
  if (![4, 5].includes(paths.length))
    throw Error("Expected baseline-1 baseline-2 candidate-1 candidate-2 [intents]");
  const report = assess(...paths.map(p => JSON.parse(readFileSync(p, "utf8"))));
  process.stdout.write(JSON.stringify(report, null, 2) + "\n");
  if (report.counts.behavior) process.exitCode = 1;
  else if (report.counts.inconclusive || report.counts.compatibility) process.exitCode = 2;
}
