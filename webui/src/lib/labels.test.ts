import { describe, expect, it } from "vitest";

import { uniqueLabels } from "./labels";

describe("uniqueLabels", () => {
  it("keeps unique names untouched", () => {
    const rows = [
      { name: "a", hint: "one" },
      { name: "b", hint: "two" },
    ];
    expect(uniqueLabels(rows, (row) => row.name, (row) => row.hint)).toEqual(["a", "b"]);
  });

  it("appends secondary text only when names collide", () => {
    const rows = [
      { service: "svc", provider: "one", id: 1 },
      { service: "svc", provider: "two", id: 2 },
      { service: "solo", provider: "three", id: 3 },
    ];
    expect(uniqueLabels(rows, (row) => row.service, (row) => row.provider, (row) => String(row.id))).toEqual([
      "svc · one",
      "svc · two",
      "solo",
    ]);
  });

  it("falls back to identifiers when secondary text also collides", () => {
    const rows = [
      { service: "svc", provider: "same", id: 1 },
      { service: "svc", provider: "same", id: 2 },
    ];
    expect(uniqueLabels(rows, (row) => row.service, (row) => row.provider, (row) => String(row.id))).toEqual([
      "svc (#1)",
      "svc (#2)",
    ]);
  });
});
