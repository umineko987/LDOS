import { describe, expect, it } from "vitest";

import type { AtlasResponse } from "#lib/api/queries/atlas.ts";
import type { KnowledgeResolvedTag } from "#lib/api/queries/knowledge-studio.ts";
import type { TaggerCandidates } from "#lib/api/queries/tagger.ts";
import { distillSemanticTags, findSubThresholdRepairs } from "#lib/domain/distill.ts";
import { BUILTIN_FALLBACK_LOOKUP } from "#lib/domain/knowledge-types.ts";
import { composeTags, indexCandidates } from "#lib/domain/tag-plan.ts";
import { DEFAULT_TAG_FORMAT } from "#lib/domain/tagger-select.ts";
import { createTrainingBrief } from "#lib/domain/training-brief.ts";

import {
  atlasClusterMap,
  atlasClusterSizes,
  biasGuardBackfillQuery,
  buildCandidateScoreRows,
  buildDistilledPersonalCard,
  collectOnlineHref,
  otherNamesTooltip,
  primaryOtherName,
  quoteSearchTag,
  removeFromTagList,
} from "./semantic-helpers.ts";

describe("multi-model sub-threshold recall", () => {
  const model = (key: string, general: number): TaggerCandidates["models"][number] => ({
    key, adapter: "wd14", fingerprint: key, revision: "main", vocabulary_fingerprint: key, vocabulary_size: 1,
    categories: ["general"], default_thresholds: { general }, tags: [["boat", "general"]],
  });
  const a = model("A", 0.5);
  const b = model("B", 0.35);
  const clusterOf = { a1: 0, a2: 0, a3: 0, a4: 0, a5: 0 };
  function candidates(models = [a, b], lastA = 0.35579, lastB = 0.31): TaggerCandidates {
    const items: TaggerCandidates["items"] = {};
    const scoresB = [0.8, 0.7, 0.6, 0.34, lastB];
    [0.9, 0.85, 0.78, 0.49886, lastA].forEach((score, i) => {
      items[`a${i + 1}`] = {
        status: "ok", missing_models: [], reason: "",
        scores: { A: [[0, score]], B: [[0, scoresB[i]!]] },
      };
    });
    return {
      dataset_id: "d1", floor: 0.01, models, items,
      stats: { total: 5, ok: 5, missing_scores: 0, decode_error: 0, unreadable: 0, unavailable: 0 },
    };
  }

  it("keeps both boat misses when adding the lower-threshold model, with or without captions", () => {
    for (const models of [[a], [a, b], [b, a]]) {
      const data = candidates(models);
      const { tags } = composeTags(indexCandidates(data), { thresholds: {}, categories: ["general"], format: DEFAULT_TAG_FORMAT });
      expect([...tags.values()]).toEqual([["boat"], ["boat"], ["boat"], [], []]);
      const captions = [...tags].map(([asset_id, tags]) => ({ asset_id, tags }));
      for (const active of [captions, []]) {
        const rows = buildCandidateScoreRows(data, active);
        const repairs = findSubThresholdRepairs({ clusterOf, candidates: rows, threshold: 0.35 });
        expect(repairs).toHaveLength(1);
        expect(repairs[0]).toMatchObject({
          tag: "boat", presentCount: 3, missedAssetIds: ["a4", "a5"],
          scores: { a4: 0.49886, a5: 0.35579 }, thresholds: { a4: 0.5, a5: 0.5 }, threshold: 0.5,
        });
      }
    }
  });

  it("reports different per-image thresholds when different models supply the best missed score", () => {
    const rows = buildCandidateScoreRows(candidates([a, b], 0.2), []);
    const [repair] = findSubThresholdRepairs({ clusterOf, candidates: rows, threshold: 0.35 });
    expect(repair).toMatchObject({
      scores: { a4: 0.49886, a5: 0.31 }, thresholds: { a4: 0.5, a5: 0.35 }, threshold: null,
    });
  });

  it("keeps ties stable and ignores a passing score from a disabled category", () => {
    for (const models of [[a, b], [b, a]]) {
      const rows = buildCandidateScoreRows(candidates(models, 0.31, 0.31), []);
      expect(rows[4]!.evidence?.get("boat")?.threshold).toBe(0.35);
    }
    const other: typeof b = { ...b, categories: ["style"], default_thresholds: { style: 0.2 }, tags: [["boat", "style"]] };
    const data = candidates([a, other]);
    const rows = buildCandidateScoreRows(data, [], DEFAULT_TAG_FORMAT, { categories: ["general"] });
    const [repair] = findSubThresholdRepairs({ clusterOf, candidates: rows, threshold: 0.35 });
    expect(repair?.missedAssetIds).toEqual(["a4", "a5"]);
  });

  it("excludes existing tags and any passing model from both cluster and prior recall", () => {
    // B 刚好过线，虽然 A 分数更高却未过线；a5 手动去掉标签，不应被建议补回。
    const data = candidates([a, b], 0.49, 0.31);
    const captions = [{ asset_id: "a5", tags: [] as string[] }];
    const rows = buildCandidateScoreRows(data, captions, DEFAULT_TAG_FORMAT, { model_thresholds: { B: { general: 0.31 } } });
    expect(rows[4]!.scores).toEqual({ boat: 0.49 });
    expect(findSubThresholdRepairs({ clusterOf, candidates: rows, threshold: 0.5 })).toEqual([]);

    const withManualTag = buildCandidateScoreRows(data, [{ asset_id: "a5", tags: ["Boat"] }]);
    const [repair] = findSubThresholdRepairs({ clusterOf, candidates: withManualTag, threshold: 0.35 });
    expect(repair).toMatchObject({ presentCount: 4, missedAssetIds: ["a4"] });
    const summary = distillSemanticTags({
      kind: "character", total: 5, entries: [{ tag: "boat", category: "general", count: 1 }],
      characterPrior: {
        canonicalTag: "hero", looks: ["boat"], outfit: [], variants: [], basePriorTier: "strong",
        danbooruCount: 100, soloCount: 80,
      },
      candidateScores: withManualTag,
    });
    expect(summary.quadrants.absorb.find((entry) => entry.tag === "boat")?.triangulatedRecall).toMatchObject({
      assetIds: ["a4"], meanScore: 0.49886,
    });
  });
});

describe("studio semantic helpers", () => {
  it("builds hash-routed online collect href with optional query and kind", () => {
    expect(collectOnlineHref("d1", "frieren full_body", "character", "danbooru")).toBe(
      "#/datasets/d1/collect/online?q=frieren+full_body&kind=character&site=danbooru",
    );
    expect(collectOnlineHref("d 1")).toBe("#/datasets/d%201/collect/online");
  });

  it("generates bias guard backfill queries respecting OC mode", () => {
    const charBrief = createTrainingBrief({
      targetEntities: [{ kind: "character", canonicalTag: "frieren", displayName: "芙莉莲" }],
    });
    expect(biasGuardBackfillQuery("simple_background", "background_simple_leak", "character", charBrief)).toBe("frieren detailed_background");
    expect(biasGuardBackfillQuery("looking_at_viewer", "composition_camera_angle", "character", charBrief)).toBe("frieren from_behind");
    expect(biasGuardBackfillQuery("portrait", "composition_framing", "character", null, "custom hero")).toBe("custom_hero full_body");

    const ocBrief = createTrainingBrief({
      unlistedOc: true,
      targetEntities: [{ kind: "character", canonicalTag: "my_oc", displayName: "星璃" }],
    });
    const ocQuery = biasGuardBackfillQuery("simple_background", "background_simple_leak", "character", ocBrief);
    expect(ocQuery).toContain("星璃");
    expect(ocQuery).not.toContain("my_oc");
    expect(ocQuery).not.toContain("-simple_background");
    const link = collectOnlineHref("d1", ocQuery, "character", "pixiv");
    expect(new URLSearchParams(link.split("?")[1]).get("site")).toBe("pixiv");

    const styleBrief = createTrainingBrief({
      targetEntities: [{ kind: "artist", canonicalTag: "wlop", displayName: "wlop" }],
    });
    expect(biasGuardBackfillQuery("frieren", "style_downsample_character", "style", styleBrief)).toBe("wlop -frieren");
  });

  it("extracts CJK primary other_name and formats tooltip gracefully", () => {
    const resolved: KnowledgeResolvedTag = {
      query: "blonde_hair",
      canonical_tag: "blonde_hair",
      aliases: [],
      danbooru_category: "general",
      deprecated: false,
      found: true,
      image_action_hint: "",
      implied_by: [],
      implies: [],
      lora_slot: "identity_permanent",
      near_synonyms: [],
      other_names: ["blonde hair", "金发", "金髪"],
      override_applied: false,
      post_count: 1000,
      source: "pack",
    };
    expect(primaryOtherName(resolved, "blonde_hair")).toBe("金发");
    expect(otherNamesTooltip("blonde_hair", resolved, "固有外貌")).toBe("blonde_hair · 金发 / 金髪 · [固有外貌]");
    expect(primaryOtherName(null, "blonde_hair")).toBeNull();
  });

  it("converts tagger candidates into continuous CandidateScoreRow[] and per-tag thresholds", () => {
    const candidates: TaggerCandidates = {
      dataset_id: "d1",
      floor: 0.01,
      stats: { total: 2, ok: 2, missing_scores: 0, decode_error: 0, unreadable: 0, unavailable: 0 },
      models: [
        {
          key: "wd-vit-v3",
          adapter: "wd14",
          fingerprint: "fp-1",
          revision: "main",
          vocabulary_fingerprint: "vfp-1",
          vocabulary_size: 3,
          categories: ["general", "character"],
          default_thresholds: { general: 0.35, character: 0.85 },
          tags: [
            ["blonde_hair", "general"],
            ["hair_ribbon", "general"],
            ["frieren", "character"],
          ],
        },
      ],
      items: {
        a1: {
          status: "ok",
          missing_models: [],
          reason: "",
          scores: { "wd-vit-v3": [[0, 0.92], [1, 0.22], [2, 0.91]] },
        },
        a2: {
          status: "unreadable",
          missing_models: [],
          reason: "corrupt",
          scores: {},
        },
      },
    };
    const rows = buildCandidateScoreRows(
      candidates,
      [{ asset_id: "a1", tags: ["blonde hair", "frieren"] }],
      { underscore_to_space: true, escape_parens: false },
      { model_thresholds: { "wd-vit-v3": { general: 0.4 } } },
    );
    expect(rows).toHaveLength(1);
    expect(rows[0]!.assetId).toBe("a1");
    expect(rows[0]!.scores).toEqual({ "blonde hair": 0.92, "hair ribbon": 0.22, frieren: 0.91 });
    expect(rows[0]!.activeTags).toEqual(["blonde hair", "frieren"]);

    expect(rows[0]!.evidence?.get("hair ribbon")?.threshold).toBe(0.4);
    expect(rows[0]!.evidence?.get("frieren")?.threshold).toBe(0.85);
  });

  it("extracts ready atlas cluster map & sizes and ignores outliers", () => {
    const atlas: AtlasResponse = {
      dataset_id: "d1",
      status: "ready",
      availability: { available: true, reason: "" },
      cached: true,
      stale: false,
      current_digest: "dig",
      delta: { added: 0, changed: 0, removed_asset_ids: [] },
      clusters: [
        { id: -1, size: 2, live_size: 2, share: 0.2, live_share: 0.2, medoid_asset_id: "x", x: 0, y: 0 },
        { id: 0, size: 5, live_size: 4, share: 0.5, live_share: 0.5, medoid_asset_id: "a1", x: 0, y: 0 },
        { id: 1, size: 3, live_size: 3, share: 0.3, live_share: 0.3, medoid_asset_id: "a5", x: 1, y: 1 },
      ],
      items: [
        { asset_id: "a1", cluster: 0, outlier: 0, x: 0, y: 0 },
        { asset_id: "a2", cluster: -1, outlier: 1, x: 0.5, y: 0.5 },
        { asset_id: "a5", cluster: 1, outlier: 0, x: 1, y: 1 },
      ],
    };
    const map = atlasClusterMap(atlas);
    expect(map?.get("a1")).toBe(0);
    expect(map?.has("a2")).toBe(false);
    expect(atlasClusterSizes(atlas)).toEqual([4, 3]);
    expect(atlasClusterMap({ ...atlas, status: "running" })).toBeNull();
  });

  it("quotes studio tags, removes tags from blacklist, and builds Tier 3 personal entity card drafts", () => {
    expect(quoteSearchTag("chibi")).toBe("chibi");
    expect(quoteSearchTag("simple background")).toBe('"simple background"');
    expect(removeFromTagList("1girl, white_background, blonde_hair", ["white background", "1girl"])).toBe(
      "blonde_hair",
    );

    const card = buildDistilledPersonalCard({
      datasetId: "ds-oc",
      datasetName: "My OC Dataset",
      datasetKind: "character",
      triggerWord: "xingli_oc",
      brief: createTrainingBrief({ unlistedOc: true }),
      expectedAbsorbed: [
        { tag: "white_hair", slot: "identity_permanent", count: 20, ratio: 0.9, source: "blacklisted" },
      ],
      captions: [
        { asset_id: "a1", name: "1.png", state: "normal", tags: ["xingli_oc", "red_eyes", "painterly"] },
        { asset_id: "a2", name: "2.png", state: "normal", tags: ["xingli_oc", "red_eyes", "painterly"] },
      ],
      knowledge: BUILTIN_FALLBACK_LOOKUP,
    });
    expect(card.kind).toBe("character");
    expect(card.is_oc).toBe(true);
    expect(card.looks).toEqual(["white_hair", "red_eyes"]);
    expect(card.style_medium_tags).toEqual(["painterly"]);
    expect(card.canonical_tag).toBe("xingli_oc");

    const styleCard = buildDistilledPersonalCard({
      datasetId: "ds-style",
      datasetName: "Painterly Style",
      datasetKind: "style",
      triggerWord: "sks_style",
      brief: createTrainingBrief({
        targetEntities: [{ kind: "artist", canonicalTag: "wlop", displayName: "WLOP" }],
      }),
    });
    expect(styleCard.kind).toBe("style");
    expect(styleCard.canonical_tag).toBe("wlop");
    expect(styleCard.is_oc).toBe(false);

    const conceptCard = buildDistilledPersonalCard({
      datasetId: "ds-concept",
      datasetName: "Dutch Angle Concept",
      datasetKind: "concept",
      triggerWord: "sks_dutch",
      brief: createTrainingBrief({
        conceptMode: "composition",
        conceptCoreTags: ["dutch_angle", "fisheye"],
        targetEntities: [{ kind: "concept", canonicalTag: "dutch_angle", displayName: "Dutch Angle" }],
      }),
    });
    expect(conceptCard.kind).toBe("concept");
    expect(conceptCard.canonical_tag).toBe("dutch_angle");
    expect(conceptCard.looks).toEqual(["dutch_angle", "fisheye"]);
  });
});
