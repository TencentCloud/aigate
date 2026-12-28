// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { StrictMode } from "react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type {
  Credential,
  ProbeProtocolsResult,
  ProviderCatalogResponse,
  ProviderModel,
} from "@/api/types";
import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { ProvidersPage } from "./index";

vi.mock("@/lib/api", () => ({ api: vi.fn() }));

const credentials: Credential[] = [
  { id: 1, name: "cred-one", description: "", secrets: [], enabled: true, model_refs: 1, mcp_refs: 0, created_at: "", updated_at: "" },
  { id: 2, name: "cred-two", description: "", secrets: [], enabled: true, model_refs: 1, mcp_refs: 0, created_at: "", updated_at: "" },
  { id: 3, name: "cred-three", description: "", secrets: [], enabled: true, model_refs: 0, mcp_refs: 0, created_at: "", updated_at: "" },
];

function row(over: Partial<ProviderModel>): ProviderModel {
  return {
    id: 1,
    provider: "openai",
    model_id: "gpt-4o",
    model_name: "GPT-4o",
    url: "http://up/v1",
    credential_id: 1,
    protocol_types: ["openai-completions"],
    billing_mode: "per_token",
    custom_http_headers: null,
    compat_options: {},
    quota_day: -1,
    rpm_limit: 0,
    tpm_limit: 0,
    enabled: true,
    currency: "USD",
    enable_peak_pricing: false,
    use_upstream_cost: true,
    context_window: 128000,
    max_output_tokens: 8192,
    supports_image: false,
    effort_levels: ["high"],
    current_price: null,
    created_at: "",
    updated_at: "",
    ...over,
  };
}

const baseModels: ProviderModel[] = [
  row({ id: 10, credential_id: 1 }),
  row({ id: 11, credential_id: 2 }),
  row({ id: 12, model_id: "gpt-mini", model_name: "GPT Mini", credential_id: 1 }),
];

const defaultCatalog: ProviderCatalogResponse = {
  version: "test",
  providers: [
    {
      key: "deepseek",
      name: "DeepSeek",
      default_url: "https://api.deepseek.com/v1",
      protocols: ["openai-completions"],
      models: [
        {
          id: "deepseek-chat",
          name: "deepseek-chat",
          protocols: ["openai-completions"],
          context_window: 131072,
          max_output_tokens: 8192,
          supports_image: false,
          effort_levels: [],
          pricing: {
            currency: "USD",
            input_per_million: "0.28",
            output_per_million: "1.1",
            cache_read_per_million: "0.028",
            cache_write_per_million: "",
          },
        },
        {
          id: "deepseek-embed",
          name: "deepseek-embed",
          protocols: ["openai-embeddings"],
          context_window: 8192,
          max_output_tokens: 0,
          supports_image: false,
          effort_levels: [],
        },
      ],
    },
  ],
};

type InstallApiOptions = {
  failCreateGroup?: string;
  failGroupPrice?: string;
  failModelPut?: Record<number, string>;
  failVariantPost?: Record<number, string>;
  applyVariantPosts?: boolean;
  discover?: { ok: boolean; models?: string[]; model_info?: Array<Record<string, unknown>> };
  probe?: () => Promise<ProbeProtocolsResult>;
  catalog?: ProviderCatalogResponse;
  catalogError?: string;
};

function installApi(
  models: ProviderModel[] = baseModels,
  prices: unknown[] = [],
  options: InstallApiOptions = {},
) {
  let currentModels = models.slice();
  let currentPrices = prices.slice();
  let nextCreatedID = 1000;
  vi.mocked(api).mockImplementation((path: string, init?: RequestInit) => {
    const method = init?.method ?? "GET";
    const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : null;
    const rejectUnknown = () => Promise.reject(new Error(`unexpected API call: ${method} ${path}`));

    if (path === "/admin/provider-models" && method === "GET") return Promise.resolve({ models: currentModels });
    if (path === "/admin/credentials" && method === "GET") return Promise.resolve({ credentials });
    if (path === "/admin/service-models" && method === "GET") {
      return Promise.resolve({ service_models: [] });
    }
    if (path === "/admin/provider-catalog" && method === "GET") {
      if (options.catalogError) return Promise.reject(new Error(options.catalogError));
      return Promise.resolve(options.catalog ?? defaultCatalog);
    }
    if (path === "/admin/provider-models/discover" && method === "POST") {
      return Promise.resolve(options.discover ?? { ok: true, models: ["discovered-model"] });
    }
    if (path === "/admin/provider-models/probe-protocols" && method === "POST") {
      if (options.probe) return options.probe();
      return Promise.resolve({ protocols: ["openai-completions"], results: [] });
    }
    if (/^\/admin\/provider-models\/\d+\/prices$/.test(path) && method === "GET") {
      return Promise.resolve({ prices: currentPrices });
    }
    if (/^\/admin\/provider-models\/\d+\/connectivity$/.test(path) && method === "POST") {
      return Promise.resolve({ ok: true, latency_ms: 12 });
    }
    const modelMatch = path.match(/^\/admin\/provider-models\/(\d+)$/);
    if (modelMatch) {
      const id = Number(modelMatch[1]);
      if (method === "PUT" && body) {
        const failure = options.failModelPut?.[id];
        if (failure) return Promise.reject(new Error(failure));
        const patch = body as Partial<ProviderModel>;
        currentModels = currentModels.map((m) => (m.id === id ? { ...m, ...patch } : m));
        return Promise.resolve({});
      }
      if (method === "DELETE") {
        currentModels = currentModels.filter((m) => m.id !== id);
        return Promise.resolve({});
      }
    }
    if (path === "/admin/provider-model-groups" && method === "POST") {
      if (options.failCreateGroup) return Promise.reject(new Error(options.failCreateGroup));
      const rawIDs = body?.credential_ids;
      const credIDs = Array.isArray(rawIDs) ? rawIDs.map(Number) : [];
      const created = credIDs.map((credID) => ({
        ...(body ?? {}),
        id: nextCreatedID++,
        credential_id: credID,
      }));
      return Promise.resolve({ models: created });
    }
    if (/^\/admin\/provider-model-groups\/\d+$/.test(path) && (method === "PUT" || method === "DELETE")) {
      return Promise.resolve({});
    }
    const variantMatch = path.match(/^\/admin\/provider-model-groups\/(\d+)\/variants$/);
    if (variantMatch && method === "POST") {
      const groupID = Number(variantMatch[1]);
      const failure = options.failVariantPost?.[groupID];
      if (failure) return Promise.reject(new Error(failure));
      if (options.applyVariantPosts) {
        const rep = currentModels.find((m) => m.id === groupID);
        if (rep) {
          const credID = Number(body?.credential_id ?? 0);
          currentModels = [...currentModels, { ...rep, id: nextCreatedID++, credential_id: credID }];
        }
      }
      return Promise.resolve({});
    }
    if (/^\/admin\/provider-model-groups\/\d+\/prices$/.test(path) && method === "POST") {
      if (options.failGroupPrice) return Promise.reject(new Error(options.failGroupPrice));
      return Promise.resolve({ models: [] });
    }
    const priceCorrectMatch = path.match(/^\/admin\/provider-model-groups\/(\d+)\/prices\/(\d+)\/correct$/);
    if (priceCorrectMatch && method === "POST" && body) {
      const priceID = Number(priceCorrectMatch[2]);
      currentPrices = currentPrices.map((p) => {
        const row = p as { id: number };
        return row.id === priceID
          ? { ...row, peak_hours: body.peak_hours, base: body.base, rates: body.rates }
          : p;
      });
      return Promise.resolve({
        models: [],
        affected_usage_count: 2,
        skipped_upstream_count: 0,
        resynced_usage_count: 0,
      });
    }
    const priceDeleteMatch = path.match(/^\/admin\/provider-model-groups\/\d+\/prices\/(\d+)$/);
    if (priceDeleteMatch && method === "DELETE") {
      const priceID = Number(priceDeleteMatch[1]);
      currentPrices = currentPrices.filter((p) => (p as { id: number }).id !== priceID);
      return Promise.resolve({});
    }
    return rejectUnknown();
  });
}

function renderPage(strict = false) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const page = (
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <ProvidersPage />
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>
  );
  return render(strict ? <StrictMode>{page}</StrictMode> : page);
}

// ServiceModelsProbe 只代表另一个正在观察 ["service-models"] 的页面（模型服务页）：
// 供应商保存后必须失效这份缓存，探针才会重新拉取。
function ServiceModelsProbe() {
  useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: unknown[] }>("/admin/service-models"),
  });
  return null;
}

function renderPageWithServiceModelsProbe() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <ServiceModelsProbe />
          <ProvidersPage />
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

async function expandProvider() {
  const providerRow = await screen.findByTestId("provider-row-openai");
  fireEvent.click(within(providerRow).getByRole("button", { name: /openai/i }));
  return providerRow;
}

function apiCalls(path: string, method: string) {
  return vi
    .mocked(api)
    .mock.calls.filter(([p, init]) => p === path && (init?.method ?? "GET") === method)
    .map(([, init]) => (init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {}));
}

describe("ProvidersPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockReset();
    installApi();
  });

  it("aggregates models by model group and edits model-level fields via the group endpoint", async () => {
    renderPage();
    const providerRow = await expandProvider();
    expect(within(providerRow).getByText("cred-one, cred-two")).toBeTruthy();
    expect(within(providerRow).getByText("2")).toBeTruthy();

    const modelRow = await screen.findByTestId("model-row-gpt-4o");
    expect(within(modelRow).getByText("2 variant(s)")).toBeTruthy();
    expect(within(modelRow).getByTestId("model-price-status").textContent).toContain("No price");
    expect(screen.getAllByTestId("model-row-gpt-4o")).toHaveLength(1);

    fireEvent.click(within(modelRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit model" });
    const context = within(drawer).getByTestId("model-context-window") as HTMLInputElement;
    expect(context.value).toBe("128000");
    fireEvent.change(context, { target: { value: "256000" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/10", "PUT")).toEqual([
        {
          model_name: "GPT-4o",
          quota_day: -1,
          rpm_limit: 0,
          tpm_limit: 0,
          context_window: 256000,
          max_output_tokens: 8192,
          supports_image: false,
          effort_levels: ["high"],
        },
      ]);
    });
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Edit model" })).toBeNull();
    });
  });

  it("shows full provider and credential names in hover titles", async () => {
    const longProvider = "very-long-provider-name-that-overflows-the-column";
    installApi([
      row({ id: 10, provider: longProvider, credential_id: 1 }),
      row({ id: 11, model_id: "gpt-mini", model_name: "GPT Mini", provider: longProvider, credential_id: 2 }),
    ]);
    renderPage();
    const providerRow = await screen.findByTestId("provider-row-" + longProvider);
    expect(within(providerRow).getByText(longProvider).getAttribute("title")).toBe(longProvider);
    expect(within(providerRow).getByText("cred-one, cred-two").getAttribute("title")).toBe("cred-one, cred-two");
  });

  it("shows brand logos for known providers and initials for unknown ones", async () => {
    installApi([
      row({ id: 10, provider: "openai", credential_id: 1 }),
      row({ id: 11, provider: "groq", model_id: "llama-3", credential_id: 1 }),
      row({ id: 12, provider: "my-upstream", model_id: "custom", credential_id: 1 }),
    ]);
    renderPage();
    const openaiRow = await screen.findByTestId("provider-row-openai");
    expect(openaiRow.querySelector('[data-provider-logo="openai"]')).not.toBeNull();
    const groqRow = screen.getByTestId("provider-row-groq");
    expect(groqRow.querySelector('[data-provider-logo="groq"]')).not.toBeNull();
    const customRow = screen.getByTestId("provider-row-my-upstream");
    expect(customRow.querySelector("[data-provider-logo]")).toBeNull();
    expect(within(customRow).getByText("MY")).toBeTruthy();
  });

  it("shows the model type column with modes of every variant in the group", async () => {
    installApi([
      row({ id: 10, credential_id: 1, mode: "chat" }),
      row({ id: 11, credential_id: 2, mode: "embedding" }),
      row({ id: 12, credential_id: 3, mode: "decisions" }),
    ]);
    renderPage();
    await expandProvider();
    expect(screen.getByText("Model type")).toBeTruthy();
    const modelRow = await screen.findByTestId("model-row-gpt-4o");
    expect(within(modelRow).getByText("Chat")).toBeTruthy();
    expect(within(modelRow).getByText("Embedding")).toBeTruthy();
    expect(within(modelRow).getByText("Decisions")).toBeTruthy();
  });

  it("does not invent a mode when the API omits it", async () => {
    installApi([row({ id: 10, credential_id: 1 }), row({ id: 11, credential_id: 2 })]);
    renderPage();
    await expandProvider();
    const modelRow = await screen.findByTestId("model-row-gpt-4o");
    const modeCell = within(modelRow).getByTestId("model-mode-gpt-4o");
    expect(modeCell.textContent).toBe("");
    expect(within(modeCell).queryByText("Chat")).toBeNull();
  });

  it("toggles enabled state for all variants in a model group from the model row", async () => {
    renderPage();
    const providerRow = await expandProvider();
    expect(within(providerRow).getByRole("button", { name: "Disable all" })).toBeTruthy();
    const modelRow = await screen.findByTestId("model-row-gpt-4o");
    expect(within(modelRow).getByTestId("model-enabled-summary").textContent).toBe("2/2");

    fireEvent.click(within(modelRow).getByRole("button", { name: "Disable all" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/10", "PUT")).toEqual([{ enabled: false }]);
      expect(apiCalls("/admin/provider-models/11", "PUT")).toEqual([{ enabled: false }]);
    });
    expect(apiCalls("/admin/provider-models/12", "PUT")).toHaveLength(0);
    await waitFor(() => {
      expect(within(screen.getByTestId("model-row-gpt-4o")).getByTestId("model-enabled-summary").textContent).toBe("0/2");
    });
    expect(within(screen.getByTestId("model-row-gpt-4o")).getByRole("button", { name: "Enable all" })).toBeTruthy();

    fireEvent.click(within(screen.getByTestId("model-row-gpt-4o")).getByRole("button", { name: "Enable all" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/10", "PUT")).toEqual([{ enabled: false }, { enabled: true }]);
      expect(apiCalls("/admin/provider-models/11", "PUT")).toEqual([{ enabled: false }, { enabled: true }]);
    });
    await waitFor(() => {
      expect(within(screen.getByTestId("model-row-gpt-4o")).getByTestId("model-enabled-summary").textContent).toBe("2/2");
    });
  });

  it("reports partial failures when batch toggling a model group", async () => {
    installApi(baseModels, [], { failModelPut: { 11: "row locked" } });
    renderPage();
    await expandProvider();
    const modelRow = await screen.findByTestId("model-row-gpt-4o");
    fireEvent.click(within(modelRow).getByRole("button", { name: "Disable all" }));
    const message = "1 of 2 operations failed: row locked";
    await waitFor(() => {
      expect(screen.getAllByText(message).length).toBeGreaterThan(0);
    });
    await waitFor(() => {
      expect(within(screen.getByTestId("model-row-gpt-4o")).getByTestId("model-enabled-summary").textContent).toBe("1/2");
    });
    expect(apiCalls("/admin/provider-models/10", "PUT")).toEqual([{ enabled: false }]);
    expect(apiCalls("/admin/provider-models/11", "PUT")).toEqual([{ enabled: false }]);
  });

  it("batches enable and disable for all variants in the model drawer", async () => {
    renderPage();
    await expandProvider();
    const modelRow = await screen.findByTestId("model-row-gpt-4o");
    fireEvent.click(within(modelRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit model" });

    fireEvent.click(within(drawer).getByRole("button", { name: "Disable all" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/10", "PUT")).toEqual([{ enabled: false }]);
      expect(apiCalls("/admin/provider-models/11", "PUT")).toEqual([{ enabled: false }]);
    });
    await waitFor(() => {
      expect(within(within(drawer).getByTestId("variant-row-10")).getByText("Disabled")).toBeTruthy();
    });

    fireEvent.click(within(drawer).getByRole("button", { name: "Enable all" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/10", "PUT")).toEqual([{ enabled: false }, { enabled: true }]);
      expect(apiCalls("/admin/provider-models/11", "PUT")).toEqual([{ enabled: false }, { enabled: true }]);
    });
    await waitFor(() => {
      expect(within(within(drawer).getByTestId("variant-row-10")).getByText("Enabled")).toBeTruthy();
    });
  });

  it("creates a provider with multiple credentials via the group endpoint", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");

    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "new-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://new/v1" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "new-model" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));

    // 未选择任何凭据时保存被拦住。
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    expect((await within(drawer).findAllByText("Select at least one credential (or No credential)")).length).toBeGreaterThan(0);
    expect(apiCalls("/admin/provider-model-groups", "POST")).toHaveLength(0);

    await within(drawer).findByTestId("provider-credential-1");
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByTestId("provider-credential-2"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "new-prov",
        model_id: "new-model",
        url: "http://new/v1",
        credential_ids: [1, 2],
      });
    });
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "New provider" })).toBeNull();
    });
  });

  it("invalidates the service-model list after a provider is saved", async () => {
    renderPageWithServiceModelsProbe();
    await screen.findByTestId("provider-row-openai");
    await waitFor(() => {
      expect(apiCalls("/admin/service-models", "GET")).toHaveLength(1);
    });

    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "new-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://new/v1" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "new-model" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    await within(drawer).findByTestId("provider-credential-1");
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/admin/service-models", "GET")).toHaveLength(2);
    });
  });

  it("diffs credentials when editing a provider: adds variants and removes rows", async () => {
    renderPage();
    await expandProvider();
    const providerRow = screen.getByTestId("provider-row-openai");
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });
    expect(within(drawer).getByTestId("existing-model-gpt-4o").textContent).toContain("2 variant(s)");
    expect(within(drawer).getByTestId("existing-model-gpt-mini").textContent).toContain("1 variant(s)");

    // 移除 cred-two（删除对应行），新增 cred-three（给每个模型组加一条变体）。
    await within(drawer).findByTestId("provider-credential-2");
    fireEvent.click(within(drawer).getByTestId("provider-credential-2"));
    fireEvent.click(within(drawer).getByTestId("provider-credential-3"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/10/variants", "POST")).toEqual([{ credential_id: 3 }]);
      expect(apiCalls("/admin/provider-model-groups/12/variants", "POST")).toEqual([{ credential_id: 3 }]);
    });
    expect(apiCalls("/admin/provider-models/11", "DELETE")).toEqual([{}]);
    expect(apiCalls("/admin/provider-models/10", "PUT")).toHaveLength(0);
  });

  it("manages credential variants from the expanded model row", async () => {
    renderPage();
    await expandProvider();
    const modelRow = await screen.findByTestId("model-row-gpt-4o");
    fireEvent.click(within(modelRow).getByRole("button", { name: "Expand" }));

    expect(await screen.findByTestId("variant-row-10")).toBeTruthy();
    expect(screen.getByTestId("variant-row-11")).toBeTruthy();

    // 下拉排除组内已用凭据，只留下 cred-three 与无凭据。
    const addSelect = screen.getByTestId("add-variant-credential-10") as HTMLSelectElement;
    expect(addSelect.getAttribute("aria-label")).toBe("Select credential");
    const optionLabels = [...addSelect.options].map((o) => o.textContent);
    expect(optionLabels).toEqual(["cred-three", "No credential (local, no auth)"]);
    fireEvent.change(addSelect, { target: { value: "3" } });
    fireEvent.click(screen.getByRole("button", { name: "Add credential variant" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/10/variants", "POST")).toEqual([{ credential_id: 3 }]);
    });

    // 编辑单条变体只走行级 PUT；凭据下拉排除同组其他行已用的 cred-one，保留当前值。
    fireEvent.click(within(screen.getByTestId("variant-row-11")).getByRole("button", { name: "Edit" }));
    const variantDrawer = await screen.findByRole("dialog", { name: "Edit credential variant" });
    const variantCredential = within(variantDrawer).getByTestId("variant-credential") as HTMLSelectElement;
    expect([...variantCredential.options].map((o) => o.textContent)).toEqual([
      "No credential (local, no auth)",
      "cred-two",
      "cred-three",
    ]);
    expect(variantCredential.value).toBe("2");
    fireEvent.change(within(variantDrawer).getByTestId("variant-url"), { target: { value: "http://changed/v1" } });
    fireEvent.click(within(variantDrawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/11", "PUT")).toEqual([
        { credential_id: 2, url: "http://changed/v1", enabled: true },
      ]);
    });

    // 删除变体走行级 DELETE。
    fireEvent.click(within(screen.getByTestId("variant-row-10")).getByRole("button", { name: "Delete" }));
    const confirm = await screen.findByRole("alertdialog", { name: "Delete" });
    fireEvent.click(within(confirm).getByRole("button", { name: "Confirm" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/10", "DELETE")).toEqual([{}]);
    });
  });

  it("uses model-group endpoints in the price drawer and corrects a snapshot", async () => {
    const price = {
      id: 99,
      provider_model_id: 12,
      currency: "USD",
      effective_at: "2026-01-01T00:00:00Z",
      peak_hours: "{}",
      base: { input_nanos: "0", output_nanos: "0", cache_read_nanos: "0", cache_write_nanos: "0" },
      rates: [],
      usage_count: 0,
      created_at: "",
    };
    installApi(baseModels, [price]);
    renderPage();
    await expandProvider();
    const modelRow = await screen.findByTestId("model-row-gpt-mini");
    fireEvent.click(within(modelRow).getByRole("button", { name: "Prices" }));
    const drawer = await screen.findByRole("dialog", { name: "Prices" });

    fireEvent.click(await within(drawer).findByRole("button", { name: "Save settings" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/12", "PUT")).toEqual([
        { currency: "USD", enable_peak_pricing: false, use_upstream_cost: true },
      ]);
    });

    fireEvent.click(await within(drawer).findByTestId("price-row-correct-99"));
    fireEvent.change(within(drawer).getByTestId("price-base-output"), { target: { value: "2" } });
    fireEvent.click(within(drawer).getByTestId("price-submit-correct"));
    const correctConfirm = await screen.findByRole("alertdialog", { name: "Correct and recalculate history" });
    fireEvent.click(within(correctConfirm).getByRole("button", { name: "Confirm" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/12/prices/99/correct", "POST")).toEqual([
        {
          peak_hours: "{}",
          base: { input_nanos: "0", output_nanos: "2000000000", cache_read_nanos: "0", cache_write_nanos: "0" },
          rates: [],
        },
      ]);
    });

    fireEvent.click(await within(drawer).findByTestId("price-submit-append"));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/12/prices", "POST")).toHaveLength(1);
    });

    fireEvent.click(within(within(drawer).getByTestId("price-version")).getByRole("button", { name: "Delete" }));
    const confirm = await screen.findByRole("alertdialog", { name: "Delete" });
    fireEvent.click(within(confirm).getByRole("button", { name: "Confirm" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/12/prices/99", "DELETE")).toEqual([{}]);
    });
  });

  it("fetches discovered models with credential_id and without api_key", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");

    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "new-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://new/v1" } });

    // 未选择凭据时拒绝拉取并显示必选错误。
    fireEvent.click(within(drawer).getByRole("button", { name: "Fetch models" }));
    await waitFor(() => {
      const errors = [...drawer.querySelectorAll("p.text-red-600")].map((el) => el.textContent);
      expect(errors).toContain("Select at least one credential (or No credential)");
    });
    expect(apiCalls("/admin/provider-models/discover", "POST")).toHaveLength(0);

    // 选择「无凭据」时显式发送 credential_id: 0。
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Fetch models" }));
    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/discover", "POST")).toEqual([
        { model_type: "openai-completions", url: "http://new/v1", credential_id: 0 },
      ]);
    });
    await waitFor(() => {
      const fetchButton = within(drawer).getByRole("button", { name: "Fetch models" }) as HTMLButtonElement;
      expect(fetchButton.disabled).toBe(false);
    });

    // 选择真实凭据时只传 credential_id，绝不携带明文 api_key。
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Fetch models" }));
    await waitFor(() => {
      const calls = apiCalls("/admin/provider-models/discover", "POST");
      expect(calls).toHaveLength(2);
      expect(calls[1]).toEqual({ model_type: "openai-completions", url: "http://new/v1", credential_id: 1 });
      expect(calls[1]).not.toHaveProperty("api_key");
    });
  });

  it("offers openai-embeddings in the other protocol select and sends it on create", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    const select = within(drawer).getByLabelText("Other protocol") as HTMLSelectElement;
    expect([...select.options].map((o) => o.value)).toContain("openai-embeddings");

    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "embed-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://embed/v1" } });
    fireEvent.change(select, { target: { value: "openai-embeddings" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "text-embedding-3-small" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    await within(drawer).findByTestId("provider-credential-none");
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "embed-prov",
        model_id: "text-embedding-3-small",
        protocol_types: ["openai-embeddings"],
        credential_ids: [0],
      });
    });
  });

  it("offers openai-images in the other protocol select and sends it on create", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    const select = within(drawer).getByLabelText("Other protocol") as HTMLSelectElement;
    expect([...select.options].map((o) => o.value)).toContain("openai-images");

    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "image-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://image/v1" } });
    fireEvent.change(select, { target: { value: "openai-images" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "gpt-image-1" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    await within(drawer).findByTestId("provider-credential-none");
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "image-prov",
        model_id: "gpt-image-1",
        protocol_types: ["openai-images"],
        credential_ids: [0],
      });
    });
  });

  it("offers cohere-rerank in the other protocol select and sends it on create", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    const select = within(drawer).getByLabelText("Other protocol") as HTMLSelectElement;
    expect([...select.options].map((o) => o.value)).toContain("cohere-rerank");

    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "rerank-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://rerank/v1" } });
    fireEvent.change(select, { target: { value: "cohere-rerank" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "cohere/rerank-v3.5" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    await within(drawer).findByTestId("provider-credential-none");
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "rerank-prov",
        model_id: "cohere/rerank-v3.5",
        protocol_types: ["cohere-rerank"],
        credential_ids: [0],
      });
    });
  });

  it("maps discovered mode to protocol on create and stops offering systemone", async () => {
    installApi(baseModels, [], {
      discover: {
        ok: true,
        models: ["lay-decision", "emb-a", "chat-a", "no-mode-a"],
        model_info: [
          { id: "lay-decision", mode: "decisions" },
          { id: "emb-a", mode: "embedding" },
          { id: "chat-a", mode: "chat" },
          { id: "no-mode-a" },
        ],
      },
    });
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });

    const select = within(drawer).getByLabelText("Other protocol") as HTMLSelectElement;
    expect([...select.options].map((o) => o.value)).not.toContain("systemone");
    expect([...select.options].map((o) => o.value)).toContain("openai-decisions");

    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "mixed-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://mixed/v1" } });
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByTestId("provider-protocol-openai-completions"));
    fireEvent.click(within(drawer).getByTestId("provider-protocol-anthropic-messages"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Fetch models" }));

    await within(drawer).findByTestId("fetch-meta-lay-decision");
    // 上游声明的 mode 标签展示在拉取列表里。
    expect(within(drawer).getByTestId("fetch-meta-lay-decision").textContent).toContain("Decisions");
    expect(within(drawer).getByTestId("fetch-meta-emb-a").textContent).toContain("Embedding");
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(4);
      const byModel = new Map(calls.map((c) => [c.model_id as string, c]));
      expect(byModel.get("lay-decision")).toMatchObject({ protocol_types: ["openai-decisions"] });
      expect(byModel.get("emb-a")).toMatchObject({ protocol_types: ["openai-embeddings"] });
      expect(byModel.get("chat-a")).toMatchObject({ protocol_types: ["anthropic-messages"] });
      expect(byModel.get("no-mode-a")).toMatchObject({ protocol_types: ["anthropic-messages"] });
    });
  });

  it("keeps the current systemone protocol visible when editing a legacy systemone provider", async () => {
    installApi([row({ id: 30, credential_id: 1, protocol_types: ["systemone"], provider: "sys", model_id: "sys-model" })]);
    renderPage();
    await screen.findByTestId("provider-row-sys");
    const providerRow = screen.getByTestId("provider-row-sys");
    fireEvent.click(within(providerRow).getByRole("button", { name: /sys/i }));
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });

    const select = within(drawer).getByLabelText("Other protocol") as HTMLSelectElement;
    expect(select.value).toBe("systemone");
    expect([...select.options].map((o) => o.value)).toContain("systemone");
  });

  it("creates a no-credential provider with credential_ids [0]", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "local-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://local/v1" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "local-model" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    await within(drawer).findByTestId("provider-credential-none");
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "local-prov",
        model_id: "local-model",
        credential_ids: [0],
      });
    });
    expect(
      vi.mocked(api).mock.calls.filter(([p]) => String(p).includes("/variants")),
    ).toHaveLength(0);
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "New provider" })).toBeNull();
    });
  });

  it("batches provider rename, endpoint, and protocol updates when editing", async () => {
    renderPage();
    await expandProvider();
    const providerRow = screen.getByTestId("provider-row-openai");
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });

    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "renamed" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://renamed/v1" } });
    fireEvent.click(within(drawer).getByTestId("provider-protocol-openai-completions"));
    fireEvent.click(within(drawer).getByTestId("provider-protocol-anthropic-messages"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      for (const id of [10, 11, 12]) {
        expect(apiCalls("/admin/provider-models/" + id, "PUT")).toEqual([
          { provider: "renamed" },
          { url: "http://renamed/v1" },
        ]);
      }
      expect(apiCalls("/admin/provider-model-groups/10", "PUT")).toEqual([{ protocol_types: ["anthropic-messages"] }]);
      expect(apiCalls("/admin/provider-model-groups/12", "PUT")).toEqual([{ protocol_types: ["anthropic-messages"] }]);
    });
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Edit provider" })).toBeNull();
    });
  });

  it("splits mixed no-credential and real credentials when adding a model while editing", async () => {
    renderPage();
    await expandProvider();
    const providerRow = screen.getByTestId("provider-row-openai");
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });

    await within(drawer).findByTestId("provider-credential-none");
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "gpt-new" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "openai",
        model_id: "gpt-new",
        credential_ids: [1, 2],
      });
      expect(calls[0].credential_ids).not.toContain(0);
    });
    await waitFor(() => {
      expect(apiCalls("/admin/provider-model-groups/1000/variants", "POST")).toEqual([{ credential_id: 0 }]);
    });
    expect(apiCalls("/admin/provider-model-groups/10/variants", "POST")).toEqual([{ credential_id: 0 }]);
    expect(apiCalls("/admin/provider-model-groups/12/variants", "POST")).toEqual([{ credential_id: 0 }]);
  });

  it("shows batch failures via toast and closes the drawer", async () => {
    installApi(baseModels, [], { failCreateGroup: "group create failed" });
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "new-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://new/v1" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "new-model" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    await within(drawer).findByTestId("provider-credential-1");
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    const message = "1 of 1 operations failed: group create failed";
    await waitFor(() => {
      expect(screen.getByText(message)).toBeTruthy();
      expect(screen.queryByRole("dialog", { name: "New provider" })).toBeNull();
    });
  });

  it("keeps the batch failure toast visible after a successful rename unmounts the drawer", async () => {
    installApi(baseModels, [], { failCreateGroup: "group create failed" });
    renderPage();
    await expandProvider();
    const providerRow = screen.getByTestId("provider-row-openai");
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "renamed" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "gpt-new" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    const message = "1 of 4 operations failed: group create failed";
    await waitFor(() => {
      expect(screen.getAllByText(message).length).toBeGreaterThan(0);
    });
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Edit provider" })).toBeNull();
    });
    expect(screen.getByText(message)).toBeTruthy();
  });

  it("deletes the newly created group when the mixed-credential variant post fails", async () => {
    installApi(baseModels, [], { failVariantPost: { 1000: "variant create failed" } });
    renderPage();
    await expandProvider();
    const providerRow = screen.getByTestId("provider-row-openai");
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });

    await within(drawer).findByTestId("provider-credential-none");
    fireEvent.click(within(drawer).getByTestId("provider-credential-none"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "gpt-new" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    const message = "1 of 3 operations failed: variant create failed";
    await waitFor(() => {
      const createCalls = apiCalls("/admin/provider-model-groups", "POST");
      expect(createCalls).toHaveLength(1);
      expect(createCalls[0]).toMatchObject({ model_id: "gpt-new", credential_ids: [1, 2] });
      expect(apiCalls("/admin/provider-model-groups/1000/variants", "POST")).toEqual([{ credential_id: 0 }]);
      const groupDeletes = vi
        .mocked(api)
        .mock.calls.filter(
          ([p, init]) =>
            /^\/admin\/provider-model-groups\/\d+$/.test(String(p)) && (init?.method ?? "GET") === "DELETE",
        )
        .map(([p]) => p);
      expect(groupDeletes).toEqual(["/admin/provider-model-groups/1000"]);
      expect(screen.getByText(message)).toBeTruthy();
      expect(screen.queryByRole("dialog", { name: "Edit provider" })).toBeNull();
    });
  });

  it("closes on partial failure and rebuilds provider state from server data when reopened", async () => {
    installApi(baseModels, [], { failVariantPost: { 10: "variant conflict" }, applyVariantPosts: true });
    renderPage();
    await expandProvider();
    const providerRow = screen.getByTestId("provider-row-openai");
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });

    await within(drawer).findByTestId("provider-credential-2");
    fireEvent.click(within(drawer).getByTestId("provider-credential-2"));
    fireEvent.click(within(drawer).getByTestId("provider-credential-3"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    const message = "1 of 3 operations failed: variant conflict";
    await waitFor(() => {
      expect(screen.getByText(message)).toBeTruthy();
      expect(screen.queryByRole("dialog", { name: "Edit provider" })).toBeNull();
    });

    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const reopened = await screen.findByRole("dialog", { name: "Edit provider" });
    await within(reopened).findByTestId("provider-credential-1");
    expect((within(reopened).getByTestId("provider-credential-1") as HTMLInputElement).checked).toBe(true);
    expect((within(reopened).getByTestId("provider-credential-2") as HTMLInputElement).checked).toBe(false);
    expect((within(reopened).getByTestId("provider-credential-3") as HTMLInputElement).checked).toBe(true);
    expect(within(reopened).getByTestId("existing-model-gpt-4o").textContent).toContain("1 variant(s)");
    expect(within(reopened).getByTestId("existing-model-gpt-mini").textContent).toContain("2 variant(s)");
  });

  it("does not rewrite the provider when an untrimmed legacy name is saved unchanged", async () => {
    installApi(baseModels.map((m) => ({ ...m, provider: " openai " })));
    renderPage();
    const providerRow = await waitFor(() => {
      const row = document.querySelector('[data-testid="provider-row- openai "]');
      if (!row) throw new Error("provider row missing");
      return row as HTMLElement;
    });
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Edit provider" })).toBeNull();
    });
    expect(apiCalls("/admin/provider-models/10", "PUT")).toHaveLength(0);
    expect(apiCalls("/admin/provider-models/11", "PUT")).toHaveLength(0);
    expect(apiCalls("/admin/provider-models/12", "PUT")).toHaveLength(0);
  });

  it("auto-probes protocols and creates models with the final checked set", async () => {
    const probe = vi.fn().mockResolvedValue({
      protocols: ["openai-completions", "openai-responses"],
      results: [
        { protocol: "openai-completions", supported: true, status: 405 },
        { protocol: "anthropic-messages", supported: false, status: 404 },
        { protocol: "openai-responses", supported: true, status: 405 },
      ],
    });
    installApi(baseModels, [], { probe });
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "probed" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://probed/v1" } });
    await within(drawer).findByTestId("provider-credential-1");
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));

    await waitFor(() => {
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")).toEqual([
        { url: "http://probed/v1", credential_id: 1 },
      ]);
    });
    await waitFor(() => {
      expect((within(drawer).getByTestId("provider-protocol-openai-completions") as HTMLInputElement).checked).toBe(true);
      expect((within(drawer).getByTestId("provider-protocol-openai-responses") as HTMLInputElement).checked).toBe(true);
      expect((within(drawer).getByTestId("provider-protocol-anthropic-messages") as HTMLInputElement).checked).toBe(false);
    });

    // 取消勾选一项后，创建请求体应带最终勾选集合。
    fireEvent.click(within(drawer).getByTestId("provider-protocol-openai-completions"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "probed-model" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({ model_id: "probed-model", protocol_types: ["openai-responses"] });
    });
  });

  it("re-probes protocols when editing and only writes the group after save", async () => {
    const probe = vi.fn().mockResolvedValue({
      protocols: ["openai-completions", "anthropic-messages"],
      results: [],
    });
    installApi(baseModels, [], { probe });
    renderPage();
    const providerRow = await expandProvider();
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });
    await within(drawer).findByTestId("provider-protocol-openai-completions");
    fireEvent.click(within(drawer).getByRole("button", { name: "Re-probe" }));

    await waitFor(() => {
      expect((within(drawer).getByTestId("provider-protocol-anthropic-messages") as HTMLInputElement).checked).toBe(true);
    });
    expect(apiCalls("/admin/provider-model-groups/10", "PUT")).toHaveLength(0);
    expect(apiCalls("/admin/provider-model-groups/12", "PUT")).toHaveLength(0);

    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const expected = [{ protocol_types: ["anthropic-messages", "openai-completions"] }];
      expect(apiCalls("/admin/provider-model-groups/10", "PUT")).toEqual(expected);
      expect(apiCalls("/admin/provider-model-groups/12", "PUT")).toEqual(expected);
    });
  });

  it("shows the union of protocols across a provider's models", async () => {
    installApi([
      row({ id: 10, credential_id: 1, model_id: "gpt-4o", protocol_types: ["openai-completions"] }),
      row({ id: 11, credential_id: 2, model_id: "gpt-4o", protocol_types: ["openai-responses"] }),
    ]);
    renderPage();
    const providerRow = await screen.findByTestId("provider-row-openai");
    expect(within(providerRow).getByText("openai-completions, openai-responses")).toBeTruthy();
  });

  it("keeps manual creation working when the protocol probe fails", async () => {
    const probe = vi.fn().mockRejectedValue(new Error("upstream down"));
    installApi(baseModels, [], { probe });
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "probe-fail" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://fail/v1" } });
    await within(drawer).findByTestId("provider-credential-1");
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    const probeError = await within(drawer).findByTestId("provider-probe-error");
    expect(probeError.textContent).toContain("upstream down");

    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "manual-model" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({ model_id: "manual-model", protocol_types: ["openai-completions"] });
    });
  });

  it("does not auto-probe when editing and re-applies the probe result on Re-probe", async () => {
    const probe = vi
      .fn()
      .mockResolvedValueOnce({ protocols: ["openai-completions"], results: [] })
      .mockResolvedValueOnce({ protocols: ["openai-completions", "openai-responses"], results: [] });
    installApi(baseModels, [], { probe });
    renderPage();
    const providerRow = await expandProvider();
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });
    await within(drawer).findByTestId("provider-protocol-anthropic-messages");
    // 编辑抽屉打开后不应自动探测，否则无关编辑的保存会回写 protocol_types。
    expect(probe).not.toHaveBeenCalled();

    // 显式「重新探测」应先应用一次探测结果；手动勾选后再探测应强制回填。
    fireEvent.click(within(drawer).getByRole("button", { name: "Re-probe" }));
    await waitFor(() => expect(probe).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect((within(drawer).getByTestId("provider-protocol-openai-completions") as HTMLInputElement).checked).toBe(true),
    );
    fireEvent.click(within(drawer).getByTestId("provider-protocol-anthropic-messages"));
    expect((within(drawer).getByTestId("provider-protocol-anthropic-messages") as HTMLInputElement).checked).toBe(true);
    fireEvent.click(within(drawer).getByRole("button", { name: "Re-probe" }));
    await waitFor(() => expect(probe).toHaveBeenCalledTimes(2));
    await waitFor(() => {
      expect((within(drawer).getByTestId("provider-protocol-openai-completions") as HTMLInputElement).checked).toBe(true);
      expect((within(drawer).getByTestId("provider-protocol-openai-responses") as HTMLInputElement).checked).toBe(true);
      expect((within(drawer).getByTestId("provider-protocol-anthropic-messages") as HTMLInputElement).checked).toBe(false);
    });
  });

  it("applies auto-probe results after StrictMode effect re-setup", async () => {
    const probe = vi.fn().mockResolvedValue({ protocols: ["openai-completions", "openai-responses"], results: [] });
    installApi(baseModels, [], { probe });
    renderPage(true);
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "strict" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://strict/v1" } });
    const cred = await within(drawer).findByTestId("provider-credential-1");
    fireEvent.click(cred);
    await waitFor(() => {
      expect((within(drawer).getByTestId("provider-protocol-openai-responses") as HTMLInputElement).checked).toBe(true);
    });
  });

  it("debounces auto-probe on URL input and ignores stale responses", async () => {
    const resolvers: Array<(value: ProbeProtocolsResult) => void> = [];
    installApi(baseModels, [], {
      probe: () =>
        new Promise<ProbeProtocolsResult>((resolve) => {
          resolvers.push(resolve);
        }),
    });
    const { unmount } = renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    await within(drawer).findByTestId("provider-credential-1");

    vi.useFakeTimers();
    try {
      const endpoint = within(drawer).getByLabelText("Endpoint");
      fireEvent.change(endpoint, { target: { value: "http://first/v1" } });
      await act(async () => {
        vi.advanceTimersByTime(200);
      });
      fireEvent.change(endpoint, { target: { value: "http://second/v1" } });
      fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
      await act(async () => {
        vi.advanceTimersByTime(399);
      });
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")).toHaveLength(0);
      await act(async () => {
        vi.advanceTimersByTime(1);
      });
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")).toEqual([
        { url: "http://second/v1", credential_id: 1 },
      ]);

      fireEvent.change(endpoint, { target: { value: "http://third/v1" } });
      await act(async () => {
        vi.advanceTimersByTime(400);
      });
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")).toHaveLength(2);
      // 先返回的新探测结果生效；后返回的过期响应不得覆盖它。
      await act(async () => {
        resolvers[1]({ protocols: ["anthropic-messages"], results: [] });
      });
      expect((within(drawer).getByTestId("provider-protocol-anthropic-messages") as HTMLInputElement).checked).toBe(true);
      expect((within(drawer).getByTestId("provider-protocol-openai-completions") as HTMLInputElement).checked).toBe(false);
      await act(async () => {
        resolvers[0]({ protocols: ["openai-completions"], results: [] });
      });
      expect((within(drawer).getByTestId("provider-protocol-anthropic-messages") as HTMLInputElement).checked).toBe(true);
      expect((within(drawer).getByTestId("provider-protocol-openai-completions") as HTMLInputElement).checked).toBe(false);

      // 手动探测立即生效，并取消尚未触发的自动探测定时器。
      fireEvent.change(endpoint, { target: { value: "http://manual/v1" } });
      fireEvent.click(within(drawer).getByRole("button", { name: "Re-probe" }));
      await act(async () => {});
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")).toHaveLength(3);
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")[2]).toEqual({
        url: "http://manual/v1",
        credential_id: 1,
      });
      await act(async () => {
        vi.advanceTimersByTime(1000);
      });
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")).toHaveLength(3);

      // 卸载后清理定时器，不再发出探测请求。
      fireEvent.change(endpoint, { target: { value: "http://late/v1" } });
      unmount();
      await act(async () => {
        vi.advanceTimersByTime(1000);
      });
      expect(apiCalls("/admin/provider-models/probe-protocols", "POST")).toHaveLength(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("selecting a built-in provider prefills the form and creating a model also posts its price", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    await within(drawer).findByTestId("provider-catalog-select");

    fireEvent.change(within(drawer).getByTestId("provider-catalog-select"), { target: { value: "deepseek" } });
    expect((within(drawer).getByTestId("provider-input") as HTMLInputElement).value).toBe("deepseek");
    expect((within(drawer).getByLabelText("Endpoint") as HTMLInputElement).value).toBe(
      "https://api.deepseek.com/v1",
    );
    expect((within(drawer).getByTestId("provider-protocol-openai-completions") as HTMLInputElement).checked).toBe(true);

    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByTestId("builtin-model-deepseek-chat"));
    fireEvent.click(within(drawer).getByTestId("builtin-model-deepseek-embed"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(2);
      const byModel = new Map(calls.map((call) => [call.model_id as string, call]));
      expect(byModel.get("deepseek-chat")).toMatchObject({
        provider: "deepseek",
        model_name: "deepseek-chat",
        url: "https://api.deepseek.com/v1",
        protocol_types: ["openai-completions"],
        enabled: true,
        rpm_limit: 0,
        tpm_limit: 0,
        context_window: 131072,
        max_output_tokens: 8192,
        supports_image: false,
        effort_levels: [],
        currency: "USD",
        credential_ids: [1],
      });
      const embed = byModel.get("deepseek-embed");
      expect(embed).toMatchObject({
        provider: "deepseek",
        model_name: "deepseek-embed",
        url: "https://api.deepseek.com/v1",
        protocol_types: ["openai-embeddings"],
        context_window: 8192,
        max_output_tokens: 0,
        supports_image: false,
        effort_levels: [],
        credential_ids: [1],
      });
      expect(embed).not.toHaveProperty("currency");
    });
    await waitFor(() => {
      const priceCalls = vi
        .mocked(api)
        .mock.calls.filter(
          ([path, init]) =>
            /^\/admin\/provider-model-groups\/\d+\/prices$/.test(String(path)) &&
            (init?.method ?? "GET") === "POST",
        )
        .map(([, init]) => JSON.parse(String(init?.body)) as Record<string, unknown>);
      expect(priceCalls).toHaveLength(1);
      expect(priceCalls[0]).toMatchObject({
        currency: "USD",
        peak_hours: "{}",
        base: {
          input_nanos: "280000000",
          output_nanos: "1100000000",
          cache_read_nanos: "28000000",
          cache_write_nanos: "0",
        },
        rates: [],
      });
      expect(typeof priceCalls[0].effective_at).toBe("string");
      expect(new Date(priceCalls[0].effective_at as string).toISOString()).toBe(priceCalls[0].effective_at);
    });
  });

  it("unchecking reference price import omits currency and price request", async () => {
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    await within(drawer).findByTestId("provider-catalog-select");

    fireEvent.change(within(drawer).getByTestId("provider-catalog-select"), { target: { value: "deepseek" } });
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByTestId("builtin-model-deepseek-chat"));
    fireEvent.click(await within(drawer).findByTestId("builtin-price-import"));
    fireEvent.click(within(drawer).getByTestId("builtin-model-deepseek-embed"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(2);
      for (const call of calls) expect(call).not.toHaveProperty("currency");
    });
    expect(
      vi.mocked(api).mock.calls.filter(
        ([path, init]) =>
          /^\/admin\/provider-model-groups\/\d+\/prices$/.test(String(path)) &&
          (init?.method ?? "GET") === "POST",
      ),
    ).toHaveLength(0);
  });

  it("shows the latest selected model's CNY price preview and imports peak and tier settings", async () => {
    const peakHours = {
      timezone: "Asia/Shanghai",
      windows: [
        { workdays: true, start: "09:00", end: "12:00" },
        { workdays: true, start: "14:00", end: "18:00" },
      ],
    };
    const cnyCatalog: ProviderCatalogResponse = {
      version: "test",
      providers: [
        {
          key: "deepseek",
          name: "DeepSeek",
          default_url: "https://api.deepseek.com/v1",
          protocols: ["openai-completions"],
          models: [
            {
              id: "deepseek-v4-pro",
              name: "deepseek-v4-pro",
              protocols: ["openai-completions"],
              context_window: 131072,
              max_output_tokens: 8192,
              supports_image: false,
              effort_levels: [],
              pricing: {
                currency: "CNY",
                input_per_million: "4.5",
                output_per_million: "13.5",
                cache_read_per_million: "0.15",
                cache_write_per_million: "",
                peak_hours: peakHours,
                rates: [
                  { component: "input", period: "peak", context_min_tokens: 0, amount_per_million: "9" },
                  { component: "output", period: "peak", context_min_tokens: 0, amount_per_million: "27" },
                  { component: "cache_read", period: "peak", context_min_tokens: 0, amount_per_million: "0.3" },
                  { component: "input", period: "", context_min_tokens: 128000, amount_per_million: "10" },
                ],
              },
            },
            {
              id: "deepseek-embed",
              name: "deepseek-embed",
              protocols: ["openai-embeddings"],
              context_window: 8192,
              max_output_tokens: 0,
              supports_image: false,
              effort_levels: [],
            },
          ],
        },
      ],
    };
    installApi(baseModels, [], { catalog: cnyCatalog });
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    await within(drawer).findByTestId("provider-catalog-select");

    fireEvent.change(within(drawer).getByTestId("provider-catalog-select"), { target: { value: "deepseek" } });
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByTestId("builtin-model-deepseek-v4-pro"));

    const importCheckbox = await within(drawer).findByTestId("builtin-price-import");
    expect(importCheckbox.closest("label")?.textContent).toContain("Also import pricing configuration (CNY)");
    const preview = within(drawer).getByTestId("builtin-price-preview");
    const previewText = preview.textContent ?? "";
    expect(previewText).toContain("Pricing preview (CNY per 1M tokens)");
    expect(previewText).toContain("Base price");
    expect(previewText).toContain("Peak price");
    expect(previewText).toContain("Input 4.5");
    expect(previewText).toContain("Input 9");
    expect(previewText).toContain("Context ≥ 128000 tokens");
    expect(previewText).toContain("Input 10");
    expect(previewText).toContain("Peak hours: Asia/Shanghai");
    expect(previewText).toContain("Workdays 09:00–12:00");

    // 最近勾选的模型变为无价模型时，预览切换为无官方价提示，已选中的 CNY 模型仍然导入。
    fireEvent.click(within(drawer).getByTestId("builtin-model-deepseek-embed"));
    const latestPreview = within(drawer).getByTestId("builtin-price-preview");
    const latestPreviewText = latestPreview.textContent ?? "";
    expect(latestPreviewText).toContain("Pricing preview");
    expect(latestPreviewText).toContain("No official reference pricing for this model");
    expect(within(drawer).getByTestId("builtin-price-import").closest("label")?.textContent).toContain("CNY");

    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(2);
      const byModel = new Map(calls.map((call) => [call.model_id as string, call]));
      expect(byModel.get("deepseek-v4-pro")).toMatchObject({
        currency: "CNY",
        enable_peak_pricing: true,
        credential_ids: [1],
      });
      expect(byModel.get("deepseek-embed")).not.toHaveProperty("currency");
      expect(byModel.get("deepseek-embed")).not.toHaveProperty("enable_peak_pricing");
    });
    await waitFor(() => {
      const priceCalls = vi
        .mocked(api)
        .mock.calls.filter(
          ([path, init]) =>
            /^\/admin\/provider-model-groups\/\d+\/prices$/.test(String(path)) &&
            (init?.method ?? "GET") === "POST",
        )
        .map(([, init]) => JSON.parse(String(init?.body)) as Record<string, unknown>);
      expect(priceCalls).toHaveLength(1);
      expect(priceCalls[0]).toMatchObject({
        currency: "CNY",
        peak_hours: JSON.stringify(peakHours),
        base: {
          input_nanos: "4500000000",
          output_nanos: "13500000000",
          cache_read_nanos: "150000000",
          cache_write_nanos: "0",
        },
        rates: [
          { component: "input", period: "peak", context_min_tokens: 0, amount_nanos: "9000000000" },
          { component: "output", period: "peak", context_min_tokens: 0, amount_nanos: "27000000000" },
          { component: "cache_read", period: "peak", context_min_tokens: 0, amount_nanos: "300000000" },
          { component: "input", period: "", context_min_tokens: 128000, amount_nanos: "10000000000" },
        ],
      });
    });
  });

  it("existing built-in models are disabled in the edit drawer", async () => {
    installApi([
      row({
        id: 20,
        credential_id: 1,
        provider: "deepseek",
        model_id: "deepseek-chat",
        model_name: "deepseek-chat",
        url: "https://api.deepseek.com/v1",
      }),
    ]);
    renderPage();
    const providerRow = await screen.findByTestId("provider-row-deepseek");
    fireEvent.click(within(providerRow).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit provider" });

    const existing = (await within(drawer).findByTestId("builtin-model-deepseek-chat")) as HTMLInputElement;
    expect(existing.disabled).toBe(true);
    expect(existing.checked).toBe(true);
    const embed = within(drawer).getByTestId("builtin-model-deepseek-embed") as HTMLInputElement;
    expect(embed.disabled).toBe(false);
    fireEvent.click(embed);
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "deepseek",
        model_id: "deepseek-embed",
        url: "https://api.deepseek.com/v1",
        protocol_types: ["openai-embeddings"],
      });
    });
  });

  it("catalog load failure leaves the manual flow usable", async () => {
    installApi(baseModels, [], { catalogError: "boom" });
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });

    expect((await within(drawer).findByTestId("provider-catalog-error")).textContent).toBe(
      "Failed to load the built-in catalog",
    );
    fireEvent.change(within(drawer).getByTestId("provider-input"), { target: { value: "manual-prov" } });
    fireEvent.change(within(drawer).getByLabelText("Endpoint"), { target: { value: "http://manual/v1" } });
    expect((within(drawer).getByTestId("provider-protocol-openai-completions") as HTMLInputElement).checked).toBe(true);
    fireEvent.click(within(drawer).getByRole("button", { name: "Add model" }));
    fireEvent.change(within(drawer).getByTestId("manual-model-id"), { target: { value: "manual-model" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Add" }));
    await within(drawer).findByTestId("provider-credential-1");
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const calls = apiCalls("/admin/provider-model-groups", "POST");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({
        provider: "manual-prov",
        model_id: "manual-model",
        url: "http://manual/v1",
      });
    });
  });

  it("price creation failure is reported as a failed batch item", async () => {
    installApi(baseModels, [], { failGroupPrice: "pricing down" });
    renderPage();
    await screen.findByTestId("provider-row-openai");
    fireEvent.click(screen.getByRole("button", { name: "New provider" }));
    const drawer = await screen.findByRole("dialog", { name: "New provider" });
    await within(drawer).findByTestId("provider-catalog-select");

    fireEvent.change(within(drawer).getByTestId("provider-catalog-select"), { target: { value: "deepseek" } });
    fireEvent.click(within(drawer).getByTestId("provider-credential-1"));
    fireEvent.click(within(drawer).getByTestId("builtin-model-deepseek-chat"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(screen.getByText(/1 of \d+ operations failed: pricing down/)).toBeTruthy();
    });
    expect(apiCalls("/admin/provider-model-groups", "POST")).toHaveLength(1);
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "New provider" })).toBeNull();
    });
  });
});
