// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { ImportPage } from "./index";

vi.mock("@/lib/api", () => ({
  api: vi.fn(),
}));

describe("ImportPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockReset();
  });

  it("disables the run action until a file is selected, then previews and imports", async () => {
    const { container } = render(<ImportPage />);
    const initialRun = screen.getByTestId("import-run") as HTMLButtonElement;
    expect(initialRun.disabled).toBe(true);
    expect(initialRun.className).not.toContain("bg-blue-600");
    fireEvent.click(initialRun);
    expect(api).not.toHaveBeenCalled();

    const input = container.querySelector('input[type="file"]') as HTMLInputElement;
    const payload = { users: [{}, {}], targets: [{}] };
    const file = new File([JSON.stringify(payload)], "sample.json", { type: "application/json" });
    // jsdom 的 File 尚未实现 Blob.text()，按浏览器行为补上。
    Object.defineProperty(file, "text", { value: () => Promise.resolve(JSON.stringify(payload)) });
    fireEvent.change(input, { target: { files: [file] } });

    expect(await screen.findByRole("heading", { name: "Preview" })).toBeTruthy();
    expect(screen.getByText("sample.json")).toBeTruthy();
    const readyRun = screen.getByTestId("import-run") as HTMLButtonElement;
    expect(readyRun.disabled).toBe(false);
    expect(readyRun.className).toContain("bg-blue-600");

    vi.mocked(api).mockResolvedValue({
      dry_run: false,
      summary: { created: 2, skipped: 0, errors: 0 },
      details: [],
    });
    fireEvent.click(readyRun);

    await waitFor(() => {
      expect(api).toHaveBeenCalledWith("/admin/import", {
        method: "POST",
        body: JSON.stringify({ ...payload, dry_run: false }),
      });
    });
    expect(await screen.findByText("Created 2, skipped 0, errors 0")).toBeTruthy();
  });
});
