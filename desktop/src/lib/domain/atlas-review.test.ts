import { describe, expect, it } from "vitest";

import { buildAtlasModel, type AtlasResponse } from "./atlas-model.ts";
import {
  buildAttentionQueues,
  buildReferencePairMap,
  countQueueStagedMarks,
  diffTagSets,
  filterReviewIndices,
  findCoreReferenceAnchors,
  findNearestIndices,
  findStyleFarIndices,
  formatYearMonth,
  nextFocusAfterVerdict,
  pickComparePeers,
  publishedAtOf,
  sortReviewIndices,
  supportsDiversitySampling,
  vectorDistanceSq,
  type AttentionQueueLabels,
} from "./atlas-review.ts";
import type { DatasetCoverageReport } from "./coverage.ts";

const EMPTY_PENDING = { pendingRemoved: new Set<number>(), pendingRestored: new Set<number>() };

const LABELS: AttentionQueueLabels = {
  selection: (count) => `Selection (${count})`,
  selectionDetail: "Current selection",
  overCluster: (name) => `Over: ${name}`,
  overClusterDetail: (share, keep) => `${share}% · keep ${keep}`,
  outliers: "Outliers",
  outliersDetail: (count, maxScore) => `${count} · max ${maxScore}`,
  styleFar: "Style far",
  styleFarDetail: (count, minDist) => `${count} · >=${minDist}`,
  sameFace: (id) => `Face #${id}`,
  sameFaceDetail: (share, dist) => `${share}% · ${dist}`,
  formTail: (name) => `Tail: ${name}`,
  formTailDetail: (count) => `${count} imgs`,
  formDominant: (name) => `Dom: ${name}`,
  formDominantDetail: (share) => `${share}%`,
  eraWindow: (label) => `Era: ${label}`,
  eraWindowDetail: (keep, drop) => `keep ${keep}, drop ${drop}`,
  removed: "Removed",
  removedDetail: (count) => `${count} removed`,
};

function encodeVectors(rows: readonly (readonly number[])[]): NonNullable<AtlasResponse["vectors"]> {
  const dims = rows[0]!.length;
  const bytes = new Uint8Array(rows.length * dims);
  rows.forEach((vec, r) => {
    vec.forEach((v, d) => {
      bytes[r * dims + d] = (Math.round(v * 100) + 256) % 256;
    });
  });
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return {
    dims,
    dtype: "int8",
    encoding: "base64",
    order: "items",
    scales: Array.from({ length: dims }, () => 0.01),
    data: btoa(binary),
  };
}

function makeModel(overrides: Partial<AtlasResponse> = {}) {
  const items = [
    { asset_id: "a0", name: "a0.png", x: -0.5, y: -0.4, cluster: 0, outlier: 0.1, published_at: 1_700_000_000, style_centroid_distance: 0.05 },
    { asset_id: "a1", name: "a1.png", x: -0.48, y: -0.39, cluster: 0, outlier: 0.15, published_at: 1_710_000_000, style_centroid_distance: 0.08 },
    { asset_id: "a2", name: "a2.png", x: -0.4, y: -0.35, cluster: 0, outlier: 0.25, published_at: 1_650_000_000, style_centroid_distance: 0.12 },
    { asset_id: "b0", name: "b0.png", x: 0.5, y: 0.2, cluster: 1, outlier: 0.2, published_at: 1_690_000_000, style_centroid_distance: 0.25 },
    { asset_id: "b1", name: "b1.png", x: 0.55, y: 0.22, cluster: 1, outlier: 0.4, published_at: null, style_centroid_distance: 0.42 },
    { asset_id: "o1", name: "o1.png", x: 0.9, y: 0.9, cluster: 2, outlier: 0.96, published_at: 1_600_000_000, style_centroid_distance: 0.78 },
  ];
  const response: AtlasResponse = {
    dataset_id: "ds1",
    status: "ready",
    lens: "content",
    availability: { available: true, reason: "" },
    cached: false,
    stale: false,
    current_digest: "d",
    delta: { added: 0, changed: 0, removed_asset_ids: [] },
    items,
    clusters: [
      { id: 0, size: 3, live_size: 3, share: 0.5, live_share: 0.5, medoid_asset_id: "a0", x: -0.46, y: -0.38, top_tags: ["smile"] },
      { id: 1, size: 2, live_size: 2, share: 0.33, live_share: 0.33, medoid_asset_id: "b0", x: 0.52, y: 0.21, top_tags: ["hat"] },
      { id: 2, size: 1, live_size: 1, share: 0.17, live_share: 0.17, medoid_asset_id: "o1", x: 0.9, y: 0.9, top_tags: [] },
    ],
    hints: {
      share_threshold: 0.3,
      outlier_threshold: 0.9,
      over_represented: [{ cluster: 0, share: 0.5, size: 3 }],
      outliers: ["o1"],
    },
    vectors: encodeVectors([
      [0.0, 0.0],
      [0.05, 0.02],
      [0.4, 0.3],
      [0.7, 0.0],
      [0.75, 0.05],
      [1.0, 1.0],
    ]),
    ...overrides,
  };
  return buildAtlasModel(response);
}

describe("atlas-review", () => {
  it("finds nearest neighbors in PCA vector space and handles invalid bounds", () => {
    const model = makeModel();
    expect(vectorDistanceSq(model, -1, 0)).toBeNull();
    expect(findNearestIndices(model, 0, [0, 1, 2, 3, 4, 5], 0)).toEqual([]);
    expect(findNearestIndices(model, 99, [0, 1], 2)).toEqual([]);
    const nearest = findNearestIndices(model, 0, [-1, 0, 1, 1, 2, 3, 4, 5, 99], 2);
    expect(nearest.map((m) => m.index)).toEqual([1, 2]);
    expect(nearest[0]!.fromVectors).toBe(true);
    expect(nearest[0]!.distance).toBeLessThan(nearest[1]!.distance);
  });

  it("falls back to 2D layout coordinates when vectors are absent", () => {
    const model = makeModel({ vectors: null });
    expect(vectorDistanceSq(model, 0, 1)).toBeNull();
    const nearest = findNearestIndices(model, 0, [0, 1, 2, 3], 2);
    expect(nearest.map((m) => m.index)).toEqual([1, 2]);
    expect(nearest[0]!.fromVectors).toBe(false);
  });

  it("picks peers across nearest_kept, core_reference, queue_peers, and custom modes", () => {
    const model = makeModel();
    expect(
      pickComparePeers({
        model,
        focusIndex: -1,
        mode: "nearest_kept",
        pending: EMPTY_PENDING,
        queueIndices: [0, 1],
        stagedDropIds: new Set(),
        customPinnedIndices: [],
      }),
    ).toEqual([]);

    const nearestKept = pickComparePeers({
      model,
      focusIndex: 1,
      mode: "nearest_kept",
      pending: EMPTY_PENDING,
      queueIndices: [0, 1, 2],
      stagedDropIds: new Set(["a1"]),
      customPinnedIndices: [],
      maxPeers: 2,
    });
    expect(nearestKept.map((p) => p.index)).toEqual([0, 2]);
    expect(nearestKept[0]!.role).toBe("nearest_kept");

    // When all items in queue are dropped, falls back to dataset-wide kept images.
    const fallbackKept = pickComparePeers({
      model,
      focusIndex: 1,
      mode: "nearest_kept",
      pending: EMPTY_PENDING,
      queueIndices: [0, 1],
      stagedDropIds: new Set(["a0", "a1"]),
      customPinnedIndices: [],
      maxPeers: 2,
    });
    expect(fallbackKept.map((p) => p.index)).toEqual([2, 3]);

    const queuePeers = pickComparePeers({
      model,
      focusIndex: 3,
      mode: "queue_peers",
      pending: EMPTY_PENDING,
      queueIndices: [3, 4, 5],
      stagedDropIds: new Set(),
      customPinnedIndices: [],
      maxPeers: 2,
    });
    expect(queuePeers.map((p) => p.index)).toEqual([4, 5]);
    expect(queuePeers[0]!.role).toBe("queue_peer");

    const custom = pickComparePeers({
      model,
      focusIndex: 0,
      mode: "custom",
      pending: EMPTY_PENDING,
      queueIndices: [0, 1, 2],
      stagedDropIds: new Set(),
      customPinnedIndices: [-1, 0, 5, 5, 3, 4, 2],
      maxPeers: 2,
    });
    expect(custom.map((p) => p.index)).toEqual([5, 3]);
    expect(custom[0]!.role).toBe("pinned");

    const core = pickComparePeers({
      model,
      focusIndex: 1,
      mode: "core_reference",
      pending: EMPTY_PENDING,
      queueIndices: [0, 1, 2],
      stagedDropIds: new Set(),
      customPinnedIndices: [],
      maxPeers: 2,
    });
    expect(core.map((p) => p.index)).toEqual([0, 2]);
    expect(core[0]!.role).toBe("cluster_core");
  });

  it("picks cluster medoids for isolated outlier and style cores in style lens", () => {
    const contentModel = makeModel();
    expect(findCoreReferenceAnchors(contentModel, -1, EMPTY_PENDING, 2)).toEqual([]);
    // o1 is alone in cluster 2, so it falls back to largest clusters' medoids (a0, b0).
    const outlierCore = findCoreReferenceAnchors(contentModel, 5, EMPTY_PENDING, 2);
    expect(outlierCore.map((a) => a.index)).toEqual([0, 3]);
    expect(outlierCore[0]!.role).toBe("cluster_core");

    const styleModel = makeModel({ lens: "style", style_summary: { median_centroid_distance: 0.15, p90_centroid_distance: 0.4, max_centroid_distance: 0.78 } });
    const styleCore = findCoreReferenceAnchors(styleModel, 5, EMPTY_PENDING, 2);
    expect(styleCore.map((a) => a.index)).toEqual([0, 1]);
    expect(styleCore[0]!.role).toBe("style_core");
  });

  it("identifies style-far outliers and guards against uniform or tiny sets", () => {
    const contentModel = makeModel({ lens: "content" });
    expect(findStyleFarIndices(contentModel, EMPTY_PENDING)).toEqual([]);

    const styleModel = makeModel({
      lens: "style",
      style_summary: { median_centroid_distance: 0.15, p90_centroid_distance: 0.4, max_centroid_distance: 0.78 },
    });
    const far = findStyleFarIndices(styleModel, EMPTY_PENDING);
    expect(far[0]).toBe(5);

    const uniformStyle = makeModel({
      lens: "style",
      items: [0, 1, 2, 3].map((i) => ({ asset_id: `u${i}`, name: `u${i}.png`, x: i * 0.1, y: 0, cluster: 0, outlier: 0, style_centroid_distance: 0.2 })),
    });
    expect(findStyleFarIndices(uniformStyle, EMPTY_PENDING)).toEqual([]);

    const tinyStyle = makeModel({
      lens: "style",
      items: [0, 1, 2].map((i) => ({ asset_id: `t${i}`, name: `t${i}.png`, x: i * 0.1, y: 0, cluster: 0, outlier: 0, style_centroid_distance: 0.1 * i })),
    });
    expect(findStyleFarIndices(tinyStyle, EMPTY_PENDING)).toEqual([]);
  });

  it("builds all attention queue types including same-face, style-far, and form anomalies", () => {
    const model = makeModel({
      lens: "style",
      delta: { added: 0, changed: 0, removed_asset_ids: ["b1"] },
    });
    const coverage = {
      naturalLanguageMode: false,
      forms: {
        effectiveFormCount: 2,
        clusters: [
          { clusterId: 0, label: "school uniform", count: 3, share: 0.8, status: "dominant", assetIds: ["a0", "a1", "a2"] },
          { clusterId: 1, label: "armor", count: 2, share: 0.2, status: "tail", assetIds: ["b0", "o1"] },
          { clusterId: 2, label: "casual", count: 2, share: 0.2, status: "balanced", assetIds: ["a0"] },
        ],
      },
    } as unknown as DatasetCoverageReport;
    const sameFaceAudit = {
      dataset_id: "ds1",
      cached: false,
      stale: false,
      current_digest: "d",
      status: "ready" as const,
      concentration_risk: "high" as const,
      max_cluster_share: 0.4,
      sampled_count: 5,
      total_count: 5,
      clusters: [
        { cluster_id: 0, size: 2, share: 0.4, mean_internal_distance: 0.12, representative_asset_id: "a0", asset_ids: ["a0", "a1"] },
      ],
    };

    const queues = buildAttentionQueues({
      model,
      pending: EMPTY_PENDING,
      liveTotal: 5,
      selectedLive: [0, 1],
      coverage,
      sameFaceAudit,
      eraDraft: { label: "2023", includedIndices: [0, 1], excludedIndices: [2, 5] },
      clusterLabel: (c) => `Cluster ${c + 1}`,
      labels: LABELS,
    });
    expect(queues.map((q) => q.kind)).toEqual([
      "selection",
      "era_window",
      "over_cluster",
      "outliers",
      "style_far",
      "same_face",
      "form_dominant",
      "form_tail",
      "removed",
    ]);
    expect(queues.find((q) => q.kind === "same_face")?.defaultSubView).toBe("compare");
    expect(queues.find((q) => q.kind === "era_window")?.initialDropIndices).toEqual([2, 5]);
    expect(queues.find((q) => q.kind === "removed")?.removedMode).toBe(true);
  });

  it("sorts across all sort modes, resolves provenance timestamps, and filters accurately", () => {
    const model = makeModel();
    const prov = { b1: { published_at: 1_720_000_000_000 } };
    expect(publishedAtOf(model, 4, prov)).toBe(1_720_000_000);
    expect(publishedAtOf(model, 4)).toBeNaN();

    expect(sortReviewIndices(model, [2, 0, 1], "attention")).toEqual([2, 0, 1]);
    expect(sortReviewIndices(model, [0, 1, 5, 3], "outlier_desc")).toEqual([5, 3, 1, 0]);
    expect(sortReviewIndices(model, [0, 5, 3], "style_dist_desc")).toEqual([5, 3, 0]);
    expect(sortReviewIndices(model, [0, 1, 4, 5], "date_desc", prov)).toEqual([4, 1, 0, 5]);
    expect(sortReviewIndices(model, [0, 1, 4, 5], "date_asc")).toEqual([5, 0, 1, 4]);
    expect(sortReviewIndices(model, [5, 3, 0, 2], "cluster")).toEqual([2, 0, 3, 5]);
    expect(sortReviewIndices(model, [5, 0, 3], "name")).toEqual([0, 3, 5]);

    expect(filterReviewIndices(model, [0, 1, 2], "all", new Set(["a1"]))).toEqual([0, 1, 2]);
    expect(filterReviewIndices(model, [0, 1, 2], "drop", new Set(["a1"]))).toEqual([1]);
    expect(filterReviewIndices(model, [0, 1, 2], "keep", new Set(["a1"]))).toEqual([0, 2]);
  });

  it("computes normalized tag diffs and formats year-month safely", () => {
    const diff = diffTagSets(["Red_Hair", "", "smile", "1girl", "red hair"], ["red hair", "hat", "1girl", " "]);
    expect(diff.shared).toEqual(["Red_Hair", "1girl"]);
    expect(diff.onlyFocus).toEqual(["smile"]);
    expect(diff.onlyPeer).toEqual(["hat"]);
    expect(formatYearMonth(1_700_000_000)).toBe("2023-11");
    expect(formatYearMonth(Number.NaN)).toBeNull();
    expect(formatYearMonth(0)).toBeNull();
  });

  it("supports diversity sampling predicates, staged counts, paired references, and auto-advance focus", () => {
    const model = makeModel();
    expect(supportsDiversitySampling("over_cluster")).toBe(true);
    expect(supportsDiversitySampling("same_face")).toBe(true);
    expect(supportsDiversitySampling("form_dominant")).toBe(true);
    expect(supportsDiversitySampling("cluster")).toBe(true);
    expect(supportsDiversitySampling("selection")).toBe(true);
    expect(supportsDiversitySampling("outliers")).toBe(false);
    expect(supportsDiversitySampling("style_far")).toBe(false);
    expect(supportsDiversitySampling("form_tail")).toBe(false);
    expect(supportsDiversitySampling("era_window")).toBe(false);
    expect(supportsDiversitySampling("removed")).toBe(false);

    expect(
      countQueueStagedMarks(model, { indices: [0, 1, 2], removedMode: false }, new Set(["a0", "a2"]), new Set()),
    ).toBe(2);
    expect(
      countQueueStagedMarks(model, { indices: [0, 1], removedMode: true }, new Set(["a0"]), new Set(["a1"])),
    ).toBe(1);
    expect(
      countQueueStagedMarks(model, { indices: [0, 1], removedMode: false }, new Set(), new Set()),
    ).toBe(0);

    expect(
      buildReferencePairMap({
        model,
        indices: [],
        queueKind: "over_cluster",
        defaultRefMode: "nearest_kept",
        pending: EMPTY_PENDING,
        stagedDropIds: new Set(),
      }).size,
    ).toBe(0);

    const overPairs = buildReferencePairMap({
      model,
      indices: [-1, 0, 1, 2],
      queueKind: "over_cluster",
      defaultRefMode: "custom",
      pending: EMPTY_PENDING,
      stagedDropIds: new Set(["a1"]),
    });
    expect(overPairs.get(1)?.index).toBe(0);
    expect(overPairs.get(1)?.role).toBe("nearest_kept");
    expect(overPairs.get(0)?.index).toBe(2);

    const outlierPairs = buildReferencePairMap({
      model,
      indices: [5],
      queueKind: "outliers",
      defaultRefMode: "core_reference",
      pending: EMPTY_PENDING,
      stagedDropIds: new Set(["o1"]),
    });
    expect(outlierPairs.get(5)?.role).toBe("cluster_core");

    const eraPairs = buildReferencePairMap({
      model,
      indices: [0, 2],
      queueKind: "era_window",
      defaultRefMode: "core_reference",
      pending: EMPTY_PENDING,
      stagedDropIds: new Set(["a2"]),
    });
    expect(eraPairs.get(2)?.role).toBe("nearest_kept");

    expect(nextFocusAfterVerdict([], 0)).toBe(-1);
    expect(nextFocusAfterVerdict([3, 4, 5], 99)).toBe(3);
    expect(nextFocusAfterVerdict([3, 4, 5], 3)).toBe(4);
    expect(nextFocusAfterVerdict([3, 4, 5], 5)).toBe(5);
  });
});
