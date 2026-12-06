import type { DatasetKind } from "#lib/api/queries/datasets.ts";

import {
  FALLBACK_CATEGORY,
  normalizeTag,
  tagCategory,
  type CategoryLookup,
  type FrequencyTable,
  type TagCategory,
} from "./captions.ts";
import {
  classifyTagSlot,
  resolveTagKnowledge,
  type CharacterPriorProfile,
  type ImageActionHint,
  type KnowledgeLookup,
  type LoraSlot,
  type TagKnowledge,
} from "./knowledge-types.ts";
import type { TrainingBrief } from "./training-brief.ts";

export type CooccurrenceBand = "core" | "variable" | "mid" | "tail";

export type PruneReason =
  | "inherent_character_trait"
  | "style_artist_tag"
  | "core_concept_trait"
  | "noisy_meta"
  | "watermark_credit";

export type SemanticQuadrant = "absorb" | "bias_guard" | "variable_repair" | "hygiene";

export type AbsorbReason =
  | "identity_permanent_core"
  | "character_prior_looks"
  | "triangulated_prior_miss"
  | "locked_signature_outfit"
  | "character_name_tag"
  | "style_artist_tag"
  | "style_medium_core"
  | "core_concept_trait";

export type BiasGuardReason =
  | "composition_bias"
  | "background_bias"
  | "pose_bias"
  | "style_content_entanglement";

export type BiasGapHint =
  | "composition_subject_count"
  | "composition_camera_angle"
  | "composition_framing"
  | "composition_general"
  | "background_simple_leak"
  | "background_environment_monotony"
  | "pose_expression_monotony"
  | "style_downsample_character";

export type HygieneReason =
  | "deprecated_alias"
  | "near_synonym_split"
  | "redundant_implication"
  | "watermark_credit"
  | "noisy_meta"
  | "anti_pattern_image";

export type SemanticActionKind =
  | "remove_tag"
  | "keep_and_balance"
  | "repair_subthreshold"
  | "replace_alias"
  | "merge_synonyms"
  | "trim_implication"
  | "exclude_images"
  | "keep";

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
  readonly slot?: LoraSlot | null;
  readonly biasGuard?: BiasGuardReason | null;
  readonly imageActionHint?: ImageActionHint | null;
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
  readonly brief?: TrainingBrief | null;
  readonly knowledge?: KnowledgeLookup | null;
  readonly characterPrior?: CharacterPriorProfile | null;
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

const BIAS_PROTECTED_SLOTS: ReadonlySet<LoraSlot> = new Set([
  "scene_composition",
  "environment_lighting",
  "expression_pose",
]);

const SIMPLE_BACKGROUND_TAGS: ReadonlySet<string> = new Set([
  "simple background",
  "white background",
  "transparent background",
  "grey background",
  "gray background",
  "black background",
  "blue background",
  "pink background",
  "yellow background",
  "red background",
  "green background",
  "purple background",
  "gradient background",
  "solid color background",
  "colored background",
  "two-tone background",
  "abstract background",
]);

const SUBJECT_COUNT_TAGS: ReadonlySet<string> = new Set([
  "1girl",
  "2girls",
  "3girls",
  "multiple girls",
  "1boy",
  "2boys",
  "multiple boys",
  "solo",
  "solo focus",
  "couple",
  "group",
  "no humans",
]);

const CAMERA_ANGLE_TAGS: ReadonlySet<string> = new Set([
  "looking at viewer",
  "looking away",
  "looking back",
  "looking to the side",
  "looking up",
  "looking down",
  "profile",
  "from side",
  "from behind",
  "from above",
  "from below",
  "dutch angle",
  "straight-on",
  "pov",
]);

const FRAMING_TAGS: ReadonlySet<string> = new Set([
  "portrait",
  "close-up",
  "face",
  "headshot",
  "upper body",
  "cowboy shot",
  "full body",
  "lower body",
  "wide shot",
  "very wide shot",
]);

export const BIAS_GUARD_RATIO_THRESHOLD = 0.7;
export const STYLE_CONTENT_ENTANGLEMENT_THRESHOLD = 0.35;
export const STYLE_MEDIUM_ABSORB_THRESHOLD = 0.5;
export const CHARACTER_PERMANENT_ABSORB_THRESHOLD = 0.7;
export const CHARACTER_PRIOR_LOOKS_THRESHOLD = 0.5;
export const CHARACTER_LOCKED_OUTFIT_THRESHOLD = 0.7;
export const TRIANGULATED_MISS_SCORE_FLOOR = 0.12;
export const SUBTHRESHOLD_REPAIR_SCORE_FLOOR = 0.1;
export const SUBTHRESHOLD_REPAIR_CLUSTER_PRESENCE = 0.6;
export const SUBTHRESHOLD_REPAIR_MIN_CLUSTER_SIZE = 3;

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

function normalizedSet(tags: readonly string[] | undefined): ReadonlySet<string> {
  if (!tags?.length) return new Set();
  return new Set(tags.map((tag) => normalizeTag(tag)).filter(Boolean));
}

function resolveBiasGuard(
  kind: DatasetKind,
  slot: LoraSlot | null,
  category: TagCategory,
  ratio: number,
  tag: string,
): { readonly guardReason: BiasGuardReason; readonly gapHint: BiasGapHint } | null {
  if (slot === "scene_composition" && ratio >= BIAS_GUARD_RATIO_THRESHOLD) {
    const key = normalizeTag(tag);
    const gapHint: BiasGapHint = SUBJECT_COUNT_TAGS.has(key)
      ? "composition_subject_count"
      : CAMERA_ANGLE_TAGS.has(key)
        ? "composition_camera_angle"
        : FRAMING_TAGS.has(key)
          ? "composition_framing"
          : "composition_general";
    return { guardReason: "composition_bias", gapHint };
  }
  if (slot === "environment_lighting" && ratio >= BIAS_GUARD_RATIO_THRESHOLD) {
    const key = normalizeTag(tag);
    return {
      guardReason: "background_bias",
      gapHint: SIMPLE_BACKGROUND_TAGS.has(key) ? "background_simple_leak" : "background_environment_monotony",
    };
  }
  if (slot === "expression_pose" && ratio >= BIAS_GUARD_RATIO_THRESHOLD) {
    return { guardReason: "pose_bias", gapHint: "pose_expression_monotony" };
  }
  if (
    kind === "style" &&
    ratio > STYLE_CONTENT_ENTANGLEMENT_THRESHOLD &&
    (category === "character" || slot === "identity_permanent")
  ) {
    return { guardReason: "style_content_entanglement", gapHint: "style_downsample_character" };
  }
  return null;
}

function pruneDecision(
  kind: DatasetKind,
  tag: string,
  category: TagCategory,
  band: CooccurrenceBand,
  protectedTrigger: boolean,
  slot: LoraSlot | null,
  imageActionHint: ImageActionHint | null,
  brief: TrainingBrief | null | undefined,
  priorLooks: ReadonlySet<string>,
  priorOutfit: ReadonlySet<string>,
): { recommended: boolean; reason: PruneReason | null } {
  if (protectedTrigger) return { recommended: false, reason: null };
  // 反模式标签（chibi/4koma/comic/sketch/monochrome 等）只能排除整图，绝不可作为删标签建议。
  if (imageActionHint === "exclude_image") return { recommended: false, reason: null };
  if (isWatermarkOrCreditTag(tag)) return { recommended: true, reason: "watermark_credit" };
  if (isNoisyPlatformTag(tag) || category === "meta" || slot === "quality_noise_meta") {
    return { recommended: true, reason: "noisy_meta" };
  }
  // 强 Booru 构图/背景/姿态槽位永远受保护，绝不作为固有特征删掉。
  if (slot && BIAS_PROTECTED_SLOTS.has(slot)) return { recommended: false, reason: null };

  const key = normalizeTag(tag);

  switch (kind) {
    case "character": {
      if (category === "character") {
        return { recommended: band === "core", reason: band === "core" ? "inherent_character_trait" : null };
      }
      if (category !== "general") return { recommended: false, reason: null };
      if (slot === "style_medium") return { recommended: false, reason: null };
      if (brief?.characterMode === "lock_signature_outfit") {
        if (band === "core" && (slot === "identity_mutable" || slot === "ambiguous_accessory" || priorOutfit.has(key))) {
          return { recommended: true, reason: "inherent_character_trait" };
        }
      }
      if (slot === "identity_mutable") return { recommended: false, reason: null };
      if (slot === "ambiguous_accessory" && !priorLooks.has(key)) return { recommended: false, reason: null };
      if (band === "core") return { recommended: true, reason: "inherent_character_trait" };
      return { recommended: false, reason: null };
    }
    case "style":
      if (category === "artist") {
        return { recommended: true, reason: "style_artist_tag" };
      }
      return { recommended: false, reason: null };
    case "concept":
      if (band === "core" && category === "general" && slot !== "style_medium") {
        return { recommended: true, reason: "core_concept_trait" };
      }
      return { recommended: false, reason: null };
  }
}

const byCountThenTag = (a: { readonly count: number; readonly tag: string }, b: { readonly count: number; readonly tag: string }) =>
  b.count - a.count || (a.tag < b.tag ? -1 : a.tag > b.tag ? 1 : 0);

/**
 * 按共现率分层并依据 dataset.kind 生成触发词特征提纯建议；触发词与强 Booru 构图/背景/姿态标签始终受保护。
 */
export function distillTags({
  kind,
  total,
  entries,
  triggerWord = "",
  blacklist = [],
  categoryOf,
  brief = null,
  knowledge = null,
  characterPrior = null,
}: DistillOptions): DistillSummary {
  const safeTotal = Math.max(0, total);
  const trigger = triggerWord.trim();
  const normalizedTrigger = trigger ? normalizeTag(trigger) : "";
  const banned = new Set(blacklist.map((item) => item.trim()).filter(Boolean));
  const bannedNormalized = new Set(blacklist.map((item) => normalizeTag(item)).filter(Boolean));
  const priorLooks = normalizedSet(characterPrior?.looks);
  const priorOutfit = normalizedSet(characterPrior?.outfit);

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
    const known = resolveTagKnowledge(tag, knowledge);
    const slot = classifyTagSlot(tag, category, knowledge);
    const imageActionHint = known?.imageActionHint ?? null;
    const guard = protectedTrigger || imageActionHint === "exclude_image"
      ? null
      : resolveBiasGuard(kind, slot, category, ratio, tag);
    const decision = pruneDecision(
      kind,
      tag,
      category,
      band,
      protectedTrigger,
      slot,
      imageActionHint,
      brief,
      priorLooks,
      priorOutfit,
    );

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
      slot,
      biasGuard: guard?.guardReason ?? null,
      imageActionHint,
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
  options: {
    readonly kind: DatasetKind;
    readonly triggerWord?: string;
    readonly blacklist?: readonly string[];
    readonly brief?: TrainingBrief | null;
    readonly knowledge?: KnowledgeLookup | null;
    readonly characterPrior?: CharacterPriorProfile | null;
  },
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
    brief: options.brief,
    knowledge: options.knowledge,
    characterPrior: options.characterPrior,
  });
}

// ---- 四象限语义解耦与子阈值簇内一致性修复 ----

export interface CandidateScoreRow {
  readonly assetId: string;
  readonly scores: Readonly<Record<string, number>> | ReadonlyMap<string, number>;
  /** 该图当前生效/过阈值的标签；未提供时自动按 score >= threshold 判定。 */
  readonly activeTags?: readonly string[];
}

export interface SubThresholdRepairOptions {
  readonly clusterOf: ReadonlyMap<string, number | string> | Readonly<Record<string, number | string>>;
  readonly candidates: readonly CandidateScoreRow[];
  readonly threshold: number | ((tag: string) => number);
  readonly minSubThresholdScore?: number;
  readonly minClusterPresence?: number;
  readonly minClusterSize?: number;
  readonly knowledge?: KnowledgeLookup | null;
  readonly ignoreTags?: readonly string[];
}

export interface SubThresholdRepairItem {
  readonly tag: string;
  readonly clusterId: number | string;
  readonly clusterSize: number;
  readonly presentCount: number;
  readonly presentRatio: number;
  readonly threshold: number;
  readonly missedAssetIds: readonly string[];
  readonly scores: Readonly<Record<string, number>>;
  readonly meanMissedScore: number;
  readonly slot: LoraSlot | null;
}

function isReadonlyMap<K, V>(value: ReadonlyMap<K, V> | Readonly<Record<string, V>>): value is ReadonlyMap<K, V> {
  return value instanceof Map;
}

function iterScores(scores: Readonly<Record<string, number>> | ReadonlyMap<string, number>): Iterable<readonly [string, number]> {
  return isReadonlyMap(scores) ? scores.entries() : Object.entries(scores);
}

function lookupCluster(
  clusterOf: ReadonlyMap<string, number | string> | Readonly<Record<string, number | string>>,
  assetId: string,
): number | string | undefined {
  if (isReadonlyMap(clusterOf)) return clusterOf.get(assetId);
  return Object.hasOwn(clusterOf, assetId) ? clusterOf[assetId] : undefined;
}

/**
 * 子阈值簇内一致性修复：
 * 在同一 Atlas 簇内，当某标签在 >= minClusterPresence (默认 60%) 成员中已达阈值，
 * 而同簇其余成员在原始打标分数里落在 [minSubThresholdScore, threshold)（默认 [0.10, threshold)）时，
 * 返回精确的待补标资产清单，无需全局降阈值引入全库噪声。
 */
export function findSubThresholdRepairs({
  clusterOf,
  candidates,
  threshold,
  minSubThresholdScore = SUBTHRESHOLD_REPAIR_SCORE_FLOOR,
  minClusterPresence = SUBTHRESHOLD_REPAIR_CLUSTER_PRESENCE,
  minClusterSize = SUBTHRESHOLD_REPAIR_MIN_CLUSTER_SIZE,
  knowledge = null,
  ignoreTags = [],
}: SubThresholdRepairOptions): SubThresholdRepairItem[] {
  const ignored = normalizedSet(ignoreTags);
  const clusters = new Map<number | string, CandidateScoreRow[]>();

  for (const row of candidates) {
    const clusterId = lookupCluster(clusterOf, row.assetId);
    if (clusterId === undefined) continue;
    let bucket = clusters.get(clusterId);
    if (!bucket) {
      bucket = [];
      clusters.set(clusterId, bucket);
    }
    bucket.push(row);
  }

  const results: SubThresholdRepairItem[] = [];

  for (const [clusterId, members] of clusters) {
    if (members.length < minClusterSize) continue;

    // tagKey -> { displayTag, presentAssets, candidateScores }
    const stats = new Map<
      string,
      {
        display: string;
        present: Set<string>;
        subScores: Map<string, number>;
      }
    >();

    const ensureTag = (rawTag: string): { display: string; present: Set<string>; subScores: Map<string, number> } | null => {
      const display = rawTag.trim();
      const key = normalizeTag(display);
      if (!key || ignored.has(key)) return null;
      if (isWatermarkOrCreditTag(display) || isNoisyPlatformTag(display)) return null;
      const known = resolveTagKnowledge(display, knowledge);
      if (known?.imageActionHint === "exclude_image" || known?.loraSlot === "quality_noise_meta") return null;

      let entry = stats.get(key);
      if (!entry) {
        entry = { display, present: new Set<string>(), subScores: new Map<string, number>() };
        stats.set(key, entry);
      }
      return entry;
    };

    for (const member of members) {
      const hasExplicitActive = member.activeTags !== undefined;
      const activeNormalized = hasExplicitActive ? normalizedSet(member.activeTags) : null;

      if (member.activeTags) {
        for (const tag of member.activeTags) {
          const entry = ensureTag(tag);
          if (entry) entry.present.add(member.assetId);
        }
      }

      for (const [rawTag, rawScore] of iterScores(member.scores)) {
        if (typeof rawScore !== "number" || !Number.isFinite(rawScore) || rawScore <= 0) continue;
        const entry = ensureTag(rawTag);
        if (!entry) continue;
        const key = normalizeTag(rawTag);
        const tagThreshold = typeof threshold === "function" ? threshold(entry.display) : threshold;

        if (activeNormalized ? activeNormalized.has(key) : rawScore >= tagThreshold) {
          entry.present.add(member.assetId);
        } else if (rawScore >= minSubThresholdScore && rawScore < tagThreshold) {
          const prev = entry.subScores.get(member.assetId);
          if (prev === undefined || rawScore > prev) entry.subScores.set(member.assetId, rawScore);
        }
      }
    }

    for (const entry of stats.values()) {
      const presentCount = entry.present.size;
      const presentRatio = presentCount / members.length;
      if (presentRatio < minClusterPresence) continue;

      const missedEntries = [...entry.subScores.entries()]
        .filter(([assetId]) => !entry.present.has(assetId))
        .sort((a, b) => b[1] - a[1] || (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));

      if (!missedEntries.length) continue;

      const scoresRecord: Record<string, number> = {};
      let scoreSum = 0;
      for (const [assetId, score] of missedEntries) {
        scoresRecord[assetId] = score;
        scoreSum += score;
      }

      const tagThreshold = typeof threshold === "function" ? threshold(entry.display) : threshold;
      results.push({
        tag: entry.display,
        clusterId,
        clusterSize: members.length,
        presentCount,
        presentRatio,
        threshold: tagThreshold,
        missedAssetIds: missedEntries.map(([assetId]) => assetId),
        scores: scoresRecord,
        meanMissedScore: scoreSum / missedEntries.length,
        slot: classifyTagSlot(entry.display, undefined, knowledge),
      });
    }
  }

  results.sort(
    (a, b) =>
      b.missedAssetIds.length - a.missedAssetIds.length ||
      b.meanMissedScore - a.meanMissedScore ||
      (a.tag < b.tag ? -1 : a.tag > b.tag ? 1 : 0) ||
      String(a.clusterId).localeCompare(String(b.clusterId)),
  );
  return results;
}

export interface TriangulatedRecall {
  readonly subThresholdCount: number;
  readonly combinedRatio: number;
  readonly meanScore: number;
  readonly assetIds: readonly string[];
}

export interface SynonymSplitGroup {
  readonly canonical: string;
  readonly members: readonly { readonly tag: string; readonly count: number }[];
  readonly totalCount: number;
}

export interface ImplicationRedundancy {
  readonly parentTag: string;
  readonly parentCount: number;
  readonly impliedBy: readonly { readonly tag: string; readonly count: number }[];
  readonly maxChildCoverage: number;
}

export interface SemanticDistillTag {
  readonly tag: string;
  readonly count: number;
  readonly ratio: number;
  readonly category: TagCategory;
  readonly band: CooccurrenceBand;
  readonly slot: LoraSlot | null;
  readonly quadrant: SemanticQuadrant;
  readonly actionKind: SemanticActionKind;
  readonly autoChecked: boolean;
  readonly protectedTrigger: boolean;
  readonly blacklisted: boolean;
  readonly absorbReason?: AbsorbReason;
  readonly guardReason?: BiasGuardReason;
  readonly gapHint?: BiasGapHint;
  readonly hygieneReason?: HygieneReason;
  readonly targetTag?: string;
  readonly relatedTags?: readonly string[];
  readonly imageActionHint?: ImageActionHint;
  readonly triangulatedRecall?: TriangulatedRecall;
  readonly repairs?: readonly SubThresholdRepairItem[];
}

export interface SemanticDistillOptions extends DistillOptions {
  /** 资产归属簇映射，与 candidateScores 联合启用子阈值一致性修复。 */
  readonly clusterOf?: ReadonlyMap<string, number | string> | Readonly<Record<string, number | string>> | null;
  /** 每张图的原始打标分数（0.01..1.0），用于先验三角补全和簇内子阈值修复。 */
  readonly candidateScores?: readonly CandidateScoreRow[] | null;
  /** 生效打标阈值（默认 0.35）。 */
  readonly activeThreshold?: number | ((tag: string) => number);
  /** 数据集是否存在 >75 CLIP token 截断压力（开启后冗余 implication 默认勾选裁剪）。 */
  readonly overTokenBudget?: boolean;
}

export interface SemanticDistillSummary {
  readonly kind: DatasetKind;
  readonly total: number;
  readonly quadrants: Readonly<Record<SemanticQuadrant, readonly SemanticDistillTag[]>>;
  readonly protectedTriggerTags: readonly SemanticDistillTag[];
  /** 严格独立的图片级排除建议（chibi / 4koma / comic / sketch / monochrome 等）。 */
  readonly imageExclusions: readonly SemanticDistillTag[];
  /** 标签级卫生建议（别名替换、近义词合并、冗余蕴含裁剪、水印/元噪声移除）。 */
  readonly tagHygiene: readonly SemanticDistillTag[];
  readonly subThresholdRepairs: readonly SubThresholdRepairItem[];
  readonly synonymGroups: readonly SynonymSplitGroup[];
  readonly implicationRedundancies: readonly ImplicationRedundancy[];
  readonly counts: {
    readonly absorb: number;
    readonly bias_guard: number;
    readonly variable_repair: number;
    readonly hygiene: number;
    readonly imageExclusions: number;
    readonly tagHygiene: number;
    readonly subThresholdRepairs: number;
  };
}

interface NormalizedEntry {
  readonly key: string;
  readonly tag: string;
  readonly count: number;
  readonly ratio: number;
  readonly category: TagCategory;
  readonly band: CooccurrenceBand;
  readonly protectedTrigger: boolean;
  readonly blacklisted: boolean;
  readonly known: TagKnowledge | undefined;
  readonly slot: LoraSlot | null;
}

function computeTriangulatedRecall(
  tagKey: string,
  displayTag: string,
  aboveCount: number,
  total: number,
  candidates: readonly CandidateScoreRow[] | null | undefined,
  threshold: number | ((tag: string) => number),
): TriangulatedRecall | null {
  if (!candidates?.length || total <= 0) return null;
  const tagThreshold = typeof threshold === "function" ? threshold(displayTag) : threshold;
  const hitAssets: string[] = [];
  let scoreSum = 0;

  for (const row of candidates) {
    const activeSet = row.activeTags ? normalizedSet(row.activeTags) : null;
    if (activeSet?.has(tagKey)) continue;

    let bestSubScore = 0;
    let reachedAbove = false;
    for (const [rawTag, rawScore] of iterScores(row.scores)) {
      if (normalizeTag(rawTag) !== tagKey) continue;
      if (typeof rawScore !== "number" || !Number.isFinite(rawScore)) continue;
      if (rawScore >= tagThreshold) {
        reachedAbove = true;
        break;
      }
      if (rawScore >= TRIANGULATED_MISS_SCORE_FLOOR && rawScore > bestSubScore) {
        bestSubScore = rawScore;
      }
    }
    if (!reachedAbove && bestSubScore >= TRIANGULATED_MISS_SCORE_FLOOR) {
      hitAssets.push(row.assetId);
      scoreSum += bestSubScore;
    }
  }

  if (!hitAssets.length) return null;
  const subRatio = hitAssets.length / total;
  const combinedRatio = Math.min(1, (aboveCount + hitAssets.length) / total);
  if (combinedRatio < 0.3 && subRatio < 0.15) return null;

  hitAssets.sort();
  return {
    subThresholdCount: hitAssets.length,
    combinedRatio,
    meanScore: scoreSum / hitAssets.length,
    assetIds: hitAssets,
  };
}

/**
 * 强 Booru 四象限语义解耦引擎：
 * 1. absorb（吸收进触发词）
 * 2. bias_guard（构图/背景/姿态/画风内容纠缠防护，永远不自动勾选删除）
 * 3. variable_repair（可变特征与子阈值簇内一致性修复）
 * 4. hygiene（严格区分标签级卫生与反模式整图排除）
 */
export function distillSemanticTags({
  kind,
  total,
  entries,
  triggerWord = "",
  blacklist = [],
  categoryOf,
  brief = null,
  knowledge = null,
  characterPrior = null,
  clusterOf = null,
  candidateScores = null,
  activeThreshold = 0.35,
  overTokenBudget = false,
}: SemanticDistillOptions): SemanticDistillSummary {
  const safeTotal = Math.max(0, total);
  const trigger = triggerWord.trim();
  const normalizedTrigger = trigger ? normalizeTag(trigger) : "";
  const banned = new Set(blacklist.map((item) => item.trim()).filter(Boolean));
  const bannedNormalized = new Set(blacklist.map((item) => normalizeTag(item)).filter(Boolean));

  const targetCharKeys = new Set(
    (brief?.targetEntities ?? [])
      .filter((entity) => entity.kind === "character")
      .map((entity) => normalizeTag(entity.canonicalTag))
      .filter(Boolean),
  );
  const targetArtistKeys = new Set(
    (brief?.targetEntities ?? [])
      .filter((entity) => entity.kind === "artist")
      .map((entity) => normalizeTag(entity.canonicalTag))
      .filter(Boolean),
  );
  const priorLooks = normalizedSet(characterPrior?.looks);
  const priorOutfit = normalizedSet(characterPrior?.outfit);
  const characterMode = brief?.characterMode ?? "body_only";
  const styleMode = brief?.styleMode ?? "absorb_medium";

  // 1. 规范化输入条目（按 normalizeTag 去重合并最高计数）
  const entryMap = new Map<string, NormalizedEntry>();
  for (const raw of entries) {
    const tag = raw.tag.trim();
    const key = normalizeTag(tag);
    if (!tag || !key) continue;
    const prev = entryMap.get(key);
    const count = prev ? Math.max(prev.count, raw.count) : raw.count;
    const category = raw.category ?? (categoryOf ? tagCategory(tag, categoryOf) : FALLBACK_CATEGORY);
    const known = resolveTagKnowledge(tag, knowledge);
    const slot = classifyTagSlot(tag, category, knowledge);
    const ratio = safeTotal > 0 ? Math.min(1, Math.max(0, count / safeTotal)) : 0;
    const protectedTrigger = Boolean(
      trigger && (tag === trigger || (normalizedTrigger && key === normalizedTrigger)),
    );
    const blacklisted = banned.has(tag) || bannedNormalized.has(key);

    entryMap.set(key, {
      key,
      tag: prev && prev.count >= raw.count ? prev.tag : tag,
      count,
      ratio,
      category,
      band: cooccurrenceBand(count, safeTotal),
      protectedTrigger,
      blacklisted,
      known,
      slot,
    });
  }

  // 2. 子阈值簇内一致性修复
  const subThresholdRepairs =
    clusterOf && candidateScores?.length
      ? findSubThresholdRepairs({
          clusterOf,
          candidates: candidateScores,
          threshold: activeThreshold,
          knowledge,
          ignoreTags: [...blacklist, ...(trigger ? [trigger] : [])],
        })
      : [];

  const repairsByTag = new Map<string, SubThresholdRepairItem[]>();
  for (const repair of subThresholdRepairs) {
    const key = normalizeTag(repair.tag);
    let list = repairsByTag.get(key);
    if (!list) {
      list = [];
      repairsByTag.set(key, list);
    }
    list.push(repair);
  }

  // 3. 检测数据集内共现的近义词分裂组（nearSynonyms）
  const synonymAdjacency = new Map<string, Set<string>>();
  for (const item of entryMap.values()) {
    if (item.protectedTrigger || item.known?.imageActionHint === "exclude_image") continue;
    for (const syn of item.known?.nearSynonyms ?? []) {
      const synKey = normalizeTag(syn);
      if (!synKey || synKey === item.key || !entryMap.has(synKey)) continue;
      const neighbor = entryMap.get(synKey)!;
      if (neighbor.protectedTrigger || neighbor.known?.imageActionHint === "exclude_image") continue;
      if (!synonymAdjacency.has(item.key)) synonymAdjacency.set(item.key, new Set());
      if (!synonymAdjacency.has(synKey)) synonymAdjacency.set(synKey, new Set());
      synonymAdjacency.get(item.key)!.add(synKey);
      synonymAdjacency.get(synKey)!.add(item.key);
    }
  }

  const synonymGroups: SynonymSplitGroup[] = [];
  const secondarySynonymTarget = new Map<string, { canonical: string; peers: string[] }>();
  const visitedSyn = new Set<string>();
  for (const startKey of synonymAdjacency.keys()) {
    if (visitedSyn.has(startKey)) continue;
    const component: string[] = [];
    const queue = [startKey];
    visitedSyn.add(startKey);
    while (queue.length) {
      const cur = queue.shift()!;
      component.push(cur);
      for (const next of synonymAdjacency.get(cur) ?? []) {
        if (!visitedSyn.has(next)) {
          visitedSyn.add(next);
          queue.push(next);
        }
      }
    }
    if (component.length < 2) continue;
    const members = component
      .map((k) => entryMap.get(k)!)
      .sort(byCountThenTag);
    const dominant = members[0]!;
    synonymGroups.push({
      canonical: dominant.tag,
      members: members.map((m) => ({ tag: m.tag, count: m.count })),
      totalCount: members.reduce((sum, m) => sum + m.count, 0),
    });
    for (let i = 1; i < members.length; i += 1) {
      const member = members[i]!;
      secondarySynonymTarget.set(member.key, {
        canonical: dominant.tag,
        peers: members.filter((m) => m.key !== member.key).map((m) => m.tag),
      });
    }
  }
  synonymGroups.sort((a, b) => b.totalCount - a.totalCount || a.canonical.localeCompare(b.canonical));

  // 4. 检测冗余 implication 父标签（子标签已覆盖 >= 50% 父标签出现次数）
  const impliedParents = new Map<string, { tag: string; count: number }[]>();
  for (const item of entryMap.values()) {
    if (item.protectedTrigger || item.known?.imageActionHint === "exclude_image") continue;
    for (const parent of item.known?.implies ?? []) {
      const parentKey = normalizeTag(parent);
      if (!parentKey || parentKey === item.key || !entryMap.has(parentKey)) continue;
      let children = impliedParents.get(parentKey);
      if (!children) {
        children = [];
        impliedParents.set(parentKey, children);
      }
      children.push({ tag: item.tag, count: item.count });
    }
  }

  const implicationRedundancies: ImplicationRedundancy[] = [];
  const redundantParentMap = new Map<string, ImplicationRedundancy>();
  for (const [parentKey, children] of impliedParents) {
    const parent = entryMap.get(parentKey)!;
    if (parent.protectedTrigger || parent.known?.imageActionHint === "exclude_image") continue;
    if (parent.slot && BIAS_PROTECTED_SLOTS.has(parent.slot)) continue;
    const sortedChildren = [...children].sort(byCountThenTag);
    const maxChildCount = sortedChildren[0]?.count ?? 0;
    const coverage = parent.count > 0 ? Math.min(1, maxChildCount / parent.count) : 0;
    if (coverage < 0.5) continue;
    const redundancy: ImplicationRedundancy = {
      parentTag: parent.tag,
      parentCount: parent.count,
      impliedBy: sortedChildren,
      maxChildCoverage: coverage,
    };
    implicationRedundancies.push(redundancy);
    redundantParentMap.set(parentKey, redundancy);
  }
  implicationRedundancies.sort(
    (a, b) => b.parentCount - a.parentCount || a.parentTag.localeCompare(b.parentTag),
  );

  // 5. 四象限分拣
  const quadrants: Record<SemanticQuadrant, SemanticDistillTag[]> = {
    absorb: [],
    bias_guard: [],
    variable_repair: [],
    hygiene: [],
  };
  const protectedTriggerTags: SemanticDistillTag[] = [];
  const handledPriorLookKeys = new Set<string>();

  for (const item of entryMap.values()) {
    if (item.protectedTrigger) {
      protectedTriggerTags.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "variable_repair",
        actionKind: "keep",
        autoChecked: false,
        protectedTrigger: true,
        blacklisted: item.blacklisted,
      });
      continue;
    }

    // 5a. 反模式标签永远进入 Hygiene 且严格标记为 exclude_images（绝不可删标签！）
    if (item.known?.imageActionHint === "exclude_image") {
      quadrants.hygiene.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "hygiene",
        actionKind: "exclude_images",
        autoChecked: false,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        hygieneReason: "anti_pattern_image",
        imageActionHint: "exclude_image",
        ...(item.known.aliasOf ? { targetTag: item.known.aliasOf } : {}),
      });
      continue;
    }

    // 5b. 废弃别名 / 水印 / 平台元噪声 → Hygiene（标签级）
    if (item.known?.aliasOf && normalizeTag(item.known.aliasOf) !== item.key) {
      quadrants.hygiene.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "hygiene",
        actionKind: "replace_alias",
        autoChecked: true,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        hygieneReason: "deprecated_alias",
        targetTag: item.known.aliasOf,
      });
      continue;
    }

    if (isWatermarkOrCreditTag(item.tag)) {
      quadrants.hygiene.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "hygiene",
        actionKind: "remove_tag",
        autoChecked: true,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        hygieneReason: "watermark_credit",
      });
      continue;
    }

    if (isNoisyPlatformTag(item.tag) || item.category === "meta" || item.slot === "quality_noise_meta") {
      quadrants.hygiene.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "hygiene",
        actionKind: "remove_tag",
        autoChecked: true,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        hygieneReason: "noisy_meta",
      });
      continue;
    }

    // 5c. 偏置防护（Bias Guard，永远受保护、绝不自动勾选删除）
    const guard = resolveBiasGuard(kind, item.slot, item.category, item.ratio, item.tag);
    if (guard) {
      quadrants.bias_guard.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "bias_guard",
        actionKind: "keep_and_balance",
        autoChecked: false,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        guardReason: guard.guardReason,
        gapHint: guard.gapHint,
      });
      continue;
    }

    // 5d. 近义词分裂的次要写法 → Hygiene 合并建议
    const synSplit = secondarySynonymTarget.get(item.key);
    if (synSplit) {
      quadrants.hygiene.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "hygiene",
        actionKind: "merge_synonyms",
        autoChecked: true,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        hygieneReason: "near_synonym_split",
        targetTag: synSplit.canonical,
        relatedTags: synSplit.peers,
      });
      continue;
    }

    // 5e. Absorb（吸收进触发词）
    let absorbReason: AbsorbReason | null = null;
    let triangulated: TriangulatedRecall | null = null;

    if (kind === "character") {
      const isPriorLook = priorLooks.has(item.key);
      if (isPriorLook) handledPriorLookKeys.add(item.key);

      if (item.category === "character" || targetCharKeys.has(item.key)) {
        if (item.ratio >= CHARACTER_PRIOR_LOOKS_THRESHOLD || targetCharKeys.has(item.key)) {
          absorbReason = "character_name_tag";
        }
      } else if (isPriorLook && item.ratio >= CHARACTER_PRIOR_LOOKS_THRESHOLD) {
        absorbReason = "character_prior_looks";
      } else if (isPriorLook) {
        triangulated = computeTriangulatedRecall(
          item.key,
          item.tag,
          item.count,
          safeTotal,
          candidateScores,
          activeThreshold,
        );
        if (triangulated) absorbReason = "triangulated_prior_miss";
      } else if (item.slot === "identity_permanent" && item.ratio >= CHARACTER_PERMANENT_ABSORB_THRESHOLD) {
        absorbReason = "identity_permanent_core";
      } else if (
        characterMode === "lock_signature_outfit" &&
        (item.slot === "identity_mutable" || item.slot === "ambiguous_accessory" || priorOutfit.has(item.key)) &&
        item.ratio >= (priorOutfit.has(item.key) ? 0.65 : CHARACTER_LOCKED_OUTFIT_THRESHOLD)
      ) {
        absorbReason = "locked_signature_outfit";
      } else if (item.slot === null && item.category === "general" && item.band === "core") {
        absorbReason = "identity_permanent_core";
      }
    } else if (kind === "style") {
      if (item.category === "artist" || targetArtistKeys.has(item.key)) {
        absorbReason = "style_artist_tag";
      } else if (
        styleMode !== "keep_medium" &&
        item.slot === "style_medium" &&
        item.ratio >= STYLE_MEDIUM_ABSORB_THRESHOLD
      ) {
        absorbReason = "style_medium_core";
      }
    } else if (kind === "concept") {
      if (
        item.band === "core" &&
        item.category === "general" &&
        item.slot !== "style_medium" &&
        !(item.slot && BIAS_PROTECTED_SLOTS.has(item.slot))
      ) {
        absorbReason = "core_concept_trait";
      }
    }

    if (absorbReason) {
      quadrants.absorb.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "absorb",
        actionKind: "remove_tag",
        autoChecked: true,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        absorbReason,
        ...(triangulated ? { triangulatedRecall: triangulated } : {}),
      });
      continue;
    }

    // 5f. 冗余 implication 父标签 → Hygiene 裁剪建议
    const redundancy = redundantParentMap.get(item.key);
    if (redundancy) {
      quadrants.hygiene.push({
        tag: item.tag,
        count: item.count,
        ratio: item.ratio,
        category: item.category,
        band: item.band,
        slot: item.slot,
        quadrant: "hygiene",
        actionKind: "trim_implication",
        autoChecked: overTokenBudget,
        protectedTrigger: false,
        blacklisted: item.blacklisted,
        hygieneReason: "redundant_implication",
        relatedTags: redundancy.impliedBy.map((child) => child.tag),
      });
      continue;
    }

    // 5g. 其余进入 Variable & Repair 象限
    const repairs = repairsByTag.get(item.key);
    quadrants.variable_repair.push({
      tag: item.tag,
      count: item.count,
      ratio: item.ratio,
      category: item.category,
      band: item.band,
      slot: item.slot,
      quadrant: "variable_repair",
      actionKind: repairs?.length ? "repair_subthreshold" : "keep",
      autoChecked: false,
      protectedTrigger: false,
      blacklisted: item.blacklisted,
      ...(repairs?.length ? { repairs } : {}),
    });
  }

  // 6. 检查完全未过阈值（entries 中计数为 0）的 characterPrior.looks 三角漏标
  if (kind === "character" && characterPrior?.looks.length && candidateScores?.length && safeTotal > 0) {
    for (const rawLook of characterPrior.looks) {
      const look = rawLook.trim();
      const key = normalizeTag(look);
      if (!look || !key || handledPriorLookKeys.has(key) || (normalizedTrigger && key === normalizedTrigger)) continue;
      handledPriorLookKeys.add(key);

      const triangulated = computeTriangulatedRecall(
        key,
        look,
        0,
        safeTotal,
        candidateScores,
        activeThreshold,
      );
      if (!triangulated) continue;

      const blacklisted = banned.has(look) || bannedNormalized.has(key);
      quadrants.absorb.push({
        tag: look,
        count: 0,
        ratio: 0,
        category: "general",
        band: "tail",
        slot: classifyTagSlot(look, "general", knowledge) ?? "identity_permanent",
        quadrant: "absorb",
        actionKind: "remove_tag",
        autoChecked: false,
        protectedTrigger: false,
        blacklisted,
        absorbReason: "triangulated_prior_miss",
        triangulatedRecall: triangulated,
      });
    }
  }

  quadrants.absorb.sort(byCountThenTag);
  quadrants.bias_guard.sort(byCountThenTag);
  quadrants.variable_repair.sort(
    (a, b) =>
      (b.repairs?.length ?? 0) - (a.repairs?.length ?? 0) || byCountThenTag(a, b),
  );
  quadrants.hygiene.sort(
    (a, b) =>
      Number(b.actionKind === "exclude_images") - Number(a.actionKind === "exclude_images") ||
      byCountThenTag(a, b),
  );

  const imageExclusions = quadrants.hygiene.filter((item) => item.actionKind === "exclude_images");
  const tagHygiene = quadrants.hygiene.filter((item) => item.actionKind !== "exclude_images");

  return {
    kind,
    total: safeTotal,
    quadrants,
    protectedTriggerTags,
    imageExclusions,
    tagHygiene,
    subThresholdRepairs,
    synonymGroups,
    implicationRedundancies,
    counts: {
      absorb: quadrants.absorb.length,
      bias_guard: quadrants.bias_guard.length,
      variable_repair: quadrants.variable_repair.length,
      hygiene: quadrants.hygiene.length,
      imageExclusions: imageExclusions.length,
      tagHygiene: tagHygiene.length,
      subThresholdRepairs: subThresholdRepairs.length,
    },
  };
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
