import { describe, expect, it } from "vitest";

import { frequencyTable } from "./captions.ts";
import {
  classifyKeepForPromptBucket,
  cooccurrenceBand,
  detectCaptionStyle,
  distillFromFrequencyTable,
  distillSemanticTags,
  distillTags,
  findSubThresholdRepairs,
  isNoisyPlatformTag,
  isWatermarkOrCreditTag,
  taggerModelProfile,
} from "./distill.ts";
import { createKnowledgeLookup, type CharacterPriorProfile } from "./knowledge-types.ts";
import { createTrainingBrief } from "./training-brief.ts";

describe("cooccurrenceBand & noisy tag detectors", () => {
  it("按共现比例分层到 core / variable / mid / tail", () => {
    expect(cooccurrenceBand(8, 10)).toBe("core");
    expect(cooccurrenceBand(75, 100)).toBe("core");
    expect(cooccurrenceBand(5, 10)).toBe("variable");
    expect(cooccurrenceBand(30, 100)).toBe("variable");
    expect(cooccurrenceBand(2, 10)).toBe("mid");
    expect(cooccurrenceBand(1, 10)).toBe("mid");
    expect(cooccurrenceBand(1, 20)).toBe("tail");
    expect(cooccurrenceBand(0, 10)).toBe("tail");
    expect(cooccurrenceBand(5, 0)).toBe("tail");
  });

  it("识别水印署名与常见平台噪声标签（含下划线/空格写法）", () => {
    expect(isWatermarkOrCreditTag("watermark")).toBe(true);
    expect(isWatermarkOrCreditTag("patreon_username")).toBe(true);
    expect(isWatermarkOrCreditTag("patreon username")).toBe(true);
    expect(isWatermarkOrCreditTag("1girl")).toBe(false);
    expect(isNoisyPlatformTag("english_text")).toBe(true);
    expect(isNoisyPlatformTag("commentary_request")).toBe(true);
    expect(isNoisyPlatformTag("solo")).toBe(false);
  });
});

describe("distillTags (向后兼容 + 强 Booru 偏置与反模式防护)", () => {
  const sampleEntries = [
    { tag: "sks", count: 20, category: "character" as const },
    { tag: "hatsune_miku", count: 18, category: "character" as const },
    { tag: "blue_hair", count: 16, category: "general" as const },
    { tag: "smile", count: 10, category: "general" as const },
    { tag: "ask_(askzy)", count: 8, category: "artist" as const },
    { tag: "watermark", count: 8, category: "general" as const },
    { tag: "highres", count: 18, category: "meta" as const },
    { tag: "rare_prop", count: 1, category: "general" as const },
    { tag: "mid_pose", count: 3, category: "general" as const },
  ];

  it("character 类型：建议清理 >=75% 固有角色外貌与噪声元标签，保留变化特征并保护触发词", () => {
    const result = distillTags({
      kind: "character",
      total: 20,
      entries: sampleEntries,
      triggerWord: "sks",
      blacklist: ["highres"],
    });

    expect(result.counts).toEqual({
      core: 4,
      variable: 3,
      mid: 1,
      tail: 1,
      recommended: 4,
      pendingRecommended: 3,
    });

    const trigger = result.bands.core.find((item) => item.tag === "sks");
    expect(trigger?.protectedTrigger).toBe(true);
    expect(trigger?.recommended).toBe(false);

    expect(result.recommended.map((item) => item.tag)).toEqual([
      "hatsune_miku",
      "highres",
      "blue_hair",
      "watermark",
    ]);
    expect(result.pendingRecommended.map((item) => item.tag)).toEqual([
      "hatsune_miku",
      "blue_hair",
      "watermark",
    ]);
    expect(result.bands.variable.find((item) => item.tag === "smile")?.recommended).toBe(false);
  });

  it("强 Booru 防呆：即使未安装知识包，也绝不把 1girl/solo/looking_at_viewer/upper_body/simple_background/chibi/sketch 标为删标签", () => {
    const result = distillTags({
      kind: "character",
      total: 20,
      triggerWord: "sks",
      entries: [
        { tag: "sks", count: 20, category: "character" },
        { tag: "1girl", count: 20, category: "general" },
        { tag: "solo", count: 19, category: "general" },
        { tag: "looking_at_viewer", count: 18, category: "general" },
        { tag: "upper_body", count: 17, category: "general" },
        { tag: "simple_background", count: 16, category: "general" },
        { tag: "white_background", count: 16, category: "general" },
        { tag: "smile", count: 16, category: "general" },
        { tag: "school_uniform", count: 18, category: "general" },
        { tag: "glasses", count: 18, category: "general" },
        { tag: "painterly", count: 18, category: "general" },
        { tag: "chibi", count: 18, category: "general" },
        { tag: "4koma", count: 16, category: "general" },
        { tag: "sketch", count: 16, category: "general" },
        { tag: "monochrome", count: 16, category: "general" },
        { tag: "blue_hair", count: 19, category: "general" },
        { tag: "watermark", count: 5, category: "general" },
      ],
    });

    expect(result.recommended.map((item) => item.tag)).toEqual(["blue_hair", "watermark"]);
    expect(result.bands.core.find((item) => item.tag === "1girl")?.biasGuard).toBe("composition_bias");
    expect(result.bands.core.find((item) => item.tag === "simple_background")?.biasGuard).toBe("background_bias");
    expect(result.bands.core.find((item) => item.tag === "smile")?.biasGuard).toBe("pose_bias");
    expect(result.bands.core.find((item) => item.tag === "chibi")?.imageActionHint).toBe("exclude_image");
    expect(result.bands.core.find((item) => item.tag === "monochrome")?.imageActionHint).toBe("exclude_image");
  });

  it("lock_signature_outfit 模式下高频服装允许吸收，body_only 下则保留", () => {
    const entries = [
      { tag: "school_uniform", count: 18, category: "general" as const },
      { tag: "blue_hair", count: 18, category: "general" as const },
    ];
    const bodyOnly = distillTags({
      kind: "character",
      total: 20,
      entries,
      brief: createTrainingBrief({ characterMode: "body_only" }),
    });
    expect(bodyOnly.recommended.map((item) => item.tag)).toEqual(["blue_hair"]);

    const locked = distillTags({
      kind: "character",
      total: 20,
      entries,
      brief: createTrainingBrief({ characterMode: "lock_signature_outfit" }),
    });
    expect(locked.recommended.map((item) => item.tag)).toEqual(["blue_hair", "school_uniform"]);
  });

  it("style 类型：建议清理 artist 标签与水印/元噪声，保留角色与通用主体标签并标记内容纠缠", () => {
    const result = distillTags({
      kind: "style",
      total: 20,
      entries: sampleEntries,
      triggerWord: "sks_style",
    });

    expect(result.recommended.map((item) => item.tag)).toEqual(["highres", "ask_(askzy)", "watermark"]);
    expect(result.bands.core.find((item) => item.tag === "hatsune_miku")?.recommended).toBe(false);
    expect(result.bands.core.find((item) => item.tag === "hatsune_miku")?.biasGuard).toBe("style_content_entanglement");
    expect(result.bands.core.find((item) => item.tag === "blue_hair")?.recommended).toBe(false);
  });

  it("concept 类型：建议清理 >=75% 核心概念通用标签和元噪声，保护构图/背景标签", () => {
    const result = distillTags({
      kind: "concept",
      total: 20,
      entries: [...sampleEntries, { tag: "1girl", count: 20, category: "general" }],
      triggerWord: "my_concept",
    });

    expect(result.recommended.map((item) => item.tag)).toEqual(["highres", "blue_hair", "watermark"]);
    expect(result.bands.core.find((item) => item.tag === "1girl")?.recommended).toBe(false);
    expect(result.bands.core.find((item) => item.tag === "hatsune_miku")?.recommended).toBe(false);
  });

  it("支持从 FrequencyTable 和 categoryOf 推导类别，安全保护 1girl 并跳过空标签", () => {
    const table = frequencyTable(
      [
        ["sks", "1girl", "twintails", "watermark"],
        ["sks", "1girl", "twintails"],
        ["sks", "1girl", "twintails", "hat"],
        ["sks", "1girl"],
      ],
      { triggerWord: "sks" },
    );
    const result = distillFromFrequencyTable(table, {
      kind: "character",
      triggerWord: "sks",
      blacklist: [],
    });

    expect(result.total).toBe(4);
    expect(result.bands.core.find((item) => item.tag === "sks")?.protectedTrigger).toBe(true);
    // 1girl 受构图偏置保护，不再被误删；twintails (3/4 = 75%) 与 watermark 被正确建议吸收/清理
    expect(result.bands.core.find((item) => item.tag === "1girl")?.recommended).toBe(false);
    expect(result.bands.core.find((item) => item.tag === "1girl")?.biasGuard).toBe("composition_bias");
    expect(result.recommended.map((item) => item.tag)).toEqual(["twintails", "watermark"]);

    const custom = distillTags({
      kind: "style",
      total: 2,
      entries: [
        { tag: "  ", count: 2 },
        { tag: "custom_artist", count: 2 },
      ],
      categoryOf: (tag) => (tag === "custom_artist" ? "artist" : undefined),
    });
    expect(custom.recommended.map((item) => item.tag)).toEqual(["custom_artist"]);
  });
});

describe("findSubThresholdRepairs (簇内子阈值一致性修复)", () => {
  it("同簇 >=60% 达标且其余成员落在 [0.10, threshold) 时返回精确待补标列表", () => {
    const clusterOf = new Map<string, number>([
      ["a1", 1],
      ["a2", 1],
      ["a3", 1],
      ["a4", 1],
      ["a5", 1],
      ["b1", 2],
      ["b2", 2], // 簇 2 只有 2 张，低于 minClusterSize=3
      ["orphan", 99],
    ]);

    const repairs = findSubThresholdRepairs({
      clusterOf,
      threshold: 0.35,
      ignoreTags: ["ignored_prop"],
      candidates: [
        { assetId: "a1", scores: { sailor_collar: 0.88, pleated_skirt: 0.81, watermark: 0.9, ignored_prop: 0.9 } },
        { assetId: "a2", scores: { sailor_collar: 0.72, pleated_skirt: 0.65, watermark: 0.85, ignored_prop: 0.8 } },
        { assetId: "a3", scores: { sailor_collar: 0.64, pleated_skirt: 0.52, watermark: 0.7, ignored_prop: 0.7 } },
        { assetId: "a4", scores: { sailor_collar: 0.24, pleated_skirt: 0.05, watermark: 0.2, ignored_prop: 0.2 } },
        { assetId: "a5", scores: { sailor_collar: 0.16, pleated_skirt: 0.29, chibi: 0.25 } },
        { assetId: "b1", scores: { kimono: 0.9 } },
        { assetId: "b2", scores: { kimono: 0.2 } },
        { assetId: "unclustered", scores: { kimono: 0.2 } },
      ],
    });

    // sailor_collar: 3/5 (60%) 过阈值，a4 (0.24) 和 a5 (0.16) 落入 [0.10, 0.35)
    // pleated_skirt: 3/5 (60%) 过阈值，a5 (0.29) 落入 [0.10, 0.35)，a4 (0.05) 低于 0.10 不计
    // watermark / ignored_prop / chibi 均被跳过
    expect(repairs.map((item) => item.tag)).toEqual(["sailor_collar", "pleated_skirt"]);
    expect(repairs[0]).toMatchObject({
      tag: "sailor_collar",
      clusterId: 1,
      clusterSize: 5,
      presentCount: 3,
      presentRatio: 0.6,
      missedAssetIds: ["a4", "a5"],
      scores: { a4: 0.24, a5: 0.16 },
      slot: "identity_mutable",
    });
    expect(repairs[0]!.meanMissedScore).toBeCloseTo(0.2, 5);
    expect(repairs[1]).toMatchObject({
      tag: "pleated_skirt",
      missedAssetIds: ["a5"],
      scores: { a5: 0.29 },
    });
  });

  it("支持 Record 形式的 clusterOf、Map 分数、activeTags 覆盖和函数阈值", () => {
    const repairs = findSubThresholdRepairs({
      clusterOf: { x1: "summer", x2: "summer", x3: "summer" },
      threshold: (tag) => (tag === "straw_hat" ? 0.4 : 0.35),
      candidates: [
        { assetId: "x1", activeTags: ["straw_hat"], scores: new Map([["straw_hat", 0.3]]) },
        { assetId: "x2", activeTags: ["straw_hat"], scores: new Map([["straw_hat", 0.8]]) },
        { assetId: "x3", activeTags: [], scores: new Map([["straw_hat", 0.25], ["bad", Number.NaN]]) },
      ],
    });
    expect(repairs).toHaveLength(1);
    expect(repairs[0]).toMatchObject({
      tag: "straw_hat",
      clusterId: "summer",
      threshold: 0.4,
      missedAssetIds: ["x3"],
      scores: { x3: 0.25 },
    });
  });
});

describe("distillSemanticTags (四象限语义解耦引擎)", () => {
  const knowledge = createKnowledgeLookup({
    tags: [
      {
        canonicalTag: "old_ribbon_alias",
        loraSlot: "identity_mutable",
        danbooruCategory: "general",
        otherNames: [],
        aliasOf: "neck_ribbon",
        implies: [],
        nearSynonyms: [],
      },
      {
        canonicalTag: "neck_ribbon",
        loraSlot: "identity_mutable",
        danbooruCategory: "general",
        otherNames: ["领结缎带"],
        implies: ["ribbon"],
        nearSynonyms: ["throat_ribbon"],
      },
      {
        canonicalTag: "throat_ribbon",
        loraSlot: "identity_mutable",
        danbooruCategory: "general",
        otherNames: [],
        implies: [],
        nearSynonyms: ["neck_ribbon"],
      },
      {
        canonicalTag: "ribbon",
        loraSlot: "identity_mutable",
        danbooruCategory: "general",
        otherNames: [],
        implies: [],
        nearSynonyms: [],
      },
    ],
  });

  const mikuPrior: CharacterPriorProfile = {
    canonicalTag: "hatsune_miku",
    baseCharacter: "hatsune_miku",
    looks: ["aqua_hair", "twintails", "mole_under_eye", "hair_tubes"],
    outfit: ["detached_sleeves", "necktie"],
    variants: ["snow_miku"],
    basePriorTier: "strong",
    danbooruCount: 95000,
    soloCount: 62000,
  };

  it("Character 模式：完整分拣 4 象限、三角先验漏标、子阈值修复、别名/近义词/蕴含/反模式整图排除", () => {
    const candidateScores = Array.from({ length: 10 }, (_, idx) => {
      const id = `img_${idx}`;
      return {
        assetId: id,
        scores: {
          // mole_under_eye 从未过 0.35 阈值，但 6 张图落在 [0.12, 0.35) → 三角漏标！
          mole_under_eye: idx < 6 ? 0.22 : 0.04,
          // hair_tubes 有 2 张过阈值，另有 4 张在 [0.12, 0.35) → 三角漏标！
          hair_tubes: idx < 2 ? 0.7 : idx < 6 ? 0.21 : 0.03,
          // detached_sleeves 在簇 0 里 3/4 过阈值，img_3 得 0.2 → 子阈值修复！
          detached_sleeves: idx < 3 ? 0.8 : idx === 3 ? 0.2 : 0.05,
        },
      };
    });

    const clusterOf: Record<string, number> = {
      img_0: 0,
      img_1: 0,
      img_2: 0,
      img_3: 0,
      img_4: 1,
      img_5: 1,
      img_6: 1,
      img_7: 1,
      img_8: 1,
      img_9: 1,
    };

    const summary = distillSemanticTags({
      kind: "character",
      total: 10,
      triggerWord: "sks_miku",
      brief: createTrainingBrief({
        characterMode: "body_only",
        targetEntities: [{ kind: "character", canonicalTag: "hatsune_miku", displayName: "Miku" }],
      }),
      knowledge,
      characterPrior: mikuPrior,
      clusterOf,
      candidateScores,
      activeThreshold: 0.35,
      overTokenBudget: true,
      entries: [
        { tag: "sks_miku", count: 10, category: "character" },
        { tag: "hatsune_miku", count: 9, category: "character" },
        { tag: "aqua_hair", count: 9, category: "general" },
        { tag: "hair_tubes", count: 2, category: "general" },
        { tag: "1girl", count: 10, category: "general" },
        { tag: "looking_at_viewer", count: 8, category: "general" },
        { tag: "upper_body", count: 8, category: "general" },
        { tag: "white_background", count: 8, category: "general" },
        { tag: "smile", count: 8, category: "general" },
        { tag: "detached_sleeves", count: 3, category: "general" },
        { tag: "neck_ribbon", count: 6, category: "general" },
        { tag: "throat_ribbon", count: 2, category: "general" },
        { tag: "ribbon", count: 6, category: "general" },
        { tag: "old_ribbon_alias", count: 3, category: "general" },
        { tag: "watermark", count: 4, category: "general" },
        { tag: "highres", count: 10, category: "meta" },
        { tag: "chibi", count: 2, category: "general" },
        { tag: "4koma", count: 1, category: "general" },
        { tag: "gender_swap", count: 1, category: "general" },
      ],
    });

    // 触发词独立保护
    expect(summary.protectedTriggerTags.map((t) => t.tag)).toEqual(["sks_miku"]);

    // 象限 1：absorb（含角色名、固有外貌、以及两条三角先验漏标！）
    expect(summary.quadrants.absorb.map((t) => [t.tag, t.absorbReason])).toEqual([
      ["aqua_hair", "character_prior_looks"],
      ["hatsune_miku", "character_name_tag"],
      ["hair_tubes", "triangulated_prior_miss"],
      ["mole_under_eye", "triangulated_prior_miss"],
    ]);
    const mole = summary.quadrants.absorb.find((t) => t.tag === "mole_under_eye");
    expect(mole?.triangulatedRecall).toMatchObject({ subThresholdCount: 6, combinedRatio: 0.6 });
    expect(mole?.autoChecked).toBe(false);

    // 象限 2：bias_guard（永远不自动勾选）
    expect(summary.quadrants.bias_guard.every((t) => !t.autoChecked && t.actionKind === "keep_and_balance")).toBe(true);
    expect(summary.quadrants.bias_guard.map((t) => [t.tag, t.guardReason, t.gapHint])).toEqual([
      ["1girl", "composition_bias", "composition_subject_count"],
      ["looking_at_viewer", "composition_bias", "composition_camera_angle"],
      ["smile", "pose_bias", "pose_expression_monotony"],
      ["upper_body", "composition_bias", "composition_framing"],
      ["white_background", "background_bias", "background_simple_leak"],
    ]);

    // 象限 3：variable_repair（包含 detached_sleeves 的簇内修复与 neck_ribbon 主写法）
    const sleeves = summary.quadrants.variable_repair.find((t) => t.tag === "detached_sleeves");
    expect(sleeves?.actionKind).toBe("repair_subthreshold");
    expect(sleeves?.repairs?.[0]?.missedAssetIds).toEqual(["img_3"]);
    expect(summary.quadrants.variable_repair.find((t) => t.tag === "neck_ribbon")?.actionKind).toBe("keep");

    // 象限 4：hygiene 严格区分图片级排除与标签级卫生
    expect(summary.imageExclusions.map((t) => [t.tag, t.actionKind])).toEqual([
      ["chibi", "exclude_images"],
      ["4koma", "exclude_images"],
      ["gender_swap", "exclude_images"],
    ]);
    expect(summary.imageExclusions.every((t) => !t.autoChecked)).toBe(true);

    expect(summary.tagHygiene.map((t) => [t.tag, t.actionKind, t.hygieneReason])).toEqual([
      ["highres", "remove_tag", "noisy_meta"],
      ["ribbon", "trim_implication", "redundant_implication"],
      ["watermark", "remove_tag", "watermark_credit"],
      ["old_ribbon_alias", "replace_alias", "deprecated_alias"],
      ["throat_ribbon", "merge_synonyms", "near_synonym_split"],
    ]);
    expect(summary.synonymGroups).toHaveLength(1);
    expect(summary.synonymGroups[0]?.canonical).toBe("neck_ribbon");
    expect(summary.implicationRedundancies[0]?.parentTag).toBe("ribbon");
  });

  it("Style 模式：吸收 artist 与稳定 style_medium（keep_medium 时保留介质），并对 >35% 角色特征触发内容纠缠防护", () => {
    const entries = [
      { tag: "ask_(askzy)", count: 15, category: "artist" as const },
      { tag: "painterly", count: 14, category: "general" as const },
      { tag: "thick_lineart", count: 10, category: "general" as const },
      { tag: "watercolor", count: 4, category: "general" as const },
      { tag: "hatsune_miku", count: 10, category: "character" as const },
      { tag: "blue_hair", count: 9, category: "general" as const },
      { tag: "sketch", count: 12, category: "general" as const },
      { tag: "monochrome", count: 14, category: "general" as const },
      { tag: "forest", count: 16, category: "general" as const },
      { tag: "depth_of_field", count: 16, category: "general" as const },
    ];

    const absorbMedium = distillSemanticTags({
      kind: "style",
      total: 20,
      entries,
      brief: createTrainingBrief({ styleMode: "absorb_medium" }),
    });

    expect(absorbMedium.quadrants.absorb.map((t) => [t.tag, t.absorbReason])).toEqual([
      ["ask_(askzy)", "style_artist_tag"],
      ["painterly", "style_medium_core"],
      ["thick_lineart", "style_medium_core"],
    ]);
    // sketch 和 monochrome 绝对不能进 absorb，只能进 imageExclusions
    expect(absorbMedium.imageExclusions.map((t) => t.tag)).toEqual(["monochrome", "sketch"]);
    // >35% 的角色名与固有发色进入 bias_guard
    expect(
      absorbMedium.quadrants.bias_guard
        .filter((t) => t.guardReason === "style_content_entanglement")
        .map((t) => t.tag),
    ).toEqual(["hatsune_miku", "blue_hair"]);
    expect(
      absorbMedium.quadrants.bias_guard.find((t) => t.tag === "forest")?.gapHint,
    ).toBe("background_environment_monotony");
    expect(
      absorbMedium.quadrants.bias_guard.find((t) => t.tag === "depth_of_field")?.gapHint,
    ).toBe("composition_general");

    const keepMedium = distillSemanticTags({
      kind: "style",
      total: 20,
      entries,
      brief: createTrainingBrief({ styleMode: "keep_medium" }),
    });
    expect(keepMedium.quadrants.absorb.map((t) => t.tag)).toEqual(["ask_(askzy)"]);
    expect(keepMedium.quadrants.variable_repair.map((t) => t.tag)).toContain("painterly");
    expect(keepMedium.quadrants.variable_repair.map((t) => t.tag)).toContain("thick_lineart");
  });

  it("Concept 模式与 lock_signature_outfit 模式覆盖剩余分支", () => {
    const lockedChar = distillSemanticTags({
      kind: "character",
      total: 10,
      brief: createTrainingBrief({ characterMode: "lock_signature_outfit" }),
      characterPrior: mikuPrior,
      entries: [
        { tag: "detached_sleeves", count: 7, category: "general" },
        { tag: "school_uniform", count: 8, category: "general" },
        { tag: "custom_emblem", count: 8, category: "general" },
      ],
    });
    expect(lockedChar.quadrants.absorb.map((t) => [t.tag, t.absorbReason])).toEqual([
      ["custom_emblem", "identity_permanent_core"],
      ["school_uniform", "locked_signature_outfit"],
      ["detached_sleeves", "locked_signature_outfit"],
    ]);

    const concept = distillSemanticTags({
      kind: "concept",
      total: 10,
      entries: [
        { tag: "glowing_runes", count: 9, category: "general" },
        { tag: "1girl", count: 9, category: "general" },
        { tag: "painterly", count: 9, category: "general" },
      ],
    });
    expect(concept.quadrants.absorb.map((t) => [t.tag, t.absorbReason])).toEqual([
      ["glowing_runes", "core_concept_trait"],
    ]);
    expect(concept.quadrants.bias_guard.map((t) => t.tag)).toEqual(["1girl"]);
  });

  it("Concept 模式一等公民支持：使用 conceptCoreTags 与 conceptMode 吸收核心动作/构图/服装，而不吸收角色发色", () => {
    const poseConcept = distillSemanticTags({
      kind: "concept",
      total: 10,
      brief: createTrainingBrief({
        conceptMode: "pose_action",
        conceptCoreTags: ["arms_up", "stretching"],
      }),
      entries: [
        { tag: "arms_up", count: 9, category: "general" },
        { tag: "stretching", count: 8, category: "general" },
        { tag: "blue_hair", count: 8, category: "general" },
        { tag: "1girl", count: 9, category: "general" },
        { tag: "school_uniform", count: 5, category: "general" },
      ],
    });
    // arms_up / stretching 虽属于 pose，但已被显式声明为 conceptCoreTags，因此直接吸收而非误报 bias_guard
    expect(poseConcept.quadrants.absorb.map((t) => [t.tag, t.absorbReason])).toEqual([
      ["arms_up", "core_concept_trait"],
      ["stretching", "core_concept_trait"],
    ]);
    // blue_hair 是角色固有外貌，concept 模式下绝不应被盲目吸收
    expect(poseConcept.quadrants.absorb.map((t) => t.tag)).not.toContain("blue_hair");
    expect(poseConcept.quadrants.bias_guard.map((t) => t.tag)).toEqual(["1girl"]);
  });

  it("创作者三分组投影 creatorGroups 正确拆分为 bindToTrigger / keepForPrompt（四桶）/ interference（antipattern + singleton_noise）", () => {
    const summary = distillSemanticTags({
      kind: "character",
      total: 10,
      triggerWord: "sks",
      entries: [
        { tag: "sks", count: 10, category: "character" },
        { tag: "blue_hair", count: 9, category: "general" },
        { tag: "school_uniform", count: 5, category: "general" },
        { tag: "smile", count: 8, category: "general" },
        { tag: "white_background", count: 8, category: "general" },
        { tag: "custom_prop", count: 4, category: "general" },
        { tag: "chibi", count: 2, category: "general" },
        { tag: "one_off_typo", count: 1, category: "general" },
      ],
    });

    expect(summary.captionStyle).toBe("booru_tags");
    expect(summary.naturalLanguageMode).toBe(false);
    expect(summary.creatorGroups.bindToTrigger.map((t) => t.tag)).toEqual(["blue_hair"]);
    expect(summary.creatorGroups.keepForPromptByBucket.outfit_accessory.map((t) => t.tag)).toEqual(["school_uniform"]);
    expect(summary.creatorGroups.keepForPromptByBucket.pose_expression.map((t) => t.tag)).toEqual(["smile"]);
    expect(summary.creatorGroups.keepForPromptByBucket.framing_bg.map((t) => t.tag)).toEqual(["white_background"]);
    expect(summary.creatorGroups.keepForPromptByBucket.other.map((t) => t.tag)).toEqual(["custom_prop"]);
    expect(summary.creatorGroups.interference.map((entry) => [entry.item.tag, entry.kind])).toEqual([
      ["chibi", "antipattern"],
      ["one_off_typo", "singleton_noise"],
    ]);
    expect(summary.creatorGroups.counts).toEqual({
      bindToTrigger: 1,
      keepForPrompt: 4,
      interference: 2,
      antipattern: 1,
      singletonNoise: 1,
    });
    expect(classifyKeepForPromptBucket({ slot: "identity_mutable" })).toBe("outfit_accessory");
    expect(classifyKeepForPromptBucket({ slot: "expression_pose" })).toBe("pose_expression");
    expect(classifyKeepForPromptBucket({ slot: "scene_composition" })).toBe("framing_bg");
    expect(classifyKeepForPromptBucket({ slot: null })).toBe("other");
  });

  it("detectCaptionStyle 区分 booru_tags / natural_language / mixed / empty，自然语言模式下抑制 Booru 词频误报", () => {
    expect(detectCaptionStyle([])).toBe("empty");
    expect(detectCaptionStyle(["", "   "])).toBe("empty");
    expect(
      detectCaptionStyle([
        "1girl, solo, blue_hair, looking_at_viewer, smile, white_background",
        "1girl, solo, blue hair, school uniform, outdoors",
      ]),
    ).toBe("booru_tags");
    expect(
      detectCaptionStyle([
        "A young anime girl with long blue hair stands in a sunlit classroom. She smiles warmly at the viewer.",
        "An illustration of a girl wearing a sailor uniform while walking down a quiet street at sunset.",
        "A portrait of a smiling character standing under blooming cherry blossom trees in spring.",
      ]),
    ).toBe("natural_language");
    expect(
      detectCaptionStyle([
        "1girl, solo, blue_hair, smile",
        "A young anime girl with long blue hair stands in a sunlit classroom and smiles warmly.",
      ]),
    ).toBe("mixed");

    const nlCaptions = [
      "A young anime girl with long blue hair stands in a sunlit classroom. She is smiling warmly at the viewer.",
      "A portrait of a character wearing a navy uniform near a bright window. Soft sunlight fills the room.",
      "An anime illustration of a girl walking outdoors along a tree-lined street during sunset.",
    ];

    const nlDistill = distillTags({
      kind: "character",
      total: 3,
      captions: nlCaptions,
      entries: [
        { tag: "1girl", count: 3, category: "general" },
        { tag: "blue_hair", count: 3, category: "general" },
      ],
    });
    expect(nlDistill.captionStyle).toBe("natural_language");
    expect(nlDistill.naturalLanguageMode).toBe(true);
    expect(nlDistill.recommended).toEqual([]);

    const nlSemantic = distillSemanticTags({
      kind: "character",
      total: 3,
      captions: nlCaptions,
      entries: [
        { tag: "1girl", count: 3, category: "general" },
        { tag: "blue_hair", count: 3, category: "general" },
        { tag: "white_background", count: 3, category: "general" },
      ],
    });
    expect(nlSemantic.captionStyle).toBe("natural_language");
    expect(nlSemantic.naturalLanguageMode).toBe(true);
    expect(nlSemantic.quadrants.absorb).toEqual([]);
    expect(nlSemantic.quadrants.bias_guard).toEqual([]);
    expect(nlSemantic.creatorGroups.bindToTrigger).toEqual([]);
    expect(nlSemantic.creatorGroups.keepForPrompt).toEqual([]);
  });
});

describe("taggerModelProfile", () => {
  it("已知模型返回创作者友好标题，未知模型优雅回退", () => {
    expect(taggerModelProfile("wd-vit-v3")).toEqual({
      key: "wd-vit-v3",
      title: "WD ViT v3",
      code: "wd_vit_v3",
    });
    expect(taggerModelProfile("pixai-tagger-v1")).toEqual({
      key: "pixai-tagger-v1",
      title: "PixAI Tagger v1.0",
      code: "pixai_v1",
    });
    expect(taggerModelProfile("custom-onnx")).toEqual({
      key: "custom-onnx",
      title: "custom-onnx",
      code: "custom",
    });
  });
});
