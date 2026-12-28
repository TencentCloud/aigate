// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { render } from "@testing-library/react";
import { afterAll, describe, expect, it } from "vitest";

import { EntityIcon } from "./EntityIcon";

describe("EntityIcon", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  it("renders a decorative brand icon tile", () => {
    const { container } = render(<EntityIcon icon={{ key: "codebuddy", src: "/codebuddy.svg" }} />);
    const img = container.querySelector("img") as HTMLImageElement;
    expect(img.getAttribute("src")).toBe("/codebuddy.svg");
    expect(img.getAttribute("data-brand-icon")).toBe("codebuddy");
    expect(img.getAttribute("aria-hidden")).toBe("true");
    expect(container.querySelector("[data-brand-icon]")).toBe(img);
  });
});
