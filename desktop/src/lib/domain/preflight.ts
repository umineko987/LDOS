import type { DatasetKind } from "#lib/api/queries/datasets.ts";

import { normalizeTag, pinTrigger, tagCategory, type CategoryLookup } from "./captions.ts";
import {
  RECURRING_CHARACTER_HIGH_SHARE,
  RECURRING_CHARACTER_MODERATE_SHARE,
  SAME_FACE_HIGH_SHARE,
  SAME_FACE_MODERATE_SHARE,
  SINGLE_ARTIST_DOMINANCE_THRESHOLD,
  type SameFaceAuditInput,
} from "./coverage.ts";
import {
  detectCaptionStyle,
  isNoisyPlatformTag,
  type CandidateScoreRow,
  type CaptionStyle,
} from "./distill.ts";
import { EXPORT_REPEATS_DEFAULT, parseTagList } from "./export-plan.ts";
import {
  classifyTagSlot,
  isExcludeImageTag,
  type BasePriorTier,
  type CharacterPriorProfile,
  type KnowledgeLookup,
  type LoraSlot,
} from "./knowledge-types.ts";
import {
  effectivePriorTier,
  type BasePrior,
  type TrainingBrief,
} from "./training-brief.ts";

export const PREFLIGHT_MEMBER_CAP = 2000;
export const PREFLIGHT_MIN_SHORT_SIDE = 768;
export const PREFLIGHT_MIN_PIXELS = 512 * 512;
export const PREFLIGHT_CLIP_TOKEN_LIMIT = 75;
export const PREFLIGHT_MIN_CAPTION_TAGS = 3;
export const REPEATS_RECOMMEND_MIN = 1;
export const REPEATS_RECOMMEND_MAX = 100;

export type AspectBucketKey = "1:1" | "2:3" | "3:2" | "4:5" | "5:4" | "16:9" | "9:16" | "extreme" | "unknown";

const ASPECT_TARGETS: readonly { readonly key: Exclude<AspectBucketKey, "extreme" | "unknown">; readonly ratio: number }[] = [
  { key: "9:16", ratio: 9 / 16 },
  { key: "2:3", ratio: 2 / 3 },
  { key: "4:5", ratio: 4 / 5 },
  { key: "1:1", ratio: 1 },
  { key: "5:4", ratio: 5 / 4 },
  { key: "3:2", ratio: 3 / 2 },
  { key: "16:9", ratio: 16 / 9 },
];

const ASPECT_BUCKET_ORDER: readonly AspectBucketKey[] = ["1:1", "2:3", "3:2", "4:5", "5:4", "16:9", "9:16", "extreme", "unknown"];
const EXTREME_LOG_TOLERANCE = 0.25;

export interface PreflightMember {
  readonly asset_id: string;
  readonly name: string;
  readonly relative_path: string;
  readonly width: number;
  readonly height: number;
}

export interface AspectBucket {
  readonly key: AspectBucketKey;
  readonly count: number;
  readonly share: number;
}

export interface LowResMember {
  readonly asset_id: string;
  readonly name: string;
  readonly relative_path: string;
  readonly width: number;
  readonly height: number;
  readonly minSide: number;
  readonly pixels: number;
}

export interface ResolutionAudit {
  readonly total: number;
  readonly validCount: number;
  readonly buckets: readonly AspectBucket[];
  readonly minWidth: number | null;
  readonly minHeight: number | null;
  readonly minShortSide: number | null;
  readonly medianWidth: number | null;
  readonly medianHeight: number | null;
  readonly medianShortSide: number | null;
  readonly lowRes: readonly LowResMember[];
}

export interface PreflightCaption {
  readonly asset_id: string;
  readonly name: string;
  readonly state: string;
  readonly tags: readonly string[];
  /** 可选原始标注文本，用于更精确检测自然语言模式。 */
  readonly text?: string;
}

export interface CaptionIssueItem {
  readonly asset_id: string;
  readonly name: string;
}

export interface TokenRiskCaption extends CaptionIssueItem {
  readonly tokens: number;
  readonly tagCount: number;
}

export interface DirtyTagCount {
  readonly tag: string;
  readonly count: number;
}

export interface CaptionHealthAudit {
  readonly total: number;
  readonly empty: readonly CaptionIssueItem[];
  readonly short: readonly CaptionIssueItem[];
  readonly overTokenLimit: readonly TokenRiskCaption[];
  readonly missingTrigger: readonly CaptionIssueItem[];
  readonly dirtyTags: readonly DirtyTagCount[];
  readonly maxTokens: number;
  readonly averageTokens: number;
}

export interface RepeatsRecommendation {
  readonly kind: DatasetKind;
  readonly imageCount: number;
  readonly recommendedRepeats: number;
  readonly currentRepeats: number;
  readonly currentStepsPerEpoch: number;
  readonly recommendedStepsPerEpoch: number;
  readonly targetRange: readonly [number, number];
}

// ---- 触发词吸收账本（AbsorptionLedger）与底模先验校准建议 ----

export interface PreflightProvenance {
  readonly asset_id: string;
  readonly author?: string | null;
  readonly artists?: readonly string[];
  readonly characters?: readonly string[];
}

export interface ExpectedAbsorbedTag {
  readonly tag: string;
  readonly slot: LoraSlot | null;
  readonly count: number;
  readonly ratio: number;
  readonly source: "blacklisted" | "prior_omitted";
}

export type AccidentalRiskCode =
  | "blacklisted_bias_tag"
  | "style_character_tag_blacklisted"
  | "untagged_visual_leak"
  | "style_same_face_concentration"
  | "character_single_artist_dominance"
  | "anti_pattern_surviving";

export interface AccidentalAbsorptionRisk {
  readonly code: AccidentalRiskCode;
  readonly severity: "high" | "medium";
  readonly tags: readonly string[];
  readonly affectedAssetIds: readonly string[];
  readonly count: number;
  readonly ratio: number;
  readonly detail: string;
}

export type CaptionStrategy = "minimal_delta" | "standard_booru" | "rich_descriptive";

export type BasePriorGuidanceCode =
  | "strong_prior_light_budget"
  | "unlisted_oc_needs_diversity"
  | "under_recommended_images"
  | "low_cluster_diversity"
  | "generic_base_needs_rich_tags"
  | "healthy_budget_and_diversity";

export interface BasePriorGuidance {
  readonly basePrior: BasePrior;
  readonly priorTier: BasePriorTier;
  readonly imageCount: number;
  readonly effectiveClusterCount: number | null;
  readonly diversityEntropy: number | null;
  readonly recommendedImageRange: readonly [number, number];
  readonly captionStrategy: CaptionStrategy;
  readonly overfitRisk: "low" | "moderate" | "high";
  readonly notes: readonly BasePriorGuidanceCode[];
}

export interface AbsorptionLedger {
  readonly expectedAbsorbed: readonly ExpectedAbsorbedTag[];
  readonly accidentalRisks: readonly AccidentalAbsorptionRisk[];
  readonly basePriorGuidance: BasePriorGuidance;
}

export type PreflightStatus = "ready" | "attention" | "warning";

export interface PreflightReport {
  readonly status: PreflightStatus;
  readonly captionStyle: CaptionStyle;
  readonly naturalLanguageMode: boolean;
  readonly resolution: ResolutionAudit;
  readonly captions: CaptionHealthAudit | null;
  readonly repeats: RepeatsRecommendation;
  readonly totalSurviving: number;
  readonly sampledCap: boolean;
  readonly absorption: AbsorptionLedger;
}

export function aspectBucketFor(width: number, height: number): AspectBucketKey {
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return "unknown";
  const ratio = width / height;
  let bestKey: Exclude<AspectBucketKey, "extreme" | "unknown"> = "1:1";
  let bestDistance = Number.POSITIVE_INFINITY;
  for (const target of ASPECT_TARGETS) {
    const distance = Math.abs(Math.log(ratio / target.ratio));
    if (distance < bestDistance) {
      bestDistance = distance;
      bestKey = target.key;
    }
  }
  return bestDistance > EXTREME_LOG_TOLERANCE ? "extreme" : bestKey;
}

export function isLowResolution(width: number, height: number): boolean {
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return true;
  return Math.min(width, height) < PREFLIGHT_MIN_SHORT_SIDE || width * height < PREFLIGHT_MIN_PIXELS;
}

function median(sorted: readonly number[]): number | null {
  if (!sorted.length) return null;
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 === 1 ? sorted[mid]! : Math.round((sorted[mid - 1]! + sorted[mid]!) / 2);
}

export function auditResolution(members: readonly PreflightMember[]): ResolutionAudit {
  const counts = new Map<AspectBucketKey, number>();
  const widths: number[] = [];
  const heights: number[] = [];
  const shortSides: number[] = [];
  const lowRes: LowResMember[] = [];
  let minPair: { width: number; height: number; pixels: number; shortSide: number } | null = null;

  for (const member of members) {
    const bucket = aspectBucketFor(member.width, member.height);
    counts.set(bucket, (counts.get(bucket) ?? 0) + 1);
    const valid = Number.isFinite(member.width) && Number.isFinite(member.height) && member.width > 0 && member.height > 0;
    if (valid) {
      const w = Math.round(member.width);
      const h = Math.round(member.height);
      const shortSide = Math.min(w, h);
      const pixels = w * h;
      widths.push(w);
      heights.push(h);
      shortSides.push(shortSide);
      if (!minPair || pixels < minPair.pixels || (pixels === minPair.pixels && shortSide < minPair.shortSide)) {
        minPair = { width: w, height: h, pixels, shortSide };
      }
      if (isLowResolution(w, h)) {
        lowRes.push({
          asset_id: member.asset_id,
          name: member.name,
          relative_path: member.relative_path,
          width: w,
          height: h,
          minSide: shortSide,
          pixels,
        });
      }
    } else {
      lowRes.push({
        asset_id: member.asset_id,
        name: member.name,
        relative_path: member.relative_path,
        width: 0,
        height: 0,
        minSide: 0,
        pixels: 0,
      });
    }
  }

  widths.sort((a, b) => a - b);
  heights.sort((a, b) => a - b);
  shortSides.sort((a, b) => a - b);
  lowRes.sort((a, b) => a.minSide - b.minSide || a.pixels - b.pixels || a.name.localeCompare(b.name));

  const total = members.length;
  const buckets = ASPECT_BUCKET_ORDER.flatMap((key): AspectBucket[] => {
    const count = counts.get(key) ?? 0;
    return count > 0 ? [{ key, count, share: total > 0 ? count / total : 0 }] : [];
  });

  return {
    total,
    validCount: widths.length,
    buckets,
    minWidth: minPair?.width ?? null,
    minHeight: minPair?.height ?? null,
    minShortSide: minPair?.shortSide ?? null,
    medianWidth: median(widths),
    medianHeight: median(heights),
    medianShortSide: median(shortSides),
    lowRes,
  };
}

/**
 * 估算 CLIP BPE token 数（用于识别 >75 token 截断风险）：
 * 词块按英文/数字子词约 6 字符切分，标点单独计 token，标签之间逗号计 1 token。
 */
export function estimateClipTokens(tags: readonly string[]): number {
  const active = tags.map((tag) => tag.trim()).filter(Boolean);
  if (!active.length) return 0;
  let tokens = active.length - 1;
  for (const tag of active) {
    const pieces = tag.match(/[a-zA-Z0-9]+|[^\s_a-zA-Z0-9]/g);
    if (!pieces) continue;
    for (const piece of pieces) {
      tokens += /^[a-zA-Z0-9]+$/.test(piece) ? Math.max(1, Math.ceil(piece.length / 6)) : 1;
    }
  }
  return tokens;
}

export interface CaptionAuditOptions {
  readonly triggerWord?: string;
  readonly pinTrigger?: boolean;
  readonly blacklist?: readonly string[] | string;
  readonly naturalLanguageMode?: boolean;
}

export function auditCaptions(
  captions: readonly PreflightCaption[],
  options: CaptionAuditOptions = {},
): CaptionHealthAudit {
  const trigger = (options.triggerWord ?? "").trim();
  const normalizedTrigger = trigger ? normalizeTag(trigger) : "";
  const shouldPinTrigger = options.pinTrigger ?? true;
  const rawBlacklist = typeof options.blacklist === "string" ? parseTagList(options.blacklist) : (options.blacklist ?? []);
  const banned = new Set(rawBlacklist.map((tag) => normalizeTag(tag)).filter(Boolean));
  const naturalLanguageMode =
    options.naturalLanguageMode ??
    detectCaptionStyle(captions.map((item) => item.text ?? item.tags.join(", "))) === "natural_language";

  const empty: CaptionIssueItem[] = [];
  const short: CaptionIssueItem[] = [];
  const overTokenLimit: TokenRiskCaption[] = [];
  const missingTrigger: CaptionIssueItem[] = [];
  const dirtyCounts = new Map<string, { display: string; count: number }>();

  let maxTokens = 0;
  let tokenSum = 0;

  for (const item of captions) {
    const rawTags = item.tags.map((tag) => tag.trim()).filter(Boolean);
    const filtered = rawTags.filter((tag) => !banned.has(normalizeTag(tag)));

    if (rawTags.length === 0) {
      empty.push({ asset_id: item.asset_id, name: item.name });
    } else if (filtered.length === 0) {
      empty.push({ asset_id: item.asset_id, name: item.name });
    } else if (naturalLanguageMode) {
      const wordCount = filtered
        .join(" ")
        .split(/\s+/)
        .filter(Boolean).length;
      if (wordCount < PREFLIGHT_MIN_CAPTION_TAGS) {
        short.push({ asset_id: item.asset_id, name: item.name });
      }
    } else if (filtered.length < PREFLIGHT_MIN_CAPTION_TAGS) {
      short.push({ asset_id: item.asset_id, name: item.name });
    }

    if (trigger && !shouldPinTrigger) {
      const hasTrigger = naturalLanguageMode
        ? (item.text ?? rawTags.join(", ")).toLowerCase().includes(trigger.toLowerCase())
        : rawTags.some((tag) => tag === trigger || normalizeTag(tag) === normalizedTrigger);
      if (!hasTrigger) missingTrigger.push({ asset_id: item.asset_id, name: item.name });
    }

    if (!naturalLanguageMode) {
      const seenDirtyInItem = new Set<string>();
      for (const tag of rawTags) {
        const normalized = normalizeTag(tag);
        if (!normalized || banned.has(normalized) || !isNoisyPlatformTag(tag) || seenDirtyInItem.has(normalized)) continue;
        seenDirtyInItem.add(normalized);
        const current = dirtyCounts.get(normalized);
        if (current) current.count += 1;
        else dirtyCounts.set(normalized, { display: tag, count: 1 });
      }
    }

    const effective = shouldPinTrigger && trigger ? pinTrigger(filtered, trigger) : filtered;
    const tokens = estimateClipTokens(effective);
    tokenSum += tokens;
    if (tokens > maxTokens) maxTokens = tokens;
    if (tokens > PREFLIGHT_CLIP_TOKEN_LIMIT) {
      overTokenLimit.push({
        asset_id: item.asset_id,
        name: item.name,
        tokens,
        tagCount: effective.length,
      });
    }
  }

  overTokenLimit.sort((a, b) => b.tokens - a.tokens || a.name.localeCompare(b.name));
  const dirtyTags: DirtyTagCount[] = [...dirtyCounts.values()]
    .map(({ display, count }) => ({ tag: display, count }))
    .sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag));

  return {
    total: captions.length,
    empty,
    short,
    overTokenLimit,
    missingTrigger,
    dirtyTags,
    maxTokens,
    averageTokens: captions.length > 0 ? Math.round(tokenSum / captions.length) : 0,
  };
}

const TARGET_STEPS_BY_KIND: Readonly<Record<DatasetKind, { readonly target: number; readonly range: readonly [number, number] }>> = {
  character: { target: 300, range: [200, 400] },
  style: { target: 600, range: [400, 800] },
  concept: { target: 300, range: [200, 400] },
};

export function recommendRepeats(
  kind: DatasetKind,
  imageCount: number,
  currentRepeats = EXPORT_REPEATS_DEFAULT,
): RepeatsRecommendation {
  const safeCount = Math.max(0, Math.round(imageCount));
  const safeCurrent = Number.isFinite(currentRepeats) && currentRepeats >= 1 ? Math.round(currentRepeats) : EXPORT_REPEATS_DEFAULT;
  const spec = TARGET_STEPS_BY_KIND[kind];
  const raw = safeCount > 0 ? Math.round(spec.target / safeCount) : EXPORT_REPEATS_DEFAULT;
  const recommendedRepeats = Math.min(REPEATS_RECOMMEND_MAX, Math.max(REPEATS_RECOMMEND_MIN, raw));

  return {
    kind,
    imageCount: safeCount,
    recommendedRepeats,
    currentRepeats: safeCurrent,
    currentStepsPerEpoch: safeCount * safeCurrent,
    recommendedStepsPerEpoch: safeCount * recommendedRepeats,
    targetRange: spec.range,
  };
}

// ---- 触发词吸收账本（AbsorptionLedger）实现 ----

const BIAS_RISK_SLOTS: ReadonlySet<LoraSlot> = new Set([
  "scene_composition",
  "environment_lighting",
  "expression_pose",
]);

const RECOMMENDED_IMAGES_TABLE: Readonly<
  Record<DatasetKind, Readonly<Record<BasePrior, Readonly<Record<BasePriorTier, readonly [number, number]>>>>>
> = {
  character: {
    illustrious_noob: { strong: [15, 45], moderate: [25, 65], sparse: [40, 90], unlisted: [50, 120] },
    sdxl_animagine: { strong: [20, 55], moderate: [30, 80], sparse: [50, 110], unlisted: [60, 140] },
    generic: { strong: [35, 80], moderate: [45, 100], sparse: [60, 120], unlisted: [60, 150] },
  },
  style: {
    illustrious_noob: { strong: [40, 120], moderate: [60, 150], sparse: [80, 200], unlisted: [100, 250] },
    sdxl_animagine: { strong: [50, 140], moderate: [70, 180], sparse: [90, 220], unlisted: [120, 280] },
    generic: { strong: [80, 200], moderate: [100, 240], sparse: [120, 280], unlisted: [150, 320] },
  },
  concept: {
    illustrious_noob: { strong: [20, 60], moderate: [25, 70], sparse: [30, 80], unlisted: [35, 90] },
    sdxl_animagine: { strong: [25, 75], moderate: [30, 85], sparse: [40, 95], unlisted: [45, 105] },
    generic: { strong: [40, 100], moderate: [45, 110], sparse: [50, 120], unlisted: [55, 130] },
  },
};

export function computeBasePriorGuidance(options: {
  readonly kind: DatasetKind;
  readonly imageCount: number;
  readonly brief?: TrainingBrief | null;
  readonly characterPrior?: CharacterPriorProfile | null;
  readonly clusterSizes?: readonly number[] | null;
}): BasePriorGuidance {
  const { kind, brief = null, characterPrior = null, clusterSizes = null } = options;
  const imageCount = Math.max(0, Math.round(options.imageCount));
  const basePrior: BasePrior = brief?.basePrior ?? "illustrious_noob";
  const entityFilterKind =
    kind === "style"
      ? "artist"
      : kind === "character"
        ? "character"
        : brief?.targetEntities.some((entity) => entity.kind === "concept")
          ? "concept"
          : undefined;
  const priorTier: BasePriorTier = brief?.unlistedOc
    ? "unlisted"
    : (characterPrior?.basePriorTier ?? (brief ? effectivePriorTier(brief, entityFilterKind) : "unlisted"));

  const validClusters = (clusterSizes ?? []).filter((n) => Number.isFinite(n) && n > 0);
  let effectiveClusterCount: number | null = null;
  let diversityEntropy: number | null = null;

  if (validClusters.length > 0) {
    const clusterTotal = validClusters.reduce((sum, n) => sum + n, 0);
    let h = 0;
    for (const n of validClusters) {
      const p = n / clusterTotal;
      h -= p * Math.log(p);
    }
    effectiveClusterCount = Math.exp(h);
    diversityEntropy = validClusters.length > 1 ? h / Math.log(validClusters.length) : 0;
  }

  const recommendedImageRange = RECOMMENDED_IMAGES_TABLE[kind][basePrior][priorTier];
  const captionStrategy: CaptionStrategy =
    basePrior === "generic" || priorTier === "unlisted"
      ? "rich_descriptive"
      : basePrior === "illustrious_noob" && (priorTier === "strong" || priorTier === "moderate")
        ? "minimal_delta"
        : "standard_booru";

  let overfitRisk: "low" | "moderate" | "high" = "low";
  if (
    (imageCount > 0 && imageCount < recommendedImageRange[0] * 0.5) ||
    (effectiveClusterCount !== null && imageCount >= 12 && effectiveClusterCount < 2) ||
    (diversityEntropy !== null && imageCount >= 15 && diversityEntropy < 0.45)
  ) {
    overfitRisk = "high";
  } else if (
    (imageCount > 0 && imageCount < recommendedImageRange[0]) ||
    (effectiveClusterCount !== null && imageCount >= 12 && effectiveClusterCount < 3)
  ) {
    overfitRisk = "moderate";
  }

  const notes: BasePriorGuidanceCode[] = [];
  if (basePrior === "illustrious_noob" && priorTier === "strong") notes.push("strong_prior_light_budget");
  if (brief?.unlistedOc || priorTier === "unlisted") notes.push("unlisted_oc_needs_diversity");
  if (basePrior === "generic") notes.push("generic_base_needs_rich_tags");
  if (imageCount > 0 && imageCount < recommendedImageRange[0]) notes.push("under_recommended_images");
  if (effectiveClusterCount !== null && imageCount >= 12 && effectiveClusterCount < 3) notes.push("low_cluster_diversity");
  if (notes.length === 0 && imageCount >= recommendedImageRange[0]) notes.push("healthy_budget_and_diversity");

  return {
    basePrior,
    priorTier,
    imageCount,
    effectiveClusterCount,
    diversityEntropy,
    recommendedImageRange,
    captionStrategy,
    overfitRisk,
    notes,
  };
}

export interface AbsorptionLedgerOptions {
  readonly kind: DatasetKind;
  readonly totalSurviving: number;
  readonly captions?: readonly PreflightCaption[] | null;
  readonly blacklist?: readonly string[] | string;
  readonly brief?: TrainingBrief | null;
  readonly knowledge?: KnowledgeLookup | null;
  readonly characterPrior?: CharacterPriorProfile | null;
  readonly categoryOf?: CategoryLookup;
  readonly provenance?: readonly PreflightProvenance[] | null;
  readonly sameFaceAudit?: SameFaceAuditInput | null;
  readonly taggerScores?: readonly CandidateScoreRow[] | null;
  readonly clusterSizes?: readonly number[] | null;
  readonly naturalLanguageMode?: boolean;
}

function isReadonlyMap<K, V>(value: ReadonlyMap<K, V> | Readonly<Record<string, V>>): value is ReadonlyMap<K, V> {
  return value instanceof Map;
}

function iterCandidateScores(
  scores: Readonly<Record<string, number>> | ReadonlyMap<string, number>,
): Iterable<readonly [string, number]> {
  return isReadonlyMap(scores) ? scores.entries() : Object.entries(scores);
}

/**
 * 构建触发词吸收账本（AbsorptionLedger）：
 * 1. expectedAbsorbed：符合训练意图而被黑名单/去标吸收进触发词的标签；
 * 2. accidentalRisks：高危误吸收告警（黑名单误删构图/背景、高分视觉背景漏标、画风同脸集中、角色单画师垄断、反模式图残存）；
 * 3. basePriorGuidance：结合底模先验档位、簇多样性熵与存活图数校准的训练预算建议。
 */
export function buildAbsorptionLedger(options: AbsorptionLedgerOptions): AbsorptionLedger {
  const {
    kind,
    totalSurviving,
    captions = null,
    brief = null,
    knowledge = null,
    characterPrior = null,
    categoryOf,
    provenance = null,
    sameFaceAudit = null,
    taggerScores = null,
    clusterSizes = null,
  } = options;

  const naturalLanguageMode =
    options.naturalLanguageMode ??
    (captions ? detectCaptionStyle(captions.map((item) => item.text ?? item.tags.join(", "))) === "natural_language" : false);

  const rawBlacklist =
    typeof options.blacklist === "string" ? parseTagList(options.blacklist) : (options.blacklist ?? []);
  const bannedDisplay = new Map<string, string>();
  for (const tag of rawBlacklist) {
    const clean = tag.trim();
    const key = normalizeTag(clean);
    if (clean && key && !bannedDisplay.has(key)) bannedDisplay.set(key, clean);
  }

  const captionTotal = captions?.length ?? 0;
  const denom = Math.max(1, captionTotal || totalSurviving);
  const rawTagCounts = new Map<string, { display: string; count: number; assetIds: string[] }>();
  const effectiveTagByAsset = new Map<string, Set<string>>();

  // 统计 raw tags 与 post-blacklist effective tags
  for (const item of captions ?? []) {
    const seenRaw = new Set<string>();
    const eff = new Set<string>();
    for (const raw of item.tags) {
      const clean = raw.trim();
      const key = normalizeTag(clean);
      if (!clean || !key) continue;
      if (!seenRaw.has(key)) {
        seenRaw.add(key);
        const cur = rawTagCounts.get(key);
        if (cur) {
          cur.count += 1;
          cur.assetIds.push(item.asset_id);
        } else {
          rawTagCounts.set(key, { display: clean, count: 1, assetIds: [item.asset_id] });
        }
      }
      if (!bannedDisplay.has(key)) eff.add(key);
    }
    effectiveTagByAsset.set(item.asset_id, eff);
  }

  const priorLooks = new Set((characterPrior?.looks ?? []).map((t) => normalizeTag(t)).filter(Boolean));
  const targetCharKeys = new Set(
    (brief?.targetEntities ?? [])
      .filter((e) => e.kind === "character")
      .map((e) => normalizeTag(e.canonicalTag))
      .filter(Boolean),
  );
  const targetArtistKeys = new Set(
    (brief?.targetEntities ?? [])
      .filter((e) => e.kind === "artist")
      .map((e) => normalizeTag(e.canonicalTag))
      .filter(Boolean),
  );
  const conceptCoreKeys = new Set<string>([
    ...(brief?.conceptCoreTags ?? []).map((t) => normalizeTag(t)).filter(Boolean),
    ...(brief?.targetEntities ?? [])
      .filter((e) => e.kind === "concept")
      .map((e) => normalizeTag(e.canonicalTag))
      .filter(Boolean),
  ]);

  const expectedAbsorbed: ExpectedAbsorbedTag[] = [];
  const accidentalRisks: AccidentalAbsorptionRisk[] = [];
  const blacklistedBiasTags: string[] = [];
  const blacklistedStyleCharTags: string[] = [];

  if (!naturalLanguageMode) {
    for (const [key, display] of bannedDisplay) {
      const category = categoryOf ? tagCategory(display, categoryOf) : "general";
      const slot = classifyTagSlot(display, category, knowledge);
      const stat = rawTagCounts.get(key);
      const count = stat?.count ?? 0;
      const ratio = captionTotal > 0 ? count / captionTotal : 0;

      if (isExcludeImageTag(display, knowledge)) continue;

      const isExplicitConcept = kind === "concept" && conceptCoreKeys.has(key);

      if (!isExplicitConcept && slot && BIAS_RISK_SLOTS.has(slot)) {
        blacklistedBiasTags.push(display);
        continue;
      }

      if (kind === "style" && (category === "character" || slot === "identity_permanent")) {
        blacklistedStyleCharTags.push(display);
        continue;
      }

      const matchesConceptIntent =
        kind === "concept" &&
        (isExplicitConcept ||
          (conceptCoreKeys.size > 0
            ? brief?.conceptMode === "outfit_item" &&
              (slot === "identity_mutable" || slot === "ambiguous_accessory")
            : slot !== "quality_noise_meta" &&
              slot !== "identity_permanent" &&
              category !== "character" &&
              !isNoisyPlatformTag(display)));

      const matchesIntent =
        (kind === "character" &&
          (slot === "identity_permanent" ||
            category === "character" ||
            priorLooks.has(key) ||
            targetCharKeys.has(key) ||
            (brief?.characterMode === "lock_signature_outfit" &&
              (slot === "identity_mutable" || slot === "ambiguous_accessory")))) ||
        (kind === "style" &&
          (category === "artist" ||
            targetArtistKeys.has(key) ||
            (brief?.styleMode !== "keep_medium" && slot === "style_medium"))) ||
        matchesConceptIntent;

      if (matchesIntent) {
        expectedAbsorbed.push({ tag: display, slot, count, ratio, source: "blacklisted" });
      }
    }

    // 检查 characterPrior.looks 中已被完整剥离（不在任何有效 caption 中）的固有外貌特征
    if (kind === "character" && characterPrior?.looks.length && captionTotal > 0) {
      for (const rawLook of characterPrior.looks) {
        const look = rawLook.trim();
        const key = normalizeTag(look);
        if (!look || !key || bannedDisplay.has(key)) continue;
        let presentEffective = 0;
        for (const eff of effectiveTagByAsset.values()) {
          if (eff.has(key)) presentEffective += 1;
        }
        if (presentEffective === 0) {
          expectedAbsorbed.push({
            tag: look,
            slot: classifyTagSlot(look, "general", knowledge) ?? "identity_permanent",
            count: 0,
            ratio: 1,
            source: "prior_omitted",
          });
        }
      }
    }

    // 检查 conceptCoreTags 中已被完整剥离（不在任何有效 caption 中）的核心概念词
    if (kind === "concept" && brief?.conceptCoreTags.length && captionTotal > 0) {
      for (const rawCore of brief.conceptCoreTags) {
        const core = rawCore.trim();
        const key = normalizeTag(core);
        if (!core || !key || bannedDisplay.has(key)) continue;
        let presentEffective = 0;
        for (const eff of effectiveTagByAsset.values()) {
          if (eff.has(key)) presentEffective += 1;
        }
        if (presentEffective === 0) {
          expectedAbsorbed.push({
            tag: core,
            slot: classifyTagSlot(core, "general", knowledge),
            count: 0,
            ratio: 1,
            source: "prior_omitted",
          });
        }
      }
    }

    // 风险 1：构图/背景/姿态标签被误放进黑名单
    if (blacklistedBiasTags.length > 0) {
      const affected = new Set<string>();
      for (const tag of blacklistedBiasTags) {
        for (const id of rawTagCounts.get(normalizeTag(tag))?.assetIds ?? []) affected.add(id);
      }
      accidentalRisks.push({
        code: "blacklisted_bias_tag",
        severity: "high",
        tags: [...blacklistedBiasTags].sort(),
        affectedAssetIds: [...affected].sort(),
        count: affected.size || blacklistedBiasTags.length,
        ratio: affected.size > 0 ? affected.size / denom : 1,
        detail: `Composition/background/pose tags in blacklist (${blacklistedBiasTags.join(", ")}) will leak bias into the trigger word.`,
      });
    }

    // 风险 2：Style LoRA 黑名单误删角色/外貌标签
    if (blacklistedStyleCharTags.length > 0) {
      const affected = new Set<string>();
      for (const tag of blacklistedStyleCharTags) {
        for (const id of rawTagCounts.get(normalizeTag(tag))?.assetIds ?? []) affected.add(id);
      }
      accidentalRisks.push({
        code: "style_character_tag_blacklisted",
        severity: "high",
        tags: [...blacklistedStyleCharTags].sort(),
        affectedAssetIds: [...affected].sort(),
        count: affected.size || blacklistedStyleCharTags.length,
        ratio: affected.size > 0 ? affected.size / denom : 1,
        detail: `Character identity tags in Style blacklist (${blacklistedStyleCharTags.join(", ")}) risk baking character appearance into the style trigger.`,
      });
    }

    // 风险 3：高置信视觉构图/背景标签未写入有效 caption（例如未标注的白底泄露）
    if (taggerScores?.length && captions?.length) {
      const highVisualHits = new Map<string, { display: string; scoredAssets: string[]; untaggedAssets: string[] }>();
      for (const row of taggerScores) {
        const eff = effectiveTagByAsset.get(row.assetId);
        if (!eff) continue;
        for (const [rawTag, score] of iterCandidateScores(row.scores)) {
          if (typeof score !== "number" || !Number.isFinite(score) || score < 0.5) continue;
          const display = rawTag.trim();
          const key = normalizeTag(display);
          if (!display || !key || bannedDisplay.has(key)) continue;
          if (kind === "concept" && conceptCoreKeys.has(key)) continue;
          const slot = classifyTagSlot(display, undefined, knowledge);
          if (!slot || !BIAS_RISK_SLOTS.has(slot)) continue;

          let stat = highVisualHits.get(key);
          if (!stat) {
            stat = { display, scoredAssets: [], untaggedAssets: [] };
            highVisualHits.set(key, stat);
          }
          stat.scoredAssets.push(row.assetId);
          if (!eff.has(key)) stat.untaggedAssets.push(row.assetId);
        }
      }

      const leakedTags: string[] = [];
      const leakedAssets = new Set<string>();
      for (const stat of highVisualHits.values()) {
        if (stat.scoredAssets.length < 2) continue;
        const visualShare = stat.scoredAssets.length / taggerScores.length;
        const missingShare = stat.untaggedAssets.length / stat.scoredAssets.length;
        if (visualShare >= 0.6 && missingShare >= 0.5) {
          leakedTags.push(stat.display);
          for (const id of stat.untaggedAssets) leakedAssets.add(id);
        }
      }
      if (leakedTags.length > 0) {
        accidentalRisks.push({
          code: "untagged_visual_leak",
          severity: "high",
          tags: leakedTags.sort(),
          affectedAssetIds: [...leakedAssets].sort(),
          count: leakedAssets.size,
          ratio: leakedAssets.size / Math.max(1, taggerScores.length),
          detail: `High-confidence visual composition/background traits (${leakedTags.join(", ")}) are missing from export captions.`,
        });
      }
    }
  }

  // 风险 4：Style LoRA 单角色同脸集中（Reverse-CCIP 或角色标签/来源占比过高）
  if (kind === "style") {
    const ccipShare = sameFaceAudit?.max_cluster_share ?? 0;
    const charCounts = new Map<string, { display: string; assetIds: string[] }>();

    if (provenance?.length) {
      for (const item of provenance) {
        for (const ch of item.characters ?? []) {
          const clean = ch.trim();
          const key = normalizeTag(clean);
          if (!clean || !key) continue;
          const cur = charCounts.get(key);
          if (cur) cur.assetIds.push(item.asset_id);
          else charCounts.set(key, { display: clean, assetIds: [item.asset_id] });
        }
      }
    } else if (captions?.length && categoryOf) {
      for (const [key, stat] of rawTagCounts) {
        if (tagCategory(stat.display, categoryOf) === "character") {
          charCounts.set(key, { display: stat.display, assetIds: stat.assetIds });
        }
      }
    }

    const topChar = [...charCounts.values()].sort((a, b) => b.assetIds.length - a.assetIds.length)[0];
    const charDenom = Math.max(1, provenance?.length || captionTotal || totalSurviving);
    const charShare = topChar && charDenom >= 4 ? topChar.assetIds.length / charDenom : 0;

    const ccipHigh = ccipShare > SAME_FACE_HIGH_SHARE || sameFaceAudit?.concentration_risk === "high";
    const ccipMod = ccipShare > SAME_FACE_MODERATE_SHARE || sameFaceAudit?.concentration_risk === "moderate";
    const charHigh = charShare > RECURRING_CHARACTER_HIGH_SHARE;
    const charMod = charShare > RECURRING_CHARACTER_MODERATE_SHARE;

    if (ccipHigh || ccipMod || charHigh || charMod) {
      const severity = ccipHigh || charHigh ? "high" : "medium";
      const largestCluster = sameFaceAudit?.clusters
        ? [...sameFaceAudit.clusters].sort((a, b) => b.share - a.share)[0]
        : undefined;
      const affected = new Set<string>([
        ...(largestCluster?.asset_ids ?? []),
        ...(charHigh || charMod ? (topChar?.assetIds ?? []) : []),
      ]);
      const peakRatio = Math.max(ccipShare, charShare);
      accidentalRisks.push({
        code: "style_same_face_concentration",
        severity,
        tags: topChar && (charHigh || charMod) ? [topChar.display] : [],
        affectedAssetIds: [...affected].sort(),
        count: affected.size,
        ratio: peakRatio,
        detail: `Recurring character / face concentration (${Math.round(peakRatio * 100)}%) risks leaking a face into the style LoRA.`,
      });
    }
  }

  // 风险 5：Character LoRA 单画师垄断（>65%）
  if (kind === "character") {
    const authorAssets = new Map<string, { display: string; assetIds: string[] }>();
    let knownAuthorCount = 0;

    if (provenance?.length) {
      for (const item of provenance) {
        const seen = new Set<string>();
        const list = [...(item.artists ?? []), ...(item.author ? [item.author] : [])];
        for (const raw of list) {
          const clean = raw.trim();
          const key = normalizeTag(clean);
          if (!clean || !key || seen.has(key)) continue;
          seen.add(key);
          const cur = authorAssets.get(key);
          if (cur) cur.assetIds.push(item.asset_id);
          else authorAssets.set(key, { display: clean, assetIds: [item.asset_id] });
        }
        if (seen.size > 0) knownAuthorCount += 1;
      }
    } else if (captions?.length && categoryOf) {
      for (const item of captions) {
        const seen = new Set<string>();
        for (const raw of item.tags) {
          const clean = raw.trim();
          const key = normalizeTag(clean);
          if (!clean || !key || seen.has(key) || tagCategory(clean, categoryOf) !== "artist") continue;
          seen.add(key);
          const cur = authorAssets.get(key);
          if (cur) cur.assetIds.push(item.asset_id);
          else authorAssets.set(key, { display: clean, assetIds: [item.asset_id] });
        }
        if (seen.size > 0) knownAuthorCount += 1;
      }
    }

    const topAuthor = [...authorAssets.values()].sort((a, b) => b.assetIds.length - a.assetIds.length)[0];
    if (knownAuthorCount >= 3 && topAuthor) {
      const share = topAuthor.assetIds.length / knownAuthorCount;
      if (share > SINGLE_ARTIST_DOMINANCE_THRESHOLD) {
        accidentalRisks.push({
          code: "character_single_artist_dominance",
          severity: "high",
          tags: [topAuthor.display],
          affectedAssetIds: [...topAuthor.assetIds].sort(),
          count: topAuthor.assetIds.length,
          ratio: share,
          detail: `Single artist "${topAuthor.display}" accounts for ${Math.round(share * 100)}% of character images and may bake in their art style.`,
        });
      }
    }
  }

  // 风险 6：反模式图片（chibi / sketch / 4koma / monochrome 等）仍残留在导出集中（按黑名单前原标签或视觉分数检查！）
  const antiPatternTags = new Set<string>();
  const antiPatternAssets = new Set<string>();
  if (!naturalLanguageMode) {
    for (const [, stat] of rawTagCounts) {
      if (!isExcludeImageTag(stat.display, knowledge)) continue;
      antiPatternTags.add(stat.display);
      for (const id of stat.assetIds) antiPatternAssets.add(id);
    }
  }
  if (taggerScores?.length) {
    for (const row of taggerScores) {
      for (const [rawTag, score] of iterCandidateScores(row.scores)) {
        if (typeof score !== "number" || !Number.isFinite(score) || score < 0.65) continue;
        if (!isExcludeImageTag(rawTag, knowledge)) continue;
        antiPatternTags.add(rawTag.trim());
        antiPatternAssets.add(row.assetId);
      }
    }
  }
  if (antiPatternAssets.size > 0) {
    const tagsList = [...antiPatternTags].sort();
    accidentalRisks.push({
      code: "anti_pattern_surviving",
      severity: "high",
      tags: tagsList,
      affectedAssetIds: [...antiPatternAssets].sort(),
      count: antiPatternAssets.size,
      ratio: antiPatternAssets.size / denom,
      detail: `${antiPatternAssets.size} surviving image(s) carry anti-pattern tags (${tagsList.join(", ")}); exclude those images rather than removing tags.`,
    });
  }

  expectedAbsorbed.sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag));
  accidentalRisks.sort(
    (a, b) =>
      (b.severity === "high" ? 1 : 0) - (a.severity === "high" ? 1 : 0) ||
      b.ratio - a.ratio ||
      a.code.localeCompare(b.code),
  );

  const basePriorGuidance = computeBasePriorGuidance({
    kind,
    imageCount: totalSurviving,
    brief,
    characterPrior,
    clusterSizes,
  });

  return {
    expectedAbsorbed,
    accidentalRisks,
    basePriorGuidance,
  };
}

export interface BuildPreflightInput {
  readonly kind: DatasetKind;
  readonly members: readonly PreflightMember[];
  readonly totalSurviving?: number;
  readonly sampledCap?: boolean;
  readonly captions?: readonly PreflightCaption[] | null;
  readonly triggerWord?: string;
  readonly pinTrigger?: boolean;
  readonly blacklist?: readonly string[] | string;
  readonly currentRepeats?: number;
  readonly brief?: TrainingBrief | null;
  readonly knowledge?: KnowledgeLookup | null;
  readonly characterPrior?: CharacterPriorProfile | null;
  readonly categoryOf?: CategoryLookup;
  readonly provenance?: readonly PreflightProvenance[] | null;
  readonly sameFaceAudit?: SameFaceAuditInput | null;
  readonly taggerScores?: readonly CandidateScoreRow[] | null;
  readonly clusterSizes?: readonly number[] | null;
}

export function buildPreflightReport(input: BuildPreflightInput): PreflightReport {
  const captionStyle: CaptionStyle = input.captions
    ? detectCaptionStyle(input.captions.map((item) => item.text ?? item.tags.join(", ")))
    : "empty";
  const naturalLanguageMode = captionStyle === "natural_language";
  const resolution = auditResolution(input.members);
  const captions = input.captions ? auditCaptions(input.captions, { ...input, naturalLanguageMode }) : null;
  const totalSurviving = input.totalSurviving ?? input.members.length;
  const repeats = recommendRepeats(input.kind, totalSurviving, input.currentRepeats);
  const absorption = buildAbsorptionLedger({
    kind: input.kind,
    totalSurviving,
    captions: input.captions,
    blacklist: input.blacklist,
    brief: input.brief,
    knowledge: input.knowledge,
    characterPrior: input.characterPrior,
    categoryOf: input.categoryOf,
    provenance: input.provenance,
    sameFaceAudit: input.sameFaceAudit,
    taggerScores: input.taggerScores,
    clusterSizes: input.clusterSizes,
    naturalLanguageMode,
  });

  const hasHighAbsorptionRisk = absorption.accidentalRisks.some((risk) => risk.severity === "high");
  const hasMediumAbsorptionRisk = absorption.accidentalRisks.some((risk) => risk.severity === "medium");

  let status: PreflightStatus = "ready";
  if (
    totalSurviving === 0 ||
    hasHighAbsorptionRisk ||
    (captions !== null && (captions.empty.length > 0 || captions.overTokenLimit.length > 0 || captions.missingTrigger.length > 0))
  ) {
    status = "warning";
  } else if (
    hasMediumAbsorptionRisk ||
    resolution.lowRes.length > 0 ||
    resolution.buckets.some((bucket) => bucket.key === "extreme") ||
    (captions !== null && (captions.short.length > 0 || captions.dirtyTags.length > 0))
  ) {
    status = "attention";
  }

  return {
    status,
    captionStyle,
    naturalLanguageMode,
    resolution,
    captions,
    repeats,
    totalSurviving,
    sampledCap: Boolean(input.sampledCap),
    absorption,
  };
}
