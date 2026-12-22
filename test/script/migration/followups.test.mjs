import test from "node:test";
import assert from "node:assert/strict";
import { followupPrompt, planFollowups } from "../../../script/migration/followups.mjs";

function scenario(outputs, ...operations) {
  return {
    inputs: { title: "private input" },
    outputs,
    calls: operations.map(([boundary, operation]) => ({
      boundary, operation, value: { content: "private argument" }
    }))
  };
}

test("groups equivalent writers and links possible readers without disclosing recorded values", () => {
  const save = ["db", "documents.insert"];
  const upload = ["blob", "put"];
  const run = {
    uploaded: scenario({ document: "private result", client: {} }, save, upload, save),
    imported: scenario({ document: null }, upload, save),
    previewed: scenario({ document: {}, client: {} }, ["http", "GET"]),
    notified: scenario({ client: {} }, ["effect", "notify"]),
  };
  const plan = planFollowups(run, run);
  assert.deepEqual(plan, [
    { scenarios: ["imported", "uploaded"], effects: ["blob/put", "db/documents.insert"],
      state: ["document"], related: ["previewed"] },
    { scenarios: ["notified"], effects: ["effect/notify"], state: [], related: [] },
  ]);
  const prompt = followupPrompt(plan);
  assert.doesNotMatch(prompt, /private/);
  assert.match(prompt, /fresh session/);
  assert.match(prompt, /automatically/);
  const reversed = Object.fromEntries(Object.entries(run).reverse());
  assert.equal(followupPrompt(planFollowups(reversed, run)), prompt);
});

test("requires complete, repeatable observations and at least one durable effect", () => {
  const baseline = { example: scenario({ item: 1 }, ["db", "save"]) };
  for (const repeat of [{}, { example: {} }, { example: scenario({ item: 2 }, ["db", "save"]) }])
    assert.throws(() => planFollowups(baseline, repeat), /baseline: example/);
  const readOnly = { preview: scenario({ item: 1 }, ["http", "GET"]) };
  assert.throws(() => planFollowups(readOnly, readOnly), /No durable/);
  assert.throws(() => planFollowups({}, {}), /No scenarios/);
});
