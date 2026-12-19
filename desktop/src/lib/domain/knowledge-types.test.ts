import { describe, expect, it } from "vitest";

import {
  BASE_PRIOR_TIERS,
  BUILTIN_FALLBACK_LOOKUP,
  DANBOORU_CATEGORIES,
  LORA_SLOTS,
  builtinTagKnowledge,
  classifyTagSlot,
  createKnowledgeLookup,
  inferBasePriorTier,
  isBasePriorTier,
  isDanbooruCategory,
  isExcludeImageTag,
  isLoraSlot,
  resolveTagKnowledge,
  type ArtistPriorProfile,
  type CharacterPriorProfile,
  type TagKnowledge,
} from "./knowledge-types.ts";

describe("knowledge-types guards & base prior tier inference", () => {
  it("校验 8 个 LoRA 语义槽位、先验档位与 Danbooru 类别", () => {
    expect(LORA_SLOTS).toHaveLength(8);
    for (const slot of LORA_SLOTS) expect(isLoraSlot(slot)).toBe(true);
    expect(isLoraSlot("unknown_slot")).toBe(false);

    for (const tier of BASE_PRIOR_TIERS) expect(isBasePriorTier(tier)).toBe(true);
    expect(isBasePriorTier("mega")).toBe(false);

    for (const cat of DANBOORU_CATEGORIES) expect(isDanbooruCategory(cat)).toBe(true);
    expect(isDanbooruCategory("rating")).toBe(false);
  });

  it("matches character and artist post-count tiers in the pack compiler and API", () => {
    expect(inferBasePriorTier("character", 0, 999)).toBe("unlisted");
    expect(inferBasePriorTier("character", 49)).toBe("sparse");
    expect(inferBasePriorTier("character", 50)).toBe("moderate");
    expect(inferBasePriorTier("character", 499, 220)).toBe("moderate");
    expect(inferBasePriorTier("character", 500)).toBe("strong");
    expect(inferBasePriorTier("artist", 0, 39)).toBe("sparse");
    expect(inferBasePriorTier("artist", 30, 10)).toBe("moderate");
    expect(inferBasePriorTier("artist", 290, 9)).toBe("moderate");
    expect(inferBasePriorTier("artist", 290, 10)).toBe("strong");
    expect(inferBasePriorTier("artist", null, undefined)).toBe("unlisted");
    expect(inferBasePriorTier("artist", Number.NaN, -5)).toBe("unlisted");
  });
});

describe("built-in strong-Booru fallback classifier", () => {
  it("无离线知识包时准确识别核心构图/背景/姿态/画风/外貌/服装/配饰/噪声槽位", () => {
    expect(builtinTagKnowledge("1girl")?.loraSlot).toBe("scene_composition");
    expect(builtinTagKnowledge("1boy")?.loraSlot).toBe("scene_composition");
    expect(builtinTagKnowledge("solo")?.loraSlot).toBe("scene_composition");
    expect(builtinTagKnowledge("looking_at_viewer")?.loraSlot).toBe("scene_composition");
    expect(builtinTagKnowledge("looking at viewer")?.loraSlot).toBe("scene_composition");
    expect(builtinTagKnowledge("upper_body")?.loraSlot).toBe("scene_composition");
    expect(builtinTagKnowledge("full_body")?.loraSlot).toBe("scene_composition");

    expect(builtinTagKnowledge("simple_background")?.loraSlot).toBe("environment_lighting");
    expect(builtinTagKnowledge("white_background")?.loraSlot).toBe("environment_lighting");
    expect(builtinTagKnowledge("gray_background")?.aliasOf).toBe("grey_background");

    expect(builtinTagKnowledge("smile")?.loraSlot).toBe("expression_pose");
    expect(builtinTagKnowledge("standing")?.loraSlot).toBe("expression_pose");

    expect(builtinTagKnowledge("painterly")?.loraSlot).toBe("style_medium");
    expect(builtinTagKnowledge("flat_color")?.loraSlot).toBe("style_medium");
    expect(builtinTagKnowledge("thick_lineart")?.loraSlot).toBe("style_medium");

    expect(builtinTagKnowledge("blue_hair")?.loraSlot).toBe("identity_permanent");
    expect(builtinTagKnowledge("gray_hair")?.aliasOf).toBe("grey_hair");
    expect(builtinTagKnowledge("school_uniform")?.loraSlot).toBe("identity_mutable");
    expect(builtinTagKnowledge("glasses")?.loraSlot).toBe("ambiguous_accessory");
    expect(builtinTagKnowledge("watermark")?.loraSlot).toBe("quality_noise_meta");

    expect(builtinTagKnowledge("   ")).toBeUndefined();
    expect(builtinTagKnowledge("totally_custom_oc_crest")).toBeUndefined();
  });

  it("把反模式标签标记为 imageActionHint=exclude_image，不和常规渲染介质混淆", () => {
    for (const tag of ["chibi", "4koma", "comic", "sketch", "monochrome", "greyscale", "grayscale", "pixel_art", "unfinished", "gender_swap", "genderswap"]) {
      expect(isExcludeImageTag(tag)).toBe(true);
    }
    expect(isExcludeImageTag("painterly")).toBe(false);
    expect(isExcludeImageTag("1girl")).toBe(false);
    expect(BUILTIN_FALLBACK_LOOKUP.getTag("4koma")?.imageActionHint).toBe("exclude_image");
  });
});

describe("createKnowledgeLookup & classifyTagSlot", () => {
  const customTag: TagKnowledge = {
    canonicalTag: "star_hairpin",
    loraSlot: "identity_permanent",
    danbooruCategory: "general",
    otherNames: ["星星发卡"],
    implies: ["hairpin"],
    nearSynonyms: ["star_hair_ornament"],
  };
  const overrideTag: TagKnowledge = {
    canonicalTag: "glasses",
    loraSlot: "identity_permanent",
    danbooruCategory: "general",
    otherNames: ["眼镜"],
    implies: [],
    nearSynonyms: [],
  };
  const charProfile: CharacterPriorProfile = {
    canonicalTag: "hatsune_miku",
    baseCharacter: "hatsune_miku",
    looks: ["aqua_hair", "twintails", "aqua_eyes"],
    outfit: ["necktie", "detached_sleeves"],
    variants: ["snow_miku", "sakura_miku"],
    basePriorTier: "strong",
    danbooruCount: 95000,
    soloCount: 62000,
  };
  const artistProfile: ArtistPriorProfile = {
    canonicalTag: "ask_(askzy)",
    otherNames: ["ask"],
    danbooruCount: 420,
    basePriorTier: "moderate",
    isBanned: false,
  };

  it("外部知识库优先于内置回退表，同时支持覆盖个人槽位和关闭回退", () => {
    const lookup = createKnowledgeLookup({
      tags: [customTag, overrideTag, { ...customTag, canonicalTag: "   " }],
      characters: [charProfile, { ...charProfile, canonicalTag: "" }],
      artists: [artistProfile, { ...artistProfile, canonicalTag: " " }],
    });

    expect(lookup.getTag("star hairpin")?.loraSlot).toBe("identity_permanent");
    expect(lookup.getTag("glasses")?.loraSlot).toBe("identity_permanent");
    expect(lookup.getTag("1girl")?.loraSlot).toBe("scene_composition");
    expect(lookup.getTag("  ")).toBeUndefined();
    expect(lookup.getCharacter?.("hatsune miku")?.basePriorTier).toBe("strong");
    expect(lookup.getCharacter?.("")).toBeUndefined();
    expect(lookup.getArtist?.("ask \\(askzy\\)")?.danbooruCount).toBe(420);
    expect(lookup.getArtist?.("   ")).toBeUndefined();

    const strict = createKnowledgeLookup({ tags: [customTag], useFallback: false });
    expect(strict.getTag("star_hairpin")).toBeDefined();
    expect(strict.getTag("1girl")).toBeUndefined();
    // resolveTagKnowledge 依然兜底内置强 Booru 表
    expect(resolveTagKnowledge("1girl", strict)?.loraSlot).toBe("scene_composition");
  });

  it("未知标签按 category 安全退化，不对未知 general/copyright 臆断槽位", () => {
    const empty = createKnowledgeLookup();
    expect(classifyTagSlot("my_oc_name", "character", empty)).toBe("identity_permanent");
    expect(classifyTagSlot("my_private_artist", "artist", empty)).toBe("style_medium");
    expect(classifyTagSlot("my_custom_style", "style", empty)).toBe("style_medium");
    expect(classifyTagSlot("custom_meta_flag", "meta", empty)).toBe("quality_noise_meta");
    expect(classifyTagSlot("score_9_custom", "quality", empty)).toBe("quality_noise_meta");
    expect(classifyTagSlot("touhou_custom_series", "copyright", empty)).toBeNull();
    expect(classifyTagSlot("totally_unknown_prop", "general", empty)).toBeNull();
    expect(classifyTagSlot("totally_unknown_prop")).toBeNull();
  });
});
