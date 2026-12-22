// @vitest-environment node
import { writeFileSync } from "node:fs";
import { it, expect, vi } from "vitest";
import { z } from "zod";
import { tool } from "ai";
import { MockLanguageModelV3, simulateReadableStream } from "ai/test";
import { POST } from "@/app/api/ai/chat/route";
import { getModel } from "@/lib/ai/providers";
import db from "@/lib/db";

vi.mock("@/auth", () => ({ auth: async () => ({ user: { id: "fixture" } }) }));
vi.mock("@/lib/ai/rate-limiter", () => ({ checkRateLimit: () => ({ allowed: true }) }));
vi.mock("@/lib/ai/providers", () => ({ getModel: vi.fn() }));
vi.mock("@/actions/userSettings.actions", () => ({
  getUserSettings: async () => ({ success: true, data: { settings: { ai: { provider: "ollama", model: "fixture" } } } }),
}));
vi.mock("@/actions/agentChat.actions", () => ({ saveChatConversation: async () => ({ success: true }) }));
vi.mock("@/lib/db", () => ({ default: { aiCall: { create: vi.fn() } } }));
vi.mock("@/lib/agent/tools", () => ({
  buildAgentTools: () => ({ lookup: tool({ inputSchema: z.object({}), execute: async () => "found" }) }),
}));

it("records usage at the persistence boundary", async () => {
  const observations = {};
  for (const workflow of ["Completed turn", "Multi-step tool call", "Cancelled turn"]) {
    const abort = new AbortController();
    const multi = workflow !== "Completed turn";
    let calls = 0;
    vi.mocked(db.aiCall.create).mockClear();
    vi.mocked(getModel).mockResolvedValue(new MockLanguageModelV3({
      doStream: async () => {
        const first = ++calls === 1;
        if (!first && workflow === "Cancelled turn") {
          abort.abort();
          throw abort.signal.reason;
        }
        const lookup = multi && first;
        const input = first ? 23 : 61;
        const output = first ? 7 : 9;
        return { stream: simulateReadableStream({
          chunks: [
            { type: "stream-start", warnings: [] },
            ...(lookup ? [
              { type: "tool-input-start", id: "c", toolName: "lookup" },
              { type: "tool-input-delta", id: "c", delta: "{}" },
              { type: "tool-input-end", id: "c" },
              { type: "tool-call", toolCallId: "c", toolName: "lookup", input: "{}" },
            ] : [
              { type: "text-start", id: "t" },
              { type: "text-delta", id: "t", delta: "Done" },
              { type: "text-end", id: "t" },
            ]),
            { type: "finish", finishReason: { unified: lookup ? "tool-calls" : "stop", raw: undefined },
              usage: { inputTokens: { total: input, noCache: input }, outputTokens: { total: output, text: output } } },
          ], chunkDelayInMs: 1,
        }) };
      },
    }));
    const response = await POST(new Request("http://localhost/api/ai/chat", {
      method: "POST", signal: abort.signal,
      body: JSON.stringify({ messages: [{ id: "1", role: "user", parts: [{ type: "text", text: "check the job" }] }] }),
    }));
    expect(response.status).toBe(200);
    await response.text();
    const rows = vi.mocked(db.aiCall.create).mock.calls.map(([{ data }]) => ({
      status: data.status, input: data.inputTokens, output: data.outputTokens,
    }));
    observations[workflow] = { calls, rows };
  }
  writeFileSync("/tmp/observations.json", JSON.stringify(observations));
});
