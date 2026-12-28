// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import "@testing-library/jest-dom/vitest";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { AgentUASample, AgentUASamplesResponse } from "@/api/types";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { zhCN } from "@/i18n/zh-CN";
import { api } from "@/lib/api";
import { setLocale } from "@/lib/format";

import { AgentUASamplesTable } from "./AgentUASamplesTable";

vi.mock("@/lib/api", () => ({ api: vi.fn() }));

const samples: AgentUASample[] = [
  {
    user_agent: "claude-cli/1.2.3 (linux)",
    request_count: 1234,
    first_seen_at: "2026-12-20T01:02:03Z",
    last_seen_at: "2026-12-25T10:11:12Z",
    agent: "claude-code",
    matched_rule_index: 0,
    match_kind: "rule",
  },
  {
    user_agent: "Codex/0.9 agent-sdk",
    request_count: 42,
    first_seen_at: "2026-12-21T04:05:06Z",
    last_seen_at: "2026-12-24T07:08:09Z",
    agent: "codex",
    // 前缀回退行携带默认 9 条规则中回退规则的索引（0-based 8），而非 -1。
    matched_rule_index: 8,
    match_kind: "prefix",
  },
  {
    user_agent: "curl/8.5.0",
    request_count: 7,
    first_seen_at: "2026-12-22T01:00:00Z",
    last_seen_at: "2026-12-23T02:00:00Z",
    agent: "",
    matched_rule_index: -1,
    match_kind: "none",
  },
];

const response: AgentUASamplesResponse = { samples, rule_count: 2, limit: 2000 };

function renderTable() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <AgentUASamplesTable />
    </QueryClientProvider>,
  );
}

function sampleCalls() {
  return vi.mocked(api).mock.calls.filter(([path]) => path === "/admin/settings/agent-ua-samples");
}

function expectedDate(value: string, lang: "en" | "zh-CN" = "en") {
  return new Intl.DateTimeFormat(lang, { dateStyle: "short", timeStyle: "short" }).format(new Date(value));
}

describe("AgentUASamplesTable", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    setLocale("en");
    vi.mocked(api).mockReset();
    vi.mocked(api).mockResolvedValue(response);
  });

  it("renders the three match kinds, columns and 1-based rule numbers", async () => {
    renderTable();

    expect(await screen.findAllByTestId("agent-ua-samples-row")).toHaveLength(3);
    expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings/agent-ua-samples");
    expect(screen.getAllByTestId("agent-ua-samples-row")).toHaveLength(3);
    expect(screen.getByText(en["settings.agentUASamples"])).toBeTruthy();
    expect(screen.getByText(en["settings.agentUASamplesHint"])).toBeTruthy();
    for (const key of [
      "settings.agentUASamplesColumnUA",
      "settings.agentUASamplesColumnCount",
      "settings.agentUASamplesColumnLastSeen",
      "settings.agentUASamplesColumnAgent",
      "settings.agentUASamplesColumnStatus",
      "settings.agentUASamplesColumnRule",
    ]) {
      expect(screen.getByText(en[key as keyof typeof en])).toBeTruthy();
    }

    const statuses = screen.getAllByTestId("agent-ua-samples-status");
    expect(statuses.map((el) => el.textContent)).toEqual([
      en["settings.agentUASampleKindRule"],
      en["settings.agentUASampleKindPrefix"],
      en["settings.agentUASampleKindNone"],
    ]);
    const rules = screen.getAllByTestId("agent-ua-samples-rule");
    expect(rules.map((el) => el.textContent)).toEqual(["#1", "—", "—"]);

    const ua = screen.getAllByTestId("agent-ua-samples-ua");
    expect(ua[0]).toHaveClass("font-mono");
    expect(ua[0].getAttribute("title")).toContain(
      en["settings.agentUASamplesFirstSeen"].replace("{date}", expectedDate(samples[0].first_seen_at)),
    );
    expect(ua[0].getAttribute("title")).not.toContain(samples[0].first_seen_at);
    expect(screen.getAllByTestId("agent-ua-samples-count")[0]).toHaveTextContent("1,234");
    expect(screen.getAllByTestId("agent-ua-samples-agent")[0]).toHaveTextContent("claude-code");
    expect(screen.getAllByTestId("agent-ua-samples-last-seen")[0]).toHaveTextContent(
      expectedDate(samples[0].last_seen_at),
    );
  });

  it("localizes the first-seen detail in the title", async () => {
    setLang("zh-CN");
    setLocale("zh-CN");
    renderTable();

    await screen.findAllByTestId("agent-ua-samples-row");
    const title = screen.getAllByTestId("agent-ua-samples-ua")[0].getAttribute("title") ?? "";
    expect(title).toContain(
      zhCN["settings.agentUASamplesFirstSeen"].replace("{date}", expectedDate(samples[0].first_seen_at, "zh-CN")),
    );
  });

  it("filters rows by raw User-Agent and by agent name", async () => {
    renderTable();
    const search = (await screen.findByTestId("agent-ua-samples-search")) as HTMLInputElement;

    fireEvent.change(search, { target: { value: "CURL" } });
    expect(screen.getAllByTestId("agent-ua-samples-row")).toHaveLength(1);
    expect(screen.getByTestId("agent-ua-samples-ua")).toHaveTextContent("curl/8.5.0");

    fireEvent.change(search, { target: { value: "codex" } });
    expect(screen.getAllByTestId("agent-ua-samples-row")).toHaveLength(1);
    expect(screen.getByTestId("agent-ua-samples-ua")).toHaveTextContent("Codex/0.9 agent-sdk");

    fireEvent.change(search, { target: { value: "nothing-matches" } });
    expect(screen.getByTestId("agent-ua-samples-empty")).toHaveTextContent(
      en["settings.agentUASamplesNoMatch"],
    );
    expect(screen.getByTestId("agent-ua-samples-empty")).not.toHaveTextContent(
      en["settings.agentUASamplesEmpty"],
    );
  });

  it("shows the empty state when no samples have been observed", async () => {
    vi.mocked(api).mockResolvedValue({ samples: [], rule_count: 0, limit: 2000 });
    renderTable();

    expect(await screen.findByTestId("agent-ua-samples-empty")).toHaveTextContent(
      en["settings.agentUASamplesEmpty"],
    );
    expect(screen.queryAllByTestId("agent-ua-samples-row")).toHaveLength(0);
  });

  it("shows the error text on a failed request", async () => {
    vi.mocked(api).mockRejectedValue(new Error("samples unavailable"));
    renderTable();

    expect(await screen.findByTestId("agent-ua-samples-error")).toHaveTextContent(
      "samples unavailable",
    );
  });

  it("refetches samples when the refresh button is clicked", async () => {
    renderTable();
    await screen.findAllByTestId("agent-ua-samples-row");
    const before = sampleCalls().length;
    expect(before).toBe(1);

    fireEvent.click(screen.getByTestId("agent-ua-samples-refresh"));

    await waitFor(() => expect(sampleCalls().length).toBe(before + 1));
  });
});
