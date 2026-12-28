import { expect, test } from "@playwright/test";

import { ADMIN_TOKEN, loginAsUser } from "./helpers";

test("lets a user generate and regenerate an access token from the profile page", async ({ page, request }) => {
  const suffix = Date.now();
  const email = `profile-${suffix}@example.com`;
  const password = "[REDACTED]";
  const created = await request.post("/admin/users", {
    headers: { Authorization: "Bearer " + ADMIN_TOKEN },
    data: { username: `profile-${suffix}`, email, password },
  });
  expect(created.ok()).toBeTruthy();

  await loginAsUser(page, email, password);
  await page.getByRole("link", { name: "My profile" }).click();
  await expect(page.getByRole("heading", { name: "My profile" })).toBeVisible();
  await expect(page.getByText("Not generated", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Generate token", exact: true }).click();
  const tokenValue = page.getByTestId("token-value");
  await expect(tokenValue).toBeVisible();
  const firstToken = ((await tokenValue.textContent()) ?? "").trim();
  expect(firstToken).toMatch(/^gk-/);

  // 新生成的 Token 可直接用于 Bearer 鉴权。
  const me = await request.get("/api/user/me", {
    headers: { Authorization: "Bearer " + firstToken },
  });
  expect(me.ok()).toBeTruthy();

  await page.getByRole("dialog", { name: "Access token" }).getByRole("button", { name: "Close" }).click();
  await expect(page.getByText("Generated", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Regenerate token", exact: true }).click();
  const confirm = page.getByRole("alertdialog");
  await expect(confirm).toBeVisible();
  await confirm.getByRole("button", { name: "Regenerate token", exact: true }).click();

  await expect(tokenValue).toBeVisible();
  const secondToken = ((await tokenValue.textContent()) ?? "").trim();
  expect(secondToken).toMatch(/^gk-/);
  expect(secondToken).not.toBe(firstToken);

  // 旧 Token 立即失效。
  const stale = await request.get("/api/user/me", {
    headers: { Authorization: "Bearer " + firstToken },
  });
  expect(stale.ok()).toBeFalsy();
});
