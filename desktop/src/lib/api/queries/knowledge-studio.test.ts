import { QueryClient } from "@tanstack/svelte-query";
import { describe, expect, it } from "vitest";

import { createTrainingBrief } from "#lib/domain/training-brief.ts";
import { createApi } from "../client.ts";
import {
  datasetEntityProfile,
  datasetProvenanceQuery,
  datasetSameFaceAuditQuery,
  entityProfileToArtistPrior,
  entityProfileToCharacterPrior,
  indexResolvedTags,
  invalidateKnowledgeStudioTags,
  knowledgeEntityPriorQuery,
  knowledgeStudioKeys,
  knowledgeTarget,
  MAX_RESOLVE_TAGS_BATCH,
  normalizeResolveTags,
  provenanceToPreflight,
  resolvedTagsToLookup,
  resolveKnowledgeTagsQuery,
  sameFaceToAuditInput,
  savePersonalEntityCard,
  savePersonalTagOverride,
  tagResolveSignature,
  type DatasetProvenanceResponse,
  type KnowledgeEntityProfile,
  type KnowledgeResolveTagsResponse,
  type SameFaceAuditResponse,
} from "./knowledge-studio.ts";

type Reply = { status: number; body?: unknown; headers?: Record<string, string> };

function fakeApi(reply: (request: Request, body: unknown) => Reply) {
  const requests: { request: Request; body: unknown }[] = [];
  const api = createApi("http://127.0.0.1:8787", {
    fetchImpl: async (request) => {
      const text = await request.clone().text();
      const body = text ? JSON.parse(text) : null;
      requests.push({ request, body });
      const result = reply(request, body);
      return new Response(result.body === undefined ? null : JSON.stringify(result.body), {
        status: result.status,
        headers: { "Content-Type": "application/json", ...result.headers },
      });
    },
  });
  return { api, requests };
}

const RESOLVED_SAMPLE: KnowledgeResolveTagsResponse = {
  installed: true,
  items: [
    {
      query: "gray_hair",
      canonical_tag: "grey_hair",
      alias_of: "grey_hair",
      aliases: ["gray_hair"],
      danbooru_category: "general",
      deprecated: true,
      found: true,
      image_action_hint: "",
      implied_by: [],
      implies: [],
      lora_slot: "identity_permanent",
      near_synonyms: ["silver_hair"],
      other_names: ["灰发", "グレーヘア"],
      override_applied: false,
      post_count: 150000,
      source: "pack",
    },
    {
      query: "glasses",
      canonical_tag: "glasses",
      aliases: [],
      danbooru_category: "general",
      deprecated: false,
      found: true,
      image_action_hint: "",
      implied_by: [],
      implies: [],
      lora_slot: "identity_permanent",
      base_lora_slot: "ambiguous_accessory",
      near_synonyms: [],
      other_names: ["眼镜"],
      override_applied: true,
      override_scope: "dataset:d1",
      post_count: 300000,
      source: "personal_override",
    },
    {
      query: "unknown_oc_tag",
      canonical_tag: "unknown_oc_tag",
      aliases: [],
      danbooru_category: "general",
      deprecated: false,
      found: false,
      image_action_hint: "",
      implied_by: [],
      implies: [],
      lora_slot: "",
      near_synonyms: [],
      other_names: [],
      override_applied: false,
      post_count: 0,
      source: "unknown",
    },
  ],
  by_tag: {},
};

const CHAR_PROFILE: KnowledgeEntityProfile = {
  kind: "character",
  canonical_tag: "frieren",
  base_character: "frieren",
  copyright: "sousou_no_frieren",
  base_prior_tier: "strong",
  cache_stale: false,
  composition_tags: ["solo"],
  core_tags: ["white_hair", "pointy_ears"],
  danbooru_count: 12000,
  e621_count: 0,
  found: true,
  installed: true,
  is_banned: false,
  looks: ["white_hair", "green_eyes", "pointy_ears", "twintails"],
  other_names: ["芙莉莲", "フリーレン"],
  outfit: ["striped_shirt", "white_capelet"],
  pixiv_tags: ["フリーレン"],
  solo_count: 9000,
  source: "pack",
  style_medium_tags: [],
  urls: [],
  variants: [
    {
      canonical_tag: "frieren_(cosplay)",
      base_prior_tier: "sparse",
      danbooru_count: 50,
      other_names: [],
      solo_count: 30,
    },
  ],
  wiki_url: "https://danbooru.donmai.us/wiki_pages/frieren",
};

describe("knowledge-studio queries", () => {
  it("normalizes and builds order-independent tag resolve signatures", () => {
    expect(normalizeResolveTags([" Blonde_Hair ", "blonde hair", "1girl", ""])).toEqual(["1girl", "Blonde_Hair"]);
    expect(tagResolveSignature(["smile", "1girl", "SMILE"])).toBe(tagResolveSignature(["1girl", "smile"]));
  });

  it("resolveKnowledgeTagsQuery memoizes by sorted signature + scope and skips empty lists", async () => {
    const { api, requests } = fakeApi((_req, body) => ({
      status: 200,
      body: {
        installed: true,
        items: [],
        by_tag: {},
        echo: body,
      },
    }));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    const empty = resolveKnowledgeTagsQuery(api, ["", "  "], { datasetId: "d1" });
    expect(empty.enabled).toBe(false);

    const q1 = resolveKnowledgeTagsQuery(api, ["smile", "1girl"], { datasetId: "d1", entityTag: "Frieren" });
    const q2 = resolveKnowledgeTagsQuery(api, ["1girl", "SMILE"], { datasetId: "d1", entityTag: "frieren" });
    expect(q1.queryKey).toEqual(q2.queryKey);

    await client.fetchQuery(q1);
    expect(requests).toHaveLength(1);
    expect(new URL(requests[0]!.request.url).pathname).toBe("/api/v1/knowledge/tags/resolve");
    expect(requests[0]!.body).toEqual({
      tags: ["1girl", "smile"],
      dataset_id: "d1",
      entity_tag: "Frieren",
    });
  });

  it("chunks tag resolution batches exceeding MAX_RESOLVE_TAGS_BATCH", async () => {
    const { api, requests } = fakeApi((_req, body) => {
      const payload = body as { tags: string[] };
      return {
        status: 200,
        body: {
          installed: true,
          items: payload.tags.slice(0, 1).map((tag) => ({
            query: tag,
            canonical_tag: tag,
            aliases: [],
            danbooru_category: "general",
            deprecated: false,
            found: true,
            image_action_hint: "",
            implied_by: [],
            implies: [],
            lora_slot: "identity_mutable",
            near_synonyms: [],
            other_names: [],
            override_applied: false,
            post_count: 10,
            source: "pack",
          })),
          by_tag: {},
        },
      };
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const many = Array.from({ length: MAX_RESOLVE_TAGS_BATCH + 3 }, (_, idx) => `tag_${String(idx).padStart(4, "0")}`);
    const res = await client.fetchQuery(resolveKnowledgeTagsQuery(api, many));
    expect(requests).toHaveLength(2);
    expect((requests[0]!.body as { tags: string[] }).tags).toHaveLength(MAX_RESOLVE_TAGS_BATCH);
    expect((requests[1]!.body as { tags: string[] }).tags).toHaveLength(3);
    expect(res.items).toHaveLength(2);
    expect(res.installed).toBe(true);
  });

  it("looks up an OC by trigger and keeps only the personal card when a public profile collides", () => {
    const brief = createTrainingBrief({ unlistedOc: true });
    expect(knowledgeTarget(brief, "character", "my_oc", "Demo")).toEqual({ kind: "character", tag: "my_oc" });
    expect(knowledgeTarget(brief, "style", "", "Painter")).toEqual({ kind: "artist", tag: "Painter" });
    const bound = createTrainingBrief({
      unlistedOc: true,
      targetEntities: [{ kind: "character", canonicalTag: "frieren", displayName: "Local" }],
    });
    expect(knowledgeTarget(bound, "character", "my_oc", "Demo").tag).toBe("frieren");
    expect(datasetEntityProfile(CHAR_PROFILE, true)).toBeUndefined();
    expect(datasetEntityProfile(CHAR_PROFILE, false)).toBe(CHAR_PROFILE);
    const profile = datasetEntityProfile({
      ...CHAR_PROFILE,
      personal_card: { kind: "character", name: "Local", looks: ["red_eyes"], is_oc: true },
    }, true);
    expect(entityProfileToCharacterPrior(profile)).toMatchObject({
      displayName: "Local", looks: ["red_eyes"], outfit: [], basePriorTier: "unlisted", danbooruCount: 0,
    });
    expect(resolvedTagsToLookup(undefined, profile).getCharacter?.("frieren")?.looks).toEqual(["red_eyes"]);
  });
  it("fetches entity prior, provenance, and same-face audit", async () => {
    const provenance: DatasetProvenanceResponse = {
      dataset_id: "d1",
      items: [
        {
          asset_id: "a1",
          artists: ["wlop"],
          author: "wlop",
          characters: ["frieren"],
          copyrights: [],
          meta_tags: [],
          published_confidence: "exact",
          published_source: "danbooru",
          quality: "high",
          rating: "general",
          site: "danbooru",
          source_id: "s1",
          tags: ["1girl"],
        },
      ],
      by_asset: {},
      summary: {
        authors: { wlop: 1 },
        calibrated_count: 0,
        coverage_ratio: 1,
        date_coverage_ratio: 1,
        dated_members: 1,
        quality_counts: {},
        rating_counts: {},
        sites: { danbooru: 1 },
        top_authors: [{ author: "wlop", count: 1, share: 1 }],
        total_members: 1,
        with_provenance: 1,
      },
    };
    const sameFace: SameFaceAuditResponse = {
      dataset_id: "d1",
      status: "ready",
      cached: true,
      stale: false,
      current_digest: "dig",
      concentration_risk: "high",
      max_cluster_share: 0.42,
      sampled_count: 10,
      total_count: 10,
      clusters: [
        {
          cluster_id: 1,
          asset_ids: ["a1", "a2", "a3", "a4"],
          mean_internal_distance: 0.22,
          representative_asset_id: "a1",
          share: 0.4,
          size: 4,
        },
      ],
    };

    const { api, requests } = fakeApi((req) => {
      const path = new URL(req.url).pathname;
      if (path.includes("/knowledge/entities/")) return { status: 200, body: CHAR_PROFILE };
      if (path.endsWith("/provenance")) return { status: 200, body: provenance };
      if (path.endsWith("/audit/same-face")) return { status: 200, body: sameFace };
      return { status: 404 };
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    expect(knowledgeEntityPriorQuery(api, "character", "   ").enabled).toBe(false);
    const ent = await client.fetchQuery(knowledgeEntityPriorQuery(api, "character", "frieren"));
    const prov = await client.fetchQuery(datasetProvenanceQuery(api, "d1"));
    const sf = await client.fetchQuery(datasetSameFaceAuditQuery(api, "d1"));

    expect(ent.canonical_tag).toBe("frieren");
    expect(provenanceToPreflight(prov)).toEqual([
      { asset_id: "a1", author: "wlop", artists: ["wlop"], characters: ["frieren"] },
    ]);
    expect(sameFaceToAuditInput(sf)?.max_cluster_share).toBe(0.42);
    expect(sameFaceToAuditInput({ ...sameFace, status: "none" })).toBeNull();
    expect(requests.map((r) => new URL(r.request.url).pathname)).toEqual([
      "/api/v1/knowledge/entities/character/frieren",
      "/api/v1/datasets/d1/provenance",
      "/api/v1/datasets/d1/audit/same-face",
    ]);
  });

  it("saves personal tag overrides and entity cards and invalidates caches", async () => {
    const { api, requests } = fakeApi((req, body) => {
      const path = new URL(req.url).pathname;
      if (path.endsWith("/overrides")) {
        return {
          status: 200,
          body: { ...(body as Record<string, unknown>), image_action_hint: "", updated_at: 100 },
        };
      }
      if (path.endsWith("/cards")) {
        return {
          status: 201,
          body: { ...(body as Record<string, unknown>), id: "card-1", updated_at: 200 },
        };
      }
      return { status: 404 };
    });

    const ov = await savePersonalTagOverride(api, {
      scope: "dataset:d1",
      tag: "glasses",
      lora_slot: "identity_permanent",
    });
    expect(ov.lora_slot).toBe("identity_permanent");
    expect(requests[0]!.body).toEqual({
      scope: "dataset:d1",
      tag: "glasses",
      lora_slot: "identity_permanent",
    });

    const card = await savePersonalEntityCard(api, {
      kind: "character",
      name: "My OC",
      canonical_tag: "my_oc",
      is_oc: true,
      looks: ["silver_hair", "red_eyes"],
      source_dataset_id: "d1",
    });
    expect(card.id).toBe("card-1");

    const client = new QueryClient();
    const key = knowledgeStudioKeys.resolveTags("glasses", { datasetId: "d1" });
    client.setQueryData(key, RESOLVED_SAMPLE);
    await invalidateKnowledgeStudioTags(client);
    expect(client.getQueryState(key)?.isInvalidated).toBe(true);
  });

  it("adapts resolved tags & entity profiles cleanly and preserves fallback for unknown tags", () => {
    const lookup = resolvedTagsToLookup(RESOLVED_SAMPLE, CHAR_PROFILE);
    expect(lookup.getTag("gray_hair")?.aliasOf).toBe("grey_hair");
    expect(lookup.getTag("grey_hair")?.aliasOf).toBeUndefined();
    expect(lookup.getTag("glasses")?.loraSlot).toBe("identity_permanent");
    expect(lookup.getTag("1girl")?.loraSlot).toBe("scene_composition");
    expect(lookup.getTag("unknown_oc_tag")).toBeUndefined();
    expect(lookup.getCharacter?.("frieren")?.looks).toContain("white_hair");

    const indexed = indexResolvedTags(RESOLVED_SAMPLE);
    expect(indexed.get("glasses")?.override_applied).toBe(true);
    expect(indexed.get("gray hair")?.other_names).toEqual(["灰发", "グレーヘア"]);

    // Graceful degradation when uninstalled / null
    const fallbackOnly = resolvedTagsToLookup(null);
    expect(fallbackOnly.getTag("1girl")?.loraSlot).toBe("scene_composition");
    expect(fallbackOnly.getTag("chibi")?.imageActionHint).toBe("exclude_image");

    expect(entityProfileToCharacterPrior(CHAR_PROFILE)?.basePriorTier).toBe("strong");
    expect(entityProfileToArtistPrior(CHAR_PROFILE)).toBeNull();
    expect(
      entityProfileToArtistPrior({
        ...CHAR_PROFILE,
        kind: "artist",
        canonical_tag: "wlop",
        style_medium_tags: ["painterly"],
      })?.styleMediumTags,
    ).toEqual(["painterly"]);
  });
});
