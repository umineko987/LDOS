// 图谱审查工作台的纯逻辑：关注队列归集、向量/空间近邻查找、核心样图锚点、排序筛选与标签对比。
//
// 所有函数均不依赖 DOM 或组件状态，直接消费 AtlasModel，供网格检视、保留/待移除分栏、
// 并排同步缩放对照以及全屏查看器复用。

import type { SameFaceAuditResponse } from "#lib/api/queries/knowledge.ts";
import type { AtlasModel, FlagState } from "./atlas-model.ts";
import { clusterMembers, isRemoved } from "./atlas-model.ts";
import { keepTarget } from "./atlas-ops.ts";
import type { DatasetCoverageReport } from "./coverage.ts";

export type AttentionQueueKind =
  | "selection"
  | "over_cluster"
  | "outliers"
  | "style_far"
  | "same_face"
  | "form_tail"
  | "form_dominant"
  | "era_window"
  | "cluster"
  | "removed";

export type AttentionSeverity = "high" | "warn" | "info" | "neutral";
export type CompareRefMode = "nearest_kept" | "core_reference" | "queue_peers" | "custom";
export type ReviewSortMode =
  | "attention"
  | "outlier_desc"
  | "style_dist_desc"
  | "date_desc"
  | "date_asc"
  | "cluster"
  | "name";
export type ReviewFilterMode = "all" | "drop" | "keep";
export type ReviewSubView = "grid" | "split" | "compare";
export type ReviewCardSize = "sm" | "md" | "lg";

export interface AttentionQueue {
  readonly id: string;
  readonly kind: AttentionQueueKind;
  readonly label: string;
  readonly detail: string;
  readonly severity: AttentionSeverity;
  readonly indices: readonly number[];
  readonly defaultRefMode: CompareRefMode;
  readonly defaultSubView: ReviewSubView;
  readonly removedMode?: boolean;
  readonly suggestedKeepCount?: number;
  readonly initialDropIndices?: readonly number[];
  readonly clusterId?: number;
}

export interface EraWindowReviewDraft {
  readonly label: string;
  readonly includedIndices: readonly number[];
  readonly excludedIndices: readonly number[];
}

export interface AttentionQueueLabels {
  readonly selection: (count: number) => string;
  readonly selectionDetail: string;
  readonly overCluster: (name: string) => string;
  readonly overClusterDetail: (sharePercent: number, keep: number) => string;
  readonly outliers: string;
  readonly outliersDetail: (count: number, maxScore: string) => string;
  readonly styleFar: string;
  readonly styleFarDetail: (count: number, minDist: string) => string;
  readonly sameFace: (id: number) => string;
  readonly sameFaceDetail: (sharePercent: number, distance: string) => string;
  readonly formTail: (name: string) => string;
  readonly formTailDetail: (count: number) => string;
  readonly formDominant: (name: string) => string;
  readonly formDominantDetail: (sharePercent: number) => string;
  readonly eraWindow: (label: string) => string;
  readonly eraWindowDetail: (keepCount: number, dropCount: number) => string;
  readonly removed: string;
  readonly removedDetail: (count: number) => string;
}

export interface BuildAttentionQueuesInput {
  readonly model: AtlasModel;
  readonly pending: Pick<FlagState, "pendingRemoved" | "pendingRestored">;
  readonly liveTotal: number;
  readonly selectedLive: readonly number[];
  readonly coverage?: DatasetCoverageReport | null;
  readonly sameFaceAudit?: SameFaceAuditResponse | null;
  readonly eraDraft?: EraWindowReviewDraft | null;
  readonly clusterLabel: (clusterId: number) => string;
  readonly labels: AttentionQueueLabels;
}

export interface NearestMatch {
  readonly index: number;
  readonly distance: number;
  readonly fromVectors: boolean;
}

export type ComparePeerRole = "nearest_kept" | "style_core" | "cluster_core" | "queue_peer" | "pinned";

export interface ComparePeer {
  readonly index: number;
  readonly role: ComparePeerRole;
  readonly distance: number | null;
}

export interface TagDiffResult {
  readonly shared: readonly string[];
  readonly onlyFocus: readonly string[];
  readonly onlyPeer: readonly string[];
}

export interface ProvenanceTimestampLookup {
  readonly [assetId: string]: { readonly published_at?: number | null } | undefined;
}

/** 找出画风偏离最远的活跃图（画风透镜中超过 P85 / P90 的远端边缘，按距离降序）。 */
export function findStyleFarIndices(
  model: AtlasModel,
  pending: Pick<FlagState, "pendingRemoved" | "pendingRestored">,
): number[] {
  if (model.lens !== "style" || !model.hasStyleDistance) return [];
  const entries: { index: number; dist: number }[] = [];
  for (let i = 0; i < model.count; i += 1) {
    if (isRemoved(model, pending, i)) continue;
    const dist = model.styleDistance[i]!;
    if (Number.isFinite(dist)) entries.push({ index: i, dist });
  }
  if (entries.length < 4) return [];
  entries.sort((a, b) => b.dist - a.dist || a.index - b.index);
  const maxDist = entries[0]!.dist;
  const minDist = entries[entries.length - 1]!.dist;
  if (maxDist - minDist <= 1e-6) return [];

  const p85Idx = Math.max(0, Math.floor((entries.length - 1) * 0.15));
  const summaryP90 = model.styleSummary?.p90_centroid_distance;
  const threshold =
    typeof summaryP90 === "number" && Number.isFinite(summaryP90) && summaryP90 > minDist
      ? Math.min(summaryP90, entries[p85Idx]!.dist)
      : entries[p85Idx]!.dist;
  const maxTake = Math.min(entries.length, Math.max(8, Math.ceil(entries.length * 0.25)));
  const picked = entries.filter((item) => item.dist >= threshold).slice(0, maxTake);
  if (!picked.length) return [entries[0]!.index];
  return picked.map((item) => item.index);
}

/** 汇集当前图谱上所有程序指出的关注队列与用户选区，供审查台左侧导航和顶栏直达。 */
export function buildAttentionQueues(input: BuildAttentionQueuesInput): AttentionQueue[] {
  const { model, pending, liveTotal, selectedLive, coverage, sameFaceAudit, eraDraft, clusterLabel, labels } = input;
  const queues: AttentionQueue[] = [];
  const isLive = (index: number) => !isRemoved(model, pending, index);

  if (selectedLive.length > 0) {
    queues.push({
      id: "selection",
      kind: "selection",
      label: labels.selection(selectedLive.length),
      detail: labels.selectionDetail,
      severity: "info",
      indices: [...selectedLive],
      defaultRefMode: "nearest_kept",
      defaultSubView: "grid",
    });
  }

  if (eraDraft && (eraDraft.includedIndices.length > 0 || eraDraft.excludedIndices.length > 0)) {
    const combined = [...eraDraft.excludedIndices, ...eraDraft.includedIndices].filter(isLive);
    const dropIndices = eraDraft.excludedIndices.filter(isLive);
    if (combined.length > 0) {
      queues.push({
        id: "era-window",
        kind: "era_window",
        label: labels.eraWindow(eraDraft.label),
        detail: labels.eraWindowDetail(combined.length - dropIndices.length, dropIndices.length),
        severity: dropIndices.length > 0 ? "warn" : "info",
        indices: combined,
        defaultRefMode: "core_reference",
        defaultSubView: dropIndices.length > 0 ? "split" : "grid",
        initialDropIndices: dropIndices,
      });
    }
  }

  const overClusters = model.clusterList
    .filter((cluster) => cluster.overRepresented && cluster.liveSize > 0)
    .sort((a, b) => b.liveShare - a.liveShare || a.id - b.id);
  for (const cluster of overClusters) {
    const members = clusterMembers(model, cluster.id, isLive);
    if (!members.length) continue;
    const targetKeep = keepTarget(liveTotal, members.length, model.shareThreshold);
    const name = clusterLabel(cluster.id);
    queues.push({
      id: `over:${cluster.id}`,
      kind: "over_cluster",
      label: labels.overCluster(name),
      detail: labels.overClusterDetail(Math.round(cluster.liveShare * 100), targetKeep),
      severity: "warn",
      indices: members,
      defaultRefMode: "nearest_kept",
      defaultSubView: model.vectors ? "split" : "grid",
      suggestedKeepCount: targetKeep,
      clusterId: cluster.id,
    });
  }

  const liveOutliers = model.outliers.filter(isLive);
  if (liveOutliers.length > 0) {
    const maxScore = model.outlier[liveOutliers[0]!] ?? 0;
    queues.push({
      id: "outliers",
      kind: "outliers",
      label: labels.outliers,
      detail: labels.outliersDetail(liveOutliers.length, maxScore.toFixed(2)),
      severity: "warn",
      indices: liveOutliers,
      defaultRefMode: "core_reference",
      defaultSubView: "grid",
    });
  }

  const styleFar = findStyleFarIndices(model, pending);
  if (styleFar.length > 0) {
    const lowestShown = model.styleDistance[styleFar[styleFar.length - 1]!] ?? 0;
    queues.push({
      id: "style-far",
      kind: "style_far",
      label: labels.styleFar,
      detail: labels.styleFarDetail(styleFar.length, lowestShown.toFixed(3)),
      severity: "warn",
      indices: styleFar,
      defaultRefMode: "core_reference",
      defaultSubView: "grid",
    });
  }

  if (sameFaceAudit && sameFaceAudit.status !== "none" && sameFaceAudit.clusters.length > 0) {
    for (const cluster of sameFaceAudit.clusters) {
      const indices: number[] = [];
      for (const assetId of cluster.asset_ids) {
        const idx = model.indexOf.get(assetId);
        if (idx !== undefined && isLive(idx)) indices.push(idx);
      }
      if (!indices.length) continue;
      queues.push({
        id: `same-face:${cluster.cluster_id}`,
        kind: "same_face",
        label: labels.sameFace(cluster.cluster_id + 1),
        detail: labels.sameFaceDetail(Math.round(cluster.share * 100), cluster.mean_internal_distance.toFixed(3)),
        severity: sameFaceAudit.concentration_risk === "high" ? "high" : "warn",
        indices,
        defaultRefMode: "queue_peers",
        defaultSubView: indices.length <= 4 ? "compare" : "grid",
        suggestedKeepCount: Math.max(1, Math.min(2, indices.length)),
      });
    }
  }

  if (coverage && !coverage.naturalLanguageMode && coverage.forms.clusters.length > 0) {
    for (const form of coverage.forms.clusters) {
      if (form.status === "balanced") continue;
      const indices: number[] = [];
      for (const assetId of form.assetIds) {
        const idx = model.indexOf.get(assetId);
        if (idx !== undefined && isLive(idx)) indices.push(idx);
      }
      if (!indices.length) continue;
      const isTail = form.status === "tail";
      queues.push({
        id: `form:${form.clusterId}`,
        kind: isTail ? "form_tail" : "form_dominant",
        label: isTail ? labels.formTail(form.label) : labels.formDominant(form.label),
        detail: isTail ? labels.formTailDetail(indices.length) : labels.formDominantDetail(Math.round(form.share * 100)),
        severity: "warn",
        indices,
        defaultRefMode: isTail ? "core_reference" : "nearest_kept",
        defaultSubView: "grid",
        suggestedKeepCount: isTail ? undefined : Math.max(1, Math.round(indices.length * 0.5)),
        clusterId: typeof form.clusterId === "number" ? form.clusterId : undefined,
      });
    }
  }

  const removedIndices: number[] = [];
  for (let i = 0; i < model.count; i += 1) {
    if (isRemoved(model, pending, i)) removedIndices.push(i);
  }
  if (removedIndices.length > 0) {
    queues.push({
      id: "removed",
      kind: "removed",
      label: labels.removed,
      detail: labels.removedDetail(removedIndices.length),
      severity: "neutral",
      indices: removedIndices,
      defaultRefMode: "core_reference",
      defaultSubView: "grid",
      removedMode: true,
    });
  }

  return queues;
}

/** 计算两个点在解码 PCA 向量空间中的欧氏距离平方；向量不可用或越界时返回 null。 */
export function vectorDistanceSq(model: AtlasModel, indexA: number, indexB: number): number | null {
  const vectors = model.vectors;
  if (!vectors) return null;
  const rowA = model.vectorRow[indexA];
  const rowB = model.vectorRow[indexB];
  if (rowA === undefined || rowB === undefined || rowA < 0 || rowB < 0 || rowA >= vectors.count || rowB >= vectors.count) {
    return null;
  }
  const { dims, scales, data } = vectors;
  const offA = rowA * dims;
  const offB = rowB * dims;
  let sum = 0;
  for (let d = 0; d < dims; d += 1) {
    const delta = (data[offA + d]! - data[offB + d]!) * scales[d]!;
    sum += delta * delta;
  }
  return sum;
}

/** 2D 布局坐标欧氏距离平方（向量缺失时的退化方案）。 */
function positionDistanceSq(model: AtlasModel, indexA: number, indexB: number): number {
  const dx = model.positions[indexA * 2]! - model.positions[indexB * 2]!;
  const dy = model.positions[indexA * 2 + 1]! - model.positions[indexB * 2 + 1]!;
  return dx * dx + dy * dy;
}

/** 在候选集中找出离 `targetIndex` 最近的 `k` 张图（优先高维向量距离，无向量时退回 2D 坐标）。 */
export function findNearestIndices(
  model: AtlasModel,
  targetIndex: number,
  candidates: readonly number[],
  k: number,
): NearestMatch[] {
  const limit = Math.max(0, Math.floor(k));
  if (limit === 0 || targetIndex < 0 || targetIndex >= model.count || !candidates.length) return [];
  const seen = new Set<number>([targetIndex]);
  const scored: NearestMatch[] = [];
  for (const candidate of candidates) {
    if (candidate < 0 || candidate >= model.count || seen.has(candidate)) continue;
    seen.add(candidate);
    const vecSq = vectorDistanceSq(model, targetIndex, candidate);
    if (vecSq !== null) {
      scored.push({ index: candidate, distance: Math.sqrt(vecSq), fromVectors: true });
    } else {
      scored.push({ index: candidate, distance: Math.sqrt(positionDistanceSq(model, targetIndex, candidate)), fromVectors: false });
    }
  }
  scored.sort((a, b) => {
    if (a.fromVectors !== b.fromVectors) return a.fromVectors ? -1 : 1;
    return a.distance - b.distance || a.index - b.index;
  });
  return scored.slice(0, limit);
}

/**
 * 为离群图或画风偏离图挑选最具代表性的参照样图：
 * - 画风视图且有 styleDistance：选全集距离画风核心质心最近的图（主画风锚点）；
 * - 构图视图：优先选所属簇的 medoid 与离簇心最近的低离群成员，孤立簇则退回全集最大簇的 medoid。
 */
export function findCoreReferenceAnchors(
  model: AtlasModel,
  targetIndex: number,
  pending: Pick<FlagState, "pendingRemoved" | "pendingRestored">,
  k: number,
): ComparePeer[] {
  const limit = Math.max(0, Math.floor(k));
  if (limit === 0 || targetIndex < 0 || targetIndex >= model.count) return [];
  const isLive = (idx: number) => idx >= 0 && idx < model.count && idx !== targetIndex && !isRemoved(model, pending, idx);

  if (model.lens === "style" && model.hasStyleDistance) {
    const core: { index: number; dist: number }[] = [];
    for (let i = 0; i < model.count; i += 1) {
      if (!isLive(i)) continue;
      const dist = model.styleDistance[i]!;
      if (Number.isFinite(dist)) core.push({ index: i, dist });
    }
    if (core.length > 0) {
      core.sort((a, b) => a.dist - b.dist || a.index - b.index);
      return core.slice(0, limit).map((item) => ({ index: item.index, role: "style_core", distance: item.dist }));
    }
  }

  const chosen: ComparePeer[] = [];
  const used = new Set<number>([targetIndex]);
  const targetClusterId = model.clusters[targetIndex]!;
  const targetCluster = model.clusterList.find((c) => c.id === targetClusterId);

  if (targetCluster && isLive(targetCluster.medoid) && !used.has(targetCluster.medoid)) {
    used.add(targetCluster.medoid);
    const vecSq = vectorDistanceSq(model, targetIndex, targetCluster.medoid);
    chosen.push({
      index: targetCluster.medoid,
      role: "cluster_core",
      distance: vecSq !== null ? Math.sqrt(vecSq) : Math.sqrt(positionDistanceSq(model, targetIndex, targetCluster.medoid)),
    });
  }

  if (chosen.length < limit && targetCluster) {
    const peers = clusterMembers(model, targetClusterId, (idx) => isLive(idx) && !used.has(idx));
    peers.sort((a, b) => {
      const da = Math.hypot(model.positions[a * 2]! - targetCluster.x, model.positions[a * 2 + 1]! - targetCluster.y);
      const db = Math.hypot(model.positions[b * 2]! - targetCluster.x, model.positions[b * 2 + 1]! - targetCluster.y);
      return model.outlier[a]! - model.outlier[b]! || da - db || a - b;
    });
    for (const idx of peers) {
      if (chosen.length >= limit) break;
      used.add(idx);
      const vecSq = vectorDistanceSq(model, targetIndex, idx);
      chosen.push({
        index: idx,
        role: "cluster_core",
        distance: vecSq !== null ? Math.sqrt(vecSq) : Math.sqrt(positionDistanceSq(model, targetIndex, idx)),
      });
    }
  }

  // 如果目标图在孤立单图簇里，补入全集最大簇的代表样图。
  if (chosen.length < limit) {
    const largest = [...model.clusterList].sort((a, b) => b.liveSize - a.liveSize || a.id - b.id);
    for (const cluster of largest) {
      if (chosen.length >= limit) break;
      if (isLive(cluster.medoid) && !used.has(cluster.medoid)) {
        used.add(cluster.medoid);
        const vecSq = vectorDistanceSq(model, targetIndex, cluster.medoid);
        chosen.push({
          index: cluster.medoid,
          role: "cluster_core",
          distance: vecSq !== null ? Math.sqrt(vecSq) : Math.sqrt(positionDistanceSq(model, targetIndex, cluster.medoid)),
        });
      }
    }
  }

  return chosen;
}

export interface PickComparePeersInput {
  readonly model: AtlasModel;
  readonly focusIndex: number;
  readonly mode: CompareRefMode;
  readonly pending: Pick<FlagState, "pendingRemoved" | "pendingRestored">;
  readonly queueIndices: readonly number[];
  readonly stagedDropIds: ReadonlySet<string>;
  readonly customPinnedIndices: readonly number[];
  readonly maxPeers?: number;
}

/** 按当前对照策略挑选最多 3 张并排参照图。 */
export function pickComparePeers(input: PickComparePeersInput): ComparePeer[] {
  const { model, focusIndex, mode, pending, queueIndices, stagedDropIds, customPinnedIndices, maxPeers = 3 } = input;
  if (focusIndex < 0 || focusIndex >= model.count || maxPeers <= 0) return [];
  const isLive = (idx: number) => !isRemoved(model, pending, idx);

  if (mode === "custom") {
    const out: ComparePeer[] = [];
    const seen = new Set<number>([focusIndex]);
    for (const idx of customPinnedIndices) {
      if (idx < 0 || idx >= model.count || seen.has(idx)) continue;
      seen.add(idx);
      const vecSq = vectorDistanceSq(model, focusIndex, idx);
      out.push({
        index: idx,
        role: "pinned",
        distance: vecSq !== null ? Math.sqrt(vecSq) : Math.sqrt(positionDistanceSq(model, focusIndex, idx)),
      });
      if (out.length >= maxPeers) break;
    }
    return out;
  }

  if (mode === "core_reference") {
    return findCoreReferenceAnchors(model, focusIndex, pending, maxPeers);
  }

  if (mode === "queue_peers") {
    return findNearestIndices(model, focusIndex, queueIndices, maxPeers).map((match) => ({
      index: match.index,
      role: "queue_peer",
      distance: match.distance,
    }));
  }

  // mode === "nearest_kept"：优先在当前队列的「保留」成员里找最近邻，没有时退回全集保留图。
  const keptInQueue = queueIndices.filter(
    (idx) => idx !== focusIndex && isLive(idx) && !stagedDropIds.has(model.ids[idx]!),
  );
  if (keptInQueue.length > 0) {
    return findNearestIndices(model, focusIndex, keptInQueue, maxPeers).map((match) => ({
      index: match.index,
      role: "nearest_kept",
      distance: match.distance,
    }));
  }
  const allKept: number[] = [];
  for (let i = 0; i < model.count; i += 1) {
    if (i !== focusIndex && isLive(i) && !stagedDropIds.has(model.ids[i]!)) allKept.push(i);
  }
  return findNearestIndices(model, focusIndex, allKept, maxPeers).map((match) => ({
    index: match.index,
    role: "nearest_kept",
    distance: match.distance,
  }));
}

/** 读取点的发布时间（秒级 Unix 时间戳；未知返回 NaN）。 */
export function publishedAtOf(
  model: AtlasModel,
  index: number,
  provenanceByAsset?: ProvenanceTimestampLookup,
): number {
  const direct = model.publishedAt[index]!;
  if (Number.isFinite(direct)) return direct;
  const raw = provenanceByAsset?.[model.ids[index]!]?.published_at;
  if (typeof raw === "number" && Number.isFinite(raw) && raw > 0) {
    return raw > 1e11 ? Math.floor(raw / 1000) : Math.floor(raw);
  }
  return Number.NaN;
}

/** 对审查集合按指定维度排序（不修改原数组）。 */
export function sortReviewIndices(
  model: AtlasModel,
  indices: readonly number[],
  mode: ReviewSortMode,
  provenanceByAsset?: ProvenanceTimestampLookup,
): number[] {
  const out = [...indices];
  if (mode === "attention") return out;

  const order = new Map<number, number>();
  indices.forEach((idx, pos) => order.set(idx, pos));
  const fallback = (a: number, b: number) => (order.get(a) ?? a) - (order.get(b) ?? b);

  out.sort((a, b) => {
    switch (mode) {
      case "outlier_desc":
        return (model.outlier[b]! - model.outlier[a]!) || fallback(a, b);
      case "style_dist_desc": {
        const da = model.styleDistance[a]!;
        const db = model.styleDistance[b]!;
        const fa = Number.isFinite(da);
        const fb = Number.isFinite(db);
        if (fa !== fb) return fa ? -1 : 1;
        return (fa ? db - da : 0) || fallback(a, b);
      }
      case "date_desc":
      case "date_asc": {
        const ta = publishedAtOf(model, a, provenanceByAsset);
        const tb = publishedAtOf(model, b, provenanceByAsset);
        const fa = Number.isFinite(ta);
        const fb = Number.isFinite(tb);
        if (fa !== fb) return fa ? -1 : 1;
        if (!fa) return fallback(a, b);
        return (mode === "date_desc" ? tb - ta : ta - tb) || fallback(a, b);
      }
      case "cluster":
        return (model.clusters[a]! - model.clusters[b]!) || (model.outlier[b]! - model.outlier[a]!) || fallback(a, b);
      case "name": {
        const na = model.names[a] ?? model.ids[a]!;
        const nb = model.names[b] ?? model.ids[b]!;
        return na.localeCompare(nb) || fallback(a, b);
      }
    }
  });
  return out;
}

/** 按暂存状态筛选（全部 / 待移除 / 保留）。 */
export function filterReviewIndices(
  model: AtlasModel,
  indices: readonly number[],
  filter: ReviewFilterMode,
  stagedIds: ReadonlySet<string>,
): number[] {
  if (filter === "all") return [...indices];
  const wantMarked = filter === "drop";
  return indices.filter((index) => stagedIds.has(model.ids[index]!) === wantMarked);
}

/** 判断关注队列是否适合展示「最远点多样性抽稀（只留差异最大的 N 张）」控件。 */
export function supportsDiversitySampling(kind: AttentionQueueKind): boolean {
  return (
    kind === "over_cluster" ||
    kind === "same_face" ||
    kind === "form_dominant" ||
    kind === "cluster" ||
    kind === "selection"
  );
}

/** 统计单个关注队列当前已暂存的待移除（或已移除队列中的待恢复）张数。 */
export function countQueueStagedMarks(
  model: AtlasModel,
  queue: Pick<AttentionQueue, "indices" | "removedMode">,
  stagedDropIds: ReadonlySet<string>,
  stagedRestoreIds: ReadonlySet<string>,
): number {
  const target = queue.removedMode ? stagedRestoreIds : stagedDropIds;
  if (target.size === 0) return 0;
  let count = 0;
  for (const idx of queue.indices) {
    const aid = model.ids[idx];
    if (aid !== undefined && target.has(aid)) count += 1;
  }
  return count;
}

export interface BuildReferencePairMapInput {
  readonly model: AtlasModel;
  readonly indices: readonly number[];
  readonly queueKind: AttentionQueueKind;
  readonly defaultRefMode: CompareRefMode;
  readonly pending: Pick<FlagState, "pendingRemoved" | "pendingRestored">;
  readonly stagedDropIds: ReadonlySet<string>;
}

/**
 * 为队列内每张图片预计算一张「最佳配对参照图」，供列表卡片脚标、留/删对照联动高亮与右侧同屏对照镜使用：
 * - 若该图当前被标为待移除，优先配对「最相近的已保留图」，直观解释为什么可以放心移除；
 * - 否则按队列性质配对核心基准图（离群/画风偏离/长尾）或同组最近保留图。
 */
export function buildReferencePairMap(input: BuildReferencePairMapInput): Map<number, ComparePeer> {
  const { model, indices, queueKind, defaultRefMode, pending, stagedDropIds } = input;
  const out = new Map<number, ComparePeer>();
  if (!indices.length) return out;

  const preferCore =
    queueKind === "outliers" ||
    queueKind === "style_far" ||
    queueKind === "form_tail" ||
    defaultRefMode === "core_reference";

  for (const idx of indices) {
    if (idx < 0 || idx >= model.count) continue;
    const isMarkedDrop = stagedDropIds.has(model.ids[idx]!);
    const mode: CompareRefMode = isMarkedDrop
      ? preferCore && queueKind !== "era_window"
        ? "core_reference"
        : "nearest_kept"
      : defaultRefMode === "custom"
        ? "nearest_kept"
        : defaultRefMode;
    const peers = pickComparePeers({
      model,
      focusIndex: idx,
      mode,
      pending,
      queueIndices: indices,
      stagedDropIds,
      customPinnedIndices: [],
      maxPeers: 1,
    });
    if (peers[0]) out.set(idx, peers[0]);
  }
  return out;
}

/** 在逐张大图审片中做出留/删判决后，计算自动前进的下一张焦点下标（已在末尾则停留在末尾）。 */
export function nextFocusAfterVerdict(queueIndices: readonly number[], currentFocus: number): number {
  if (!queueIndices.length) return -1;
  const pos = queueIndices.indexOf(currentFocus);
  if (pos < 0) return queueIndices[0]!;
  if (pos + 1 < queueIndices.length) return queueIndices[pos + 1]!;
  return queueIndices[pos]!;
}

/** 比较两张图的标签集合，提炼共有标签与各自独有标签（用于并排对照判断训练增量价值）。 */
export function diffTagSets(focusTags: readonly string[], peerTags: readonly string[]): TagDiffResult {
  const norm = (tag: string) => tag.trim().toLowerCase().replace(/_/g, " ");
  const focusMap = new Map<string, string>();
  const peerMap = new Map<string, string>();
  for (const raw of focusTags) {
    const clean = raw.trim();
    if (!clean) continue;
    const key = norm(clean);
    if (!focusMap.has(key)) focusMap.set(key, clean);
  }
  for (const raw of peerTags) {
    const clean = raw.trim();
    if (!clean) continue;
    const key = norm(clean);
    if (!peerMap.has(key)) peerMap.set(key, clean);
  }
  const shared: string[] = [];
  const onlyFocus: string[] = [];
  const onlyPeer: string[] = [];
  for (const [key, label] of focusMap) {
    if (peerMap.has(key)) shared.push(label);
    else onlyFocus.push(label);
  }
  for (const [key, label] of peerMap) {
    if (!focusMap.has(key)) onlyPeer.push(label);
  }
  return { shared, onlyFocus, onlyPeer };
}

/** 将时间戳（秒）格式化为紧凑年月 YYYY-MM。 */
export function formatYearMonth(tsSeconds: number): string | null {
  if (!Number.isFinite(tsSeconds) || tsSeconds <= 0) return null;
  const date = new Date(tsSeconds * 1000);
  if (Number.isNaN(date.getTime())) return null;
  const y = date.getUTCFullYear();
  const m = String(date.getUTCMonth() + 1).padStart(2, "0");
  return `${y}-${m}`;
}
