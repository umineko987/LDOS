import type { DatasetKind } from "#lib/api/queries/datasets.ts";

import {
  FALLBACK_CATEGORY,
  normalizeTag,
  tagCategory,
  type CategoryLookup,
  type FrequencyTable,
  type TagCategory,
} from "./captions.ts";

export type CooccurrenceBand = "core" | "variable" | "mid" | "tail";

export type PruneReason =
  | "inherent_character_trait"
  | "style_artist_tag"
  | "core_concept_trait"
  | "noisy_meta"
  | "watermark_credit";

export interface DistillInputTag {
  readonly tag: string;
  readonly count: number;
  readonly category?: TagCategory;
}

export interface DistillTag {
  readonly tag: string;
  readonly count: number;
  readonly ratio: number;
  readonly category: TagCategory;
  readonly band: CooccurrenceBand;
  readonly recommended: boolean;
  readonly reason: PruneReason | null;
  readonly protectedTrigger: boolean;
  readonly blacklisted: boolean;
}

export interface DistillSummary {
  readonly kind: DatasetKind;
  readonly total: number;
  readonly bands: Readonly<Record<CooccurrenceBand, readonly DistillTag[]>>;
  readonly recommended: readonly DistillTag[];
  readonly pendingRecommended: readonly DistillTag[];
  readonly counts: {
    readonly core: number;
    readonly variable: number;
    readonly mid: number;
    readonly tail: number;
    readonly recommended: number;
    readonly pendingRecommended: number;
  };
}

export interface DistillOptions {
  readonly kind: DatasetKind;
  readonly total: number;
  readonly entries: readonly DistillInputTag[];
  readonly triggerWord?: string;
  readonly blacklist?: readonly string[];
  readonly categoryOf?: CategoryLookup;
}

/** 常见水印/署名标签（按 normalizeTag 规范化后的小写形式）。 */
export const WATERMARK_CREDIT_TAGS: ReadonlySet<string> = new Set([
  "watermark",
  "signature",
  "dated",
  "artist name",
  "sample watermark",
  "copyright notice",
  "patreon username",
  "twitter username",
  "weibo username",
  "instagram username",
  "fanbox username",
  "facebook username",
  "web address",
  "pixiv id",
  "username",
  "twitter logo",
  "patreon logo",
]);

/** 常见平台噪声与非视觉元数据标签（按 normalizeTag 规范化后的小写形式）。 */
export const NOISY_PLATFORM_TAGS: ReadonlySet<string> = new Set([
  ...WATERMARK_CREDIT_TAGS,
  "english text",
  "commentary request",
  "commentary",
  "translation request",
  "source request",
  "tagme",
  "bad id",
  "bad pixiv id",
  "bad twitter id",
  "md5 mismatch",
  "text focus",
  "paid reward available",
  "third-party edit",
]);

export function isWatermarkOrCreditTag(tag: string): boolean {
  return WATERMARK_CREDIT_TAGS.has(normalizeTag(tag));
}

export function isNoisyPlatformTag(tag: string): boolean {
  return NOISY_PLATFORM_TAGS.has(normalizeTag(tag));
}

export function cooccurrenceBand(count: number, total: number): CooccurrenceBand {
  if (total <= 0 || count <= 0) return "tail";
  const ratio = count / total;
  if (ratio >= 0.75) return "core";
  if (ratio >= 0.3) return "variable";
  if (ratio >= 0.1) return "mid";
  return "tail";
}

function pruneDecision(
  kind: DatasetKind,
  tag: string,
  category: TagCategory,
  band: CooccurrenceBand,
  protectedTrigger: boolean,
): { recommended: boolean; reason: PruneReason | null } {
  if (protectedTrigger) return { recommended: false, reason: null };
  if (isWatermarkOrCreditTag(tag)) return { recommended: true, reason: "watermark_credit" };
  if (isNoisyPlatformTag(tag) || category === "meta") return { recommended: true, reason: "noisy_meta" };

  switch (kind) {
    case "character":
      if (band === "core" && (category === "character" || category === "general")) {
        return { recommended: true, reason: "inherent_character_trait" };
      }
      return { recommended: false, reason: null };
    case "style":
      if (category === "artist") {
        return { recommended: true, reason: "style_artist_tag" };
      }
      return { recommended: false, reason: null };
    case "concept":
      if (band === "core" && category === "general") {
        return { recommended: true, reason: "core_concept_trait" };
      }
      return { recommended: false, reason: null };
  }
}

const byCountThenTag = (a: DistillTag, b: DistillTag) =>
  b.count - a.count || (a.tag < b.tag ? -1 : a.tag > b.tag ? 1 : 0);

/**
 * 按共现率分层并依据 dataset.kind 生成触发词特征提纯建议；触发词本身始终受保护。
 */
export function distillTags({
  kind,
  total,
  entries,
  triggerWord = "",
  blacklist = [],
  categoryOf,
}: DistillOptions): DistillSummary {
  const safeTotal = Math.max(0, total);
  const trigger = triggerWord.trim();
  const normalizedTrigger = trigger ? normalizeTag(trigger) : "";
  const banned = new Set(blacklist.map((item) => item.trim()).filter(Boolean));
  const bannedNormalized = new Set(blacklist.map((item) => normalizeTag(item)).filter(Boolean));

  const bands: Record<CooccurrenceBand, DistillTag[]> = {
    core: [],
    variable: [],
    mid: [],
    tail: [],
  };
  const recommended: DistillTag[] = [];

  for (const entry of entries) {
    const tag = entry.tag.trim();
    if (!tag) continue;
    const category = entry.category ?? (categoryOf ? tagCategory(tag, categoryOf) : FALLBACK_CATEGORY);
    const band = cooccurrenceBand(entry.count, safeTotal);
    const ratio = safeTotal > 0 ? Math.min(1, Math.max(0, entry.count / safeTotal)) : 0;
    const protectedTrigger = Boolean(
      trigger && (tag === trigger || (normalizedTrigger && normalizeTag(tag) === normalizedTrigger)),
    );
    const blacklisted = banned.has(tag) || bannedNormalized.has(normalizeTag(tag));
    const decision = pruneDecision(kind, tag, category, band, protectedTrigger);

    const row: DistillTag = {
      tag,
      count: entry.count,
      ratio,
      category,
      band,
      recommended: decision.recommended,
      reason: decision.reason,
      protectedTrigger,
      blacklisted,
    };

    bands[band].push(row);
    if (row.recommended) recommended.push(row);
  }

  bands.core.sort(byCountThenTag);
  bands.variable.sort(byCountThenTag);
  bands.mid.sort(byCountThenTag);
  bands.tail.sort(byCountThenTag);
  recommended.sort(byCountThenTag);
  const pendingRecommended = recommended.filter((item) => !item.blacklisted);

  return {
    kind,
    total: safeTotal,
    bands,
    recommended,
    pendingRecommended,
    counts: {
      core: bands.core.length,
      variable: bands.variable.length,
      mid: bands.mid.length,
      tail: bands.tail.length,
      recommended: recommended.length,
      pendingRecommended: pendingRecommended.length,
    },
  };
}

export function distillFromFrequencyTable(
  table: FrequencyTable,
  options: { readonly kind: DatasetKind; readonly triggerWord?: string; readonly blacklist?: readonly string[] },
): DistillSummary {
  const entries: DistillInputTag[] = [];
  if (table.trigger) {
    entries.push({ tag: table.trigger.tag, count: table.trigger.count, category: "character" });
  }
  for (const group of table.groups) {
    for (const row of group.rows) {
      entries.push({ tag: row.tag, count: row.count, category: group.category });
    }
  }
  return distillTags({
    kind: options.kind,
    total: table.total,
    entries,
    triggerWord: options.triggerWord,
    blacklist: options.blacklist,
  });
}

// ---- 打标模型创作者友好元数据 ----

export type TaggerProfileCode =
  | "wd_vit_v3"
  | "wd_convnext_v3"
  | "wd_swinv2_v3"
  | "wd_vit_large_v3"
  | "wd_eva02_large_v3"
  | "wd_eva02_2026"
  | "pixai_v1"
  | "cl_v2"
  | "custom";

export interface TaggerModelProfile {
  readonly key: string;
  readonly title: string;
  readonly code: TaggerProfileCode;
}

const KNOWN_TAGGER_PROFILES: Readonly<Record<string, Omit<TaggerModelProfile, "key">>> = {
  "wd-vit-v3": { title: "WD ViT v3", code: "wd_vit_v3" },
  "wd-convnext-v3": { title: "WD ConvNeXt v3", code: "wd_convnext_v3" },
  "wd-swinv2-v3": { title: "WD SwinV2 v3", code: "wd_swinv2_v3" },
  "wd-vit-large-v3": { title: "WD ViT-Large v3", code: "wd_vit_large_v3" },
  "wd-eva02-large-v3": { title: "WD EVA02-Large v3", code: "wd_eva02_large_v3" },
  "wd-eva02-2026-canary": { title: "WD EVA02 2026", code: "wd_eva02_2026" },
  "pixai-tagger-v1": { title: "PixAI Tagger v1.0", code: "pixai_v1" },
  "cl-tagger-v2": { title: "CL Tagger v2", code: "cl_v2" },
};

export function taggerModelProfile(key: string): TaggerModelProfile {
  const known = KNOWN_TAGGER_PROFILES[key];
  return known ? { key, ...known } : { key, title: key, code: "custom" };
}
