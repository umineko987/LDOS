<script lang="ts">
  import ArrowLeft from "@lucide/svelte/icons/arrow-left";
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import { createInfiniteQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onDestroy, onMount } from "svelte";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { invalidateCaptions } from "#lib/api/queries/captions.ts";
  import { applyFunnel, datasetKeys, datasetMembersQuery, decideMembers, type DatasetMember } from "#lib/api/queries/datasets.ts";
  import { exportKeys } from "#lib/api/queries/exports.ts";
  import { invalidateCandidates } from "#lib/api/queries/tagger.ts";
  import { ThumbCell } from "#lib/components/grid/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useWorkspace } from "./workspace.svelte.ts";

  let { dataset, stage, origin, ids, title, onback, onchanged }: {
    dataset: string;
    stage: "collect" | "tag" | "export";
    origin: "auto" | "user";
    ids: readonly string[];
    title: string;
    onback: () => void;
    onchanged: () => void;
  } = $props();

  const api = useApi();
  const client = useQueryClient();
  const workspace = useWorkspace();
  const requested = $derived(new Set(ids));
  const members = createInfiniteQuery(() => ({
    ...datasetMembersQuery(api, dataset, { stage, decision: "excluded" }),
    refetchOnMount: "always" as const,
    retry: false,
  }));
  const decision = (member: DatasetMember) => member.decisions.find((d) => d.stage === stage);
  const available = (member: DatasetMember) => member.lifecycle_state === "active" && member.dedup_visibility !== "excluded";
  const matches = $derived.by(() => {
    const found = new Map<string, DatasetMember>();
    for (const page of members.data?.pages ?? []) {
      for (const member of page.items) {
        if (!requested.has(member.asset_id)) continue;
        const item = decision(member);
        if (item?.decision === "exclude" && item.origin === origin) found.set(member.asset_id, member);
      }
    }
    return found;
  });

  // A server page can contain only other origins or IDs outside the inspection sample.
  const pageSize = 24;
  let page = $state(0);
  const offset = $derived(page * pageSize);
  const visible = $derived.by(() => {
    const rows: DatasetMember[] = [];
    let index = 0;
    for (const member of matches.values()) {
      if (index++ < offset) continue;
      rows.push(member);
      if (rows.length === pageSize) break;
    }
    return rows;
  });
  const more = $derived(members.hasNextPage && matches.size < requested.size);
  let restoring = $state("");
  let error = $state("");
  let restored = $state("");
  let back = $state<HTMLElement | null>(null);
  let mounted = true;
  onMount(() => back?.focus());
  onDestroy(() => (mounted = false));
  $effect(() => {
    if (restoring || members.isFetching || members.isError || members.isPaused) return;
    if (more && matches.size <= offset + pageSize) void members.fetchNextPage();
    else if (page && offset >= matches.size) page = Math.max(0, Math.ceil(matches.size / pageSize) - 1);
  });

  function reload() {
    error = restored = "";
    void members.refetch();
  }

  async function restore(member: DatasetMember) {
    if (restoring || members.isFetching || members.isError || members.isPaused || matches.get(member.asset_id) !== member) return;
    restoring = member.asset_id;
    error = restored = "";
    try {
      // The sheet may outlive this decision. Never act on a replacement discovered during refresh.
      await members.refetch({ throwOnError: true });
      if (!mounted || !workspace.open || workspace.route?.dataset_id !== dataset) return;
      const current = matches.get(member.asset_id);
      if (members.isFetching || members.isPaused || !current || !available(current) ||
        current.content_version !== member.content_version || current.image_revision !== member.image_revision ||
        decision(current)?.reason !== decision(member)?.reason) {
        error = m.ai_target_unavailable();
        return;
      }
      const result = await decideMembers(api, dataset, {
        stage, asset_ids: [member.asset_id], decision: origin === "auto" ? "approve" : "clear", reason: "",
      });
      applyFunnel(client, result.funnel);
      if (result.updated) restored = m.ai_diagnostics_review_restored({ name: member.name });
      else error = m.ai_target_unavailable();
      if (mounted) onchanged();
      void client.invalidateQueries({ queryKey: datasetKeys.list() });
      void client.invalidateQueries({ queryKey: exportKeys.preflight(dataset) });
      void invalidateCaptions(client, dataset);
      void invalidateCandidates(client, dataset);
      await client.invalidateQueries({ queryKey: datasetKeys.membersAll(dataset) });
    } catch (cause) {
      error = apiErrorMessage(cause);
    } finally {
      restoring = "";
    }
  }
</script>

<section class="flex min-h-0 min-w-0 flex-1 flex-col px-4 text-xs" data-testid="inspection-exclusions" aria-label={title}>
  {#key page}
    <div class="min-h-0 flex-1 scroll-pt-12 overflow-y-auto overscroll-contain pb-3">
      <div class="sticky top-0 z-10 flex items-center justify-between gap-2 bg-bg1 py-2">
        <Button bind:ref={back} variant="ghost" size="sm" disabled={!!restoring} onclick={onback}>
          <ArrowLeft />{m.ai_diagnostics_review_back()}
        </Button>
        <Button variant="ghost" size="icon" aria-label={m.ai_refresh()} disabled={!!restoring || members.isFetching} onclick={reload}>
          <RefreshCw />
        </Button>
      </div>
      <h3 class="mb-1 text-sm font-medium">{title}</h3>
      <p class="text-fg2">{m.ai_diagnostics_review_scope({ count: requested.size })}</p>
      {#if restored}<p role="status" class="mt-2 line-clamp-2 wrap-anywhere text-ok" title={restored}>{restored}</p>{/if}
      {#if members.isError || members.isPaused}
        <div class="mt-2 flex items-center justify-between gap-2" role="alert">
          <span class="wrap-anywhere text-danger">{members.isPaused ? m.library_state_offline() : apiErrorMessage(members.error)}</span>
          <Button variant="outline" size="sm" onclick={reload}>{m.common_retry()}</Button>
        </div>
      {:else if error}
        <p role="alert" class="mt-2 wrap-anywhere text-danger">{error}</p>
      {/if}
      {#if members.isFetching && !restoring}
        <p role="status" class="mt-2 text-fg3">{m.ai_diagnostics_loading()}</p>
      {:else if !matches.size && !more && !members.isError && !members.isPaused && !restoring && !error}
        <p role="status" class="mt-2 text-fg2">{m.ai_diagnostics_review_empty()}</p>
      {/if}
      <ul class="mt-3 divide-y divide-line border-t border-line" aria-busy={members.isFetching}>
        {#each visible as member (member.asset_id)}
          <li class="flex items-center gap-3 py-2 pr-1" data-asset={member.asset_id}>
            <div class="size-16 shrink-0 overflow-hidden rounded-sm bg-bg0">
              <ThumbCell
                src={available(member) ? api.resourceUrl(member.thumbnail_url) : null}
                imageWidth={member.width}
                imageHeight={member.height}
                fit="contain"
                alt={member.name}
              />
            </div>
            <div class="min-w-0 flex-1 space-y-1 wrap-anywhere select-text">
              <p class="line-clamp-2" title={member.name}>{member.name}</p>
              {#if member.relative_path !== member.name}
                <p class="line-clamp-2 text-2xs text-fg3" title={member.relative_path}>{member.relative_path}</p>
              {/if}
              {#if !available(member)}<p class="text-warn">{m.ai_diagnostics_review_unavailable()}</p>{/if}
            </div>
            <Button variant="outline" size="sm" disabled={!!restoring || members.isFetching || members.isError || members.isPaused || !available(member)}
              aria-label={m.ai_diagnostics_review_restore({ name: member.name })} onclick={() => restore(member)}>{m.collect_restore()}</Button>
          </li>
        {/each}
      </ul>
    </div>
  {/key}
  {#if page || matches.size > pageSize}
    <div class="flex shrink-0 items-center justify-between gap-2 border-t border-line py-2">
      <Button variant="outline" size="sm" disabled={!page || !!restoring} onclick={() => page--}>{m.crawl_tasks_previous()}</Button>
      <span role="status" class="tabular-nums">{offset + 1}–{offset + visible.length}</span>
      <Button variant="outline" size="sm" disabled={matches.size <= offset + pageSize || !!restoring} onclick={() => page++}>{m.crawl_tasks_next()}</Button>
    </div>
  {/if}
</section>
