<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/alert-triangle";
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import ImagesIcon from "@lucide/svelte/icons/images";

  import { resolve } from "$app/paths";
  import type { DatasetSummary, FunnelStage } from "#lib/api/queries/datasets.ts";
  import ContactSheet from "#lib/components/contact-sheet.svelte";
  import { landingStage, outputBars } from "#lib/domain/funnel.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { readDatasetStage } from "#lib/prefs/dataset-stage.ts";

  import FunnelChart from "./funnel-chart.svelte";

  let {
    dataset,
    funnel,
    focused = false,
    onfocus,
    ref = $bindable(),
  }: {
    dataset: DatasetSummary;
    funnel?: readonly FunnelStage[];
    focused?: boolean;
    onfocus?: () => void;
    ref?: HTMLAnchorElement | null | undefined;
  } = $props();

  const KIND_LABELS = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  } as const;
  const STAGES = {
    collect: m.stage_collect,
    clean: m.stage_clean,
    dedup: m.stage_dedup,
    tag: m.stage_tag,
    atlas: m.stage_atlas,
    export: m.stage_export,
  } as const;

  // 列表投影已按封面优先排列，保留采用版 URL；没有多图字段时仍能显示单张封面。
  const covers = $derived(dataset.cover_thumbnail_urls ?? (dataset.cover_thumbnail_url ? [dataset.cover_thumbnail_url] : []));
  const bars = $derived(outputBars(dataset.member_count, dataset.stage_outputs));
  const stale = $derived(bars.find((bar) => bar.stage === "export" && bar.stale) ?? bars.find((bar) => bar.stale));
  const updated = $derived(
    new Intl.DateTimeFormat(i18n.current, { dateStyle: "medium" }).format(new Date(dataset.updated_at * 1000)),
  );
  const targetStage = $derived(
    landingStage({
      remembered: readDatasetStage(dataset.dataset_id),
      funnel,
      stageOutputs: dataset.stage_outputs,
      memberCount: dataset.member_count,
    }),
  );
</script>

<a
  bind:this={ref}
  {onfocus}
  href={resolve(`/datasets/[id]/${targetStage}`, { id: dataset.dataset_id })}
  data-testid="dataset-card"
  data-dataset={dataset.dataset_id}
  data-focused={focused || undefined}
  class="group grid h-full min-w-0 content-start gap-3 rounded-sm transition-colors hover:bg-bg1 focus-visible:bg-bg1 active:bg-bg2 @min-[760px]:grid-cols-[58%_minmax(0,1fr)] @min-[760px]:items-center @min-[760px]:gap-7"
>
  <ContactSheet
    paths={covers}
    class="h-[min(42cqi,264px)] @min-[760px]:h-[min(27cqi,344px)]"
  >
    {#snippet fallback()}
      {#if !dataset.member_count}
        <ImagesIcon class="size-5" />{m.home_card_empty()}
      {:else if !dataset.output_count}
        {m.home_card_excluded()}
      {:else}
        {m.home_card_missing()}
      {/if}
    {/snippet}
  </ContactSheet>

  <div class="grid min-w-0 gap-3 pb-2 @min-[760px]:gap-5 @min-[760px]:py-4 @min-[760px]:pr-4">
    <div class="grid min-w-0 gap-1">
      <h2 class="truncate text-base leading-6 font-semibold text-fg @min-[760px]:text-lg" title={dataset.name}>{dataset.name}</h2>
      <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg3">
        <span class="shrink-0 text-fg2">{KIND_LABELS[dataset.kind]()}</span>
        {#if dataset.trigger_word}
          <span class="max-w-[40%] truncate font-mono text-fg2" title={`${m.dataset_field_trigger()}: ${dataset.trigger_word}`}>{dataset.trigger_word}</span>
        {/if}
        <span class="shrink-0 border-l border-line2 pl-2">{m.home_card_roots({ count: dataset.root_count })}</span>
        <span class="ml-auto shrink-0">{m.home_card_updated({ date: updated })}</span>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg2 tabular-nums">
      <span class="flex shrink-0 items-baseline gap-1 whitespace-nowrap">
        {m.home_card_kept()}
        <span class="text-base font-semibold text-fg" data-testid="dataset-output">{dataset.output_count}</span>
        {m.home_card_output({ total: dataset.member_count })}
      </span>
      {#if dataset.member_count > 0}
        <span>{m.dataset_yield({ percent: Math.round((dataset.output_count / dataset.member_count) * 100) })}</span>
        <div class="ml-auto"><FunnelChart {bars} height={20} /></div>
      {/if}
    </div>

    <div class="flex min-h-row flex-wrap items-center gap-x-3 gap-y-1 border-t border-line pt-2">
      {#if stale}
        <span class="inline-flex items-center gap-1 text-xs text-warn" data-testid="dataset-stale">
          <AlertTriangleIcon class="size-3.5" aria-hidden="true" />{m.home_card_stale({ stage: STAGES[stale.stage]() })}
        </span>
      {/if}
      <span class="ml-auto inline-flex items-center gap-2 text-sm font-medium text-fg2 group-hover:text-fg group-focus-visible:text-fg" data-testid="dataset-resume">
        {#if !dataset.member_count && targetStage === "collect"}
          {m.home_card_add()}
        {:else}
          {m.home_card_resume({ stage: STAGES[targetStage]() })}
        {/if}
        <ArrowRightIcon class="size-4 transition-transform duration-(--t-move) group-hover:translate-x-1" aria-hidden="true" />
      </span>
    </div>
  </div>
</a>
