import { describe, expect, it } from "vitest";

import {
  analyzeCharacterForms,
  analyzeCoverageRadar,
  analyzeDatasetCoverage,
  analyzeStyleSubjectDiversity,
  buildBackfillQueries,
  type CoverageAsset,
} from "./coverage.ts";
import { createKnowledgeLookup, type CharacterPriorProfile } from "./knowledge-types.ts";
import { createTrainingBrief } from "./training-brief.ts";

describe("analyzeCharacterForms (TF-IDF Lift 形态/服装矩阵)", () => {
  const mikuPrior: CharacterPriorProfile = {
    canonicalTag: "hatsune_miku",
    looks: ["aqua_hair", "twintails", "aqua_eyes"],
    outfit: ["school_uniform"],
    variants: [],
    basePriorTier: "strong",
    danbooruCount: 90000,
    soloCount: 60000,
  };

  it("按 Atlas 簇过滤固有外貌与噪声后用 TF-IDF Lift 命名，准确标记主导(>75%)与尾部(<6张)服装", () => {
    const assets: CoverageAsset[] = [
      // 簇 1：8 张校服（占 8/10 = 80% → dominant）
      ...Array.from({ length: 8 }, (_, i) => ({
        assetId: `s${i}`,
        clusterId: 1,
        tags: ["sks", "hatsune_miku", "aqua_hair", "twintails", "1girl", "school_uniform", "pleated_skirt", "watermark"],
      })),
      // 簇 2：2 张泳装（< 6 张 → tail）
      {
        assetId: "b1",
        clusterId: 2,
        tags: ["sks", "aqua_hair", "twintails", "1girl", "swimsuit", "bikini", "chibi"],
      },
      {
        assetId: "b2",
        clusterId: 2,
        tags: ["sks", "aqua_hair", "twintails", "1girl", "swimsuit", "bikini"],
      },
      // 未分簇资产忽略
      { assetId: "u1", clusterId: null, tags: ["kimono"] },
    ];

    const matrix = analyzeCharacterForms(assets, {
      triggerWord: "sks",
      characterPrior: mikuPrior,
      brief: createTrainingBrief({
        targetEntities: [{ kind: "character", canonicalTag: "hatsune_miku", displayName: "Miku" }],
      }),
      categoryOf: (tag) => (tag === "hatsune_miku" ? "character" : "general"),
    });

    expect(matrix.totalAssets).toBe(11);
    expect(matrix.clusteredAssets).toBe(10);
    expect(matrix.clusters).toHaveLength(2);
    expect(matrix.dominantForms.map((c) => c.clusterId)).toEqual([1]);
    expect(matrix.tailForms.map((c) => c.clusterId)).toEqual([2]);

    const school = matrix.clusters[0]!;
    expect(school.signatureTags.map((t) => t.tag)).toContain("school_uniform");
    // 固有外貌 aqua_hair / twintails / 构图 1girl / 水印 watermark / 触发词 sks 绝不混入形态签名
    expect(school.signatureTags.map((t) => t.tag)).not.toContain("aqua_hair");
    expect(school.signatureTags.map((t) => t.tag)).not.toContain("1girl");
    expect(school.signatureTags.map((t) => t.tag)).not.toContain("watermark");

    const swim = matrix.clusters[1]!;
    expect(swim.signatureTags.map((t) => t.tag)).toContain("swimsuit");
    expect(matrix.effectiveFormCount).toBeGreaterThan(1);
    expect(matrix.effectiveFormCount).toBeLessThan(2);
  });

  it("对自定义 OC 服装（不在内置服装表里）回退到未知通用标签命名，空簇返回 0 熵", () => {
    const empty = analyzeCharacterForms([]);
    expect(empty.effectiveFormCount).toBe(0);
    expect(empty.clusters).toEqual([]);

    const ocAssets: CoverageAsset[] = Array.from({ length: 6 }, (_, i) => ({
      assetId: `oc_${i}`,
      clusterId: "cyber",
      tags: ["1girl", "red_eyes", "neon_exo_suit", "holo_cloak"],
    }));
    const ocMatrix = analyzeCharacterForms(ocAssets, {
      brief: createTrainingBrief({ unlistedOc: true }),
    });
    expect(ocMatrix.clusters[0]?.status).toBe("dominant");
    expect(ocMatrix.clusters[0]?.signatureTags.map((t) => t.tag)).toEqual(["holo_cloak", "neon_exo_suit"]);
  });
});

describe("analyzeCoverageRadar (四轴覆盖雷达)", () => {
  it("准确统计视角/景别/背景/画师四轴分布并识别单画师占比 >65% 与白底偏置", () => {
    const customKnowledge = createKnowledgeLookup({
      tags: [
        {
          canonicalTag: "studio_lighting",
          loraSlot: "environment_lighting",
          danbooruCategory: "general",
          otherNames: [],
          implies: [],
          nearSynonyms: [],
        },
        {
          canonicalTag: "urban_skyline",
          aliasOf: "cityscape",
          loraSlot: "environment_lighting",
          danbooruCategory: "general",
          otherNames: [], implies: [], nearSynonyms: [],
        },
      ],
    });

    const assets: CoverageAsset[] = [
      // 7 张单画师、正面、半身、白底
      ...Array.from({ length: 7 }, (_, i) => ({
        assetId: `a${i}`,
        author: "artist_dom",
        tags: ["1girl", "looking_at_viewer", "upper_body", "white_background", "studio_lighting"],
      })),
      // 外部词典的 environment_lighting 不能独自证明场景复杂。
      {
        assetId: "a7",
        artists: ["artist_other_1"],
        tags: ["1girl", "looking_at_viewer", "full_body", "studio_lighting"],
      },
      // 1 张牛仔景别、未知视角/背景，通过 artist category 标签识别画师
      {
        assetId: "a8",
        tags: ["1girl", "cowboy_shot", "artist_other_2"],
      },
      // 1 张无作者的近景背影
      {
        assetId: "a9",
        tags: ["1girl", "from_behind", "close-up", "urban_skyline", "studio_lighting"],
      },
    ];

    const radar = analyzeCoverageRadar(assets, {
      kind: "character",
      knowledge: customKnowledge,
      categoryOf: (tag) => (tag === "artist_other_2" ? "artist" : "general"),
    });

    expect(radar.background.map(({ key, count }) => [key, count])).toEqual([
      ["simple", 7], ["complex", 1], ["unspecified", 2],
    ]);
    expect(radar.authorDiversity.knownAuthorCount).toBe(9);
    expect(radar.authorDiversity.dominantAuthor).toBe("artist_dom");
    expect(radar.authorDiversity.dominantShare).toBeCloseTo(7 / 9, 4);
    expect(radar.authorDiversity.singleArtistDominant).toBe(true);

    expect(radar.gaps).toContain("low_full_body");
    expect(radar.gaps).toContain("simple_background_bias");
    expect(radar.gaps).toContain("single_artist_dominance");
    expect(radar.gaps).toContain("missing_dynamic_angles");
    // from_behind 占 1/10 = 10%，恰好不触发 missing_side_back_views
    expect(radar.gaps).not.toContain("missing_side_back_views");
  });

  it("少数有署名的图片不代表全库，不提示画师垄断或生成排除补采", () => {
    const assets = Array.from({ length: 10 }, (_, i) => ({
      assetId: String(i), tags: ["white_background"], author: i < 3 ? "same_artist" : null,
    }));
    const report = analyzeDatasetCoverage({ kind: "character", assets, triggerWord: "my hero" });
    expect(report.radar.authorDiversity).toMatchObject({ knownAuthorShare: 0.3, dominantShare: 1, singleArtistDominant: false });
    expect(report.gaps).not.toContain("single_artist_dominance");
    expect(report.backfillQueries.map((q) => q.query)).toContain("my_hero full_body");
    expect(report.backfillQueries.some((q) => q.query.includes("-same_artist"))).toBe(false);
    expect(analyzeCoverageRadar(assets.slice(0, 6)).authorDiversity.singleArtistDominant).toBe(true);
  });
  it("检测缺失侧背视角与低特写占比，且多样数据集返回空缺口", () => {
    const diverse: CoverageAsset[] = [
      { assetId: "1", author: "a1", tags: ["looking_at_viewer", "close-up", "detailed_background"] },
      { assetId: "2", author: "a2", tags: ["profile", "upper_body", "forest"] },
      { assetId: "3", author: "a3", tags: ["from_behind", "full_body", "city"] },
      { assetId: "4", author: "a4", tags: ["from_above", "cowboy_shot", "sky"] },
      { assetId: "5", author: "a5", tags: ["looking_at_viewer", "full_body", "simple_background"] },
      { assetId: "6", author: "a6", tags: ["from_below", "close-up", "outdoors"] },
      { assetId: "7", author: "a7", tags: ["profile", "upper_body", "bedroom"] },
      { assetId: "8", author: "a8", tags: ["looking_at_viewer", "full_body", "beach"] },
    ];
    const radar = analyzeCoverageRadar(diverse, { kind: "character" });
    expect(radar.gaps).toEqual([]);
    expect(radar.authorDiversity.singleArtistDominant).toBe(false);
  });
});

describe("analyzeStyleSubjectDiversity & buildBackfillQueries", () => {
  it("融合 Reverse-CCIP 同脸风险与主体性别/风景分布，生成角色与画风两类补采查询模板", () => {
    const styleAssets: CoverageAsset[] = [
      ...Array.from({ length: 9 }, (_, i) => ({
        assetId: `st${i}`,
        characters: i < 5 ? ["original_oc_girl"] : [],
        tags: ["1girl", "solo", "simple_background"],
      })),
      { assetId: "st9", tags: ["1boy", "solo", "detailed_background"] },
    ];

    const report = analyzeDatasetCoverage({
      kind: "style",
      assets: styleAssets,
      brief: createTrainingBrief({
        targetEntities: [{ kind: "artist", canonicalTag: "ask_(askzy)", displayName: "ask" }],
      }),
      sameFaceAudit: {
        clusters: [{ cluster_id: 0, asset_ids: ["st0", "st1", "st2", "st3"], share: 0.4 }],
        max_cluster_share: 0.4,
        concentration_risk: "high",
      },
    });

    expect(report.styleDiversity.concentrationRisk).toBe("high");
    expect(report.styleDiversity.gaps).toEqual(
      expect.arrayContaining(["subject_monoculture", "missing_scenery", "same_face_contamination"]),
    );

    const sameFaceQuery = report.backfillQueries.find((q) => q.gap === "same_face_contamination");
    expect(sameFaceQuery?.query).toBe("ask_(askzy) -original_oc_girl");
    const sceneryQuery = report.backfillQueries.find((q) => q.gap === "missing_scenery");
    expect(sceneryQuery?.query).toBe("ask_(askzy) scenery");
    expect(report.backfillQueries.find((q) => q.gap === "simple_background_bias")?.query).toBe("ask_(askzy) detailed_background");
  });

  it("Character 模式组合缺口生成强 Booru 补采查询，OC 模式切到 Pixiv 且不伪造 Danbooru 标签", () => {
    const charAssets: CoverageAsset[] = [
      ...Array.from({ length: 7 }, (_, i) => ({
        assetId: `c${i}`,
        clusterId: 0,
        author: "same_artist",
        tags: ["1girl", "looking_at_viewer", "upper_body", "simple_background", "school_uniform"],
      })),
      {
        assetId: "c7",
        clusterId: 1,
        author: "same_artist",
        tags: ["1girl", "looking_at_viewer", "upper_body", "white_background", "kimono"],
      },
    ];

    const charReport = analyzeDatasetCoverage({
      kind: "character",
      assets: charAssets,
      brief: createTrainingBrief({
        targetEntities: [{ kind: "character", canonicalTag: "char_tag", displayName: "Char" }],
      }),
    });

    for (const item of charReport.backfillQueries) {
      expect(item.site).toBe("danbooru");
      expect(item.query.split(" ")).toEqual(["char_tag", expect.any(String)]);
      expect(item.excludeTags).toEqual(item.query.split(" ").filter((tag) => tag.startsWith("-")));
    }
    expect(charReport.backfillQueries.find((q) => q.gap === "low_full_body")?.query).toBe("char_tag full_body");
    expect(charReport.backfillQueries.find((q) => q.gap === "simple_background_bias")?.query).toBe("char_tag detailed_background");
    expect(charReport.backfillQueries.find((q) => q.gap === "single_artist_dominance")?.query).toBe("char_tag -same_artist");
    expect(charReport.backfillQueries.find((q) => q.gap === "single_artist_dominance")).toMatchObject({
      reasonCode: "single_artist_dominance",
      reasonParams: { author: "same_artist" },
    });
    expect(charReport.backfillQueries.find((q) => q.gap === "tail_outfit")?.query).toBe(
      "char_tag kimono",
    );
    expect(charReport.backfillQueries.find((q) => q.gap === "tail_outfit")).toMatchObject({
      reasonCode: "tail_outfit",
      reasonParams: { label: "kimono", count: 1, maxImages: 6 },
    });
    expect(charReport.backfillQueries.find((q) => q.gap === "dominant_outfit")?.query).toBe(
      "char_tag -school_uniform",
    );
    expect(charReport.backfillQueries.find((q) => q.gap === "dominant_outfit")).toMatchObject({
      reasonCode: "dominant_outfit",
      reasonParams: { label: "school_uniform" },
    });

    // OC 模式默认走 pixiv，使用 displayName 而非伪造 Danbooru canonicalTag
    const ocQueries = buildBackfillQueries({
      kind: "character",
      brief: createTrainingBrief({
        unlistedOc: true,
        targetEntities: [{ kind: "character", canonicalTag: "fake_danbooru", displayName: "我的OC" }],
      }),
      radar: charReport.radar,
      forms: charReport.forms,
    });
    expect(ocQueries.every((q) => q.site === "pixiv")).toBe(true);
    expect(ocQueries[0]?.query).toContain("我的OC");
    expect(ocQueries[0]?.query).not.toContain("fake_danbooru");
  });

  it("Style 多样样本（含多人/风景/单男/其他）和 Concept 模式补采查询分支全覆盖", () => {
    const mixed = analyzeStyleSubjectDiversity(
      [
        { assetId: "1", tags: ["1girl", "1boy"] },
        { assetId: "2", tags: ["no_humans", "scenery"] },
        { assetId: "3", tags: ["1boy", "solo"] },
        { assetId: "4", tags: ["abstract_shape"] },
        { assetId: "5", tags: ["1girl", "my_char"] },
        { assetId: "6", tags: ["1girl", "my_char"] },
      ],
      {
        categoryOf: (t) => (t === "my_char" ? "character" : "general"),
        sameFaceAudit: { clusters: [], max_cluster_share: 0.25 },
      },
    );
    expect(mixed.concentrationRisk).toBe("moderate");
    expect(mixed.subjects.find((s) => s.key === "multi_subject")?.count).toBe(1);
    expect(mixed.subjects.find((s) => s.key === "scenery_no_humans")?.count).toBe(1);
    expect(mixed.subjects.find((s) => s.key === "other")?.count).toBe(1);

    const conceptQueries = buildBackfillQueries({
      kind: "concept",
      targetTag: "cyberpunk_visor",
      radar: {
        totalAssets: 10,
        viewpoint: [],
        framing: [],
        background: [],
        authorDiversity: {
          totalAssets: 10,
          knownAuthorCount: 0,
          knownAuthorShare: 0,
          uniqueAuthors: 0,
          topAuthors: [],
          dominantAuthor: null,
          dominantShare: 0,
          singleArtistDominant: false,
          entropy: 0,
        },
        gaps: ["simple_background_bias", "low_full_body"],
      },
    });
    expect(conceptQueries.map((q) => q.query)).toEqual(["cyberpunk_visor full_body", "cyberpunk_visor detailed_background"]);

    // Concept brief 锚定 conceptCoreTags，且 composition 模式不误报景别/角度缺口
    const compConcept = analyzeDatasetCoverage({
      kind: "concept",
      brief: createTrainingBrief({
        conceptMode: "composition",
        conceptCoreTags: ["dutch_angle", "close-up"],
      }),
      assets: Array.from({ length: 8 }, (_, i) => ({
        assetId: `cc_${i}`,
        tags: ["1girl", "dutch_angle", "close-up", "detailed_background"],
      })),
    });
    expect(compConcept.radar.gaps).not.toContain("low_full_body");
    expect(compConcept.radar.gaps).not.toContain("missing_side_back_views");
    expect(compConcept.captionStyle).toBe("booru_tags");
    expect(compConcept.naturalLanguageMode).toBe(false);
  });

  it("自然语言标注模式下关闭 Booru 标签缺口与补采查询，同时保留画师垄断与视觉同脸诊断", () => {
    const nlAssets: CoverageAsset[] = Array.from({ length: 6 }, (_, i) => ({
      assetId: `nl_${i}`,
      author: i < 5 ? "dominant_artist" : "other_artist",
      tags: [
        `A young anime girl with long blue hair stands in a sunlit room number ${i}. She is smiling softly at the viewer.`,
      ],
    }));

    const charReport = analyzeDatasetCoverage({
      kind: "character",
      assets: nlAssets,
    });
    expect(charReport.captionStyle).toBe("natural_language");
    expect(charReport.naturalLanguageMode).toBe(true);
    expect(charReport.radar.gaps).toEqual(["single_artist_dominance"]);
    expect(charReport.backfillQueries).toEqual([]);

    const styleReport = analyzeDatasetCoverage({
      kind: "style",
      assets: nlAssets,
      sameFaceAudit: {
        clusters: [{ cluster_id: 0, asset_ids: ["nl_0", "nl_1", "nl_2"], share: 0.5 }],
        max_cluster_share: 0.5,
        concentration_risk: "high",
      },
    });
    expect(styleReport.naturalLanguageMode).toBe(true);
    expect(styleReport.styleDiversity.gaps).toEqual(["same_face_contamination"]);
    expect(styleReport.backfillQueries).toEqual([]);
  });
});
