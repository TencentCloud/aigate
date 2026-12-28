import { describe, expect, it } from "vitest";

import { extractResponseText, formatResponseJson } from "./responseText";

const sse = (...chunks: unknown[]) =>
  chunks.map((chunk) => "data: " + JSON.stringify(chunk)).join("\n\n") + "\n\ndata: [DONE]\n\n";

describe("extractResponseText", () => {
  it("concatenates streamed reasoning_content and content chunks", () => {
    const raw = sse(
      { choices: [{ index: 0, delta: { reasoning_content: "hindsight_search_p" } }] },
      { choices: [{ index: 0, delta: { reasoning_content: "lan" } }] },
      { choices: [{ index: 0, delta: { content: "答案" } }] },
    );
    expect(extractResponseText(raw)).toBe("hindsight_search_plan答案");
  });

  it("supports Anthropic streaming text and thinking deltas", () => {
    const raw = sse(
      { type: "content_block_delta", delta: { type: "thinking_delta", thinking: "想" } },
      { type: "content_block_delta", delta: { type: "text_delta", text: "答" } },
    );
    expect(extractResponseText(raw)).toBe("想答");
  });

  it("extracts non-stream OpenAI message content and reasoning", () => {
    const raw = JSON.stringify({
      choices: [
        {
          index: 0,
          message: { role: "assistant", reasoning_content: "思考", content: "回答" },
        },
      ],
    });
    expect(extractResponseText(raw)).toBe("思考回答");
  });

  it("extracts Anthropic content blocks and Responses output_text", () => {
    expect(
      extractResponseText(
        JSON.stringify({
          content: [
            { type: "thinking", thinking: "推理" },
            { type: "text", text: "正文" },
          ],
        }),
      ),
    ).toBe("推理正文");
    expect(extractResponseText(JSON.stringify({ output_text: "输出" }))).toBe("输出");
  });

  it("returns null when the body has no recognizable text", () => {
    expect(extractResponseText("not json")).toBeNull();
    expect(extractResponseText('{"error":{"message":"bad"}}')).toBeNull();
    expect(extractResponseText(sse({ choices: [{ index: 0, delta: {} }] }))).toBeNull();
  });
});

describe("formatResponseJson", () => {
  it("pretty-prints the full non-stream response with all fields", () => {
    const payload = {
      id: "resp_1",
      object: "response",
      output: [{ type: "message", content: [{ type: "output_text", text: "hi" }] }],
      usage: { total_tokens: 3 },
    };
    expect(formatResponseJson(JSON.stringify(payload))).toBe(JSON.stringify(payload, null, 2));
  });

  it("aggregates streamed SSE chunks into a response object", () => {
    const chunks = [
      {
        id: "c1",
        object: "chat.completion.chunk",
        choices: [{ index: 0, delta: { role: "assistant", reasoning_content: "想" } }],
      },
      {
        id: "c1",
        object: "chat.completion.chunk",
        choices: [{ index: 0, delta: { content: "答" }, finish_reason: "stop" }],
      },
    ];
    expect(JSON.parse(formatResponseJson(sse(...chunks)))).toEqual({
      id: "c1",
      object: "chat.completion",
      choices: [
        {
          index: 0,
          delta: { role: "assistant", reasoning_content: "想", content: "答" },
          finish_reason: "stop",
        },
      ],
    });
    expect(JSON.parse(formatResponseJson(sse(...chunks))).streamed_data).toBeUndefined();
  });

  it("aggregates OpenAI Responses streaming events", () => {
    const events = [
      { type: "response.created", response: { id: "resp_1", object: "response", model: "m" } },
      { type: "response.output_text.delta", output_index: 0, content_index: 0, delta: "你好" },
      { type: "response.output_text.done", output_index: 0, content_index: 0, text: "你好" },
      { type: "response.completed", response: { id: "resp_1", status: "completed" } },
    ];
    const raw = events.map((event) => "data: " + JSON.stringify(event)).join("\n\n");
    expect(JSON.parse(formatResponseJson(raw))).toMatchObject({
      id: "resp_1",
      object: "response",
      status: "completed",
      output: [{ content: [{ type: "output_text", text: "你好" }] }],
      output_text: "你好",
    });
  });

  it("aggregates Anthropic streaming events", () => {
    const events = [
      { type: "message_start", message: { id: "msg_1", role: "assistant", content: [] } },
      { type: "content_block_start", index: 0, content_block: { type: "text", text: "" } },
      { type: "content_block_delta", index: 0, delta: { type: "text_delta", text: "hi" } },
      { type: "message_delta", delta: { stop_reason: "end_turn" }, usage: { output_tokens: 2 } },
      { type: "message_stop" },
    ];
    const raw = events.map((event) => "data: " + JSON.stringify(event)).join("\n\n");
    expect(JSON.parse(formatResponseJson(raw))).toMatchObject({
      id: "msg_1",
      role: "assistant",
      content: [{ type: "text", text: "hi" }],
      stop_reason: "end_turn",
      usage: { output_tokens: 2 },
    });
  });

  it("falls back to the raw body when it is not JSON", () => {
    expect(formatResponseJson("not json")).toBe("not json");
  });
});
