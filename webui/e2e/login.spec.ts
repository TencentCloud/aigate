import { expect, test } from "@playwright/test";

import { ADMIN_TOKEN, login, loginAsUser } from "./helpers";

test("rejects a bad token", async ({ page }) => {
  await page.goto("/ui/login");
  await page.getByRole("button", { name: "Sign in with admin token", exact: true }).click();
  await page.getByLabel("Access token").fill("wrong-token");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByText(/token/i).first()).toBeVisible();
  await expect(page).toHaveURL(/\/ui\/login/);
});

test("signs in and lands on the dashboard", async ({ page }) => {
  await login(page);
  await expect(page).toHaveURL(/\/ui\/?$/);
});

test("redirects to login when the token is gone", async ({ page }) => {
  await login(page);
  await page.evaluate(() => sessionStorage.clear());
  await page.goto("/ui/keys");
  await expect(page.getByRole("button", { name: "Sign in", exact: true })).toBeVisible();
});

test("signs in a regular user and keeps them out of admin pages", async ({ page, request }) => {
  const suffix = Date.now().toString(36);
  const email = `user-${suffix}@example.com`;
  const password = "e2e-password-9";
  const created = await request.post("/admin/users", {
    headers: { Authorization: "Bearer " + ADMIN_TOKEN },
    data: { username: `user-${suffix}`, email, password },
  });
  expect(created.ok()).toBeTruthy();

  await loginAsUser(page, email, password);
  await expect(page).toHaveURL(/\/ui\/my$/);
  await expect(page.getByRole("heading", { name: "My dashboard" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Users", exact: true })).toHaveCount(0);

  await page.goto("/ui/users");
  await expect(page).toHaveURL(/\/ui\/my$/);
  await expect(page.getByRole("heading", { name: "My dashboard" })).toBeVisible();
});
