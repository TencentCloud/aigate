function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function textPart(value: unknown): string {
  if (typeof value === "string") return value;
  if (!Array.isArray(value)) return "";
  return value
    .map((part) => {
      if (typeof part === "string") return part;
      const rec = asRecord(part);
      if (!rec) return "";
      if (typeof rec.text === "string") return rec.text;
      if (typeof rec.thinking === "string") return rec.thinking;
      return "";
    })
    .join("");
}

function appendField(fields: Record<string, unknown>, key: string, out: string[]): void {
  const value = fields[key];
  if (typeof value === "string" && value) out.push(value);
}

function messageText(message: Record<string, unknown> | null): string[] {
  if (!message) return [];
  const out: string[] = [];
  appendField(message, "reasoning_content", out);
  appendField(message, "reasoning", out);
  appendField(message, "thinking", out);
  const content = message.content;
  if (typeof content === "string") {
    if (content) out.push(content);
  } else {
    const part = textPart(content);
    if (part) out.push(part);
  }
  appendField(message, "text", out);
  return out;
}

function choiceIndex(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function extractFromObject(root: Record<string, unknown>): Map<number, string> | null {
  const groups = new Map<number, string>();
  let found = false;
  const add = (index: number, text: string) => {
    if (!text) return;
    found = true;
    groups.set(index, (groups.get(index) ?? "") + text);
  };

  if (Array.isArray(root.choices)) {
    for (const rawChoice of root.choices) {
      const choice = asRecord(rawChoice);
      if (!choice) continue;
      const index = choiceIndex(choice.index);
      const message = asRecord(choice.message);
      if (message) {
        for (const text of messageText(message)) add(index, text);
      } else {
        const delta = asRecord(choice.delta);
        if (delta) {
          for (const text of messageText(delta)) add(index, text);
        }
        if (typeof choice.text === "string") add(index, choice.text);
      }
    }
  }

  if (Array.isArray(root.content)) {
    for (const text of messageText({ content: root.content })) add(0, text);
  }
  if (typeof root.output_text === "string") add(0, root.output_text);
  if (Array.isArray(root.output)) {
    for (const rawItem of root.output) {
      const item = asRecord(rawItem);
      if (!item) continue;
      for (const text of messageText(item)) add(0, text);
    }
  }

  if (typeof root.delta === "string" && root.delta) add(0, root.delta);
  const delta = asRecord(root.delta);
  if (delta) {
    for (const text of messageText(delta)) add(0, text);
  }

  return found ? groups : null;
}

function joinGroups(groups: Map<number, string> | null): string | null {
  if (!groups) return null;
  const pieces = [...groups.entries()]
    .sort(([a], [b]) => a - b)
    .map(([, text]) => text)
    .filter((text) => text !== "");
  return pieces.length > 0 ? pieces.join("\n\n") : null;
}

function parseJSONValue(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

function parseJSON(text: string): Record<string, unknown> | null {
  return asRecord(parseJSONValue(text));
}

function ssePayloads(raw: string): string[] {
  const payloads: string[] = [];
  let dataLines: string[] = [];
  const flush = () => {
    if (dataLines.length === 0) return;
    const payload = dataLines.join("\n");
    dataLines = [];
    if (payload && payload !== "[DONE]") payloads.push(payload);
  };
  for (const line of raw.split(/\r?\n/)) {
    if (line.startsWith("data:")) {
      dataLines.push(line.slice(5).replace(/^ /, ""));
    } else if (line.trim() === "") {
      flush();
    }
  }
  flush();
  return payloads;
}

function extractSSE(raw: string): Map<number, string> | null {
  const groups = new Map<number, string>();
  let found = false;
  for (const payload of ssePayloads(raw)) {
    const obj = parseJSON(payload);
    if (!obj) continue;
    const parsed = extractFromObject(obj);
    if (!parsed) continue;
    found = true;
    for (const [index, text] of parsed) {
      groups.set(index, (groups.get(index) ?? "") + text);
    }
  }
  return found ? joinGroups(groups) === null ? null : groups : null;
}

/**
 * extractResponseText 把响应正文还原为可读文本：
 * - SSE 流：拼接各 chunk 的 content / reasoning_content（Anthropic 的 text / thinking）等增量
 * - 非流式 JSON：提取 choices/message/content、Anthropic content blocks、Responses output 文本
 * 无法识别时返回 null，由调用方决定回退展示原始正文。
 */
export function extractResponseText(raw: string): string | null {
  if (!raw) return null;
  const asJSON = parseJSON(raw);
  if (asJSON) {
    const fromJSON = joinGroups(extractFromObject(asJSON));
    if (fromJSON !== null) return fromJSON;
  }
  return joinGroups(extractSSE(raw));
}

type JsonObject = Record<string, unknown>;

function stringValue(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

function normalizeStreamIndex(value: unknown): string | number | undefined {
  if (typeof value === "number" && Number.isFinite(value)) return value;
  if (typeof value === "string" && value.trim()) return value.trim();
  return undefined;
}

function flattenPayloads(payloads: unknown[]): unknown[] {
  return payloads.flatMap((payload) => (Array.isArray(payload) ? flattenPayloads(payload) : [payload]));
}

const openAIDeltaTextFields = new Set([
  "content",
  "output_text",
  "reasoning",
  "reasoning_content",
  "reasoning_text",
  "refusal",
  "text",
  "thinking",
]);

type OpenAIToolState = {
  index?: string | number;
  id?: string;
  type?: string;
  name?: string;
  argParts: string[];
  argsValue?: unknown;
};

type OpenAIChoiceState = {
  index: string | number;
  order: number;
  role?: string;
  textParts: Map<string, string[]>;
  deltaValues: Map<string, unknown>;
  finishReason?: unknown;
  logprobs?: unknown;
  functionName?: string;
  functionArgsParts: string[];
  functionArgsValue?: unknown;
  toolOrder: string[];
  tools: Map<string, OpenAIToolState>;
  toolIndexKeys: Map<string, string>;
};

function ensureOpenAIChoice(
  choices: Map<string, OpenAIChoiceState>,
  key: string,
  rawIndex: unknown,
): OpenAIChoiceState {
  const existing = choices.get(key);
  if (existing) return existing;
  const state: OpenAIChoiceState = {
    index: normalizeStreamIndex(rawIndex) ?? key,
    order: choices.size,
    textParts: new Map(),
    deltaValues: new Map(),
    functionArgsParts: [],
    toolOrder: [],
    tools: new Map(),
    toolIndexKeys: new Map(),
  };
  choices.set(key, state);
  return state;
}

function appendOpenAIDeltaText(state: OpenAIChoiceState, key: string, value: string): void {
  const parts = state.textParts.get(key) ?? [];
  parts.push(value);
  state.textParts.set(key, parts);
}

function collectOpenAIToolCalls(value: unknown, state: OpenAIChoiceState): void {
  if (!Array.isArray(value)) return;
  value.forEach((rawItem, fallbackIndex) => {
    const item = asRecord(rawItem);
    if (!item) return;
    const rawIndex = normalizeStreamIndex(item.index);
    const indexKey = rawIndex === undefined ? undefined : String(rawIndex);
    const id = stringValue(item.id) || stringValue(item.call_id) || stringValue(item.tool_call_id);
    const mappedKey = indexKey ? state.toolIndexKeys.get(indexKey) : undefined;
    let key = id || mappedKey || (indexKey ? `index:${indexKey}` : `position:${fallbackIndex}`);
    if (id && indexKey) {
      const currentKey = state.toolIndexKeys.get(indexKey) ?? `index:${indexKey}`;
      state.toolIndexKeys.set(indexKey, id);
      if (currentKey !== id && state.tools.has(currentKey)) {
        const tool = state.tools.get(currentKey)!;
        state.tools.delete(currentKey);
        state.tools.set(id, tool);
        const orderIndex = state.toolOrder.indexOf(currentKey);
        if (orderIndex >= 0) state.toolOrder[orderIndex] = id;
      }
      key = id;
    } else if (indexKey && !mappedKey) {
      state.toolIndexKeys.set(indexKey, key);
    }
    let tool = state.tools.get(key);
    if (!tool) {
      tool = { argParts: [] };
      state.tools.set(key, tool);
      state.toolOrder.push(key);
    }
    if (id) tool.id = id;
    if (rawIndex !== undefined) tool.index = rawIndex;
    const type = stringValue(item.type);
    if (type) tool.type = type;
    const fn = asRecord(item.function);
    const name = stringValue(fn?.name) || stringValue(item.name);
    if (name) tool.name = name;
    const args = fn ? fn.arguments ?? fn.parameters ?? fn.input : undefined;
    if (typeof args === "string") tool.argParts.push(args);
    else if (args !== undefined && args !== null) tool.argsValue = args;
  });
}

function collectOpenAIDelta(delta: unknown, state: OpenAIChoiceState): void {
  const rec = asRecord(delta);
  if (!rec) return;
  const role = stringValue(rec.role);
  if (role) state.role = role;
  for (const [key, value] of Object.entries(rec)) {
    if (key === "role" || key === "tool_calls" || key === "function_call") continue;
    if (typeof value === "string" && openAIDeltaTextFields.has(key)) {
      appendOpenAIDeltaText(state, key, value);
      continue;
    }
    if (value !== undefined && value !== null) state.deltaValues.set(key, value);
  }
  collectOpenAIToolCalls(rec.tool_calls, state);
  const fn = asRecord(rec.function_call);
  if (fn) {
    const name = stringValue(fn.name);
    if (name) state.functionName = name;
    const args = fn.arguments ?? fn.parameters ?? fn.input;
    if (typeof args === "string") state.functionArgsParts.push(args);
    else if (args !== undefined && args !== null) state.functionArgsValue = args;
  }
}

function formatOpenAIChoice(state: OpenAIChoiceState): JsonObject {
  const delta: JsonObject = {};
  if (state.role) delta.role = state.role;
  for (const [key, parts] of state.textParts) delta[key] = parts.join("");
  for (const [key, value] of state.deltaValues) {
    if (delta[key] === undefined) delta[key] = value;
  }
  const toolCalls = state.toolOrder
    .map((key) => state.tools.get(key))
    .filter((tool): tool is OpenAIToolState => tool !== undefined)
    .map((tool) => {
      const value: JsonObject = {};
      if (tool.index !== undefined) value.index = tool.index;
      if (tool.id) value.id = tool.id;
      if (tool.type) value.type = tool.type;
      const fn: JsonObject = {};
      if (tool.name) fn.name = tool.name;
      if (tool.argParts.length > 0) fn.arguments = tool.argParts.join("");
      else if (tool.argsValue !== undefined) fn.arguments = tool.argsValue;
      if (Object.keys(fn).length > 0) value.function = fn;
      return value;
    });
  if (toolCalls.length > 0) delta.tool_calls = toolCalls;
  const functionCall: JsonObject = {};
  if (state.functionName) functionCall.name = state.functionName;
  if (state.functionArgsParts.length > 0) functionCall.arguments = state.functionArgsParts.join("");
  else if (state.functionArgsValue !== undefined) functionCall.arguments = state.functionArgsValue;
  if (Object.keys(functionCall).length > 0) delta.function_call = functionCall;
  const choice: JsonObject = { index: state.index, delta };
  if (state.logprobs !== undefined) choice.logprobs = state.logprobs;
  if (state.finishReason !== undefined) choice.finish_reason = state.finishReason;
  return choice;
}

function aggregateOpenAIChatStream(payloads: unknown[]): JsonObject | undefined {
  const choices = new Map<string, OpenAIChoiceState>();
  let created: number | undefined;
  let id: string | undefined;
  let model: string | undefined;
  let object: string | undefined;
  let serviceTier: string | undefined;
  let systemFingerprint: string | undefined;
  let usage: unknown;
  let sawChoices = false;
  for (const payload of payloads) {
    const rec = asRecord(payload);
    if (!rec) continue;
    id ??= stringValue(rec.id);
    model ??= stringValue(rec.model);
    object ??= stringValue(rec.object);
    serviceTier ??= stringValue(rec.service_tier);
    systemFingerprint ??= stringValue(rec.system_fingerprint);
    if (created === undefined && typeof rec.created === "number" && Number.isFinite(rec.created)) {
      created = rec.created;
    }
    if (asRecord(rec.usage)) usage = rec.usage;
    if (!Array.isArray(rec.choices)) continue;
    sawChoices = true;
    rec.choices.forEach((rawChoice, position) => {
      const choice = asRecord(rawChoice);
      if (!choice) return;
      const index = normalizeStreamIndex(choice.index);
      const key = index === undefined ? `position:${position}` : String(index);
      const state = ensureOpenAIChoice(choices, key, choice.index ?? key);
      if (choice.finish_reason !== undefined && choice.finish_reason !== null) {
        state.finishReason = choice.finish_reason;
      }
      if (choice.logprobs !== undefined && choice.logprobs !== null) state.logprobs = choice.logprobs;
      if (typeof choice.text === "string") appendOpenAIDeltaText(state, "text", choice.text);
      collectOpenAIDelta(choice.delta, state);
      collectOpenAIDelta(choice.message, state);
    });
  }
  if (!sawChoices) return undefined;
  const aggregated: JsonObject = {};
  if (id) aggregated.id = id;
  const normalizedObject = object?.endsWith(".chunk") ? object.slice(0, -".chunk".length) : object;
  if (normalizedObject) aggregated.object = normalizedObject;
  if (created !== undefined) aggregated.created = created;
  if (model) aggregated.model = model;
  if (systemFingerprint) aggregated.system_fingerprint = systemFingerprint;
  if (serviceTier) aggregated.service_tier = serviceTier;
  aggregated.choices = [...choices.values()].sort((a, b) => a.order - b.order).map(formatOpenAIChoice);
  if (usage !== undefined) aggregated.usage = usage;
  return aggregated;
}

type ResponsesContentPartState = {
  annotations?: unknown;
  extras: JsonObject;
  index: string | number;
  order: number;
  refusalParts: string[];
  refusalValue?: string;
  textParts: string[];
  textValue?: string;
  type?: string;
};

type ResponsesItemState = {
  argumentsParts: string[];
  argumentsValue?: unknown;
  content: Map<string, ResponsesContentPartState>;
  extras: JsonObject;
  id?: string;
  name?: string;
  order: number;
  outputIndex: string | number;
  callId?: string;
  role?: string;
  status?: string;
  type?: string;
};

function ensureResponsesItem(
  output: Map<string, ResponsesItemState>,
  rawIndex: unknown,
): ResponsesItemState {
  const outputIndex = normalizeStreamIndex(rawIndex) ?? output.size;
  const key = String(outputIndex);
  const existing = output.get(key);
  if (existing) return existing;
  const item: ResponsesItemState = {
    argumentsParts: [],
    content: new Map(),
    extras: {},
    order: output.size,
    outputIndex,
  };
  output.set(key, item);
  return item;
}

function ensureResponsesPart(
  output: Map<string, ResponsesItemState>,
  rawOutputIndex: unknown,
  rawContentIndex: unknown,
): ResponsesContentPartState {
  const item = ensureResponsesItem(output, rawOutputIndex);
  const index = normalizeStreamIndex(rawContentIndex) ?? item.content.size;
  const key = String(index);
  const existing = item.content.get(key);
  if (existing) return existing;
  const part: ResponsesContentPartState = {
    extras: {},
    index,
    order: item.content.size,
    refusalParts: [],
    textParts: [],
  };
  item.content.set(key, part);
  return part;
}

function collectResponsesItem(
  value: unknown,
  output: Map<string, ResponsesItemState>,
  rawOutputIndex: unknown,
): void {
  const rec = asRecord(value);
  if (!rec) return;
  const item = ensureResponsesItem(output, rec.output_index ?? rawOutputIndex);
  item.id = stringValue(rec.id) || item.id;
  item.callId = stringValue(rec.call_id) || item.callId;
  item.name = stringValue(rec.name) || item.name;
  item.role = stringValue(rec.role) || item.role;
  item.status = stringValue(rec.status) || item.status;
  item.type = stringValue(rec.type) || item.type;
  const skip = new Set(["arguments", "call_id", "content", "id", "name", "output_index", "role", "status", "type"]);
  for (const [key, extra] of Object.entries(rec)) {
    if (skip.has(key)) continue;
    if (extra !== undefined && extra !== null) item.extras[key] = extra;
  }
  if (typeof rec.arguments === "string") item.argumentsValue = rec.arguments;
  else if (rec.arguments !== undefined && rec.arguments !== null) item.argumentsValue = rec.arguments;
  if (Array.isArray(rec.content)) {
    rec.content.forEach((part, index) => collectResponsesPart(part, output, item.outputIndex, index));
  }
}

function collectResponsesPart(
  value: unknown,
  output: Map<string, ResponsesItemState>,
  rawOutputIndex: unknown,
  rawContentIndex: unknown,
): void {
  const rec = asRecord(value);
  if (!rec) return;
  const part = ensureResponsesPart(output, rawOutputIndex, rec.content_index ?? rawContentIndex);
  part.type = stringValue(rec.type) || part.type;
  if (typeof rec.text === "string") part.textValue = rec.text;
  if (typeof rec.refusal === "string") part.refusalValue = rec.refusal;
  if (rec.annotations !== undefined && rec.annotations !== null) part.annotations = rec.annotations;
  const skip = new Set(["annotations", "content_index", "refusal", "text", "type"]);
  for (const [key, extra] of Object.entries(rec)) {
    if (skip.has(key)) continue;
    if (extra !== undefined && extra !== null) part.extras[key] = extra;
  }
}

function formatResponsesItem(item: ResponsesItemState): JsonObject {
  const value: JsonObject = { ...item.extras };
  if (item.id) value.id = item.id;
  if (item.type) value.type = item.type;
  if (item.status) value.status = item.status;
  if (item.role) value.role = item.role;
  if (item.callId) value.call_id = item.callId;
  if (item.name) value.name = item.name;
  const content = [...item.content.values()]
    .sort((a, b) => a.order - b.order)
    .map(formatResponsesPart);
  if (content.length > 0) value.content = content;
  if (item.argumentsParts.length > 0) value.arguments = item.argumentsParts.join("");
  else if (item.argumentsValue !== undefined) value.arguments = item.argumentsValue;
  return value;
}

function formatResponsesPart(part: ResponsesContentPartState): JsonObject {
  const value: JsonObject = { ...part.extras };
  if (part.type) value.type = part.type;
  const text = part.textValue ?? (part.textParts.length > 0 ? part.textParts.join("") : undefined);
  if (text !== undefined) value.text = text;
  const refusal = part.refusalValue ?? (part.refusalParts.length > 0 ? part.refusalParts.join("") : undefined);
  if (refusal !== undefined) value.refusal = refusal;
  if (part.annotations !== undefined) value.annotations = part.annotations;
  return value;
}

function collectResponsesOutputText(value: unknown): string | undefined {
  if (!Array.isArray(value)) return undefined;
  const parts: string[] = [];
  for (const item of value) {
    const rec = asRecord(item);
    if (!rec || !Array.isArray(rec.content)) continue;
    for (const part of rec.content) {
      const partRec = asRecord(part);
      if (partRec && stringValue(partRec.type) === "output_text" && typeof partRec.text === "string") {
        parts.push(partRec.text);
      }
    }
  }
  return parts.length > 0 ? parts.join("") : undefined;
}

function aggregateOpenAIResponsesStream(payloads: unknown[]): JsonObject | undefined {
  const output = new Map<string, ResponsesItemState>();
  let response: JsonObject = {};
  let sawResponseEvent = false;
  for (const rawPayload of payloads) {
    const payload = asRecord(rawPayload);
    if (!payload) continue;
    const type = stringValue(payload.type);
    const nested = asRecord(payload.response);
    if (type?.startsWith("response.") || nested) sawResponseEvent = true;
    if (nested) response = { ...response, ...nested };
    if (type === "response.output_item.added" || type === "response.output_item.done") {
      collectResponsesItem(payload.item, output, payload.output_index);
      continue;
    }
    if (type === "response.content_part.added" || type === "response.content_part.done") {
      collectResponsesPart(payload.part, output, payload.output_index, payload.content_index);
      continue;
    }
    if (type === "response.output_text.delta" || type === "response.refusal.delta") {
      const part = ensureResponsesContentPart(output, payload.output_index, payload.content_index);
      if (typeof payload.delta === "string") {
        if (type === "response.refusal.delta") {
          part.type = "refusal";
          part.refusalParts.push(payload.delta);
        } else {
          part.type = part.type || "output_text";
          part.textParts.push(payload.delta);
        }
      }
      continue;
    }
    if (type === "response.output_text.done" || type === "response.refusal.done") {
      const part = ensureResponsesContentPart(output, payload.output_index, payload.content_index);
      if (type === "response.refusal.done") {
        part.type = "refusal";
        if (typeof payload.refusal === "string") part.refusalValue = payload.refusal;
      } else {
        part.type = part.type || "output_text";
        if (typeof payload.text === "string") part.textValue = payload.text;
      }
      continue;
    }
    if (type === "response.reasoning_text.delta" || type === "response.reasoning_summary_text.delta") {
      const part = ensureResponsesContentPart(output, payload.output_index, payload.content_index);
      if (typeof payload.delta === "string") {
        part.type = type === "response.reasoning_summary_text.delta" ? "summary_text" : "reasoning_text";
        part.textParts.push(payload.delta);
      }
      continue;
    }
    if (type === "response.reasoning_text.done" || type === "response.reasoning_summary_text.done") {
      const part = ensureResponsesContentPart(output, payload.output_index, payload.content_index);
      part.type = type === "response.reasoning_summary_text.done" ? "summary_text" : "reasoning_text";
      if (typeof payload.text === "string") part.textValue = payload.text;
      continue;
    }
    if (type === "response.function_call_arguments.delta" || type === "response.function_call_arguments.done") {
      const item = ensureResponsesItem(output, payload.output_index);
      item.type = item.type || "function_call";
      if (typeof payload.delta === "string") item.argumentsParts.push(payload.delta);
      if (typeof payload.arguments === "string") item.argumentsValue = payload.arguments;
    }
  }
  if (!sawResponseEvent) return undefined;
  const aggregated: JsonObject = { ...response };
  if (!aggregated.object) aggregated.object = "response";
  const outputItems = [...output.values()].sort((a, b) => a.order - b.order).map(formatResponsesItem);
  if (outputItems.length > 0) aggregated.output = outputItems;
  const outputText = collectResponsesOutputText(outputItems.length > 0 ? outputItems : aggregated.output);
  if (outputText) aggregated.output_text = outputText;
  return aggregated;
}

function ensureResponsesContentPart(
  output: Map<string, ResponsesItemState>,
  rawOutputIndex: unknown,
  rawContentIndex: unknown,
): ResponsesContentPartState {
  return ensureResponsesPart(output, rawOutputIndex, rawContentIndex);
}

type AnthropicBlockState = {
  extras: JsonObject;
  id?: string;
  index: string | number;
  inputJsonParts: string[];
  inputValue?: unknown;
  name?: string;
  order: number;
  signature?: string;
  textParts: string[];
  thinkingParts: string[];
  type?: string;
};

function ensureAnthropicBlock(
  content: Map<string, AnthropicBlockState>,
  rawIndex: unknown,
): AnthropicBlockState {
  const index = normalizeStreamIndex(rawIndex) ?? content.size;
  const key = String(index);
  const existing = content.get(key);
  if (existing) return existing;
  const block: AnthropicBlockState = {
    extras: {},
    index,
    inputJsonParts: [],
    order: content.size,
    textParts: [],
    thinkingParts: [],
  };
  content.set(key, block);
  return block;
}

function collectAnthropicBlockStart(
  content: Map<string, AnthropicBlockState>,
  value: unknown,
  rawIndex: unknown,
): void {
  const rec = asRecord(value);
  if (!rec) return;
  const block = ensureAnthropicBlock(content, rawIndex);
  block.id = stringValue(rec.id) || block.id;
  block.name = stringValue(rec.name) || block.name;
  block.type = stringValue(rec.type) || block.type;
  if (typeof rec.text === "string") block.textParts.push(rec.text);
  if (typeof rec.thinking === "string") block.thinkingParts.push(rec.thinking);
  if (typeof rec.signature === "string") block.signature = rec.signature;
  if (rec.input !== undefined && rec.input !== null) block.inputValue = rec.input;
  const skip = new Set(["id", "input", "name", "signature", "text", "thinking", "type"]);
  for (const [key, extra] of Object.entries(rec)) {
    if (skip.has(key)) continue;
    if (extra !== undefined && extra !== null) block.extras[key] = extra;
  }
}

function collectAnthropicBlockDelta(
  content: Map<string, AnthropicBlockState>,
  delta: unknown,
  rawIndex: unknown,
): void {
  const rec = asRecord(delta);
  if (!rec) return;
  const block = ensureAnthropicBlock(content, rawIndex);
  const type = stringValue(rec.type);
  if (type === "text_delta" && typeof rec.text === "string") {
    block.type = block.type || "text";
    block.textParts.push(rec.text);
    return;
  }
  if (type === "thinking_delta" && typeof rec.thinking === "string") {
    block.type = block.type || "thinking";
    block.thinkingParts.push(rec.thinking);
    return;
  }
  if (type === "input_json_delta" && typeof rec.partial_json === "string") {
    block.inputJsonParts.push(rec.partial_json);
    return;
  }
  if (type === "signature_delta" && typeof rec.signature === "string") {
    block.signature = rec.signature;
    return;
  }
  for (const [key, extra] of Object.entries(rec)) {
    if (key === "type" || extra === undefined || extra === null) continue;
    block.extras[key] = extra;
  }
}

function parseJsonLikeText(value: string): unknown {
  const trimmed = value.trim();
  if (!trimmed || (!trimmed.startsWith("{") && !trimmed.startsWith("["))) return value;
  return parseJSONValue(trimmed) ?? value;
}

function aggregateAnthropicStream(payloads: unknown[]): JsonObject | undefined {
  const content = new Map<string, AnthropicBlockState>();
  let message: JsonObject = {};
  let usage: JsonObject | undefined;
  let sawAnthropicEvent = false;
  const eventTypes = new Set([
    "content_block_delta",
    "content_block_start",
    "content_block_stop",
    "message_delta",
    "message_start",
    "message_stop",
    "ping",
  ]);
  for (const rawPayload of payloads) {
    const payload = asRecord(rawPayload);
    if (!payload) continue;
    const type = stringValue(payload.type);
    if (type && eventTypes.has(type)) sawAnthropicEvent = true;
    if (type === "message_start" && asRecord(payload.message)) {
      const msg = asRecord(payload.message)!;
      message = { ...message, ...msg };
      if (asRecord(msg.usage)) usage = { ...(usage ?? {}), ...asRecord(msg.usage) };
      if (Array.isArray(msg.content)) {
        msg.content.forEach((block, index) => collectAnthropicBlockStart(content, block, index));
      }
      continue;
    }
    if (type === "content_block_start") {
      collectAnthropicBlockStart(content, payload.content_block, payload.index);
      continue;
    }
    if (type === "content_block_delta") {
      collectAnthropicBlockDelta(content, payload.delta, payload.index);
      continue;
    }
    if (type === "message_delta") {
      if (asRecord(payload.delta)) message = { ...message, ...asRecord(payload.delta) };
      if (asRecord(payload.usage)) usage = { ...(usage ?? {}), ...asRecord(payload.usage) };
    }
  }
  if (!sawAnthropicEvent) return undefined;
  const aggregated: JsonObject = { ...message };
  aggregated.type = stringValue(aggregated.type) || "message";
  aggregated.role = stringValue(aggregated.role) || "assistant";
  const blocks = [...content.values()].sort((a, b) => a.order - b.order).map(formatAnthropicBlock);
  if (blocks.length > 0) aggregated.content = blocks;
  if (usage) aggregated.usage = usage;
  return aggregated;
}

function formatAnthropicBlock(block: AnthropicBlockState): JsonObject {
  const value: JsonObject = { ...block.extras };
  const type =
    block.type || (block.inputJsonParts.length > 0 || block.inputValue !== undefined ? "tool_use" : "text");
  value.type = type;
  if (block.id) value.id = block.id;
  if (block.name) value.name = block.name;
  if (block.textParts.length > 0) value.text = block.textParts.join("");
  if (block.thinkingParts.length > 0) value.thinking = block.thinkingParts.join("");
  if (block.signature !== undefined) value.signature = block.signature;
  if (block.inputJsonParts.length > 0) value.input = parseJsonLikeText(block.inputJsonParts.join(""));
  else if (block.inputValue !== undefined) value.input = block.inputValue;
  return value;
}

function aggregateKnownStreamPayloads(payloads: unknown[]): JsonObject | undefined {
  return (
    aggregateOpenAIChatStream(payloads) ??
    aggregateOpenAIResponsesStream(payloads) ??
    aggregateAnthropicStream(payloads)
  );
}

function aggregateStreamPayloads(payloads: unknown[]): JsonObject {
  return aggregateKnownStreamPayloads(flattenPayloads(payloads)) ?? {};
}

function formatParsedJson(value: unknown): unknown {
  if (Array.isArray(value)) return aggregateStreamPayloads(value);
  const rec = asRecord(value);
  if (rec && Array.isArray(rec.streamed_data)) {
    const known = aggregateKnownStreamPayloads(flattenPayloads(rec.streamed_data));
    const rest: JsonObject = { ...rec };
    delete rest.streamed_data;
    return known ? { ...known, ...rest } : rest;
  }
  return value;
}

/**
 * formatResponseJson 输出完整响应 JSON：
 * - 非流式 body 本身就是 JSON，原样解析后缩进
 * - 流式 SSE 把各 chunk 聚合为接近非流式结构的 Response
 * 无法解析时回退原始文本。
 */
export function formatResponseJson(raw: string): string {
  if (!raw) return "";
  const asJSON = parseJSONValue(raw);
  if (asJSON !== undefined) return JSON.stringify(formatParsedJson(asJSON), null, 2);
  const events = ssePayloads(raw)
    .map(parseJSONValue)
    .filter((event) => event !== undefined);
  if (events.length > 0) return JSON.stringify(aggregateStreamPayloads(events), null, 2);
  return raw;
}
