import { describe, expect, it } from "vitest";

import { BLACKLIST_KEY } from "./studio.ts";
import {
  DEFAULT_TRAINING_BRIEF,
  TRAINING_BRIEF_KEY,
  bindEntityToTrainingBrief,
  createTrainingBrief,
  effectivePriorTier,
  parseTrainingBrief,
  primaryTargetEntity,
  readTrainingBrief,
  serializeTrainingBrief,
  storedTrainingBrief,
  withFormTrigger,
  withTrainingBrief,
  type TrainingBrief,
} from "./training-brief.ts";

describe("training-brief parse / serialize / config helpers", () => {
  it("空 config 或坏字段安全回退到默认 TrainingBrief，storedTrainingBrief 区分未存过", () => {
    expect(storedTrainingBrief(null)).toBeNull();
    expect(storedTrainingBrief(undefined)).toBeNull();
    expect(storedTrainingBrief({})).toBeNull();
    expect(storedTrainingBrief({ [TRAINING_BRIEF_KEY]: "invalid" })).toBeNull();
    expect(storedTrainingBrief({ [TRAINING_BRIEF_KEY]: [] })).toBeNull();

    expect(readTrainingBrief(null)).toEqual(DEFAULT_TRAINING_BRIEF);
    expect(readTrainingBrief({})).toEqual(DEFAULT_TRAINING_BRIEF);
    expect(parseTrainingBrief("not-an-object")).toEqual(DEFAULT_TRAINING_BRIEF);

    expect(
      parseTrainingBrief({
        basePrior: "unknown_model",
        characterMode: "weird",
        styleMode: "weird",
        conceptMode: "weird",
        conceptCoreTags: "not-array",
        unlistedOc: "yes",
        targetEntities: "not-array",
        // 旧 JSON 中的 eraWindow 静默忽略
        eraWindow: { fromYear: 2022, toYear: 2025 },
        formTriggers: { "  ": "a", valid: "   " },
      }),
    ).toEqual(DEFAULT_TRAINING_BRIEF);
    expect("eraWindow" in DEFAULT_TRAINING_BRIEF).toBe(false);
  });

  it("完整解析、规范化、去重并序列化所有字段（并静默丢弃旧 eraWindow）", () => {
    const raw = {
      basePrior: "sdxl_animagine",
      targetEntities: [
        {
          kind: "character",
          canonicalTag: "  hatsune_miku ",
          displayName: " 初音未来 ",
          baseCharacter: "hatsune_miku",
          priorTier: "strong",
          danbooruCount: 95000.4,
          soloCount: 60000,
          isBanned: false,
        },
        // 规范化重复项会被去重
        {
          kind: "character",
          canonicalTag: "hatsune miku",
          displayName: "Miku Duplicate",
        },
        // 缺少 displayName 时回退到 canonicalTag
        {
          kind: "artist",
          canonicalTag: "ask_(askzy)",
          danbooruCount: 400,
          isBanned: true,
        },
        {
          kind: "concept",
          canonicalTag: "dutch_angle",
          displayName: "Dutch Angle",
          priorTier: "moderate",
        },
        // 无效项被过滤
        null,
        { kind: "copyright", canonicalTag: "vocaloid" },
        { kind: "character", canonicalTag: "   " },
      ],
      unlistedOc: false,
      characterMode: "multi_form",
      styleMode: "era_scoped",
      conceptMode: "composition",
      conceptCoreTags: [" dutch_angle ", "dutch angle", "fisheye", "   ", 123],
      // 旧版 eraWindow 字段加载时静默忽略，不再输出
      eraWindow: { fromYear: 2025, toYear: 2022, fromTs: 1750000000, toTs: 1650000000 },
      formTriggers: {
        " school ": " sks_school ",
        emptyVal: "   ",
        "   ": "ignored",
      },
    };

    const parsed = parseTrainingBrief(raw);
    expect(parsed).toEqual({
      basePrior: "sdxl_animagine",
      targetEntities: [
        {
          kind: "character",
          canonicalTag: "hatsune_miku",
          displayName: "初音未来",
          baseCharacter: "hatsune_miku",
          priorTier: "strong",
          danbooruCount: 95000,
          soloCount: 60000,
          isBanned: false,
        },
        {
          kind: "artist",
          canonicalTag: "ask_(askzy)",
          displayName: "ask_(askzy)",
          danbooruCount: 400,
          isBanned: true,
        },
        {
          kind: "concept",
          canonicalTag: "dutch_angle",
          displayName: "Dutch Angle",
          priorTier: "moderate",
        },
      ],
      unlistedOc: false,
      characterMode: "multi_form",
      styleMode: "era_scoped",
      conceptMode: "composition",
      conceptCoreTags: ["dutch_angle", "fisheye"],
      formTriggers: { school: "sks_school" },
    });
    expect("eraWindow" in parsed).toBe(false);

    const serialized = serializeTrainingBrief(parsed);
    expect("eraWindow" in serialized).toBe(false);
    const roundTrip = parseTrainingBrief(serialized);
    expect(roundTrip).toEqual(parsed);
  });

  it("withTrainingBrief 写回 dataset.config.brief 时无损保留 tag_blacklist 等所有已有键", () => {
    const existingConfig = {
      [BLACKLIST_KEY]: ["watermark", "signature"],
      export: { layout: "kohya", repeats: 8 },
      customFlag: true,
    };
    const brief: TrainingBrief = createTrainingBrief({
      basePrior: "illustrious_noob",
      unlistedOc: true,
      characterMode: "lock_signature_outfit",
    });

    const nextConfig = withTrainingBrief(existingConfig, brief);
    expect(nextConfig[BLACKLIST_KEY]).toEqual(["watermark", "signature"]);
    expect(nextConfig.export).toEqual({ layout: "kohya", repeats: 8 });
    expect(nextConfig.customFlag).toBe(true);
    expect(storedTrainingBrief(nextConfig)).toEqual(brief);
    expect(readTrainingBrief(nextConfig)).toEqual(brief);

    // 原 config 对象未被就地修改
    expect(TRAINING_BRIEF_KEY in existingConfig).toBe(false);

    // null / undefined config 也能安全写入
    const fromNull = withTrainingBrief(null, brief);
    expect(readTrainingBrief(fromNull)).toEqual(brief);
  });

  it("bindEntityToTrainingBrief 与 withFormTrigger 支持角色/画师/概念绑定且不覆盖用户自定义字段", () => {
    const base = createTrainingBrief({
      basePrior: "sdxl_animagine",
      characterMode: "multi_form",
      conceptMode: "outfit_item",
      formTriggers: { "0": "sks_school" },
    });

    const boundChar = bindEntityToTrainingBrief(base, "character", {
      canonical_tag: "frieren",
      display_name: "芙莉莲",
      base_prior_tier: "strong",
    });
    expect(boundChar.basePrior).toBe("sdxl_animagine");
    expect(boundChar.characterMode).toBe("multi_form");
    expect(boundChar.formTriggers).toEqual({ "0": "sks_school" });
    expect(primaryTargetEntity(boundChar, "character")).toEqual({
      kind: "character",
      canonicalTag: "frieren",
      displayName: "芙莉莲",
      priorTier: "strong",
    });

    // Style 映射到 targetEntity.kind === "artist"
    const boundStyle = bindEntityToTrainingBrief(null, "style", {
      canonical_tag: "wlop",
      display_name: "WLOP",
      base_prior_tier: "strong",
    });
    expect(primaryTargetEntity(boundStyle, "artist")).toEqual({
      kind: "artist",
      canonicalTag: "wlop",
      displayName: "WLOP",
      priorTier: "strong",
    });

    // Concept 自动填充 conceptCoreTags（空时），已自定义时不覆盖
    const boundConcept = bindEntityToTrainingBrief(null, "concept", {
      canonical_tag: "holding_sword",
      display_name: "持剑",
      base_prior_tier: "moderate",
      core_tags: ["holding_sword", "sword"],
    });
    expect(primaryTargetEntity(boundConcept, "concept")?.canonicalTag).toBe("holding_sword");
    expect(boundConcept.conceptCoreTags).toEqual(["holding_sword", "sword"]);

    const customConcept = createTrainingBrief({
      conceptMode: "pose_action",
      conceptCoreTags: ["my_custom_pose"],
    });
    const rebound = bindEntityToTrainingBrief(customConcept, "concept", {
      canonical_tag: "arms_up",
      core_tags: ["arms_up", "stretching"],
    });
    expect(rebound.conceptCoreTags).toEqual(["my_custom_pose"]);

    // withFormTrigger 支持新增、更新与空白删除
    const withNew = withFormTrigger(base, " 1 ", " sks_swimsuit ");
    expect(withNew.formTriggers).toEqual({ "0": "sks_school", "1": "sks_swimsuit" });
    const removedOne = withFormTrigger(withNew, "0", "   ");
    expect(removedOne.formTriggers).toEqual({ "1": "sks_swimsuit" });
    const removedAll = withFormTrigger(removedOne, "1", "");
    expect(removedAll.formTriggers).toBeUndefined();
  });

  it("primaryTargetEntity 与 effectivePriorTier 正确处理 OC、显式档位与帖子数推断", () => {
    const ocBrief = createTrainingBrief({
      unlistedOc: true,
      targetEntities: [
        { kind: "character", canonicalTag: "my_oc", displayName: "My OC", danbooruCount: 9999 },
      ],
    });
    expect(effectivePriorTier(ocBrief)).toBe("unlisted");
    expect(primaryTargetEntity(ocBrief)?.canonicalTag).toBe("my_oc");
    expect(primaryTargetEntity(ocBrief, "artist")).toBeNull();

    const multiBrief = createTrainingBrief({
      targetEntities: [
        { kind: "character", canonicalTag: "sparse_char", displayName: "Sparse", danbooruCount: 15 },
        { kind: "character", canonicalTag: "popular_char", displayName: "Popular", danbooruCount: 1200 },
        { kind: "artist", canonicalTag: "mid_artist", displayName: "Mid", priorTier: "moderate" },
      ],
    });
    expect(effectivePriorTier(multiBrief, "character")).toBe("strong");
    expect(effectivePriorTier(multiBrief, "artist")).toBe("moderate");
    expect(effectivePriorTier(multiBrief)).toBe("strong");
    expect(primaryTargetEntity(multiBrief, "artist")?.canonicalTag).toBe("mid_artist");

    expect(effectivePriorTier(DEFAULT_TRAINING_BRIEF)).toBe("unlisted");
    expect(primaryTargetEntity(DEFAULT_TRAINING_BRIEF)).toBeNull();
  });
});
