import { QueryClient } from "@tanstack/svelte-query";
import { describe, expect, it, vi } from "vitest";

import { createApi } from "../client.ts";
import {
  cancelSubscriptionCheck,
  collectInboxItems,
  createSubscriptions,
  decideInboxItems,
  deleteSubscription,
  invalidateSubscriptions,
  patchSubscription,
  setSubscriptionAutoCheck,
  startSubscriptionCheck,
  subscriptionInboxQuery,
  subscriptionKeys,
  subscriptionRunsQuery,
  subscriptionsQuery,
} from "./subscriptions.ts";

const ORIGIN = "http://127.0.0.1:8787";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: status === 204 ? {} : { "Content-Type": "application/json" },
  });
}

describe("subscriptions API queries", () => {
  it("构造正确的路径、查询参数和 Idempotency-Key 头", async () => {
    const requests: { method: string; url: string; headers: Headers; body: unknown }[] = [];
    const api = createApi(ORIGIN, {
      fetchImpl: async (req) => {
        const text = req.method === "GET" || req.method === "DELETE" ? "" : await req.text();
        requests.push({
          method: req.method,
          url: req.url,
          headers: req.headers,
          body: text ? JSON.parse(text) : null,
        });
        const path = new URL(req.url).pathname;
        if (req.method === "GET" && path.endsWith("/subscriptions")) {
          return jsonResponse({
            items: [],
            summary: { total: 0, enabled: 0, pending_items: 0, queued_items: 0, auto_check: false, active_job_id: null },
          });
        }
        if (req.method === "POST" && path.endsWith("/subscriptions")) {
          return jsonResponse({ created: [], skipped_keys: [] }, 201);
        }
        if (req.method === "PATCH") {
          if (path.endsWith("/subscriptions")) return jsonResponse(null, 204);
          return jsonResponse({ id: "sub1", label: "Renamed" });
        }
        if (req.method === "DELETE") {
          return jsonResponse(null, 204);
        }
        if (path.endsWith("/check")) {
          return jsonResponse({ job_id: "subchk:1", subscription_ids: ["sub1"] }, 202);
        }
        if (path.endsWith("/check/cancel")) {
          return jsonResponse({ cancelled: true, job_id: "subchk:1" });
        }
        if (path.endsWith("/inbox")) {
          return jsonResponse({
            items: [],
            next_cursor: "",
            total: 0,
            counts: { pending: 0, queued: 0, collected: 0, ignored: 0 },
          });
        }
        if (path.endsWith("/inbox/collect")) {
          return jsonResponse({
            batch_id: "b1",
            queued_count: 1,
            reused_count: 1,
            skipped_count: 0,
            item_ids: ["i1", "i2"],
          });
        }
        if (path.endsWith("/inbox/decision")) {
          return jsonResponse({ changed_count: 1, item_ids: ["i1"] });
        }
        if (path.endsWith("/runs")) {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    const client = new QueryClient();
    await client.fetchQuery(subscriptionsQuery(api, "ds1"));

    await createSubscriptions(api, "ds1", {
      sources: [
        {
          source: {
            id: "danbooru:search:frieren",
            site: "danbooru",
            kind: "search",
            label: "frieren",
            query: "frieren",
            unit_kind: "post",
            default_mode: "top_n",
            default_top_n: 50,
          },
          init_baseline: "from_head",
          seed_head_ids: ["100", "99"],
        },
      ],
      skip_existing: true,
    });

    await patchSubscription(api, "ds1", "sub1", { label: "Renamed", enabled: false });
    await deleteSubscription(api, "ds1", "sub1");
    await startSubscriptionCheck(api, "ds1", { subscription_ids: ["sub1"], mode: "resume" });
    await cancelSubscriptionCheck(api, "ds1", { job_id: "subchk:1" });

    const inboxQ = subscriptionInboxQuery(api, "ds1", { status: "ignored", subscriptionId: "sub1" }, 30);
    if (typeof inboxQ.queryFn === "function") {
      await inboxQ.queryFn({
        client,
        queryKey: inboxQ.queryKey,
        pageParam: "c2",
        signal: new AbortController().signal,
        direction: "forward",
        meta: undefined,
      });
    }

    await collectInboxItems(api, "ds1", { item_ids: ["i1", "i2"] }, "sub-collect-key-1");
    await decideInboxItems(api, "ds1", { item_ids: ["i1"], action: "ignore" });

    await client.fetchQuery(subscriptionRunsQuery(api, "ds1", "sub1"));
    await setSubscriptionAutoCheck(api, "ds1", true);
    expect(requests.at(-1)?.body).toEqual({ auto_check: true });

    expect(requests.map((r) => `${r.method} ${new URL(r.url).pathname}`)).toEqual([
      "GET /api/v1/datasets/ds1/subscriptions",
      "POST /api/v1/datasets/ds1/subscriptions",
      "PATCH /api/v1/datasets/ds1/subscriptions/sub1",
      "DELETE /api/v1/datasets/ds1/subscriptions/sub1",
      "POST /api/v1/datasets/ds1/subscriptions/check",
      "POST /api/v1/datasets/ds1/subscriptions/check/cancel",
      "GET /api/v1/datasets/ds1/subscriptions/inbox",
      "POST /api/v1/datasets/ds1/subscriptions/inbox/collect",
      "POST /api/v1/datasets/ds1/subscriptions/inbox/decision",
      "GET /api/v1/datasets/ds1/subscriptions/sub1/runs",
      "PATCH /api/v1/datasets/ds1/subscriptions",
    ]);

    const inboxUrl = new URL(requests[6]!.url);
    expect(inboxUrl.searchParams.get("status")).toBe("ignored");
    expect(inboxUrl.searchParams.get("subscription_id")).toBe("sub1");
    expect(inboxUrl.searchParams.get("cursor")).toBe("c2");
    expect(inboxUrl.searchParams.get("limit")).toBe("30");

    expect(requests[7]!.headers.get("Idempotency-Key")).toBe("sub-collect-key-1");
  });

  it("invalidateSubscriptions 精准失效订阅与可选数据集详情键", () => {
    const client = new QueryClient();
    const spy = vi.spyOn(client, "invalidateQueries").mockResolvedValue();
    invalidateSubscriptions(client, "ds1", true);
    expect(spy).toHaveBeenCalledWith({ queryKey: subscriptionKeys.all("ds1") });
    expect(spy).toHaveBeenCalledTimes(3);
  });
});
