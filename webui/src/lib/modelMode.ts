import type { MessageKey } from "@/i18n/en";

/** modeLabelKey 把模型类型 mode 映射到 i18n 键；未知/缺失返回 null（不展示标签）。 */
export function modeLabelKey(mode: string | undefined): MessageKey | null {
  if (mode === "chat") return "provider.mode.chat";
  if (mode === "embedding") return "provider.mode.embedding";
  if (mode === "decisions") return "provider.mode.decisions";
  if (mode === "rerank") return "provider.mode.rerank";
  return null;
}
