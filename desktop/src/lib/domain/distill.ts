import type { DatasetKind } from "#lib/api/queries/datasets.ts";

import {
  FALLBACK_CATEGORY,
  normalizeTag,
  tagCategory,
  type CategoryLookup,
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

export type CaptionStyle = "booru_tags" | "natural_language" | "mixed" | "empty";

export type CooccurrenceBand = "core" | "variable" | "mid" | "tail";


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


export interface DistillOptions {
  readonly kind: DatasetKind;
  readonly total: number;
  readonly entries: readonly DistillInputTag[];
  readonly captions?: readonly string[] | null;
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

const CJK_PROSE_PUNCT_RE = /[。！？]/;
const CJK_LONG_RUN_RE = /[\u3040-\u30ff\u3400-\u9fff\uf900-\ufaff]{12,}/;
const SENTENCE_BREAK_RE = /[.!?]\s+\S/;
const MULTIWORD_SENTENCE_END_RE = /(?:^|\s)[a-zA-Z]{2,}\s+[a-zA-Z]{2,}[^,，\n]*[.!?]$/;

function isNaturalLanguageCaption(raw: string): boolean {
  const text = raw.trim();
  if (!text) return false;
  if (CJK_PROSE_PUNCT_RE.test(text)) return true;

  const segments = text
    .split(/[,，\n]+/)
    .map((segment) => segment.trim())
    .filter(Boolean);
  if (!segments.length) return false;
  if (segments.some((segment) => CJK_LONG_RUN_RE.test(segment))) return true;

  let totalWords = 0;
  let maxWords = 0;
  let shortBooruSegments = 0;
  for (const segment of segments) {
    const words = segment.split(/\s+/).filter(Boolean).length;
    totalWords += words;
    if (words > maxWords) maxWords = words;
    if (words <= 4 && !/[.!?。！？]$/.test(segment) && !SENTENCE_BREAK_RE.test(segment)) {
      shortBooruSegments += 1;
    }
  }

  const avgWords = totalWords / segments.length;
  const shortBooruRatio = shortBooruSegments / segments.length;
  const hasSentencePunct = SENTENCE_BREAK_RE.test(text) || MULTIWORD_SENTENCE_END_RE.test(text);

  if (avgWords >= 6) return true;
  if (hasSentencePunct && (avgWords >= 4 || maxWords >= 6 || segments.length <= 3)) return true;
  if (maxWords >= 8 && shortBooruRatio < 0.5) return true;
  return false;
}

/**
 * 识别数据集标注风格（Booru 短标签 / 自然语言长句 / 混合 / 空）：
 * 当自然语言比例 >= 70% 时返回 `"natural_language"`，用于降级关闭 Booru 词频解耦误报。
 */
export function detectCaptionStyle(captions: readonly string[]): CaptionStyle {
  let nonEmpty = 0;
  let nlCount = 0;
  for (const raw of captions) {
    if (!raw || !raw.trim()) continue;
    nonEmpty += 1;
    if (isNaturalLanguageCaption(raw)) nlCount += 1;
  }
  if (nonEmpty === 0) return "empty";
  const nlRatio = nlCount / nonEmpty;
  if (nlRatio >= 0.7) return "natural_language";
  if (nlRatio <= 0.2) return "booru_tags";
  return "mixed";
}

function resolveDistillCaptionStyle(
  captions: readonly string[] | null | undefined,
  entries: readonly DistillInputTag[],
): CaptionStyle {
  if (captions !== undefined && captions !== null) {
    return detectCaptionStyle(captions);
  }
  if (!entries.length) return "empty";
  return detectCaptionStyle(entries.map((entry) => entry.tag));
}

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

const byCountThenTag = (a: { readonly count: number; readonly tag: string }, b: { readonly count: number; readonly tag: string }) =>
  b.count - a.count || (a.tag < b.tag ? -1 : a.tag > b.tag ? 1 : 0);

// ---- 四象限语义解耦与子阈值簇内一致性修复 ----

export interface CandidateEvidence {
  readonly tag: string;
  readonly score: number;
  readonly threshold: number;
}

/** 同一标签任一模型过线即不算漏标；都未过线时保留最高分及其自身的阈值。 */
export function recordCandidateEvidence(
  evidence: Map<string, CandidateEvidence>,
  key: string,
  tag: string,
  score: number,
  threshold: number,
) {
  const prev = evidence.get(key);
  if (prev && prev.score >= prev.threshold) return;
  if (prev && score < threshold) {
    // 同分时保留更接近达标的一项，避免模型顺序改变高置信预选。
    if (score < prev.score || (score === prev.score && threshold >= prev.threshold)) return;
  }
  evidence.set(key, { tag, score, threshold });
}

export interface CandidateScoreRow {
  readonly assetId: string;
  readonly scores: Readonly<Record<string, number>> | ReadonlyMap<string, number>;
  /** 按规范化标签配对的分数和门槛；scores 仍为导出体检所需的原始最高分。 */
  readonly evidence?: ReadonlyMap<string, CandidateEvidence>;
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
  /** 所有漏标候选使用相同门槛时给出该值，否则逐图查看 thresholds。 */
  readonly threshold: number | null;
  readonly thresholds: Readonly<Record<string, number>>;
  readonly missedAssetIds: readonly string[];
  readonly scores: Readonly<Record<string, number>>;
  readonly meanMissedScore: number;
  readonly slot: LoraSlot | null;
}

function isReadonlyMap<K, V>(value: ReadonlyMap<K, V> | Readonly<Record<string, V>>): value is ReadonlyMap<K, V> {
  return value instanceof Map;
}

function candidateEvidence(
  row: CandidateScoreRow,
  threshold: number | ((tag: string) => number),
): ReadonlyMap<string, CandidateEvidence> {
  if (row.evidence) return row.evidence;
  const evidence = new Map<string, CandidateEvidence>();
  const scores = isReadonlyMap(row.scores) ? row.scores : Object.entries(row.scores);
  for (const [tag, score] of scores) {
    if (!Number.isFinite(score) || score <= 0) continue;
    const cutoff = typeof threshold === "function" ? threshold(tag) : threshold;
    recordCandidateEvidence(evidence, normalizeTag(tag), tag, score, cutoff);
  }
  return evidence;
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
        subScores: Map<string, CandidateEvidence>;
      }
    >();

    const ensureTag = (rawTag: string) => {
      const display = rawTag.trim();
      const key = normalizeTag(display);
      if (!key || ignored.has(key)) return null;
      if (isWatermarkOrCreditTag(display) || isNoisyPlatformTag(display)) return null;
      const known = resolveTagKnowledge(display, knowledge);
      if (known?.imageActionHint === "exclude_image" || known?.loraSlot === "quality_noise_meta") return null;

      let entry = stats.get(key);
      if (!entry) {
        entry = { display, present: new Set<string>(), subScores: new Map<string, CandidateEvidence>() };
        stats.set(key, entry);
      }
      return entry;
    };

    for (const member of members) {
      if (member.activeTags) {
        for (const tag of member.activeTags) {
          const entry = ensureTag(tag);
          if (entry) entry.present.add(member.assetId);
        }
      }

      for (const evidence of candidateEvidence(member, threshold).values()) {
        const entry = ensureTag(evidence.tag);
        if (!entry || entry.present.has(member.assetId)) continue;
        if (evidence.score >= evidence.threshold) {
          // 有实际 caption 时，过线但被移除的标签既不计入覆盖，也不是漏标。
          if (member.activeTags === undefined) entry.present.add(member.assetId);
        } else if (evidence.score >= minSubThresholdScore) {
          entry.subScores.set(member.assetId, evidence);
        }
      }
    }

    for (const entry of stats.values()) {
      const presentCount = entry.present.size;
      const presentRatio = presentCount / members.length;
      if (presentRatio < minClusterPresence) continue;

      const missedEntries = [...entry.subScores.entries()]
        .filter(([assetId]) => !entry.present.has(assetId))
        .sort((a, b) => b[1].score - a[1].score || (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));

      if (!missedEntries.length) continue;

      const scoresRecord: Record<string, number> = {};
      const thresholds: Record<string, number> = {};
      let scoreSum = 0;
      let tagThreshold: number | null = missedEntries[0]![1].threshold;
      for (const [assetId, evidence] of missedEntries) {
        scoresRecord[assetId] = evidence.score;
        thresholds[assetId] = evidence.threshold;
        if (evidence.threshold !== tagThreshold) tagThreshold = null;
        scoreSum += evidence.score;
      }
      results.push({
        tag: entry.display,
        clusterId,
        clusterSize: members.length,
        presentCount,
        presentRatio,
        threshold: tagThreshold,
        thresholds,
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

export type KeepForPromptBucket = "outfit_accessory" | "pose_expression" | "framing_bg" | "other";

export interface CreatorKeepForPromptItem {
  readonly item: SemanticDistillTag;
  readonly bucket: KeepForPromptBucket;
}

export type CreatorInterferenceKind = "antipattern" | "singleton_noise";

export interface CreatorInterferenceItem {
  readonly item: SemanticDistillTag;
  readonly kind: CreatorInterferenceKind;
}

export interface CreatorDistillGroups {
  /** 建议融入触发词（从 .txt 剥离）的标签。 */
  readonly bindToTrigger: readonly SemanticDistillTag[];
  /** 建议保留用于提示词控制的标签（按创作者直觉分桶）。 */
  readonly keepForPrompt: readonly CreatorKeepForPromptItem[];
  /** 按桶聚合的保留标签，便于 UI 直接渲染 4 个子分组。 */
  readonly keepForPromptByBucket: Readonly<Record<KeepForPromptBucket, readonly SemanticDistillTag[]>>;
  /** 干扰项：反模式整图排除（antipattern）+ 单张极稀噪声标签（singleton_noise）。 */
  readonly interference: readonly CreatorInterferenceItem[];
  readonly counts: {
    readonly bindToTrigger: number;
    readonly keepForPrompt: number;
    readonly interference: number;
    readonly antipattern: number;
    readonly singletonNoise: number;
  };
}

export function classifyKeepForPromptBucket(item: Pick<SemanticDistillTag, "slot">): KeepForPromptBucket {
  if (item.slot === "identity_mutable" || item.slot === "ambiguous_accessory") return "outfit_accessory";
  if (item.slot === "expression_pose") return "pose_expression";
  if (item.slot === "scene_composition" || item.slot === "environment_lighting") return "framing_bg";
  return "other";
}

export interface SemanticDistillSummary {
  readonly kind: DatasetKind;
  readonly total: number;
  readonly captionStyle: CaptionStyle;
  readonly naturalLanguageMode: boolean;
  readonly quadrants: Readonly<Record<SemanticQuadrant, readonly SemanticDistillTag[]>>;
  readonly creatorGroups: CreatorDistillGroups;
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

export type DistillReport = SemanticDistillSummary;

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
  aboveCount: number,
  total: number,
  candidates: readonly CandidateScoreRow[] | null | undefined,
  threshold: number | ((tag: string) => number),
): TriangulatedRecall | null {
  if (!candidates?.length || total <= 0) return null;
  const hitAssets: string[] = [];
  let scoreSum = 0;

  for (const row of candidates) {
    const activeSet = row.activeTags ? normalizedSet(row.activeTags) : null;
    if (activeSet?.has(tagKey)) continue;

    const evidence = candidateEvidence(row, threshold).get(tagKey);
    if (!evidence || evidence.score >= evidence.threshold || evidence.score < TRIANGULATED_MISS_SCORE_FLOOR) continue;
    hitAssets.push(row.assetId);
    scoreSum += evidence.score;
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
  captions,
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
  const captionStyle = resolveDistillCaptionStyle(captions, entries);
  const naturalLanguageMode = captionStyle === "natural_language";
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
  const conceptCoreKeys = new Set<string>([
    ...normalizedSet(brief?.conceptCoreTags),
    ...(brief?.targetEntities ?? [])
      .filter((entity) => entity.kind === "concept")
      .map((entity) => normalizeTag(entity.canonicalTag))
      .filter(Boolean),
  ]);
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

  // 1b. 自然语言模式：优雅降级，关闭 Booru 词频解耦与标签偏置误报
  if (naturalLanguageMode) {
    const emptyQuadrants: Record<SemanticQuadrant, SemanticDistillTag[]> = {
      absorb: [],
      bias_guard: [],
      variable_repair: [],
      hygiene: [],
    };
    const nlProtected: SemanticDistillTag[] = [];
    const nlExclusions: SemanticDistillTag[] = [];
    for (const item of entryMap.values()) {
      if (item.protectedTrigger) {
        nlProtected.push({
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
      } else if (item.known?.imageActionHint === "exclude_image") {
        const excl: SemanticDistillTag = {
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
        };
        emptyQuadrants.hygiene.push(excl);
        nlExclusions.push(excl);
      }
    }
    nlExclusions.sort(byCountThenTag);
    emptyQuadrants.hygiene.sort(byCountThenTag);
    const nlInterference: CreatorInterferenceItem[] = nlExclusions.map((item) => ({
      item,
      kind: "antipattern",
    }));
    return {
      kind,
      total: safeTotal,
      captionStyle,
      naturalLanguageMode: true,
      quadrants: emptyQuadrants,
      creatorGroups: {
        bindToTrigger: [],
        keepForPrompt: [],
        keepForPromptByBucket: {
          outfit_accessory: [],
          pose_expression: [],
          framing_bg: [],
          other: [],
        },
        interference: nlInterference,
        counts: {
          bindToTrigger: 0,
          keepForPrompt: 0,
          interference: nlInterference.length,
          antipattern: nlInterference.length,
          singletonNoise: 0,
        },
      },
      protectedTriggerTags: nlProtected,
      imageExclusions: nlExclusions,
      tagHygiene: [],
      subThresholdRepairs: [],
      synonymGroups: [],
      implicationRedundancies: [],
      counts: {
        absorb: 0,
        bias_guard: 0,
        variable_repair: 0,
        hygiene: emptyQuadrants.hygiene.length,
        imageExclusions: nlExclusions.length,
        tagHygiene: 0,
        subThresholdRepairs: 0,
      },
    };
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

    // 5c. 偏置防护（Bias Guard，永远受保护、绝不自动勾选删除；若在 concept 模式被显式声明为核心概念词则跳过）
    const isExplicitConceptCore = kind === "concept" && conceptCoreKeys.has(item.key);
    const guard = isExplicitConceptCore
      ? null
      : resolveBiasGuard(kind, item.slot, item.category, item.ratio, item.tag);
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
      if (isExplicitConceptCore) {
        absorbReason = "core_concept_trait";
      } else if (
        item.band === "core" &&
        item.category === "general" &&
        item.slot !== null &&
        item.slot !== "style_medium" &&
        !BIAS_PROTECTED_SLOTS.has(item.slot)
      ) {
        // 频率不能证明未知标签属于概念。显式核心词优先，服装模式只补充服饰。
        const outfit = item.slot === "identity_mutable" || item.slot === "ambiguous_accessory";
        if (!brief || (item.slot !== "identity_permanent" &&
            (brief.conceptMode === "outfit_item" ? outfit : conceptCoreKeys.size === 0))) {
          absorbReason = "core_concept_trait";
        }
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

  // 7. 创作者三分组投影（bindToTrigger / keepForPrompt / interference）
  const singletonNoise: SemanticDistillTag[] = [];
  const keepVariable: SemanticDistillTag[] = [];
  for (const item of quadrants.variable_repair) {
    if (safeTotal >= 5 && item.count <= 1 && !(item.repairs?.length)) {
      singletonNoise.push(item);
    } else {
      keepVariable.push(item);
    }
  }
  singletonNoise.sort(byCountThenTag);

  const keepForPromptByBucket: Record<KeepForPromptBucket, SemanticDistillTag[]> = {
    outfit_accessory: [],
    pose_expression: [],
    framing_bg: [],
    other: [],
  };
  const keepForPrompt: CreatorKeepForPromptItem[] = [];
  for (const item of [...quadrants.bias_guard, ...keepVariable]) {
    const bucket = classifyKeepForPromptBucket(item);
    keepForPromptByBucket[bucket].push(item);
    keepForPrompt.push({ item, bucket });
  }
  keepForPromptByBucket.outfit_accessory.sort(byCountThenTag);
  keepForPromptByBucket.pose_expression.sort(byCountThenTag);
  keepForPromptByBucket.framing_bg.sort(byCountThenTag);
  keepForPromptByBucket.other.sort(byCountThenTag);

  const interference: CreatorInterferenceItem[] = [
    ...imageExclusions.map((item) => ({ item, kind: "antipattern" as const })),
    ...singletonNoise.map((item) => ({ item, kind: "singleton_noise" as const })),
  ];

  const creatorGroups: CreatorDistillGroups = {
    bindToTrigger: [...quadrants.absorb],
    keepForPrompt,
    keepForPromptByBucket,
    interference,
    counts: {
      bindToTrigger: quadrants.absorb.length,
      keepForPrompt: keepForPrompt.length,
      interference: interference.length,
      antipattern: imageExclusions.length,
      singletonNoise: singletonNoise.length,
    },
  };

  return {
    kind,
    total: safeTotal,
    captionStyle,
    naturalLanguageMode: false,
    quadrants,
    creatorGroups,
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
