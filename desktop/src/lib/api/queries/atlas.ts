// 语义地图查询：GET /datasets/{id}/atlas（带 ETag），运行、取消、移除、恢复，地图上加标签。
//
// GET 带上一次的 ETag；后端回 304 时（客户端中间件把它当成 ApiError 抛出）直接沿用缓存里的数据，
// 返回同一个对象，页面上由它派生的模型也就不会重建。
// 移除 / 恢复一次最多 5000 张（后端限制），更多时按批顺序提交。

import { queryOptions, type QueryClient } from "@tanstack/svelte-query";

import type { components } from "../schema.d.ts";
import { data, type Api } from "../client.ts";
import { isApiError } from "../errors.ts";

type Schemas = components["schemas"];
export type AtlasResponse = Schemas["AtlasResponse"];
export type AtlasStateResponse = Schemas["AtlasStateResponse"];
export type AtlasRunRequest = Schemas["AtlasRunRequest"];
export type AtlasLens = "content" | "style";

export interface AtlasDecisionResult {
  readonly updated: number;
  readonly updatedIds: string[];
  readonly skipped: number;
  readonly failure: { readonly error: unknown; readonly unconfirmed: number; readonly unattempted: number } | null;
}
export type CaptionBatchResult = Schemas["CaptionBatchResult"];
export type CaptionUndoResponse = Schemas["CaptionUndoResponse"];

export interface AtlasSnapshot {
  readonly etag: string | null;
  readonly atlas: AtlasResponse;
}

export const atlasKeys = {
  all: ["atlas"] as const,
  dataset: (datasetId: string) => [...atlasKeys.all, datasetId] as const,
  detail: (datasetId: string, lens: AtlasLens = "content") =>
    lens === "style" ? ([...atlasKeys.all, datasetId, "style"] as const) : ([...atlasKeys.all, datasetId] as const),
};

/** 后端单次移除 / 恢复的上限（AtlasAssetsRequest.asset_ids.maxItems）。 */
export const ATLAS_ASSET_BATCH = 5000;
/** 运行中没有 SSE 推送时的兜底轮询间隔；有 ETag，回 304 时几乎没有开销。 */
export const ATLAS_POLL_MS = 2000;

export function atlasJobId(datasetId: string, lens: AtlasLens = "content"): string {
  return lens === "style" ? `atlas:${datasetId}:style` : `atlas:${datasetId}`;
}

export type ThumbnailSize = 256 | 512;

/** 悬停提示里的缩略图（图库缩略图接口，按 asset id 取，后端仅接受 256 / 512）。 */
export function atlasThumbnailPath(assetId: string, size: ThumbnailSize = 256): string {
  const validSize: ThumbnailSize = size >= 512 ? 512 : 256;
  return `/api/v1/gallery/assets/${encodeURIComponent(assetId)}/thumbnail?size=${validSize}`;
}

/** 构造雪碧图路径，支持 `?run=` 与 `?lens=`（画风透镜需显式传 `lens=style`）。 */
export function atlasSpritePath(
  datasetId: string,
  index: number,
  options: { readonly run?: string | null; readonly lens?: AtlasLens } = {},
): string {
  const params = new URLSearchParams();
  if (options.run) params.set("run", options.run);
  if (options.lens) params.set("lens", options.lens);
  const query = params.toString();
  return `/api/v1/datasets/${encodeURIComponent(datasetId)}/atlas/sprites/${index}${query ? `?${query}` : ""}`;
}

/** 为相对雪碧图 URL 补全 `lens` 查询参数（已有 `lens` 参数时不重复追加）。 */
export function withAtlasSpriteLens(path: string, lens: AtlasLens = "content"): string {
  if (lens === "content" || /[?&]lens=/.test(path)) return path;
  const separator = path.includes("?") ? "&" : "?";
  return `${path}${separator}lens=${encodeURIComponent(lens)}`;
}

export function atlasQuery(api: Api, datasetId: string, lens: AtlasLens = "content") {
  const queryKey = atlasKeys.detail(datasetId, lens);
  return queryOptions({
    queryKey,
    queryFn: async ({ signal, client }): Promise<AtlasSnapshot> => {
      const previous = client.getQueryData<AtlasSnapshot>(queryKey);
      const headers = previous?.etag ? { "If-None-Match": previous.etag } : undefined;
      try {
        const result = await api.client.GET("/api/v1/datasets/{dataset_id}/atlas", {
          params: {
            path: { dataset_id: datasetId },
            query: lens === "style" ? { lens } : undefined,
            header: headers,
          },
          signal,
        });
        const atlas = await data(Promise.resolve(result));
        return { etag: result.response.headers.get("ETag"), atlas };
      } catch (error) {
        if (previous && isApiError(error) && error.status === 304) return previous;
        throw error;
      }
    },
    refetchInterval: (query) => (query.state.data?.atlas.status === "running" ? ATLAS_POLL_MS : false),
  });
}

export async function runAtlas(
  api: Api,
  datasetId: string,
  body: Partial<AtlasRunRequest> = {},
): Promise<AtlasStateResponse> {
  const lens = body.lens ?? undefined;
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/atlas/run", {
      params: {
        path: { dataset_id: datasetId },
        query: lens ? { lens } : undefined,
      },
      body: { force: false, ...body },
    }),
  );
}

export async function cancelAtlas(api: Api, datasetId: string, lens?: AtlasLens): Promise<AtlasStateResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/atlas/cancel", {
      params: {
        path: { dataset_id: datasetId },
        query: lens ? { lens } : undefined,
      },
    }),
  );
}

export function chunk<T>(items: readonly T[], size: number): T[][] {
  const out: T[][] = [];
  for (let start = 0; start < items.length; start += size) out.push(items.slice(start, start + size));
  return out;
}

async function decideInBatches(
  api: Api,
  datasetId: string,
  path: "/api/v1/datasets/{dataset_id}/atlas/remove" | "/api/v1/datasets/{dataset_id}/atlas/restore",
  assetIds: readonly string[],
): Promise<AtlasDecisionResult> {
  const ids = [...new Set(assetIds)];
  const updatedIds: string[] = [];
  let updated = 0;
  let skipped = 0;
  let processed = 0;
  for (const batch of chunk(ids, ATLAS_ASSET_BATCH)) {
    try {
      const result = await data(
        api.client.POST(path, { params: { path: { dataset_id: datasetId } }, body: { asset_ids: batch } }),
      );
      updated += result.updated;
      skipped += batch.length - result.updated;
      if (Array.isArray(result.updated_asset_ids)) {
        const changed = new Set(result.updated_asset_ids);
        updatedIds.push(...batch.filter((id) => changed.has(id)));
      }
      processed += batch.length;
    } catch (error) {
      return { updated, updatedIds, skipped, failure: { error, unconfirmed: batch.length, unattempted: ids.length - processed - batch.length } };
    }
  }
  return { updated, updatedIds, skipped, failure: null };
}

/** 记为去重阶段的排除（reason=atlas），不动文件。没有图时不发请求。 */
export function removeFromAtlas(api: Api, datasetId: string, assetIds: readonly string[]) {
  return decideInBatches(api, datasetId, "/api/v1/datasets/{dataset_id}/atlas/remove", assetIds);
}

/** 只撤销 reason=atlas 的移除，放回移除前的去重决定；`updated` 是真正放回的张数。 */
export function restoreToAtlas(api: Api, datasetId: string, assetIds: readonly string[]) {
  return decideInBatches(api, datasetId, "/api/v1/datasets/{dataset_id}/atlas/restore", assetIds);
}

/** 标签写法和标签工作室一致：去掉首尾空白、合并空白，逗号分隔多个，去重。 */
export function parseTags(text: string): string[] {
  const tags = text
    .split(/[,，\n]/)
    .map((tag) => tag.replace(/\s+/g, " ").trim())
    .filter((tag) => tag.length > 0 && tag.length <= 512);
  return [...new Set(tags)].slice(0, 200);
}

/** 给选中的图加标签；`dryRun` 时只返回差异样例，不写文件。 */
export async function addAtlasTags(
  api: Api,
  datasetId: string,
  assetIds: readonly string[],
  tags: readonly string[],
  dryRun: boolean,
): Promise<CaptionBatchResult> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/captions/ops", {
      params: { path: { dataset_id: datasetId } },
      body: { asset_ids: [...assetIds], ops: [{ op: "add", tags: [...tags], position: "back" }], dry_run: dryRun, sample_limit: 5 },
    }),
  );
}

export async function undoCaptionBatch(api: Api, batchId: string): Promise<CaptionUndoResponse> {
  return data(api.client.POST("/api/v1/caption-batches/{batch_id}/undo", { params: { path: { batch_id: batchId } } }));
}

/** 移除、恢复、运行之后让地图重新拉取（ETag 会因为输入摘要变化而不同）。不传 lens 时同时失效内容和画风透镜。 */
export function invalidateAtlas(client: QueryClient, datasetId: string, lens?: AtlasLens): Promise<void> {
  if (lens) {
    return client.invalidateQueries({ queryKey: atlasKeys.detail(datasetId, lens), exact: true });
  }
  return client.invalidateQueries({ queryKey: atlasKeys.dataset(datasetId) });
}
