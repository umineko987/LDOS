import { describe, expect, it, vi } from "vitest";

import { createApi } from "../client.ts";
import { ApiError } from "../errors.ts";
import {
  applyCleanQueryFilter,
  browseCollect,
  countCollect,
  collectMediaUrl,
  createCollectSubmitTracker,
  parseCollectBackfillParams,
  resolveCollect,
  submitCollect,
  type CollectSubmitRequest,
} from "./collect.ts";

const origin = "http://127.0.0.1:8787";

function mockApi(...responses: Response[]) {
  const fetchImpl = vi.fn<(request: Request) => Promise<Response>>();
  for (const res of responses) fetchImpl.mockResolvedValueOnce(res);
  return { api: createApi(origin, { fetchImpl }), fetchImpl };
}

describe("collect api queries", () => {
  it("resolves, browses, and submits with idempotency header", async () => {
    const resolved = {
      resolved_mode: "keyword",
      sources: [
        {
          id: "danbooru:search:hatsune_miku",
          site: "danbooru",
          kind: "search",
          label: "hatsune_miku",
          query: "hatsune_miku",
          unit_kind: "post",
          default_mode: "top_n",
          default_top_n: 50,
        },
      ],
      site_statuses: [{ site: "danbooru", authorized: true, state: "ready", summary: "ok" }],
      warnings: [],
    };
    const browsed = {
      source: resolved.sources[0],
      items: [],
      next_cursor: "",
      warnings: [],
    };
    const submitted = {
      batch_id: "batch-42",
      queued_sources: 1,
      queued_count: 50,
      reused_count: 0,
      skipped_count: 0,
    };

    const { api, fetchImpl } = mockApi(
      Response.json(resolved),
      Response.json(browsed),
      Response.json(submitted),
    );

    expect(await resolveCollect(api, "ds/1", { input: "hatsune_miku", sites: ["danbooru"] })).toEqual(resolved);
    expect(await browseCollect(api, "ds/1", { source: resolved.sources[0], limit: 48 })).toEqual(browsed);

    const req: CollectSubmitRequest = {
      sources: [{ source: resolved.sources[0], range: { mode: "top_n", top_n: 50 } }],
    };
    expect(await submitCollect(api, "ds/1", req, "collect-key-1")).toEqual(submitted);

    expect(fetchImpl).toHaveBeenCalledTimes(3);
    const submitCall = fetchImpl.mock.calls[2][0];
    expect(submitCall.url).toBe(`${origin}/api/v1/datasets/ds%2F1/collect/submit`);
    expect(submitCall.headers.get("Idempotency-Key")).toBe("collect-key-1");
  });

  it("fetches a deferred Danbooru search count without rebrowsing", async () => {
    const source = { id: "d", site: "danbooru", kind: "search", label: "tag", query: "tag", unit_kind: "post", default_mode: "all" };
    const { api, fetchImpl } = mockApi(Response.json({ total: null }));
    expect(await countCollect(api, "ds/1", { source })).toEqual({ total: null });
    const request = fetchImpl.mock.calls[0][0];
    expect(request.url).toBe(`${origin}/api/v1/datasets/ds%2F1/collect/count`);
    expect(await request.json()).toEqual({ source });
  });

  it("propagates ApiError on failure", async () => {
    const { api } = mockApi(
      Response.json(
        { error: { code: "invalid_collect_input", message: "bad input", details: null, request_id: "req-1" } },
        { status: 422 },
      ),
    );
    await expect(resolveCollect(api, "ds-1", { input: "" })).rejects.toBeInstanceOf(ApiError);
  });

  it("restricts collectMediaUrl to local signed proxy paths", () => {
    const { api } = mockApi();
    expect(collectMediaUrl(api, "/api/v1/collect/media/abc.sig")).toBe(`${origin}/api/v1/collect/media/abc.sig`);
    expect(collectMediaUrl(api, "https://evil.example/a.jpg")).toBeNull();
    expect(collectMediaUrl(api, null)).toBeNull();
  });

  it("replays the first HTTP body and key after a delayed count, but not after an edit or repaste", async () => {
    let seq = 0;
    const tracker = createCollectSubmitTracker(() => `collect-key-${++seq}`);
    const req: CollectSubmitRequest = {
      sources: [{
        source: { id: "s1", site: "danbooru", query: "tag", kind: "search", label: "A", unit_kind: "post", default_mode: "top_n", total: null },
        range: { mode: "top_n", top_n: 50 },
      }],
    };
    const { api, fetchImpl } = mockApi();
    fetchImpl.mockRejectedValueOnce(new Error("response lost")).mockResolvedValueOnce(Response.json({ batch_id: "original" }));
    const first = tracker.attemptFor(req);
    await expect(submitCollect(api, "ds", first.body, first.key)).rejects.toThrow("network_error");
    req.sources[0].source.total = 3;
    const retry = tracker.attemptFor(req);
    await expect(submitCollect(api, "ds", retry.body, retry.key)).resolves.toEqual({ batch_id: "original" });
    const [[sent], [resent]] = fetchImpl.mock.calls;
    expect(sent.headers.get("Idempotency-Key")).toBe("collect-key-1");
    expect(resent.headers.get("Idempotency-Key")).toBe("collect-key-1");
    expect(await resent.clone().text()).toBe(await sent.clone().text());
    expect((await resent.json()).sources[0].source.total).toBeNull();

    req.sources[0].range.top_n = 20;
    expect(tracker.attemptFor(req)).toEqual({ body: req, key: "collect-key-2" });
    tracker.reset();
    expect(tracker.attemptFor(req)).toEqual({ body: req, key: "collect-key-3" });
  });

  it("passes entity_kind and dataset_kind to resolveCollect and parses backfill/clean filters", async () => {
    const resolved = {
      resolved_mode: "keyword",
      resolved_entity: {
        kind: "character" as const,
        canonical_tag: "hatsune_miku",
        base_prior_tier: "strong" as const,
        danbooru_count: 120000,
        solo_count: 80000,
        other_names: ["初音ミク", "初音未来"],
      },
      entity_candidates: [],
      sources: [],
      site_statuses: [],
      warnings: [],
    };
    const { api, fetchImpl } = mockApi(Response.json(resolved));
    const res = await resolveCollect(api, "ds-1", {
      input: "初音未来",
      sites: ["danbooru"],
      entity_kind: "character",
      dataset_kind: "character",
    });
    expect(res.resolved_entity?.canonical_tag).toBe("hatsune_miku");
    expect(await fetchImpl.mock.calls[0][0].json()).toEqual({
      input: "初音未来",
      sites: ["danbooru"],
      entity_kind: "character",
      dataset_kind: "character",
    });

    expect(applyCleanQueryFilter("hatsune_miku solo", true)).toBe("hatsune_miku solo -comic -4koma -monochrome -chibi");
    expect(applyCleanQueryFilter("hatsune_miku -comic -chibi", true)).toBe("hatsune_miku -comic -chibi -4koma -monochrome");
    expect(applyCleanQueryFilter("hatsune_miku -comic -4koma -monochrome -chibi solo", false)).toBe("hatsune_miku solo");

    expect(parseCollectBackfillParams("", "#/datasets/d1/collect/online?q=miku+full_body&kind=character&site=danbooru")).toEqual({
      q: "miku full_body",
      kind: "character",
      site: "danbooru",
    });
    expect(parseCollectBackfillParams("?q=ask&kind=artist", "")).toEqual({
      q: "ask",
      kind: "artist",
      site: null,
    });
  });
});
