// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { fireEvent, render, screen } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it } from "vitest";

import { setLang } from "@/i18n";

import { JsonViewer } from "./JsonViewer";

describe("JsonViewer", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
  });

  it("renders a JSON tree and collapses object nodes", () => {
    render(<JsonViewer text={JSON.stringify({ a: { b: [1, 2] }, c: "x" })} />);

    expect(screen.getByText('"a"')).toBeTruthy();
    expect(screen.getByText('"b"')).toBeTruthy();

    fireEvent.click(screen.getAllByRole("button", { name: "Collapse" })[0]);

    expect(screen.queryByText('"a"')).toBeNull();
    expect(screen.getByText("2 keys")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Expand" }));
    expect(screen.getByText('"a"')).toBeTruthy();
  });

  it("falls back to plain text for invalid JSON", () => {
    render(<JsonViewer text="not json" />);
    expect(screen.getByText("not json").tagName).toBe("PRE");
  });

  it("expands and collapses the whole tree and opens a fullscreen dialog", () => {
    render(<JsonViewer text={JSON.stringify({ a: { b: 1 }, c: 2 })} />);

    fireEvent.click(screen.getByRole("button", { name: "Collapse all" }));
    expect(screen.queryByText('"a"')).toBeNull();
    expect(screen.getByText("2 keys")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Expand all" }));
    expect(screen.getByText('"a"')).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "View JSON fullscreen" }));
    expect(screen.getByRole("dialog", { name: "View JSON fullscreen" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});
