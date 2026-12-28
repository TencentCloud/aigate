import { expect, test } from "@playwright/test";

import {
  ADMIN_TOKEN,
  createCredential,
  createDecisionModel,
  createServiceModel,
  login,
  openAutoNewService,
  openModelServices,
  providerModelID,
  seed,
} from "./helpers";

// 模型服务页的用户路径：建下游名（策略表单由 StrategyDescriptor 渲染）
// → 加候选上游边 → 预览路由结果。上游/凭据由 seed 造好。

const HEADERS = { Authorization: "Bearer " + ADMIN_TOKEN };

test("creates a model service from the strategy form, adds a target and previews it", async ({ page, request }) => {
  const suffix = String(Date.now());
  await seed(request, suffix);
  const upstreamID = await providerModelID(request, "mock-model-" + suffix);
  // 决策模型字段只列决策协议行：普通 chat 上游选不中，另建一行决策协议上游。
  const decisionModelID = await createDecisionModel(request, {
    modelKey: "mock-decider-" + suffix,
    credentialID: await createCredential(request, "cred-decider-" + suffix),
  });
  const serviceName = "svc-ui-" + suffix;

  await login(page);
  await openModelServices(page);
  const dialog = await openAutoNewService(page);

  // 策略下拉来自 GET /admin/service-models/strategies，字段由 Describe() 下发。
  // 自动 Tab 只列自动类策略，新建默认是 decision。
  const strategy = dialog.getByTestId("service-model-strategy");
  await expect(strategy.locator("option")).not.toHaveCount(0);
  await expect(strategy).toHaveValue("decision");

  await dialog.getByTestId("service-model-name").fill(serviceName);
  await dialog.getByTestId("service-model-display-name").fill("UI " + suffix);
  await dialog.getByTestId("service-model-context-window").fill("128000");
  await dialog.getByTestId("service-model-max-output-tokens").fill("8192");
  await dialog.getByTestId("service-model-supports-image").check();
  await dialog.getByTestId("service-model-effort-levels").getByRole("checkbox", { name: "high", exact: true }).check();
  // decision 策略的必需字段：决策模型下拉，只列决策协议的上游行。
  const decisionSelect = dialog.getByTestId("strategy-field-decision_model_id");
  await expect(decisionSelect).toBeVisible();
  await decisionSelect.selectOption(String(decisionModelID));
  await expect(dialog.getByTestId("strategy-field-max_candidates")).toHaveCount(0);
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toHaveCount(0);

  // 落库形状：name_key 由 name 归一化派生，策略配置被规范化（默认值补齐）。
  const created = await request.get("/admin/service-models", { headers: HEADERS });
  const list = (await created.json()).service_models as {
    id: number;
    name: string;
    name_key: string;
    routing_strategy: string;
    routing_strategy_args: string;
    context_window: number;
    supports_image: boolean;
    effort_levels: string[];
  }[];
  const svc = list.find((m) => m.name === serviceName);
  expect(svc).toBeTruthy();
  expect(svc!.name_key).toBe(serviceName.toLowerCase());
  expect(svc!.routing_strategy).toBe("decision");
  const routingArgs = JSON.parse(svc!.routing_strategy_args);
  expect(routingArgs).toMatchObject({
    decision_model_id: decisionModelID,
    tiers: [
      { name: "SIMPLE" },
      { name: "MEDIUM" },
      { name: "COMPLEX" },
    ],
    fallback_tier: "medium",
    default_model_id: 0,
  });
  expect(routingArgs).not.toHaveProperty("max_candidates");
  expect(svc!.context_window).toBe(128000);
  expect(svc!.supports_image).toBe(true);
  expect(svc!.effort_levels).toEqual(["high"]);

  // 候选上游边：在路由设置抽屉里加一条带优先级的边，保存后落库。
  // 保存后行留在自动 Tab（决策策略归自动路由）；简单 Tab 里看不到它。
  const row = page.getByRole("row").filter({ hasText: serviceName }).first();
  await expect(row).toBeVisible();
  await expect(page.getByTestId("service-model-tab-auto")).toHaveAttribute("aria-selected", "true");
  await page.getByTestId("service-model-tab-simple").click();
  await expect(page.getByRole("row").filter({ hasText: serviceName })).toHaveCount(0);
  await page.getByTestId("service-model-tab-auto").click();
  await expect(row).toBeVisible();

  await row.getByRole("button", { name: "Routing settings" }).click();
  const targets = page.getByRole("dialog", { name: /Routing settings/ });
  await expect(targets.getByTestId("tier-card-simple")).toBeVisible();
  await expect(targets.getByTestId("tier-card-medium")).toBeVisible();
  await expect(targets.getByTestId("tier-card-complex")).toBeVisible();
  await expect(targets.getByTestId("new-target-provider")).toHaveCount(0);

  // 通过新层级 UI 给上游模型指定层级：先落在默认层级，再移到 complex。
  const addTargetRequest = page.waitForRequest(
    (req) =>
      req.method() === "POST" &&
      req.url().endsWith("/admin/service-models/" + svc!.id + "/targets"),
  );
  await targets.getByTestId("tier-add-model-medium").selectOption(String(upstreamID));
  expect((await addTargetRequest).postDataJSON()).toMatchObject({
    provider_model_id: upstreamID,
    priority: 0,
    enabled: true,
    tier: "medium",
  });

  const targetRow = targets.getByTestId(/^tier-target-\d+$/).first();
  await expect(targetRow).toBeVisible();
  const targetID = ((await targetRow.getAttribute("data-testid")) ?? "").replace("tier-target-", "");
  const moveResponse = page.waitForResponse(
    (res) =>
      res.request().method() === "PUT" &&
      res.url().endsWith("/admin/service-models/" + svc!.id + "/targets/" + targetID) &&
      res.ok(),
  );
  await targets.getByTestId("tier-target-tier-" + targetID).selectOption("complex");
  expect((await moveResponse).request().postDataJSON()).toEqual({ tier: "complex" });
  await expect(
    targets.getByTestId("tier-card-complex").getByTestId("tier-target-" + targetID),
  ).toBeVisible();
  // 抽屉的 × 与底部按钮都叫 Close，用 Escape 关闭避免 strict mode 冲突。
  await page.keyboard.press("Escape");
  await expect(targets).toHaveCount(0);

  const targetsResp = await request.get("/admin/service-models/" + svc!.id + "/targets", { headers: HEADERS });
  const rows = (await targetsResp.json()).targets as {
    provider_model_id: number;
    priority: number;
    tier: string;
  }[];
  expect(rows).toHaveLength(1);
  expect(rows[0]).toMatchObject({ provider_model_id: upstreamID, priority: 0, tier: "complex" });

  // 预览：打开抽屉即显示按已保存配置画出的 SVG 路由定义图，不再填密钥/消息或点击运行。
  await row.getByRole("button", { name: "Preview" }).click();
  const preview = page.getByRole("dialog", { name: "Preview routing" });
  const diagram = preview.getByTestId("service-model-preview-diagram");
  await expect(diagram).toBeVisible();
  await expect(diagram).toContainText("Decision model routing");
  await expect(diagram).toContainText("#" + upstreamID);
  await expect(diagram).toContainText("COMPLEX");
});

test("deletes a model service and its edges", async ({ page, request }) => {
  const suffix = "del-" + String(Date.now());
  await seed(request, suffix);
  const upstreamID = await providerModelID(request, "mock-model-" + suffix);
  const serviceName = await createServiceModel(request, {
    name: "svc-del-" + suffix,
    providerModelID: upstreamID,
  });
  expect(serviceName).toBeGreaterThan(0);

  await login(page);
  await openModelServices(page);
  const row = page.getByRole("row").filter({ hasText: "svc-del-" + suffix }).first();
  await expect(row).toBeVisible();
  await row.getByRole("button", { name: "Delete" }).click();
  const confirm = page.getByRole("alertdialog");
  await expect(confirm).toBeVisible();
  await confirm.getByRole("button", { name: "Confirm" }).click();
  await expect(row).toHaveCount(0);

  const gone = await request.get("/admin/service-models/" + serviceName, { headers: HEADERS });
  expect(gone.status()).toBe(404);
});

// 自动路由 Tab 的新建表单只列自动类策略：llm 的 llm_model_id 选 chat 上游，
// keyword 用关键字规则行编辑器填规则；保存后落库形状由后端规范化补齐默认值。
test("creates llm and keyword model services from the auto routing tab", async ({ page, request }) => {
  const suffix = String(Date.now());
  await seed(request, suffix);
  const upstreamID = await providerModelID(request, "mock-model-" + suffix);
  const llmName = "svc-llm-" + suffix;
  const keywordName = "svc-keyword-" + suffix;

  await login(page);
  await openModelServices(page);

  // llm：策略下拉切到 llm，llm_model_id 按 model_mode=chat 只列 chat 上游行。
  const llmDialog = await openAutoNewService(page);
  await llmDialog.getByTestId("service-model-name").fill(llmName);
  await llmDialog.getByTestId("service-model-strategy").selectOption("llm");
  const llmModel = llmDialog.getByTestId("strategy-field-llm_model_id");
  await expect(llmModel).toBeVisible();
  await llmModel.selectOption(String(upstreamID));
  await llmDialog.getByRole("button", { name: "Save" }).click();
  await expect(llmDialog).toHaveCount(0);

  // keyword：点新增规则、填关键字、选目标上游。
  const keywordDialog = await openAutoNewService(page);
  await keywordDialog.getByTestId("service-model-name").fill(keywordName);
  await keywordDialog.getByTestId("service-model-strategy").selectOption("keyword");
  await keywordDialog.getByTestId("keyword-rule-add").click();
  await keywordDialog.getByTestId("keyword-rule-keywords-0").fill("refund");
  await keywordDialog.getByTestId("keyword-rule-provider-0").selectOption(String(upstreamID));
  await keywordDialog.getByRole("button", { name: "Save" }).click();
  await expect(keywordDialog).toHaveCount(0);

  // 落库形状：llm 只配置 llm_model_id 时由后端补齐默认字段。
  const created = await request.get("/admin/service-models", { headers: HEADERS });
  const list = (await created.json()).service_models as {
    id: number;
    name: string;
    routing_strategy: string;
    routing_strategy_args: string;
  }[];
  const llm = list.find((m) => m.name === llmName);
  expect(llm).toBeTruthy();
  expect(llm!.routing_strategy).toBe("llm");
  expect(JSON.parse(llm!.routing_strategy_args)).toEqual({
    llm_model_id: upstreamID,
    max_candidates: 8,
    max_chars: 8000,
    timeout_ms: 3000,
    cooldown_seconds: 30,
  });

  const keyword = list.find((m) => m.name === keywordName);
  expect(keyword).toBeTruthy();
  expect(keyword!.routing_strategy).toBe("keyword");
  expect(JSON.parse(keyword!.routing_strategy_args)).toEqual({
    rules: [{ keywords: ["refund"], provider_model_id: upstreamID }],
  });

  // 两个新服务都归自动路由：行出现在自动 Tab，简单 Tab 里看不到。
  await expect(page.getByRole("row").filter({ hasText: llmName }).first()).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: keywordName }).first()).toBeVisible();
  await page.getByTestId("service-model-tab-simple").click();
  await expect(page.getByRole("row").filter({ hasText: llmName })).toHaveCount(0);
  await expect(page.getByRole("row").filter({ hasText: keywordName })).toHaveCount(0);
  await page.getByTestId("service-model-tab-auto").click();
  await expect(page.getByRole("row").filter({ hasText: llmName }).first()).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: keywordName }).first()).toBeVisible();
});
