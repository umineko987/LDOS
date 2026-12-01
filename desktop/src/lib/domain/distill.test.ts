import { describe, expect, it } from "vitest";

import { frequencyTable } from "./captions.ts";
import {
  cooccurrenceBand,
  distillFromFrequencyTable,
  distillTags,
  isNoisyPlatformTag,
  isWatermarkOrCreditTag,
  taggerModelProfile,
} from "./distill.ts";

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

describe("distillTags", () => {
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

  it("character 类型：建议清理 >=75% 固有角色/通用特征和噪声元标签，保留 30%-75% 变化特征并保护触发词", () => {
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

  it("style 类型：建议清理 artist 标签与水印/元噪声，保留角色与通用主体标签", () => {
    const result = distillTags({
      kind: "style",
      total: 20,
      entries: sampleEntries,
      triggerWord: "sks_style",
    });

    expect(result.recommended.map((item) => item.tag)).toEqual(["highres", "ask_(askzy)", "watermark"]);
    expect(result.bands.core.find((item) => item.tag === "hatsune_miku")?.recommended).toBe(false);
    expect(result.bands.core.find((item) => item.tag === "blue_hair")?.recommended).toBe(false);
  });

  it("concept 类型：建议清理 >=75% 核心概念通用标签和元噪声，保留角色与上下文", () => {
    const result = distillTags({
      kind: "concept",
      total: 20,
      entries: sampleEntries,
      triggerWord: "my_concept",
    });

    expect(result.recommended.map((item) => item.tag)).toEqual(["highres", "blue_hair", "watermark"]);
    expect(result.bands.core.find((item) => item.tag === "hatsune_miku")?.recommended).toBe(false);
    expect(result.bands.variable.find((item) => item.tag === "smile")?.recommended).toBe(false);
  });

  it("支持从 FrequencyTable 和 categoryOf 推导类别，并安全跳过空标签", () => {
    const table = frequencyTable(
      [
        ["sks", "1girl", "twintails", "watermark"],
        ["sks", "1girl", "twintails"],
        ["sks", "1girl", "hat"],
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
    expect(result.recommended.map((item) => item.tag)).toEqual(["1girl", "watermark"]);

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
