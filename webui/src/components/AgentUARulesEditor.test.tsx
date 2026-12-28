// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import "@testing-library/jest-dom/vitest";

import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { AgentUARule } from "@/api/types";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";

import { AgentUARulesEditor } from "./AgentUARulesEditor";

function Controlled({ initial, onChange }: { initial: AgentUARule[]; onChange: (next: AgentUARule[]) => void }) {
  const [value, setValue] = useState(initial);
  return (
    <AgentUARulesEditor
      value={value}
      onChange={(next) => {
        onChange(next);
        setValue(next);
      }}
    />
  );
}

const initialRules: AgentUARule[] = [{ pattern: "^a" }, { pattern: "^b", name: "bee" }];

describe("AgentUARulesEditor", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
  });

  it("renders every rule and appends an empty rule", () => {
    const onChange = vi.fn();
    render(<Controlled initial={initialRules} onChange={onChange} />);

    expect(screen.getAllByTestId("agent-ua-rule-row")).toHaveLength(2);
    expect(screen.getAllByTestId("agent-ua-index").map((el) => el.textContent)).toEqual(["1", "2"]);
    fireEvent.click(screen.getByTestId("agent-ua-add"));

    expect(screen.getAllByTestId("agent-ua-rule-row")).toHaveLength(3);
    expect(screen.getAllByTestId("agent-ua-index").map((el) => el.textContent)).toEqual(["1", "2", "3"]);
    const patterns = screen.getAllByTestId("agent-ua-pattern") as HTMLInputElement[];
    expect(patterns[2].value).toBe("");
    expect(patterns[0]).toHaveClass("font-mono");
    expect(onChange).toHaveBeenLastCalledWith([...initialRules, { pattern: "" }]);
  });

  it("edits the pattern of a rule without touching the others", () => {
    const onChange = vi.fn();
    render(<Controlled initial={initialRules} onChange={onChange} />);

    fireEvent.change(screen.getAllByTestId("agent-ua-pattern")[1], { target: { value: "^c" } });

    expect(onChange).toHaveBeenLastCalledWith([{ pattern: "^a" }, { pattern: "^c", name: "bee" }]);
  });

  it("moves rules with the up and down buttons and disables invalid moves", () => {
    const onChange = vi.fn();
    render(<Controlled initial={initialRules} onChange={onChange} />);

    expect(screen.getAllByTestId("agent-ua-up")[0]).toBeDisabled();
    expect(screen.getAllByTestId("agent-ua-down")[1]).toBeDisabled();

    fireEvent.click(screen.getAllByTestId("agent-ua-up")[1]);

    expect(onChange).toHaveBeenLastCalledWith([{ pattern: "^b", name: "bee" }, { pattern: "^a" }]);
    expect(screen.getAllByTestId("agent-ua-index").map((el) => el.textContent)).toEqual(["1", "2"]);
    const patterns = screen.getAllByTestId("agent-ua-pattern") as HTMLInputElement[];
    expect(patterns.map((input) => input.value)).toEqual(["^b", "^a"]);
  });

  it("removes the clicked rule", () => {
    const onChange = vi.fn();
    render(<Controlled initial={initialRules} onChange={onChange} />);

    fireEvent.click(screen.getAllByTestId("agent-ua-remove")[0]);

    expect(onChange).toHaveBeenLastCalledWith([{ pattern: "^b", name: "bee" }]);
  });

  it("shows an empty hint and still allows adding a rule", () => {
    const onChange = vi.fn();
    render(<Controlled initial={[]} onChange={onChange} />);

    expect(screen.getByText(en["settings.agentUARulesEmpty"])).toBeTruthy();
    fireEvent.click(screen.getByTestId("agent-ua-add"));

    expect(screen.getAllByTestId("agent-ua-rule-row")).toHaveLength(1);
    expect(onChange).toHaveBeenLastCalledWith([{ pattern: "" }]);
  });
});
