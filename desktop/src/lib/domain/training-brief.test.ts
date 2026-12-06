import { describe, expect, it } from "vitest";

import { BLACKLIST_KEY } from "./studio.ts";
import {
  DEFAULT_TRAINING_BRIEF,
  TRAINING_BRIEF_KEY,
  createTrainingBrief,
  effectivePriorTier,
  parseTrainingBrief,
  primaryTargetEntity,
  readTrainingBrief,
  serializeTrainingBrief,
  storedTrainingBrief,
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
        unlistedOc: "yes",
        targetEntities: "not-array",
        eraWindow: { fromYear: -10, toYear: "bad" },
        formTriggers: { "  ": "a", valid: "   " },
      }),
    ).toEqual(DEFAULT_TRAINING_BRIEF);
  });

  it("完整解析、规范化、去重并序列化所有字段", () => {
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
        // 无效项被过滤
        null,
        { kind: "copyright", canonicalTag: "vocaloid" },
        { kind: "character", canonicalTag: "   " },
      ],
      unlistedOc: false,
      characterMode: "multi_form",
      styleMode: "era_scoped",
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
      ],
      unlistedOc: false,
      characterMode: "multi_form",
      styleMode: "era_scoped",
      // 倒置的起止年份/时间戳自动纠正顺序
      eraWindow: { fromYear: 2022, toYear: 2025, fromTs: 1650000000, toTs: 1750000000 },
      formTriggers: { school: "sks_school" },
    });

    const roundTrip = parseTrainingBrief(serializeTrainingBrief(parsed));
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
      eraWindow: null,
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
