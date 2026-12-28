import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "./api";
import { ApiError, UnauthorizedError } from "./errors";
import { clearCSRFToken, getCSRFToken, getToken, setCSRFToken, setToken } from "./session";

function mockFetch(res: Partial<Response>) {
  const fn = vi.fn().mockResolvedValue({
    ok: res.status ? res.status < 400 : true,
    status: 200,
    json: async () => ({}),
    ...res,
  });
  vi.stubGlobal("fetch", fn);
  return fn;
}

describe("api", () => {
  beforeEach(() => {
    sessionStorage.clear();
    clearCSRFToken();
    vi.unstubAllGlobals();
  });

  it("returns parsed json on success", async () => {
    mockFetch({ status: 200, json: async () => ({ version: "1" }) });
    await expect(api<{ version: string }>("/admin/settings")).resolves.toEqual({ version: "1" });
  });

  it("injects bearer token", async () => {
    setToken("sk-test");
    const fn = mockFetch({ status: 200 });
    await api("/admin/settings");
    expect((fn.mock.calls[0][1] as RequestInit).headers).toMatchObject({
      Authorization: "Bearer sk-test",
    });
  });

  it("clears token and throws UnauthorizedError on 401", async () => {
    setToken("stale");
    mockFetch({ status: 401, ok: false });
    await expect(api("/admin/settings")).rejects.toBeInstanceOf(UnauthorizedError);
    expect(getToken()).toBeNull();
  });

  it("injects X-CSRF-Token for unsafe methods and omits it for GET", async () => {
    setCSRFToken("csrf-1");
    const fn = mockFetch({ status: 200 });
    await api("/api/user/keys/1", { method: "PUT", body: "{}" });
    expect((fn.mock.calls[0][1] as RequestInit).headers).toMatchObject({
      "X-CSRF-Token": "csrf-1",
    });
    await api("/api/user/quota");
    expect((fn.mock.calls[1][1] as RequestInit).headers).not.toHaveProperty("X-CSRF-Token");
  });

  it("clears CSRF token on 401", async () => {
    setCSRFToken("csrf-1");
    mockFetch({ status: 401, ok: false });
    await expect(api("/api/user/me")).rejects.toBeInstanceOf(UnauthorizedError);
    expect(getCSRFToken()).toBeNull();
  });

  it("uses the backend error message", async () => {
    mockFetch({ status: 400, ok: false, json: async () => ({ error: { message: "bad model" } }) });
    await expect(api("/admin/provider-models")).rejects.toMatchObject({ message: "bad model", status: 400 });
    await expect(api("/admin/provider-models")).rejects.toBeInstanceOf(ApiError);
  });
});

describe("loadGatewayFeatures", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetModules();
  });

  async function loadFeatures(response: Partial<Response>) {
    vi.resetModules();
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response));
    const { loadGatewayFeatures } = await import("./api");
    return loadGatewayFeatures();
  }

  it("reads features.request_logs from /version", async () => {
    await expect(
      loadFeatures({ ok: true, json: async () => ({ features: { request_logs: true } }) }),
    ).resolves.toEqual({ requestLogs: true });
    await expect(
      loadFeatures({ ok: true, json: async () => ({ features: { request_logs: false } }) }),
    ).resolves.toEqual({ requestLogs: false });
  });

  it("treats missing or failed responses as disabled", async () => {
    await expect(loadFeatures({ ok: true, json: async () => ({}) })).resolves.toEqual({
      requestLogs: false,
    });
    await expect(loadFeatures({ ok: false, json: async () => ({}) })).resolves.toEqual({
      requestLogs: false,
    });
    vi.resetModules();
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
    const { loadGatewayFeatures } = await import("./api");
    await expect(loadGatewayFeatures()).resolves.toEqual({ requestLogs: false });
  });

  it("reads /version on every call so a failed check can be retried", async () => {
    vi.resetModules();
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce({ ok: false, status: 500, json: async () => ({}) })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ features: { request_logs: true } }),
      });
    vi.stubGlobal("fetch", fetchMock);
    const { loadGatewayFeatures } = await import("./api");
    await expect(loadGatewayFeatures()).resolves.toEqual({ requestLogs: false });
    await expect(loadGatewayFeatures()).resolves.toEqual({ requestLogs: true });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });
});
