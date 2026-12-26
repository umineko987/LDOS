<script lang="ts">
  import CheckIcon from "@lucide/svelte/icons/check";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import SearchIcon from "@lucide/svelte/icons/search";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import { createInfiniteQuery } from "@tanstack/svelte-query";
  import { untrack } from "svelte";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import AdaptiveThumbnail from "#lib/components/adaptive-thumbnail.svelte";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import { datasetMembersQuery } from "#lib/api/queries/datasets.ts";
  import { recommendDatasetAnchors, type AnchorRecommendation } from "#lib/api/queries/knowledge.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  // 优先按视觉代表性和清晰度推荐，已有标签只提供补充线索。
  let {
    open = $bindable(false),
    dataset,
    value,
    max,
    recommendations = [],
    recommendDisabled = false,
    onrecommended,
    onsubmit,
  }: {
    open?: boolean;
    dataset: string;
    value: readonly string[];
    max: number;
    recommendations?: readonly AnchorRecommendation[];
    recommendDisabled?: boolean;
    onrecommended?: (items: readonly AnchorRecommendation[]) => void;
    onsubmit: (ids: string[]) => void;
  } = $props();

  const api = useApi();
  const image = useDatasetMedia(() => dataset);

  let picked = $state.raw<string[]>([]);
  let search = $state("");
  let query = $state("");
  let recommending = $state(false);
  let recommendError = $state<string | null>(null);
  let localRecs = $state.raw<readonly AnchorRecommendation[]>([]);

  $effect.pre(() => {
    if (open)
      untrack(() => {
        picked = [...value];
        search = "";
        query = "";
        recommendError = null;
        localRecs = [...recommendations];
      });
  });

  $effect(() => {
    const next = search.trim();
    const timer = setTimeout(() => (query = next), 250);
    return () => clearTimeout(timer);
  });

  const members = createInfiniteQuery(() => ({ ...datasetMembersQuery(api, dataset, { query }), enabled: open }));
  const items = $derived(members.data?.pages[0]?.items ?? []);
  const more = $derived((members.data?.pages[0]?.total ?? 0) > items.length);
  const recByAsset = $derived(new Map(localRecs.map((item) => [item.asset_id, item] as const)));

  const RECOMMEND_REASON_LABELS: Record<string, () => string> = {
    core_medoid: m.clean_recommend_reason_core_medoid,
    cluster_coverage: m.clean_recommend_reason_cluster_coverage,
    diverse_high_quality: m.clean_recommend_reason_diverse_high_quality,
  };

  function formatReason(reason: string | null | undefined): string {
    if (!reason) return "";
    return RECOMMEND_REASON_LABELS[reason]?.() ?? reason;
  }

  function toggle(assetId: string) {
    if (picked.includes(assetId)) picked = picked.filter((item) => item !== assetId);
    else if (picked.length < max) picked = [...picked, assetId];
  }

  async function autoRecommend() {
    if (recommending) return;
    recommending = true;
    recommendError = null;
    try {
      const res = await recommendDatasetAnchors(api, dataset);
      const ids = (res.recommended_asset_ids?.length ? res.recommended_asset_ids : res.asset_ids ?? []).slice(0, max);
      localRecs = res.recommendations ?? [];
      onrecommended?.(localRecs);
      if (ids.length === 0) {
        toast(m.clean_recommend_empty());
        return;
      }
      picked = ids;
      const msg =
        res.total_clusters > 0
          ? m.clean_recommend_done({
              count: ids.length,
              covered: res.clusters_covered?.length ?? 0,
              total: res.total_clusters,
            })
          : m.clean_recommend_done_simple({ count: ids.length });
      toast.success(msg);
    } catch (error) {
      recommendError = apiErrorMessage(error);
    } finally {
      recommending = false;
    }
  }

  function submit() {
    onsubmit(picked);
    open = false;
  }

  useOverlay(() => open, { id: "clean-references" });
</script>

<Dialog.Root bind:open>
  <Dialog.Content class="w-[min(780px,94vw)]" data-testid="clean-references-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.clean_references_title()}</Dialog.Title>
      <Dialog.Description>{m.clean_references_hint({ max })}</Dialog.Description>
    </Dialog.Header>

    <div class="flex flex-wrap items-center gap-2">
      <div class="relative min-w-[200px] flex-1">
        <SearchIcon class="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-fg3" />
        <Input bind:value={search} type="search" class="h-7 pl-7 text-xs" placeholder={m.clean_references_search()} aria-label={m.clean_references_search()} />
      </div>
      <Button
        type="button"
        variant="outline"
        size="xs"
        disabled={recommendDisabled || recommending}
        onclick={() => void autoRecommend()}
        data-testid="clean-references-recommend"
      >
        {#if recommending}
          <LoaderCircleIcon class="size-3.5 animate-spin" data-icon="inline-start" />
          {m.clean_recommend_loading()}
        {:else}
          <SparklesIcon class="size-3.5" data-icon="inline-start" />
          {m.clean_recommend_anchors()}
        {/if}
      </Button>
    </div>

    {#if recommendError}
      <p class="text-xs text-danger" role="alert">
        {m.clean_recommend_failed({ reason: recommendError })}
      </p>
    {/if}

    <div class="-mx-[18px] h-[380px] overflow-y-auto border-y border-line px-[18px] py-3">
      {#if localRecs.length > 0}
        <div class="mb-3 flex flex-col gap-2 rounded-md border border-line2 bg-bg2/55 p-2.5" data-testid="clean-recommended-strip">
          <span class="text-2xs font-medium text-fg2">{m.clean_recommend_section()}</span>
          <div class="grid grid-cols-[repeat(auto-fill,minmax(104px,1fr))] gap-1.5">
            {#each localRecs as rec (rec.asset_id)}
              {@const selected = picked.includes(rec.asset_id)}
              {@const reasonText = formatReason(rec.reason)}
              <button
                type="button"
                class={cn(
                  "relative flex aspect-square flex-col overflow-hidden rounded-md border transition-colors duration-(--t-color)",
                  selected ? "border-(--gold-30) bg-gold-12" : "border-line bg-bg1 hover:border-line2",
                )}
                aria-pressed={selected}
                title={reasonText}
                data-testid="clean-recommended-item"
                onclick={() => toggle(rec.asset_id)}
              >
                <AdaptiveThumbnail
                  src={image(rec.asset_id, 256)}
                  fit="cover"
                  alt=""
                  class="absolute inset-1 size-[calc(100%-8px)] rounded-[4px]"
                />
                <span class="absolute top-1.5 left-1.5 rounded-sm bg-bg0/85 px-1 py-0 font-mono text-[10px] leading-4 text-fg">
                  {m.clean_recommend_rank({ rank: rec.rank })}
                </span>
                {#if selected}
                  <span class="absolute top-1.5 right-1.5 flex size-4 items-center justify-center rounded-full bg-gold text-gold-ink">
                    <CheckIcon class="size-3" />
                  </span>
                {/if}
                {#if reasonText}
                  <span class="absolute inset-x-1 bottom-1 truncate rounded-sm bg-bg0/88 px-1 py-0.5 text-left text-[10px] leading-3 text-fg2">
                    {reasonText}
                  </span>
                {/if}
              </button>
            {/each}
          </div>
        </div>
      {/if}

      {#if members.isPending}
        <p class="text-xs text-fg3" role="status">{m.triage_loading()}</p>
      {:else if members.isError}
        <p class="text-xs text-danger" role="alert">{apiErrorMessage(members.error)}</p>
      {:else if items.length === 0}
        <p class="text-xs text-fg3">{m.clean_references_empty()}</p>
      {:else}
        <div class="grid grid-cols-[repeat(auto-fill,minmax(96px,1fr))] gap-1.5">
          {#each items as member (member.asset_id)}
            {@const selected = picked.includes(member.asset_id)}
            {@const rec = recByAsset.get(member.asset_id)}
            <button
              type="button"
              class={cn(
                "relative aspect-square overflow-hidden rounded-md border transition-colors duration-(--t-color)",
                selected ? "border-(--gold-30) bg-gold-12" : "border-transparent bg-bg1 hover:border-line2",
              )}
              aria-pressed={selected}
              aria-label={member.name}
              title={rec ? `${member.name} · ${formatReason(rec.reason)}` : member.name}
              data-testid="clean-reference"
              onclick={() => toggle(member.asset_id)}
            >
              <AdaptiveThumbnail
                src={api.resourceUrl(member.thumbnail_url)}
                imageWidth={member.width}
                imageHeight={member.height}
                fit="cover"
                alt=""
                class="absolute inset-1 size-[calc(100%-8px)] rounded-[4px]"
              />
              {#if rec}
                <span class="absolute top-1.5 left-1.5 rounded-sm bg-bg0/85 px-1 py-0 font-mono text-[10px] leading-4 text-ok">
                  {m.clean_recommend_rank({ rank: rec.rank })}
                </span>
              {/if}
              {#if selected}
                <span class="absolute top-1.5 right-1.5 flex size-4 items-center justify-center rounded-full bg-gold text-gold-ink">
                  <CheckIcon class="size-3" />
                </span>
              {/if}
            </button>
          {/each}
        </div>
        {#if more}<p class="mt-3 text-2xs text-fg3">{m.clean_references_more()}</p>{/if}
      {/if}
    </div>

    <Dialog.Footer>
      <span class="mr-auto text-2xs text-fg3 tabular-nums">{m.clean_references_count({ count: picked.length, max })}</span>
      <Dialog.Close>
        {#snippet child({ props })}<Button variant="ghost" {...props}>{m.common_cancel()}</Button>{/snippet}
      </Dialog.Close>
      <Button variant="primary" onclick={submit} data-testid="clean-references-done">{m.clean_references_done()}</Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
