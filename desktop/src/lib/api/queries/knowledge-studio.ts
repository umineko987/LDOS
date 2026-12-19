// 标签工作室与导出体检专用的领域知识 / 溯源 / 同脸审计查询模块。
// 与 knowledge.ts / atlas.ts / collect.ts 保持隔离，严格对齐 schema.d.ts，
// 并在离线 Knowledge Pack 未安装或后端不可用时优雅降级到内置强 Booru 槽位保护词典。

import { queryOptions, type QueryClient } from "@tanstack/svelte-query";

import { normalizeTag } from "#lib/domain/captions.ts";
import type { SameFaceAuditInput } from "#lib/domain/coverage.ts";
import {
  BUILTIN_FALLBACK_LOOKUP,
  builtinTagKnowledge,
  createKnowledgeLookup,
  isBasePriorTier,
  isDanbooruCategory,
  isLoraSlot,
  type ArtistPriorProfile,
  type CharacterPriorProfile,
  type KnowledgeLookup,
  type TagKnowledge,
} from "#lib/domain/knowledge-types.ts";
import type { PreflightProvenance } from "#lib/domain/preflight.ts";
import { primaryTargetEntity, type TrainingBrief } from "#lib/domain/training-brief.ts";

import { data, type Api } from "../client.ts";
import type { components } from "../schema.d.ts";

type Schemas = components["schemas"];

export type KnowledgeResolveTagsRequest = Schemas["KnowledgeResolveTagsRequest"];
export type KnowledgeResolveTagsResponse = Schemas["KnowledgeResolveTagsResponse"];
export type KnowledgeResolvedTag = Schemas["KnowledgeResolvedTag"];
export type KnowledgeEntityProfile = Schemas["KnowledgeEntityProfile"];
export type KnowledgeEntityKind = KnowledgeEntityProfile["kind"];
export type KnowledgePersonalOverride = Schemas["KnowledgePersonalOverride"];
export type KnowledgePersonalOverrideUpsertRequest = Schemas["KnowledgePersonalOverrideUpsertRequest"];
export type KnowledgePersonalCard = Schemas["KnowledgePersonalCard"];
export type DatasetProvenanceResponse = Schemas["DatasetProvenanceResponse"];
export type AssetProvenance = Schemas["AssetProvenance"];
export type SameFaceAuditResponse = Schemas["SameFaceAuditResponse"];
export type SameFaceCluster = Schemas["SameFaceCluster"];

/** 后端 POST /api/v1/knowledge/tags/resolve 单次批量上限（MaxBatchResolveTags = 2000）。 */
export const MAX_RESOLVE_TAGS_BATCH = 2000;

export interface KnowledgeTagScope {
  readonly datasetId?: string;
  readonly entityTag?: string;
}

export const knowledgeStudioKeys = {
  all: ["knowledge-studio"] as const,
  resolveTagsAll: () => [...knowledgeStudioKeys.all, "resolve-tags"] as const,
  resolveTags: (signature: string, scope: KnowledgeTagScope = {}) =>
    [
      ...knowledgeStudioKeys.resolveTagsAll(),
      {
        signature,
        datasetId: scope.datasetId?.trim() || null,
        entityTag: scope.entityTag?.trim() ? normalizeTag(scope.entityTag) : null,
      },
    ] as const,
  entityPriorAll: () => [...knowledgeStudioKeys.all, "entity-prior"] as const,
  entityPrior: (kind: KnowledgeEntityKind, tag: string) =>
    [...knowledgeStudioKeys.entityPriorAll(), kind, normalizeTag(tag)] as const,
  provenance: (datasetId: string) => [...knowledgeStudioKeys.all, "provenance", datasetId] as const,
  sameFaceAudit: (datasetId: string) => [...knowledgeStudioKeys.all, "same-face", datasetId] as const,
};

/** 对待解析标签做去空白、按 normalizeTag 大小写/下划线无关去重与稳定排序。 */
export function normalizeResolveTags(tags: readonly string[]): string[] {
  const byKey = new Map<string, string>();
  for (const raw of tags) {
    const trimmed = raw.trim();
    const key = normalizeTag(trimmed);
    if (!trimmed || !key || byKey.has(key)) continue;
    byKey.set(key, trimmed);
  }
  return [...byKey.entries()]
    .sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0))
    .map(([, value]) => value);
}

/** 生成用于 TanStack Query 记忆化的稳定签名（与输入顺序和重复无关）。 */
export function tagResolveSignature(tags: readonly string[]): string {
  const normalized = normalizeResolveTags(tags);
  return normalized.map((tag) => normalizeTag(tag)).join("\u0000");
}

function chunkList<T>(items: readonly T[], size: number): T[][] {
  const out: T[][] = [];
  for (let start = 0; start < items.length; start += size) {
    out.push(items.slice(start, start + size));
  }
  return out;
}

async function resolveTagsBatch(
  api: Api,
  tags: readonly string[],
  scope: KnowledgeTagScope,
  signal?: AbortSignal,
): Promise<KnowledgeResolveTagsResponse> {
  const datasetId = scope.datasetId?.trim();
  const entityTag = scope.entityTag?.trim();
  const batches = chunkList(tags, MAX_RESOLVE_TAGS_BATCH);
  let installed = false;
  const items: KnowledgeResolvedTag[] = [];
  const byTag: Record<string, KnowledgeResolvedTag> = {};

  for (const batch of batches) {
    const body: KnowledgeResolveTagsRequest = {
      tags: batch,
      ...(datasetId ? { dataset_id: datasetId } : {}),
      ...(entityTag ? { entity_tag: entityTag } : {}),
    };
    const res = await data(api.client.POST("/api/v1/knowledge/tags/resolve", { body, signal }));
    installed = installed || res.installed;
    items.push(...res.items);
    Object.assign(byTag, res.by_tag);
  }

  return { installed, items, by_tag: byTag };
}

/**
 * 批量解析标签语义槽位、多语别名、废弃别名、蕴含与近义词（叠加 Tier 1 + Tier 3 个人覆盖）。
 * 按排序后的标签签名与 dataset/entity 作用域自动记忆化，空标签集不发请求。
 */
export function resolveKnowledgeTagsQuery(
  api: Api,
  tags: readonly string[],
  scope: KnowledgeTagScope = {},
) {
  const normalized = normalizeResolveTags(tags);
  const signature = normalized.map((tag) => normalizeTag(tag)).join("\u0000");
  return queryOptions({
    queryKey: knowledgeStudioKeys.resolveTags(signature, scope),
    enabled: normalized.length > 0,
    staleTime: 60_000,
    retry: false,
    queryFn: ({ signal }) => resolveTagsBatch(api, normalized, scope, signal),
  });
}

/** Match the canonical tag used by Export when saving a local preset. */
export function knowledgeTarget(
  brief: TrainingBrief,
  datasetKind: "character" | "style" | "concept" | undefined,
  triggerWord: string,
  name: string,
): { kind: KnowledgeEntityKind; tag: string } {
  const kind = datasetKind === "style" ? "artist" : "character";
  if (!datasetKind || datasetKind === "concept") return { kind, tag: "" };
  const primary = primaryTargetEntity(brief, kind);
  return { kind, tag: primary?.canonicalTag || (brief.unlistedOc ? triggerWord.trim() || name.trim() : "") };
}

/** An OC can share a tag with a public entity. Keep only the local preset in that case. */
export function datasetEntityProfile(
  profile: KnowledgeEntityProfile | undefined,
  unlisted: boolean,
): KnowledgeEntityProfile | undefined {
  if (!unlisted) return profile;
  const card = profile?.personal_card;
  if (!profile || !card) return undefined;
  return {
    kind: profile.kind,
    canonical_tag: card.canonical_tag || profile.canonical_tag,
    found: true,
    installed: profile.installed,
    personal_card: card,
    source: "personal",
    base_prior_tier: "unlisted",
    looks: card.looks ?? [],
    style_medium_tags: card.style_medium_tags ?? [],
    other_names: [card.name],
    cache_stale: false,
    is_banned: false,
    danbooru_count: 0,
    solo_count: 0,
    e621_count: 0,
    composition_tags: [],
    core_tags: [],
    outfit: [],
    pixiv_tags: [],
    urls: [],
    variants: [],
  };
}
/** 读取目标角色/画师的先验画像（含 looks / outfit / base_prior_tier / variants）。 */
export function knowledgeEntityPriorQuery(api: Api, kind: KnowledgeEntityKind, tag: string) {
  const cleanTag = tag.trim();
  return queryOptions({
    queryKey: knowledgeStudioKeys.entityPrior(kind, cleanTag),
    enabled: cleanTag.length > 0,
    staleTime: 5 * 60_000,
    retry: false,
    queryFn: ({ signal }) =>
      data(
        api.client.GET("/api/v1/knowledge/entities/{kind}/{tag}", {
          params: { path: { kind, tag: cleanTag } },
          signal,
        }),
      ),
  });
}

/** 保存 Tier 3 个人标签语义槽位 / 反模式图片动作覆盖（global / entity:<tag> / dataset:<id>）。 */
export function savePersonalTagOverride(
  api: Api,
  body: KnowledgePersonalOverrideUpsertRequest,
): Promise<KnowledgePersonalOverride> {
  const payload: KnowledgePersonalOverrideUpsertRequest = {
    scope: body.scope.trim(),
    tag: body.tag.trim(),
    ...(body.lora_slot !== undefined ? { lora_slot: body.lora_slot } : {}),
    ...(body.image_action_hint !== undefined ? { image_action_hint: body.image_action_hint } : {}),
  };
  return data(api.client.POST("/api/v1/knowledge/personal/overrides", { body: payload }));
}

/** 将当前策展好的数据集沉淀为 Tier 3 本地可复用实体档案卡（支持 OC 与自定义画风）。 */
export function savePersonalEntityCard(
  api: Api,
  body: KnowledgePersonalCard,
): Promise<KnowledgePersonalCard> {
  return data(api.client.POST("/api/v1/knowledge/personal/cards", { body }));
}

/** 读取数据集当前存活成员的来源溯源投影（作者/画师/角色/发布时间等）。 */
export function datasetProvenanceQuery(api: Api, datasetId: string) {
  return queryOptions({
    queryKey: knowledgeStudioKeys.provenance(datasetId),
    enabled: datasetId.length > 0,
    staleTime: 30_000,
    retry: false,
    queryFn: ({ signal }) =>
      data(
        api.client.GET("/api/v1/datasets/{dataset_id}/provenance", {
          params: { path: { dataset_id: datasetId } },
          signal,
        }),
      ),
  });
}

/** 读取缓存的 Reverse-CCIP 同脸污染审计结果（只读，不主动触发重算）。 */
export function datasetSameFaceAuditQuery(api: Api, datasetId: string) {
  return queryOptions({
    queryKey: knowledgeStudioKeys.sameFaceAudit(datasetId),
    enabled: datasetId.length > 0,
    staleTime: 30_000,
    retry: false,
    queryFn: ({ signal }) =>
      data(
        api.client.GET("/api/v1/datasets/{dataset_id}/audit/same-face", {
          params: { path: { dataset_id: datasetId } },
          signal,
        }),
      ),
  });
}

/** 保存个人覆盖或实体卡后刷新所有相关知识查询缓存。 */
export function invalidateKnowledgeStudioTags(client: QueryClient): Promise<void[]> {
  return Promise.all([
    client.invalidateQueries({ queryKey: knowledgeStudioKeys.resolveTagsAll() }),
    client.invalidateQueries({ queryKey: knowledgeStudioKeys.entityPriorAll() }),
    client.invalidateQueries({ queryKey: ["knowledge"] }),
  ]);
}

// ---- 领域对象适配（后端 DTO → domain/{knowledge-types,preflight,coverage} 纯结构） ----

export function entityProfileToCharacterPrior(
  profile: KnowledgeEntityProfile | null | undefined,
): CharacterPriorProfile | null {
  if (!profile || profile.kind !== "character") return null;
  if (!profile.found && !profile.personal_card && profile.looks.length === 0 && profile.outfit.length === 0) {
    return null;
  }
  const looks = profile.looks.length > 0 ? profile.looks : (profile.personal_card?.looks ?? []);
  return {
    canonicalTag: profile.canonical_tag,
    ...(profile.personal_card?.name ? { displayName: profile.personal_card.name } : {}),
    ...(profile.base_character ? { baseCharacter: profile.base_character } : {}),
    ...(profile.copyright ? { copyright: profile.copyright } : {}),
    looks,
    outfit: profile.outfit,
    coreTags: profile.core_tags,
    variants: profile.variants.map((variant) => variant.canonical_tag),
    basePriorTier: isBasePriorTier(profile.base_prior_tier) ? profile.base_prior_tier : "unlisted",
    danbooruCount: profile.danbooru_count,
    soloCount: profile.solo_count,
    otherNames: profile.other_names,
    pixivTags: profile.pixiv_tags,
    ...(profile.wiki_url ? { wikiUrl: profile.wiki_url } : {}),
  };
}

export function entityProfileToArtistPrior(
  profile: KnowledgeEntityProfile | null | undefined,
): ArtistPriorProfile | null {
  if (!profile || profile.kind !== "artist") return null;
  if (!profile.found && !profile.personal_card && profile.style_medium_tags.length === 0) {
    return null;
  }
  const styleMediumTags =
    profile.style_medium_tags.length > 0
      ? profile.style_medium_tags
      : (profile.personal_card?.style_medium_tags ?? []);
  return {
    canonicalTag: profile.canonical_tag,
    ...(profile.personal_card?.name ? { displayName: profile.personal_card.name } : {}),
    otherNames: profile.other_names,
    danbooruCount: profile.danbooru_count,
    e621Count: profile.e621_count,
    basePriorTier: isBasePriorTier(profile.base_prior_tier) ? profile.base_prior_tier : "unlisted",
    isBanned: profile.is_banned,
    pixivTags: profile.pixiv_tags,
    urls: profile.urls,
    ...(profile.wiki_url ? { wikiUrl: profile.wiki_url } : {}),
    styleMediumTags,
  };
}

/** 构建规范化标签 → 后端完整解析条目索引，便于 UI 展示多语别名与个人覆盖状态。 */
export function indexResolvedTags(
  response: KnowledgeResolveTagsResponse | null | undefined,
): ReadonlyMap<string, KnowledgeResolvedTag> {
  const map = new Map<string, KnowledgeResolvedTag>();
  if (!response) return map;
  for (const item of response.items) {
    const queryKey = normalizeTag(item.query);
    if (queryKey && !map.has(queryKey)) map.set(queryKey, item);
    const canonKey = normalizeTag(item.canonical_tag);
    if (canonKey && !map.has(canonKey)) map.set(canonKey, item);
  }
  return map;
}

/**
 * 将后端批量解析结果与可选实体画像组装为领域层 KnowledgeLookup；
 * 未命中或知识包未安装时自动回退到 BUILTIN_FALLBACK_LOOKUP。
 */
export function resolvedTagsToLookup(
  response: KnowledgeResolveTagsResponse | null | undefined,
  entityProfile?: KnowledgeEntityProfile | null,
): KnowledgeLookup {
  const characterPrior = entityProfileToCharacterPrior(entityProfile);
  const artistPrior = entityProfileToArtistPrior(entityProfile);

  if (!response?.items.length && !characterPrior && !artistPrior) {
    return BUILTIN_FALLBACK_LOOKUP;
  }

  const tags: TagKnowledge[] = [];
  for (const item of response?.items ?? []) {
    const queryKey = normalizeTag(item.query);
    const canonKey = normalizeTag(item.canonical_tag);
    const aliasTarget = item.alias_of?.trim() || "";
    const isAliasQuery = Boolean(aliasTarget && queryKey && normalizeTag(aliasTarget) !== queryKey);

    const hasMeaningfulData =
      item.found ||
      item.override_applied ||
      isAliasQuery ||
      isLoraSlot(item.lora_slot) ||
      item.image_action_hint === "exclude_image" ||
      item.other_names.length > 0 ||
      item.implies.length > 0 ||
      item.near_synonyms.length > 0;

    if (!hasMeaningfulData) continue;

    const fallback = builtinTagKnowledge(item.canonical_tag) ?? builtinTagKnowledge(item.query);
    const loraSlot = isLoraSlot(item.lora_slot) ? item.lora_slot : fallback?.loraSlot;
    if (!loraSlot) continue;

    const danbooruCategory = isDanbooruCategory(item.danbooru_category)
      ? item.danbooru_category
      : (fallback?.danbooruCategory ?? "general");

    const imageActionHint =
      item.image_action_hint === "exclude_image"
        ? "exclude_image"
        : item.override_applied && item.image_action_hint === ""
          ? undefined
          : fallback?.imageActionHint;

    const entryKeyTag = isAliasQuery ? item.query : item.canonical_tag || item.query;
    tags.push({
      canonicalTag: entryKeyTag,
      loraSlot,
      danbooruCategory,
      otherNames: item.other_names,
      ...(isAliasQuery ? { aliasOf: aliasTarget } : {}),
      implies: item.implies,
      nearSynonyms: item.near_synonyms,
      ...(imageActionHint ? { imageActionHint } : {}),
      ...(item.deprecated ? { deprecated: true } : {}),
      ...(item.category_l1 ? { categoryL1: item.category_l1 } : {}),
      ...(item.category_l2 ? { categoryL2: item.category_l2 } : {}),
      ...(item.post_count > 0 ? { postCount: item.post_count } : {}),
    });

    // 若本次查询命中的是废弃别名，也把规范目标本身挂进去（不带 aliasOf），避免查询规范词时落空。
    if (isAliasQuery && canonKey && item.found) {
      tags.push({
        canonicalTag: item.canonical_tag,
        loraSlot,
        danbooruCategory,
        otherNames: item.other_names,
        implies: item.implies,
        nearSynonyms: item.near_synonyms,
        ...(imageActionHint ? { imageActionHint } : {}),
        ...(item.category_l1 ? { categoryL1: item.category_l1 } : {}),
        ...(item.category_l2 ? { categoryL2: item.category_l2 } : {}),
        ...(item.post_count > 0 ? { postCount: item.post_count } : {}),
      });
    }
  }

  return createKnowledgeLookup({
    tags,
    characters: characterPrior ? [characterPrior] : [],
    artists: artistPrior ? [artistPrior] : [],
    useFallback: true,
  });
}

export function provenanceToPreflight(
  response: DatasetProvenanceResponse | null | undefined,
): PreflightProvenance[] {
  if (!response?.items.length) return [];
  return response.items.map((item) => ({
    asset_id: item.asset_id,
    author: item.author || null,
    artists: item.artists,
    characters: item.characters,
  }));
}

export function sameFaceToAuditInput(
  response: SameFaceAuditResponse | null | undefined,
): SameFaceAuditInput | null {
  if (!response || response.status === "none") return null;
  if (!response.clusters.length && response.max_cluster_share <= 0 && response.concentration_risk === "low") {
    return null;
  }
  return {
    clusters: response.clusters,
    max_cluster_share: response.max_cluster_share,
    concentration_risk: response.concentration_risk,
  };
}
