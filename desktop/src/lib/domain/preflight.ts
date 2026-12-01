import type { DatasetKind } from "#lib/api/queries/datasets.ts";

import { normalizeTag, pinTrigger } from "./captions.ts";
import { isNoisyPlatformTag } from "./distill.ts";
import { EXPORT_REPEATS_DEFAULT, parseTagList } from "./export-plan.ts";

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

export type PreflightStatus = "ready" | "attention" | "warning";

export interface PreflightReport {
  readonly status: PreflightStatus;
  readonly resolution: ResolutionAudit;
  readonly captions: CaptionHealthAudit | null;
  readonly repeats: RepeatsRecommendation;
  readonly totalSurviving: number;
  readonly sampledCap: boolean;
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
    } else if (filtered.length > 0 && filtered.length < PREFLIGHT_MIN_CAPTION_TAGS) {
      short.push({ asset_id: item.asset_id, name: item.name });
    } else if (filtered.length === 0) {
      empty.push({ asset_id: item.asset_id, name: item.name });
    }

    if (trigger && !shouldPinTrigger) {
      const hasTrigger = rawTags.some((tag) => tag === trigger || normalizeTag(tag) === normalizedTrigger);
      if (!hasTrigger) missingTrigger.push({ asset_id: item.asset_id, name: item.name });
    }

    const seenDirtyInItem = new Set<string>();
    for (const tag of rawTags) {
      const normalized = normalizeTag(tag);
      if (!normalized || banned.has(normalized) || !isNoisyPlatformTag(tag) || seenDirtyInItem.has(normalized)) continue;
      seenDirtyInItem.add(normalized);
      const current = dirtyCounts.get(normalized);
      if (current) current.count += 1;
      else dirtyCounts.set(normalized, { display: tag, count: 1 });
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
}

export function buildPreflightReport(input: BuildPreflightInput): PreflightReport {
  const resolution = auditResolution(input.members);
  const captions = input.captions ? auditCaptions(input.captions, input) : null;
  const totalSurviving = input.totalSurviving ?? input.members.length;
  const repeats = recommendRepeats(input.kind, totalSurviving, input.currentRepeats);

  let status: PreflightStatus = "ready";
  if (
    totalSurviving === 0 ||
    (captions !== null && (captions.empty.length > 0 || captions.overTokenLimit.length > 0 || captions.missingTrigger.length > 0))
  ) {
    status = "warning";
  } else if (
    resolution.lowRes.length > 0 ||
    resolution.buckets.some((bucket) => bucket.key === "extreme") ||
    (captions !== null && (captions.short.length > 0 || captions.dirtyTags.length > 0))
  ) {
    status = "attention";
  }

  return {
    status,
    resolution,
    captions,
    repeats,
    totalSurviving,
    sampledCap: Boolean(input.sampledCap),
  };
}
