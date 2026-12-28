#!/usr/bin/env python3
#
#
# Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
#
# Copyright (C) 2026 Tencent.
# All rights reserved.
#
# If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
# please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
# A copy of the Apache 2.0 License is included in this file.
#
#
"""生成内置供应商与模型目录快照（internal/providercatalog/data/providers.json）。

维护者从外部模型清单生成快照：

    python3 scripts/generate_provider_catalog.py \
        --source <本地文件路径或 URL> --provider-field <提供者字段名> \
        --output internal/providercatalog/data/providers.json --version 2026-12-25

来源清单的字段名通过命令行传入，供应商元数据（key、展示名、Base URL、默认协议、
允许的 mode）固定在下方 PROVIDERS 表中；脚本不写入任何外部来源标识。国产供应商的
官方人民币价目由默认读取的 `provider_catalog_cny_prices.json` 覆盖表提供（可用
--cny-prices 指定）。
"""

from __future__ import annotations

import argparse
import json
import re
import urllib.request
from datetime import date
from decimal import ROUND_HALF_UP, Decimal
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

# 供应商元数据：顺序即输出顺序。字段含义见设计文档「供应商范围（首批）」。
PROVIDERS = [
    {
        "key": "openai",
        "name": "OpenAI",
        "default_url": "https://api.openai.com/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat", "responses", "embedding", "image_generation"],
    },
    {
        "key": "anthropic",
        "name": "Anthropic",
        "default_url": "https://api.anthropic.com/v1",
        "protocols": ["anthropic-messages"],
        "modes": ["chat"],
    },
    {
        "key": "gemini",
        "name": "Google Gemini",
        "default_url": "https://generativelanguage.googleapis.com/v1beta",
        "protocols": ["gemini-generate-content"],
        "modes": ["chat"],
    },
    {
        "key": "deepseek",
        "name": "DeepSeek",
        "default_url": "https://api.deepseek.com/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat"],
    },
    {
        "key": "moonshot",
        "name": "Moonshot (Kimi)",
        "default_url": "https://api.moonshot.cn/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat"],
    },
    {
        "key": "dashscope",
        "name": "Alibaba DashScope",
        "default_url": "https://dashscope.aliyuncs.com/compatible-mode/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat"],
    },
    {
        "key": "zai",
        "name": "Z.AI",
        "default_url": "https://open.bigmodel.cn/api/paas/v4",
        "protocols": ["openai-completions"],
        "modes": ["chat"],
    },
    {
        "key": "volcengine",
        "name": "Volcengine",
        "default_url": "https://ark.cn-beijing.volces.com/api/v3",
        "protocols": ["openai-completions"],
        "modes": ["chat", "embedding"],
    },
    {
        "key": "tencent",
        "name": "Tencent Hunyuan",
        "default_url": "https://api.hunyuan.cloud.tencent.com/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat"],
    },
    {
        "key": "minimax",
        "name": "MiniMax",
        "default_url": "https://api.minimaxi.com/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat"],
    },
    {
        "key": "xai",
        "name": "xAI",
        "default_url": "https://api.x.ai/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat", "responses"],
    },
    {
        "key": "mistral",
        "name": "Mistral",
        "default_url": "https://api.mistral.ai/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat", "embedding"],
    },
    {
        "key": "cohere",
        "name": "Cohere",
        "default_url": "https://api.cohere.com/v1",
        "protocols": ["cohere-rerank"],
        "modes": ["rerank"],
    },
    {
        "key": "groq",
        "name": "Groq",
        "default_url": "https://api.groq.com/openai/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat"],
    },
    {
        "key": "together_ai",
        "name": "Together AI",
        "default_url": "https://api.together.xyz/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat", "embedding"],
    },
    {
        "key": "fireworks_ai",
        "name": "Fireworks AI",
        "default_url": "https://api.fireworks.ai/inference/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat", "embedding"],
    },
    {
        "key": "openrouter",
        "name": "OpenRouter",
        "default_url": "https://openrouter.ai/api/v1",
        "protocols": ["openai-completions"],
        "modes": ["chat", "rerank"],
    },
]

PROVIDER_BY_KEY = {p["key"]: p for p in PROVIDERS}

# 名字空间白名单：这些供应商的模型 ID 允许保留「组织/模型」的路径（如 org/model），
# 其余供应商归一后仍含 `/` 的 ID 视为地域/变体路径，直接丢弃。
NAMESPACED_PROVIDERS = {"groq", "together_ai", "fireworks_ai", "openrouter"}

# 非 chat 模式的协议映射；chat 模式使用供应商默认 protocols。
MODE_PROTOCOLS = {
    "responses": ["openai-responses"],
    "embedding": ["openai-embeddings"],
    "rerank": ["cohere-rerank"],
    "image_generation": ["openai-images"],
}

# 定价字段：输出字段名 -> 来源字段名，依次为 input / output / cache_read / cache_write。
PRICE_FIELDS = (
    ("input_per_million", "input_cost_per_token"),
    ("output_per_million", "output_cost_per_token"),
    ("cache_read_per_million", "cache_read_input_token_cost"),
    ("cache_write_per_million", "cache_creation_input_token_cost"),
)

# 参考价输出精度：纳元（每百万 token 的价格保留 9 位小数）。
PRICE_QUANTUM = Decimal("0.000000001")

# 上下文分档：来源清单中的 `*_above_<N>k_tokens` 字段（不包含 priority/flex/batches 等维度）。
CONTEXT_TIER_FIELD = re.compile(
    r"^(" + "|".join(re.escape(src) for _, src in PRICE_FIELDS) + r")_above_(\d+)k_tokens$"
)
SOURCE_PRICE_KEY = {src: out for out, src in PRICE_FIELDS}
COMPONENT_BY_PRICE_KEY = {out: out.removesuffix("_per_million") for out, _ in PRICE_FIELDS}
COMPONENT_ORDER = ("input", "output", "cache_read", "cache_write")
PERIOD_ORDER = {"": 0, "peak": 1}
PRICE_DECIMAL = re.compile(r"^\d+(\.\d{1,9})?$")
PEAK_CLOCK = re.compile(r"^(?:[01]\d|2[0-3]):[0-5]\d$|^24:00$")
CNY_PRICES_FILENAME = "provider_catalog_cny_prices.json"


def normalize_model_id(raw: str, provider_key: str) -> str:
    """去掉清单中来自供应商限定的 `<provider>/` 前缀（只去一层），其余保留。"""
    prefix = provider_key + "/"
    if raw.startswith(prefix):
        return raw[len(prefix):]
    return raw


def per_million_string(value: float) -> str:
    """把「每 token」成本折算为「每百万 token」的普通十进制字符串（非科学计数法）。

    价格量化到 9 位小数（纳元精度，四舍五入），避免快照中出现超出前端纳元精度的长小数。
    """
    d = (Decimal(str(value)) * Decimal("1000000")).quantize(
        PRICE_QUANTUM, rounding=ROUND_HALF_UP
    )
    return format(d.normalize(), "f")


def _model_protocols(provider: dict[str, Any], mode: str) -> list[str]:
    if mode == "chat":
        return list(provider["protocols"])
    return list(MODE_PROTOCOLS[mode])


def _decimal_string(value: Any, *, allow_empty: bool, where: str) -> str:
    """校验并规范化每百万 token 的金额字符串；空串仅用于缺失的基础价。"""
    if not isinstance(value, str):
        raise ValueError(f"{where}: 金额必须是字符串，实际为 {type(value).__name__}")
    if value == "":
        if allow_empty:
            return ""
        raise ValueError(f"{where}: 金额不能为空")
    if not PRICE_DECIMAL.fullmatch(value):
        raise ValueError(f"{where}: 金额 {value!r} 必须是非负普通小数且最多 9 位小数")
    return format(Decimal(value).normalize(), "f")


def _clean_rate(raw: Any, where: str) -> dict[str, Any]:
    """校验一行扩展费率：component/period/context_min_tokens/amount_per_million。"""
    if not isinstance(raw, dict):
        raise ValueError(f"{where}: 费率必须是对象")
    allowed = {"component", "period", "context_min_tokens", "amount_per_million"}
    missing = sorted(allowed - set(raw))
    if missing:
        raise ValueError(f"{where}: 缺少字段 {', '.join(missing)}")
    extra = sorted(set(raw) - allowed)
    if extra:
        raise ValueError(f"{where}: 未知字段 {', '.join(extra)}")
    component = raw["component"]
    if component not in COMPONENT_ORDER:
        raise ValueError(f"{where}: 无效 component {component!r}")
    period = raw["period"]
    if period not in PERIOD_ORDER:
        raise ValueError(f"{where}: 无效 period {period!r}")
    context = raw["context_min_tokens"]
    if isinstance(context, bool) or not isinstance(context, int) or context < 0:
        raise ValueError(f"{where}: context_min_tokens 必须是非负整数")
    return {
        "component": component,
        "period": period,
        "context_min_tokens": context,
        "amount_per_million": _decimal_string(
            raw["amount_per_million"], allow_empty=False, where=f"{where}.amount_per_million"
        ),
    }


def _clean_rate_clock(value: Any, where: str) -> str:
    if not isinstance(value, str) or not PEAK_CLOCK.fullmatch(value):
        raise ValueError(f"{where}: 必须是 HH:MM（结束时间允许 24:00）")
    return value


def _clean_peak_hours(raw: Any, where: str) -> dict[str, Any]:
    """校验并规范化峰时设置；结构与 internal/billing 的 peak_hours 一致。"""
    if not isinstance(raw, dict):
        raise ValueError(f"{where}: peak_hours 必须是对象")
    allowed = {"timezone", "windows"}
    extra = sorted(set(raw) - allowed)
    if extra:
        raise ValueError(f"{where}: 未知字段 {', '.join(extra)}")
    timezone = raw.get("timezone")
    if not isinstance(timezone, str) or timezone == "":
        raise ValueError(f"{where}.timezone: 必填")
    try:
        ZoneInfo(timezone)
    except (ZoneInfoNotFoundError, ValueError) as exc:
        raise ValueError(f"{where}.timezone: 不是有效的 IANA 时区") from exc
    windows = raw.get("windows")
    if not isinstance(windows, list) or not windows:
        raise ValueError(f"{where}.windows: 至少需要一个时段")
    cleaned: list[dict[str, Any]] = []
    for i, window in enumerate(windows):
        wwhere = f"{where}.windows[{i}]"
        if not isinstance(window, dict):
            raise ValueError(f"{wwhere}: 必须是对象")
        extra = sorted(set(window) - {"days", "workdays", "start", "end"})
        if extra:
            raise ValueError(f"{wwhere}: 未知字段 {', '.join(extra)}")
        workdays = window.get("workdays", False)
        if not isinstance(workdays, bool):
            raise ValueError(f"{wwhere}.workdays: 必须是布尔值")
        days = window.get("days")
        if workdays:
            if days not in (None, []):
                raise ValueError(f"{wwhere}: workdays=true 时 days 必须为空")
            clean: dict[str, Any] = {"workdays": True}
        else:
            if not isinstance(days, list) or not days:
                raise ValueError(f"{wwhere}: days 至少需要一个 0..6 的取值")
            if any(
                isinstance(day, bool) or not isinstance(day, int) or not 0 <= day <= 6
                for day in days
            ):
                raise ValueError(f"{wwhere}: days 只能包含 0..6 的整数")
            clean = {"days": sorted(set(days))}
        clean["start"] = _clean_rate_clock(window.get("start"), f"{wwhere}.start")
        clean["end"] = _clean_rate_clock(window.get("end"), f"{wwhere}.end")
        cleaned.append(clean)
    return {"timezone": timezone, "windows": cleaned}


def _clean_pricing(raw: Any, where: str) -> dict[str, Any]:
    """校验一份价目并重建规范字段顺序；峰值价必须有 peak_hours，且反之亦然。"""
    if not isinstance(raw, dict):
        raise ValueError(f"{where}: pricing 必须是对象")
    base_keys = {out for out, _ in PRICE_FIELDS}
    required = {"currency"} | base_keys
    missing = sorted(required - set(raw))
    if missing:
        raise ValueError(f"{where}: 缺少字段 {', '.join(missing)}")
    allowed = required | {"peak_hours", "rates"}
    extra = sorted(set(raw) - allowed)
    if extra:
        raise ValueError(f"{where}: 未知字段 {', '.join(extra)}")
    currency = raw["currency"]
    if not isinstance(currency, str) or not re.fullmatch(r"[A-Z]{3}", currency):
        raise ValueError(f"{where}.currency: 必须是 3 位大写币种代码")
    cleaned: dict[str, Any] = {"currency": currency}
    for out_key, _ in PRICE_FIELDS:
        cleaned[out_key] = _decimal_string(
            raw[out_key], allow_empty=True, where=f"{where}.{out_key}"
        )
    if "peak_hours" in raw:
        cleaned["peak_hours"] = _clean_peak_hours(raw["peak_hours"], f"{where}.peak_hours")
    rates_raw = raw.get("rates")
    rates: list[dict[str, Any]] = []
    if rates_raw is not None:
        if not isinstance(rates_raw, list):
            raise ValueError(f"{where}.rates: 必须是数组")
        seen: set[tuple[str, str, int]] = set()
        for i, rate_raw in enumerate(rates_raw):
            rate = _clean_rate(rate_raw, f"{where}.rates[{i}]")
            key = (rate["component"], rate["period"], rate["context_min_tokens"])
            if key in seen:
                raise ValueError(f"{where}.rates[{i}]: component/period/context_min_tokens 重复")
            seen.add(key)
            rates.append(rate)
    rates.sort(
        key=lambda r: (
            COMPONENT_ORDER.index(r["component"]),
            PERIOD_ORDER[r["period"]],
            r["context_min_tokens"],
        )
    )
    if rates:
        cleaned["rates"] = rates
    if not any(cleaned[out] != "" for out in base_keys) and not rates:
        raise ValueError(f"{where}: 价目至少需要一个金额")
    has_peak_hours = "peak_hours" in cleaned
    has_peak_rate = any(rate["period"] == "peak" for rate in rates)
    if has_peak_rate and not has_peak_hours:
        raise ValueError(f"{where}: 存在 period=peak 费率但缺少 peak_hours")
    if has_peak_hours and not has_peak_rate:
        raise ValueError(f"{where}: 存在 peak_hours 但缺少 period=peak 费率")
    return cleaned


def _context_tier_rates(entry: dict[str, Any]) -> list[dict[str, Any]]:
    """把来源的 `*_above_<N>k_tokens` 字段整理成 context_min_tokens 费率。"""
    tier_values: dict[int, dict[str, Any]] = {}
    for field, value in entry.items():
        match = CONTEXT_TIER_FIELD.match(field)
        if match is None or value is None:
            continue
        output_key = SOURCE_PRICE_KEY[match.group(1)]
        threshold = int(match.group(2)) * 1000
        tier_values.setdefault(threshold, {})[output_key] = value
    rates: list[dict[str, Any]] = []
    for threshold, values in tier_values.items():
        for output_key, value in values.items():
            rates.append(
                {
                    "component": COMPONENT_BY_PRICE_KEY[output_key],
                    "period": "",
                    "context_min_tokens": threshold,
                    "amount_per_million": per_million_string(value),
                }
            )
    return rates


def _model_pricing(entry: dict[str, Any]) -> dict[str, Any] | None:
    """四字段与上下文分档全无数据时返回 None；否则返回含 USD base 与可选 rates 的 pricing。"""
    raw_values = {out_key: entry.get(src_key) for out_key, src_key in PRICE_FIELDS}
    tiers = _context_tier_rates(entry)
    if all(value is None for value in raw_values.values()) and not tiers:
        return None
    pricing: dict[str, Any] = {"currency": "USD"}
    for out_key, _ in PRICE_FIELDS:
        value = raw_values[out_key]
        pricing[out_key] = "" if value is None else per_million_string(value)
    if tiers:
        pricing["rates"] = tiers
    return _clean_pricing(pricing, "model")


def _price_rank(entry: dict[str, Any]) -> int:
    """重复归一化 ID 的择优信号：0 有正价、1 有价格字段但全为零、2 无价格字段。"""
    values: list[Any] = [entry.get(src) for _, src in PRICE_FIELDS]
    for field, value in entry.items():
        if CONTEXT_TIER_FIELD.match(field):
            values.append(value)
    non_null = [value for value in values if value is not None]
    if not non_null:
        return 2
    if any(isinstance(value, (int, float)) and value > 0 for value in non_null):
        return 0
    return 1


def _is_deprecated(entry: dict[str, Any], version_date: date) -> bool:
    raw = entry.get("deprecation_date")
    if raw is None or raw == "":
        return False
    if not isinstance(raw, str):
        raise ValueError(f"deprecation_date 必须是日期字符串: {raw!r}")
    try:
        deprecated_on = date.fromisoformat(raw[:10])
    except ValueError as exc:
        raise ValueError(f"无效的 deprecation_date: {raw!r}") from exc
    return deprecated_on <= version_date


def apply_cny_prices(catalog: dict, overlay: dict) -> dict:
    """用覆盖表替换国产供应商的价目；覆盖表出现的供应商，其未列出的模型必须删除 USD 价。"""
    if not isinstance(overlay, dict):
        raise ValueError("覆盖表必须是 JSON 对象")
    currency = overlay.get("currency")
    if not isinstance(currency, str) or not re.fullmatch(r"[A-Z]{3}", currency):
        raise ValueError("覆盖表 currency 必须是 3 位大写币种代码")
    providers = overlay.get("providers")
    if not isinstance(providers, dict):
        raise ValueError("覆盖表 providers 必须是对象")
    catalog_providers = {provider["key"]: provider for provider in catalog["providers"]}
    for provider_key, provider_spec in providers.items():
        if provider_key not in catalog_providers:
            raise ValueError(f"覆盖表引用了未知供应商: {provider_key}")
        if not isinstance(provider_spec, dict):
            raise ValueError(f"{provider_key}: 覆盖表供应商配置必须是对象")
        models_spec = provider_spec.get("models")
        if not isinstance(models_spec, dict):
            raise ValueError(f"{provider_key}: 覆盖表 models 必须是对象")
        provider = catalog_providers[provider_key]
        catalog_model_ids = {model["id"] for model in provider["models"]}
        unknown = sorted(set(models_spec) - catalog_model_ids)
        if unknown:
            raise ValueError(
                f"{provider_key}: 覆盖表引用了目录中不存在的模型: {', '.join(unknown)}"
            )
        for model in provider["models"]:
            raw_pricing = models_spec.get(model["id"])
            if raw_pricing is None:
                model.pop("pricing", None)
                continue
            if not isinstance(raw_pricing, dict):
                raise ValueError(f"{provider_key}/{model['id']}: 覆盖表价目必须是对象")
            if "currency" in raw_pricing:
                raise ValueError(
                    f"{provider_key}/{model['id']}: currency 只能配置在覆盖表顶层"
                )
            pricing_raw = dict(raw_pricing)
            pricing_raw["currency"] = currency
            model["pricing"] = _clean_pricing(
                pricing_raw, f"{provider_key}/{model['id']}"
            )
    return catalog


def build_catalog(
    source: dict, version: str, provider_field: str, cny_prices: dict | None = None
) -> dict:
    """按供应商元数据、过滤规则与可选覆盖表把来源清单转换成目录结构。"""
    try:
        version_date = date.fromisoformat(version)
    except (TypeError, ValueError) as exc:
        raise ValueError(f"无效的目录版本日期: {version!r}") from exc
    # (择优排序键, 模型) 先收集所有候选，避免依赖来源 JSON 的遍历顺序。
    candidates: dict[str, dict[str, tuple[tuple[Any, ...], dict[str, Any]]]] = {
        p["key"]: {} for p in PROVIDERS
    }
    for raw_id, entry in source.items():
        if raw_id.startswith("sample_"):
            continue
        if not isinstance(entry, dict):
            continue
        provider_key = entry.get(provider_field)
        provider = PROVIDER_BY_KEY.get(provider_key)
        if provider is None:
            continue
        mode = entry.get("mode")
        if mode not in provider["modes"]:
            continue
        if _is_deprecated(entry, version_date):
            continue
        model_id = normalize_model_id(raw_id, provider_key)
        if "/" in model_id and provider_key not in NAMESPACED_PROVIDERS:
            continue
        model: dict[str, Any] = {
            "id": model_id,
            "name": model_id,
            "protocols": _model_protocols(provider, mode),
            "context_window": int(entry.get("max_input_tokens") or 0),
            "max_output_tokens": int(entry.get("max_output_tokens") or 0),
            "supports_image": bool(entry.get("supports_vision")),
            "effort_levels": [],
        }
        pricing = _model_pricing(entry)
        if pricing is not None:
            model["pricing"] = pricing
        rank = (_price_rank(entry), -model["context_window"], raw_id)
        existing = candidates[provider_key].get(model_id)
        if existing is None or rank < existing[0]:
            candidates[provider_key][model_id] = (rank, model)

    providers = []
    for provider in PROVIDERS:
        models = sorted(
            (model for _, model in candidates[provider["key"]].values()),
            key=lambda m: m["id"],
        )
        providers.append(
            {
                "key": provider["key"],
                "name": provider["name"],
                "default_url": provider["default_url"],
                "protocols": list(provider["protocols"]),
                "models": models,
            }
        )
    catalog = {"version": version, "providers": providers}
    if cny_prices is not None:
        apply_cny_prices(catalog, cny_prices)
    # 统一校验；任何生成错误都在构建阶段暴露，而不是等到 UI 导入时才失败。
    for provider in catalog["providers"]:
        for model in provider["models"]:
            if "pricing" in model:
                model["pricing"] = _clean_pricing(
                    model["pricing"], f"{provider['key']}/{model['id']}"
                )
    return catalog


def load_source(source: str) -> dict:
    """读取来源 JSON：http(s) URL 用标准库 urllib，其余按本地文件路径处理。"""
    if source.startswith(("http://", "https://")):
        with urllib.request.urlopen(source) as resp:
            return json.load(resp)
    with open(source, encoding="utf-8") as fh:
        return json.load(fh)


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="生成内置供应商与模型目录快照。")
    parser.add_argument("--source", required=True, help="来源 JSON 的本地文件路径或 URL")
    parser.add_argument("--provider-field", required=True, help="来源条目中的提供者字段名")
    parser.add_argument("--output", required=True, help="输出目录 JSON 路径")
    parser.add_argument(
        "--cny-prices",
        default=str(Path(__file__).with_name(CNY_PRICES_FILENAME)),
        help="供应商覆盖价目表路径或 URL；默认使用脚本同目录的覆盖表",
    )
    parser.add_argument(
        "--version",
        default=date.today().isoformat(),
        help="目录版本号（YYYY-MM-DD），默认当天日期",
    )
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    source = load_source(args.source)
    cny_prices = load_source(args.cny_prices)
    catalog = build_catalog(source, args.version, args.provider_field, cny_prices)
    output = Path(args.output)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(
        json.dumps(catalog, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    model_count = sum(len(p["models"]) for p in catalog["providers"])
    priced = sum(
        1
        for provider in catalog["providers"]
        for model in provider["models"]
        if "pricing" in model
    )
    priced_cny = sum(
        1
        for provider in catalog["providers"]
        for model in provider["models"]
        if model.get("pricing", {}).get("currency") == "CNY"
    )
    tiered = sum(
        1
        for provider in catalog["providers"]
        for model in provider["models"]
        if model.get("pricing", {}).get("rates")
    )
    print(
        f"已写入 {output}：{len(catalog['providers'])} 个供应商，{model_count} 个模型，"
        f"{priced} 个带价目（CNY {priced_cny}，{model_count - priced} 个无价），"
        f"{tiered} 个带上下文/峰时费率"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
