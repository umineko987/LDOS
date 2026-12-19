<script lang="ts">
  import CheckIcon from "@lucide/svelte/icons/check";
  import Columns2Icon from "@lucide/svelte/icons/columns-2";
  import CrosshairIcon from "@lucide/svelte/icons/crosshair";
  import Maximize2Icon from "@lucide/svelte/icons/maximize-2";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import XIcon from "@lucide/svelte/icons/x";

  import type { AtlasModel } from "#lib/domain/atlas-model.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  interface Props {
    model: AtlasModel;
    index: number;
    marked: boolean;
    overridden?: boolean;
    removedMode?: boolean;
    focused?: boolean;
    isReferencePeer?: boolean;
    pairedKeepName?: string | null;
    fit?: "contain" | "cover";
    thumbUrl: string;
    clusterLabel: string;
    clusterColor: string;
    dateLabel?: string | null;
    authorLabel?: string | null;
    siteLabel?: string | null;
    compareHint?: string;
    onpreview?: () => void;
    ontoggle: (event: MouseEvent) => void;
    oncompare: () => void;
    oninspect: () => void;
    onlocate: () => void;
  }

  let {
    model,
    index,
    marked,
    overridden = false,
    removedMode = false,
    focused = false,
    isReferencePeer = false,
    pairedKeepName = null,
    fit = "contain",
    thumbUrl,
    clusterLabel,
    clusterColor,
    dateLabel = null,
    authorLabel = null,
    siteLabel = null,
    compareHint,
    onpreview,
    ontoggle,
    oncompare,
    oninspect,
    onlocate,
  }: Props = $props();

  let imageFailed = $state(false);
  $effect(() => {
    void thumbUrl;
    imageFailed = false;
  });

  const assetId = $derived(model.ids[index]!);
  const name = $derived(model.names[index] ?? assetId);
  const outlierScore = $derived(model.outlier[index] ?? 0);
  const isHighOutlier = $derived(outlierScore >= model.outlierThreshold);
  const styleDist = $derived(model.styleDistance[index] ?? Number.NaN);
  const hasStyleDist = $derived(model.lens === "style" && Number.isFinite(styleDist));
  const dimmed = $derived(removedMode ? !marked : marked);

  const primaryMetric = $derived.by(() => {
    if (hasStyleDist) {
      return { text: m.atlas_style_distance_metric({ dist: styleDist.toFixed(2) }), warn: false };
    }
    if (isHighOutlier) {
      return { text: m.atlas_outlier_score({ score: outlierScore.toFixed(2) }), warn: true };
    }
    if (dateLabel) {
      return { text: dateLabel, warn: false };
    }
    return null;
  });
</script>

<article
  class={cn(
    "group relative flex flex-col overflow-hidden rounded-md border bg-bg1 transition-[border-color,background-color] duration-(--t-color)",
    focused
      ? "ring-2 ring-gold ring-offset-1 ring-offset-bg0"
      : isReferencePeer
        ? "border-info/65 ring-1 ring-info/45"
        : removedMode
          ? marked
            ? "border-ok/60 bg-ok-12/20"
            : "border-line hover:border-line3"
          : marked
            ? "border-danger/60 bg-danger-12/20"
            : "border-line hover:border-line3",
  )}
  onpointerenter={() => onpreview?.()}
  onfocusin={() => onpreview?.()}
  data-testid="atlas-review-card"
  data-asset={assetId}
  data-verdict={removedMode ? (marked ? "restore" : "removed") : marked ? "drop" : "keep"}
  data-focused={focused || undefined}
  data-ref-peer={isReferencePeer || undefined}
>
  <button
    type="button"
    class="flex min-w-0 flex-1 flex-col text-left outline-none focus-visible:outline-none"
    aria-pressed={marked}
    onclick={ontoggle}
    ondblclick={oninspect}
  >
    <div class="relative aspect-[4/5] w-full overflow-hidden bg-bg0">
      {#if !imageFailed}
        <img
          crossorigin="anonymous"
          src={thumbUrl}
          alt={name}
          loading="lazy"
          decoding="async"
          class={cn(
            "size-full transition-opacity duration-(--t-color)",
            fit === "contain" ? "object-contain p-1" : "object-cover",
            dimmed && "opacity-55",
          )}
          onerror={() => (imageFailed = true)}
        />
      {:else}
        <div class="flex size-full items-center justify-center bg-bg2 text-2xs text-fg3">{name}</div>
      {/if}

      <div class="pointer-events-none absolute top-1.5 left-1.5 flex flex-wrap items-center gap-1">
        {#if removedMode}
          {#if marked}
            <span class="inline-flex items-center gap-0.5 rounded-sm border border-ok/55 bg-bg0/90 px-1.5 py-0.5 text-2xs font-medium text-ok">
              <RotateCcwIcon class="size-2.5" aria-hidden="true" />
              {m.atlas_review_stamp_restore()}
            </span>
          {:else}
            <span class="inline-flex items-center gap-0.5 rounded-sm border border-line2 bg-bg0/85 px-1.5 py-0.5 text-2xs font-medium text-fg3">
              {m.atlas_review_stamp_removed()}
            </span>
          {/if}
        {:else if marked}
          <span class="inline-flex items-center gap-0.5 rounded-sm border border-danger/60 bg-bg0/92 px-1.5 py-0.5 text-2xs font-medium text-danger">
            <XIcon class="size-2.5" aria-hidden="true" />
            {m.atlas_review_stamp_drop()}
          </span>
        {:else}
          <span class="inline-flex items-center gap-0.5 rounded-sm border border-ok/45 bg-bg0/88 px-1.5 py-0.5 text-2xs font-medium text-ok">
            <CheckIcon class="size-2.5" aria-hidden="true" />
            {m.atlas_review_stamp_keep()}
          </span>
        {/if}

        {#if overridden}
          <span class="rounded-sm border border-warn/45 bg-bg0/90 px-1.5 py-0.5 text-[10px] leading-4 font-medium text-warn">
            {m.atlas_review_overridden()}
          </span>
        {/if}

        {#if isReferencePeer && !focused}
          <span class="rounded-sm border border-info/50 bg-bg0/92 px-1.5 py-0.5 text-[10px] leading-4 font-medium text-info">
            {m.atlas_card_ref_badge()}
          </span>
        {/if}
      </div>
    </div>

    <div class="flex min-w-0 flex-col gap-0.5 border-t border-line/80 px-2.5 py-1.5">
      <div class="flex min-w-0 items-center gap-1.5">
        <span class="min-w-0 flex-1 truncate text-xs font-medium text-fg" title={name}>{name}</span>
        {#if primaryMetric}
          <span
            class={cn(
              "shrink-0 font-mono text-[10px] leading-4 tabular-nums",
              primaryMetric.warn ? "font-medium text-warn" : "text-fg3",
            )}
          >
            {primaryMetric.text}
          </span>
        {/if}
      </div>
      {#if marked && !removedMode && pairedKeepName}
        <div class="truncate text-2xs text-info" title={m.atlas_card_paired_with({ name: pairedKeepName })}>
          {m.atlas_card_paired_with({ name: pairedKeepName })}
        </div>
      {:else}
        <div class="flex min-w-0 items-center gap-1.5 text-2xs text-fg3">
          <span class="size-2 shrink-0 rounded-full" style:background={clusterColor} aria-hidden="true"></span>
          <span class="min-w-0 truncate">{clusterLabel}</span>
          {#if authorLabel}
            <span class="truncate text-fg3">· {authorLabel}</span>
          {:else if siteLabel}
            <span class="shrink-0 text-fg3">· {siteLabel}</span>
          {/if}
        </div>
      {/if}
    </div>
  </button>

  <div
    class="absolute top-1.5 right-1.5 flex items-center gap-0.5 rounded-sm border border-line2 bg-bg1/95 p-0.5 opacity-0 transition-opacity duration-(--t-color) group-focus-within:opacity-100 group-hover:opacity-100"
  >
    <button
      type="button"
      class="inline-flex size-6 items-center justify-center rounded-sm text-fg2 transition-colors hover:bg-bg3 hover:text-fg"
      title={compareHint ?? m.atlas_review_compare_action()}
      aria-label={compareHint ?? m.atlas_review_compare_action()}
      onclick={oncompare}
      data-testid="atlas-card-compare"
    >
      <Columns2Icon class="size-3.5" />
    </button>
    <button
      type="button"
      class="inline-flex size-6 items-center justify-center rounded-sm text-fg2 transition-colors hover:bg-bg3 hover:text-fg"
      title={m.atlas_viewer_open()}
      aria-label={m.atlas_viewer_open()}
      onclick={oninspect}
      data-testid="atlas-card-inspect"
    >
      <Maximize2Icon class="size-3.5" />
    </button>
    <button
      type="button"
      class="inline-flex size-6 items-center justify-center rounded-sm text-fg2 transition-colors hover:bg-bg3 hover:text-fg"
      title={m.atlas_review_locate()}
      aria-label={m.atlas_review_locate()}
      onclick={onlocate}
      data-testid="atlas-card-locate"
    >
      <CrosshairIcon class="size-3.5" />
    </button>
  </div>
</article>
