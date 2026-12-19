import { QueryClient } from "@tanstack/svelte-query";
import { describe, expect, it } from "vitest";

import { createApi } from "../client.ts";
import {
  buildKnowledgeLookupFromResolved,
  checkKnowledgePack,
  clearAllPersonalOverrides,
  createKnowledgePersonalCard,
  datasetProvenanceQuery,
  datasetSameFaceAuditQuery,
  deleteKnowledgeOverride,
  deleteKnowledgePersonalCard,
  getKnowledgeEntity,
  installKnowledgePack,
  invalidateKnowledge,
  invalidateKnowledgePersonal,
  KNOWLEDGE_STATUS_POLL_MS,
  knowledgeEntityQuery,
  knowledgeKeys,
  knowledgeOverridesQuery,
  knowledgePersonalCardsQuery,
  knowledgeStatusQuery,
  recommendDatasetAnchors,
  refreshKnowledgeEntity,
  removeKnowledgePack,
  resolveKnowledgeTags,
  runDatasetSameFaceAudit,
  searchKnowledgeEntities,
  updateKnowledgePersonalCard,
  upsertKnowledgeOverride,
  type KnowledgeStatus,
} from "./knowledge.ts";

const STATUS: KnowledgeStatus = {
  installed: true,
  installing: false,
  official_pack_configured: true,
  official_pack_version: "2026.5",
  pack_path: "/data/knowledge.sqlite3",
  pack_size_bytes: 1024,
  cache_path: "/tmp/cache.sqlite3",
  cache_entries: 2,
  personal_path: "/cfg/personal.sqlite3",
  personal_overrides: 1,
  personal_cards: 1,
  meta: {
    schema_version: 1,
    pack_version: "2026.1",
    built_at: "2026-01-01T00:00:00Z",
    sources: {},
    sha256_manifest: {},
  },
  counts: {
    tags: 300,
    characters: 50,
    artists: 40,
    tag_aliases: 20,
    tag_implications: 30,
    tag_near_synonyms: 10,
  },
};

function fakeApi(reply: (request: Request, body: unknown) => { status: number; body?: unknown }) {
  const requests: { method: string; url: URL; body: unknown }[] = [];
  const api = createApi("http://127.0.0.1:8787", {
    fetchImpl: async (request) => {
      const text = await request.clone().text();
      const body = text ? JSON.parse(text) : null;
      requests.push({ method: request.method, url: new URL(request.url), body });
      const res = reply(request, body);
      return new Response(res.body === undefined ? null : JSON.stringify(res.body), {
        status: res.status,
        headers: { "Content-Type": "application/json" },
      });
    },
  });
  return { api, requests };
}

describe("knowledge api queries", () => {
  it("status query polls only while installing, and install/remove hit pack endpoints", async () => {
    const { api, requests } = fakeApi(() => ({ status: 200, body: STATUS }));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const q = knowledgeStatusQuery(api);
    expect(await client.fetchQuery(q)).toEqual(STATUS);
    const interval = q.refetchInterval as (state: { state: { data?: KnowledgeStatus } }) => unknown;
    expect(interval({ state: { data: { ...STATUS, installing: true } } })).toBe(KNOWLEDGE_STATUS_POLL_MS);
    expect(interval({ state: { data: STATUS } })).toBe(false);

    expect(await checkKnowledgePack(api)).toEqual(STATUS);
    await installKnowledgePack(api, { mode: "official" });
    await installKnowledgePack(api, { mode: "seed_minimal" });
    await removeKnowledgePack(api);
    expect(requests.map((r) => [r.method, r.url.pathname, r.body])).toEqual([
      ["GET", "/api/v1/knowledge/status", null],
      ["POST", "/api/v1/knowledge/pack/check", null],
      ["POST", "/api/v1/knowledge/pack/install", { mode: "official" }],
      ["POST", "/api/v1/knowledge/pack/install", { mode: "seed_minimal" }],
      ["DELETE", "/api/v1/knowledge/pack", null],
    ]);
  });

  it("entity search, profile get, refresh, and tag resolve hit expected paths", async () => {
    const { api, requests } = fakeApi(() => ({ status: 200, body: { installed: true, items: [], query: "miku", by_tag: {} } }));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    await searchKnowledgeEntities(api, { q: "初音", kind: "character", limit: 8 });
    await getKnowledgeEntity(api, "character", "hatsune_miku");
    await client.fetchQuery(knowledgeEntityQuery(api, "artist", "ask_(askzy)"));
    await refreshKnowledgeEntity(api, "character", "hatsune_miku");
    await resolveKnowledgeTags(api, { tags: ["solo", "chibi"], dataset_id: "d1" });

    expect(requests[0]!.url.pathname).toBe("/api/v1/knowledge/entities/search");
    expect(requests[0]!.url.searchParams.get("q")).toBe("初音");
    expect(requests[0]!.url.searchParams.get("kind")).toBe("character");
    expect(requests[0]!.url.searchParams.get("limit")).toBe("8");
    expect(requests[1]!.url.pathname).toBe("/api/v1/knowledge/entities/character/hatsune_miku");
    expect(requests[2]!.url.pathname).toBe("/api/v1/knowledge/entities/artist/ask_(askzy)");
    expect(requests[3]!.method).toBe("POST");
    expect(requests[3]!.url.pathname).toBe("/api/v1/knowledge/entities/character/hatsune_miku/refresh");
    expect(requests[4]!.url.pathname).toBe("/api/v1/knowledge/tags/resolve");
    expect(requests[4]!.body).toEqual({ tags: ["solo", "chibi"], dataset_id: "d1" });
  });

  it("personal overrides and entity cards CRUD", async () => {
    const { api, requests } = fakeApi((req) => {
      if (req.method === "GET") return { status: 200, body: { items: [] } };
      return { status: 200, body: { id: "c1", deleted: true } };
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    await client.fetchQuery(knowledgeOverridesQuery(api, "global"));
    await upsertKnowledgeOverride(api, { scope: "global", tag: "glasses", lora_slot: "identity_permanent" });
    await deleteKnowledgeOverride(api, "global", "glasses");
    await clearAllPersonalOverrides(api);
    await clearAllPersonalOverrides(api, "global");
    await client.fetchQuery(knowledgePersonalCardsQuery(api, "concept"));
    await createKnowledgePersonalCard(api, { kind: "concept", name: "Princess Carry", canonical_tag: "princess_carry" });
    await updateKnowledgePersonalCard(api, "c1", { kind: "character", name: "My OC 2", is_oc: true });
    await deleteKnowledgePersonalCard(api, "c1");

    expect(requests.map((r) => [r.method, r.url.pathname + r.url.search])).toEqual([
      ["GET", "/api/v1/knowledge/personal/overrides?scope=global"],
      ["PUT", "/api/v1/knowledge/personal/overrides"],
      ["DELETE", "/api/v1/knowledge/personal/overrides?scope=global&tag=glasses"],
      ["DELETE", "/api/v1/knowledge/personal/overrides?all=true"],
      ["DELETE", "/api/v1/knowledge/personal/overrides?all=true&scope=global"],
      ["GET", "/api/v1/knowledge/personal/cards?kind=concept"],
      ["POST", "/api/v1/knowledge/personal/cards"],
      ["PUT", "/api/v1/knowledge/personal/cards/c1"],
      ["DELETE", "/api/v1/knowledge/personal/cards/c1"],
    ]);
  });

  it("dataset provenance, same-face audit, and recommend-anchors endpoints", async () => {
    const { api, requests } = fakeApi(() => ({ status: 200, body: { dataset_id: "d1", items: [], by_asset: {}, clusters: [], recommended_asset_ids: [] } }));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    await client.fetchQuery(datasetProvenanceQuery(api, "d1"));
    await client.fetchQuery(datasetSameFaceAuditQuery(api, "d1"));
    await runDatasetSameFaceAudit(api, "d1", { force: true });
    await recommendDatasetAnchors(api, "d1", { top_k: 6 });

    expect(requests.map((r) => [r.method, r.url.pathname, r.body])).toEqual([
      ["GET", "/api/v1/datasets/d1/provenance", null],
      ["GET", "/api/v1/datasets/d1/audit/same-face", null],
      ["POST", "/api/v1/datasets/d1/audit/same-face", { force: true }],
      ["POST", "/api/v1/datasets/d1/clean/recommend-anchors", { top_k: 6 }],
    ]);
  });

  it("builds KnowledgeLookup from resolved tags and invalidates caches", async () => {
    const lookup = buildKnowledgeLookupFromResolved({
      installed: true,
      by_tag: {},
      items: [
        {
          query: "school uniform",
          canonical_tag: "school_uniform",
          danbooru_category: "general",
          lora_slot: "identity_mutable",
          image_action_hint: "",
          aliases: ["uniform_alias"],
          implies: ["clothes"],
          implied_by: [],
          near_synonyms: [],
          other_names: [],
          post_count: 5000,
          deprecated: false,
          found: true,
          override_applied: false,
          source: "pack",
        },
        {
          query: "unknown_xyz",
          canonical_tag: "unknown_xyz",
          danbooru_category: "general",
          lora_slot: "",
          image_action_hint: "",
          aliases: [],
          implies: [],
          implied_by: [],
          near_synonyms: [],
          other_names: [],
          post_count: 0,
          deprecated: false,
          found: false,
          override_applied: false,
          source: "none",
        },
      ],
    });
    expect(lookup?.getTag("school_uniform")?.loraSlot).toBe("identity_mutable");
    expect(lookup?.getTag("uniform alias")?.canonicalTag).toBe("school_uniform");
    expect(lookup?.getTag("unknown_xyz")).toBeUndefined();
    expect(buildKnowledgeLookupFromResolved(null)).toBeNull();

    const client = new QueryClient();
    client.setQueryData(knowledgeKeys.status(), STATUS);
    client.setQueryData(knowledgeKeys.overrides(), []);
    await invalidateKnowledgePersonal(client);
    expect(client.getQueryState(knowledgeKeys.overrides())?.isInvalidated).toBe(true);
    await invalidateKnowledge(client);
    expect(client.getQueryState(knowledgeKeys.status())?.isInvalidated).toBe(true);
  });
});
