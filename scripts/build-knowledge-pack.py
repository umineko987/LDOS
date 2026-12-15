#!/usr/bin/env python3
"""Compile LDOS's offline read-only SQLite + FTS5 Domain Knowledge Pack.

Supports three compilation modes:
  - --seed-minimal: deterministic curated baseline pack (~350+ essential real
    Danbooru tags across all 8 LoRA slots, aliases, implications, near-synonyms,
    sample characters/variants, and sample artists) for offline/dev/CI use.
  - --source-dir <dir>: compiles local upstream CSV/JSON datasets from
    StoryAura/Danbooru-Dataset-csv, Laxhar/noob-wiki, deepghs/site_tags, and
    Danbooru tag_aliases / tag_implications exports.
  - --fetch-hf: downloads upstream CSV/JSON datasets from HuggingFace
    (respecting HF_ENDPOINT, HTTP(S)_PROXY, and HF_TOKEN without logging
    secrets) into --cache-dir and compiles them.

Build a static release with a unique version, for example
    python3 scripts/build-knowledge-pack.py --source-dir sources --pack-version 2026.12.15 --manifest --output release/knowledge.sqlite3
Publish knowledge.sqlite3.gz first and manifest.json last on the LDOS GitHub
release tagged knowledge. The default URL in the manifest is relative to it.
Use --pack-url for a versioned asset elsewhere. Set LDOS_KNOWLEDGE_PACK_MANIFEST_URL
on clients to test an alternate static host. LDOS_KNOWLEDGE_PACK_URL pins the
artifact directly and takes priority over manifest checks.
"""

from __future__ import annotations

import argparse
import csv
import gzip
import hashlib
import json
import os
import re
import secrets
import sqlite3
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request
from contextlib import contextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterable

SCHEMA_VERSION = 1

LORA_SLOTS: tuple[str, ...] = (
    "identity_permanent",
    "identity_mutable",
    "ambiguous_accessory",
    "scene_composition",
    "expression_pose",
    "environment_lighting",
    "style_medium",
    "quality_noise_meta",
)
LORA_SLOT_SET = frozenset(LORA_SLOTS)

DANBOORU_CATEGORIES: dict[str, str] = {
    "0": "general",
    "general": "general",
    "1": "artist",
    "artist": "artist",
    "3": "copyright",
    "copyright": "copyright",
    "series": "copyright",
    "4": "character",
    "character": "character",
    "5": "meta",
    "meta": "meta",
}

EXCLUDE_IMAGE_TAGS: frozenset[str] = frozenset(
    {
        "chibi",
        "super_deformed",
        "4koma",
        "2koma",
        "3koma",
        "5koma",
        "6koma",
        "comic",
        "silent_comic",
        "manga",
        "sketch",
        "rough_sketch",
        "doodle",
        "oekaki",
        "lineart_only",
        "monochrome",
        "greyscale",
        "grayscale",
        "pixel_art",
        "dot_art",
        "unfinished",
        "wip",
        "gender_swap",
        "genderswap",
        "rule_63",
        "character_sheet",
        "reference_sheet",
        "model_sheet",
        "expression_sheet",
        "turnaround",
        "multiple_views",
        "cosplay",
        "photo_(medium)",
        "real_life",
        "silhouette",
        "fake_screenshot",
        "twitter_screenshot",
        "meme",
        "parody_meme",
        "chart",
        "infographic",
    }
)

# High-precision tag -> lora_slot overrides that always win over coarse L1/L2
# heuristics so critical strong-Booru bias/composition/anti-pattern tags never
# land in the wrong slot.
CRITICAL_SLOT_OVERRIDES: dict[str, str] = {
    # scene_composition
    "1girl": "scene_composition",
    "2girls": "scene_composition",
    "3girls": "scene_composition",
    "multiple_girls": "scene_composition",
    "1boy": "scene_composition",
    "2boys": "scene_composition",
    "multiple_boys": "scene_composition",
    "1other": "scene_composition",
    "solo": "scene_composition",
    "solo_focus": "scene_composition",
    "couple": "scene_composition",
    "group": "scene_composition",
    "no_humans": "scene_composition",
    "scenery": "scene_composition",
    "looking_at_viewer": "scene_composition",
    "looking_away": "scene_composition",
    "looking_back": "scene_composition",
    "looking_up": "scene_composition",
    "looking_down": "scene_composition",
    "looking_to_the_side": "scene_composition",
    "eye_contact": "scene_composition",
    "portrait": "scene_composition",
    "close-up": "scene_composition",
    "upper_body": "scene_composition",
    "cowboy_shot": "scene_composition",
    "full_body": "scene_composition",
    "wide_shot": "scene_composition",
    "from_above": "scene_composition",
    "from_below": "scene_composition",
    "from_behind": "scene_composition",
    "from_side": "scene_composition",
    "profile": "scene_composition",
    "dutch_angle": "scene_composition",
    "pov": "scene_composition",
    "fisheye": "scene_composition",
    "foreshortening": "scene_composition",
    "depth_of_field": "scene_composition",
    "blurry_background": "scene_composition",
    "blurry_foreground": "scene_composition",
    "out_of_frame": "scene_composition",
    "cropped": "scene_composition",
    "vignette": "scene_composition",
    "border": "scene_composition",
    "white_border": "scene_composition",
    "letterboxed": "scene_composition",
    "split_screen": "scene_composition",
    "multiple_views": "scene_composition",
    "character_sheet": "scene_composition",
    "reference_sheet": "scene_composition",
    "model_sheet": "scene_composition",
    "expression_sheet": "scene_composition",
    "turnaround": "scene_composition",
    "4koma": "scene_composition",
    "comic": "scene_composition",
    "manga": "scene_composition",
    # environment_lighting
    "simple_background": "environment_lighting",
    "white_background": "environment_lighting",
    "black_background": "environment_lighting",
    "grey_background": "environment_lighting",
    "gradient_background": "environment_lighting",
    "transparent_background": "environment_lighting",
    "colored_background": "environment_lighting",
    "blue_background": "environment_lighting",
    "pink_background": "environment_lighting",
    "pattern_background": "environment_lighting",
    "outdoors": "environment_lighting",
    "indoors": "environment_lighting",
    "sky": "environment_lighting",
    "blue_sky": "environment_lighting",
    "cloud": "environment_lighting",
    "night": "environment_lighting",
    "night_sky": "environment_lighting",
    "starry_sky": "environment_lighting",
    "sunset": "environment_lighting",
    "sunlight": "environment_lighting",
    "backlighting": "environment_lighting",
    "rim_lighting": "environment_lighting",
    "dramatic_lighting": "environment_lighting",
    "soft_lighting": "environment_lighting",
    "lens_flare": "environment_lighting",
    "light_rays": "environment_lighting",
    "bokeh": "environment_lighting",
    # style_medium
    "painterly": "style_medium",
    "flat_color": "style_medium",
    "cel_shading": "style_medium",
    "thick_lineart": "style_medium",
    "thin_lineart": "style_medium",
    "no_lineart": "style_medium",
    "colored_lineart": "style_medium",
    "lineart": "style_medium",
    "sketch": "style_medium",
    "rough_sketch": "style_medium",
    "monochrome": "style_medium",
    "greyscale": "style_medium",
    "chibi": "style_medium",
    "pixel_art": "style_medium",
    "watercolor_(medium)": "style_medium",
    "oil_painting_(medium)": "style_medium",
    "colored_pencil_(medium)": "style_medium",
    "traditional_media": "style_medium",
    "anime_coloring": "style_medium",
    "retro_artstyle": "style_medium",
    "impasto": "style_medium",
    "screentone": "style_medium",
    "hatching": "style_medium",
    "realistic": "style_medium",
    "photorealistic": "style_medium",
    "3d": "style_medium",
    "photo_(medium)": "style_medium",
    "cosplay": "style_medium",
    # ambiguous_accessory
    "glasses": "ambiguous_accessory",
    "bespectacled": "ambiguous_accessory",
    "eyepatch": "ambiguous_accessory",
    "hair_ribbon": "ambiguous_accessory",
    "hair_ornament": "ambiguous_accessory",
    "hairclip": "ambiguous_accessory",
    "hairpin": "ambiguous_accessory",
    "headband": "ambiguous_accessory",
    "choker": "ambiguous_accessory",
    "necklace": "ambiguous_accessory",
    "earrings": "ambiguous_accessory",
    "bracelet": "ambiguous_accessory",
    "collar": "ambiguous_accessory",
    "mask": "ambiguous_accessory",
    "blindfold": "ambiguous_accessory",
    "goggles": "ambiguous_accessory",
    "headphones": "ambiguous_accessory",
    "bowtie": "ambiguous_accessory",
    "necktie": "ambiguous_accessory",
    "ribbon": "ambiguous_accessory",
    # quality_noise_meta
    "masterpiece": "quality_noise_meta",
    "best_quality": "quality_noise_meta",
    "high_quality": "quality_noise_meta",
    "low_quality": "quality_noise_meta",
    "worst_quality": "quality_noise_meta",
    "absurdres": "quality_noise_meta",
    "highres": "quality_noise_meta",
    "lowres": "quality_noise_meta",
    "watermark": "quality_noise_meta",
    "signature": "quality_noise_meta",
    "artist_name": "quality_noise_meta",
    "web_address": "quality_noise_meta",
    "twitter_username": "quality_noise_meta",
    "dated": "quality_noise_meta",
    "text": "quality_noise_meta",
    "english_text": "quality_noise_meta",
    "japanese_text": "quality_noise_meta",
    "chinese_text": "quality_noise_meta",
    "speech_bubble": "quality_noise_meta",
    "sound_effects": "quality_noise_meta",
    "commentary": "quality_noise_meta",
    "translated": "quality_noise_meta",
    "unfinished": "quality_noise_meta",
    "wip": "quality_noise_meta",
    "jpeg_artifacts": "quality_noise_meta",
    "censored": "quality_noise_meta",
    "mosaic_censoring": "quality_noise_meta",
    "bar_censor": "quality_noise_meta",
    "gender_swap": "quality_noise_meta",
    "genderswap": "quality_noise_meta",
}

SCHEMA_SQL = """
CREATE TABLE pack_meta (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    schema_version INTEGER NOT NULL,
    pack_version TEXT NOT NULL,
    built_at TEXT NOT NULL,
    sources_json TEXT NOT NULL,
    sha256_manifest TEXT NOT NULL
);

CREATE TABLE tags (
    canonical_tag TEXT PRIMARY KEY,
    danbooru_category TEXT NOT NULL,
    lora_slot TEXT NOT NULL,
    category_l1 TEXT NOT NULL DEFAULT '',
    category_l2 TEXT NOT NULL DEFAULT '',
    parent_tag TEXT NOT NULL DEFAULT '',
    post_count INTEGER NOT NULL DEFAULT 0,
    other_names_json TEXT NOT NULL DEFAULT '[]',
    image_action_hint TEXT NOT NULL DEFAULT '',
    deprecated INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE tag_aliases (
    alias TEXT PRIMARY KEY,
    canonical_tag TEXT NOT NULL
);

CREATE TABLE tag_implications (
    antecedent TEXT NOT NULL,
    consequent TEXT NOT NULL,
    PRIMARY KEY (antecedent, consequent)
);

CREATE TABLE tag_near_synonyms (
    tag_a TEXT NOT NULL,
    tag_b TEXT NOT NULL,
    relation_group TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (tag_a, tag_b)
);

CREATE TABLE characters (
    canonical_tag TEXT PRIMARY KEY,
    base_character TEXT NOT NULL DEFAULT '',
    copyright TEXT NOT NULL DEFAULT '',
    looks_json TEXT NOT NULL DEFAULT '[]',
    outfit_json TEXT NOT NULL DEFAULT '[]',
    core_tags_json TEXT NOT NULL DEFAULT '[]',
    other_names_json TEXT NOT NULL DEFAULT '[]',
    danbooru_count INTEGER NOT NULL DEFAULT 0,
    solo_count INTEGER NOT NULL DEFAULT 0,
    base_prior_tier TEXT NOT NULL DEFAULT 'unlisted',
    pixiv_tags_json TEXT NOT NULL DEFAULT '[]',
    wiki_url TEXT NOT NULL DEFAULT ''
);

CREATE TABLE artists (
    canonical_tag TEXT PRIMARY KEY,
    other_names_json TEXT NOT NULL DEFAULT '[]',
    danbooru_count INTEGER NOT NULL DEFAULT 0,
    e621_count INTEGER NOT NULL DEFAULT 0,
    base_prior_tier TEXT NOT NULL DEFAULT 'unlisted',
    is_banned INTEGER NOT NULL DEFAULT 0,
    pixiv_tags_json TEXT NOT NULL DEFAULT '[]',
    urls_json TEXT NOT NULL DEFAULT '[]',
    wiki_url TEXT NOT NULL DEFAULT ''
);

CREATE VIRTUAL TABLE entity_fts USING fts5(
    entity_kind UNINDEXED,
    canonical_tag,
    base_character,
    copyright,
    other_names,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE INDEX idx_tags_lora_slot ON tags(lora_slot);
CREATE INDEX idx_tags_category ON tags(danbooru_category);
CREATE INDEX idx_tags_post_count ON tags(post_count DESC);
CREATE INDEX idx_tag_aliases_canonical ON tag_aliases(canonical_tag);
CREATE INDEX idx_tag_implications_consequent ON tag_implications(consequent);
CREATE INDEX idx_tag_near_synonyms_b ON tag_near_synonyms(tag_b);
CREATE INDEX idx_characters_base ON characters(base_character);
CREATE INDEX idx_characters_copyright ON characters(copyright);
CREATE INDEX idx_characters_count ON characters(danbooru_count DESC);
CREATE INDEX idx_artists_count ON artists(danbooru_count DESC);
"""


def normalize_tag(raw: Any) -> str:
    if raw is None:
        return ""
    text = str(raw).strip().lower()
    if not text:
        return ""
    text = text.replace("\\(", "(").replace("\\)", ")")
    text = re.sub(r"\s+", "_", text)
    text = re.sub(r"_+", "_", text)
    return text.strip("_")


def normalize_category(raw: Any, default: str = "general") -> str:
    if raw is None:
        return default
    key = str(raw).strip().lower()
    return DANBOORU_CATEGORIES.get(key, default)


def parse_int(raw: Any, default: int = 0) -> int:
    if raw is None:
        return default
    text = str(raw).strip().replace(",", "")
    if not text:
        return default
    try:
        return int(float(text))
    except ValueError:
        return default


def parse_bool(raw: Any) -> bool:
    if isinstance(raw, bool):
        return raw
    if raw is None:
        return False
    return str(raw).strip().lower() in {"1", "true", "yes", "y", "t"}


def split_list(raw: Any, *, normalize_tags: bool = False) -> list[str]:
    if raw is None:
        return []
    items: list[str] = []
    if isinstance(raw, (list, tuple, set)):
        candidates = list(raw)
    else:
        text = str(raw).strip()
        if not text:
            return []
        if text.startswith("[") and text.endswith("]"):
            try:
                parsed = json.loads(text)
                if isinstance(parsed, list):
                    candidates = parsed
                else:
                    candidates = [text]
            except json.JSONDecodeError:
                candidates = re.split(r"[,，;；|\n]+", text)
        else:
            candidates = re.split(r"[,，;；|\n]+", text)
    seen: set[str] = set()
    for item in candidates:
        value = normalize_tag(item) if normalize_tags else str(item).strip()
        if not value:
            continue
        key = value.lower()
        if key not in seen:
            seen.add(key)
            items.append(value)
    return items


def merge_unique(existing: Iterable[str], additions: Iterable[str], *, lower_dedupe: bool = True) -> list[str]:
    out: list[str] = []
    seen: set[str] = set()
    for item in list(existing) + list(additions):
        val = str(item).strip()
        if not val:
            continue
        key = val.lower() if lower_dedupe else val
        if key not in seen:
            seen.add(key)
            out.append(val)
    return out


def compute_base_prior_tier(kind: str, danbooru_count: int, e621_count: int = 0) -> str:
    if kind == "artist":
        total = max(0, danbooru_count) + max(0, e621_count)
        if total <= 0:
            return "unlisted"
        if total < 40:
            return "sparse"
        if total < 300:
            return "moderate"
        return "strong"
    count = max(0, danbooru_count)
    if count <= 0:
        return "unlisted"
    if count < 50:
        return "sparse"
    if count < 500:
        return "moderate"
    return "strong"


def infer_image_action_hint(canonical_tag: str) -> str:
    return "exclude_image" if canonical_tag in EXCLUDE_IMAGE_TAGS else ""


def classify_lora_slot(
    canonical_tag: str,
    danbooru_category: str = "general",
    category_l1: str = "",
    category_l2: str = "",
) -> str:
    if canonical_tag in CRITICAL_SLOT_OVERRIDES:
        return CRITICAL_SLOT_OVERRIDES[canonical_tag]
    if danbooru_category == "meta":
        return "quality_noise_meta"
    if danbooru_category == "artist":
        return "style_medium"
    if danbooru_category in {"character", "copyright"}:
        return "identity_permanent"

    l1 = category_l1.strip().lower()
    l2 = category_l2.strip().lower()
    combined = f"{l1} {l2}".strip()

    # StoryAura/Danbooru-Dataset-csv 17 L1 + 129 L2 Chinese/English mappings.
    if any(k in combined for k in ("质量", "画质", "元数据", "文字", "水印", "审查", "技术", "meta", "quality", "watermark", "text", "censor")):
        return "quality_noise_meta"
    if any(k in combined for k in ("风格", "画风", "媒介", "技法", "上色", "线条", "材质", "艺术", "style", "medium", "coloring", "lineart", "technique", "rendering")):
        return "style_medium"
    if any(k in combined for k in ("配饰", "饰品", "首饰", "眼镜", "头饰", "发饰", "颈饰", "耳饰", "面具", "accessory", "accessories", "jewelry", "eyewear")):
        return "ambiguous_accessory"
    if any(k in combined for k in ("构图", "视角", "镜头", "人物数", "人数", "取景", "画面", "composition", "framing", "camera", "viewpoint", "subject", "count")):
        return "scene_composition"
    if any(k in combined for k in ("表情", "情绪", "动作", "姿势", "姿态", "手势", "互动", "expression", "emotion", "pose", "action", "gesture")):
        return "expression_pose"
    if any(k in combined for k in ("背景", "场景", "环境", "自然", "建筑", "室内", "室外", "天气", "时间", "光影", "光照", "光线", "特效", "植物", "景观", "background", "scenery", "environment", "lighting", "weather", "nature", "architecture", "setting")):
        return "environment_lighting"
    if any(k in combined for k in ("服装", "服饰", "衣服", "鞋", "袜", "内衣", "泳装", "制服", "盔甲", "帽", "武器", "物品", "道具", "食物", "载具", "clothing", "attire", "outfit", "uniform", "swimwear", "footwear", "headwear", "armor", "weapon", "item", "object", "prop")):
        return "identity_mutable"
    if any(k in combined for k in ("外貌", "身体", "头发", "发型", "发色", "眼睛", "瞳", "肤色", "种族", "耳", "尾", "角", "翼", "翅", "体型", "特征", "hair", "eyes", "body", "anatomy", "species", "skin", "ears", "tail", "wings", "horns")):
        return "identity_permanent"

    # Lexical fallback on canonical tag name when L1/L2 are absent.
    t = canonical_tag
    if any(t.endswith(suf) for suf in ("_hair", "_eyes", "_pupils", "_sclera", "_ears", "_tail", "_wings", "_horns", "_skin", "_eyebrows", "_bangs", "_braid", "_ponytail", "_twintails", "_hairband")):
        if t.endswith("_hairband"):
            return "ambiguous_accessory"
        return "identity_permanent"
    if any(tok in t for tok in ("background", "_sky", "lighting", "shadow", "sunlight", "moonlight", "bokeh", "indoors", "outdoors")):
        return "environment_lighting"
    if any(tok in t for tok in ("looking_", "from_", "_shot", "_body", "close-up", "portrait", "angle", "view", "border", "cropped")):
        return "scene_composition"
    if any(tok in t for tok in ("smile", "blush", "frown", "cry", "tears", "grin", "smirk", "wink", "pout", "standing", "sitting", "lying", "kneeling", "walking", "running", "holding", "arms_", "hand_")):
        return "expression_pose"
    if any(tok in t for tok in ("glasses", "eyepatch", "ribbon", "ornament", "hairclip", "hairpin", "choker", "necklace", "earring", "bracelet", "headband", "headphones", "goggles", "mask", "bowtie", "necktie")):
        return "ambiguous_accessory"
    if any(tok in t for tok in ("_medium", "lineart", "shading", "painterly", "watercolor", "monochrome", "greyscale", "artstyle", "sketch", "pixel_art", "screentone", "hatching", "chibi")):
        return "style_medium"
    if any(tok in t for tok in ("quality", "watermark", "signature", "_text", "bubble", "artifacts", "censor", "res", "commentary", "translated", "username")):
        return "quality_noise_meta"
    return "identity_mutable"


# ---------------------------------------------------------------------------
# Curated Deterministic Seed Baseline (~350+ real Danbooru tags, aliases,
# implications, near-synonyms, characters + variants, and artists)
# ---------------------------------------------------------------------------

def _seed_tags_spec() -> list[tuple[str, str, str, str, str, str, int, list[str], str, int]]:
    """Returns tuples matching the tags table columns."""
    rows: list[tuple[str, str, str, str, str, str, int, list[str], str, int]] = []

    def add_group(
        slot: str,
        category: str,
        l1: str,
        l2: str,
        entries: list[tuple[str, int, list[str], str]],
    ) -> None:
        for tag, count, names, parent in entries:
            c_tag = normalize_tag(tag)
            hint = infer_image_action_hint(c_tag)
            rows.append((c_tag, category, slot, l1, l2, normalize_tag(parent), count, names, hint, 0))

    # 1. identity_permanent (~78 tags)
    add_group("identity_permanent", "general", "身体", "头发", [
        ("long_hair", 3850000, ["长发", "ロングヘア"], "hair"),
        ("short_hair", 1720000, ["短发", "ショートヘア"], "hair"),
        ("medium_hair", 920000, ["中长发", "ミディアムヘア"], "hair"),
        ("very_long_hair", 610000, ["超长发", "超ロングヘア"], "long_hair"),
        ("absurdly_long_hair", 185000, ["极长发"], "very_long_hair"),
        ("blonde_hair", 1420000, ["金发", "金髪"], "hair"),
        ("black_hair", 1680000, ["黑发", "黒髪"], "hair"),
        ("brown_hair", 1310000, ["棕发", "茶髪"], "hair"),
        ("blue_hair", 1040000, ["蓝发", "青髪"], "hair"),
        ("white_hair", 960000, ["白发", "白髪"], "hair"),
        ("silver_hair", 480000, ["银发", "銀髪"], "grey_hair"),
        ("grey_hair", 520000, ["灰发", "グレー髪"], "hair"),
        ("pink_hair", 790000, ["粉发", "ピンク髪"], "hair"),
        ("red_hair", 640000, ["红发", "赤髪"], "hair"),
        ("purple_hair", 680000, ["紫发", "紫髪"], "hair"),
        ("green_hair", 460000, ["绿发", "緑髪"], "hair"),
        ("orange_hair", 340000, ["橙发", "オレンジ髪"], "hair"),
        ("aqua_hair", 210000, ["水色头发", "水色髪"], "blue_hair"),
        ("multicolored_hair", 540000, ["多色头发", "多色髪"], "hair"),
        ("two-tone_hair", 320000, ["双色头发"], "multicolored_hair"),
        ("gradient_hair", 260000, ["渐变发色"], "multicolored_hair"),
        ("twintails", 980000, ["双马尾", "ツインテール"], "hair"),
        ("low_twintails", 190000, ["低双马尾"], "twintails"),
        ("ponytail", 740000, ["马尾", "ポニーテール"], "hair"),
        ("high_ponytail", 165000, ["高马尾"], "ponytail"),
        ("side_ponytail", 240000, ["侧马尾"], "ponytail"),
        ("braid", 520000, ["麻花辫", "三つ編み"], "hair"),
        ("twin_braids", 260000, ["双麻花辫"], "braid"),
        ("single_braid", 215000, ["单麻花辫"], "braid"),
        ("hair_bun", 310000, ["丸子头", "お団子ヘア"], "hair"),
        ("double_bun", 175000, ["双丸子头"], "hair_bun"),
        ("bob_cut", 230000, ["波波头", "ボブカット"], "short_hair"),
        ("hime_cut", 145000, ["姬发式", "姫カット"], "long_hair"),
        ("bangs", 1640000, ["刘海", "前髪"], "hair"),
        ("blunt_bangs", 590000, ["齐刘海", "ぱっつん"], "bangs"),
        ("parted_bangs", 310000, ["分刘海"], "bangs"),
        ("hair_between_eyes", 1120000, ["眼间发丝"], "bangs"),
        ("sidelocks", 760000, ["鬓角长发", "もみあげ"], "hair"),
        ("ahoge", 690000, ["呆毛", "アホ毛"], "hair"),
        ("curly_hair", 180000, ["卷发"], "hair"),
        ("wavy_hair", 290000, ["波浪发"], "hair"),
        ("messy_hair", 330000, ["凌乱头发"], "hair"),
        ("hair_over_one_eye", 390000, ["遮单眼发"], "bangs"),
    ])
    add_group("identity_permanent", "general", "身体", "眼睛与特征", [
        ("blue_eyes", 1480000, ["蓝瞳", "青い瞳"], "eyes"),
        ("red_eyes", 1120000, ["红瞳", "赤い瞳"], "eyes"),
        ("green_eyes", 790000, ["绿瞳", "緑の瞳"], "eyes"),
        ("brown_eyes", 820000, ["棕瞳", "茶色の瞳"], "eyes"),
        ("yellow_eyes", 690000, ["黄瞳", "金瞳", "黄色い瞳"], "eyes"),
        ("purple_eyes", 730000, ["紫瞳", "紫の瞳"], "eyes"),
        ("pink_eyes", 420000, ["粉瞳", "ピンクの瞳"], "eyes"),
        ("aqua_eyes", 260000, ["水色瞳"], "blue_eyes"),
        ("black_eyes", 310000, ["黑瞳"], "eyes"),
        ("grey_eyes", 280000, ["灰瞳"], "eyes"),
        ("orange_eyes", 240000, ["橙瞳"], "eyes"),
        ("heterochromia", 230000, ["异色瞳", "オッドアイ"], "eyes"),
        ("symbol-shaped_pupils", 130000, ["符号瞳"], "eyes"),
        ("star-shaped_pupils", 52000, ["星星瞳"], "symbol-shaped_pupils"),
        ("slit_pupils", 145000, ["竖瞳", "猫目"], "eyes"),
        ("tsurime", 260000, ["吊眼角", "つり目"], "eyes"),
        ("tareme", 210000, ["下垂眼", "たれ目"], "eyes"),
        ("pointy_ears", 480000, ["尖耳", "エルフ耳"], "ears"),
        ("elf", 160000, ["精灵", "エルフ"], "pointy_ears"),
        ("animal_ears", 890000, ["兽耳", "ケモミミ"], "ears"),
        ("cat_ears", 490000, ["猫耳", "猫耳"], "animal_ears"),
        ("fox_ears", 220000, ["狐耳", "狐耳"], "animal_ears"),
        ("wolf_ears", 125000, ["狼耳"], "animal_ears"),
        ("rabbit_ears", 195000, ["兔耳", "うさ耳"], "animal_ears"),
        ("horse_ears", 160000, ["马耳"], "animal_ears"),
        ("horns", 440000, ["角", "ツノ"], ""),
        ("demon_horns", 180000, ["恶魔角"], "horns"),
        ("tail", 720000, ["尾巴", "尻尾"], ""),
        ("cat_tail", 260000, ["猫尾"], "tail"),
        ("fox_tail", 145000, ["狐尾"], "tail"),
        ("demon_tail", 155000, ["恶魔尾"], "tail"),
        ("wings", 490000, ["翅膀", "翼"], ""),
        ("angel_wings", 140000, ["天使翼"], "wings"),
        ("demon_wings", 165000, ["恶魔翼"], "wings"),
        ("halo", 340000, ["光环", "ヘイロー"], ""),
        ("dark_skin", 350000, ["深色皮肤", "褐色肌"], "skin"),
        ("pale_skin", 180000, ["白皙皮肤"], "skin"),
        ("mole", 380000, ["痣", "ほくろ"], ""),
        ("mole_under_eye", 195000, ["泪痣", "泣きぼくろ"], "mole"),
        ("freckles", 130000, ["雀斑", "そばかす"], ""),
        ("scar", 175000, ["伤疤", "傷跡"], ""),
        ("fang", 390000, ["虎牙", "八重歯"], ""),
        ("small_breasts", 980000, ["贫乳", "小胸"], "breasts"),
        ("medium_breasts", 1140000, ["中等胸围"], "breasts"),
        ("large_breasts", 1620000, ["巨乳", "大胸"], "breasts"),
        ("flat_chest", 420000, ["平胸"], "small_breasts"),
    ])

    # 2. identity_mutable (~68 tags)
    add_group("identity_mutable", "general", "服装", "日常与制服", [
        ("dress", 1380000, ["连衣裙", "ドレス"], "clothing"),
        ("white_dress", 290000, ["白色连衣裙"], "dress"),
        ("black_dress", 260000, ["黑色连衣裙"], "dress"),
        ("sundress", 110000, ["夏日连衣裙"], "dress"),
        ("shirt", 1620000, ["衬衫", "シャツ"], "clothing"),
        ("white_shirt", 680000, ["白衬衫"], "shirt"),
        ("collared_shirt", 790000, ["有领衬衫"], "shirt"),
        ("t-shirt", 320000, ["T恤"], "shirt"),
        ("blouse", 240000, ["女式衬衫"], "shirt"),
        ("sweater", 420000, ["毛衣", "セーター"], "clothing"),
        ("turtleneck", 210000, ["高领毛衣"], "sweater"),
        ("cardigan", 240000, ["开衫"], "clothing"),
        ("hoodie", 360000, ["连帽衫", "パーカー"], "clothing"),
        ("jacket", 890000, ["夹克", "ジャケット"], "clothing"),
        ("blazer", 320000, ["西装外套"], "jacket"),
        ("coat", 460000, ["大衣", "コート"], "clothing"),
        ("cape", 280000, ["披风", "マント"], "clothing"),
        ("capelet", 135000, ["短披肩"], "cape"),
        ("vest", 290000, ["背心", "马甲"], "clothing"),
        ("skirt", 1590000, ["裙子", "スカート"], "clothing"),
        ("pleated_skirt", 690000, ["百褶裙"], "skirt"),
        ("miniskirt", 480000, ["迷你裙"], "skirt"),
        ("long_skirt", 260000, ["长裙"], "skirt"),
        ("plaid_skirt", 285000, ["格子裙"], "skirt"),
        ("shorts", 620000, ["短裤", "ショートパンツ"], "clothing"),
        ("pants", 540000, ["长裤", "ズボン"], "clothing"),
        ("jeans", 160000, ["牛仔裤"], "pants"),
        ("school_uniform", 980000, ["校服", "制服"], "clothing"),
        ("serafuku", 490000, ["水手服", "セーラー服"], "school_uniform"),
        ("sailor_collar", 520000, ["水手领"], "serafuku"),
        ("maid", 340000, ["女仆装", "メイド服"], "clothing"),
        ("maid_headdress", 260000, ["女仆发饰"], "maid"),
        ("apron", 310000, ["围裙", "エプロン"], "clothing"),
        ("kimono", 420000, ["和服", "着物"], "clothing"),
        ("yukata", 145000, ["浴衣"], "kimono"),
        ("miko", 135000, ["巫女服"], "clothing"),
        ("chinese_clothes", 260000, ["中式服装", "チャイナ服"], "clothing"),
        ("china_dress", 195000, ["旗袍"], "chinese_clothes"),
        ("swimsuit", 860000, ["泳装", "水着"], "clothing"),
        ("bikini", 610000, ["比基尼", "ビキニ"], "swimsuit"),
        ("one-piece_swimsuit", 280000, ["连体泳衣"], "swimsuit"),
        ("school_swimsuit", 190000, ["死库水", "スク水"], "one-piece_swimsuit"),
        ("armor", 490000, ["盔甲", "鎧"], "clothing"),
        ("military_uniform", 210000, ["军装"], "clothing"),
        ("suit", 340000, ["西装", "スーツ"], "clothing"),
        ("witch_hat", 185000, ["魔女帽"], "hat"),
        ("hat", 980000, ["帽子", "帽子"], "headwear"),
        ("beret", 180000, ["贝雷帽"], "hat"),
        ("baseball_cap", 125000, ["棒球帽"], "hat"),
        ("straw_hat", 130000, ["草帽"], "hat"),
        ("gloves", 1340000, ["手套", "手袋"], "clothing"),
        ("fingerless_gloves", 240000, ["露指手套"], "gloves"),
        ("black_gloves", 480000, ["黑手套"], "gloves"),
        ("white_gloves", 360000, ["白手套"], "gloves"),
        ("thighhighs", 1420000, ["过膝袜", "ニーソックス"], "legwear"),
        ("black_thighhighs", 590000, ["黑过膝袜"], "thighhighs"),
        ("white_thighhighs", 310000, ["白过膝袜"], "thighhighs"),
        ("pantyhose", 640000, ["连裤袜", "パンスト"], "legwear"),
        ("black_pantyhose", 420000, ["黑丝", "黒タイツ"], "pantyhose"),
        ("socks", 780000, ["袜子", "靴下"], "legwear"),
        ("kneehighs", 260000, ["及膝袜"], "socks"),
        ("shoes", 820000, ["鞋子", "靴"], "footwear"),
        ("boots", 690000, ["靴子", "ブーツ"], "footwear"),
        ("high_heels", 340000, ["高跟鞋"], "shoes"),
        ("loafers", 210000, ["乐福鞋"], "shoes"),
        ("barefoot", 420000, ["赤脚", "裸足"], ""),
        ("scarf", 380000, ["围巾", "マフラー"], "clothing"),
        ("sword", 410000, ["剑", "剣"], "weapon"),
        ("staff", 180000, ["法杖", "杖"], "weapon"),
        ("gun", 290000, ["枪械", "銃"], "weapon"),
        ("bag", 260000, ["包", "バッグ"], "item"),
        ("umbrella", 175000, ["雨伞", "傘"], "item"),
        ("bare_shoulders", 790000, ["露肩"], "clothing"),
        ("off_shoulder", 310000, ["一字肩"], "bare_shoulders"),
        ("long_sleeves", 1860000, ["长袖"], "sleeves"),
        ("short_sleeves", 1120000, ["短袖"], "sleeves"),
        ("sleeveless", 890000, ["无袖"], "sleeves"),
        ("detached_sleeves", 380000, ["袖套", "分離袖"], "sleeves"),
    ])

    # 3. ambiguous_accessory (~28 tags)
    add_group("ambiguous_accessory", "general", "配饰", "可固定或可变配饰", [
        ("glasses", 590000, ["眼镜", "眼鏡"], "eyewear"),
        ("bespectacled", 18000, ["戴眼镜"], "glasses"),
        ("round_eyewear", 145000, ["圆框眼镜"], "glasses"),
        ("semi-rimless_eyewear", 95000, ["半框眼镜"], "glasses"),
        ("sunglasses", 160000, ["墨镜", "サングラス"], "eyewear"),
        ("eyepatch", 125000, ["眼罩", "眼帯"], "eyewear"),
        ("hair_ornament", 1780000, ["发饰", "髪飾り"], "headwear"),
        ("hair_ribbon", 890000, ["发带", "发结", "リボン"], "hair_ornament"),
        ("hairclip", 420000, ["发夹", "ヘアピン"], "hair_ornament"),
        ("hairpin", 260000, ["发簪", "发卡"], "hair_ornament"),
        ("hair_flower", 340000, ["发花"], "hair_ornament"),
        ("hairband", 490000, ["发箍", "カチューシャ"], "hair_ornament"),
        ("headband", 230000, ["头带"], "headwear"),
        ("ribbon", 1460000, ["丝带", "蝴蝶结", "リボン"], ""),
        ("neck_ribbon", 390000, ["领结丝带"], "ribbon"),
        ("bowtie", 460000, ["领结", "蝶ネクタイ"], "neckwear"),
        ("necktie", 620000, ["领带", "ネクタイ"], "neckwear"),
        ("choker", 540000, ["项圈", "颈环", "チョーカー"], "neckwear"),
        ("necklace", 480000, ["项链", "ネックレス"], "jewelry"),
        ("collar", 320000, ["颈圈", "首輪"], "neckwear"),
        ("earrings", 790000, ["耳环", "イヤリング"], "jewelry"),
        ("jewelry", 940000, ["首饰", "ジュエリー"], ""),
        ("bracelet", 310000, ["手链", "ブレスレット"], "jewelry"),
        ("wristwatch", 95000, ["手表"], "jewelry"),
        ("headphones", 210000, ["头戴耳机", "ヘッドホン"], "headwear"),
        ("goggles", 145000, ["护目镜", "ゴーグル"], "eyewear"),
        ("mask", 260000, ["面具", "口罩", "マスク"], ""),
        ("blindfold", 75000, ["蒙眼布"], ""),
        ("bell", 160000, ["铃铛"], ""),
        ("crown", 140000, ["皇冠", "王冠"], "headwear"),
        ("tiara", 92000, ["冠冕"], "crown"),
    ])

    # 4. scene_composition (~50 tags)
    add_group("scene_composition", "general", "构图", "主体人数与镜头", [
        ("1girl", 4950000, ["单人女性", "1人の女の子"], ""),
        ("2girls", 890000, ["双人女性", "2人の女の子"], "multiple_girls"),
        ("3girls", 210000, ["三人女性"], "multiple_girls"),
        ("multiple_girls", 1320000, ["多名女性"], ""),
        ("1boy", 1240000, ["单人男性", "1人の男の子"], ""),
        ("2boys", 240000, ["双人男性"], "multiple_boys"),
        ("multiple_boys", 390000, ["多名男性"], ""),
        ("solo", 4120000, ["单人", "ソロ"], ""),
        ("solo_focus", 240000, ["单人特写"], ""),
        ("couple", 180000, ["情侣", "双人组合"], ""),
        ("no_humans", 310000, ["无人", "风景无人"], ""),
        ("scenery", 380000, ["风景", "風景"], ""),
        ("looking_at_viewer", 2890000, ["看镜头", "直视观众", "カメラ目線"], ""),
        ("looking_away", 410000, ["视线移开", "目線そらし"], ""),
        ("looking_back", 460000, ["回头看", "振り返り"], ""),
        ("looking_up", 290000, ["向上看"], ""),
        ("looking_down", 240000, ["向下看"], ""),
        ("looking_to_the_side", 360000, ["看向一侧"], ""),
        ("portrait", 680000, ["肖像", "特写头像", "ポートレート"], ""),
        ("close-up", 390000, ["近景特写", "クローズアップ"], ""),
        ("upper_body", 1980000, ["上半身", "上半身"], ""),
        ("cowboy_shot", 1120000, ["七分身", "膝上景", "カウボーイショット"], ""),
        ("full_body", 1380000, ["全身", "全身"], ""),
        ("wide_shot", 190000, ["远景", "广角镜头"], ""),
        ("from_above", 460000, ["俯视", "俯瞰", "上から"], ""),
        ("from_below", 340000, ["仰视", "低角度", "下から"], ""),
        ("from_behind", 490000, ["背面视角", "後ろ姿"], ""),
        ("from_side", 420000, ["侧面视角", "横から"], ""),
        ("profile", 260000, ["侧脸", "横顔"], "from_side"),
        ("dutch_angle", 230000, ["倾斜构图", "ダッチアングル"], ""),
        ("pov", 310000, ["第一人称视角", "主観視点"], ""),
        ("fisheye", 75000, ["鱼眼镜头"], ""),
        ("foreshortening", 210000, ["透视缩短"], ""),
        ("depth_of_field", 480000, ["景深", "被写界深度"], ""),
        ("blurry_background", 620000, ["背景虚化", "背景ぼかし"], "depth_of_field"),
        ("blurry_foreground", 190000, ["前景虚化"], "depth_of_field"),
        ("out_of_frame", 320000, ["出框"], ""),
        ("cropped", 240000, ["裁切"], ""),
        ("vignette", 125000, ["暗角"], ""),
        ("border", 540000, ["边框"], ""),
        ("white_border", 240000, ["白边"], "border"),
        ("letterboxed", 135000, ["电影黑边"], "border"),
        ("split_screen", 110000, ["分屏"], ""),
        ("4koma", 145000, ["四格漫画", "4コマ"], "comic"),
        ("comic", 490000, ["漫画", "コミック"], ""),
        ("manga", 180000, ["日式漫画", "マンガ"], "comic"),
        ("character_sheet", 95000, ["角色设定图"], "reference_sheet"),
        ("reference_sheet", 125000, ["设定参考表", "三视图"], "multiple_views"),
        ("multiple_views", 165000, ["多视角拼图"], ""),
        ("expression_sheet", 42000, ["表情差分表"], "multiple_views"),
    ])

    # 5. expression_pose (~52 tags)
    add_group("expression_pose", "general", "表情与动作", "面部表情与肢体动作", [
        ("smile", 2480000, ["微笑", "笑顔"], ""),
        ("open_mouth", 1960000, ["张嘴", "開口"], ""),
        ("closed_mouth", 1120000, ["闭嘴"], ""),
        ("closed_eyes", 820000, ["闭眼", "目を閉じる"], ""),
        ("blush", 2180000, ["脸红", "赤面"], ""),
        ("light_blush", 320000, ["微红脸"], "blush"),
        ("frown", 310000, ["皱眉"], ""),
        ("angry", 290000, ["生气", "怒り"], ""),
        ("sad", 220000, ["悲伤"], ""),
        ("crying", 260000, ["哭泣", "泣き"], ""),
        ("tears", 380000, ["眼泪", "涙"], ""),
        ("grin", 460000, ["露齿笑", "ニヤリ"], "smile"),
        ("smirk", 310000, ["得意笑", "冷笑"], "smile"),
        ("light_smile", 490000, ["浅笑"], "smile"),
        ("seductive_smile", 195000, ["魅惑微笑"], "smile"),
        ("expressionless", 540000, ["无表情", "三无", "無表情"], ""),
        ("surprised", 240000, ["惊讶", "驚き"], ""),
        ("embarrassed", 340000, ["害羞", "照れ"], "blush"),
        ("parted_lips", 560000, ["微张嘴唇"], ""),
        ("wink", 480000, ["眨眼", "ウインク"], "one_eye_closed"),
        ("one_eye_closed", 620000, ["闭一只眼"], ""),
        ("half-closed_eyes", 310000, ["半睁眼", "ジト目"], ""),
        ("pout", 175000, ["鼓腮", "嘟嘴", "ぷくー"], ""),
        ("tongue_out", 280000, ["吐舌", "舌出し"], ""),
        ("sweatdrop", 360000, ["汗滴"], ""),
        ("standing", 1420000, ["站立", "立ち"], ""),
        ("sitting", 1160000, ["坐姿", "座り"], ""),
        ("lying", 590000, ["躺姿", "寝そべり"], ""),
        ("on_back", 340000, ["仰躺"], "lying"),
        ("on_side", 220000, ["侧躺"], "lying"),
        ("kneeling", 280000, ["跪姿"], ""),
        ("squatting", 180000, ["蹲姿"], ""),
        ("walking", 210000, ["行走"], ""),
        ("running", 145000, ["奔跑"], ""),
        ("jumping", 130000, ["跳跃"], ""),
        ("floating", 215000, ["漂浮"], ""),
        ("leaning_forward", 420000, ["身体前倾"], ""),
        ("arms_up", 460000, ["举起双臂"], ""),
        ("arms_behind_back", 320000, ["背手"], ""),
        ("hand_on_hip", 390000, ["叉腰"], ""),
        ("crossed_arms", 260000, ["抱胸"], ""),
        ("v", 380000, ["剪刀手", "比耶", "ピースサイン"], ""),
        ("waving", 190000, ["挥手"], ""),
        ("pointing", 165000, ["手指指向"], ""),
        ("holding", 1640000, ["手持"], ""),
        ("hugging", 340000, ["拥抱"], ""),
        ("head_tilt", 460000, ["歪头", "首傾げ"], ""),
        ("hand_up", 490000, ["举手"], ""),
        ("reaching_towards_viewer", 145000, ["向镜头伸手"], ""),
        ("crossed_legs", 260000, ["跷二郎腿"], ""),
        ("spread_legs", 410000, ["张开双腿"], ""),
        ("fighting_stance", 110000, ["战斗姿势"], ""),
    ])

    # 6. environment_lighting (~52 tags)
    add_group("environment_lighting", "general", "背景与环境", "场景与光影", [
        ("simple_background", 2180000, ["简单背景", "シンプル背景"], ""),
        ("white_background", 1490000, ["纯白背景", "白背景"], "simple_background"),
        ("black_background", 340000, ["纯黑背景", "黒背景"], "simple_background"),
        ("grey_background", 380000, ["灰色背景"], "simple_background"),
        ("gradient_background", 320000, ["渐变背景"], "simple_background"),
        ("transparent_background", 280000, ["透明背景"], "simple_background"),
        ("colored_background", 420000, ["纯色背景"], "simple_background"),
        ("blue_background", 260000, ["蓝色背景"], "colored_background"),
        ("pink_background", 210000, ["粉色背景"], "colored_background"),
        ("pattern_background", 145000, ["花纹背景"], ""),
        ("outdoors", 1480000, ["室外", "屋外"], ""),
        ("indoors", 860000, ["室内", "屋内"], ""),
        ("sky", 1120000, ["天空", "空"], "outdoors"),
        ("blue_sky", 640000, ["蓝天", "青空"], "sky"),
        ("cloud", 780000, ["云", "雲"], "sky"),
        ("night", 590000, ["夜晚", "夜"], ""),
        ("night_sky", 310000, ["夜空"], "night"),
        ("starry_sky", 260000, ["星空"], "night_sky"),
        ("moon", 240000, ["月亮", "月"], "night_sky"),
        ("sunset", 290000, ["日落", "夕阳", "夕焼け"], "sky"),
        ("city", 280000, ["城市", "都市"], "outdoors"),
        ("street", 190000, ["街道"], "outdoors"),
        ("forest", 240000, ["森林", "森"], "outdoors"),
        ("nature", 310000, ["自然风景"], "outdoors"),
        ("tree", 590000, ["树", "木"], "outdoors"),
        ("flower", 1140000, ["花", "花"], ""),
        ("cherry_blossoms", 260000, ["樱花", "桜"], "flower"),
        ("petals", 420000, ["花瓣", "花びら"], ""),
        ("grass", 460000, ["草地", "草"], "outdoors"),
        ("water", 790000, ["水", "水面"], ""),
        ("ocean", 310000, ["海洋", "海"], "water"),
        ("beach", 260000, ["沙滩", "海滩"], "outdoors"),
        ("mountain", 190000, ["山脉", "山"], "outdoors"),
        ("snow", 230000, ["雪", "雪景"], "outdoors"),
        ("rain", 185000, ["雨", "雨景"], "outdoors"),
        ("classroom", 145000, ["教室"], "indoors"),
        ("bedroom", 210000, ["卧室"], "indoors"),
        ("window", 520000, ["窗户", "窓"], "indoors"),
        ("chair", 460000, ["椅子"], ""),
        ("bed", 540000, ["床"], "indoors"),
        ("table", 290000, ["桌子"], ""),
        ("sunlight", 460000, ["阳光", "日光"], ""),
        ("backlighting", 390000, ["逆光", "逆光"], ""),
        ("rim_lighting", 145000, ["轮廓光"], "backlighting"),
        ("dramatic_lighting", 195000, ["戏剧性光照"], ""),
        ("soft_lighting", 180000, ["柔和光照"], ""),
        ("lens_flare", 280000, ["镜头光晕", "レンズフレア"], ""),
        ("light_rays", 210000, ["丁达尔光束", "光芒"], ""),
        ("shadow", 890000, ["阴影", "影"], ""),
        ("dappled_sunlight", 115000, ["斑驳阳光", "木漏れ日"], "sunlight"),
        ("glowing", 540000, ["发光", "発光"], ""),
        ("sparkles", 620000, ["闪光粒子", "キラキラ"], ""),
        ("bokeh", 210000, ["散景光斑", "ボケ"], "depth_of_field"),
    ])

    # 7. style_medium (~46 tags, including anti-patterns with exclude_image)
    add_group("style_medium", "general", "风格与媒介", "画风与技法", [
        ("painterly", 195000, ["厚涂", "油画感", "厚塗り"], ""),
        ("flat_color", 320000, ["平涂", "フラットカラー"], ""),
        ("cel_shading", 185000, ["赛璐璐上色", "アニメ塗り"], ""),
        ("anime_coloring", 145000, ["动画上色"], "cel_shading"),
        ("soft_shading", 130000, ["柔和阴影"], ""),
        ("thick_lineart", 115000, ["粗线条"], "lineart"),
        ("thin_lineart", 95000, ["细线条"], "lineart"),
        ("no_lineart", 140000, ["无线条", "无线厚涂"], ""),
        ("colored_lineart", 160000, ["彩色线稿"], "lineart"),
        ("lineart", 240000, ["线稿", "線画"], ""),
        ("watercolor_(medium)", 280000, ["水彩", "水彩画"], "traditional_media"),
        ("oil_painting_(medium)", 125000, ["油画", "油絵"], "traditional_media"),
        ("colored_pencil_(medium)", 110000, ["彩铅", "色鉛筆"], "traditional_media"),
        ("graphite_(medium)", 145000, ["铅笔画", "素描"], "traditional_media"),
        ("ink_(medium)", 165000, ["水墨", "墨水画"], "traditional_media"),
        ("marker_(medium)", 130000, ["马克笔"], "traditional_media"),
        ("traditional_media", 690000, ["传统媒介", "手绘", "アナログ"], ""),
        ("impasto", 78000, ["厚涂笔触", "インパスト"], "painterly"),
        ("brushstrokes", 95000, ["明显笔触"], "painterly"),
        ("canvas_texture", 82000, ["画布纹理"], ""),
        ("paper_texture", 98000, ["纸张纹理"], ""),
        ("hatching", 125000, ["排线阴影"], ""),
        ("screentone", 140000, ["网点纸", "スクリーントーン"], ""),
        ("retro_artstyle", 190000, ["复古画风", "レトロ絵柄"], ""),
        ("1990s_(style)", 145000, ["90年代画风"], "retro_artstyle"),
        ("1980s_(style)", 95000, ["80年代画风"], "retro_artstyle"),
        ("anime_screencap", 160000, ["动画截图感"], ""),
        ("official_style", 120000, ["官图画风"], ""),
        ("visual_novel", 90000, ["Galgame画风", "视觉小说"], ""),
        ("realistic", 240000, ["写实风格", "リアル"], ""),
        ("photorealistic", 95000, ["照片写实"], "realistic"),
        ("3d", 260000, ["3D渲染"], ""),
        ("limited_palette", 165000, ["限定配色"], ""),
        ("pastel_colors", 175000, ["粉彩色调"], ""),
        ("vibrant_colors", 135000, ["高饱和色彩"], ""),
        ("high_contrast", 145000, ["高对比度"], ""),
        ("chromatic_aberration", 320000, ["色差效应", "色収差"], ""),
        ("film_grain", 88000, ["胶片颗粒"], ""),
        # Anti-pattern styles -> image_action_hint='exclude_image'
        ("chibi", 480000, ["Q版", "二头身", "ちびキャラ"], ""),
        ("sketch", 560000, ["草图", "草稿", "ラフ"], ""),
        ("rough_sketch", 140000, ["粗草图"], "sketch"),
        ("monochrome", 1180000, ["单色", "黑白", "モノクロ"], ""),
        ("greyscale", 920000, ["灰度图", "グレースケール"], ""),
        ("pixel_art", 190000, ["像素画", "ドット絵"], ""),
        ("cosplay", 135000, ["真人Cosplay", "コスプレ"], ""),
        ("photo_(medium)", 165000, ["实拍照片"], ""),
        ("silhouette", 145000, ["剪影"], ""),
    ])

    # 8. quality_noise_meta (~38 tags)
    add_group("quality_noise_meta", "meta", "元数据", "画质与文本水印", [
        ("masterpiece", 890000, ["杰作"], ""),
        ("best_quality", 780000, ["最佳质量"], ""),
        ("high_quality", 320000, ["高质量"], ""),
        ("low_quality", 140000, ["低质量"], ""),
        ("worst_quality", 110000, ["最差质量"], ""),
        ("absurdres", 2480000, ["超高分辨率"], "highres"),
        ("highres", 4620000, ["高分辨率"], ""),
        ("lowres", 360000, ["低分辨率"], ""),
        ("incredibly_absurdres", 210000, ["极超高分辨率"], "absurdres"),
        ("watermark", 420000, ["水印", "透かし"], ""),
        ("signature", 1490000, ["作者签名", "サイン"], ""),
        ("artist_name", 690000, ["画师署名"], "signature"),
        ("web_address", 420000, ["网址水印"], "watermark"),
        ("twitter_username", 510000, ["推特账号水印"], "web_address"),
        ("patreon_username", 190000, ["Patreon水印"], "web_address"),
        ("dated", 820000, ["日期标注"], ""),
        ("logo", 340000, ["Logo标志"], ""),
        ("text", 1240000, ["文字", "文本"], ""),
        ("english_text", 680000, ["英文文字"], "text"),
        ("japanese_text", 540000, ["日文文字"], "text"),
        ("chinese_text", 190000, ["中文文字"], "text"),
        ("korean_text", 95000, ["韩文文字"], "text"),
        ("speech_bubble", 480000, ["对话气泡", "吹き出し"], "text"),
        ("sound_effects", 240000, ["拟声词"], "text"),
        ("commentary", 960000, ["作者附言"], ""),
        ("commentary_request", 490000, ["待翻译附言"], "commentary"),
        ("translated", 720000, ["已翻译"], ""),
        ("translation_request", 410000, ["待翻译"], ""),
        ("bad_id", 210000, ["失效ID"], ""),
        ("bad_pixiv_id", 185000, ["失效PixivID"], "bad_id"),
        ("jpeg_artifacts", 160000, ["JPEG压缩噪点"], ""),
        ("upscaled", 125000, ["放大图"], ""),
        ("censored", 680000, ["有打码"], ""),
        ("mosaic_censoring", 460000, ["马赛克打码"], "censored"),
        ("bar_censor", 240000, ["黑条打码"], "censored"),
        ("blurry", 480000, ["模糊"], ""),
        ("unfinished", 110000, ["未完成草稿", "未完成"], ""),
        ("wip", 65000, ["绘制中"], "unfinished"),
        ("gender_swap", 85000, ["性转", "性転換"], ""),
        ("fake_screenshot", 95000, ["伪截图"], ""),
    ])

    return rows


SEED_ALIASES: list[tuple[str, str]] = [
    ("1_girl", "1girl"),
    ("one_girl", "1girl"),
    ("1_boy", "1boy"),
    ("one_boy", "1boy"),
    ("grayscale", "greyscale"),
    ("gray_background", "grey_background"),
    ("gray_hair", "grey_hair"),
    ("gray_eyes", "grey_eyes"),
    ("genderswap", "gender_swap"),
    ("rule_63", "gender_swap"),
    ("peace_sign", "v"),
    ("victory_sign", "v"),
    ("twin_tails", "twintails"),
    ("pigtails", "twintails"),
    ("sailor_uniform", "serafuku"),
    ("chinese_dress", "china_dress"),
    ("cheongsam", "china_dress"),
    ("qipao", "china_dress"),
    ("thigh_highs", "thighhighs"),
    ("thigh-highs", "thighhighs"),
    ("knee_highs", "kneehighs"),
    ("white_bg", "white_background"),
    ("simple_bg", "simple_background"),
    ("transparent_bg", "transparent_background"),
    ("black_bg", "black_background"),
    ("super_deformed", "chibi"),
    ("sd", "chibi"),
    ("4-koma", "4koma"),
    ("yonkoma", "4koma"),
    ("watercolor", "watercolor_(medium)"),
    ("oil_painting", "oil_painting_(medium)"),
    ("colored_pencil", "colored_pencil_(medium)"),
    ("flat_colors", "flat_color"),
    ("lineless", "no_lineart"),
    ("cel_shaded", "cel_shading"),
    ("b&w", "monochrome"),
    ("black_and_white", "monochrome"),
    ("eyewear", "glasses"),
    ("bespectacled", "glasses"),
    ("looking_at_camera", "looking_at_viewer"),
    ("eye_contact", "looking_at_viewer"),
    ("elf_ears", "pointy_ears"),
    ("nekomimi", "cat_ears"),
    ("kitsunemimi", "fox_ears"),
    ("bunny_ears", "rabbit_ears"),
    ("kemonomimi", "animal_ears"),
    ("oddeye", "heterochromia"),
    ("saber", "artoria_pendragon_(fate)"),
    ("bocchi", "gotoh_hitori"),
]

SEED_IMPLICATIONS: list[tuple[str, str]] = [
    ("very_long_hair", "long_hair"),
    ("absurdly_long_hair", "very_long_hair"),
    ("low_twintails", "twintails"),
    ("high_ponytail", "ponytail"),
    ("side_ponytail", "ponytail"),
    ("twin_braids", "braid"),
    ("single_braid", "braid"),
    ("double_bun", "hair_bun"),
    ("blunt_bangs", "bangs"),
    ("parted_bangs", "bangs"),
    ("cat_ears", "animal_ears"),
    ("fox_ears", "animal_ears"),
    ("wolf_ears", "animal_ears"),
    ("rabbit_ears", "animal_ears"),
    ("horse_ears", "animal_ears"),
    ("cat_tail", "tail"),
    ("fox_tail", "tail"),
    ("demon_tail", "tail"),
    ("angel_wings", "wings"),
    ("demon_wings", "wings"),
    ("demon_horns", "horns"),
    ("mole_under_eye", "mole"),
    ("white_dress", "dress"),
    ("black_dress", "dress"),
    ("pleated_skirt", "skirt"),
    ("miniskirt", "skirt"),
    ("long_skirt", "skirt"),
    ("plaid_skirt", "skirt"),
    ("serafuku", "school_uniform"),
    ("bikini", "swimsuit"),
    ("one-piece_swimsuit", "swimsuit"),
    ("school_swimsuit", "one-piece_swimsuit"),
    ("china_dress", "chinese_clothes"),
    ("black_thighhighs", "thighhighs"),
    ("white_thighhighs", "thighhighs"),
    ("black_pantyhose", "pantyhose"),
    ("black_gloves", "gloves"),
    ("white_gloves", "gloves"),
    ("fingerless_gloves", "gloves"),
    ("hair_ribbon", "hair_ornament"),
    ("hair_ribbon", "ribbon"),
    ("hairclip", "hair_ornament"),
    ("hairpin", "hair_ornament"),
    ("hair_flower", "hair_ornament"),
    ("white_background", "simple_background"),
    ("black_background", "simple_background"),
    ("grey_background", "simple_background"),
    ("gradient_background", "simple_background"),
    ("transparent_background", "simple_background"),
    ("colored_background", "simple_background"),
    ("blue_background", "colored_background"),
    ("pink_background", "colored_background"),
    ("blue_sky", "sky"),
    ("night_sky", "sky"),
    ("night_sky", "night"),
    ("starry_sky", "night_sky"),
    ("blurry_background", "depth_of_field"),
    ("blurry_foreground", "depth_of_field"),
    ("profile", "from_side"),
    ("wink", "one_eye_closed"),
    ("grin", "smile"),
    ("smirk", "smile"),
    ("light_smile", "smile"),
    ("on_back", "lying"),
    ("on_side", "lying"),
    ("absurdres", "highres"),
    ("incredibly_absurdres", "absurdres"),
    ("twitter_username", "web_address"),
    ("web_address", "watermark"),
    ("english_text", "text"),
    ("japanese_text", "text"),
    ("chinese_text", "text"),
    ("4koma", "comic"),
    ("manga", "comic"),
    ("rough_sketch", "sketch"),
    ("watercolor_(medium)", "traditional_media"),
    ("oil_painting_(medium)", "traditional_media"),
    ("mosaic_censoring", "censored"),
    ("bar_censor", "censored"),
]

SEED_NEAR_SYNONYMS: list[tuple[str, str, str]] = [
    ("white_hair", "silver_hair", "hair_color_pale"),
    ("silver_hair", "grey_hair", "hair_color_pale"),
    ("blue_hair", "aqua_hair", "hair_color_blue"),
    ("blue_eyes", "aqua_eyes", "eye_color_blue"),
    ("smile", "light_smile", "expression_smile"),
    ("smile", "grin", "expression_smile"),
    ("blush", "light_blush", "expression_blush"),
    ("blush", "embarrassed", "expression_blush"),
    ("crying", "tears", "expression_cry"),
    ("hairclip", "hairpin", "accessory_hair"),
    ("hairband", "headband", "accessory_hair"),
    ("choker", "collar", "accessory_neck"),
    ("bowtie", "neck_ribbon", "accessory_neck"),
    ("monochrome", "greyscale", "style_monochrome"),
    ("sketch", "rough_sketch", "style_sketch"),
    ("painterly", "impasto", "style_painterly"),
    ("cel_shading", "anime_coloring", "style_cel"),
    ("flat_color", "cel_shading", "style_flat"),
    ("no_lineart", "painterly", "style_lineless"),
    ("backlighting", "rim_lighting", "lighting_back"),
    ("sunlight", "dappled_sunlight", "lighting_sun"),
    ("simple_background", "white_background", "bg_simple"),
    ("portrait", "close-up", "framing_close"),
    ("from_side", "profile", "view_side"),
    ("depth_of_field", "blurry_background", "camera_dof"),
    ("miniskirt", "pleated_skirt", "clothing_skirt"),
    ("thighhighs", "kneehighs", "clothing_legwear"),
    ("jacket", "blazer", "clothing_outerwear"),
    ("signature", "artist_name", "meta_signature"),
    ("watermark", "web_address", "meta_watermark"),
]


def _seed_characters_spec() -> list[dict[str, Any]]:
    return [
        {
            "canonical_tag": "hatsune_miku",
            "base_character": "hatsune_miku",
            "copyright": "vocaloid",
            "looks": ["aqua_hair", "very_long_hair", "twintails", "aqua_eyes", "blunt_bangs"],
            "outfit": ["collared_shirt", "necktie", "pleated_skirt", "detached_sleeves", "black_thighhighs", "hair_ornament"],
            "core_tags": ["aqua_hair", "twintails", "aqua_eyes", "long_hair"],
            "other_names": ["初音未来", "初音ミク", "Miku Hatsune", "ミク", "初音"],
            "danbooru_count": 148000,
            "solo_count": 102000,
            "pixiv_tags": ["初音ミク", "VOCALOID", "初音未来"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/hatsune_miku",
        },
        {
            "canonical_tag": "hatsune_miku_(append)",
            "base_character": "hatsune_miku",
            "copyright": "vocaloid",
            "looks": ["aqua_hair", "very_long_hair", "twintails", "aqua_eyes"],
            "outfit": ["sleeveless", "detached_sleeves", "shorts", "thighhighs", "glowing"],
            "core_tags": ["aqua_hair", "twintails", "aqua_eyes", "detached_sleeves"],
            "other_names": ["初音未来 Append", "初音ミクAppend", "Append Miku"],
            "danbooru_count": 3200,
            "solo_count": 2500,
            "pixiv_tags": ["初音ミクAppend", "初音ミク"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/hatsune_miku_(append)",
        },
        {
            "canonical_tag": "racing_miku",
            "base_character": "hatsune_miku",
            "copyright": "vocaloid",
            "looks": ["aqua_hair", "long_hair", "twintails", "aqua_eyes"],
            "outfit": ["umbrella", "bodysuit", "boots", "gloves"],
            "core_tags": ["aqua_hair", "twintails", "aqua_eyes"],
            "other_names": ["赛车初音", "レーシングミク", "Racing Miku"],
            "danbooru_count": 4800,
            "solo_count": 4100,
            "pixiv_tags": ["レーシングミク", "初音ミク"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/racing_miku",
        },
        {
            "canonical_tag": "frieren",
            "base_character": "frieren",
            "copyright": "sousou_no_frieren",
            "looks": ["white_hair", "long_hair", "twintails", "green_eyes", "pointy_ears", "elf"],
            "outfit": ["white_dress", "capelet", "striped_shirt", "earrings", "black_pantyhose", "boots", "staff"],
            "core_tags": ["white_hair", "twintails", "green_eyes", "pointy_ears", "elf"],
            "other_names": ["芙莉莲", "葬送的芙莉莲", "フリーレン", "Frieren"],
            "danbooru_count": 28500,
            "solo_count": 17200,
            "pixiv_tags": ["フリーレン", "葬送のフリーレン", "芙莉莲"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/frieren",
        },
        {
            "canonical_tag": "fern_(sousou_no_frieren)",
            "base_character": "fern_(sousou_no_frieren)",
            "copyright": "sousou_no_frieren",
            "looks": ["purple_hair", "very_long_hair", "purple_eyes", "blunt_bangs"],
            "outfit": ["coat", "white_dress", "hair_ornament", "staff", "boots"],
            "core_tags": ["purple_hair", "long_hair", "purple_eyes"],
            "other_names": ["菲伦", "フェルン", "Fern"],
            "danbooru_count": 14600,
            "solo_count": 8400,
            "pixiv_tags": ["フェルン", "葬送のフリーレン"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/fern_(sousou_no_frieren)",
        },
        {
            "canonical_tag": "hoshino_(blue_archive)",
            "base_character": "hoshino_(blue_archive)",
            "copyright": "blue_archive",
            "looks": ["pink_hair", "long_hair", "ahoge", "heterochromia", "blue_eyes", "yellow_eyes", "halo"],
            "outfit": ["school_uniform", "white_shirt", "necktie", "pleated_skirt", "gloves", "gun"],
            "core_tags": ["pink_hair", "ahoge", "heterochromia", "halo"],
            "other_names": ["小鸟游星野", "星野", "小鳥遊ホシノ", "ホシノ", "Takanashi Hoshino"],
            "danbooru_count": 18200,
            "solo_count": 12400,
            "pixiv_tags": ["小鳥遊ホシノ", "ブルーアーカイブ", "蔚蓝档案"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/hoshino_(blue_archive)",
        },
        {
            "canonical_tag": "hoshino_(swimsuit)_(blue_archive)",
            "base_character": "hoshino_(blue_archive)",
            "copyright": "blue_archive",
            "looks": ["pink_hair", "long_hair", "ahoge", "heterochromia", "halo"],
            "outfit": ["swimsuit", "bikini", "hoodie", "barefoot"],
            "core_tags": ["pink_hair", "ahoge", "heterochromia", "halo", "swimsuit"],
            "other_names": ["泳装星野", "水着ホシノ", "小鳥遊ホシノ(水着)"],
            "danbooru_count": 5600,
            "solo_count": 4300,
            "pixiv_tags": ["小鳥遊ホシノ(水着)", "小鳥遊ホシノ", "ブルーアーカイブ"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/hoshino_(swimsuit)_(blue_archive)",
        },
        {
            "canonical_tag": "shiroko_(blue_archive)",
            "base_character": "shiroko_(blue_archive)",
            "copyright": "blue_archive",
            "looks": ["grey_hair", "short_hair", "wolf_ears", "aqua_eyes", "halo"],
            "outfit": ["school_uniform", "scarf", "blazer", "pleated_skirt", "gun"],
            "core_tags": ["grey_hair", "wolf_ears", "aqua_eyes", "halo"],
            "other_names": ["砂狼白子", "白子", "砂狼シロコ", "シロコ", "Sunaookami Shiroko"],
            "danbooru_count": 15400,
            "solo_count": 10800,
            "pixiv_tags": ["砂狼シロコ", "ブルーアーカイブ"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/shiroko_(blue_archive)",
        },
        {
            "canonical_tag": "furina_(genshin_impact)",
            "base_character": "furina_(genshin_impact)",
            "copyright": "genshin_impact",
            "looks": ["white_hair", "blue_hair", "short_hair", "ahoge", "heterochromia", "blue_eyes"],
            "outfit": ["hat", "jacket", "shorts", "white_gloves", "ascot", "high_heels"],
            "core_tags": ["white_hair", "ahoge", "blue_eyes", "heterochromia"],
            "other_names": ["芙宁娜", "フリーナ", "Furina", "水神"],
            "danbooru_count": 21000,
            "solo_count": 15200,
            "pixiv_tags": ["フリーナ", "原神", "芙宁娜"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/furina_(genshin_impact)",
        },
        {
            "canonical_tag": "raiden_shogun",
            "base_character": "raiden_shogun",
            "copyright": "genshin_impact",
            "looks": ["purple_hair", "very_long_hair", "single_braid", "purple_eyes", "mole_under_eye"],
            "outfit": ["kimono", "hair_ornament", "purple_thighhighs", "sword"],
            "core_tags": ["purple_hair", "single_braid", "purple_eyes", "mole_under_eye"],
            "other_names": ["雷电将军", "雷電将軍", "影", "Raiden Ei", "Baal"],
            "danbooru_count": 32000,
            "solo_count": 22500,
            "pixiv_tags": ["雷電将軍", "原神", "雷电将军"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/raiden_shogun",
        },
        {
            "canonical_tag": "hu_tao_(genshin_impact)",
            "base_character": "hu_tao_(genshin_impact)",
            "copyright": "genshin_impact",
            "looks": ["brown_hair", "long_hair", "twintails", "red_eyes", "symbol-shaped_pupils"],
            "outfit": ["hat", "coat", "shorts", "socks", "loafers"],
            "core_tags": ["brown_hair", "twintails", "red_eyes", "symbol-shaped_pupils"],
            "other_names": ["胡桃", "フータオ", "Hu Tao"],
            "danbooru_count": 34500,
            "solo_count": 24800,
            "pixiv_tags": ["胡桃(原神)", "原神", "胡桃"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/hu_tao_(genshin_impact)",
        },
        {
            "canonical_tag": "firefly_(honkai:_star_rail)",
            "base_character": "firefly_(honkai:_star_rail)",
            "copyright": "honkai:_star_rail",
            "looks": ["silver_hair", "long_hair", "purple_eyes", "pink_eyes"],
            "outfit": ["hairband", "jacket", "dress", "black_thighhighs", "boots"],
            "core_tags": ["silver_hair", "long_hair", "purple_eyes"],
            "other_names": ["流萤", "ホタル", "Firefly", "萨姆"],
            "danbooru_count": 12800,
            "solo_count": 9100,
            "pixiv_tags": ["ホタル(スターレイル)", "崩壊スターレイル", "流萤"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/firefly_(honkai:_star_rail)",
        },
        {
            "canonical_tag": "artoria_pendragon_(fate)",
            "base_character": "artoria_pendragon_(fate)",
            "copyright": "fate_(series)",
            "looks": ["blonde_hair", "green_eyes", "ahoge", "hair_bun"],
            "outfit": ["blue_dress", "armor", "hair_ribbon", "sword"],
            "core_tags": ["blonde_hair", "green_eyes", "ahoge"],
            "other_names": ["阿尔托莉雅", "呆毛王", "Saber", "アルトリア・ペンドラゴン", "セイバー"],
            "danbooru_count": 58000,
            "solo_count": 36000,
            "pixiv_tags": ["アルトリア・ペンドラゴン", "セイバー", "Fate"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/artoria_pendragon_(fate)",
        },
        {
            "canonical_tag": "gotoh_hitori",
            "base_character": "gotoh_hitori",
            "copyright": "bocchi_the_rock!",
            "looks": ["pink_hair", "long_hair", "aqua_eyes", "blue_eyes"],
            "outfit": ["hoodie", "pleated_skirt", "hair_ornament", "socks"],
            "core_tags": ["pink_hair", "long_hair", "aqua_eyes", "hair_ornament"],
            "other_names": ["后藤一里", "波奇酱", "後藤ひとり", "ぼっちちゃん", "Bocchi"],
            "danbooru_count": 26400,
            "solo_count": 17600,
            "pixiv_tags": ["後藤ひとり", "ぼっち・ざ・ろっく!"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/gotoh_hitori",
        },
        {
            "canonical_tag": "chihaya_anon",
            "base_character": "chihaya_anon",
            "copyright": "bang_dream!_it's_mygo!!!!!",
            "looks": ["pink_hair", "long_hair", "grey_eyes", "sidelocks"],
            "outfit": ["school_uniform", "blazer", "plaid_skirt", "neck_ribbon"],
            "core_tags": ["pink_hair", "long_hair", "grey_eyes"],
            "other_names": ["千早爱音", "爱音", "千早愛音", "Anon Chihaya", "あのん"],
            "danbooru_count": 4200,
            "solo_count": 2100,
            "pixiv_tags": ["千早愛音", "MyGO!!!!!", "BanG_Dream!"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/chihaya_anon",
        },
        {
            "canonical_tag": "takamatsu_tomori",
            "base_character": "takamatsu_tomori",
            "copyright": "bang_dream!_it's_mygo!!!!!",
            "looks": ["grey_hair", "short_hair", "brown_eyes"],
            "outfit": ["school_uniform", "cardigan", "plaid_skirt"],
            "core_tags": ["grey_hair", "short_hair", "brown_eyes"],
            "other_names": ["高松灯", "高松燈", "Tomori Takamatsu", "ともり"],
            "danbooru_count": 2600,
            "solo_count": 1200,
            "pixiv_tags": ["高松燈", "MyGO!!!!!"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/takamatsu_tomori",
        },
        {
            "canonical_tag": "hakurei_reimu",
            "base_character": "hakurei_reimu",
            "copyright": "touhou",
            "looks": ["black_hair", "brown_hair", "long_hair", "red_eyes", "brown_eyes"],
            "outfit": ["miko", "hair_ribbon", "detached_sleeves", "skirt"],
            "core_tags": ["hair_ribbon", "miko", "detached_sleeves"],
            "other_names": ["博丽灵梦", "灵梦", "博麗霊夢", "Reimu Hakurei"],
            "danbooru_count": 118000,
            "solo_count": 62000,
            "pixiv_tags": ["博麗霊夢", "東方Project"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/hakurei_reimu",
        },
        {
            "canonical_tag": "rem_(re:zero)",
            "base_character": "rem_(re:zero)",
            "copyright": "re:zero_kara_hajimeru_isekai_seikatsu",
            "looks": ["blue_hair", "short_hair", "hair_over_one_eye", "blue_eyes"],
            "outfit": ["maid", "maid_headdress", "hair_ornament", "white_thighhighs"],
            "core_tags": ["blue_hair", "short_hair", "hair_over_one_eye", "blue_eyes"],
            "other_names": ["雷姆", "蕾姆", "レム", "Rem"],
            "danbooru_count": 46000,
            "solo_count": 31000,
            "pixiv_tags": ["レム(リゼロ)", "Re:ゼロから始める異世界生活"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/rem_(re:zero)",
        },
        {
            "canonical_tag": "asuka_langley_soryu",
            "base_character": "asuka_langley_soryu",
            "copyright": "neon_genesis_evangelion",
            "looks": ["orange_hair", "red_hair", "long_hair", "blue_eyes"],
            "outfit": ["hair_ornament", "school_uniform", "plugsuit"],
            "core_tags": ["orange_hair", "long_hair", "blue_eyes", "hair_ornament"],
            "other_names": ["明日香", "惣流・明日香・兰格雷", "惣流・アスカ・ラングレー", "Asuka"],
            "danbooru_count": 29000,
            "solo_count": 18500,
            "pixiv_tags": ["惣流・アスカ・ラングレー", "エヴァンゲリオン"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/asuka_langley_soryu",
        },
        {
            "canonical_tag": "nagasaki_soyo",
            "base_character": "nagasaki_soyo",
            "copyright": "bang_dream!_it's_mygo!!!!!",
            "looks": ["brown_hair", "long_hair", "blue_eyes"],
            "outfit": ["school_uniform", "dress", "cardigan"],
            "core_tags": ["brown_hair", "long_hair", "blue_eyes"],
            "other_names": ["长崎爽世", "素世", "長崎そよ", "Soyo Nagasaki"],
            "danbooru_count": 340,
            "solo_count": 160,
            "pixiv_tags": ["長崎そよ", "MyGO!!!!!"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/nagasaki_soyo",
        },
    ]


def _seed_artists_spec() -> list[dict[str, Any]]:
    return [
        {
            "canonical_tag": "cutesexyrobutts",
            "other_names": ["CSR", "cutesexyrobutts"],
            "danbooru_count": 2150,
            "e621_count": 480,
            "is_banned": False,
            "pixiv_tags": ["cutesexyrobutts"],
            "urls": ["https://twitter.com/cutesexyrobutts"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/cutesexyrobutts",
        },
        {
            "canonical_tag": "ask_(askzy)",
            "other_names": ["ASK", "askzy", "阿斯克"],
            "danbooru_count": 1240,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["ASK", "askzy"],
            "urls": ["https://www.pixiv.net/users/1980643", "https://twitter.com/askziye"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/ask_(askzy)",
        },
        {
            "canonical_tag": "mika_pikazo",
            "other_names": ["Mika Pikazo", "ミカピカゾ"],
            "danbooru_count": 1420,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["MikaPikazo"],
            "urls": ["https://www.pixiv.net/users/1039353", "https://twitter.com/MikaPikaZo"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/mika_pikazo",
        },
        {
            "canonical_tag": "wlop",
            "other_names": ["WLOP", "王凌", "鬼刀"],
            "danbooru_count": 980,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["wlop"],
            "urls": ["https://www.pixiv.net/users/2188232"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/wlop",
        },
        {
            "canonical_tag": "kantoku",
            "other_names": ["监督", "カントク", "5年目の放課後"],
            "danbooru_count": 3450,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["カントク"],
            "urls": ["https://www.pixiv.net/users/1565632"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/kantoku",
        },
        {
            "canonical_tag": "rella",
            "other_names": ["Rella", "瑞拉"],
            "danbooru_count": 820,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["Rella"],
            "urls": ["https://www.pixiv.net/users/163536", "https://twitter.com/Rellakinoko"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/rella",
        },
        {
            "canonical_tag": "hiten_(hitenkei)",
            "other_names": ["Hiten", "HitenKei"],
            "danbooru_count": 760,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["Hiten"],
            "urls": ["https://www.pixiv.net/users/490219"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/hiten_(hitenkei)",
        },
        {
            "canonical_tag": "lm7_(op-center)",
            "other_names": ["LM7", "op-center"],
            "danbooru_count": 640,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["LM7"],
            "urls": ["https://www.pixiv.net/users/420928"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/lm7_(op-center)",
        },
        {
            "canonical_tag": "liduke",
            "other_names": ["唯@W", "理查德", "リヅケ"],
            "danbooru_count": 510,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["liduke"],
            "urls": ["https://www.pixiv.net/users/1122006"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/liduke",
        },
        {
            "canonical_tag": "loundraw",
            "other_names": ["loundraw", "ラウンドロー"],
            "danbooru_count": 430,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["loundraw"],
            "urls": ["https://www.pixiv.net/users/772547"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/loundraw",
        },
        {
            "canonical_tag": "mochizuki_kei",
            "other_names": ["望月けい", "望月圭"],
            "danbooru_count": 890,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["望月けい"],
            "urls": ["https://www.pixiv.net/users/1193008", "https://twitter.com/key_999"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/mochizuki_kei",
        },
        {
            "canonical_tag": "redjuice",
            "other_names": ["redjuice", "しる", "レッドジュース"],
            "danbooru_count": 690,
            "e621_count": 0,
            "is_banned": False,
            "pixiv_tags": ["redjuice"],
            "urls": ["https://www.pixiv.net/users/3446"],
            "wiki_url": "https://danbooru.donmai.us/wiki_pages/redjuice",
        },
    ]


# ---------------------------------------------------------------------------
# In-memory accumulator & multi-source merger
# ---------------------------------------------------------------------------

class PackBuilder:
    def __init__(self) -> None:
        self.tags: dict[str, dict[str, Any]] = {}
        self.aliases: dict[str, str] = {}
        self.implications: set[tuple[str, str]] = set()
        self.near_synonyms: dict[tuple[str, str], str] = {}
        self.characters: dict[str, dict[str, Any]] = {}
        self.artists: dict[str, dict[str, Any]] = {}
        self.sources: list[dict[str, Any]] = []
        self.input_hashes: dict[str, str] = {}

    def upsert_tag(
        self,
        canonical_tag: str,
        *,
        danbooru_category: str = "general",
        lora_slot: str = "",
        category_l1: str = "",
        category_l2: str = "",
        parent_tag: str = "",
        post_count: int = 0,
        other_names: Iterable[str] = (),
        image_action_hint: str = "",
        deprecated: bool = False,
    ) -> None:
        tag = normalize_tag(canonical_tag)
        if not tag:
            return
        cat = normalize_category(danbooru_category, "general")
        slot = lora_slot if lora_slot in LORA_SLOT_SET else classify_lora_slot(tag, cat, category_l1, category_l2)
        hint = image_action_hint or infer_image_action_hint(tag)
        existing = self.tags.get(tag)
        if existing is None:
            self.tags[tag] = {
                "canonical_tag": tag,
                "danbooru_category": cat,
                "lora_slot": slot,
                "category_l1": category_l1.strip(),
                "category_l2": category_l2.strip(),
                "parent_tag": normalize_tag(parent_tag),
                "post_count": max(0, post_count),
                "other_names": merge_unique([], other_names),
                "image_action_hint": hint,
                "deprecated": 1 if deprecated else 0,
            }
            return

        # Merge richer metadata without losing curated overrides.
        if existing["danbooru_category"] == "general" and cat != "general":
            existing["danbooru_category"] = cat
        if category_l1.strip() and not existing["category_l1"]:
            existing["category_l1"] = category_l1.strip()
        if category_l2.strip() and not existing["category_l2"]:
            existing["category_l2"] = category_l2.strip()
        if normalize_tag(parent_tag) and not existing["parent_tag"]:
            existing["parent_tag"] = normalize_tag(parent_tag)
        if post_count > existing["post_count"]:
            existing["post_count"] = post_count
        existing["other_names"] = merge_unique(existing["other_names"], other_names)
        if hint and not existing["image_action_hint"]:
            existing["image_action_hint"] = hint
        if deprecated:
            existing["deprecated"] = 1
        # Re-evaluate slot if tag is in critical overrides or category/l1 improved.
        if tag in CRITICAL_SLOT_OVERRIDES:
            existing["lora_slot"] = CRITICAL_SLOT_OVERRIDES[tag]
        elif lora_slot in LORA_SLOT_SET:
            existing["lora_slot"] = lora_slot
        elif category_l1.strip() or category_l2.strip():
            existing["lora_slot"] = classify_lora_slot(
                tag,
                existing["danbooru_category"],
                existing["category_l1"],
                existing["category_l2"],
            )

    def add_alias(self, alias: str, canonical_tag: str) -> None:
        a = normalize_tag(alias)
        c = normalize_tag(canonical_tag)
        if a and c and a != c:
            self.aliases[a] = c

    def add_implication(self, antecedent: str, consequent: str) -> None:
        a = normalize_tag(antecedent)
        c = normalize_tag(consequent)
        if a and c and a != c:
            self.implications.add((a, c))

    def add_near_synonym(self, tag_a: str, tag_b: str, relation_group: str = "") -> None:
        a = normalize_tag(tag_a)
        b = normalize_tag(tag_b)
        if not a or not b or a == b:
            return
        if a > b:
            a, b = b, a
        key = (a, b)
        if key not in self.near_synonyms or (relation_group and not self.near_synonyms[key]):
            self.near_synonyms[key] = relation_group.strip()

    def upsert_character(
        self,
        canonical_tag: str,
        *,
        base_character: str = "",
        copyright_tag: str = "",
        looks: Iterable[str] = (),
        outfit: Iterable[str] = (),
        core_tags: Iterable[str] = (),
        other_names: Iterable[str] = (),
        danbooru_count: int = 0,
        solo_count: int = 0,
        pixiv_tags: Iterable[str] = (),
        wiki_url: str = "",
    ) -> None:
        tag = normalize_tag(canonical_tag)
        if not tag:
            return
        base = normalize_tag(base_character) or tag
        cpr = normalize_tag(copyright_tag)
        looks_clean = [normalize_tag(x) for x in looks if normalize_tag(x)]
        outfit_clean = [normalize_tag(x) for x in outfit if normalize_tag(x)]
        core_clean = [normalize_tag(x) for x in core_tags if normalize_tag(x)]
        existing = self.characters.get(tag)
        if existing is None:
            self.characters[tag] = {
                "canonical_tag": tag,
                "base_character": base,
                "copyright": cpr,
                "looks": merge_unique([], looks_clean),
                "outfit": merge_unique([], outfit_clean),
                "core_tags": merge_unique([], core_clean),
                "other_names": merge_unique([], other_names),
                "danbooru_count": max(0, danbooru_count),
                "solo_count": max(0, solo_count),
                "pixiv_tags": merge_unique([], pixiv_tags),
                "wiki_url": wiki_url.strip(),
            }
        else:
            if normalize_tag(base_character) and (existing["base_character"] == tag or not existing["base_character"]):
                existing["base_character"] = normalize_tag(base_character)
            if cpr and not existing["copyright"]:
                existing["copyright"] = cpr
            existing["looks"] = merge_unique(existing["looks"], looks_clean)
            existing["outfit"] = merge_unique(existing["outfit"], outfit_clean)
            existing["core_tags"] = merge_unique(existing["core_tags"], core_clean)
            existing["other_names"] = merge_unique(existing["other_names"], other_names)
            if danbooru_count > existing["danbooru_count"]:
                existing["danbooru_count"] = danbooru_count
            if solo_count > existing["solo_count"]:
                existing["solo_count"] = solo_count
            existing["pixiv_tags"] = merge_unique(existing["pixiv_tags"], pixiv_tags)
            if wiki_url.strip() and not existing["wiki_url"]:
                existing["wiki_url"] = wiki_url.strip()

    def upsert_artist(
        self,
        canonical_tag: str,
        *,
        other_names: Iterable[str] = (),
        danbooru_count: int = 0,
        e621_count: int = 0,
        is_banned: bool = False,
        pixiv_tags: Iterable[str] = (),
        urls: Iterable[str] = (),
        wiki_url: str = "",
    ) -> None:
        tag = normalize_tag(canonical_tag)
        if not tag:
            return
        existing = self.artists.get(tag)
        if existing is None:
            self.artists[tag] = {
                "canonical_tag": tag,
                "other_names": merge_unique([], other_names),
                "danbooru_count": max(0, danbooru_count),
                "e621_count": max(0, e621_count),
                "is_banned": 1 if is_banned else 0,
                "pixiv_tags": merge_unique([], pixiv_tags),
                "urls": merge_unique([], urls, lower_dedupe=False),
                "wiki_url": wiki_url.strip(),
            }
        else:
            existing["other_names"] = merge_unique(existing["other_names"], other_names)
            if danbooru_count > existing["danbooru_count"]:
                existing["danbooru_count"] = danbooru_count
            if e621_count > existing["e621_count"]:
                existing["e621_count"] = e621_count
            if is_banned:
                existing["is_banned"] = 1
            existing["pixiv_tags"] = merge_unique(existing["pixiv_tags"], pixiv_tags)
            existing["urls"] = merge_unique(existing["urls"], urls, lower_dedupe=False)
            if wiki_url.strip() and not existing["wiki_url"]:
                existing["wiki_url"] = wiki_url.strip()

    def load_seed_minimal(self) -> None:
        for (
            c_tag,
            category,
            slot,
            l1,
            l2,
            parent,
            count,
            names,
            hint,
            deprecated,
        ) in _seed_tags_spec():
            self.upsert_tag(
                c_tag,
                danbooru_category=category,
                lora_slot=slot,
                category_l1=l1,
                category_l2=l2,
                parent_tag=parent,
                post_count=count,
                other_names=names,
                image_action_hint=hint,
                deprecated=bool(deprecated),
            )
        for alias, target in SEED_ALIASES:
            self.add_alias(alias, target)
        for ant, cons in SEED_IMPLICATIONS:
            self.add_implication(ant, cons)
        for tag_a, tag_b, group in SEED_NEAR_SYNONYMS:
            self.add_near_synonym(tag_a, tag_b, group)
        for char in _seed_characters_spec():
            self.upsert_character(
                char["canonical_tag"],
                base_character=char["base_character"],
                copyright_tag=char["copyright"],
                looks=char["looks"],
                outfit=char["outfit"],
                core_tags=char["core_tags"],
                other_names=char["other_names"],
                danbooru_count=char["danbooru_count"],
                solo_count=char["solo_count"],
                pixiv_tags=char["pixiv_tags"],
                wiki_url=char["wiki_url"],
            )
            self.upsert_tag(
                char["canonical_tag"],
                danbooru_category="character",
                lora_slot="identity_permanent",
                post_count=char["danbooru_count"],
                other_names=char["other_names"],
            )
        for artist in _seed_artists_spec():
            self.upsert_artist(
                artist["canonical_tag"],
                other_names=artist["other_names"],
                danbooru_count=artist["danbooru_count"],
                e621_count=artist["e621_count"],
                is_banned=artist["is_banned"],
                pixiv_tags=artist["pixiv_tags"],
                urls=artist["urls"],
                wiki_url=artist["wiki_url"],
            )
            self.upsert_tag(
                artist["canonical_tag"],
                danbooru_category="artist",
                lora_slot="style_medium",
                post_count=artist["danbooru_count"],
                other_names=artist["other_names"],
            )
        self.sources.append(
            {
                "name": "ldos-seed-minimal",
                "kind": "curated_baseline",
                "description": "Curated strong-Booru (NoobAI-XL / Illustrious-XL / Animagine-XL) baseline pack",
            }
        )

    def _record_file(self, path: Path, root: Path, kind: str) -> None:
        digest = hashlib.sha256()
        with path.open("rb") as fh:
            for chunk in iter(lambda: fh.read(1 << 20), b""):
                digest.update(chunk)
        rel = path.relative_to(root).as_posix()
        sha = digest.hexdigest()
        self.input_hashes[rel] = sha
        self.sources.append({"name": rel, "kind": kind, "sha256": sha})

    def load_source_dir(self, source_dir: Path) -> None:
        if not source_dir.is_dir():
            raise FileNotFoundError(f"source directory not found: {source_dir}")
        files = sorted(
            p for p in source_dir.rglob("*") if p.is_file() and p.suffix.lower() in {".csv", ".json", ".jsonl"}
        )
        # Process general & core datasets before cross-site & variant overlays
        # so base records exist before enrichment.
        ordered = sorted(files, key=lambda p: (self._classify_source_priority(p), p.as_posix()))
        for path in ordered:
            kind = self._ingest_file(path, source_dir)
            if kind:
                self._record_file(path, source_dir, kind)

        # Propagate shared base_character aliases onto variants when helpful.
        for char in self.characters.values():
            base = char["base_character"]
            if base and base != char["canonical_tag"] and base in self.characters:
                parent = self.characters[base]
                if not char["copyright"] and parent["copyright"]:
                    char["copyright"] = parent["copyright"]

    @staticmethod
    def _classify_source_priority(path: Path) -> int:
        name = path.name.lower()
        rel = path.as_posix().lower()
        if "general" in name or ("danbooru" in rel and name in {"tags.csv", "tags.json"}):
            return 10
        if "danbooru_character" in name and "appearance" not in name:
            return 20
        if "character_appearance" in name:
            return 25
        if "danbooru_artist" in name:
            return 30
        if "e621" in name:
            return 35
        if "alias" in name:
            return 40
        if "implication" in name:
            return 45
        if "synonym" in name:
            return 50
        if "pixiv" in rel or "site_tags" in name or "cross" in name:
            return 60
        return 70

    def _iter_rows(self, path: Path) -> Iterable[dict[str, Any]]:
        suffix = path.suffix.lower()
        if suffix == ".csv":
            with path.open("r", encoding="utf-8-sig", newline="") as fh:
                reader = csv.DictReader(fh)
                for row in reader:
                    if not row:
                        continue
                    yield {(k or "").strip().lower(): v for k, v in row.items()}
            return
        if suffix == ".jsonl":
            with path.open("r", encoding="utf-8-sig") as fh:
                for line in fh:
                    line = line.strip()
                    if not line:
                        continue
                    obj = json.loads(line)
                    if isinstance(obj, dict):
                        yield {str(k).strip().lower(): v for k, v in obj.items()}
            return
        with path.open("r", encoding="utf-8-sig") as fh:
            payload = json.load(fh)
        if isinstance(payload, list):
            for obj in payload:
                if isinstance(obj, dict):
                    yield {str(k).strip().lower(): v for k, v in obj.items()}
        elif isinstance(payload, dict):
            # Support dict-of-mappings like {"hatsune_miku": ["初音ミク"]} or {"items": [...]}
            if isinstance(payload.get("items"), list):
                for obj in payload["items"]:
                    if isinstance(obj, dict):
                        yield {str(k).strip().lower(): v for k, v in obj.items()}
            else:
                for key, value in payload.items():
                    if isinstance(value, dict):
                        row = {str(k).strip().lower(): v for k, v in value.items()}
                        row.setdefault("tag", key)
                        yield row
                    elif isinstance(value, list):
                        yield {"danbooru_tag": key, "pixiv_tags": value}

    def _ingest_file(self, path: Path, root: Path) -> str:
        rel = path.relative_to(root).as_posix().lower()
        name = path.name.lower()

        if "alias" in name:
            for row in self._iter_rows(path):
                status = str(row.get("status", "active")).strip().lower()
                if status and status not in {"active", "approved", "1", "true"}:
                    continue
                alias = row.get("alias") or row.get("antecedent_name") or row.get("alias_name")
                target = row.get("canonical_tag") or row.get("consequent_name") or row.get("target") or row.get("tag")
                if alias and target:
                    self.add_alias(str(alias), str(target))
            return "danbooru_tag_aliases"

        if "implication" in name:
            for row in self._iter_rows(path):
                status = str(row.get("status", "active")).strip().lower()
                if status and status not in {"active", "approved", "1", "true"}:
                    continue
                ant = row.get("antecedent") or row.get("antecedent_name") or row.get("tag")
                cons = row.get("consequent") or row.get("consequent_name") or row.get("implies")
                if ant and cons:
                    self.add_implication(str(ant), str(cons))
            return "danbooru_tag_implications"

        if "synonym" in name:
            for row in self._iter_rows(path):
                if row.get("tag_a") and row.get("tag_b"):
                    self.add_near_synonym(
                        str(row["tag_a"]),
                        str(row["tag_b"]),
                        str(row.get("relation_group") or row.get("group") or ""),
                    )
                else:
                    primary = row.get("tag") or row.get("source") or row.get("name")
                    others = split_list(
                        row.get("near_synonyms") or row.get("synonyms") or row.get("related") or row.get("target"),
                        normalize_tags=True,
                    )
                    group = str(row.get("relation_group") or row.get("group") or normalize_tag(primary))
                    if primary:
                        for other in others:
                            self.add_near_synonym(str(primary), other, group)
            return "storyaura_near_synonym"

        if "character_appearance" in name:
            for row in self._iter_rows(path):
                tag = row.get("canonical_tag") or row.get("name") or row.get("character") or row.get("tag")
                if not tag:
                    continue
                looks = split_list(row.get("looks"), normalize_tags=True)
                outfit = split_list(row.get("outfit"), normalize_tags=True)
                aliases = split_list(row.get("alias") or row.get("other_names"))
                self.upsert_character(
                    str(tag),
                    base_character=str(row.get("base_character") or ""),
                    copyright_tag=str(row.get("series") or row.get("copyright") or ""),
                    looks=looks,
                    outfit=outfit,
                    other_names=aliases,
                )
                self.upsert_tag(
                    str(tag),
                    danbooru_category="character",
                    lora_slot="identity_permanent",
                    other_names=aliases,
                )
            return "storyaura_character_appearance"

        if "e621" in name and "artist" in name:
            for row in self._iter_rows(path):
                tag = row.get("artist") or row.get("canonical_tag") or row.get("tag") or row.get("name") or row.get("trigger")
                if not tag:
                    continue
                tag_str = str(tag).removeprefix("artist:")
                self.upsert_artist(
                    tag_str,
                    other_names=split_list(row.get("other_names") or row.get("alias")),
                    e621_count=parse_int(row.get("e621_count") or row.get("count") or row.get("post_count")),
                    is_banned=parse_bool(row.get("is_banned")),
                    urls=split_list(row.get("urls")),
                    wiki_url=str(row.get("wiki_url") or row.get("url") or ""),
                )
            return "noob_wiki_e621_artist"

        if "e621" in name and "character" in name:
            for row in self._iter_rows(path):
                tag = row.get("character") or row.get("canonical_tag") or row.get("tag") or row.get("name")
                if not tag:
                    continue
                self.upsert_character(
                    str(tag),
                    copyright_tag=str(row.get("copyright") or row.get("series") or ""),
                    core_tags=split_list(row.get("core_tags"), normalize_tags=True),
                    other_names=split_list(row.get("other_names") or row.get("alias")),
                    danbooru_count=parse_int(row.get("count") or row.get("post_count")),
                    solo_count=parse_int(row.get("solo_count")),
                    wiki_url=str(row.get("wiki_url") or row.get("url") or ""),
                )
            return "noob_wiki_e621_character"

        if "artist" in name:
            for row in self._iter_rows(path):
                tag = row.get("artist") or row.get("canonical_tag") or row.get("tag") or row.get("name") or row.get("trigger")
                if not tag:
                    continue
                tag_str = str(tag).removeprefix("artist:")
                count = parse_int(row.get("danbooru_count") or row.get("count") or row.get("post_count"))
                e621 = parse_int(row.get("e621_count"))
                other_names = split_list(row.get("other_names") or row.get("alias"))
                self.upsert_artist(
                    tag_str,
                    other_names=other_names,
                    danbooru_count=count,
                    e621_count=e621,
                    is_banned=parse_bool(row.get("is_banned") or row.get("banned")),
                    pixiv_tags=split_list(row.get("pixiv_tags")),
                    urls=split_list(row.get("urls")),
                    wiki_url=str(row.get("wiki_url") or row.get("url") or ""),
                )
                self.upsert_tag(
                    tag_str,
                    danbooru_category="artist",
                    lora_slot="style_medium",
                    post_count=count,
                    other_names=other_names,
                )
            return "noob_wiki_danbooru_artist"

        if "character" in name:
            for row in self._iter_rows(path):
                tag = row.get("character") or row.get("canonical_tag") or row.get("tag") or row.get("name") or row.get("trigger")
                if not tag:
                    continue
                count = parse_int(row.get("danbooru_count") or row.get("count") or row.get("post_count"))
                solo = parse_int(row.get("solo_count"))
                other_names = split_list(row.get("other_names") or row.get("alias"))
                self.upsert_character(
                    str(tag),
                    base_character=str(row.get("base_character") or ""),
                    copyright_tag=str(row.get("copyright") or row.get("series") or ""),
                    looks=split_list(row.get("looks"), normalize_tags=True),
                    outfit=split_list(row.get("outfit"), normalize_tags=True),
                    core_tags=split_list(row.get("core_tags"), normalize_tags=True),
                    other_names=other_names,
                    danbooru_count=count,
                    solo_count=solo,
                    pixiv_tags=split_list(row.get("pixiv_tags")),
                    wiki_url=str(row.get("wiki_url") or row.get("url") or ""),
                )
                self.upsert_tag(
                    str(tag),
                    danbooru_category="character",
                    lora_slot="identity_permanent",
                    post_count=count,
                    other_names=other_names,
                )
            return "noob_wiki_danbooru_character"

        if "pixiv" in rel or "site_tags" in name or "cross" in name:
            # Cross-site Danbooru <-> Pixiv mapping
            for row in self._iter_rows(path):
                dan_tag = normalize_tag(row.get("danbooru_tag") or row.get("danbooru") or row.get("tag") or row.get("name"))
                pixiv_tags = split_list(row.get("pixiv_tags") or row.get("pixiv_tag") or row.get("pixiv"))
                if not dan_tag or not pixiv_tags:
                    continue
                entity_kind = str(row.get("kind") or row.get("category") or "").strip().lower()
                if dan_tag in self.characters or entity_kind in {"character", "4"}:
                    self.upsert_character(dan_tag, pixiv_tags=pixiv_tags, other_names=pixiv_tags)
                if dan_tag in self.artists or entity_kind in {"artist", "1"}:
                    self.upsert_artist(dan_tag, pixiv_tags=pixiv_tags, other_names=pixiv_tags)
                if dan_tag in self.tags:
                    self.upsert_tag(dan_tag, other_names=pixiv_tags)
            return "deepghs_site_tags_pixiv"

        # Default: StoryAura general CSV or deepghs danbooru/tags.csv
        ingested_any = False
        for row in self._iter_rows(path):
            tag = row.get("tag") or row.get("canonical_tag") or row.get("name")
            if not tag:
                continue
            ingested_any = True
            cat = normalize_category(row.get("category") or row.get("danbooru_category"), "general")
            l1 = str(row.get("category_l1") or "")
            l2 = str(row.get("category_l2") or "")
            parent = str(row.get("parent_tag") or "")
            count = parse_int(row.get("post_count") or row.get("count"))
            other_names = split_list(row.get("other_names") or row.get("alias"))
            deprecated = parse_bool(row.get("is_deprecated") or row.get("deprecated"))
            explicit_slot = str(row.get("lora_slot") or "").strip()
            self.upsert_tag(
                str(tag),
                danbooru_category=cat,
                lora_slot=explicit_slot,
                category_l1=l1,
                category_l2=l2,
                parent_tag=parent,
                post_count=count,
                other_names=other_names,
                deprecated=deprecated,
            )
            if cat == "character" and normalize_tag(tag) in self.characters:
                self.upsert_character(str(tag), danbooru_count=count, other_names=other_names)
            elif cat == "artist" and normalize_tag(tag) in self.artists:
                self.upsert_artist(str(tag), danbooru_count=count, other_names=other_names)
        return "storyaura_general_or_site_tags" if ingested_any else ""

    def compile_sqlite(
        self,
        output_path: Path,
        *,
        pack_version: str,
        built_at: str,
    ) -> dict[str, Any]:
        raw_path = Path(os.path.abspath(os.fspath(output_path)))
        _refuse_symlink_path(raw_path)
        raw_path.parent.mkdir(parents=True, exist_ok=True)
        output_path = raw_path

        fd, tmp_name = tempfile.mkstemp(prefix=".knowledge-pack-", suffix=".tmp", dir=str(output_path.parent))
        os.close(fd)
        tmp_path = Path(tmp_name)
        try:
            conn = sqlite3.connect(str(tmp_path))
            try:
                conn.executescript(SCHEMA_SQL)

                tag_rows = []
                for key in sorted(self.tags):
                    t = self.tags[key]
                    tag_rows.append(
                        (
                            t["canonical_tag"],
                            t["danbooru_category"],
                            t["lora_slot"],
                            t["category_l1"],
                            t["category_l2"],
                            t["parent_tag"],
                            t["post_count"],
                            json.dumps(t["other_names"], ensure_ascii=False),
                            t["image_action_hint"],
                            t["deprecated"],
                        )
                    )
                conn.executemany(
                    """
                    INSERT INTO tags (
                        canonical_tag, danbooru_category, lora_slot,
                        category_l1, category_l2, parent_tag, post_count,
                        other_names_json, image_action_hint, deprecated
                    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    tag_rows,
                )

                alias_rows = sorted(self.aliases.items())
                conn.executemany("INSERT INTO tag_aliases (alias, canonical_tag) VALUES (?, ?)", alias_rows)

                imp_rows = sorted(self.implications)
                conn.executemany("INSERT INTO tag_implications (antecedent, consequent) VALUES (?, ?)", imp_rows)

                syn_rows = [(a, b, grp) for (a, b), grp in sorted(self.near_synonyms.items())]
                conn.executemany(
                    "INSERT INTO tag_near_synonyms (tag_a, tag_b, relation_group) VALUES (?, ?, ?)",
                    syn_rows,
                )

                char_rows = []
                fts_rows = []
                for key in sorted(self.characters):
                    c = self.characters[key]
                    tier = compute_base_prior_tier("character", c["danbooru_count"])
                    char_rows.append(
                        (
                            c["canonical_tag"],
                            c["base_character"],
                            c["copyright"],
                            json.dumps(c["looks"], ensure_ascii=False),
                            json.dumps(c["outfit"], ensure_ascii=False),
                            json.dumps(c["core_tags"], ensure_ascii=False),
                            json.dumps(c["other_names"], ensure_ascii=False),
                            c["danbooru_count"],
                            c["solo_count"],
                            tier,
                            json.dumps(c["pixiv_tags"], ensure_ascii=False),
                            c["wiki_url"],
                        )
                    )
                    fts_other = " ".join(
                        merge_unique(
                            [c["canonical_tag"].replace("_", " "), c["base_character"].replace("_", " "), c["copyright"].replace("_", " ")],
                            list(c["other_names"]) + list(c["pixiv_tags"]),
                        )
                    )
                    fts_rows.append(("character", c["canonical_tag"], c["base_character"], c["copyright"], fts_other))

                conn.executemany(
                    """
                    INSERT INTO characters (
                        canonical_tag, base_character, copyright,
                        looks_json, outfit_json, core_tags_json, other_names_json,
                        danbooru_count, solo_count, base_prior_tier,
                        pixiv_tags_json, wiki_url
                    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    char_rows,
                )

                artist_rows = []
                for key in sorted(self.artists):
                    a = self.artists[key]
                    tier = compute_base_prior_tier("artist", a["danbooru_count"], a["e621_count"])
                    artist_rows.append(
                        (
                            a["canonical_tag"],
                            json.dumps(a["other_names"], ensure_ascii=False),
                            a["danbooru_count"],
                            a["e621_count"],
                            tier,
                            a["is_banned"],
                            json.dumps(a["pixiv_tags"], ensure_ascii=False),
                            json.dumps(a["urls"], ensure_ascii=False),
                            a["wiki_url"],
                        )
                    )
                    fts_other = " ".join(
                        merge_unique(
                            [a["canonical_tag"].replace("_", " ")],
                            list(a["other_names"]) + list(a["pixiv_tags"]),
                        )
                    )
                    fts_rows.append(("artist", a["canonical_tag"], "", "", fts_other))

                conn.executemany(
                    """
                    INSERT INTO artists (
                        canonical_tag, other_names_json, danbooru_count, e621_count,
                        base_prior_tier, is_banned, pixiv_tags_json, urls_json, wiki_url
                    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    artist_rows,
                )

                conn.executemany(
                    """
                    INSERT INTO entity_fts (
                        entity_kind, canonical_tag, base_character, copyright, other_names
                    ) VALUES (?, ?, ?, ?, ?)
                    """,
                    fts_rows,
                )

                table_hashes = {
                    "tags": _hash_rows(tag_rows),
                    "tag_aliases": _hash_rows(alias_rows),
                    "tag_implications": _hash_rows(imp_rows),
                    "tag_near_synonyms": _hash_rows(syn_rows),
                    "characters": _hash_rows(char_rows),
                    "artists": _hash_rows(artist_rows),
                }
                manifest = {
                    "inputs": dict(sorted(self.input_hashes.items())),
                    "tables": table_hashes,
                }
                conn.execute(
                    """
                    INSERT INTO pack_meta (
                        id, schema_version, pack_version, built_at, sources_json, sha256_manifest
                    ) VALUES (1, ?, ?, ?, ?, ?)
                    """,
                    (
                        SCHEMA_VERSION,
                        pack_version,
                        built_at,
                        json.dumps(self.sources, ensure_ascii=False),
                        json.dumps(manifest, ensure_ascii=False, sort_keys=True),
                    ),
                )
                conn.execute("INSERT INTO entity_fts(entity_fts) VALUES('optimize')")
                conn.execute("ANALYZE")
                conn.commit()
                conn.isolation_level = None
                conn.execute("PRAGMA journal_mode=DELETE")
                conn.execute("VACUUM")
                check = conn.execute("PRAGMA quick_check").fetchone()
                if not check or check[0] != "ok":
                    raise RuntimeError(f"SQLite quick_check failed: {check}")
            finally:
                conn.close()

            os.replace(tmp_path, output_path)
            pack_sha = _file_sha256(output_path)
            return {
                "output": str(output_path),
                "schema_version": SCHEMA_VERSION,
                "pack_version": pack_version,
                "built_at": built_at,
                "file_sha256": pack_sha,
                "size_bytes": output_path.stat().st_size,
                "counts": {
                    "tags": len(tag_rows),
                    "tag_aliases": len(alias_rows),
                    "tag_implications": len(imp_rows),
                    "tag_near_synonyms": len(syn_rows),
                    "characters": len(char_rows),
                    "artists": len(artist_rows),
                },
                "sha256_manifest": manifest,
            }
        except Exception:
            tmp_path.unlink(missing_ok=True)
            raise


def _hash_rows(rows: Iterable[tuple[Any, ...]]) -> str:
    h = hashlib.sha256()
    for row in rows:
        h.update(json.dumps(row, ensure_ascii=False, separators=(",", ":")).encode("utf-8"))
        h.update(b"\n")
    return h.hexdigest()


def _file_sha256(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def _refuse_symlink_path(path: Path) -> None:
    if path.is_symlink():
        raise ValueError(f"refusing symlink output path: {path}")
    for parent in path.parents:
        if parent.is_symlink():
            raise ValueError(f"refusing symlink parent path: {parent}")


@contextmanager
def _publish_file(target: Path):
    """Stage a private file and replace it relative to the same open directory."""
    _refuse_symlink_path(target)
    parent = target.absolute().parent
    directory = os.open("/", os.O_RDONLY | os.O_DIRECTORY)
    try:
        for part in parent.parts[1:]:
            child = os.open(part, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=directory)
            os.close(directory)
            directory = child
        tmp = f".knowledge-{secrets.token_hex(12)}.part"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=directory)
        try:
            with os.fdopen(fd, "wb") as out:
                yield out
                out.flush()
                os.fsync(out.fileno())
            os.replace(tmp, target.name, src_dir_fd=directory, dst_dir_fd=directory)
        except BaseException:
            os.unlink(tmp, dir_fd=directory)
            raise
    finally:
        os.close(directory)


def write_gzip_pack(sqlite_path: Path, gzip_path: Path | None = None) -> tuple[Path, int, str]:
    target = gzip_path if gzip_path is not None else sqlite_path.with_name(sqlite_path.name + ".gz")
    _refuse_symlink_path(sqlite_path)
    _refuse_symlink_path(target)
    target.parent.mkdir(parents=True, exist_ok=True)
    with sqlite_path.open("rb") as src, _publish_file(target) as raw_out:
        with gzip.GzipFile(filename="", mode="wb", fileobj=raw_out, compresslevel=9, mtime=0) as gz_out:
            for chunk in iter(lambda: src.read(1 << 20), b""):
                gz_out.write(chunk)
    return target, target.stat().st_size, _file_sha256(target)


def write_sha256_sidecar(artifact_path: Path, digest: str) -> Path:
    sidecar = artifact_path.with_name(artifact_path.name + ".sha256")
    with _publish_file(sidecar) as out:
        out.write(f"{digest}  {artifact_path.name}\n".encode())
    return sidecar


def write_release_manifest(summary: dict[str, Any], url: str, minimum: str) -> Path:
    artifact = Path(summary["gzip_output"])
    target = artifact.with_name("manifest.json")
    counts = summary["counts"]
    manifest = {
        "version": summary["pack_version"],
        "schema_version": summary["schema_version"],
        "published_at": summary["built_at"],
        "url": url or artifact.name,
        "sha256": summary["gzip_sha256"],
        "compressed_bytes": summary["gzip_size_bytes"],
        "uncompressed_bytes": summary["size_bytes"],
        "entity_count": counts["characters"] + counts["artists"],
        "tag_count": counts["tags"],
        "min_ldos_version": minimum,
    }
    with _publish_file(target) as out:
        out.write((json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode())
    return target


# ---------------------------------------------------------------------------
# HuggingFace Upstream Fetcher (--fetch-hf)
# ---------------------------------------------------------------------------

HF_UPSTREAM_DATASETS: list[dict[str, Any]] = [
    {
        "repo": "StoryAura/Danbooru-Dataset-csv",
        "patterns": (
            r"^danbooru_dataset_general.*\.csv$",
            r"^danbooru_character_appearance_corrected\.csv$",
            r"^tag-near-synonym-relations.*\.csv$",
        ),
        "fallback_files": (
            "danbooru_dataset_general_260820.csv",
            "danbooru_character_appearance_corrected.csv",
            "tag-near-synonym-relations4.csv",
        ),
    },
    {
        "repo": "Laxhar/noob-wiki",
        "patterns": (
            r"^danbooru_character\.csv$",
            r"^danbooru_artist\.csv$",
            r"^e621_character\.csv$",
            r"^e621_artist\.csv$",
        ),
        "fallback_files": (
            "danbooru_character.csv",
            "danbooru_artist.csv",
            "e621_character.csv",
            "e621_artist.csv",
        ),
    },
    {
        "repo": "deepghs/site_tags",
        "patterns": (
            r"^danbooru\.donmai\.us/tags\.csv$",
            r"^danbooru\.donmai\.us/tag_aliases\.csv$",
            r"^danbooru\.donmai\.us/tag_implications\.csv$",
        ),
        "fallback_files": (
            "danbooru.donmai.us/tags.csv",
            "danbooru.donmai.us/tag_aliases.csv",
        ),
    },
]


def _build_urllib_opener(proxy_url: str | None = None) -> urllib.request.OpenerDirector:
    proxies: dict[str, str] = {}
    if proxy_url:
        proxies = {"http": proxy_url, "https": proxy_url}
    else:
        for key in ("https", "http"):
            env_val = os.environ.get(f"{key.upper()}_PROXY") or os.environ.get(f"{key}_proxy") or os.environ.get("ALL_PROXY") or os.environ.get("all_proxy")
            if env_val:
                proxies[key] = env_val
    handlers: list[Any] = [urllib.request.ProxyHandler(proxies)] if proxies else []
    return urllib.request.build_opener(*handlers)


def _redact_error(text: str, token: str | None, proxy_url: str | None = None) -> str:
    if token:
        text = text.replace(token, "***")
    if proxy_url:
        text = text.replace(proxy_url, "***")
    text = re.sub(r"((?:https?|socks5h?)://)[^\s/@]+@", r"\1***@", text)
    return text


def _is_safe_rel_path(rel_file: str) -> bool:
    if not rel_file or "\x00" in rel_file or "\\" in rel_file or rel_file.startswith("/"):
        return False
    parts = rel_file.split("/")
    for seg in parts:
        if seg in {"", ".", ".."} or any(ord(ch) < 32 for ch in seg):
            return False
    return True


def _safe_hf_dest(repo_root: Path, rel_file: str) -> Path:
    if not _is_safe_rel_path(rel_file):
        raise ValueError(f"unsafe remote dataset path: {rel_file!r}")
    root_resolved = repo_root.resolve()
    dest = repo_root.joinpath(*rel_file.split("/"))
    dest_resolved = dest.resolve()
    if not dest_resolved.is_relative_to(root_resolved) or dest_resolved == root_resolved:
        raise ValueError(f"remote dataset path escapes cache directory: {rel_file!r}")
    return dest


def fetch_hf_sources(
    cache_dir: Path,
    *,
    hf_endpoint: str | None = None,
    hf_token: str | None = None,
    proxy_url: str | None = None,
    timeout: float = 120.0,
    datasets: list[dict[str, Any]] | None = None,
) -> Path:
    endpoint = (hf_endpoint or os.environ.get("HF_ENDPOINT") or "https://huggingface.co").strip().rstrip("/")
    token = hf_token if hf_token is not None else os.environ.get("HF_TOKEN")
    opener = _build_urllib_opener(proxy_url)
    cache_dir.mkdir(parents=True, exist_ok=True)
    headers = {"User-Agent": "ldos-knowledge-pack-compiler/1.0"}
    if token:
        headers["Authorization"] = f"Bearer {token.strip()}"

    spec_list = datasets if datasets is not None else HF_UPSTREAM_DATASETS
    downloaded = 0

    for item in spec_list:
        repo = item["repo"]
        repo_root = cache_dir / repo.replace("/", "__")
        target_files: list[str] = []
        tree_url = f"{endpoint}/api/datasets/{repo}/tree/main?recursive=true"
        try:
            req = urllib.request.Request(tree_url, headers=headers)
            with opener.open(req, timeout=timeout) as resp:
                entries = json.loads(resp.read().decode("utf-8"))
            if isinstance(entries, list):
                paths = [
                    str(e.get("path", ""))
                    for e in entries
                    if isinstance(e, dict) and e.get("type") == "file" and _is_safe_rel_path(str(e.get("path", "")))
                ]
                for pat in item["patterns"]:
                    rx = re.compile(pat, re.IGNORECASE)
                    matches = sorted(p for p in paths if rx.search(p))
                    if matches:
                        target_files.append(matches[-1])
        except Exception:
            target_files = []

        if not target_files:
            target_files = list(item["fallback_files"])

        for rel_file in target_files:
            dest = _safe_hf_dest(repo_root, rel_file)
            quoted_file = "/".join(urllib.parse.quote(seg, safe="") for seg in rel_file.split("/"))
            download_url = f"{endpoint}/datasets/{repo}/resolve/main/{quoted_file}"
            dest.parent.mkdir(parents=True, exist_ok=True)
            fd, tmp_name = tempfile.mkstemp(prefix=".hf-", suffix=".part", dir=str(dest.parent))
            os.close(fd)
            tmp_path = Path(tmp_name)
            try:
                req = urllib.request.Request(download_url, headers=headers)
                with opener.open(req, timeout=timeout) as resp, tmp_path.open("wb") as out:
                    while True:
                        chunk = resp.read(1 << 20)
                        if not chunk:
                            break
                        out.write(chunk)
                os.replace(tmp_path, dest)
                downloaded += 1
            except urllib.error.HTTPError as exc:
                tmp_path.unlink(missing_ok=True)
                if exc.code == 404:
                    continue
                raise RuntimeError(f"HF download failed ({exc.code}) for {repo}/{rel_file}: {_redact_error(str(exc), token, proxy_url)}") from None
            except Exception as exc:
                tmp_path.unlink(missing_ok=True)
                raise RuntimeError(f"HF download failed for {repo}/{rel_file}: {_redact_error(str(exc), token, proxy_url)}") from None

    if downloaded == 0:
        raise RuntimeError(f"no upstream dataset files could be downloaded from {endpoint}")
    return cache_dir


# ---------------------------------------------------------------------------
# CLI Entrypoint
# ---------------------------------------------------------------------------

def build_arg_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Compile LDOS offline SQLite + FTS5 Domain Knowledge Pack (knowledge.sqlite3)."
    )
    parser.add_argument(
        "--output",
        "-o",
        type=Path,
        default=Path("knowledge.sqlite3"),
        help="Output SQLite database path (default: knowledge.sqlite3)",
    )
    parser.add_argument(
        "--source-dir",
        type=Path,
        help="Directory containing local CSV/JSON upstream dataset files",
    )
    parser.add_argument(
        "--fetch-hf",
        action="store_true",
        help="Fetch upstream datasets from HuggingFace (respects HF_ENDPOINT, HTTP(S)_PROXY, HF_TOKEN)",
    )
    parser.add_argument(
        "--cache-dir",
        type=Path,
        help="Cache directory for --fetch-hf downloads (defaults to a temporary directory)",
    )
    parser.add_argument(
        "--seed-minimal",
        action="store_true",
        help="Compile the curated deterministic strong-Booru baseline pack (offline, zero network)",
    )
    parser.add_argument(
        "--pack-version",
        type=str,
        default="",
        help="Pack version string stored in pack_meta (default: seed-1.0.0 or UTC date)",
    )
    parser.add_argument(
        "--built-at",
        type=str,
        default="",
        help="ISO-8601 UTC timestamp stored in pack_meta (defaults to current UTC time)",
    )
    parser.add_argument(
        "--hf-endpoint",
        type=str,
        default="",
        help="Override HF_ENDPOINT for --fetch-hf",
    )
    parser.add_argument(
        "--proxy",
        type=str,
        default="",
        help="Override HTTP/HTTPS proxy URL for --fetch-hf",
    )
    parser.add_argument(
        "--config-stdin",
        action="store_true",
        help="Read JSON object {hf_endpoint, proxy_url, hf_token} from stdin so secrets stay off argv/env",
    )
    parser.add_argument(
        "--gzip",
        action="store_true",
        help="Also emit a deterministic gzip-compressed <output>.gz pack for distribution",
    )
    parser.add_argument("--manifest", action="store_true", help="Emit manifest.json beside the gzip pack (implies --gzip)")
    parser.add_argument("--pack-url", default="", help="Published asset URL for --manifest (default: adjacent .gz filename)")
    parser.add_argument("--min-ldos-version", default="0.1.5", help="Minimum compatible desktop release")
    parser.add_argument(
        "--sha256",
        action="store_true",
        help="Write .sha256 checksum sidecar file(s) alongside the compiled pack (and .gz if --gzip)",
    )
    parser.add_argument(
        "--json",
        action="store_true",
        help="Print build summary as JSON to stdout",
    )
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_arg_parser()
    args = parser.parse_args(argv)

    if not args.seed_minimal and not args.source_dir and not args.fetch_hf:
        parser.error("specify at least one of --seed-minimal, --source-dir, or --fetch-hf")

    if args.manifest:
        if args.output.name == "manifest.json":
            parser.error("manifest.json is reserved for the release manifest")
        if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", args.min_ldos_version):
            parser.error("--min-ldos-version must be major.minor.patch")
        if args.pack_url:
            u = urllib.parse.urlsplit(args.pack_url)
            if u.scheme not in ("http", "https") or not u.hostname or u.username is not None:
                parser.error("--pack-url must be an HTTP(S) URL without credentials")
    hf_endpoint = args.hf_endpoint.strip() or None
    proxy_url = args.proxy.strip() or None
    hf_token: str | None = None
    if args.config_stdin:
        raw_cfg = sys.stdin.read().strip()
        if raw_cfg:
            try:
                cfg = json.loads(raw_cfg)
            except json.JSONDecodeError as exc:
                raise SystemExit(f"invalid --config-stdin JSON: {exc}") from None
            if not isinstance(cfg, dict):
                raise SystemExit("--config-stdin payload must be a JSON object")
            if isinstance(cfg.get("hf_endpoint"), str) and cfg["hf_endpoint"].strip():
                hf_endpoint = cfg["hf_endpoint"].strip()
            if isinstance(cfg.get("proxy_url"), str) and cfg["proxy_url"].strip():
                proxy_url = cfg["proxy_url"].strip()
            if isinstance(cfg.get("hf_token"), str) and cfg["hf_token"].strip():
                hf_token = cfg["hf_token"].strip()

    built_at = args.built_at.strip() or datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    if args.manifest:
        try:
            published = datetime.fromisoformat(built_at.replace("Z", "+00:00"))
            if published.tzinfo is None:
                raise ValueError
        except ValueError:
            parser.error("--built-at must include an ISO-8601 UTC offset for --manifest")
        built_at = published.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")
    pack_version = args.pack_version.strip()
    if not pack_version:
        pack_version = "seed-1.0.0" if (args.seed_minimal and not args.source_dir and not args.fetch_hf) else datetime.now(timezone.utc).strftime("%Y.%m.%d")

    builder = PackBuilder()
    if args.seed_minimal:
        builder.load_seed_minimal()

    if args.source_dir:
        builder.load_source_dir(args.source_dir)

    if args.fetch_hf:
        if args.cache_dir:
            fetched_dir = fetch_hf_sources(
                args.cache_dir,
                hf_endpoint=hf_endpoint,
                hf_token=hf_token,
                proxy_url=proxy_url,
            )
            builder.load_source_dir(fetched_dir)
        else:
            with tempfile.TemporaryDirectory(prefix="ldos-knowledge-hf-") as tmp_dir:
                fetched_dir = fetch_hf_sources(
                    Path(tmp_dir),
                    hf_endpoint=hf_endpoint,
                    hf_token=hf_token,
                    proxy_url=proxy_url,
                )
                builder.load_source_dir(fetched_dir)

    summary = builder.compile_sqlite(
        args.output,
        pack_version=pack_version,
        built_at=built_at,
    )
    if args.sha256:
        sha_file = write_sha256_sidecar(args.output, summary["file_sha256"])
        summary["sha256_file"] = str(sha_file)
    if args.gzip or args.manifest:
        gz_path, gz_size, gz_sha = write_gzip_pack(args.output)
        summary["gzip_output"] = str(gz_path)
        summary["gzip_size_bytes"] = gz_size
        summary["gzip_sha256"] = gz_sha
        if args.sha256:
            gz_sha_file = write_sha256_sidecar(gz_path, gz_sha)
            summary["gzip_sha256_file"] = str(gz_sha_file)
        if args.manifest:
            summary["manifest_output"] = str(write_release_manifest(summary, args.pack_url, args.min_ldos_version))
    if args.json:
        print(json.dumps(summary, ensure_ascii=False, indent=2, sort_keys=True))
    else:
        c = summary["counts"]
        print(
            f"Compiled {summary['output']} ({summary['size_bytes']} bytes, v{summary['pack_version']}): "
            f"{c['tags']} tags, {c['tag_aliases']} aliases, {c['tag_implications']} implications, "
            f"{c['tag_near_synonyms']} near_synonyms, {c['characters']} characters, {c['artists']} artists"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
