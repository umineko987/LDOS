// 数据集订阅采集源与新增待审箱查询：/api/v1/datasets/{dataset_id}/subscriptions*
// 直接绑定 schema.d.ts 生成的类型，收到 `dataset.subscriptions.updated` SSE 事件时失效。

import { infiniteQueryOptions, queryOptions, type QueryClient } from "@tanstack/svelte-query";

import { data, idempotent, type Api } from "../client.ts";
import type { components } from "../schema";
import { datasetKeys } from "./datasets.ts";

type Schemas = components["schemas"];

export type SubscriptionView = Schemas["SubscriptionView"];
export type SubscriptionSummary = Schemas["SubscriptionSummary"];
export type SubscriptionListResponse = Schemas["SubscriptionListResponse"];
export type SubscriptionCreateItem = Schemas["SubscriptionCreateItem"];
export type SubscriptionBatchCreateRequest = Schemas["SubscriptionBatchCreateRequest"];
export type SubscriptionBatchCreateResponse = Schemas["SubscriptionBatchCreateResponse"];
export type SubscriptionPatchRequest = Schemas["SubscriptionPatchRequest"];
export type SubscriptionCheckRequest = Schemas["SubscriptionCheckRequest"];
export type SubscriptionCheckStartResponse = Schemas["SubscriptionCheckStartResponse"];
export type SubscriptionCheckCancelRequest = Schemas["SubscriptionCheckCancelRequest"];
export type SubscriptionCheckCancelResponse = Schemas["SubscriptionCheckCancelResponse"];
export type SubscriptionInboxItem = Schemas["SubscriptionInboxItem"];
export type SubscriptionInboxCounts = Schemas["SubscriptionInboxCounts"];
export type SubscriptionInboxResponse = Schemas["SubscriptionInboxResponse"];
export type SubscriptionInboxCollectRequest = Schemas["SubscriptionInboxCollectRequest"];
export type SubscriptionInboxCollectResponse = Schemas["SubscriptionInboxCollectResponse"];
export type SubscriptionInboxDecisionRequest = Schemas["SubscriptionInboxDecisionRequest"];
export type SubscriptionInboxDecisionResponse = Schemas["SubscriptionInboxDecisionResponse"];
export type SubscriptionRunView = Schemas["SubscriptionRunView"];
export type SubscriptionRunListResponse = Schemas["SubscriptionRunListResponse"];

export type InboxStatus = "pending" | "queued" | "collected" | "ignored";

export interface SubscriptionInboxFilter {
  readonly status?: InboxStatus;
  readonly subscriptionId?: string | null;
  readonly site?: string | null;
}

export const INBOX_PAGE_SIZE = 60;
export const INBOX_ACTION_LIMIT = 500;

function inboxFilterKey(filter: SubscriptionInboxFilter) {
  return {
    status: filter.status ?? "pending",
    subscriptionId: filter.subscriptionId || null,
    site: filter.site || null,
  };
}

export const subscriptionKeys = {
  all: (datasetId: string) => [...datasetKeys.dataset(datasetId), "subscriptions"] as const,
  list: (datasetId: string) => [...subscriptionKeys.all(datasetId), "list"] as const,
  inboxAll: (datasetId: string) => [...subscriptionKeys.all(datasetId), "inbox"] as const,
  inbox: (datasetId: string, filter: SubscriptionInboxFilter = {}) =>
    [...subscriptionKeys.inboxAll(datasetId), inboxFilterKey(filter)] as const,
  runs: (datasetId: string, subscriptionId: string) =>
    [...subscriptionKeys.all(datasetId), "runs", subscriptionId] as const,
};

export function subscriptionsQuery(api: Api, datasetId: string) {
  return queryOptions({
    queryKey: subscriptionKeys.list(datasetId),
    queryFn: ({ signal }) =>
      data(
        api.client.GET("/api/v1/datasets/{dataset_id}/subscriptions", {
          params: { path: { dataset_id: datasetId } },
          signal,
        }),
      ),
  });
}

export function subscriptionInboxQuery(
  api: Api,
  datasetId: string,
  filter: SubscriptionInboxFilter = {},
  limit = INBOX_PAGE_SIZE,
) {
  const key = inboxFilterKey(filter);
  return infiniteQueryOptions({
    queryKey: subscriptionKeys.inbox(datasetId, filter),
    initialPageParam: "" as string,
    getNextPageParam: (last: SubscriptionInboxResponse) => (last.next_cursor ? last.next_cursor : undefined),
    queryFn: ({ pageParam, signal }) =>
      data(
        api.client.GET("/api/v1/datasets/{dataset_id}/subscriptions/inbox", {
          params: {
            path: { dataset_id: datasetId },
            query: {
              status: key.status,
              subscription_id: key.subscriptionId ?? undefined,
              site: key.site ?? undefined,
              cursor: pageParam || undefined,
              limit,
            },
          },
          signal,
        }),
      ),
  });
}

export function subscriptionRunsQuery(api: Api, datasetId: string, subscriptionId: string) {
  return queryOptions({
    queryKey: subscriptionKeys.runs(datasetId, subscriptionId),
    queryFn: async ({ signal }) =>
      (
        await data(
          api.client.GET("/api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}/runs", {
            params: { path: { dataset_id: datasetId, subscription_id: subscriptionId } },
            signal,
          }),
        )
      ).items,
  });
}

export function createSubscriptions(
  api: Api,
  datasetId: string,
  body: SubscriptionBatchCreateRequest,
  signal?: AbortSignal,
): Promise<SubscriptionBatchCreateResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/subscriptions", {
      params: { path: { dataset_id: datasetId } },
      body,
      signal,
    }),
  );
}

export async function setSubscriptionAutoCheck(api: Api, datasetId: string, enabled: boolean): Promise<void> {
  await api.client.PATCH("/api/v1/datasets/{dataset_id}/subscriptions", {
    params: { path: { dataset_id: datasetId } },
    body: { auto_check: enabled },
  });
}

export function patchSubscription(
  api: Api,
  datasetId: string,
  subscriptionId: string,
  body: SubscriptionPatchRequest,
  signal?: AbortSignal,
): Promise<SubscriptionView> {
  return data(
    api.client.PATCH("/api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}", {
      params: { path: { dataset_id: datasetId, subscription_id: subscriptionId } },
      body,
      signal,
    }),
  );
}

export async function deleteSubscription(
  api: Api,
  datasetId: string,
  subscriptionId: string,
  signal?: AbortSignal,
): Promise<void> {
  await api.client.DELETE("/api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}", {
    params: { path: { dataset_id: datasetId, subscription_id: subscriptionId } },
    signal,
  });
}

export function startSubscriptionCheck(
  api: Api,
  datasetId: string,
  body: SubscriptionCheckRequest = {},
  signal?: AbortSignal,
): Promise<SubscriptionCheckStartResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/subscriptions/check", {
      params: { path: { dataset_id: datasetId } },
      body,
      signal,
    }),
  );
}

export function cancelSubscriptionCheck(
  api: Api,
  datasetId: string,
  body: SubscriptionCheckCancelRequest,
  signal?: AbortSignal,
): Promise<SubscriptionCheckCancelResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/subscriptions/check/cancel", {
      params: { path: { dataset_id: datasetId } },
      body,
      signal,
    }),
  );
}

export function collectInboxItems(
  api: Api,
  datasetId: string,
  body: SubscriptionInboxCollectRequest,
  idempotencyKey: string,
  signal?: AbortSignal,
): Promise<SubscriptionInboxCollectResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/subscriptions/inbox/collect", {
      params: { path: { dataset_id: datasetId }, header: idempotent(idempotencyKey) },
      body,
      signal,
    }),
  );
}

export function decideInboxItems(
  api: Api,
  datasetId: string,
  body: SubscriptionInboxDecisionRequest,
  signal?: AbortSignal,
): Promise<SubscriptionInboxDecisionResponse> {
  return data(
    api.client.POST("/api/v1/datasets/{dataset_id}/subscriptions/inbox/decision", {
      params: { path: { dataset_id: datasetId } },
      body,
      signal,
    }),
  );
}

export function invalidateSubscriptions(client: QueryClient, datasetId: string, includeDatasetDetail = false): Promise<void> {
  const refresh = client.invalidateQueries({ queryKey: subscriptionKeys.all(datasetId) });
  if (includeDatasetDetail) {
    void client.invalidateQueries({ queryKey: datasetKeys.detail(datasetId) });
    void client.invalidateQueries({ queryKey: datasetKeys.crawls(datasetId) });
  }
  return refresh;
}
