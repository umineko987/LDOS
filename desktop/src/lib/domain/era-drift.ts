// 画师时代漂移（Era Drift）时间轴计算：
// - 将带 published_at 的资产按半年 / 年度 / 季度分桶；
// - 计算相邻时间桶的风格向量质心余弦漂移（也支持直接消费后端 atlas_worker 产出的 era_drift 载荷）；
// - 统计每个时代的 style_medium 标签升降趋势（risingTags / fadingTags）；
// - 自动定位风格拐点时代，并按选定的 [fromTs, toTs] / [fromYear, toYear] 窗口筛选资产 ID。

import { normalizeTag, tagCategory, type CategoryLookup } from "./captions.ts";
import type { PcaVectors } from "./farthest.ts";
import { classifyTagSlot, resolveTagKnowledge, type KnowledgeLookup } from "./knowledge-types.ts";

export interface EraWindow {
  readonly fromYear?: number;
  readonly toYear?: number;
  readonly fromTs?: number;
  readonly toTs?: number;
}

export const ERA_GRANULARITIES = ["half_year", "year", "quarter"] as const;
export type EraGranularity = (typeof ERA_GRANULARITIES)[number];

export const DEFAULT_TAG_SHIFT_DELTA = 0.12;
export const DEFAULT_VECTOR_INFLECTION_THRESHOLD = 0.15;
export const DEFAULT_TAG_INFLECTION_THRESHOLD = 0.25;

export interface EraDriftAsset {
  readonly assetId: string;
  /** 发布时间（Unix 秒；null/undefined 表示缺失发布时间）。 */
  readonly publishedAt?: number | null;
  readonly tags?: readonly string[];
  /** 直接提供的风格嵌入向量（如 Kaloscope）。 */
  readonly styleVector?: readonly number[] | Float32Array | null;
  /** 若共用 Atlas 量化矩阵，指向 PcaVectors 中的行号。 */
  readonly vectorRow?: number | null;
}

export interface BackendEraDriftBucket {
  readonly key?: string;
  readonly label?: string;
  readonly period?: string;
  readonly start_ts?: number;
  readonly from_ts?: number;
  readonly end_ts?: number;
  readonly to_ts?: number;
  readonly count: number;
  readonly centroid_cosine_drift?: number | null;
  readonly drift_vs_prev?: number | null;
  readonly cosine_drift?: number | null;
  readonly is_inflection?: boolean;
  readonly asset_ids?: readonly string[];
}

export interface BackendEraDriftPayload {
  readonly granularity?: string;
  readonly buckets: readonly BackendEraDriftBucket[];
  readonly inflection_points?: readonly string[];
}

export interface EraTagShift {
  readonly tag: string;
  readonly fromRatio: number;
  readonly toRatio: number;
  readonly delta: number;
}

export interface EraBucket {
  readonly key: string;
  readonly label: string;
  readonly startTs: number;
  readonly endTs: number;
  readonly year: number;
  readonly count: number;
  readonly assetIds: readonly string[];
  readonly vectorCount: number;
  /** 与上一个非空时间桶的风格质心余弦漂移 [0, 2]；首个桶或无向量时为 null。 */
  readonly driftVsPrev: number | null;
  /** 无向量时的 style_medium 标签分布漂移回退值 [0, 1]。 */
  readonly tagDriftVsPrev: number | null;
  readonly isInflection: boolean;
  readonly mediumTagRatios: Readonly<Record<string, number>>;
  readonly topMediumTags: readonly { readonly tag: string; readonly count: number; readonly ratio: number }[];
  readonly risingTags: readonly EraTagShift[];
  readonly fadingTags: readonly EraTagShift[];
}

export interface EraInflection {
  readonly bucketKey: string;
  readonly fromBucketKey: string;
  readonly drift: number;
  readonly metric: "vector_cosine" | "medium_tag_shift";
  readonly inflectionTs: number;
  readonly risingTags: readonly EraTagShift[];
  readonly fadingTags: readonly EraTagShift[];
}

export interface EraDriftReport {
  readonly granularity: EraGranularity;
  readonly source: "computed" | "backend";
  readonly totalAssets: number;
  readonly datedAssets: number;
  readonly undatedAssetIds: readonly string[];
  readonly buckets: readonly EraBucket[];
  readonly inflection: EraInflection | null;
  readonly overallRisingTags: readonly EraTagShift[];
  readonly overallFadingTags: readonly EraTagShift[];
}

export interface EraDriftOptions {
  readonly granularity?: EraGranularity;
  readonly vectors?: PcaVectors | null;
  readonly knowledge?: KnowledgeLookup | null;
  readonly categoryOf?: CategoryLookup;
  readonly minShiftDelta?: number;
  readonly inflectionThreshold?: number;
  readonly backendEraDrift?: BackendEraDriftPayload | null;
}

/** 规范化 Unix 秒时间戳（自动兼容误传毫秒；无效值返回 null）。 */
export function normalizeUnixSeconds(ts: number | null | undefined): number | null {
  if (typeof ts !== "number" || !Number.isFinite(ts) || ts <= 0) return null;
  return ts > 1e11 ? Math.floor(ts / 1000) : Math.floor(ts);
}

export interface EraBucketSpec {
  readonly key: string;
  readonly label: string;
  readonly year: number;
  readonly startTs: number;
  readonly endTs: number;
}

/** 根据 Unix 秒与时间粒度计算所属 UTC 时代桶边界。 */
export function eraBucketSpec(unixSeconds: number, granularity: EraGranularity = "half_year"): EraBucketSpec {
  const date = new Date(unixSeconds * 1000);
  const year = date.getUTCFullYear();
  const month = date.getUTCMonth();

  if (granularity === "year") {
    return {
      key: String(year),
      label: String(year),
      year,
      startTs: Math.floor(Date.UTC(year, 0, 1) / 1000),
      endTs: Math.floor(Date.UTC(year + 1, 0, 1) / 1000) - 1,
    };
  }
  if (granularity === "quarter") {
    const q = Math.floor(month / 3) + 1;
    const startMonth = (q - 1) * 3;
    const key = `${year}-Q${q}`;
    return {
      key,
      label: key,
      year,
      startTs: Math.floor(Date.UTC(year, startMonth, 1) / 1000),
      endTs: Math.floor(Date.UTC(year, startMonth + 3, 1) / 1000) - 1,
    };
  }
  const half = month < 6 ? 1 : 2;
  const startMonth = half === 1 ? 0 : 6;
  const key = `${year}-H${half}`;
  return {
    key,
    label: key,
    year,
    startTs: Math.floor(Date.UTC(year, startMonth, 1) / 1000),
    endTs: Math.floor(Date.UTC(year, startMonth + 6, 1) / 1000) - 1,
  };
}

/** 格式化时间桶展示标签：当桶的 [startTs, endTs] 跨越多个粒度周期时展示完整区间（兼容旧缓存单桶标签与 Python 半开区间 end_ts）。 */
export function formatEraBucketRangeLabel(
  bucket: Pick<EraBucket, "label" | "startTs" | "endTs">,
  granularity: EraGranularity,
): string {
  const baseLabel = bucket.label.trim();
  if (bucket.startTs <= 0 || bucket.endTs <= bucket.startTs) {
    return baseLabel;
  }
  const startLabel = eraBucketSpec(bucket.startTs, granularity).label;
  const endLabel = eraBucketSpec(bucket.endTs - 1, granularity).label;
  if (startLabel !== endLabel && (!baseLabel || baseLabel === startLabel)) {
    return `${startLabel}\u2013${endLabel}`;
  }
  return baseLabel || startLabel;
}

/** 计算两个向量的余弦漂移 `1 - cos(a, b)` ∈ [0, 2]；长度不匹配或零向量返回 null。 */
export function cosineDrift(
  a: readonly number[] | Float32Array,
  b: readonly number[] | Float32Array,
): number | null {
  if (a.length === 0 || a.length !== b.length) return null;
  let dot = 0;
  let normA = 0;
  let normB = 0;
  for (let i = 0; i < a.length; i += 1) {
    const va = a[i]!;
    const vb = b[i]!;
    dot += va * vb;
    normA += va * va;
    normB += vb * vb;
  }
  if (normA <= 0 || normB <= 0) return null;
  const cosine = Math.max(-1, Math.min(1, dot / (Math.sqrt(normA) * Math.sqrt(normB))));
  return Math.max(0, Math.min(2, 1 - cosine));
}

function resolveVector(asset: EraDriftAsset, vectors: PcaVectors | null | undefined): Float32Array | null {
  if (asset.styleVector && asset.styleVector.length > 0) {
    const out = Float32Array.from(asset.styleVector);
    for (let i = 0; i < out.length; i += 1) {
      if (!Number.isFinite(out[i]!)) return null;
    }
    return out;
  }
  if (
    vectors &&
    typeof asset.vectorRow === "number" &&
    Number.isInteger(asset.vectorRow) &&
    asset.vectorRow >= 0 &&
    asset.vectorRow < vectors.count
  ) {
    const { dims, scales, data } = vectors;
    const out = new Float32Array(dims);
    const offset = asset.vectorRow * dims;
    for (let d = 0; d < dims; d += 1) {
      out[d] = data[offset + d]! * scales[d]!;
    }
    return out;
  }
  return null;
}

function computeCentroid(list: readonly Float32Array[]): Float32Array | null {
  if (!list.length) return null;
  const dims = list[0]!.length;
  if (dims === 0) return null;
  const mean = new Float32Array(dims);
  let validCount = 0;
  for (const vec of list) {
    if (vec.length !== dims) continue;
    validCount += 1;
    for (let d = 0; d < dims; d += 1) mean[d]! += vec[d]!;
  }
  if (validCount === 0) return null;
  for (let d = 0; d < dims; d += 1) mean[d]! /= validCount;
  return mean;
}

function extractMediumTags(
  tags: readonly string[] | undefined,
  knowledge: KnowledgeLookup | null | undefined,
  categoryOf: CategoryLookup | undefined,
): { readonly key: string; readonly display: string }[] {
  if (!tags?.length) return [];
  const seen = new Set<string>();
  const result: { key: string; display: string }[] = [];
  for (const raw of tags) {
    const display = raw.trim();
    const key = normalizeTag(display);
    if (!display || !key || seen.has(key)) continue;
    const category = categoryOf ? tagCategory(display, categoryOf) : undefined;
    const known = resolveTagKnowledge(display, knowledge);
    if (known?.imageActionHint === "exclude_image") continue;
    const slot = classifyTagSlot(display, category, knowledge);
    if (slot !== "style_medium" || category === "artist") continue;
    seen.add(key);
    result.push({ key, display });
  }
  return result;
}

interface MediumStats {
  readonly ratios: Record<string, number>;
  readonly displayOf: Map<string, string>;
  readonly topMediumTags: { readonly tag: string; readonly count: number; readonly ratio: number }[];
}

function summarizeMediumTags(
  assets: readonly EraDriftAsset[],
  knowledge: KnowledgeLookup | null | undefined,
  categoryOf: CategoryLookup | undefined,
): MediumStats {
  const counts = new Map<string, { display: string; count: number }>();
  for (const asset of assets) {
    for (const { key, display } of extractMediumTags(asset.tags, knowledge, categoryOf)) {
      const cur = counts.get(key);
      if (cur) cur.count += 1;
      else counts.set(key, { display, count: 1 });
    }
  }
  const total = assets.length;
  const ratios: Record<string, number> = {};
  const displayOf = new Map<string, string>();
  const topMediumTags: { tag: string; count: number; ratio: number }[] = [];

  for (const [key, { display, count }] of counts) {
    const ratio = total > 0 ? count / total : 0;
    ratios[display] = ratio;
    displayOf.set(key, display);
    topMediumTags.push({ tag: display, count, ratio });
  }
  topMediumTags.sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag));
  return { ratios, displayOf, topMediumTags };
}

function computeTagShifts(
  prev: Readonly<Record<string, number>>,
  next: Readonly<Record<string, number>>,
  minDelta: number,
): { readonly risingTags: EraTagShift[]; readonly fadingTags: EraTagShift[]; readonly tagDrift: number | null } {
  const allTags = new Set([...Object.keys(prev), ...Object.keys(next)]);
  if (!allTags.size) return { risingTags: [], fadingTags: [], tagDrift: null };

  const risingTags: EraTagShift[] = [];
  const fadingTags: EraTagShift[] = [];
  let sumAbsDelta = 0;
  let sumMax = 0;

  for (const tag of allTags) {
    const fromRatio = prev[tag] ?? 0;
    const toRatio = next[tag] ?? 0;
    const delta = toRatio - fromRatio;
    sumAbsDelta += Math.abs(delta);
    sumMax += Math.max(fromRatio, toRatio);
    if (delta >= minDelta) {
      risingTags.push({ tag, fromRatio, toRatio, delta });
    } else if (delta <= -minDelta) {
      fadingTags.push({ tag, fromRatio, toRatio, delta });
    }
  }

  risingTags.sort((a, b) => b.delta - a.delta || a.tag.localeCompare(b.tag));
  fadingTags.sort((a, b) => a.delta - b.delta || a.tag.localeCompare(b.tag));
  // |a - b| <= max(a, b) 对所有非负比例成立，因此 sumAbsDelta / sumMax 严格落在 [0, 1]，完全不相交时为 1。
  const tagDrift = sumMax > 0 ? Math.min(1, sumAbsDelta / sumMax) : 0;
  return { risingTags, fadingTags, tagDrift };
}

function detectInflectionIndex(
  buckets: readonly {
    readonly key: string;
    readonly driftVsPrev: number | null;
    readonly tagDriftVsPrev: number | null;
    readonly backendInflection?: boolean;
  }[],
  vectorThreshold: number,
): { readonly index: number; readonly metric: "vector_cosine" | "medium_tag_shift"; readonly drift: number } | null {
  if (buckets.length < 2) return null;

  // 若后端已显式标出拐点，优先采信其中漂移最大者
  const backendMarked = buckets
    .map((bucket, index) => ({ bucket, index }))
    .filter(({ bucket, index }) => index > 0 && bucket.backendInflection);
  if (backendMarked.length > 0) {
    backendMarked.sort(
      (a, b) => (b.bucket.driftVsPrev ?? b.bucket.tagDriftVsPrev ?? 0) - (a.bucket.driftVsPrev ?? a.bucket.tagDriftVsPrev ?? 0),
    );
    const top = backendMarked[0]!;
    const hasVector = top.bucket.driftVsPrev !== null;
    return {
      index: top.index,
      metric: hasVector ? "vector_cosine" : "medium_tag_shift",
      drift: top.bucket.driftVsPrev ?? top.bucket.tagDriftVsPrev ?? 0,
    };
  }

  const vectorTransitions = buckets
    .map((bucket, index) => ({ index, value: bucket.driftVsPrev }))
    .filter((entry): entry is { index: number; value: number } => entry.index > 0 && entry.value !== null);

  const useVector = vectorTransitions.length > 0;
  const transitions = useVector
    ? vectorTransitions
    : buckets
        .map((bucket, index) => ({ index, value: bucket.tagDriftVsPrev }))
        .filter((entry): entry is { index: number; value: number } => entry.index > 0 && entry.value !== null);

  if (!transitions.length) return null;

  let best = transitions[0]!;
  for (const item of transitions) {
    if (item.value > best.value) best = item;
  }

  const threshold = useVector ? vectorThreshold : DEFAULT_TAG_INFLECTION_THRESHOLD;
  if (best.value < threshold) return null;

  if (transitions.length >= 3) {
    const mean = transitions.reduce((sum, item) => sum + item.value, 0) / transitions.length;
    const variance = transitions.reduce((sum, item) => sum + (item.value - mean) ** 2, 0) / transitions.length;
    const std = Math.sqrt(variance);
    if (best.value < mean + 0.5 * std && best.value < threshold * 1.5) return null;
  }

  return {
    index: best.index,
    metric: useVector ? "vector_cosine" : "medium_tag_shift",
    drift: best.value,
  };
}

function parseGranularity(raw: string | undefined, fallback: EraGranularity): EraGranularity {
  if (raw === "year" || raw === "half_year" || raw === "quarter") return raw;
  return fallback;
}

/**
 * 时代漂移分析主函数：
 * - 若传入 `backendEraDrift`，直接复用后端计算的质心余弦漂移并叠加前端 `style_medium` 标签升降分析；
 * - 否则在前端直接将带 `publishedAt` 的资产按粒度分桶、计算风格质心余弦漂移与标签演变并定位拐点。
 */
export function analyzeEraDrift(
  assets: readonly EraDriftAsset[],
  options: EraDriftOptions = {},
): EraDriftReport {
  const minShiftDelta = options.minShiftDelta ?? DEFAULT_TAG_SHIFT_DELTA;
  const inflectionThreshold = options.inflectionThreshold ?? DEFAULT_VECTOR_INFLECTION_THRESHOLD;
  const granularity = parseGranularity(options.backendEraDrift?.granularity, options.granularity ?? "half_year");

  const undatedAssetIds: string[] = [];
  const datedAssetsList: { readonly asset: EraDriftAsset; readonly ts: number }[] = [];

  for (const asset of assets) {
    const ts = normalizeUnixSeconds(asset.publishedAt);
    if (ts === null) undatedAssetIds.push(asset.assetId);
    else datedAssetsList.push({ asset, ts });
  }

  interface DraftBucket {
    readonly key: string;
    readonly label: string;
    readonly startTs: number;
    readonly endTs: number;
    readonly year: number;
    readonly count: number;
    readonly assetIds: readonly string[];
    readonly vectorCount: number;
    readonly driftVsPrev: number | null;
    readonly tagDriftVsPrev: number | null;
    readonly backendInflection: boolean;
    readonly mediumTagRatios: Readonly<Record<string, number>>;
    readonly topMediumTags: readonly { readonly tag: string; readonly count: number; readonly ratio: number }[];
    readonly risingTags: readonly EraTagShift[];
    readonly fadingTags: readonly EraTagShift[];
  }

  const drafts: DraftBucket[] = [];
  const source: "computed" | "backend" = options.backendEraDrift ? "backend" : "computed";

  if (options.backendEraDrift) {
    const inflectionSet = new Set(options.backendEraDrift.inflection_points ?? []);
    const assetById = new Map(assets.map((asset) => [asset.assetId, asset] as const));

    const sortedBackend = [...options.backendEraDrift.buckets].sort(
      (a, b) => (a.start_ts ?? a.from_ts ?? 0) - (b.start_ts ?? b.from_ts ?? 0),
    );

    let prevRatios: Readonly<Record<string, number>> | null = null;
    for (let i = 0; i < sortedBackend.length; i += 1) {
      const raw = sortedBackend[i]!;
      const startTs = normalizeUnixSeconds(raw.start_ts ?? raw.from_ts) ?? 0;
      const endTs = normalizeUnixSeconds(raw.end_ts ?? raw.to_ts) ?? startTs;
      const key = (raw.key ?? raw.label ?? raw.period ?? String(i)).trim();
      const label = (raw.label ?? raw.key ?? raw.period ?? key).trim();
      const year = startTs > 0 ? new Date(startTs * 1000).getUTCFullYear() : 0;

      const matchedAssets: EraDriftAsset[] = raw.asset_ids?.length
        ? raw.asset_ids.map((id) => assetById.get(id)).filter((a): a is EraDriftAsset => a !== undefined)
        : datedAssetsList.filter(({ ts }) => ts >= startTs && ts <= endTs).map(({ asset }) => asset);

      const medium = summarizeMediumTags(matchedAssets, options.knowledge, options.categoryOf);
      const shifts = prevRatios
        ? computeTagShifts(prevRatios, medium.ratios, minShiftDelta)
        : { risingTags: [], fadingTags: [], tagDrift: null };
      prevRatios = medium.ratios;

      const rawDrift = raw.centroid_cosine_drift ?? raw.drift_vs_prev ?? raw.cosine_drift ?? null;
      const driftVsPrev = i > 0 && typeof rawDrift === "number" && Number.isFinite(rawDrift) ? rawDrift : null;

      drafts.push({
        key,
        label,
        startTs,
        endTs,
        year,
        count: raw.count,
        assetIds: raw.asset_ids ? [...raw.asset_ids] : matchedAssets.map((a) => a.assetId),
        vectorCount: raw.count,
        driftVsPrev,
        tagDriftVsPrev: i > 0 ? shifts.tagDrift : null,
        backendInflection: Boolean(raw.is_inflection || inflectionSet.has(key) || inflectionSet.has(label)),
        mediumTagRatios: medium.ratios,
        topMediumTags: medium.topMediumTags,
        risingTags: shifts.risingTags,
        fadingTags: shifts.fadingTags,
      });
    }
  } else {
    const grouped = new Map<string, { spec: EraBucketSpec; assets: EraDriftAsset[] }>();
    for (const { asset, ts } of datedAssetsList) {
      const spec = eraBucketSpec(ts, granularity);
      let entry = grouped.get(spec.key);
      if (!entry) {
        entry = { spec, assets: [] };
        grouped.set(spec.key, entry);
      }
      entry.assets.push(asset);
    }

    const ordered = [...grouped.values()].sort((a, b) => a.spec.startTs - b.spec.startTs);
    let prevCentroid: Float32Array | null = null;
    let prevRatios: Readonly<Record<string, number>> | null = null;

    for (let i = 0; i < ordered.length; i += 1) {
      const { spec, assets: bucketAssets } = ordered[i]!;
      const vecs = bucketAssets
        .map((asset) => resolveVector(asset, options.vectors))
        .filter((v): v is Float32Array => v !== null);
      const centroid = computeCentroid(vecs);
      const driftVsPrev = prevCentroid && centroid ? cosineDrift(prevCentroid, centroid) : null;
      if (centroid) prevCentroid = centroid;

      const medium = summarizeMediumTags(bucketAssets, options.knowledge, options.categoryOf);
      const shifts = prevRatios
        ? computeTagShifts(prevRatios, medium.ratios, minShiftDelta)
        : { risingTags: [], fadingTags: [], tagDrift: null };
      prevRatios = medium.ratios;

      drafts.push({
        key: spec.key,
        label: spec.label,
        startTs: spec.startTs,
        endTs: spec.endTs,
        year: spec.year,
        count: bucketAssets.length,
        assetIds: bucketAssets.map((a) => a.assetId),
        vectorCount: vecs.length,
        driftVsPrev,
        tagDriftVsPrev: i > 0 ? shifts.tagDrift : null,
        backendInflection: false,
        mediumTagRatios: medium.ratios,
        topMediumTags: medium.topMediumTags,
        risingTags: shifts.risingTags,
        fadingTags: shifts.fadingTags,
      });
    }
  }

  const detected = options.backendEraDrift && !drafts.some((bucket) => bucket.backendInflection)
    ? null
    : detectInflectionIndex(drafts, inflectionThreshold);
  const buckets: EraBucket[] = drafts.map((draft, index) => ({
    key: draft.key,
    label: draft.label,
    startTs: draft.startTs,
    endTs: draft.endTs,
    year: draft.year,
    count: draft.count,
    assetIds: draft.assetIds,
    vectorCount: draft.vectorCount,
    driftVsPrev: draft.driftVsPrev,
    tagDriftVsPrev: draft.tagDriftVsPrev,
    isInflection: detected !== null && detected.index === index,
    mediumTagRatios: draft.mediumTagRatios,
    topMediumTags: draft.topMediumTags,
    risingTags: draft.risingTags,
    fadingTags: draft.fadingTags,
  }));

  const inflection: EraInflection | null =
    detected !== null
      ? {
          bucketKey: buckets[detected.index]!.key,
          fromBucketKey: buckets[detected.index - 1]!.key,
          drift: detected.drift,
          metric: detected.metric,
          inflectionTs: buckets[detected.index]!.startTs,
          risingTags: buckets[detected.index]!.risingTags,
          fadingTags: buckets[detected.index]!.fadingTags,
        }
      : null;

  const overallShifts =
    buckets.length >= 2
      ? computeTagShifts(buckets[0]!.mediumTagRatios, buckets[buckets.length - 1]!.mediumTagRatios, minShiftDelta)
      : { risingTags: [], fadingTags: [], tagDrift: null };

  return {
    granularity,
    source,
    totalAssets: assets.length,
    datedAssets: datedAssetsList.length,
    undatedAssetIds,
    buckets,
    inflection,
    overallRisingTags: overallShifts.risingTags,
    overallFadingTags: overallShifts.fadingTags,
  };
}

export interface EraBounds {
  readonly fromTs: number | null;
  readonly toTs: number | null;
}

/** 将 EraWindow（支持 fromTs/toTs 或 fromYear/toYear）解析为规范化的闭区间 Unix 秒边界。 */
export function resolveEraWindowBounds(window: EraWindow | null | undefined): EraBounds {
  if (!window) return { fromTs: null, toTs: null };
  let fromTs = normalizeUnixSeconds(window.fromTs);
  let toTs = normalizeUnixSeconds(window.toTs);

  let fromYear =
    typeof window.fromYear === "number" && Number.isFinite(window.fromYear) ? Math.round(window.fromYear) : null;
  let toYear =
    typeof window.toYear === "number" && Number.isFinite(window.toYear) ? Math.round(window.toYear) : null;
  if (fromYear !== null && toYear !== null && fromYear > toYear) {
    [fromYear, toYear] = [toYear, fromYear];
  }

  if (fromTs === null && fromYear !== null) {
    fromTs = Math.floor(Date.UTC(fromYear, 0, 1) / 1000);
  }
  if (toTs === null && toYear !== null) {
    toTs = Math.floor(Date.UTC(toYear + 1, 0, 1) / 1000) - 1;
  }
  if (fromTs !== null && toTs !== null && fromTs > toTs) {
    [fromTs, toTs] = [toTs, fromTs];
  }
  return { fromTs, toTs };
}

export interface EraFilterResult {
  readonly includedAssetIds: readonly string[];
  readonly excludedAssetIds: readonly string[];
  readonly undatedAssetIds: readonly string[];
  readonly bounds: EraBounds;
}

/**
 * 按选定的 [fromTs, toTs] 时代窗口过滤资产 ID；
 * `window` 为 null 或无任何起止边界时保留全部资产；缺失发布时间的资产默认保留（`includeUndated: true`），
 * 仅在显式传入 `{ includeUndated: false }` 时才将其排除。
 */
export function filterAssetIdsByEraWindow(
  assets: readonly Pick<EraDriftAsset, "assetId" | "publishedAt">[],
  window: EraWindow | null | undefined,
  options: { readonly includeUndated?: boolean } = {},
): EraFilterResult {
  const bounds = resolveEraWindowBounds(window);
  const includeUndated = options.includeUndated ?? true;
  const hasFilter = bounds.fromTs !== null || bounds.toTs !== null;

  const includedAssetIds: string[] = [];
  const excludedAssetIds: string[] = [];
  const undatedAssetIds: string[] = [];

  for (const asset of assets) {
    const ts = normalizeUnixSeconds(asset.publishedAt);
    if (ts === null) {
      undatedAssetIds.push(asset.assetId);
      if (!hasFilter || includeUndated) includedAssetIds.push(asset.assetId);
      else excludedAssetIds.push(asset.assetId);
      continue;
    }
    const afterStart = bounds.fromTs === null || ts >= bounds.fromTs;
    const beforeEnd = bounds.toTs === null || ts <= bounds.toTs;
    if (afterStart && beforeEnd) includedAssetIds.push(asset.assetId);
    else excludedAssetIds.push(asset.assetId);
  }

  return { includedAssetIds, excludedAssetIds, undatedAssetIds, bounds };
}

/** 从选中的起止时代桶构造时代筛选窗口对象。 */
export function eraWindowFromBuckets(
  fromBucket: Pick<EraBucket, "startTs" | "endTs" | "year">,
  toBucket: Pick<EraBucket, "startTs" | "endTs" | "year"> = fromBucket,
): EraWindow {
  const start = fromBucket.startTs <= toBucket.startTs ? fromBucket : toBucket;
  const end = fromBucket.endTs >= toBucket.endTs ? fromBucket : toBucket;
  return {
    fromYear: start.year,
    toYear: end.year,
    fromTs: start.startTs,
    toTs: end.endTs,
  };
}
