<script lang="ts">
  import ChevronDownIcon from "@lucide/svelte/icons/chevron-down";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import { untrack } from "svelte";

  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import {
    eraWindowFromBuckets,
    filterAssetIdsByEraWindow,
    formatEraBucketRangeLabel,
    type EraBucket,
    type EraDriftAsset,
    type EraDriftReport,
  } from "#lib/domain/era-drift.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  interface Props {
    report: EraDriftReport;
    assets: readonly Pick<EraDriftAsset, "assetId" | "publishedAt">[];
    busy: boolean;
    onselectwindow: (assetIds: readonly string[]) => void;
    onreviewwindow: (draft: {
      readonly label: string;
      readonly includedAssetIds: readonly string[];
      readonly excludedAssetIds: readonly string[];
    }) => void;
  }

  let { report, assets, busy, onselectwindow, onreviewwindow }: Props = $props();

  let expanded = $state(true);
  let startIdx = $state<number | null>(null);
  let endIdx = $state<number | null>(null);
  let includeUndated = $state(true);

  // 报告桶数量或首尾变化时重置范围选择，避免越界。
  const reportSig = $derived(`${report.granularity}:${report.buckets.map((b) => b.key).join(",")}`);
  $effect(() => {
    void reportSig;
    untrack(() => {
      startIdx = null;
      endIdx = null;
    });
  });

  const maxDrift = $derived.by(() => {
    let best = 0.01;
    for (const bucket of report.buckets) {
      const value = bucket.driftVsPrev ?? bucket.tagDriftVsPrev ?? 0;
      if (value > best) best = value;
    }
    return best;
  });

  const normalizedRange = $derived.by(() => {
    if (startIdx === null || !report.buckets.length) return null;
    const clampedStart = Math.max(0, Math.min(report.buckets.length - 1, startIdx));
    const clampedEnd = endIdx === null ? clampedStart : Math.max(0, Math.min(report.buckets.length - 1, endIdx));
    const from = Math.min(clampedStart, clampedEnd);
    const to = Math.max(clampedStart, clampedEnd);
    return { from, to, fromBucket: report.buckets[from]!, toBucket: report.buckets[to]! };
  });

  const windowFilter = $derived.by(() => {
    if (!normalizedRange) return null;
    const win = eraWindowFromBuckets(normalizedRange.fromBucket, normalizedRange.toBucket);
    return filterAssetIdsByEraWindow(assets, win, { includeUndated });
  });

  const activeRising = $derived(
    report.inflection?.risingTags.length ? report.inflection.risingTags : report.overallRisingTags,
  );
  const activeFading = $derived(
    report.inflection?.fadingTags.length ? report.inflection.fadingTags : report.overallFadingTags,
  );

  const displayLabel = (bucket: Pick<EraBucket, "label" | "startTs" | "endTs">) =>
    formatEraBucketRangeLabel(bucket, report.granularity);

  const labelByKey = $derived(
    new Map(report.buckets.map((bucket) => [bucket.key, displayLabel(bucket)] as const)),
  );

  function clickBucket(index: number, shiftKey: boolean) {
    if (startIdx === null) {
      startIdx = index;
      endIdx = index;
      return;
    }
    if (shiftKey || (endIdx !== null && startIdx === endIdx && index !== startIdx)) {
      endIdx = index;
      return;
    }
    if (startIdx === index && endIdx === index) {
      startIdx = null;
      endIdx = null;
      return;
    }
    startIdx = index;
    endIdx = index;
  }

  function resetRange() {
    startIdx = null;
    endIdx = null;
  }

  const polylinePoints = $derived.by(() => {
    const n = report.buckets.length;
    if (n < 2) return "";
    return report.buckets
      .map((bucket, idx) => {
        const x = ((idx + 0.5) / n) * 100;
        const val = bucket.driftVsPrev ?? bucket.tagDriftVsPrev ?? 0;
        const y = 92 - Math.min(1, val / maxDrift) * 76;
        return `${x.toFixed(2)},${y.toFixed(2)}`;
      })
      .join(" ");
  });
</script>

<section
  class="flex flex-col border-b border-line bg-bg1/80 px-5 py-2"
  data-testid="atlas-era-strip"
>
  <div class="flex flex-wrap items-center gap-2 text-xs">
    <button
      type="button"
      class="flex items-center gap-1.5 font-medium text-fg outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-gold"
      aria-expanded={expanded}
      aria-label={m.atlas_era_toggle()}
      onclick={() => (expanded = !expanded)}
      data-testid="atlas-era-toggle"
    >
      <ChevronDownIcon class={cn("size-3.5 text-fg3 transition-transform", !expanded && "-rotate-90")} />
      <span>{m.atlas_era_title()}</span>
    </button>

    <Badge variant="outline" class="font-mono text-2xs tabular-nums">
      {m.atlas_era_dated_summary({ dated: report.datedAssets, total: report.totalAssets })}
    </Badge>

    {#if report.inflection}
      <span
        class="inline-flex items-center gap-1 rounded-sm border border-warn/35 bg-warn-12 px-2 py-0.5 text-2xs font-medium text-warn"
        data-testid="atlas-era-inflection"
      >
        <SparklesIcon class="size-3" aria-hidden="true" />
        {m.atlas_era_inflection({
          from: labelByKey.get(report.inflection.fromBucketKey) ?? report.inflection.fromBucketKey,
          to: labelByKey.get(report.inflection.bucketKey) ?? report.inflection.bucketKey,
          drift: report.inflection.drift.toFixed(2),
        })}
      </span>
    {:else}
      <span class="text-2xs text-fg2">{m.atlas_era_stable()}</span>
    {/if}

    {#if activeRising.length > 0 || activeFading.length > 0}
      <div class="hidden flex-wrap items-center gap-1 lg:flex">
        {#each activeRising.slice(0, 3) as item (item.tag)}
          <span class="rounded-sm border border-ok/30 bg-ok-12 px-1.5 py-0 font-mono text-[10px] leading-4 text-ok">
            +{item.tag}
          </span>
        {/each}
        {#each activeFading.slice(0, 3) as item (item.tag)}
          <span class="rounded-sm border border-danger/30 bg-danger-12 px-1.5 py-0 font-mono text-[10px] leading-4 text-danger">
            -{item.tag}
          </span>
        {/each}
      </div>
    {/if}

    <span class="grow"></span>

    {#if normalizedRange && windowFilter}
      <span class="text-2xs text-fg2 tabular-nums" data-testid="atlas-era-window-summary">
        {m.atlas_era_window_label({
          from: displayLabel(normalizedRange.fromBucket),
          to: displayLabel(normalizedRange.toBucket),
          count: windowFilter.includedAssetIds.length,
        })}
      </span>
      {#if windowFilter.undatedAssetIds.length > 0}
        <label
          class="inline-flex cursor-pointer items-center gap-1.5 rounded-sm border border-ok/35 bg-ok-12/35 px-2 py-0.5 text-2xs text-fg2 tabular-nums"
          data-testid="atlas-era-include-undated"
        >
          <Checkbox
            checked={includeUndated}
            disabled={busy}
            onCheckedChange={(value) => (includeUndated = value === true)}
          />
          <span>{m.atlas_era_protect_undated({ count: windowFilter.undatedAssetIds.length })}</span>
        </label>
      {/if}
      <Button
        type="button"
        size="xs"
        variant="outline"
        disabled={busy || windowFilter.includedAssetIds.length === 0}
        onclick={() => onselectwindow(windowFilter.includedAssetIds)}
        data-testid="atlas-era-select-window"
      >
        {m.atlas_era_select_window()}
      </Button>
      <Button
        type="button"
        size="xs"
        variant="destructive"
        disabled={busy || windowFilter.excludedAssetIds.length === 0}
        onclick={() =>
          onreviewwindow({
            label: `${displayLabel(normalizedRange.fromBucket)} — ${displayLabel(normalizedRange.toBucket)}`,
            includedAssetIds: windowFilter.includedAssetIds,
            excludedAssetIds: windowFilter.excludedAssetIds,
          })}
        data-testid="atlas-era-exclude-outside"
      >
        {m.atlas_era_review_window({ count: windowFilter.excludedAssetIds.length })}
      </Button>
      <Button type="button" size="xs" variant="ghost" onclick={resetRange}>
        {m.atlas_era_reset_window()}
      </Button>
    {:else if expanded}
      <span class="text-2xs text-fg3">{m.atlas_era_select_hint()}</span>
    {/if}
  </div>

  {#if expanded}
    <div class="relative mt-2 flex flex-col gap-1">
      <div class="relative grid h-14 items-end gap-1 rounded-md border border-line bg-bg0/75 px-2 pt-2 pb-1" style:grid-template-columns={`repeat(${report.buckets.length}, minmax(0, 1fr))`}>
        {#if polylinePoints}
          <svg
            viewBox="0 0 100 100"
            preserveAspectRatio="none"
            class="pointer-events-none absolute inset-x-2 inset-y-1 h-[calc(100%-8px)] w-[calc(100%-16px)]"
            aria-hidden="true"
          >
            <polyline
              fill="none"
              stroke="var(--info)"
              stroke-width="1.6"
              vector-effect="non-scaling-stroke"
              points={polylinePoints}
            />
          </svg>
        {/if}
        {#each report.buckets as bucket, idx (bucket.key)}
          {@const drift = bucket.driftVsPrev ?? bucket.tagDriftVsPrev ?? 0}
          {@const heightPct = Math.max(14, Math.round((drift / maxDrift) * 100))}
          {@const inRange = normalizedRange !== null && idx >= normalizedRange.from && idx <= normalizedRange.to}
          <button
            type="button"
            class={cn(
              "group relative flex h-full flex-col items-center justify-end rounded-sm border px-0.5 transition-colors",
              inRange
                ? "border-(--gold-30) bg-gold-12"
                : bucket.isInflection
                  ? "border-warn/40 bg-warn-12/40 hover:bg-warn-12/65"
                  : "border-transparent hover:border-line2 hover:bg-bg2/60",
            )}
            aria-pressed={inRange}
            title={bucket.driftVsPrev !== null
              ? m.atlas_era_bucket_tooltip_drift({
                  label: displayLabel(bucket),
                  count: bucket.count,
                  drift: bucket.driftVsPrev.toFixed(2),
                })
              : m.atlas_era_bucket_tooltip({ label: displayLabel(bucket), count: bucket.count })}
            data-testid="atlas-era-bucket"
            data-bucket={bucket.key}
            onclick={(event) => clickBucket(idx, event.shiftKey)}
          >
            <span
              class={cn(
                "w-full max-w-[24px] rounded-t-[2px]",
                bucket.isInflection ? "bg-warn/75" : inRange ? "bg-gold/75" : "bg-info/45 group-hover:bg-info/70",
              )}
              style:height={`${heightPct}%`}
            ></span>
          </button>
        {/each}
      </div>

      <div class="grid gap-1 px-2 text-center font-mono text-[10px] leading-3 text-fg3 tabular-nums" style:grid-template-columns={`repeat(${report.buckets.length}, minmax(0, 1fr))`}>
        {#each report.buckets as bucket (bucket.key)}
          <span class={cn("truncate", bucket.isInflection && "font-semibold text-warn")}>
            {displayLabel(bucket)} ({bucket.count})
          </span>
        {/each}
      </div>
    </div>
  {/if}
</section>
