const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { QuotaRule } from "@/api/types";
import { MeContext } from "@/components/MeContext";
import { setLang } from "@/i18n";
import type { QuotaSource } from "@/lib/quotaRules";

import { QuotaDrawer } from "./QuotaDrawer";
import type { SummaryEntity } from "./types";

const saveQuota = vi.fn().mockResolvedValue({});

function makeEntity(tokenQuotaRules: string): SummaryEntity {
  return {
    id: 7,
    name: "alice",
    enabled: true,
    groupId: 3,
    createdAt: "",
    tokenQuotaRules,
    rpmLimit: 5,
    tpmLimit: 10,
    maxParallelRequests: 2,
  };
}

function renderDrawer(entity: SummaryEntity, inheritedRules: QuotaRule[] = [], source: QuotaSource = "group") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider
        value={{ id: 1, username: "admin", role: "admin", group_id: 0, group_name: "", quota_unit: "cost" }}
      >
        <QuotaDrawer
          entity={entity}
          inheritedRules={inheritedRules}
          source={source}
          copy={{ unlimitedPolicyHint: "No periodic quota is applied at the entity level." }}
          saveQuota={saveQuota}
          onClose={() => undefined}
          onSaved={() => undefined}
        />
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

describe("QuotaDrawer", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    saveQuota.mockClear();
  });

  it("saves inherited policy as an empty string", async () => {
    renderDrawer(makeEntity(""), [{ mode: "month", limit: 100 }]);

    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(saveQuota).toHaveBeenCalledTimes(1));
    expect(saveQuota.mock.calls[0]?.[0]).toEqual({
      token_quota_rules: "",
      rpm_limit: 5,
      tpm_limit: 10,
      max_parallel_requests: 2,
    });
  });

  it("saves explicitly unlimited policy as an empty array", async () => {
    renderDrawer(makeEntity(""));

    fireEvent.change(screen.getByLabelText("Policy"), { target: { value: "unlimited" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(saveQuota).toHaveBeenCalledTimes(1));
    expect((saveQuota.mock.calls[0]?.[0] as { token_quota_rules: string }).token_quota_rules).toBe("[]");
  });

  it("prefills inherited rules when switching to custom", async () => {
    const inherited: QuotaRule[] = [{ mode: "month", limit: 100, unit: "cost", soft_limit: 80 }];
    renderDrawer(makeEntity(""), inherited);

    fireEvent.change(screen.getByLabelText("Policy"), { target: { value: "custom" } });

    expect((screen.getByLabelText(/^Limit/) as HTMLInputElement).value).toBe("100");
    expect(screen.getByTestId("quota-rule-unit").textContent).toBe("Amount");
    expect((screen.getByLabelText(/Soft limit/) as HTMLInputElement).value).toBe("80");
  });

  it("blocks saving when the soft limit is not below the hard limit", async () => {
    renderDrawer(makeEntity('[{"mode":"day","limit":100,"soft_limit":50}]'));

    fireEvent.change(screen.getByLabelText(/Soft limit/), { target: { value: "100" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    expect((await screen.findByRole("alert")).textContent).toContain("Soft limit must be less than the limit");
    expect(saveQuota).not.toHaveBeenCalled();
  });

  it("disables custom rules while the inherited quota source is unavailable", () => {
    renderDrawer(makeEntity(""), [], "unknown");

    expect(screen.getByText("The inherited quota source is unavailable; custom rules are disabled.")).toBeTruthy();
    expect(screen.getByRole("option", { name: "Custom rules" }).hasAttribute("disabled")).toBe(true);
  });

  it("starts a new custom rule from unlimited when no inherited rule exists", () => {
    renderDrawer(makeEntity(""), [], "none");

    fireEvent.change(screen.getByLabelText("Policy"), { target: { value: "custom" } });

    expect((screen.getByLabelText(/^Limit/) as HTMLInputElement).value).toBe("-1");
  });

  it("keeps edited custom rules when toggling through unlimited", () => {
    renderDrawer(makeEntity('[{"mode":"day","limit":100}]'));

    fireEvent.change(screen.getByLabelText(/^Limit/), { target: { value: "200" } });
    fireEvent.change(screen.getByLabelText("Policy"), { target: { value: "unlimited" } });
    fireEvent.change(screen.getByLabelText("Policy"), { target: { value: "custom" } });

    expect((screen.getByLabelText(/^Limit/) as HTMLInputElement).value).toBe("200");
  });

  it("saves edited rate limits", async () => {
    renderDrawer(makeEntity(""));

    fireEvent.change(screen.getByLabelText("RPM"), { target: { value: "60" } });
    fireEvent.change(screen.getByLabelText("TPM"), { target: { value: "6000" } });
    fireEvent.change(screen.getByLabelText("Concurrency"), { target: { value: "8" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(saveQuota).toHaveBeenCalledTimes(1));
    expect(saveQuota.mock.calls[0]?.[0]).toEqual({
      token_quota_rules: "",
      rpm_limit: 60,
      tpm_limit: 6000,
      max_parallel_requests: 8,
    });
  });

  it("shows the save error instead of closing the drawer", async () => {
    saveQuota.mockRejectedValueOnce(new Error("save failed"));
    renderDrawer(makeEntity(""));

    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect((await screen.findByRole("alert")).textContent).toContain("save failed");
  });
});
