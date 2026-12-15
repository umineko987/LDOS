// LoRA 领域知识本体类型与无包降级分类器（面向 NoobAI-XL / Illustrious-XL / Animagine-XL 强 Booru 生态）。
//
// 即使离线 Knowledge Pack 尚未安装，内置轻量级槽位表也能保护核心构图/背景/姿态标签不被误删，
// 并把 chibi / 4koma / comic / sketch / monochrome 等反模式标签识别为图片级排除动作而非删标签动作。

import { normalizeTag, type TagCategory } from "./captions.ts";

/** LoRA 语义解耦 8 槽位，与后端 knowledge.sqlite3 的 tags.lora_slot 严格对齐。 */
export const LORA_SLOTS = [
  "identity_permanent",
  "identity_mutable",
  "ambiguous_accessory",
  "scene_composition",
  "expression_pose",
  "environment_lighting",
  "style_medium",
  "quality_noise_meta",
] as const;

export type LoraSlot = (typeof LORA_SLOTS)[number];

/** 底模先验强度分级，与后端 characters / artists 表的 base_prior_tier 对齐。 */
export const BASE_PRIOR_TIERS = ["unlisted", "sparse", "moderate", "strong"] as const;
export type BasePriorTier = (typeof BASE_PRIOR_TIERS)[number];

/** Danbooru 原始标签大类。 */
export const DANBOORU_CATEGORIES = ["general", "artist", "copyright", "character", "meta"] as const;
export type DanbooruCategory = (typeof DANBOORU_CATEGORIES)[number];

/** 图片级动作提示：该标签代表画面形态污染，应排除整张图而不是只删标签。 */
export type ImageActionHint = "exclude_image";

export interface TagKnowledge {
  readonly canonicalTag: string;
  readonly loraSlot: LoraSlot;
  readonly danbooruCategory: DanbooruCategory;
  readonly otherNames: readonly string[];
  readonly aliasOf?: string;
  readonly implies: readonly string[];
  readonly nearSynonyms: readonly string[];
  readonly imageActionHint?: ImageActionHint;
  readonly deprecated?: boolean;
  readonly categoryL1?: string;
  readonly categoryL2?: string;
  readonly postCount?: number;
}

export interface CharacterPriorProfile {
  readonly canonicalTag: string;
  readonly displayName?: string;
  readonly baseCharacter?: string;
  readonly copyright?: string;
  readonly looks: readonly string[];
  readonly outfit: readonly string[];
  readonly coreTags?: readonly string[];
  readonly variants: readonly string[];
  readonly basePriorTier: BasePriorTier;
  readonly danbooruCount: number;
  readonly soloCount: number;
  readonly otherNames?: readonly string[];
  readonly pixivTags?: readonly string[];
  readonly wikiUrl?: string;
}

export interface ArtistPriorProfile {
  readonly canonicalTag: string;
  readonly displayName?: string;
  readonly otherNames: readonly string[];
  readonly danbooruCount: number;
  readonly e621Count?: number;
  readonly basePriorTier: BasePriorTier;
  readonly isBanned: boolean;
  readonly pixivTags?: readonly string[];
  readonly urls?: readonly string[];
  readonly wikiUrl?: string;
  readonly styleMediumTags?: readonly string[];
}

export interface KnowledgeLookup {
  readonly getTag: (tag: string) => TagKnowledge | undefined;
  readonly getCharacter?: (tag: string) => CharacterPriorProfile | undefined;
  readonly getArtist?: (tag: string) => ArtistPriorProfile | undefined;
}

const LORA_SLOT_SET: ReadonlySet<string> = new Set(LORA_SLOTS);
const BASE_PRIOR_TIER_SET: ReadonlySet<string> = new Set(BASE_PRIOR_TIERS);
const DANBOORU_CATEGORY_SET: ReadonlySet<string> = new Set(DANBOORU_CATEGORIES);

export function isLoraSlot(value: string): value is LoraSlot {
  return LORA_SLOT_SET.has(value);
}

export function isBasePriorTier(value: string): value is BasePriorTier {
  return BASE_PRIOR_TIER_SET.has(value);
}

export function isDanbooruCategory(value: string): value is DanbooruCategory {
  return DANBOORU_CATEGORY_SET.has(value);
}

/** 与知识包编译器和后端 ComputeBasePriorTier 使用相同的帖子数分档。 */
export function inferBasePriorTier(
  kind: "character" | "artist" | "concept",
  danbooruCount: number | null | undefined,
  e621Count?: number | null,
): BasePriorTier {
  const count = (n: number | null | undefined) => (typeof n === "number" && Number.isFinite(n) ? Math.max(0, n) : 0);
  const artist = kind === "artist";
  const posts = count(danbooruCount) + (artist ? count(e621Count) : 0);
  if (posts <= 0) return "unlisted";
  if (posts < (artist ? 40 : 50)) return "sparse";
  if (posts < (artist ? 300 : 500)) return "moderate";
  return "strong";
}

// ---- 内置轻量级槽位回退词典（离线知识包未安装时提供强 Booru 防呆保护） ----

interface BuiltinSpec {
  readonly slot: LoraSlot;
  readonly danbooruCategory?: DanbooruCategory;
  readonly imageActionHint?: ImageActionHint;
  readonly aliasOf?: string;
}

function buildBuiltinIndex(): ReadonlyMap<string, TagKnowledge> {
  const index = new Map<string, TagKnowledge>();

  const register = (tags: readonly string[], spec: BuiltinSpec) => {
    for (const raw of tags) {
      const canonicalTag = raw.trim();
      const key = normalizeTag(canonicalTag);
      if (!key || index.has(key)) continue;
      index.set(key, {
        canonicalTag,
        loraSlot: spec.slot,
        danbooruCategory: spec.danbooruCategory ?? (spec.slot === "quality_noise_meta" ? "meta" : "general"),
        otherNames: [],
        ...(spec.aliasOf ? { aliasOf: spec.aliasOf } : {}),
        implies: [],
        nearSynonyms: [],
        ...(spec.imageActionHint ? { imageActionHint: spec.imageActionHint } : {}),
      });
    }
  };

  // 1. 强反模式标签（必须归类为图片级排除，绝不可作为删标签建议）
  register(
    [
      "chibi",
      "super_deformed",
      "4koma",
      "3koma",
      "2koma",
      "comic",
      "silent_comic",
      "manga",
      "sketch",
      "rough_sketch",
      "unfinished",
      "wip",
      "work_in_progress",
      "oekaki",
      "monochrome",
      "greyscale",
      "pixel_art",
      "dot_art",
      "cosplay",
      "photo_(medium)",
    ],
    { slot: "style_medium", imageActionHint: "exclude_image" },
  );
  register(["grayscale"], {
    slot: "style_medium",
    imageActionHint: "exclude_image",
    aliasOf: "greyscale",
  });
  register(["gender_swap"], {
    slot: "identity_mutable",
    imageActionHint: "exclude_image",
  });
  register(["genderswap", "rule_63"], {
    slot: "identity_mutable",
    imageActionHint: "exclude_image",
    aliasOf: "gender_swap",
  });

  // 2. 构图/视角/景别/主体数（Bias Guard 核心保护区）
  register(
    [
      "1girl",
      "2girls",
      "3girls",
      "4girls",
      "5girls",
      "6+girls",
      "multiple_girls",
      "1boy",
      "2boys",
      "3boys",
      "4boys",
      "multiple_boys",
      "1other",
      "multiple_others",
      "solo",
      "solo_focus",
      "female_focus",
      "male_focus",
      "couple",
      "group",
      "crowd",
      "no_humans",
      "looking_at_viewer",
      "looking_away",
      "looking_back",
      "looking_to_the_side",
      "looking_up",
      "looking_down",
      "looking_at_another",
      "eye_contact",
      "portrait",
      "close-up",
      "face",
      "headshot",
      "upper_body",
      "cowboy_shot",
      "full_body",
      "lower_body",
      "wide_shot",
      "very_wide_shot",
      "establishing_shot",
      "feet_out_of_frame",
      "head_out_of_frame",
      "out_of_frame",
      "cropped_torso",
      "cropped_legs",
      "profile",
      "from_side",
      "from_behind",
      "from_above",
      "from_below",
      "dutch_angle",
      "straight-on",
      "pov",
      "first-person_view",
      "foreshortening",
      "perspective",
      "fisheye",
      "depth_of_field",
      "blurry",
      "blurry_background",
      "blurry_foreground",
      "bokeh",
      "vignetting",
      "chromatic_aberration",
      "motion_blur",
      "speed_lines",
      "border",
      "white_border",
      "black_border",
      "letterboxed",
      "split_screen",
      "multiple_views",
      "character_sheet",
      "reference_sheet",
      "turnaround",
    ],
    { slot: "scene_composition" },
  );

  // 3. 背景与光影环境（白底/简底泄露防护区）
  register(
    [
      "simple_background",
      "white_background",
      "transparent_background",
      "grey_background",
      "black_background",
      "blue_background",
      "pink_background",
      "yellow_background",
      "red_background",
      "green_background",
      "purple_background",
      "orange_background",
      "brown_background",
      "gradient_background",
      "solid_color_background",
      "colored_background",
      "two-tone_background",
      "abstract_background",
      "pattern_background",
      "striped_background",
      "polka_dot_background",
      "checkered_background",
      "detailed_background",
      "scenery",
      "landscape",
      "outdoors",
      "indoors",
      "sky",
      "blue_sky",
      "cloudy_sky",
      "clouds",
      "night",
      "night_sky",
      "starry_sky",
      "sunset",
      "sunrise",
      "twilight",
      "day",
      "city",
      "cityscape",
      "street",
      "building",
      "architecture",
      "forest",
      "trees",
      "nature",
      "grass",
      "flower_field",
      "water",
      "ocean",
      "sea",
      "beach",
      "river",
      "lake",
      "mountain",
      "snow",
      "rain",
      "bedroom",
      "classroom",
      "school",
      "library",
      "cafe",
      "kitchen",
      "living_room",
      "hallway",
      "window",
      "ruins",
      "castle",
      "shrine",
      "temple",
      "garden",
      "park",
      "bridge",
      "space",
      "underwater",
      "backlighting",
      "rim_lighting",
      "cinematic_lighting",
      "dramatic_lighting",
      "volumetric_lighting",
      "sunlight",
      "moonlight",
      "sunbeam",
      "dappled_sunlight",
      "lens_flare",
      "glowing",
      "neon_lights",
      "shadow",
      "shadows",
      "dark",
      "bloom",
      "sparkles",
      "light_particles",
      "light_rays",
      "petals",
      "cherry_blossoms",
      "falling_petals",
      "fire",
      "smoke",
      "fog",
    ],
    { slot: "environment_lighting" },
  );
  register(["gray_background"], {
    slot: "environment_lighting",
    aliasOf: "grey_background",
  });

  // 4. 表情与姿势
  register(
    [
      "smile",
      "light_smile",
      "gentle_smile",
      "evil_smile",
      "seductive_smile",
      "open_mouth",
      "closed_mouth",
      "parted_lips",
      "grin",
      "smirk",
      "blush",
      "light_blush",
      "full-face_blush",
      "closed_eyes",
      "one_eye_closed",
      "wink",
      "half-closed_eyes",
      "wide-eyed",
      "frown",
      "angry",
      "sad",
      "crying",
      "tears",
      "happy",
      "surprised",
      "embarrassed",
      "shy",
      "serious",
      "expressionless",
      "smug",
      "pout",
      "tongue",
      "tongue_out",
      "sweatdrop",
      "sweat",
      "laughing",
      "standing",
      "sitting",
      "lying",
      "on_back",
      "on_side",
      "on_stomach",
      "kneeling",
      "crouching",
      "squatting",
      "walking",
      "running",
      "jumping",
      "floating",
      "flying",
      "leaning_forward",
      "leaning_back",
      "arms_up",
      "arms_behind_back",
      "arms_crossed",
      "hand_on_hip",
      "hands_on_hips",
      "hand_up",
      "hands_up",
      "reaching",
      "pointing",
      "waving",
      "peace_sign",
      "v",
      "double_v",
      "crossed_legs",
      "spread_legs",
      "wariza",
      "seiza",
      "head_tilt",
      "facing_viewer",
      "facing_away",
      "facing_side",
      "hugging",
      "holding",
      "holding_weapon",
      "holding_sword",
      "holding_cup",
      "holding_book",
      "holding_flower",
      "stretching",
      "dancing",
      "fighting_stance",
      "dynamic_pose",
    ],
    { slot: "expression_pose" },
  );

  // 5. 画风与渲染介质（非反模式，Style LoRA 可按 styleMode 决定吸收或保留）
  register(
    [
      "painterly",
      "flat_color",
      "thick_lineart",
      "thin_lineart",
      "no_lineart",
      "lineless",
      "lineart",
      "colored_lineart",
      "cel_shading",
      "soft_shading",
      "heavy_shading",
      "watercolor_(medium)",
      "watercolor",
      "oil_painting_(medium)",
      "oil_painting",
      "acrylic_paint_(medium)",
      "ink_(medium)",
      "colored_pencil_(medium)",
      "marker_(medium)",
      "pastel_(medium)",
      "gouache_(medium)",
      "impasto",
      "brushstrokes",
      "anime_coloring",
      "anime_style",
      "retro_artstyle",
      "1990s_(style)",
      "1980s_(style)",
      "2000s_(style)",
      "traditional_media",
      "faux_traditional_media",
      "airbrush",
      "hatching_(texture)",
      "crosshatching",
      "screentone",
      "halftone",
      "paper_texture",
      "canvas_texture",
      "high_contrast",
      "muted_color",
      "pastel_colors",
      "vibrant_colors",
      "sepia",
      "limited_palette",
      "official_style",
      "official_art",
      "game_cg",
      "key_visual",
    ],
    { slot: "style_medium" },
  );

  // 6. 角色固有外貌（Identity Permanent）
  register(
    [
      "blonde_hair",
      "black_hair",
      "brown_hair",
      "blue_hair",
      "light_blue_hair",
      "dark_blue_hair",
      "aqua_hair",
      "red_hair",
      "pink_hair",
      "white_hair",
      "silver_hair",
      "grey_hair",
      "green_hair",
      "light_green_hair",
      "dark_green_hair",
      "purple_hair",
      "light_purple_hair",
      "orange_hair",
      "multicolored_hair",
      "two-tone_hair",
      "gradient_hair",
      "streaked_hair",
      "blue_eyes",
      "red_eyes",
      "green_eyes",
      "brown_eyes",
      "yellow_eyes",
      "amber_eyes",
      "orange_eyes",
      "purple_eyes",
      "pink_eyes",
      "black_eyes",
      "grey_eyes",
      "white_eyes",
      "aqua_eyes",
      "heterochromia",
      "slit_pupils",
      "symbol-shaped_pupils",
      "ringed_eyes",
      "glowing_eyes",
      "tareme",
      "tsurime",
      "long_hair",
      "short_hair",
      "medium_hair",
      "very_long_hair",
      "absurdly_long_hair",
      "twintails",
      "low_twintails",
      "ponytail",
      "high_ponytail",
      "side_ponytail",
      "braid",
      "twin_braids",
      "single_braid",
      "bob_cut",
      "hime_cut",
      "ahoge",
      "bangs",
      "blunt_bangs",
      "swept_bangs",
      "parted_bangs",
      "hair_between_eyes",
      "sidelocks",
      "hair_over_one_eye",
      "wavy_hair",
      "curly_hair",
      "straight_hair",
      "messy_hair",
      "spiky_hair",
      "drill_hair",
      "hair_bun",
      "double_bun",
      "pointy_ears",
      "long_pointy_ears",
      "animal_ears",
      "cat_ears",
      "fox_ears",
      "dog_ears",
      "wolf_ears",
      "rabbit_ears",
      "horse_ears",
      "tail",
      "cat_tail",
      "fox_tail",
      "demon_tail",
      "dragon_tail",
      "horns",
      "demon_horns",
      "dragon_horns",
      "wings",
      "angel_wings",
      "demon_wings",
      "halo",
      "fang",
      "fangs",
      "mole",
      "mole_under_eye",
      "mole_under_mouth",
      "freckles",
      "scar",
      "dark_skin",
      "dark-skinned_female",
      "tan",
      "pale_skin",
      "colored_skin",
      "small_breasts",
      "medium_breasts",
      "large_breasts",
      "huge_breasts",
      "flat_chest",
      "sharp_teeth",
    ],
    { slot: "identity_permanent" },
  );
  register(["gray_hair"], { slot: "identity_permanent", aliasOf: "grey_hair" });
  register(["gray_eyes"], { slot: "identity_permanent", aliasOf: "grey_eyes" });

  // 7. 角色可变服装与道具（Identity Mutable）
  register(
    [
      "dress",
      "white_dress",
      "black_dress",
      "red_dress",
      "blue_dress",
      "sundress",
      "wedding_dress",
      "china_dress",
      "maid",
      "maid_headdress",
      "maid_apron",
      "school_uniform",
      "serafuku",
      "sailor_collar",
      "blazer",
      "uniform",
      "military_uniform",
      "swimsuit",
      "bikini",
      "one-piece_swimsuit",
      "school_swimsuit",
      "kimono",
      "yukata",
      "hanfu",
      "hoodie",
      "jacket",
      "coat",
      "trench_coat",
      "cape",
      "cloak",
      "sweater",
      "cardigan",
      "vest",
      "shirt",
      "white_shirt",
      "collared_shirt",
      "t-shirt",
      "blouse",
      "crop_top",
      "tank_top",
      "camisole",
      "skirt",
      "pleated_skirt",
      "miniskirt",
      "long_skirt",
      "plaid_skirt",
      "pants",
      "jeans",
      "shorts",
      "denim_shorts",
      "leggings",
      "thighhighs",
      "black_thighhighs",
      "white_thighhighs",
      "pantyhose",
      "black_pantyhose",
      "kneehighs",
      "socks",
      "stockings",
      "boots",
      "shoes",
      "loafers",
      "sneakers",
      "high_heels",
      "sandals",
      "barefoot",
      "gloves",
      "fingerless_gloves",
      "black_gloves",
      "white_gloves",
      "armor",
      "bodysuit",
      "plugsuit",
      "leotard",
      "apron",
      "pajamas",
      "lingerie",
      "necktie",
      "bowtie",
      "ribbon",
      "neck_ribbon",
      "scarf",
      "choker",
      "belt",
      "sash",
      "corset",
      "frills",
      "lace",
      "sleeveless",
      "long_sleeves",
      "short_sleeves",
      "puffy_sleeves",
      "wide_sleeves",
      "detached_sleeves",
      "off_shoulder",
      "bare_shoulders",
      "midriff",
      "cleavage",
      "zettai_ryouiki",
      "hat",
      "beret",
      "witch_hat",
      "straw_hat",
      "cap",
      "baseball_cap",
      "beanie",
      "hood",
      "hood_up",
      "helmet",
      "crown",
      "tiara",
      "mask",
      "umbrella",
      "bag",
      "backpack",
      "sword",
      "katana",
      "gun",
      "staff",
      "book",
      "smartphone",
      "microphone",
      "guitar",
      "headphones",
    ],
    { slot: "identity_mutable" },
  );

  // 8. 歧义配饰（视角色设计而定，既可能是标志性特征也可能是可变配饰）
  register(
    [
      "glasses",
      "round_eyewear",
      "semi-rimless_eyewear",
      "under-rim_eyewear",
      "sunglasses",
      "goggles",
      "eyepatch",
      "monocle",
      "hair_ornament",
      "hair_ribbon",
      "hairpin",
      "hairclip",
      "hairband",
      "headband",
      "hair_flower",
      "hair_bow",
      "hair_bobbles",
      "hair_tubes",
      "scrunchie",
      "earrings",
      "piercing",
      "necklace",
      "pendant",
      "bracelet",
      "watch",
      "ring",
      "collar",
      "bell",
      "neck_bell",
      "headset",
      "visor",
      "bandaid",
      "bandage",
      "bandages",
      "blindfold",
    ],
    { slot: "ambiguous_accessory" },
  );

  // 9. 质量/元信息/平台噪声
  register(
    [
      "highres",
      "absurdres",
      "incredibly_absurdres",
      "lowres",
      "masterpiece",
      "best_quality",
      "high_quality",
      "normal_quality",
      "low_quality",
      "worst_quality",
      "bad_anatomy",
      "bad_hands",
      "jpeg_artifacts",
      "scan",
      "watermark",
      "signature",
      "dated",
      "artist_name",
      "sample_watermark",
      "copyright_notice",
      "patreon_username",
      "twitter_username",
      "weibo_username",
      "instagram_username",
      "fanbox_username",
      "facebook_username",
      "web_address",
      "pixiv_id",
      "username",
      "twitter_logo",
      "patreon_logo",
      "english_text",
      "japanese_text",
      "chinese_text",
      "korean_text",
      "commentary",
      "commentary_request",
      "translation_request",
      "translated",
      "check_translation",
      "source_request",
      "artist_request",
      "character_request",
      "tagme",
      "bad_id",
      "bad_pixiv_id",
      "bad_twitter_id",
      "md5_mismatch",
      "text_focus",
      "paid_reward_available",
      "third-party_edit",
      "commission",
      "variant_set",
      "ai-generated",
      "ai-assisted",
      "censored",
      "mosaic_censoring",
      "bar_censor",
    ],
    { slot: "quality_noise_meta", danbooruCategory: "meta" },
  );

  return index;
}

const BUILTIN_TAG_INDEX: ReadonlyMap<string, TagKnowledge> = buildBuiltinIndex();

/** 查询内置强 Booru 轻量槽位表（支持下划线/空格/大小写规范化）。 */
export function builtinTagKnowledge(tag: string): TagKnowledge | undefined {
  const key = normalizeTag(tag);
  return key ? BUILTIN_TAG_INDEX.get(key) : undefined;
}

/** 仅使用内置强 Booru 词典的回退 KnowledgeLookup。 */
export const BUILTIN_FALLBACK_LOOKUP: KnowledgeLookup = {
  getTag: builtinTagKnowledge,
};

export interface KnowledgeIndexData {
  readonly tags?: readonly TagKnowledge[];
  readonly characters?: readonly CharacterPriorProfile[];
  readonly artists?: readonly ArtistPriorProfile[];
  /** 是否在外部知识表未命中时自动回退到内置强 Booru 词典（默认 true）。 */
  readonly useFallback?: boolean;
}

/**
 * 将后端返回的标签知识/实体画像构建为纯内存 O(1) 查表；
 * 默认叠加内置回退表，保证未命中或未安装知识包时依然具备基础语义保护。
 */
export function createKnowledgeLookup(data: KnowledgeIndexData = {}): KnowledgeLookup {
  const useFallback = data.useFallback ?? true;
  const tagMap = new Map<string, TagKnowledge>();
  const charMap = new Map<string, CharacterPriorProfile>();
  const artistMap = new Map<string, ArtistPriorProfile>();

  for (const item of data.tags ?? []) {
    const key = normalizeTag(item.canonicalTag);
    if (key) tagMap.set(key, item);
  }
  for (const character of data.characters ?? []) {
    const key = normalizeTag(character.canonicalTag);
    if (key) charMap.set(key, character);
  }
  for (const artist of data.artists ?? []) {
    const key = normalizeTag(artist.canonicalTag);
    if (key) artistMap.set(key, artist);
  }

  return {
    getTag(tag: string): TagKnowledge | undefined {
      const key = normalizeTag(tag);
      if (!key) return undefined;
      return tagMap.get(key) ?? (useFallback ? BUILTIN_TAG_INDEX.get(key) : undefined);
    },
    getCharacter(tag: string): CharacterPriorProfile | undefined {
      const key = normalizeTag(tag);
      return key ? charMap.get(key) : undefined;
    },
    getArtist(tag: string): ArtistPriorProfile | undefined {
      const key = normalizeTag(tag);
      return key ? artistMap.get(key) : undefined;
    },
  };
}

/** 优先查外部知识库，未命中再查内置回退词典。 */
export function resolveTagKnowledge(
  tag: string,
  lookup?: KnowledgeLookup | null,
): TagKnowledge | undefined {
  return lookup?.getTag(tag) ?? builtinTagKnowledge(tag);
}

/**
 * 推导标签所属的 LoRA 语义槽位：
 * 1. 优先用知识库或内置词典；
 * 2. 退化到 Danbooru/Tagger 类别（character → identity_permanent, artist/style → style_medium, meta/quality → quality_noise_meta）；
 * 3. 未知通用/作品标签返回 null，不做臆断。
 */
export function classifyTagSlot(
  tag: string,
  category?: TagCategory,
  lookup?: KnowledgeLookup | null,
): LoraSlot | null {
  const known = resolveTagKnowledge(tag, lookup);
  if (known) return known.loraSlot;
  switch (category) {
    case "character":
      return "identity_permanent";
    case "artist":
    case "style":
      return "style_medium";
    case "meta":
    case "quality":
      return "quality_noise_meta";
    default:
      return null;
  }
}

/** 判断标签是否属于需要整图排除的反模式标签（chibi / 4koma / comic / sketch / monochrome 等）。 */
export function isExcludeImageTag(tag: string, lookup?: KnowledgeLookup | null): boolean {
  return resolveTagKnowledge(tag, lookup)?.imageActionHint === "exclude_image";
}
