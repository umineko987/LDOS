import { describe, expect, it } from "vitest";

import {
  aspectBucketFor,
  auditCaptions,
  auditResolution,
  buildAbsorptionLedger,
  buildPreflightReport,
  computeBasePriorGuidance,
  estimateClipTokens,
  isLowResolution,
  recommendRepeats,
  type PreflightMember,
} from "./preflight.ts";
import { createTrainingBrief } from "./training-brief.ts";

describe("aspectBucketFor & isLowResolution", () => {
  it("将常见训练集比例归入对应桶，极端与无效比例归入 extreme / unknown", () => {
    expect(aspectBucketFor(1024, 1024)).toBe("1:1");
    expect(aspectBucketFor(832, 1216)).toBe("2:3");
    expect(aspectBucketFor(1216, 832)).toBe("3:2");
    expect(aspectBucketFor(800, 1000)).toBe("4:5");
    expect(aspectBucketFor(1000, 800)).toBe("5:4");
    expect(aspectBucketFor(1920, 1080)).toBe("16:9");
    expect(aspectBucketFor(1080, 1920)).toBe("9:16");
    expect(aspectBucketFor(512, 1600)).toBe("extreme");
    expect(aspectBucketFor(0, 1024)).toBe("unknown");
    expect(aspectBucketFor(-10, 10)).toBe("unknown");
  });

  it("按短边 < 768 识别低分图", () => {
    expect(isLowResolution(832, 1216)).toBe(false);
    expect(isLowResolution(768, 768)).toBe(false);
    expect(isLowResolution(640, 960)).toBe(true);
    expect(isLowResolution(500, 500)).toBe(true);
    expect(isLowResolution(0, 0)).toBe(true);
  });
});

describe("auditResolution", () => {
  it("计算长宽比分布、最小/中位分辨率与低分图列表", () => {
    const members: PreflightMember[] = [
      { asset_id: "a1", name: "a1.png", relative_path: "a1.png", width: 832, height: 1216 },
      { asset_id: "a2", name: "a2.png", relative_path: "a2.png", width: 1024, height: 1024 },
      { asset_id: "a3", name: "a3.png", relative_path: "sub/a3.png", width: 512, height: 768 },
      { asset_id: "a4", name: "a4.png", relative_path: "a4.png", width: 0, height: 0 },
    ];
    const audit = auditResolution(members);
    expect(audit.total).toBe(4);
    expect(audit.validCount).toBe(3);
    expect(audit.minWidth).toBe(512);
    expect(audit.minHeight).toBe(768);
    expect(audit.minShortSide).toBe(512);
    expect(audit.medianWidth).toBe(832);
    expect(audit.medianHeight).toBe(1024);
    expect(audit.medianShortSide).toBe(832);
    expect(audit.lowRes.map((item) => item.asset_id)).toEqual(["a4", "a3"]);
    expect(audit.buckets.map((bucket) => [bucket.key, bucket.count])).toEqual([
      ["1:1", 1],
      ["2:3", 2],
      ["unknown", 1],
    ]);
  });

  it("空集合与偶数项正确计算中位数", () => {
    expect(auditResolution([])).toMatchObject({
      total: 0,
      validCount: 0,
      minShortSide: null,
      medianShortSide: null,
      lowRes: [],
      buckets: [],
    });

    const even = auditResolution([
      { asset_id: "1", name: "1.png", relative_path: "1.png", width: 800, height: 1000 },
      { asset_id: "2", name: "2.png", relative_path: "2.png", width: 1000, height: 1000 },
    ]);
    expect(even.medianShortSide).toBe(900);
  });
});

describe("estimateClipTokens & auditCaptions", () => {
  it("估算 CLIP token 并识别空/过短/超75/缺触发词/脏标签", () => {
    expect(estimateClipTokens([])).toBe(0);
    expect(estimateClipTokens(["   "])).toBe(0);
    expect(estimateClipTokens(["sks", "1girl", "solo"])).toBe(5);

    const longTags = Array.from({ length: 42 }, (_, index) => `descriptive_tag_${index}`);
    expect(estimateClipTokens(longTags)).toBeGreaterThan(75);

    const audit = auditCaptions(
      [
        { asset_id: "1", name: "1.png", state: "blank", tags: [] },
        { asset_id: "2", name: "2.png", state: "normal", tags: ["1girl", "watermark"] },
        { asset_id: "3", name: "3.png", state: "normal", tags: ["sks", ...longTags] },
        { asset_id: "4", name: "4.png", state: "normal", tags: ["watermark", "patreon_username"] },
      ],
      {
        triggerWord: "sks",
        pinTrigger: false,
        blacklist: ["patreon_username"],
      },
    );

    expect(audit.empty.map((item) => item.asset_id)).toEqual(["1"]);
    expect(audit.short.map((item) => item.asset_id)).toEqual(["2", "4"]);
    expect(audit.overTokenLimit.map((item) => item.asset_id)).toEqual(["3"]);
    expect(audit.missingTrigger.map((item) => item.asset_id)).toEqual(["1", "2", "4"]);
    expect(audit.dirtyTags).toEqual([{ tag: "watermark", count: 2 }]);
    expect(audit.maxTokens).toBeGreaterThan(75);
  });

  it("黑名单清空整条 caption 时计为空标注，开启 pinTrigger 时不报缺触发词", () => {
    const audit = auditCaptions(
      [{ asset_id: "1", name: "1.png", state: "normal", tags: ["watermark"] }],
      { triggerWord: "sks", pinTrigger: true, blacklist: "watermark" },
    );
    expect(audit.empty.map((item) => item.asset_id)).toEqual(["1"]);
    expect(audit.missingTrigger).toEqual([]);
    expect(audit.dirtyTags).toEqual([]);
  });
});

describe("recommendRepeats & buildPreflightReport", () => {
  it("依据 kind 和存活图数计算推荐 repeats 与每 epoch 步数并限幅到 [1, 100]", () => {
    expect(recommendRepeats("character", 30, 10)).toMatchObject({
      recommendedRepeats: 10,
      currentStepsPerEpoch: 300,
      recommendedStepsPerEpoch: 300,
      targetRange: [200, 400],
    });
    expect(recommendRepeats("style", 30, 10)).toMatchObject({
      recommendedRepeats: 20,
      recommendedStepsPerEpoch: 600,
      targetRange: [400, 800],
    });
    expect(recommendRepeats("concept", 2, 10).recommendedRepeats).toBe(100);
    expect(recommendRepeats("character", 1000, 10).recommendedRepeats).toBe(1);
    expect(recommendRepeats("character", 0, 0)).toMatchObject({
      recommendedRepeats: 10,
      currentRepeats: 10,
      currentStepsPerEpoch: 0,
    });
  });

  it("综合输出 ready / attention / warning 状态并保持向后兼容", () => {
    const clean = buildPreflightReport({
      kind: "character",
      members: [{ asset_id: "1", name: "1.png", relative_path: "1.png", width: 1024, height: 1024 }],
      captions: [{ asset_id: "1", name: "1.png", state: "normal", tags: ["sks", "1girl", "solo"] }],
      triggerWord: "sks",
      pinTrigger: true,
    });
    expect(clean.status).toBe("ready");
    expect(clean.absorption.accidentalRisks).toEqual([]);

    const attention = buildPreflightReport({
      kind: "style",
      members: [{ asset_id: "1", name: "1.png", relative_path: "1.png", width: 512, height: 512 }],
      captions: [{ asset_id: "1", name: "1.png", state: "normal", tags: ["1girl", "solo", "smile"] }],
    });
    expect(attention.status).toBe("attention");

    const warning = buildPreflightReport({
      kind: "concept",
      members: [{ asset_id: "1", name: "1.png", relative_path: "1.png", width: 1024, height: 1024 }],
      captions: [{ asset_id: "1", name: "1.png", state: "blank", tags: [] }],
      sampledCap: true,
    });
    expect(warning.status).toBe("warning");
    expect(warning.sampledCap).toBe(true);
  });
});

describe("AbsorptionLedger & computeBasePriorGuidance (触发词吸收账本与样本建议)", () => {
  it("Character 预检：记录预期吸收标签并拦截黑名单误删白底、未标白底泄露、单画师垄断与残留 chibi", () => {
    const captions = [
      { asset_id: "1", name: "1.png", state: "normal", tags: ["sks", "blue_hair", "1girl", "solo", "school_uniform", "chibi"] },
      { asset_id: "2", name: "2.png", state: "normal", tags: ["sks", "blue_hair", "1girl", "solo", "simple_background"] },
      { asset_id: "3", name: "3.png", state: "normal", tags: ["sks", "blue_hair", "1girl", "solo", "smile"] },
      { asset_id: "4", name: "4.png", state: "normal", tags: ["sks", "blue_hair", "1girl", "solo", "dress"] },
    ];

    const report = buildPreflightReport({
      kind: "character",
      members: captions.map((c) => ({ asset_id: c.asset_id, name: c.name, relative_path: c.name, width: 1024, height: 1024 })),
      captions,
      triggerWord: "sks",
      pinTrigger: true,
      // 预期吸收 blue_hair，但误把 simple_background 放进黑名单，且试图用黑名单掩盖 chibi
      blacklist: ["blue_hair", "simple_background", "chibi"],
      brief: createTrainingBrief({
        targetEntities: [{ kind: "character", canonicalTag: "hatsune_miku", displayName: "Miku", priorTier: "strong" }],
      }),
      characterPrior: {
        canonicalTag: "hatsune_miku",
        looks: ["blue_hair", "twintails"],
        outfit: ["school_uniform"],
        variants: [],
        basePriorTier: "strong",
        danbooruCount: 95000,
        soloCount: 60000,
      },
      provenance: [
        { asset_id: "1", author: "one_artist" },
        { asset_id: "2", author: "one_artist" },
        { asset_id: "3", author: "one_artist" },
        { asset_id: "4", author: "other_artist" },
      ],
      taggerScores: [
        // 4 张图视觉上全都是白底，但 caption 都没写 white_background → 未标白底泄露！
        { assetId: "1", scores: { white_background: 0.88, sketch: 0.72 } },
        { assetId: "2", scores: { white_background: 0.85 } },
        { assetId: "3", scores: { white_background: 0.91 } },
        { assetId: "4", scores: { white_background: 0.79 } },
      ],
    });

    expect(report.status).toBe("warning");
    expect(report.absorption.expectedAbsorbed.map((e) => [e.tag, e.source])).toEqual([
      ["blue_hair", "blacklisted"],
      ["twintails", "prior_omitted"],
    ]);

    const codes = report.absorption.accidentalRisks.map((r) => r.code);
    expect(codes).toEqual(
      expect.arrayContaining([
        "blacklisted_bias_tag",
        "untagged_visual_leak",
        "character_single_artist_dominance",
        "anti_pattern_surviving",
      ]),
    );

    const anti = report.absorption.accidentalRisks.find((r) => r.code === "anti_pattern_surviving");
    expect(anti?.tags).toEqual(["chibi", "sketch"]);
    expect(anti?.affectedAssetIds).toEqual(["1"]);
  });

  it("Style 预检：记录 artist / style_medium 预期吸收，并告警 Reverse-CCIP 同脸风险与黑名单删角色外貌", () => {
    const ledger = buildAbsorptionLedger({
      kind: "style",
      totalSurviving: 20,
      captions: [
        { asset_id: "1", name: "1.png", state: "normal", tags: ["sks_style", "ask_(askzy)", "painterly", "blue_hair", "1girl"] },
        { asset_id: "2", name: "2.png", state: "normal", tags: ["sks_style", "ask_(askzy)", "painterly", "1girl", "solo"] },
        { asset_id: "3", name: "3.png", state: "normal", tags: ["sks_style", "ask_(askzy)", "painterly", "1girl", "solo"] },
        { asset_id: "4", name: "4.png", state: "normal", tags: ["sks_style", "ask_(askzy)", "painterly", "1girl", "solo"] },
      ],
      blacklist: "ask_(askzy), painterly, blue_hair",
      categoryOf: (tag) => (tag === "ask_(askzy)" ? "artist" : "general"),
      brief: createTrainingBrief({ styleMode: "absorb_medium" }),
      sameFaceAudit: {
        clusters: [{ cluster_id: 0, asset_ids: ["1", "2", "3"], share: 0.35 }],
        max_cluster_share: 0.35,
        concentration_risk: "high",
      },
    });

    expect(ledger.expectedAbsorbed.map((e) => e.tag)).toEqual(["ask_(askzy)", "painterly"]);
    expect(ledger.accidentalRisks.map((r) => r.code)).toEqual(
      expect.arrayContaining(["style_character_tag_blacklisted", "style_same_face_concentration"]),
    );

    // 中等 CCIP 同脸风险在无其他高危风险时提升 Preflight 到 attention
    const modReport = buildPreflightReport({
      kind: "style",
      members: Array.from({ length: 4 }, (_, i) => ({
        asset_id: `m${i}`,
        name: `m${i}.png`,
        relative_path: `m${i}.png`,
        width: 1024,
        height: 1024,
      })),
      captions: Array.from({ length: 4 }, (_, i) => ({
        asset_id: `m${i}`,
        name: `m${i}.png`,
        state: "normal",
        tags: ["sks_style", "1girl", "solo"],
      })),
      sameFaceAudit: {
        clusters: [{ cluster_id: 0, asset_ids: ["m0"], share: 0.25 }],
        max_cluster_share: 0.25,
      },
    });
    expect(modReport.status).toBe("attention");
  });

  it("少量已知画师的来源信息不会触发整库画师垄断预警", () => {
    const report = buildAbsorptionLedger({
      kind: "character", totalSurviving: 20,
      provenance: ["1", "2", "3"].map((asset_id) => ({ asset_id, author: "one_artist" })),
    });
    expect(report.accidentalRisks.map((risk) => risk.code)).not.toContain("character_single_artist_dominance");
  });
  it("支持通过 caption 中的 artist/character 标签检测单画师与角色集中（无 provenance 时）", () => {
    const charLedger = buildAbsorptionLedger({
      kind: "character",
      totalSurviving: 4,
      captions: [
        { asset_id: "1", name: "1.png", state: "normal", tags: ["artist_a", "1girl"] },
        { asset_id: "2", name: "2.png", state: "normal", tags: ["artist_a", "1girl"] },
        { asset_id: "3", name: "3.png", state: "normal", tags: ["artist_a", "1girl"] },
        { asset_id: "4", name: "4.png", state: "normal", tags: ["artist_b", "1girl"] },
      ],
      categoryOf: (t) => (t.startsWith("artist_") ? "artist" : "general"),
    });
    expect(charLedger.accidentalRisks.map((r) => r.code)).toContain("character_single_artist_dominance");

    const styleLedger = buildAbsorptionLedger({
      kind: "style",
      totalSurviving: 4,
      captions: [
        { asset_id: "1", name: "1.png", state: "normal", tags: ["char_x", "1girl"] },
        { asset_id: "2", name: "2.png", state: "normal", tags: ["char_x", "1girl"] },
        { asset_id: "3", name: "3.png", state: "normal", tags: ["char_y", "1girl"] },
        { asset_id: "4", name: "4.png", state: "normal", tags: ["char_z", "1girl"] },
      ],
      categoryOf: (t) => (t.startsWith("char_") ? "character" : "general"),
    });
    expect(styleLedger.accidentalRisks.map((r) => r.code)).toContain("style_same_face_concentration");
  });

  it("basePriorGuidance 按对象收录量、OC 开关与有效簇多样性熵校准预算与过拟合风险", () => {
    const strongPrior = computeBasePriorGuidance({
      kind: "character",
      imageCount: 30,
      brief: createTrainingBrief({
        targetEntities: [{ kind: "character", canonicalTag: "miku", displayName: "Miku", priorTier: "strong" }],
      }),
      clusterSizes: [8, 8, 7, 7],
    });
    expect(strongPrior.priorTier).toBe("strong");
    expect(strongPrior.recommendedImageRange).toEqual([15, 45]);
    expect(strongPrior.captionStrategy).toBe("minimal_delta");
    expect(strongPrior.overfitRisk).toBe("low");
    expect(strongPrior.effectiveClusterCount).toBeCloseTo(4, 1);
    expect(strongPrior.notes).toContain("strong_prior_light_budget");

    // 30 张图却高度集中在 1 个簇 → 有效簇数 < 2 → high overfitRisk
    const collapsedClusters = computeBasePriorGuidance({
      kind: "character",
      imageCount: 30,
      brief: createTrainingBrief({
        targetEntities: [{ kind: "character", canonicalTag: "miku", displayName: "Miku", priorTier: "strong" }],
      }),
      clusterSizes: [28, 1, 1],
    });
    expect(collapsedClusters.overfitRisk).toBe("high");
    expect(collapsedClusters.notes).toContain("low_cluster_diversity");

    // OC 需要更丰富的图量与描述性标注
    const originalCharacter = computeBasePriorGuidance({
      kind: "character",
      imageCount: 40,
      brief: createTrainingBrief({ annotationTarget: "prose", unlistedOc: true }),
      clusterSizes: [15, 15, 10],
    });
    expect(originalCharacter.priorTier).toBe("unlisted");
    expect(originalCharacter.captionStrategy).toBe("rich_descriptive");
    expect(originalCharacter.overfitRisk).toBe("moderate");
    expect(originalCharacter.notes).toEqual(
      expect.arrayContaining(["unlisted_oc_needs_diversity", "under_recommended_images"]),
    );

    // 概念健康预算
    const sparseConcept = computeBasePriorGuidance({
      kind: "concept",
      imageCount: 50,
      brief: createTrainingBrief({
        targetEntities: [{ kind: "character", canonicalTag: "c", displayName: "c", priorTier: "sparse" }],
      }),
      clusterSizes: [10, 10, 10, 10, 10],
    });
    expect(sparseConcept.captionStrategy).toBe("standard_booru");
    expect(sparseConcept.overfitRisk).toBe("low");
    expect(sparseConcept.notes).toEqual(["healthy_budget_and_diversity"]);
  });

  it("Concept 预检：显式声明的 conceptCoreTags 归入预期吸收而不误报 blacklisted_bias_tag 或 untagged_visual_leak", () => {
    const captions = Array.from({ length: 4 }, (_, i) => ({
      asset_id: `c${i}`,
      name: `c${i}.png`,
      state: "normal",
      tags: ["sks_pose", "arms_up", "1girl", "detailed_background"],
    }));

    const report = buildPreflightReport({
      kind: "concept",
      members: captions.map((c) => ({ asset_id: c.asset_id, name: c.name, relative_path: c.name, width: 1024, height: 1024 })),
      captions,
      triggerWord: "sks_pose",
      blacklist: ["arms_up"],
      brief: createTrainingBrief({
        conceptMode: "pose_action",
        conceptCoreTags: ["arms_up", "stretching"],
        targetEntities: [{ kind: "concept", canonicalTag: "arms_up", displayName: "Arms Up", priorTier: "strong" }],
      }),
      taggerScores: captions.map((c) => ({ assetId: c.asset_id, scores: { arms_up: 0.9, stretching: 0.85 } })),
    });

    expect(report.absorption.expectedAbsorbed.map((e) => [e.tag, e.source])).toEqual([
      ["arms_up", "blacklisted"],
      ["stretching", "prior_omitted"],
    ]);
    expect(report.absorption.accidentalRisks).toEqual([]);
    expect(report.absorption.basePriorGuidance.priorTier).toBe("strong");
    expect(report.status).toBe("ready");
  });

  it("按训练目标分别估算两轨，不对描述应用标签清洗，完全没有描述时双轨不误报", () => {
    const item = { asset_id: "a", name: "a.jpg", state: "normal", tags: [] };
    const input = {
      kind: "character" as const,
      members: [{ ...item, relative_path: item.name, width: 1024, height: 1024 }],
      captions: [{ ...item, tags: ["girl", "solo", "smile"] }],
      prose: [{ ...item, text: "blue, white.\n" + "花".repeat(100) }],
      blacklist: ["blue"],
    };
    const both = buildPreflightReport(input);
    expect(both.captions?.tokenLimit).toBe(75);
    expect(both.prose).toMatchObject({ tokenLimit: 256, maxTokens: 105, overTokenLimit: [], dirtyTags: [], empty: [] });
    expect(both.status).toBe("ready");
    expect(buildPreflightReport({ ...input, prose: [item] }).prose).toBeNull();
    const prose = [{ ...item, text: "word ".repeat(257) }];
    expect(buildPreflightReport({ ...input, prose }).status).toBe("warning");
    const tags = buildPreflightReport({ ...input, prose, brief: createTrainingBrief({ annotationTarget: "tags" }) });
    expect(tags.prose).toBeNull();
    expect(tags.status).toBe("ready");
    const brief = createTrainingBrief({ annotationTarget: "prose" });
    expect(buildPreflightReport({ ...input, brief, prose: [item] }).prose?.empty).toHaveLength(1);
    const boundary = { ...input, brief, prose: [{ ...item, text: "word ".repeat(256) }], triggerWord: "alice" };
    expect(buildPreflightReport(boundary).status).toBe("ready");
    expect(buildPreflightReport({ ...boundary, proseTrigger: true }).prose?.overTokenLimit).toHaveLength(1);
  });
  it("自然语言模式预检：抑制 Booru 词频误报与 short 误判，同时保留分辨率、作者垄断与视觉反模式诊断", () => {
    const nlCaptions = Array.from({ length: 4 }, (_, i) => ({
      asset_id: `n${i}`,
      name: `n${i}.png`,
      state: "normal",
      tags: [],
      text: "An anime girl with long blue hair stands in a bright sunlit classroom, wearing a navy uniform.",
    }));

    const report = buildPreflightReport({
      kind: "character",
      members: nlCaptions.map((c) => ({ asset_id: c.asset_id, name: c.name, relative_path: c.name, width: 1024, height: 1024 })),
      brief: createTrainingBrief({ annotationTarget: "prose" }),
      prose: nlCaptions,
      triggerWord: "sks",
      pinTrigger: true,
      blacklist: ["simple_background"],
      provenance: [
        { asset_id: "n0", author: "same_author" },
        { asset_id: "n1", author: "same_author" },
        { asset_id: "n2", author: "same_author" },
        { asset_id: "n3", author: "other_author" },
      ],
      taggerScores: nlCaptions.map((c) => ({
        assetId: c.asset_id,
        scores: { white_background: 0.9, ...(c.asset_id === "n0" ? { chibi: 0.85 } : {}) },
      })),
    });

    expect(report.naturalLanguageMode).toBe(true);
    expect(report.captions).toBeNull();
    expect(report.prose?.short).toEqual([]);
    expect(report.absorption.expectedAbsorbed).toEqual([]);
    const riskCodes = report.absorption.accidentalRisks.map((r) => r.code);
    // 抑制 Booru 标签泄露误报
    expect(riskCodes).not.toContain("blacklisted_bias_tag");
    expect(riskCodes).not.toContain("untagged_visual_leak");
    // 保留作者集中与视觉反模式诊断
    expect(riskCodes).toContain("character_single_artist_dominance");
    expect(riskCodes).toContain("anti_pattern_surviving");
  });
});
