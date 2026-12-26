import { QueryClient } from "@tanstack/svelte-query";
import { describe, expect, it, vi } from "vitest";

import { createApi } from "../client.ts";
import {
  applyCaptionEdit,
  assetContentPath,
  assetThumbnailPath,
  captionBatchesQuery,
  captionKeys,
  captionOps,
  captionsFromTagger,
  captionsQuery,
  proseCaptionsQuery,
  editCaption,
  invalidateCaptions,
  syncCaptionsToGallery,
  undoCaptionBatch,
  type CaptionList,
  type CaptionsSnapshot,
} from "./captions.ts";

const LIST: CaptionList = {
  dataset_id: "d1",
  trigger_word: "sks",
  etag: '"body"',
  items: [
    { asset_id: "a", name: "a.png", state: "normal", text: "sks, 1girl", tags: ["sks", "1girl"], version: "v1" },
    { asset_id: "b", name: "b.png", state: "missing", text: "", tags: [], version: "" },
  ],
};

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

const newClient = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });
const pathname = (request: Request) => new URL(request.url).pathname;

const BATCH = {
  dataset_id: "d1",
  dry_run: false,
  batch_id: "b1",
  stats: { total: 1, changed: 1, new: 0, unchanged: 0, skipped: 0, conflicts: 0, written: 1, failed: 0 },
  samples: [],
  skipped: [],
  conflicts: [],
  failed: [],
};

it("keeps prose text, ETags, versions, history and sync independent of tags", async () => {
  const text = "  First, second.\nThird_line.  ";
  const caption = { ...LIST.items[0]!, tags: [], text, version: "p2", overlay: true };
  const { api, requests } = fakeApi((request) => {
    if (request.method === "PUT") return { status: 200, body: { caption, batch_id: "p" } };
    if (pathname(request).endsWith("/caption-batches")) return { status: 200, body: { items: [] } };
    return { status: 200, body: LIST };
  });
  const client = newClient();
  const tags = await client.fetchQuery(captionsQuery(api, "d1"));
  const prose = proseCaptionsQuery(api, "d1");
  await client.fetchQuery(prose);
  const edit = await editCaption(api, "d1", "a", { text, expected_version: "p1" }, "prose");
  applyCaptionEdit(client, "d1", edit, "prose");
  expect(client.getQueryData(prose.queryKey)).toMatchObject({ etag: null, list: { items: [caption, LIST.items[1]] } });
  expect(client.getQueryData(captionKeys.list("d1"))).toBe(tags);
  await client.fetchQuery(captionBatchesQuery(api, "d1", 5, "prose"));
  await syncCaptionsToGallery(api, "d1", { dry_run: true }, "prose");
  expect(requests[1]?.request.headers.has("If-None-Match")).toBe(false);
  expect(requests[2]?.body).toEqual({ text, expected_version: "p1" });
  expect(requests.map(({ request }) => new URL(request.url).searchParams.get("track"))).toEqual([null, "prose", "prose", "prose", "prose"]);
});
describe("图片地址", () => {
  it("缩略图和原图按 asset id 编码并强制限制缩略图尺寸为 256 或 512", () => {
    expect(assetThumbnailPath("a/b")).toBe("/api/v1/gallery/assets/a%2Fb/thumbnail?size=256");
    expect(assetThumbnailPath("a", 512)).toBe("/api/v1/gallery/assets/a/thumbnail?size=512");
    expect(assetThumbnailPath("a", 128 as 256)).toBe("/api/v1/gallery/assets/a/thumbnail?size=256");
    expect(assetThumbnailPath("a", 1024 as 512)).toBe("/api/v1/gallery/assets/a/thumbnail?size=512");
    expect(assetContentPath("a/b")).toBe("/api/v1/gallery/assets/a%2Fb/content");
  });
});

describe("captionsQuery", () => {
  it("带上一次的 ETag；304 时沿用同一个缓存对象", async () => {
    let calls = 0;
    const { api, requests } = fakeApi(() => {
      calls += 1;
      return calls === 1 ? { status: 200, body: LIST, headers: { ETag: '"v1"' } } : { status: 304 };
    });
    const client = newClient();
    const first = await client.fetchQuery(captionsQuery(api, "d1"));
    expect(first).toEqual({ etag: '"v1"', list: LIST });
    expect(pathname(requests[0]!.request)).toBe("/api/v1/datasets/d1/captions");
    expect(requests[0]!.request.headers.get("If-None-Match")).toBeNull();

    const second = await client.fetchQuery({ ...captionsQuery(api, "d1"), staleTime: 0 });
    expect(requests[1]!.request.headers.get("If-None-Match")).toBe('"v1"');
    expect(second).toBe(first);
  });

  it("响应头没有 ETag 时用响应体里的", async () => {
    const { api } = fakeApi(() => ({ status: 200, body: LIST }));
    expect((await newClient().fetchQuery(captionsQuery(api, "d1"))).etag).toBe('"body"');
    const { api: bare } = fakeApi(() => ({ status: 200, body: { ...LIST, etag: "" } }));
    expect((await newClient().fetchQuery(captionsQuery(bare, "d1"))).etag).toBeNull();
  });

  it("304 时返回此刻的缓存：请求途中写进缓存的编辑不会被盖掉", async () => {
    let release!: () => void;
    const gate = new Promise<void>((resolve) => (release = resolve));
    let calls = 0;
    const api = createApi("http://127.0.0.1:8787", {
      fetchImpl: async () => {
        calls += 1;
        if (calls === 1) {
          return new Response(JSON.stringify(LIST), { status: 200, headers: { "Content-Type": "application/json", ETag: '"v1"' } });
        }
        await gate;
        return new Response(null, { status: 304 });
      },
    });
    const client = newClient();
    await client.fetchQuery(captionsQuery(api, "d1"));
    const refetch = client.fetchQuery({ ...captionsQuery(api, "d1"), staleTime: 0 });
    await vi.waitFor(() => expect(calls).toBe(2));
    applyCaptionEdit(client, "d1", { batch_id: "e1", caption: { asset_id: "a", state: "normal", text: "x", tags: ["x"], version: "v2" } });
    release();
    const snapshot = await refetch;
    expect(snapshot.list.items[0]).toMatchObject({ text: "x", version: "v2" });
    expect(client.getQueryData<CaptionsSnapshot>(captionKeys.list("d1"))).toBe(snapshot);
  });

  it("没有缓存时 304 照常抛出", async () => {
    const { api } = fakeApi(() => ({ status: 304 }));
    await expect(newClient().fetchQuery(captionsQuery(api, "d1"))).rejects.toMatchObject({ status: 304 });
  });
});

describe("captionBatchesQuery", () => {
  it("批次历史带 limit", async () => {
    const { api, requests } = fakeApi(() => ({ status: 200, body: { items: [] } }));
    await expect(newClient().fetchQuery(captionBatchesQuery(api, "d1", 5))).resolves.toEqual([]);
    const url = new URL(requests[0]!.request.url);
    expect(url.pathname).toBe("/api/v1/datasets/d1/caption-batches");
    expect(url.searchParams.get("limit")).toBe("5");
  });

});

describe("写操作", () => {
  it("editCaption / captionOps / captionsFromTagger / undoCaptionBatch", async () => {
    const { api, requests } = fakeApi((request) => {
      const path = pathname(request);
      if (path.endsWith("/undo")) return { status: 200, body: { batch_id: "b1", dataset_id: "d1", stats: {}, conflicts: [], failed: [] } };
      if (request.method === "PUT") return { status: 200, body: { batch_id: "e1", caption: LIST.items[0] } };
      return { status: 200, body: BATCH };
    });
    await editCaption(api, "d1", "a/b", { text: "x", expected_version: "v1" });
    expect(pathname(requests[0]!.request)).toBe("/api/v1/datasets/d1/captions/a%2Fb");
    expect(requests[0]!.body).toEqual({ text: "x", expected_version: "v1" });

    await captionOps(api, "d1", { asset_ids: ["a"], ops: [{ op: "remove", tags: ["hat"] }], dry_run: true });
    expect(pathname(requests[1]!.request)).toBe("/api/v1/datasets/d1/captions/ops");
    expect(requests[1]!.body).toMatchObject({ dry_run: true });

    await captionsFromTagger(api, "d1", { models: ["wd"], mode: "merge", dry_run: false, preview_token: "reviewed" });
    expect(pathname(requests[2]!.request)).toBe("/api/v1/datasets/d1/captions/from-tagger");

    await undoCaptionBatch(api, "b1");
    expect(pathname(requests[3]!.request)).toBe("/api/v1/caption-batches/b1/undo");

    await syncCaptionsToGallery(api, "d1", { dry_run: true, sample_limit: 5 });
    expect(pathname(requests[4]!.request)).toBe("/api/v1/datasets/d1/captions/sync-to-gallery");
    expect(requests[4]!.body).toEqual({ dry_run: true, sample_limit: 5 });
  });

});

describe("缓存", () => {

  it("applyCaptionEdit 把新 caption 写进列表，丢掉旧 ETag", () => {
    const client = newClient();
    applyCaptionEdit(client, "d1", { batch_id: null, caption: { asset_id: "a", state: "normal", text: "x", tags: ["x"], version: "v2" } });
    expect(client.getQueryData(captionKeys.list("d1"))).toBeUndefined();
    client.setQueryData<CaptionsSnapshot>(captionKeys.list("d1"), { etag: '"v1"', list: LIST });
    applyCaptionEdit(client, "d1", { batch_id: "e1", caption: { asset_id: "b", state: "normal", text: "solo", tags: ["solo"], version: "v2" } });
    const snapshot = client.getQueryData<CaptionsSnapshot>(captionKeys.list("d1"))!;
    expect(snapshot.etag).toBeNull();
    expect(snapshot.list.items[0]).toBe(LIST.items[0]);
    expect(snapshot.list.items[1]).toMatchObject({ asset_id: "b", name: "b.png", state: "normal", text: "solo", tags: ["solo"], version: "v2" });
  });

  it("invalidateCaptions 让列表和批次都失效", async () => {
    const client = newClient();
    client.setQueryData(captionKeys.list("d1"), { etag: null, list: LIST });
    client.setQueryData(captionKeys.batches("d1"), []);
    await invalidateCaptions(client, "d1");
    expect(client.getQueryState(captionKeys.list("d1"))?.isInvalidated).toBe(true);
    expect(client.getQueryState(captionKeys.batches("d1"))?.isInvalidated).toBe(true);
  });
});
