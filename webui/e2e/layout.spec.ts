import { expect, test } from "@playwright/test";

import { login } from "./helpers";

test("serves a brand favicon for the browser tab", async ({ page, request }) => {
  await page.goto("/ui/");
  const icon = page.locator('link[rel="icon"]');
  await expect(icon).toHaveAttribute("href", "/ui/favicon.svg");

  const res = await request.get("/ui/favicon.svg");
  expect(res.ok()).toBeTruthy();
  expect(res.headers()["content-type"]).toContain("image/svg+xml");
});

test("collapses the sidebar and remembers it", async ({ page }) => {
  await login(page);
  await expect(page.locator("aside")).toBeVisible();
  const asideWidth = () =>
    page.locator("aside").evaluate((el) => getComputedStyle(el).width);
  await expect.poll(asideWidth).toBe("240px");

  await page.getByRole("button", { name: "Collapse sidebar" }).click();
  // 折叠后保留 56px 图标栏，而非整条隐藏。
  await expect(page.locator("aside")).toBeVisible();
  await expect.poll(asideWidth).toBe("56px");
  await expect(page.getByRole("link", { name: "Overview" })).toBeVisible();
  await expect(page.getByTestId("build-info")).toHaveCount(0);

  await page.reload();
  await expect(page.getByRole("button", { name: "Expand sidebar" })).toBeVisible();
  await expect(page.locator("aside")).toBeVisible();
  await expect.poll(asideWidth).toBe("56px");
  await expect(page.getByRole("link", { name: "Overview" })).toBeVisible();

  await page.getByRole("button", { name: "Expand sidebar" }).click();
  await expect(page.locator("aside")).toBeVisible();
  await expect.poll(asideWidth).toBe("240px");
  await expect(page.getByRole("link", { name: "Overview" })).toBeVisible();
  await expect(page.getByTestId("build-info")).toBeVisible();
});

test("highlights an inactive sidebar nav link on hover in light mode", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.emulateMedia({ colorScheme: "light" });
  await login(page);
  await expect(page.locator("html")).not.toHaveClass(/dark/);

  const usage = page.getByRole("link", { name: "Usage", exact: true });
  await expect(usage).toBeVisible();
  await expect(usage).not.toHaveAttribute("aria-current", "page");
  const backgroundColor = () =>
    usage.evaluate((el) => getComputedStyle(el).backgroundColor);
  expect(await backgroundColor()).not.toBe("rgb(241, 245, 249)");

  await usage.hover();
  await expect.poll(backgroundColor).toBe("rgb(241, 245, 249)");
});

test("keeps icon rail links clickable while the sidebar is collapsed", async ({ page }) => {
  await login(page);
  await page.getByRole("button", { name: "Collapse sidebar" }).click();
  await expect.poll(() => page.locator("aside").evaluate((el) => getComputedStyle(el).width)).toBe("56px");

  const usage = page.getByRole("link", { name: "Usage", exact: true });
  await expect(usage).toBeVisible();
  await usage.click();
  await expect(page.getByRole("heading", { name: "Usage", exact: true })).toBeVisible();
});

test("opens the navigation drawer on a narrow viewport", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 780 });
  await login(page);
  await expect(page.locator("aside")).toBeHidden();

  await page.getByRole("button", { name: "Menu" }).click();
  await expect(page.getByRole("link", { name: "Providers", exact: true })).toBeVisible();

  await page.getByRole("link", { name: "Providers", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Providers" })).toBeVisible();
  await expect(page.locator("aside")).toBeHidden();
});

test("opens a drawer as a dialog and closes it with Escape", async ({ page }) => {
  await login(page);
  await page.getByRole("link", { name: "Providers", exact: true }).click();
  // 供应商页空态与页头各有一个 New provider，strict mode 下要点第一个。
  await page.getByRole("button", { name: "New provider" }).first().click();

  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  await expect(dialog).toHaveAttribute("aria-modal", "true");

  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
});
