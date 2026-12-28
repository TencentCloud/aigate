import { describe, expect, it } from "vitest";

import { en } from "./en";
import { translate } from "./index";
import { zhCN } from "./zh-CN";

describe("i18n", () => {
  it("keeps english and chinese key sets identical", () => {
    expect(Object.keys(zhCN).sort()).toEqual(Object.keys(en).sort());
  });

  it("exposes rate-limit labels in both languages", () => {
    for (const key of ["key.rpm", "key.tpm", "key.modelRateLimits", "key.addModelLimit",
                       "key.selectModel", "model.rpm", "model.tpm", "model.rpmHint"]) {
      expect(en[key as keyof typeof en]).toBeTruthy();
      expect(zhCN[key as keyof typeof zhCN]).toBeTruthy();
    }
  });

  it("exposes usage dashboard labels in both languages", () => {
    for (const key of [
      "usage.tab.overview",
      "usage.tab.models",
      "usage.tab.keys",
      "usage.tab.users",
      "usage.tab.groups",
      "usage.tab.endpoints",
      "usage.tab.logs",
      "usage.metric.successRate",
      "usage.metric.avgLatency",
      "usage.metric.cacheReadRatio",
      "usage.metric.share",
      "usage.activeModels",
      "usage.activeKeys",
      "usage.coverage",
      "usage.readOnlyRange",
      "usage.expand",
    ]) {
      expect(en[key as keyof typeof en]).toBeTruthy();
      expect(zhCN[key as keyof typeof zhCN]).toBeTruthy();
    }
  });

  it("translates by language", () => {
    expect(translate("en", "nav.dashboard")).toBe("Overview");
    expect(translate("zh-CN", "nav.dashboard")).toBe("总览");
  });

  it("exposes project admin labels in both languages", () => {
    for (const key of [
      "nav.myProjects",
      "user.role.project_admin",
      "project.adminsButton",
      "project.adminsTitle",
      "project.adminsHint",
      "project.adminsEmpty",
      "myProjects.emptyTitle",
      "myProject.notFound",
      "myProject.notFoundHint",
      "myProject.back",
      "myProject.readonlyHint",
      "myProject.infoTitle",
    ]) {
      expect(en[key as keyof typeof en]).toBeTruthy();
      expect(zhCN[key as keyof typeof zhCN]).toBeTruthy();
    }
  });

  it("interpolates named placeholders", () => {
    expect(translate("en", "app.name", { name: "x" })).toBe("AIGate Console");
  });

  it("exposes the personal dashboard navigation labels in both languages", () => {
    for (const key of ["nav.myDashboard", "nav.myGroup"]) {
      expect(translate("en", key as keyof typeof en)).toBeTruthy();
      expect(translate("zh-CN", key as keyof typeof zhCN)).toBeTruthy();
    }
    expect(translate("en", "nav.myDashboard")).toBe("Overview");
    expect(translate("zh-CN", "nav.myDashboard")).toBe("概览");
  });
});
