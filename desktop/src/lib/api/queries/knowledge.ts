// 领域知识三层服务、数据集来源溯源、Reverse-CCIP 同脸审计与自动 CCIP 参考图推荐的强类型 API 查询。
// 严格对齐 schema.d.ts；知识包未安装时所有查询优雅返回空/未安装状态。

import { queryOptions, type QueryClient } from "@tanstack/svelte-query";

import {
  isDanbooruCategory,
  isLoraSlot,
  type KnowledgeLookup,
  type TagKnowledge,
} from "#lib/domain/knowledge-types.ts";
import { normalizeTag } from "#lib/domain/captions.ts";

import { data, type Api } from "../client.ts";
import type { components } from "../schema.d.ts";

type Schemas = components["schemas"];

export type KnowledgeStatus = Schemas["KnowledgeStatus"];
export type KnowledgePackCounts = Schemas["KnowledgePackCounts"];
export type KnowledgePackMeta = Schemas["KnowledgePackMeta"];
export type KnowledgeInstallPackRequest = Schemas["KnowledgeInstallPackRequest"];
export type KnowledgeInstallMode = NonNullable<KnowledgeInstallPackRequest["mode"]>;
export type KnowledgeEntitySearchResponse = Schemas["KnowledgeEntitySearchResponse"];
export type KnowledgeEntitySearchResult = Schemas["KnowledgeEntitySearchResult"];
export type KnowledgeEntityProfile = Schemas["KnowledgeEntityProfile"];
export type KnowledgeEntityVariant = Schemas["KnowledgeEntityVariant"];
export type KnowledgeEntityKind = KnowledgeEntityProfile["kind"];
export type KnowledgeSearchKind = "" | "character" | "artist" | "style";
export type KnowledgeResolveTagsRequest = Schemas["KnowledgeResolveTagsRequest"];
export type KnowledgeResolveTagsResponse = Schemas["KnowledgeResolveTagsResponse"];
export type KnowledgeResolvedTag = Schemas["KnowledgeResolvedTag"];
export type KnowledgePersonalOverride = Schemas["KnowledgePersonalOverride"];
export type KnowledgePersonalOverrideList = Schemas["KnowledgePersonalOverrideList"];
export type KnowledgePersonalOverrideUpsertRequest = Schemas["KnowledgePersonalOverrideUpsertRequest"];
export type KnowledgeDeleteOverrideResponse = Schemas["KnowledgeDeleteOverrideResponse"];
export type KnowledgePersonalCard = Schemas["KnowledgePersonalCard"];
export type KnowledgePersonalCardKind = KnowledgePersonalCard["kind"];
export type KnowledgePersonalCardList = Schemas["KnowledgePersonalCardList"];
export type KnowledgeDeleteCardResponse = Schemas["KnowledgeDeleteCardResponse"];

export type DatasetProvenanceResponse = Schemas["DatasetProvenanceResponse"];
export type AssetProvenance = Schemas["AssetProvenance"];
export type DatasetProvenanceSummary = Schemas["DatasetProvenanceSummary"];
export type ProvenanceAuthorCount = Schemas["ProvenanceAuthorCount"];

export type SameFaceAuditRequest = Schemas["SameFaceAuditRequest"];
export type SameFaceAuditResponse = Schemas["SameFaceAuditResponse"];
export type SameFaceCluster = Schemas["SameFaceCluster"];

export type RecommendAnchorsRequest = Schemas["RecommendAnchorsRequest"];
export type RecommendAnchorsResponse = Schemas["RecommendAnchorsResponse"];
export type AnchorRecommendation = Schemas["AnchorRecommendation"];

export const KNOWLEDGE_STATUS_POLL_MS = 2000;

export const knowledgeKeys = {
  all: ["knowledge"] as const,
  status: () => [...knowledgeKeys.all, "status"] as const,
  entitySearch: (query: string, kind: KnowledgeSearchKind = "", limit = 12) =>
    [...knowledgeKeys.all, "entity-search", query.trim(), kind, limit] as const,
  entity: (kind: KnowledgeEntityKind, tag: string) => [...knowledgeKeys.all, "entity", kind, tag] as const,
  personal: () => [...knowledgeKeys.all, "personal"] as const,
  overrides: (scope = "") => [...knowledgeKeys.personal(), "overrides", scope] as const,
  cards: (kind: "" | KnowledgePersonalCardKind = "") => [...knowledgeKeys.personal(), "cards", kind] as const,
  provenance: (datasetId: string) => ["datasets", "item", datasetId, "provenance"] as const,
  sameFaceAudit: (datasetId: string) => ["datasets", "item", datasetId, "audit", "same-face"] as const,
};

export function knowledgeStatusQuery(api: Api) {
  return queryOptions({
    queryKey: knowledgeKeys.status(),
    queryFn: ({ signal }): Promise<KnowledgeStatus> =>
      data(api.client.GET("/api/v1/knowledge/status", { signal })),
    refetchInterval: (query) => (query.state.data?.installing ? KNOWLEDGE_STATUS_POLL_MS : false),
  });
}

export function checkKnowledgePack(api: Api): Promise<KnowledgeStatus> {
  return data(api.client.POST("/api/v1/knowledge/pack/check"));
}
export function installKnowledgePack(
  api: Api,
  body: KnowledgeInstallPackRequest,
): Promise<KnowledgeStatus> {
  return data(api.client.POST("/api/v1/knowledge/pack/install", { body }));
}

export function removeKnowledgePack(api: Api): Promise<KnowledgeStatus> {
  return data(api.client.DELETE("/api/v1/knowledge/pack"));
}

export function searchKnowledgeEntities(
  api: Api,
  params: { readonly q: string; readonly kind?: KnowledgeSearchKind; readonly limit?: number },
  signal?: AbortSignal,
): Promise<KnowledgeEntitySearchResponse> {
  return data(
    api.client.GET("/api/v1/knowledge/entities/search", {
      params: {
        query: {
          q: params.q,
          ...(params.kind ? { kind: params.kind } : {}),
          ...(params.limit !== undefined ? { limit: params.limit } : {}),
        },
      },
      signal,
    }),
  );
}

export function getKnowledgeEntity(
  api: Api,
  kind: KnowledgeEntityKind,
  tag: string,
  signal?: AbortSignal,
): Promise<KnowledgeEntityProfile> {
  return data(
    api.client.GET("/api/v1/knowledge/entities/{kind}/{tag}", {
      params: { path: { kind, tag } },
      signal,
    }),
  );
}

export function knowledgeEntityQuery(api: Api, kind: KnowledgeEntityKind, tag: string) {
  return queryOptions({
    queryKey: knowledgeKeys.entity(kind, tag),
    queryFn: ({ signal }) => getKnowledgeEntity(api, kind, tag, signal),
  });
}

export function refreshKnowledgeEntity(
  api: Api,
  kind: KnowledgeEntityKind,
  tag: string,
): Promise<KnowledgeEntityProfile> {
  return data(
    api.client.POST("/api/v1/knowledge/entities/{kind}/{tag}/refresh", {
      params: { path: { kind, tag } },
    }),
  );
}

export function resolveKnowledgeTags(
  api: Api,
  body: KnowledgeResolveTagsRequest,
  signal?: AbortSignal,
): Promise<KnowledgeResolveTagsResponse> {
  return data(api.client.POST("/api/v1/knowledge/tags/resolve", { body, signal }));
}

export function knowledgeOverridesQuery(api: Api, scope?: string) {
  return queryOptions({
    queryKey: knowledgeKeys.overrides(scope ?? ""),
    queryFn: async ({ signal }): Promise<KnowledgePersonalOverride[]> =>
      (
        await data(
          api.client.GET("/api/v1/knowledge/personal/overrides", {
            params: { query: scope ? { scope } : undefined },
            signal,
          }),
        )
      ).items,
  });
}

export function upsertKnowledgeOverride(
  api: Api,
  body: KnowledgePersonalOverrideUpsertRequest,
): Promise<KnowledgePersonalOverride> {
  return data(api.client.PUT("/api/v1/knowledge/personal/overrides", { body }));
}

export function deleteKnowledgeOverride(
  api: Api,
  scope: string,
  tag: string,
): Promise<KnowledgeDeleteOverrideResponse> {
  return data(
    api.client.DELETE("/api/v1/knowledge/personal/overrides", {
      params: { query: { scope, tag } },
    }),
  );
}

export function clearAllPersonalOverrides(
  api: Api,
  scope?: string,
): Promise<KnowledgeDeleteOverrideResponse> {
  return data(
    api.client.DELETE("/api/v1/knowledge/personal/overrides", {
      params: {
        query: {
          all: true,
          ...(scope ? { scope } : {}),
        },
      },
    }),
  );
}

export function knowledgePersonalCardsQuery(api: Api, kind?: "" | KnowledgePersonalCardKind) {
  return queryOptions({
    queryKey: knowledgeKeys.cards(kind ?? ""),
    queryFn: async ({ signal }): Promise<KnowledgePersonalCard[]> =>
      (
        await data(
          api.client.GET("/api/v1/knowledge/personal/cards", {
            params: { query: kind ? { kind } : undefined },
            signal,
          }),
        )
      ).items,
  });
}

export function createKnowledgePersonalCard(
  api: Api,
  body: KnowledgePersonalCard,
): Promise<KnowledgePersonalCard> {
  return data(api.client.POST("/api/v1/knowledge/personal/cards", { body }));
}

export function updateKnowledgePersonalCard(
  api: Api,
  id: string,
  body: KnowledgePersonalCard,
): Promise<KnowledgePersonalCard> {
  return data(
    api.client.PUT("/api/v1/knowledge/personal/cards/{id}", {
      params: { path: { id } },
      body,
    }),
  );
}

export function deleteKnowledgePersonalCard(
  api: Api,
  id: string,
): Promise<KnowledgeDeleteCardResponse> {
  return data(
    api.client.DELETE("/api/v1/knowledge/personal/cards/{id}", {
      params: { path: { id } },
    }),
  );
}

export function datasetProvenanceQuery(api: Api, datasetId: string) {
  return queryOptions({
    queryKey: knowledgeKeys.provenance(datasetId),
    queryFn: ({ signal }): Promise<DatasetProvenanceResponse> =>
      data(
        api.client.GET("/api/v1/datasets/{dataset_id}/provenance", {
          params: { path: { dataset_id: datasetId } },
          signal,
        }),
      ),
  });
}

export function datasetSameFaceAuditQuery(api: Api, datasetId: string) {
  return queryOptions({
    queryKey: knowledgeKeys.sameFaceAudit(datasetId),
    queryFn: ({ signal }): Promise<SameFaceAuditResponse> =>
      data(
        api.client.GET("/api/v1/datasets/{dataset_id}/audit/same-face", {
          params: { path: { dataset_id: datasetId } },
          signal,
        }),
      ),
  });
}

export function runDatasetSameFaceAudit(
  api: Api,
  datasetId: string,
  body: SameFaceAuditRequest = {},
): Promise<SameFaceAuditResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/audit/same-face", {
      params: { path: { dataset_id: datasetId } },
      body,
    }),
  );
}

export function recommendDatasetAnchors(
  api: Api,
  datasetId: string,
  body: RecommendAnchorsRequest = {},
): Promise<RecommendAnchorsResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/clean/recommend-anchors", {
      params: { path: { dataset_id: datasetId } },
      body,
    }),
  );
}

export function invalidateKnowledge(client: QueryClient): Promise<void> {
  return Promise.all([
    client.invalidateQueries({ queryKey: knowledgeKeys.all }),
    client.invalidateQueries({ queryKey: ["knowledge-studio"] }),
  ]).then(() => undefined);
}

export function invalidateKnowledgePersonal(client: QueryClient): Promise<void> {
  return Promise.all([
    client.invalidateQueries({ queryKey: knowledgeKeys.status() }),
    client.invalidateQueries({ queryKey: knowledgeKeys.personal() }),
    client.invalidateQueries({ queryKey: ["knowledge-studio"] }),
  ]).then(() => undefined);
}

/** 将 `/api/v1/knowledge/tags/resolve` 的批量解析结果包装成领域层的 `KnowledgeLookup`。 */
export function buildKnowledgeLookupFromResolved(
  response: KnowledgeResolveTagsResponse | null | undefined,
): KnowledgeLookup | null {
  if (!response?.items?.length) return null;
  const byKey = new Map<string, TagKnowledge>();
  for (const item of response.items) {
    if (!item.found && !item.override_applied) continue;
    if (!isLoraSlot(item.lora_slot)) continue;
    const danbooruCategory = isDanbooruCategory(item.danbooru_category) ? item.danbooru_category : "general";
    const entry: TagKnowledge = {
      canonicalTag: item.canonical_tag || item.query,
      loraSlot: item.lora_slot,
      danbooruCategory,
      otherNames: item.other_names ?? [],
      ...(item.alias_of ? { aliasOf: item.alias_of } : {}),
      implies: item.implies ?? [],
      nearSynonyms: item.near_synonyms ?? [],
      ...(item.image_action_hint === "exclude_image" ? { imageActionHint: "exclude_image" as const } : {}),
      ...(item.deprecated ? { deprecated: true } : {}),
      ...(item.category_l1 ? { categoryL1: item.category_l1 } : {}),
      ...(item.category_l2 ? { categoryL2: item.category_l2 } : {}),
      ...(typeof item.post_count === "number" ? { postCount: item.post_count } : {}),
    };
    const keys = [item.query, item.canonical_tag, ...(item.aliases ?? [])];
    for (const raw of keys) {
      const key = normalizeTag(raw);
      if (key && !byKey.has(key)) byKey.set(key, entry);
    }
  }
  if (!byKey.size) return null;
  return {
    getTag: (tag: string) => byKey.get(normalizeTag(tag)),
  };
}
