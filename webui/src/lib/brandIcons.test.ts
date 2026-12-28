import { describe, expect, it } from "vitest";

import { resolveAgentIcon, resolveModelIcon, resolveProviderIcon } from "./brandIcons";

describe("resolveAgentIcon", () => {
  it("maps CodeBuddy agent variants to the CodeBuddy icon", () => {
    expect(resolveAgentIcon("codebuddy-code").key).toBe("codebuddy");
    expect(resolveAgentIcon("codebuddy-ide").key).toBe("codebuddy");
    expect(resolveAgentIcon("WorkBuddy").key).toBe("workbuddy");
  });

  it("maps known agents to their product icons", () => {
    expect(resolveAgentIcon("dsh").key).toBe("deepseek-harness");
    expect(resolveAgentIcon("codex").key).toBe("codex");
    expect(resolveAgentIcon("claude-code").key).toBe("claude-code");
    expect(resolveAgentIcon("cursor").key).toBe("cursor");
    expect(resolveAgentIcon("gemini-cli").key).toBe("gemini-cli");
    expect(resolveAgentIcon("kimi-code").key).toBe("kimi-code");
    expect(resolveAgentIcon("opencode").key).toBe("opencode");
    expect(resolveAgentIcon("github-copilot").key).toBe("github-copilot");
  });

  it("maps Pi agent variants to the Pi icon", () => {
    expect(resolveAgentIcon("pi").key).toBe("pi");
    expect(resolveAgentIcon("PI").key).toBe("pi");
    expect(resolveAgentIcon("pi-ai").key).toBe("pi");
  });

  it("maps omp agents to the Oh My Pi icon", () => {
    expect(resolveAgentIcon("omp").key).toBe("omp");
    expect(resolveAgentIcon("omp-18.1.6").key).toBe("omp");
  });

  it("falls back to the generic agent icon", () => {
    expect(resolveAgentIcon("").key).toBe("generic-agent");
    expect(resolveAgentIcon(undefined).key).toBe("generic-agent");
    expect(resolveAgentIcon("unknown-agent").key).toBe("generic-agent");
  });
});

describe("resolveModelIcon", () => {
  it("maps model families to their product icons", () => {
    expect(resolveModelIcon({ modelId: "claude-sonnet-4" }).key).toBe("claude");
    expect(resolveModelIcon({ modelId: "gpt-4o", provider: "openai" }).key).toBe("openai");
    expect(resolveModelIcon({ modelId: "deepseek-chat" }).key).toBe("deepseek");
    expect(resolveModelIcon({ modelId: "qwen-max" }).key).toBe("qwen");
    expect(resolveModelIcon({ modelId: "doubao-1.5-pro" }).key).toBe("doubao");
    expect(resolveModelIcon({ modelId: "yi-large" }).key).toBe("yi");
  });

  it("maps Tencent Hy series models to the Hunyuan icon", () => {
    expect(resolveModelIcon({ modelId: "hy4", provider: "tokenhub" }).key).toBe("hunyuan");
    expect(resolveModelIcon({ modelId: "tokenlink/hy4" }).key).toBe("hunyuan");
    expect(resolveModelIcon({ modelId: "hy4-preview" }).key).toBe("hunyuan");
    expect(resolveModelIcon({ modelId: "hy4flash" }).key).toBe("hunyuan");
    expect(resolveModelIcon({ modelId: "hy4.5" }).key).toBe("hunyuan");
    expect(resolveModelIcon({ modelId: "hy5" }).key).toBe("hunyuan");
    expect(resolveModelIcon({ modelId: "shy5" }).key).toBe("generic-model");
  });

  it("falls back to the provider icon when the model family is unknown", () => {
    expect(resolveModelIcon({ modelId: "custom-model", provider: "moonshot" }).key).toBe("moonshot");
    expect(resolveModelIcon({ modelId: "custom-model", provider: "anthropic" }).key).toBe("anthropic");
  });

  it("falls back to the generic model icon", () => {
    expect(resolveModelIcon({}).key).toBe("generic-model");
    expect(resolveModelIcon(undefined).key).toBe("generic-model");
    expect(resolveModelIcon({ modelId: "unknown-model", provider: "unknown-vendor" }).key).toBe("generic-model");
  });
});

describe("resolveProviderIcon", () => {
  it("maps every built-in catalog provider to a brand icon", () => {
    const expected: Record<string, string> = {
      openai: "openai",
      anthropic: "anthropic",
      gemini: "google",
      deepseek: "deepseek",
      moonshot: "moonshot",
      dashscope: "alibaba",
      zai: "zai",
      volcengine: "bytedance",
      tencent: "tencent",
      minimax: "minimax",
      xai: "xai",
      mistral: "mistral",
      cohere: "cohere",
      groq: "groq",
      together_ai: "togetherai",
      fireworks_ai: "fireworks",
      openrouter: "openrouter",
    };
    for (const [provider, key] of Object.entries(expected)) {
      expect(resolveProviderIcon(provider)?.key).toBe(key);
    }
  });

  it("returns null for unknown providers", () => {
    expect(resolveProviderIcon("")).toBeNull();
    expect(resolveProviderIcon(undefined)).toBeNull();
    expect(resolveProviderIcon("my-upstream")).toBeNull();
  });
});
