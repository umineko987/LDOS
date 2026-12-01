<script lang="ts">
  import ImagesIcon from "@lucide/svelte/icons/images";

  import { resolve } from "$app/paths";
  import { useApi } from "#lib/api/context.ts";
  import type { DatasetSummary, FunnelStage } from "#lib/api/queries/datasets.ts";
  import { landingStage, outputBars } from "#lib/domain/funnel.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { readDatasetStage } from "#lib/prefs/dataset-stage.ts";

  import FunnelChart from "./funnel-chart.svelte";

  // 首页的一行数据集卡片：封面 | 名称、类型、触发词 | 迷你漏斗 | 可导出张数。
  let {
    dataset,
    funnel,
    focused = false,
    ref = $bindable(),
  }: {
    dataset: DatasetSummary;
    funnel?: readonly FunnelStage[];
    focused?: boolean;
    ref?: HTMLAnchorElement | null | undefined;
  } = $props();

  const api = useApi();

  const KIND_LABELS = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  } as const;

  const bars = $derived(outputBars(dataset.member_count, dataset.stage_outputs));
  const cover = $derived(dataset.cover_thumbnail_url ? api.resourceUrl(dataset.cover_thumbnail_url) : null);
  const yieldPercent = $derived(
    dataset.member_count > 0 ? Math.round((dataset.output_count / dataset.member_count) * 100) : null,
  );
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
  href={resolve(`/datasets/[id]/${targetStage}`, { id: dataset.dataset_id })}
  data-testid="dataset-card"
  data-dataset={dataset.dataset_id}
  data-focused={focused || undefined}
  class="group grid h-full grid-cols-[76px_minmax(0,1fr)] items-stretch gap-4 rounded-lg border border-line bg-bg1 p-3.5 transition-[border-color,background-color] duration-(--t-color) hover:border-line3 hover:bg-bg2/60 data-focused:border-line3 data-focused:bg-bg2/70"
>
  <span class="relative flex h-[102px] w-[76px] flex-none items-center justify-center overflow-hidden rounded-md border border-line2/70 bg-bg2 text-fg3">
    {#if cover}
      <img
        crossorigin="anonymous"
        src={cover}
        alt=""
        loading="lazy"
        draggable="false"
        class="size-full object-cover transition-transform duration-(--t-over) ease-ldos group-hover:scale-[1.03]"
      />
    {:else}
      <ImagesIcon class="size-5 text-fg3" />
    {/if}
  </span>

  <span class="flex min-w-0 flex-col justify-between gap-2.5">
    <span class="flex min-w-0 flex-col gap-1.5">
      <span class="flex min-w-0 items-center gap-2">
        <span class="truncate text-[15px] leading-5 font-semibold text-fg">{dataset.name}</span>
        <span class="flex-none rounded-full border border-line2 bg-bg2 px-2 py-px text-2xs font-medium text-fg2">
          {KIND_LABELS[dataset.kind]()}
        </span>
        {#if dataset.trigger_word}
          <span
            class="max-w-[140px] truncate rounded-sm border border-gold/25 bg-gold-12/70 px-1.5 py-px font-mono text-2xs text-tag-character"
            title={dataset.trigger_word}
          >
            {dataset.trigger_word}
          </span>
        {/if}
      </span>
      <span class="flex min-w-0 flex-wrap items-center gap-1.5 text-2xs text-fg3">
        <span>{m.home_card_roots({ count: dataset.root_count })}</span>
        <span aria-hidden="true">·</span>
        <span>{m.home_card_updated({ date: updated })}</span>
        {#if yieldPercent !== null}
          <span aria-hidden="true">·</span>
          <span class="tabular-nums text-fg2">{m.dataset_yield({ percent: yieldPercent })}</span>
        {/if}
      </span>
    </span>

    <span class="flex items-end justify-between gap-3 border-t border-line/80 pt-2">
      <FunnelChart {bars} height={30} />
      <span class="flex shrink-0 items-baseline gap-1 whitespace-nowrap">
        <span class="font-mono text-[18px] leading-5 font-semibold text-fg tabular-nums" data-testid="dataset-output">
          {dataset.output_count}
        </span>
        <span class="text-2xs text-fg3 tabular-nums">{m.home_card_output({ total: dataset.member_count })}</span>
      </span>
    </span>
  </span>
</a>
