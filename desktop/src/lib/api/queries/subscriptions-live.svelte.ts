import { useQueryClient } from "@tanstack/svelte-query";

import { useEvent } from "#lib/events/context.svelte.ts";

import { invalidateSubscriptions } from "./subscriptions.ts";

/**
 * 订阅数据集订阅源实时事件（`dataset.subscriptions.updated` 与 `resync`），
 * 收到后刷新当前数据集的订阅列表、待审箱和检查记录。只能在组件初始化时调用。
 */
export function useSubscriptionEvents(id: () => string): void {
  const client = useQueryClient();
  useEvent("dataset.subscriptions.updated", (event) => {
    if (event.dataset_id !== id()) return;
    invalidateSubscriptions(client, event.dataset_id, event.reason === "inbox_changed");
  });
  useEvent("resync", () => {
    const datasetId = id();
    if (datasetId) invalidateSubscriptions(client, datasetId);
  });
}
