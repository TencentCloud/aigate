import iconCodebuddy from "@/assets/brands/codebuddy.svg";
import iconWorkbuddy from "@/assets/brands/workbuddy.svg";
import iconClaudeCode from "@/assets/brands/claude-code.svg";
import iconCodex from "@/assets/brands/codex.svg";
import iconDeepseekHarness from "@/assets/brands/deepseek-harness.svg";
import iconGeminiCli from "@/assets/brands/gemini-cli.svg";
import iconKimiCode from "@/assets/brands/kimi-code.svg";
import iconCursor from "@/assets/brands/cursor.svg";
import iconOpencode from "@/assets/brands/opencode.svg";
import iconGithubCopilot from "@/assets/brands/github-copilot.svg";
import iconPi from "@/assets/brands/pi.svg";
import iconOmp from "@/assets/brands/omp.svg";
import iconOpenai from "@/assets/brands/openai.svg";
import iconChatgpt from "@/assets/brands/chatgpt.svg";
import iconAnthropic from "@/assets/brands/anthropic.svg";
import iconClaude from "@/assets/brands/claude.svg";
import iconGoogle from "@/assets/brands/google.svg";
import iconGemini from "@/assets/brands/gemini.svg";
import iconGemma from "@/assets/brands/gemma.svg";
import iconMetaAi from "@/assets/brands/meta-ai.svg";
import iconXai from "@/assets/brands/xai.svg";
import iconGrok from "@/assets/brands/grok.svg";
import iconMistral from "@/assets/brands/mistral.svg";
import iconCohere from "@/assets/brands/cohere.svg";
import iconMicrosoftCopilot from "@/assets/brands/microsoft-copilot.svg";
import iconPerplexity from "@/assets/brands/perplexity.svg";
import iconNvidia from "@/assets/brands/nvidia.svg";
import iconNova from "@/assets/brands/nova.svg";
import iconAws from "@/assets/brands/aws.svg";
import iconDeepseek from "@/assets/brands/deepseek.svg";
import iconQwen from "@/assets/brands/qwen.svg";
import iconAlibaba from "@/assets/brands/alibaba.svg";
import iconDoubao from "@/assets/brands/doubao.svg";
import iconBytedance from "@/assets/brands/bytedance.svg";
import iconSeed from "@/assets/brands/seed.svg";
import iconSeedance from "@/assets/brands/seedance.svg";
import iconKimi from "@/assets/brands/kimi.svg";
import iconMoonshot from "@/assets/brands/moonshot.svg";
import iconZai from "@/assets/brands/zai.svg";
import iconChatglm from "@/assets/brands/chatglm.svg";
import iconTencent from "@/assets/brands/tencent.svg";
import iconHunyuan from "@/assets/brands/hunyuan.svg";
import iconBaidu from "@/assets/brands/baidu.svg";
import iconWenxin from "@/assets/brands/wenxin.svg";
import iconMinimax from "@/assets/brands/minimax.svg";
import iconYi from "@/assets/brands/yi.svg";
import iconSensenova from "@/assets/brands/sensenova.svg";
import iconKling from "@/assets/brands/kling.svg";
import iconLongcat from "@/assets/brands/longcat.svg";
import iconXiaomi from "@/assets/brands/xiaomi.svg";
import iconXiaomiMimo from "@/assets/brands/xiaomi-mimo.svg";
import iconGroq from "@/assets/brands/groq.svg";
import iconTogetherai from "@/assets/brands/togetherai.svg";
import iconFireworks from "@/assets/brands/fireworks.svg";
import iconOpenrouter from "@/assets/brands/openrouter.svg";
import iconGenericAgent from "@/assets/brands/generic-agent.svg";
import iconGenericModel from "@/assets/brands/generic-model.svg";

export interface BrandIcon {
  key: string;
  src: string;
}

export interface ModelIconIdentity {
  provider?: string | null;
  modelId?: string | null;
  modelName?: string | null;
}

const icons: Record<string, BrandIcon> = {
  "codebuddy": { key: "codebuddy", src: iconCodebuddy },
  "workbuddy": { key: "workbuddy", src: iconWorkbuddy },
  "claude-code": { key: "claude-code", src: iconClaudeCode },
  "codex": { key: "codex", src: iconCodex },
  "deepseek-harness": { key: "deepseek-harness", src: iconDeepseekHarness },
  "gemini-cli": { key: "gemini-cli", src: iconGeminiCli },
  "kimi-code": { key: "kimi-code", src: iconKimiCode },
  "cursor": { key: "cursor", src: iconCursor },
  "opencode": { key: "opencode", src: iconOpencode },
  "github-copilot": { key: "github-copilot", src: iconGithubCopilot },
  "pi": { key: "pi", src: iconPi },
  "omp": { key: "omp", src: iconOmp },
  "openai": { key: "openai", src: iconOpenai },
  "chatgpt": { key: "chatgpt", src: iconChatgpt },
  "anthropic": { key: "anthropic", src: iconAnthropic },
  "claude": { key: "claude", src: iconClaude },
  "google": { key: "google", src: iconGoogle },
  "gemini": { key: "gemini", src: iconGemini },
  "gemma": { key: "gemma", src: iconGemma },
  "meta-ai": { key: "meta-ai", src: iconMetaAi },
  "xai": { key: "xai", src: iconXai },
  "grok": { key: "grok", src: iconGrok },
  "mistral": { key: "mistral", src: iconMistral },
  "cohere": { key: "cohere", src: iconCohere },
  "microsoft-copilot": { key: "microsoft-copilot", src: iconMicrosoftCopilot },
  "perplexity": { key: "perplexity", src: iconPerplexity },
  "nvidia": { key: "nvidia", src: iconNvidia },
  "nova": { key: "nova", src: iconNova },
  "aws": { key: "aws", src: iconAws },
  "deepseek": { key: "deepseek", src: iconDeepseek },
  "qwen": { key: "qwen", src: iconQwen },
  "alibaba": { key: "alibaba", src: iconAlibaba },
  "doubao": { key: "doubao", src: iconDoubao },
  "bytedance": { key: "bytedance", src: iconBytedance },
  "seed": { key: "seed", src: iconSeed },
  "seedance": { key: "seedance", src: iconSeedance },
  "kimi": { key: "kimi", src: iconKimi },
  "moonshot": { key: "moonshot", src: iconMoonshot },
  "zai": { key: "zai", src: iconZai },
  "chatglm": { key: "chatglm", src: iconChatglm },
  "tencent": { key: "tencent", src: iconTencent },
  "hunyuan": { key: "hunyuan", src: iconHunyuan },
  "baidu": { key: "baidu", src: iconBaidu },
  "wenxin": { key: "wenxin", src: iconWenxin },
  "minimax": { key: "minimax", src: iconMinimax },
  "yi": { key: "yi", src: iconYi },
  "sensenova": { key: "sensenova", src: iconSensenova },
  "kling": { key: "kling", src: iconKling },
  "longcat": { key: "longcat", src: iconLongcat },
  "xiaomi": { key: "xiaomi", src: iconXiaomi },
  "xiaomi-mimo": { key: "xiaomi-mimo", src: iconXiaomiMimo },
  "groq": { key: "groq", src: iconGroq },
  "togetherai": { key: "togetherai", src: iconTogetherai },
  "fireworks": { key: "fireworks", src: iconFireworks },
  "openrouter": { key: "openrouter", src: iconOpenrouter },
  "generic-agent": { key: "generic-agent", src: iconGenericAgent },
  "generic-model": { key: "generic-model", src: iconGenericModel },
};

function lower(value: string | null | undefined): string {
  return (value ?? "").trim().toLowerCase();
}

const agentRules: Array<[RegExp, string]> = [
  [/^deepseek-harness\b/, "deepseek-harness"],
  [/^dsh\b/, "deepseek-harness"],
  [/^codebuddy\b/, "codebuddy"],
  [/^workbuddy\b/, "workbuddy"],
  [/^claude-code\b/, "claude-code"],
  [/^codex\b/, "codex"],
  [/^gemini-cli\b/, "gemini-cli"],
  [/^kimi-code\b/, "kimi-code"],
  [/^cursor\b/, "cursor"],
  [/^opencode\b/, "opencode"],
  [/^github-copilot\b/, "github-copilot"],
  [/^omp\b/, "omp"],
  [/^pi\b/, "pi"],
];

const modelRules: Array<[RegExp, string]> = [
  [/chatgpt/, "chatgpt"],
  [/claude/, "claude"],
  [/gemma/, "gemma"],
  [/gemini/, "gemini"],
  [/grok/, "grok"],
  [/deepseek/, "deepseek"],
  [/qwen|qwq/, "qwen"],
  [/(?:^|[^a-z])yi(?:[-_\s]|$)/, "yi"],
  [/seedance/, "seedance"],
  [/doubao/, "doubao"],
  [/seed/, "seed"],
  [/kimi/, "kimi"],
  [/glm|chatglm/, "chatglm"],
  [/hunyuan|\bhy\d/, "hunyuan"],
  [/ernie|wenxin/, "wenxin"],
  [/minimax|abab/, "minimax"],
  [/mimo/, "xiaomi-mimo"],
  [/baichuan/, "baichuan"],
  [/stepfun|step[-_]/, "stepfun"],
  [/spark/, "spark"],
  [/sensenova/, "sensenova"],
  [/kling/, "kling"],
  [/longcat/, "longcat"],
  [/mistral|mixtral|codestral/, "mistral"],
  [/command/, "cohere"],
  [/nova/, "nova"],
  [/nemotron/, "nvidia"],
  [/llama/, "meta-ai"],
  [/copilot/, "microsoft-copilot"],
  [/perplexity|sonar/, "perplexity"],
  [/gpt|(?:^|[^a-z])o[134](?:[^a-z]|$)/, "openai"],
];

const providerRules: Array<[RegExp, string]> = [
  [/openai/, "openai"],
  [/anthropic/, "anthropic"],
  [/google|gemini|vertex/, "google"],
  [/meta/, "meta-ai"],
  [/xai/, "xai"],
  [/mistral/, "mistral"],
  [/cohere/, "cohere"],
  [/nvidia/, "nvidia"],
  [/amazon|aws/, "aws"],
  [/deepseek/, "deepseek"],
  [/alibaba|dashscope/, "alibaba"],
  [/qwen/, "qwen"],
  [/bytedance|volcengine|doubao/, "bytedance"],
  [/moonshot|kimi/, "moonshot"],
  [/zhipu|zai|z\.ai/, "zai"],
  [/baidu/, "baidu"],
  [/tencent/, "tencent"],
  [/minimax/, "minimax"],
  [/01\.?ai|(?:^|[^a-z])yi(?:[^a-z]|$)/, "yi"],
  [/baichuan/, "baichuan"],
  [/stepfun/, "stepfun"],
  [/iflytek|spark/, "spark"],
  [/sensenova/, "sensenova"],
  [/kuaishou|kling/, "kling"],
  [/longcat|meituan/, "longcat"],
  [/xiaomi/, "xiaomi"],
  [/microsoft|azure/, "microsoft-copilot"],
  [/perplexity/, "perplexity"],
  [/groq/, "groq"],
  [/together/, "togetherai"],
  [/fireworks/, "fireworks"],
  [/openrouter/, "openrouter"],
];

function iconOr(key: string, fallback: BrandIcon): BrandIcon {
  return icons[key] ?? fallback;
}

export function resolveAgentIcon(agent: string | null | undefined): BrandIcon {
  const text = lower(agent);
  if (text) {
    for (const [pattern, key] of agentRules) {
      if (pattern.test(text)) return iconOr(key, icons["generic-agent"]);
    }
    if (icons[text]) return icons[text];
  }
  return icons["generic-agent"];
}

export function resolveModelIcon(identity: ModelIconIdentity | null | undefined): BrandIcon {
  const fallback = icons["generic-model"];
  const modelText = `${lower(identity?.modelId)} ${lower(identity?.modelName)}`.trim();
  if (modelText) {
    for (const [pattern, key] of modelRules) {
      if (pattern.test(modelText)) return iconOr(key, fallback);
    }
  }
  const provider = lower(identity?.provider);
  if (provider) {
    for (const [pattern, key] of providerRules) {
      if (pattern.test(provider)) return iconOr(key, fallback);
    }
  }
  return fallback;
}

/** resolveProviderIcon 按供应商名匹配品牌图标；未识别的供应商返回 null，由调用方回退文字底片。 */
export function resolveProviderIcon(provider: string | null | undefined): BrandIcon | null {
  const text = lower(provider);
  if (!text) return null;
  for (const [pattern, key] of providerRules) {
    if (pattern.test(text)) return icons[key] ?? null;
  }
  return null;
}
