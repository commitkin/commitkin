// Offline migration experiment. Accept two complete runs per version.
import { readFileSync } from "node:fs";
import { isDeepStrictEqual as equal } from "node:util";

const object = v => v !== null && typeof v === "object" && !Array.isArray(v);
const missing = Symbol("absent");
const escape = name => name.replaceAll("~", "~0").replaceAll("/", "~1");

function changes(a, b, path = "", out = []) {
  if (a === b) return out;
  if ((object(a) && object(b)) || (Array.isArray(a) && Array.isArray(b))) {
    for (const key of new Set([...Object.keys(a), ...Object.keys(b)])) {
      changes(Object.hasOwn(a, key) ? a[key] : missing,
              Object.hasOwn(b, key) ? b[key] : missing,
              path + "/" + escape(key), out);
    }
  } else {
    const change = { path };
    if (a !== missing) change.before = a;
    if (b !== missing) change.after = b;
    out.push(change);
  }
  return out;
}

function valid(r) {
  return object(r) && Object.hasOwn(r, "inputs") && object(r.outputs) &&
    Array.isArray(r.calls) && (r.calls.length > 0 || Object.keys(r.outputs).length > 0) &&
    r.calls.every(c => object(c) && typeof c.operation === "string" &&
      typeof c.boundary === "string" && Object.hasOwn(c, "value"));
}

const uuid = /^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/i;
const filename = /generated-([a-f0-9-]{36})(?=\.)/gi;
const identifier = /^(?:id|.*(?:Id|ID|_id))$/;
const fileField = /url$|^pathname$|^content$/i;
const opaqueId = /^(?:aitxt-)?(?=.*[A-Z])(?=.*[a-z])[a-zA-Z0-9]{16,}$/;

// Expand only the known serialized message field. Keep it distinct from a
// change in storage type, and leave malformed values available for comparison.
function messages(value) {
  try {
    const list = JSON.parse(value);
    if (Array.isArray(list) && list.every(m => object(m) && typeof m.role === "string"))
      return { $serializedMessages: list };
  } catch (error) {
    if (!(error instanceof SyntaxError)) throw error;
  }
  return value;
}

function prepare(record) {
  const declarations = new Map();
  function declare(id, origin = "record") {
    if (!declarations.has(id) && typeof id === "string" && (uuid.test(id) || opaqueId.test(id)))
      declarations.set(id, origin);
  }
  function visit(v, key, stored) {
    if (Array.isArray(v)) return v.map(x => visit(x, key, stored));
    if (typeof v === "string") {
      if (stored && key === "messages") v = messages(v);
      if (fileField.test(key))
        for (const [, id] of v.matchAll(filename)) if (uuid.test(id)) declare(id);
    }
    if (!object(v)) return v;
    if (v.role === "assistant" && Array.isArray(v.parts)) {
      declare(v.id);
      for (const part of v.parts) {
        if (part?.type === "reasoning" || part?.type === "text") declare(part.id);
        if (typeof part?.type === "string" && part.type.startsWith("tool-")) declare(part.approval?.id);
      }
    }
    const keys = Object.keys(v).filter(k => !equal(v[k], { $undefined: true }));
    const value = Object.fromEntries(keys.sort().map(k => [k, visit(v[k], k, stored)]));
    // Failed tool UI parts can move the rejected arguments between these keys.
    if (value.state === "output-error" && Object.hasOwn(value, "rawInput") &&
        !Object.hasOwn(value, "input")) {
      value.input = value.rawInput;
      delete value.rawInput;
    }
    return value;
  }

  // Declare generated IDs before following any references. A foreign key
  // recorded before its target must not decide which generated row it means.
  for (const { boundary, operation, value } of record.calls) {
    if (boundary !== "db" || !/^(?:\w+\.)?(insert|create|save)\b/i.test(operation)) continue;
    for (const row of [value].flat()) {
      declare(row?.id);
      if (operation.endsWith(".create")) declare(row?.data?.id);
    }
  }
  const calls = record.calls.map(c => visit(c, "", c.boundary === "db"));
  const outputs = visit(record.outputs, "", false);
  const events = outputs.client?.events;
  if (Array.isArray(events)) {
    for (const event of events) {
      const data = event?.data ?? event;
      if (data?.type === "start") declare(data.messageId, "stream");
      if (data?.type === "tool-approval-request") declare(data.approvalId, "stream");
      if (["reasoning-start", "text-start"].includes(data?.type)) declare(data.id, "stream");
    }
  }
  return { calls, outputs, declarations };
}

function normalize(a, b) {
  const left = prepare(a), right = prepare(b);
  const inputs = JSON.stringify(a.inputs);
  let prefix = "#generated-";
  const source = JSON.stringify([a, b]);
  while (source.includes(prefix)) prefix = "#" + prefix;

  // Keep inputs and IDs shared at the same boundary literal. Assign a distinct
  // name per remaining declaration, so splits, merges and relinks survive.
  function aliases(side, other) {
    const ids = new Map();
    for (const [id, origin] of side.declarations) {
      if (!inputs.includes(id) && other.declarations.get(id) !== origin)
        ids.set(id, prefix + (ids.size + 1));
    }
    return ids;
  }
  const before = aliases(left, right), after = aliases(right, left);
  return {
    left: project(left, before), right: project(right, after),
    identities: { before: Object.fromEntries(before), after: Object.fromEntries(after) }
  };
}

function substitute(value, ids, key = "") {
  if (Array.isArray(value)) return value.map(v => substitute(v, ids, key));
  if (object(value)) return Object.fromEntries(Object.entries(value).map(([k, v]) =>
    [k, substitute(v, ids, k)]));
  if (typeof value !== "string") return value;
  if (identifier.test(key)) return ids.get(value) ?? value;
  if (fileField.test(key)) return value.replace(filename, (match, id) =>
    ids.has(id) ? "generated-" + ids.get(id) : match);
  return value;
}

// Only demote event streams when the capture also includes a client outcome.
// Keep opaque frames, response status and headers available for inspection.
function extractStreams(response, path, transport, ids) {
  if (Array.isArray(response)) {
    response.forEach((item, i) => extractStreams(item, path + "/" + i, transport, ids));
  } else if (object(response) && typeof response.body === "string" &&
             /^text\/event-stream\b/i.test(response.headers?.["content-type"])) {
    const body = response.body.replace(/^data: *(\{.*\})$/gm, (line, json) => {
      try {
        return "data: " + JSON.stringify(substitute(JSON.parse(json), ids));
      } catch (error) {
        if (error instanceof SyntaxError) return line;
        throw error;
      }
    });
    (transport.streams ??= []).push([path, body]);
    delete response.body;
  }
}

const durable = new Set(["db", "blob", "effect"]);
function project({ calls, outputs: visible }, ids) {
  const writes = calls.filter(c => durable.has(c.boundary));
  const requests = calls.filter(c => !durable.has(c.boundary));
  const metadata = [];
  function stripHeaders(value) {
    if (!object(value) || !object(value.headers)) return;
    for (const key of Object.keys(value.headers).sort()) {
      if (/^(user-agent|ai-.*-version|x-vercel-ai-ui-message-stream)$/i.test(key)) {
        metadata.push([key, value.headers[key]]);
        delete value.headers[key];
      }
    }
  }
  for (const call of requests) {
    if (call.boundary !== "http") continue;
    stripHeaders(call.value);
    stripHeaders(call.value?.body);
  }
  const transport = {};
  // Keep raw streams primary unless the client also supplied end states.
  const client = visible.client;
  if (object(client) && Object.keys(client).some(k => k !== "events" && client[k] != null)) {
    if (Object.hasOwn(client, "events")) {
      transport.events = client.events;
      delete client.events;
    }
    for (const [k, response] of Object.entries(visible))
      extractStreams(response, "/" + escape(k), transport, ids);
  }
  const protocol = metadata.filter(([key]) => /specification-version$/i.test(key));
  return substitute({ writes, visible, requests, metadata, transport, protocol }, ids);
}

function failureStatus({ path, before, after }) {
  return path.endsWith("/status") &&
    (["error", "failed"].includes(after) || (after >= 400 && before < 400));
}

function evaluate(a, repeatA, b, repeatB) {
  if (![a, repeatA, b, repeatB].every(valid))
    return { verdict: "inconclusive", reason: "Missing or malformed scenario" };
  if (!equal(a, repeatA) || !equal(b, repeatB))
    return { verdict: "inconclusive", reason: "Unstable replay" };
  if (!equal(a.inputs, b.inputs))
    return { verdict: "inconclusive", reason: "Inputs differ" };

  const raw = changes(a, b);
  const { left, right, identities } = normalize(a, b);
  const groups = Object.fromEntries(Object.keys(left).map(k => [k, changes(left[k], right[k])]));
  const behavior = groups.writes.length || groups.visible.length;
  const review = groups.requests.length || groups.transport.length;
  // Old provider fixtures can fail against a new wire format. Preserve the
  // observed error and writes, but require confirmation against a valid fixture.
  const newFailure = groups.visible.some(failureStatus);
  let verdict = "unchanged";
  if (newFailure && groups.protocol.length) verdict = "compatibility";
  else if (behavior) verdict = "behavior";
  else if (review) verdict = "review";
  else if (groups.metadata.length) verdict = "metadata";
  else if (raw.length) verdict = "representation";
  return { verdict, ...groups, identities, raw };
}

function clientError({ path, before, after }) {
  return path === "/client/error" && !before && Boolean(after);
}

// Order terminal failures across the whole run before the individual write
// differences they can cause. Preserve the compatibility review tier.
function outcomeOrder(change) {
  if (change.group !== "visible") return 3;
  if (failureStatus(change)) return change.path === "/client/status" ? 0 : 1;
  return clientError(change) ? 2 : 3;
}

function priority(group, change, verdict) {
  if (group === "metadata") return 4;
  if (group === "requests" || group === "transport" || verdict === "compatibility") return 3;
  if (group === "writes" && (!("before" in change) || !("after" in change) ||
      typeof change.before === "number" || typeof change.after === "number")) return 1;
  if (group === "visible" && (change.path.endsWith("/status") || clientError(change))) return 1;
  return 2;
}

export function compare(...runs) {
  if (runs.length !== 4 || !runs.every(object)) throw Error("Expected four scenario maps");
  const names = new Set(runs.flatMap(r => Object.keys(r)));
  if (!names.size) throw Error("No scenarios recorded");
  const results = Object.fromEntries([...names].sort().map(k =>
    [k, evaluate(...runs.map(r => Object.hasOwn(r, k) ? r[k] : undefined))]));
  const counts = {};
  const findings = [];
  for (const [scenario, result] of Object.entries(results)) {
    const { verdict } = result;
    counts[verdict] = (counts[verdict] ?? 0) + 1;
    if (verdict === "inconclusive") continue;
    for (const group of ["writes", "visible", "requests", "transport", "metadata"]) {
      for (const change of result[group])
        findings.push({ priority: priority(group, change, verdict), scenario, verdict, group, ...change });
    }
  }
  findings.sort((a, b) => a.priority - b.priority || outcomeOrder(a) - outcomeOrder(b));
  return { counts, findings, results };
}

if (import.meta.main) {
  const paths = process.argv.slice(2);
  if (paths.length !== 4) throw Error("Expected baseline-1 baseline-2 candidate-1 candidate-2");
  const report = compare(...paths.map(p => JSON.parse(readFileSync(p, "utf8"))));
  process.stdout.write(JSON.stringify(report, null, 2) + "\n");
  if (report.counts.behavior) process.exitCode = 1;
  else if (report.counts.inconclusive || report.counts.compatibility) process.exitCode = 2;
}
