<script lang="ts">
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { untrack } from "svelte";
  import { useApi } from "#lib/api/context.ts";
  import { captionsQuery } from "#lib/api/queries/captions.ts";
  import type { CollectSubmitResponse } from "#lib/api/queries/collect.ts";
  import {
    datasetCrawlsQuery,
    datasetRootsQuery,
  } from "#lib/api/queries/datasets.ts";
  import { libraryScanQuery, librarySourceQuery } from "#lib/api/queries/library.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import GuideLink from "#lib/components/ai/guide-link.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";

  let {
    dataset,
    result,
    before,
    onjobs,
    onback,
  }: {
    dataset: string;
    result: CollectSubmitResponse;
    before?: Set<string>;
    onjobs: (batch: string) => void;
    onback: () => void;
  } = $props();
  const client = useQueryClient();
  const api = useApi();
  let delta = $state.raw<{ count: number; missing: string[]; unknown: number }>();
  let checking = $state(false);
  let unverified = $state(false);
  let recheckAgain = false;
  const batchId = $derived(result.batch_id);
  const crawls = createQuery(() => ({
    ...datasetCrawlsQuery(api, dataset),
    enabled: !!result.batch_id,
    staleTime: 0,
    refetchOnMount: "always",
    refetchInterval: (query) => {
      const entry = query.state.data?.find((row) => row.batch_id === result.batch_id);
      return query.state.status === "error" || (entry && entry.state !== "pending") ? false : 3000;
    },
  }));
  const crawl = $derived(
    result.batch_id && crawls.isFetchedAfterMount && !crawls.isFetching && !crawls.isError
      ? crawls.data?.find((row) => row.batch_id === result.batch_id)
      : undefined,
  );
  const roots = createQuery(() => ({
    ...datasetRootsQuery(api, dataset),
    enabled: !!result.batch_id && crawl?.state === "attached" && crawl.root_id !== null,
    staleTime: 0,
    refetchOnMount: "always",
    refetchInterval: (query) => {
      if (query.state.status === "error" || !crawl?.root_id) return false;
      const found = query.state.data?.some((root) => root.root_id === crawl.root_id);
      return found ? false : 3000;
    },
  }));
  const root = $derived(
    crawl?.root_id && roots.isFetched && !roots.isFetching && !roots.isError
      ? roots.data?.find((entry) => entry.root_id === crawl.root_id)
      : undefined,
  );
  const sourceId = $derived(root?.source_id);
  const scan = createQuery(() => ({
    ...libraryScanQuery(api, sourceId ?? ""),
    enabled: !!result.batch_id && !!sourceId,
    staleTime: 0,
    refetchOnMount: "always",
    refetchInterval: (query) => {
      const status = query.state.data?.state;
      if (query.state.status === "error" || status === "idle" || status === "failed" || status === "succeeded") {
        return false;
      }
      return 3000;
    },
  }));
  const source = createQuery(() => ({
    ...librarySourceQuery(api, sourceId ?? ""),
    enabled: !!result.batch_id
      && !!sourceId
      && scan.isFetched
      && !scan.isFetching
      && !scan.isError
      && scan.data?.source_id === sourceId
      && scan.data?.state === "idle",
    staleTime: 0,
    refetchOnMount: "always",
  }));
  const crawlFailed = $derived(crawl?.state === "failed");
  const emptyAttachment = $derived(!!result.batch_id && crawl?.state === "attached" && crawl.root_id === null);
  const freshScan = $derived(
    !!sourceId && scan.isFetched && !scan.isFetching && !scan.isError && scan.data?.source_id === sourceId
      ? scan.data
      : undefined,
  );
  const indexedSource = $derived(
    !!sourceId && source.isFetched && !source.isFetching && !source.isError && source.data?.source_id === sourceId
      ? source.data
      : undefined,
  );
  const scanReady = $derived(
    freshScan?.state === "succeeded"
      || (freshScan?.state === "idle" && indexedSource?.last_scanned_at != null),
  );
  const ready = $derived(!result.batch_id || emptyAttachment || scanReady);
  const statusFailed = $derived(
    crawls.isError || roots.isError || source.isError || scan.isError || crawlFailed
      || freshScan?.state === "failed"
      || (!!crawl?.root_id && roots.isFetched && !roots.isFetching && !roots.isError && !root)
      || (freshScan?.state === "idle" && indexedSource && indexedSource.last_scanned_at == null),
  );

  $effect(() => {
    if (ready) untrack(() => void recheck());
  });

  async function refreshStatus() {
    if (!result.batch_id) return;
    await crawls.refetch();
    if (crawl?.state === "attached" && crawl.root_id !== null) await roots.refetch();
  }

  async function refreshAfterMembershipEvent() {
    if (result.batch_id) await refreshStatus();
    else await recheck();
  }

  async function retryVerification() {
    if (result.batch_id) {
      await refreshStatus();
      if (!ready) unverified = true;
    } else {
      await recheck();
    }
  }

  useEvent("dataset.updated", (event) => {
    if (event.dataset_id === dataset && !["updated", "captions", "hashing"].includes(event.reason ?? "")) {
      void refreshAfterMembershipEvent();
    }
  });
  useEvent("resync", () => void refreshAfterMembershipEvent());

  // A crawl's attached state can precede the source index scan. Use only fresh
  // status for this submitted batch; a missing root or failed scan stays unverified.
  async function snapshot() {
    const captions = await client.fetchQuery({ ...captionsQuery(api, dataset), staleTime: 0, retry: false });
    return captions.list.items;
  }
  async function recheck() {
    if (checking) {
      recheckAgain = true;
      return;
    }
    if (!before || !ready) {
      unverified = true;
      return;
    }
    checking = true;
    unverified = false;
    try {
      const added = (await snapshot()).filter((item) => !before.has(item.asset_id));
      const readable = added.filter((item) => ["normal", "blank", "missing"].includes(item.state));
      delta = {
        count: added.length,
        missing: readable.filter((item) => !item.tags.length).map((item) => item.asset_id),
        unknown: added.length - readable.length,
      };
    } catch {
      unverified = true;
    } finally {
      checking = false;
      if (recheckAgain) {
        recheckAgain = false;
        void recheck();
      }
    }
  }
</script>

<section class="flex min-h-0 flex-1 flex-col" data-testid="backfill-result">
  <header class="flex items-center gap-3 border-b border-line p-4">
    <Button onclick={onback} data-testid="backfill-return">{m.ai_search_back()}</Button>
    <h2 class="text-sm font-medium">{m.guide_online()}</h2>
  </header>
  <div
    class="min-h-0 flex-1 space-y-3 overflow-y-auto p-6 text-[13px] text-fg2"
    aria-live="polite"
    data-testid="backfill-tracking"
  >
    <p>
      {m.ai_search_summary({ queued: result.queued_count, reused: result.reused_count, skipped: result.skipped_count })}
    </p>
    {#if crawlFailed}
      <p class="text-danger">{m.ai_search_attach_error()}</p>
    {:else if statusFailed || unverified}
      <p role="status" class="text-warn">{m.ai_search_checks_failed()}</p>
      {#if before}<Button size="sm" disabled={checking} onclick={retryVerification}>
          {checking ? m.collect_v2_loading() : m.ai_search_recheck()}
        </Button>{/if}
    {:else if !ready}
      <p role="status">{m.ai_search_indexing()}</p>
    {:else}
      {#if delta}
        <p class="text-fg">{m.ai_search_delta({ count: delta.count })}</p>
        <p class:text-warn={!!delta.missing.length}>{m.ai_search_no_tags({ count: delta.missing.length })}</p>
        {#if delta.missing.length}
          <GuideLink
            to="studio"
            {dataset}
            ids={delta.missing}
            label={m.ai_view_images({ count: delta.missing.length })}
          />
        {/if}
        {#if delta.unknown}<p class="text-warn">{m.ai_search_unreadable({ count: delta.unknown })}</p>{/if}
      {/if}
      <div class="flex flex-wrap items-center gap-4">
        <GuideLink to="tag" {dataset} />
        {#if before}<Button size="sm" disabled={checking} onclick={retryVerification}>
            {checking ? m.collect_v2_loading() : m.ai_search_recheck()}
          </Button>{/if}
      </div>
    {/if}
    {#if batchId}<Button onclick={() => onjobs(batchId)}>{m.collect_crawl_view()}</Button>{/if}
  </div>
</section>
