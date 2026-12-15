import { expect, test } from "@playwright/test";

import { ADMIN_TOKEN, login, seed } from "./helpers";

// run.sh 拉起 mock-mcp.mjs 并导出该地址；直跑 playwright 时回落到约定端口。
const MCP_URL = process.env.WEBUI_MCP_MOCK_URL ?? "http://127.0.0.1:19091/mcp";
const SERVER_NAME = "ui_mcp_server";
const HEADERS = { Authorization: "Bearer " + ADMIN_TOKEN };

test("新建 → 测试连接 → 配置密钥授权 → 列表可见", async ({ page, request }) => {
  const suffix = "mcpmock";
  await seed(request, suffix);
  await login(page);

  await page.getByRole("link", { name: "MCP servers" }).click();
  await expect(page.getByRole("heading", { name: "MCP servers" })).toBeVisible();
  await page.getByRole("button", { name: "New MCP server" }).click();

  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Name", { exact: true }).fill(SERVER_NAME);
  await dialog.getByLabel("URL", { exact: true }).fill(MCP_URL);
  // 未保存表单走 POST /admin/mcp/servers/test，应答来自真 MCP mock 的 initialize + tools/list。
  await dialog.getByRole("button", { name: "Test connection" }).click();
  await expect(dialog.getByText(/Connected in \d+ ms · 2 tools/)).toBeVisible();
  await expect(dialog.getByText(/Tool preview: echo, ping/)).toBeVisible();
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toHaveCount(0);

  const servers = await request.get("/admin/mcp/servers", { headers: HEADERS });
  expect(servers.ok()).toBeTruthy();
  const serverID = (await servers.json()).mcp_servers.find((s: { name: string }) => s.name === SERVER_NAME)?.id as number;
  expect(serverID).toBeGreaterThan(0);

  // 密钥抽屉里勾选该服务器，PUT /admin/keys/{id} 的 mcp_servers 全量替换授权。
  await page.getByRole("link", { name: "Keys" }).click();
  const keyRow = page.getByRole("row").filter({ hasText: "key-" + suffix });
  await keyRow.getByRole("button", { name: "Edit", exact: true }).click();
  const keyDialog = page.getByRole("dialog");
  await expect(keyDialog.getByText("MCP servers")).toBeVisible();
  await keyDialog.getByRole("checkbox", { name: SERVER_NAME, exact: true }).check();
  await keyDialog.getByRole("button", { name: "Save" }).click();
  await expect(keyDialog).toHaveCount(0);

  const keys = await request.get("/admin/keys", { headers: HEADERS });
  const keyID = (await keys.json()).keys.find((k: { name: string }) => k.name === "key-" + suffix)?.id as number;
  expect(keyID).toBeGreaterThan(0);
  const key = await request.get("/admin/keys/" + keyID, { headers: HEADERS });
  expect((await key.json()).mcp_servers).toEqual([
    expect.objectContaining({ server_id: serverID, name: SERVER_NAME, prefix: SERVER_NAME }),
  ]);

  await page.getByRole("link", { name: "MCP servers" }).click();
  await expect(page.getByRole("row").filter({ hasText: SERVER_NAME })).toBeVisible();
  await expect(page.getByTestId("mcp-tools-" + serverID)).toHaveText("2");
});
