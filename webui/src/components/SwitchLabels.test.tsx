// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterAll, afterEach, describe, expect, it } from "vitest";

import { setLang } from "@/i18n";
import { setTheme } from "@/theme";

import { LangSwitch } from "./LangSwitch";
import { ThemeSwitch } from "./ThemeSwitch";

describe("header switches", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  afterEach(() => {
    cleanup();
    setLang("system");
    setTheme("system");
    localStorage.clear();
  });

  it("shows distinct visible labels and decorative icons", () => {
    const { container } = render(
      <>
        <LangSwitch />
        <ThemeSwitch />
      </>,
    );

    expect(container.querySelectorAll("svg")).toHaveLength(2);
    container.querySelectorAll("svg").forEach((svg) => {
      expect(svg.getAttribute("aria-hidden")).toBe("true");
    });

    const langLabel = screen.getByRole("combobox", { name: "Language" }).closest("label");
    const themeLabel = screen.getByRole("combobox", { name: "Theme" }).closest("label");
    // 标签在窄屏隐藏但图标仍可见，宽屏显示语言与主题文字。
    expect(langLabel?.textContent).toContain("Language");
    expect(themeLabel?.textContent).toContain("Theme");
    expect(screen.getByText("Language").classList.contains("sm:inline")).toBe(true);
    expect(screen.getByText("Theme").classList.contains("sm:inline")).toBe(true);
  });

  it("keeps localized accessible names and select behavior", () => {
    render(
      <>
        <LangSwitch />
        <ThemeSwitch />
      </>,
    );

    const lang = screen.getByRole("combobox", { name: "Language" });
    const theme = screen.getByRole("combobox", { name: "Theme" });
    expect(lang).toHaveValue("system");
    expect(theme).toHaveValue("system");
    expect(lang).toBeEnabled();
    expect(theme).toBeEnabled();

    lang.focus();
    expect(lang).toHaveFocus();
    fireEvent.change(lang, { target: { value: "zh-CN" } });
    expect(lang).toHaveValue("zh-CN");
    expect(localStorage.getItem("aigate.ui.lang")).toBe("zh-CN");
    expect(screen.getByRole("combobox", { name: "语言" })).toBe(lang);
    expect(screen.getByRole("combobox", { name: "主题" })).toBe(theme);

    fireEvent.change(theme, { target: { value: "dark" } });
    expect(theme).toHaveValue("dark");
    expect(localStorage.getItem("aigate.ui.theme")).toBe("dark");
    expect(document.documentElement).toHaveClass("dark");
  });
});
