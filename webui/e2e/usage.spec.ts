import { expect, test } from "@playwright/test";

import { ADMIN_TOKEN, login, seed } from "./helpers";

const HEADERS = { Authorization: "Bearer " + ADMIN_TOKEN };

test("records a proxied request in the usage page", async ({ page, request }) => {
  const suffix = String(Date.now());
  const { token, modelKey, modelName, serviceModelID, modelID, upstreamModelKey } = await seed(request, suffix);

  const chat = await request.post("/v1/chat/completions", {
    headers: { Authorization: "Bearer " + token },
    data: { model: modelKey, messages: [{ role: "user", content: "ping" }] },
  });
  expect(chat.ok()).toBeTruthy();

  // 用量同时记上下游两个维度：上游 ID 用于计价，下游 ID 是请求命中的对外名。
  await expect
    .poll(async () => {
      const res = await request.get(
        "/admin/usage/logs?start=2020-01-01&end=2999-01-01&page=1&page_size=50",
        { headers: HEADERS },
      );
      if (!res.ok()) return null;
      const rows = ((await res.json()) as {
        logs: { provider_model_id: number; service_model_id: number; model: string }[];
      }).logs;
      return rows.find((r) => r.model === upstreamModelKey) ?? null;
    })
    .toMatchObject({ provider_model_id: modelID, service_model_id: serviceModelID });

  // 日聚合由 outbox worker 异步投影，页面加载后不会自动刷新；先等 Models 聚合行可见，
  // 否则会在投影完成前加载页面并拿到空表（账本已同步落库，但看板读的是聚合表）。
  await expect
    .poll(async () => {
      const res = await request.get(
        `/admin/usage/dashboard?group_by=model&service_model_id=${serviceModelID}&start=2020-01-01&end=2999-01-01`,
        { headers: HEADERS },
      );
      if (!res.ok()) return 0;
      const rows = (await res.json()) as { rows: { request_count: number }[] };
      return rows.rows.reduce((sum, row) => sum + row.request_count, 0);
    })
    .toBeGreaterThanOrEqual(1);

  await login(page);
  await page.getByRole("link", { name: "Usage", exact: true }).click();
  await page.getByRole("tab", { name: "Models" }).click();
  await expect(page.getByRole("tab", { name: "Models" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("table")).toBeVisible();
  // 聚合行按下游对外名展示（用户视角），回退到上游展示名。
  await expect(page.getByText(modelName).first()).toBeVisible();
  await expect(page.getByRole("columnheader", { name: "Cost (settlement)" })).toBeVisible();

  // 轮次表一行一轮：来源、调用次数等列齐全，结算金额用于轮次合计。
  await page.getByRole("tab", { name: "Turns" }).click();
  await expect(page.getByRole("columnheader", { name: "Source" })).toBeVisible();
  await expect(page.getByRole("columnheader", { name: "Calls" })).toBeVisible();
  await expect(page.getByRole("columnheader", { name: "Cost (settlement)" })).toBeVisible();

  // 轮次列多时可横向滚动，但行高不能随单元格内容变化：当前都把行固定为单行高度。
  const turnRows = page.locator("table tbody tr:not(:has(td[colspan]))");
  await expect(turnRows.first()).toBeVisible();
  const heights = () =>
    turnRows.evaluateAll((rows) => rows.map((row) => Math.round(row.getBoundingClientRect().height)));
  const before = await heights();
  expect(new Set(before).size).toBe(1);
  await turnRows.first().evaluate((row) => {
    row.querySelectorAll("td").forEach((td) => {
      const walker = document.createTreeWalker(td, NodeFilter.SHOW_TEXT);
      let last = walker.nextNode();
      for (let current = last; current; current = walker.nextNode()) last = current;
      if (last) (last as Text).appendData(" very-long-cell-value".repeat(60));
    });
  });
  expect(await heights()).toEqual(before);

  // 展开轮次看调用明细：模型币种金额与结算币种金额两列都在。
  await turnRows.first().getByRole("button", { name: "Expand" }).click();
  await expect(page.getByRole("columnheader", { name: "Cost (model currency)" })).toBeVisible();
});

test("shows spend and request metrics on the usage overview", async ({ page }) => {
  await login(page);
  await page.goto("/ui/usage");
  await expect(page.getByTestId("usage-total-cost")).toContainText("¥");
  await expect(page.getByText("Requests").first()).toBeVisible();
});

test("maps legacy group_by links to the Models tab", async ({ page }) => {
  await login(page);
  await page.goto("/ui/usage?group_by=model");
  await expect(page).toHaveURL(/tab=models/);
  expect(page.url()).not.toContain("group_by");
  await expect(page.getByRole("tab", { name: "Models" })).toHaveAttribute("aria-selected", "true");
});

test("exposes users, groups, endpoints, and turn guidance", async ({ page }) => {
  await login(page);
  await page.goto("/ui/usage");
  for (const name of ["Users", "Groups", "Endpoints"]) {
    await page.getByRole("tab", { name }).click();
    await expect(page.getByRole("tab", { name })).toHaveAttribute("aria-selected", "true");
  }
  await page.getByRole("tab", { name: "Turns" }).click();
  await expect(page.getByText(/Each row is one turn/)).toBeVisible();
});
