import { describe, expect, it } from "vitest";

import {
  analyzeEraDrift,
  cosineDrift,
  eraBucketSpec,
  eraWindowFromBuckets,
  filterAssetIdsByEraWindow,
  formatEraBucketRangeLabel,
  normalizeUnixSeconds,
  resolveEraWindowBounds,
  type EraDriftAsset,
} from "./era-drift.ts";
import type { PcaVectors } from "./farthest.ts";

const utc = (iso: string) => Math.floor(Date.parse(iso) / 1000);

describe("era-drift timestamp & vector math helpers", () => {
  it("规范化 Unix 秒/毫秒时间戳并切分 half_year / year / quarter 桶", () => {
    const ts = utc("2023-08-15T12:00:00Z");
    expect(normalizeUnixSeconds(ts)).toBe(ts);
    expect(normalizeUnixSeconds(ts * 1000)).toBe(ts);
    expect(normalizeUnixSeconds(null)).toBeNull();
    expect(normalizeUnixSeconds(0)).toBeNull();
    expect(normalizeUnixSeconds(Number.NaN)).toBeNull();

    expect(eraBucketSpec(utc("2023-03-10T00:00:00Z"), "half_year")).toMatchObject({
      key: "2023-H1",
      year: 2023,
    });
    expect(eraBucketSpec(ts, "half_year")).toMatchObject({
      key: "2023-H2",
      year: 2023,
    });
    expect(eraBucketSpec(ts, "year")).toMatchObject({
      key: "2023",
      year: 2023,
    });
    expect(eraBucketSpec(ts, "quarter")).toMatchObject({
      key: "2023-Q3",
      year: 2023,
    });
  });

  it("计算余弦漂移并安全处理正交/反向/零向量/维度不匹配", () => {
    expect(cosineDrift([1, 0], [1, 0])).toBeCloseTo(0, 6);
    expect(cosineDrift([1, 0], [0, 1])).toBeCloseTo(1, 6);
    expect(cosineDrift([1, 0], [-1, 0])).toBeCloseTo(2, 6);
    expect(cosineDrift([0, 0], [1, 0])).toBeNull();
    expect(cosineDrift([1, 0], [1])).toBeNull();
    expect(cosineDrift([], [])).toBeNull();
  });
});

describe("analyzeEraDrift", () => {
  it("基于风格向量质心计算相邻余弦漂移、识别画风拐点时代与 style_medium 标签升降", () => {
    const assets: EraDriftAsset[] = [
      // 2021-H1：厚涂前赛璐璐期
      { assetId: "a1", publishedAt: utc("2021-02-01T00:00:00Z"), styleVector: [1, 0, 0], tags: ["cel_shading", "flat_color", "thick_lineart", "1girl"] },
      { assetId: "a2", publishedAt: utc("2021-05-01T00:00:00Z"), styleVector: [0.98, 0.05, 0], tags: ["cel_shading", "flat_color", "chibi"] },
      // 2021-H2：相近赛璐璐期（漂移很小）
      { assetId: "a3", publishedAt: utc("2021-08-01T00:00:00Z"), styleVector: [0.96, 0.1, 0], tags: ["cel_shading", "flat_color"] },
      { assetId: "a4", publishedAt: utc("2021-11-01T00:00:00Z"), styleVector: [0.95, 0.12, 0], tags: ["cel_shading", "soft_shading"] },
      // 2022-H1：拐点！全面转向厚涂无描边（向量正交，余弦漂移 ~0.9）
      { assetId: "a5", publishedAt: utc("2022-02-01T00:00:00Z"), styleVector: [0.1, 0.99, 0], tags: ["painterly", "no_lineart", "impasto"] },
      { assetId: "a6", publishedAt: utc("2022-05-01T00:00:00Z"), styleVector: [0.05, 0.99, 0.05], tags: ["painterly", "no_lineart"] },
      // 2022-H2：厚涂稳定期
      { assetId: "a7", publishedAt: utc("2022-09-01T00:00:00Z"), styleVector: [0.0, 0.98, 0.1], tags: ["painterly", "no_lineart"] },
      // 无发布时间资产
      { assetId: "u1", publishedAt: null, styleVector: [0, 1, 0], tags: ["painterly"] },
    ];

    const report = analyzeEraDrift(assets, { granularity: "half_year" });
    expect(report.source).toBe("computed");
    expect(report.totalAssets).toBe(8);
    expect(report.datedAssets).toBe(7);
    expect(report.undatedAssetIds).toEqual(["u1"]);
    expect(report.buckets.map((b) => b.key)).toEqual(["2021-H1", "2021-H2", "2022-H1", "2022-H2"]);

    // 拐点应精准落在 2022-H1
    expect(report.inflection?.bucketKey).toBe("2022-H1");
    expect(report.inflection?.fromBucketKey).toBe("2021-H2");
    expect(report.inflection?.metric).toBe("vector_cosine");
    expect(report.inflection?.drift).toBeGreaterThan(0.7);
    expect(report.buckets[2]?.isInflection).toBe(true);
    expect(report.buckets[1]?.isInflection).toBe(false);

    // 2022-H1 上升标签包含 painterly / no_lineart，下降标签包含 cel_shading
    expect(report.buckets[2]?.risingTags.map((t) => t.tag)).toEqual(
      expect.arrayContaining(["painterly", "no_lineart"]),
    );
    expect(report.buckets[2]?.fadingTags.map((t) => t.tag)).toContain("cel_shading");
    // anti-pattern chibi 不混入 medium 趋势
    expect(report.buckets[0]?.mediumTagRatios).not.toHaveProperty("chibi");

    expect(report.overallRisingTags.map((t) => t.tag)).toContain("painterly");
    expect(report.overallFadingTags.map((t) => t.tag)).toContain("cel_shading");
  });

  it("支持直接读取 Atlas PcaVectors 量化向量，以及无向量时回退到 style_medium 标签漂移", () => {
    const vectors: PcaVectors = {
      count: 2,
      dims: 2,
      scales: Float32Array.from([0.1, 0.1]),
      data: Int8Array.from([10, 0, 0, 10]),
    };

    const withPca = analyzeEraDrift(
      [
        { assetId: "p1", publishedAt: utc("2022-03-01T00:00:00Z"), vectorRow: 0, tags: ["flat_color"] },
        { assetId: "p2", publishedAt: utc("2023-03-01T00:00:00Z"), vectorRow: 1, tags: ["painterly"] },
      ],
      { granularity: "year", vectors },
    );
    expect(withPca.buckets[1]?.driftVsPrev).toBeCloseTo(1, 5);
    expect(withPca.inflection?.metric).toBe("vector_cosine");

    // 无向量时使用 style_medium 标签分布漂移回退
    const tagOnly = analyzeEraDrift(
      [
        { assetId: "t1", publishedAt: utc("2022-03-01T00:00:00Z"), tags: ["flat_color", "thick_lineart"] },
        { assetId: "t2", publishedAt: utc("2023-03-01T00:00:00Z"), tags: ["painterly", "no_lineart"] },
      ],
      { granularity: "year" },
    );
    expect(tagOnly.buckets[1]?.driftVsPrev).toBeNull();
    expect(tagOnly.buckets[1]?.tagDriftVsPrev).toBeGreaterThan(0.5);
    expect(tagOnly.inflection?.metric).toBe("medium_tag_shift");
  });

  it("支持直接消费后端 atlas_worker 产出的 era_drift 载荷并叠加标签演变", () => {
    const assets: EraDriftAsset[] = [
      { assetId: "x1", publishedAt: utc("2022-04-01T00:00:00Z"), tags: ["flat_color"] },
      { assetId: "x2", publishedAt: utc("2023-04-01T00:00:00Z"), tags: ["painterly"] },
    ];
    const report = analyzeEraDrift(assets, {
      backendEraDrift: {
        granularity: "year",
        inflection_points: ["2023"],
        buckets: [
          {
            label: "2022",
            start_ts: utc("2022-01-01T00:00:00Z"),
            end_ts: utc("2022-12-31T23:59:59Z"),
            count: 1,
            centroid_cosine_drift: null,
            asset_ids: ["x1"],
          },
          {
            label: "2023",
            start_ts: utc("2023-01-01T00:00:00Z"),
            end_ts: utc("2023-12-31T23:59:59Z"),
            count: 1,
            centroid_cosine_drift: 0.42,
            is_inflection: true,
            asset_ids: ["x2"],
          },
        ],
      },
    });
    expect(report.source).toBe("backend");
    expect(report.inflection?.bucketKey).toBe("2023");
    expect(report.inflection?.drift).toBeCloseTo(0.42, 5);
    expect(report.buckets[1]?.risingTags.map((t) => t.tag)).toEqual(["painterly"]);
    expect(report.buckets[1]?.fadingTags.map((t) => t.tag)).toEqual(["flat_color"]);
  });

  it("后端判定无显著拐点时，即使相邻距离很大也不重新判定", () => {
    const report = analyzeEraDrift([], {
      backendEraDrift: {
        granularity: "year",
        inflection_points: [],
        buckets: [
          { label: "2023", count: 8, centroid_cosine_drift: null },
          { label: "2024", count: 9, centroid_cosine_drift: 0.86 },
        ],
      },
    });
    expect(report.inflection).toBeNull();
  });
  it("无明显波动或单桶数据时不误报拐点", () => {
    const steady = analyzeEraDrift([
      { assetId: "s1", publishedAt: utc("2021-02-01T00:00:00Z"), styleVector: [1, 0] },
      { assetId: "s2", publishedAt: utc("2022-02-01T00:00:00Z"), styleVector: [0.99, 0.02] },
      { assetId: "s3", publishedAt: utc("2023-02-01T00:00:00Z"), styleVector: [0.98, 0.04] },
      { assetId: "s4", publishedAt: utc("2024-02-01T00:00:00Z"), styleVector: [0.97, 0.06] },
    ], { granularity: "year" });
    expect(steady.inflection).toBeNull();

    const single = analyzeEraDrift([{ assetId: "only", publishedAt: utc("2024-01-01T00:00:00Z") }]);
    expect(single.inflection).toBeNull();
    expect(single.overallRisingTags).toEqual([]);
  });
});

describe("filterAssetIdsByEraWindow & eraWindowFromBuckets", () => {
  const assets = [
    { assetId: "old", publishedAt: utc("2020-06-01T00:00:00Z") },
    { assetId: "mid", publishedAt: utc("2022-06-01T00:00:00Z") },
    { assetId: "new", publishedAt: utc("2024-06-01T00:00:00Z") },
    { assetId: "undated", publishedAt: null },
  ];

  it("按 [fromTs, toTs] 或 [fromYear, toYear] 过滤资产并正确处理缺失时间戳与倒置区间", () => {
    expect(resolveEraWindowBounds(null)).toEqual({ fromTs: null, toTs: null });

    const all = filterAssetIdsByEraWindow(assets, null);
    expect(all.includedAssetIds).toEqual(["old", "mid", "new", "undated"]);

    // 默认 includeUndated = true：无发布时间的本地图片绝不被静默排除
    const byYears = filterAssetIdsByEraWindow(assets, { fromYear: 2024, toYear: 2022 });
    expect(byYears.includedAssetIds).toEqual(["mid", "new", "undated"]);
    expect(byYears.excludedAssetIds).toEqual(["old"]);
    expect(byYears.undatedAssetIds).toEqual(["undated"]);

    // 仅显式传入 { includeUndated: false } 时才排除无发布时间资产
    const dropUndated = filterAssetIdsByEraWindow(assets, { fromYear: 2023 }, { includeUndated: false });
    expect(dropUndated.includedAssetIds).toEqual(["new"]);
    expect(dropUndated.excludedAssetIds).toEqual(["old", "mid", "undated"]);

    const keepUndated = filterAssetIdsByEraWindow(assets, { fromYear: 2023 }, { includeUndated: true });
    expect(keepUndated.includedAssetIds).toEqual(["new", "undated"]);
    expect(keepUndated.excludedAssetIds).toEqual(["old", "mid"]);

    const b1 = eraBucketSpec(utc("2022-02-01T00:00:00Z"), "half_year");
    const b2 = eraBucketSpec(utc("2024-08-01T00:00:00Z"), "half_year");
    const win = eraWindowFromBuckets(b2, b1);
    expect(win.fromYear).toBe(2022);
    expect(win.toYear).toBe(2024);
    expect(filterAssetIdsByEraWindow(assets, win).includedAssetIds).toEqual(["mid", "new", "undated"]);
    expect(filterAssetIdsByEraWindow(assets, win, { includeUndated: false }).includedAssetIds).toEqual(["mid", "new"]);
  });

  it("formatEraBucketRangeLabel 兼容单桶、Python 半开区间合并桶与 TS 闭区间合并桶且保留时间窗筛选", () => {
    // 1. 单桶（Python 半开区间 [2021-01-01, 2021-07-01)）保持单桶标签
    expect(
      formatEraBucketRangeLabel(
        { label: "2021-H1", startTs: utc("2021-01-01T00:00:00Z"), endTs: utc("2021-07-01T00:00:00Z") },
        "half_year",
      ),
    ).toBe("2021-H1");

    // 2. 旧缓存或仅传首桶标签的 Python 合并桶（[2021-01-01, 2022-01-01)）展开为完整区间
    expect(
      formatEraBucketRangeLabel(
        { label: "2021-H1", startTs: utc("2021-01-01T00:00:00Z"), endTs: utc("2022-01-01T00:00:00Z") },
        "half_year",
      ),
    ).toBe("2021-H1\u20132021-H2");

    // 3. 多季度合并（TS 闭区间 endTs）
    expect(
      formatEraBucketRangeLabel(
        { label: "2024-Q1", startTs: utc("2024-01-01T00:00:00Z"), endTs: utc("2024-09-30T23:59:59Z") },
        "quarter",
      ),
    ).toBe("2024-Q1\u20132024-Q3");

    // 4. 已由后端格式化好的合并标签原样保留
    expect(
      formatEraBucketRangeLabel(
        { label: "2023-H1\u20132023-H2", startTs: utc("2023-01-01T00:00:00Z"), endTs: utc("2024-01-01T00:00:00Z") },
        "half_year",
      ),
    ).toBe("2023-H1\u20132023-H2");

    // 5. 缺失时间戳时回退到原标签
    expect(formatEraBucketRangeLabel({ label: "2023", startTs: 0, endTs: 0 }, "year")).toBe("2023");

    // 6. 后端返回合并标签与完整 [start_ts, end_ts) 时，拐点与筛选窗口均保持完整范围
    const report = analyzeEraDrift(
      [
        { assetId: "e1", publishedAt: utc("2021-03-01T00:00:00Z"), tags: ["flat_color"] },
        { assetId: "e2", publishedAt: utc("2021-10-01T00:00:00Z"), tags: ["flat_color"] },
        { assetId: "e3", publishedAt: utc("2022-03-01T00:00:00Z"), tags: ["painterly"] },
        { assetId: "e4", publishedAt: utc("2022-10-01T00:00:00Z"), tags: ["painterly"] },
      ],
      {
        backendEraDrift: {
          granularity: "half_year",
          inflection_points: ["2022-H1\u20132022-H2"],
          buckets: [
            {
              label: "2021-H1\u20132021-H2",
              start_ts: utc("2021-01-01T00:00:00Z"),
              end_ts: utc("2022-01-01T00:00:00Z"),
              count: 2,
              centroid_cosine_drift: null,
              asset_ids: ["e1", "e2"],
            },
            {
              label: "2022-H1\u20132022-H2",
              start_ts: utc("2022-01-01T00:00:00Z"),
              end_ts: utc("2023-01-01T00:00:00Z"),
              count: 2,
              centroid_cosine_drift: 0.65,
              is_inflection: true,
              asset_ids: ["e3", "e4"],
            },
          ],
        },
      },
    );
    expect(report.inflection?.fromBucketKey).toBe("2021-H1\u20132021-H2");
    expect(report.inflection?.bucketKey).toBe("2022-H1\u20132022-H2");
    const mergedWin = eraWindowFromBuckets(report.buckets[0]!);
    const filtered = filterAssetIdsByEraWindow(
      [
        { assetId: "e1", publishedAt: utc("2021-03-01T00:00:00Z") },
        { assetId: "e2", publishedAt: utc("2021-10-01T00:00:00Z") },
        { assetId: "e3", publishedAt: utc("2022-03-01T00:00:00Z") },
      ],
      mergedWin,
      { includeUndated: false },
    );
    expect(filtered.includedAssetIds).toEqual(["e1", "e2"]);
  });
});
