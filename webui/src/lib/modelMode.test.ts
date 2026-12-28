import { describe, expect, it } from "vitest";

import { modeLabelKey } from "./modelMode";

describe("modeLabelKey", () => {
  it("maps the known modes and ignores unknown/missing values", () => {
    expect(modeLabelKey("chat")).toBe("provider.mode.chat");
    expect(modeLabelKey("embedding")).toBe("provider.mode.embedding");
    expect(modeLabelKey("decisions")).toBe("provider.mode.decisions");
    expect(modeLabelKey("rerank")).toBe("provider.mode.rerank");
    expect(modeLabelKey("image")).toBeNull();
    expect(modeLabelKey(undefined)).toBeNull();
    expect(modeLabelKey("")).toBeNull();
  });
});
