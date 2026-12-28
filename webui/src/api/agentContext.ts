// Agent 上下文策略管理面契约，逐字对齐 internal/dto/agentcontext.go 与 internal/admin/agentcontext.go。
// 列表包裹键为 items；agent 为空串表示全局默认策略。

import { useQuery } from "@tanstack/react-query";

import type { ID } from "@/api/types";
import { api } from "@/lib/api";

/** system prompt 的四种处理方式，与 internal/agentcontext 的 Mode 常量一致。 */
export type AgentContextSystemMode = "keep" | "append" | "replace" | "clear";

/** keep/clear 要求 text 为空，append/replace 要求 text 非空。 */
export interface AgentContextSystemConfig {
  mode: AgentContextSystemMode;
  text?: string;
}

export interface AgentContextPromptConfig {
  system: AgentContextSystemConfig;
  user_message_suffix?: string;
}

/** 发往上游上下文中需要裁剪的工具名单。 */
export interface AgentContextToolsConfig {
  disabled?: string[];
}

/** 发往上游上下文中需要裁剪的 MCP 服务器名单，JSON 字段与后端 disabled_servers 一致。 */
export interface AgentContextMCPConfig {
  disabled_servers?: string[];
}

/** 发往上游上下文中需要裁剪的 skill 名单。 */
export interface AgentContextSkillsConfig {
  disabled?: string[];
}

export interface AgentContextConfig {
  prompt: AgentContextPromptConfig;
  tools?: AgentContextToolsConfig;
  mcp?: AgentContextMCPConfig;
  skills?: AgentContextSkillsConfig;
}

/** DTO AgentContextPolicyResponse。 */
export interface AgentContextPolicy {
  id: ID;
  agent: string;
  enabled: boolean;
  config: AgentContextConfig;
  created_at: string;
  updated_at: string;
}

/** POST/PUT /admin/agent-context/policies 的请求体。 */
export interface AgentContextPolicyInput {
  agent: string;
  enabled: boolean;
  config: AgentContextConfig;
}

/** 表单下拉顺序，供页面遍历。 */
export const AGENT_CONTEXT_SYSTEM_MODES: AgentContextSystemMode[] = ["keep", "append", "replace", "clear"];

export const agentContextKeys = {
  all: ["agent-context-policies"],
};

export function useAgentContextPolicies() {
  return useQuery({
    queryKey: agentContextKeys.all,
    queryFn: () => api<{ items: AgentContextPolicy[] }>("/admin/agent-context/policies"),
  });
}

/** 写操作集中在此，页面统一用 useApiMutation 包一层失效与错误提示。 */
export const agentContextApi = {
  create: (input: AgentContextPolicyInput) =>
    api<AgentContextPolicy>("/admin/agent-context/policies", {
      method: "POST",
      body: JSON.stringify(input),
    }),
  update: (id: ID, input: AgentContextPolicyInput) =>
    api<AgentContextPolicy>("/admin/agent-context/policies/" + id, {
      method: "PUT",
      body: JSON.stringify(input),
    }),
  remove: (id: ID) => api("/admin/agent-context/policies/" + id, { method: "DELETE" }),
};
