import type { CollectSite } from "#lib/prefs/prefs.ts";
import { data, idempotent, type Api } from "../client.ts";
import { createIdempotencyKey } from "../ids.ts";
import type { components } from "../schema";

type Schemas = components["schemas"];
export type CollectResolveRequest = Schemas["CollectResolveRequest"];
export type CollectResolveResponse = Schemas["CollectResolveResponse"];
export type CollectEntityKind = NonNullable<CollectResolveRequest["entity_kind"]>;
export type CollectDatasetKind = NonNullable<CollectResolveRequest["dataset_kind"]>;
export type CollectResolvedEntity = Schemas["CollectResolvedEntity"];
export type CollectEntityCandidate = Schemas["KnowledgeEntitySearchResult"];
export type CollectEntityVariant = Schemas["KnowledgeEntityVariant"];
export type CollectBrowseRequest = Schemas["CollectBrowseRequest"];
export type CollectBrowseResponse = Schemas["CollectBrowseResponse"];
export type CollectCountRequest = Schemas["CollectCountRequest"];
export type CollectCountResponse = Schemas["CollectCountResponse"];
export type CollectSubmitRequest = Schemas["CollectSubmitRequest"];
export type CollectSubmitResponse = Schemas["CollectSubmitResponse"];
export type CollectSiteStatus = Schemas["CollectSiteStatus"];

export const COLLECT_CLEAN_QUERY_EXCLUDES = ["-comic", "-4koma", "-monochrome", "-chibi"] as const;

/** 在 Danbooru 查询字符串上幂等地附加或移除反模式排除词（`-comic -4koma -monochrome -chibi`）。 */
export function applyCleanQueryFilter(query: string, enabled: boolean): string {
  const tokens = query.trim().split(/\s+/).filter(Boolean);
  const excludeSet = new Set<string>(COLLECT_CLEAN_QUERY_EXCLUDES);
  if (!enabled) {
    return tokens.filter((tok) => !excludeSet.has(tok.toLowerCase())).join(" ");
  }
  const existing = new Set(tokens.map((tok) => tok.toLowerCase()));
  const next = [...tokens];
  for (const tag of COLLECT_CLEAN_QUERY_EXCLUDES) {
    if (!existing.has(tag)) next.push(tag);
  }
  return next.join(" ");
}

/** 解析来自 URL search 或 hash (`#/datasets/.../collect/online?q=...&kind=...&site=...`) 的补采预填参数。 */
export function parseCollectBackfillParams(
  search: string,
  hash = "",
): { readonly q: string; readonly kind: CollectEntityKind | null; readonly site: CollectSite | null } {
  const read = (raw: string) => new URLSearchParams(raw.startsWith("?") ? raw.slice(1) : raw);
  const hashQueryIndex = hash.indexOf("?");
  const hashParams = hashQueryIndex >= 0 ? read(hash.slice(hashQueryIndex + 1)) : new URLSearchParams();
  const searchParams = read(search);
  const get = (key: string) => (searchParams.get(key) ?? hashParams.get(key) ?? "").trim();

  const q = get("q");
  const rawKind = get("kind").toLowerCase();
  const kind: CollectEntityKind | null =
    rawKind === "auto" || rawKind === "character" || rawKind === "artist" || rawKind === "tag" ? rawKind : null;
  const rawSite = get("site").toLowerCase();
  const site: CollectSite | null =
    rawSite === "danbooru" ||
    rawSite === "pixiv" ||
    rawSite === "twitter" ||
    rawSite === "exhentai" ||
    rawSite === "pawchive"
      ? rawSite
      : null;
  return { q, kind, site };
}

export function resolveCollect(
  api: Api,
  datasetId: string,
  body: CollectResolveRequest,
  signal?: AbortSignal,
): Promise<CollectResolveResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/collect/resolve", {
      params: { path: { dataset_id: datasetId } },
      body,
      signal,
    }),
  );
}

export function browseCollect(
  api: Api,
  datasetId: string,
  body: CollectBrowseRequest,
  signal?: AbortSignal,
): Promise<CollectBrowseResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/collect/browse", {
      params: { path: { dataset_id: datasetId } },
      body,
      signal,
    }),
  );
}

export function countCollect(
  api: Api,
  datasetId: string,
  body: CollectCountRequest,
  signal?: AbortSignal,
): Promise<CollectCountResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/collect/count", {
      params: { path: { dataset_id: datasetId } },
      body,
      signal,
    }),
  );
}

export function collectPreviewCapacity(api: Api, site: CollectSite, signal: AbortSignal) {
  return data(api.client.GET("/api/v1/collect/preview-capacity/{site}", {
    params: { path: { site } }, signal,
  }));
}

export function submitCollect(
  api: Api,
  datasetId: string,
  body: CollectSubmitRequest,
  idempotencyKey: string,
  signal?: AbortSignal,
): Promise<CollectSubmitResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/collect/submit", {
      params: { path: { dataset_id: datasetId }, header: idempotent(idempotencyKey) },
      body,
      signal,
    }),
  );
}

/**
 * Only local signed media proxy paths returned by the backend (`/api/v1/collect/media/...`)
 * are resolved against `api.resourceUrl`, preventing untrusted external image URLs.
 */
export function collectMediaUrl(api: Api, previewPath?: string | null): string | null {
  if (!previewPath || !previewPath.startsWith("/api/v1/collect/media/")) {
    return null;
  }
  return api.resourceUrl(previewPath);
}

interface CollectSubmitAttempt {
  readonly body: CollectSubmitRequest;
  readonly key: string;
}

/** Freeze the first body and key until the authored selection changes. */
export function createCollectSubmitTracker(
  mint: () => string = () => createIdempotencyKey("collect"),
) {
  let lastSelection: string | null = null;
  let attempt: CollectSubmitAttempt | null = null;

  return {
    attemptFor(request: CollectSubmitRequest): CollectSubmitAttempt {
      // Browse/count may refine the display total without editing the selection.
      // Keep the original total in the body: EH can use it to expand exclusions.
      const selection = JSON.stringify(request.sources.map(({ source: { total: _total, ...source }, range }) => ({ source, range })));
      if (selection !== lastSelection || !attempt) {
        lastSelection = selection;
        attempt = { body: JSON.parse(JSON.stringify(request)), key: mint() };
      }
      return attempt;
    },
    reset(): void {
      lastSelection = null;
      attempt = null;
    },
  };
}
