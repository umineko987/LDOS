<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/alert-triangle";
  import BanIcon from "@lucide/svelte/icons/ban";
  import CheckCircle2Icon from "@lucide/svelte/icons/check-circle-2";
  import InfoIcon from "@lucide/svelte/icons/info";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";

  import { useApi } from "#lib/api/context.ts";
  import { assetContentPath, assetThumbnailPath } from "#lib/api/queries/captions.ts";
  import type { DatasetKind } from "#lib/api/queries/datasets.ts";
  import type { ExportLayout } from "#lib/api/queries/exports.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Viewer, type ViewerItem } from "#lib/components/viewer/index.ts";
  import {
    PREFLIGHT_MEMBER_CAP,
    type AspectBucketKey,
    type PreflightReport,
    type PreflightStatus,
  } from "#lib/domain/preflight.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  let {
    report,
    loading,
    captionsUnavailable = false,
    layout,
    onapplyRepeats,
    onaddBlacklist,
  }: {
    report: PreflightReport | null;
    loading: boolean;
    captionsUnavailable?: boolean;
    layout: ExportLayout;
    onapplyRepeats: (repeats: number) => void;
    onaddBlacklist: (tags: readonly string[]) => void;
  } = $props();

  const api = useApi();

  let viewerOpen = $state(false);
  let viewerIndex = $state(0);

  const KIND_LABEL: Readonly<Record<DatasetKind, () => string>> = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  };

  const STATUS_META: Readonly<Record<PreflightStatus, { label: () => string; tone: string }>> = {
    ready: { label: m.export_preflight_status_ready, tone: "border-ok/40 bg-ok-12 text-ok" },
    attention: { label: m.export_preflight_status_attention, tone: "border-warn/40 bg-warn-12 text-warn" },
    warning: { label: m.export_preflight_status_warning, tone: "border-danger/40 bg-danger-12 text-danger" },
  };

  function bucketLabel(key: AspectBucketKey): string {
    if (key === "extreme") return m.export_preflight_bucket_extreme();
    if (key === "unknown") return m.export_preflight_bucket_unknown();
    return key;
  }

  const maxBucketCount = $derived(
    report ? Math.max(1, ...report.resolution.buckets.map((bucket) => bucket.count)) : 1,
  );

  const viewerItems = $derived<ViewerItem[]>(
    (report?.resolution.lowRes ?? []).map((item) => ({
      id: item.asset_id,
      name: item.relative_path || item.name,
      src: api.resourceUrl(assetContentPath(item.asset_id)),
      thumb: api.resourceUrl(assetThumbnailPath(item.asset_id)),
      width: item.width || undefined,
      height: item.height || undefined,
      meta: item.width > 0 && item.height > 0 ? `${item.width}×${item.height}` : undefined,
    })),
  );

  function openLowRes(index: number) {
    viewerIndex = index;
    viewerOpen = true;
  }
</script>

<section
  class="flex flex-col gap-3 rounded-lg border border-line bg-bg1/75 px-4 py-3.5"
  data-testid="export-preflight"
  data-status={report?.status ?? (loading ? "loading" : "idle")}
>
  <div class="flex flex-wrap items-center justify-between gap-2 border-b border-line/80 pb-2.5">
    <div class="flex items-baseline gap-2.5">
      <h2 class="text-xs font-semibold tracking-wide text-fg uppercase">{m.export_preflight_title()}</h2>
      {#if report}
        <span class="font-mono text-2xs text-fg3 tabular-nums" data-testid="preflight-surviving">
          {m.export_preflight_total_images({ count: report.totalSurviving })}
        </span>
      {/if}
    </div>
    {#if loading && !report}
      <span class="flex items-center gap-1.5 text-2xs text-fg3" role="status">
        <LoaderCircleIcon class="size-3 animate-spin" />
        {m.export_preflight_loading()}
      </span>
    {:else if report}
      {@const meta = STATUS_META[report.status]}
      <span
        class={cn("inline-flex items-center gap-1 rounded-sm border px-2 py-0.5 text-2xs font-medium", meta.tone)}
        data-testid="preflight-status"
      >
        {#if report.status === "ready"}
          <CheckCircle2Icon class="size-3" />
        {:else if report.status === "attention"}
          <InfoIcon class="size-3" />
        {:else}
          <AlertTriangleIcon class="size-3" />
        {/if}
        {meta.label()}
      </span>
    {/if}
  </div>

  {#if report}
    {#if report.sampledCap}
      <p class="text-2xs text-fg3" data-testid="preflight-sampled-cap">
        {m.export_preflight_sampled_cap({ cap: PREFLIGHT_MEMBER_CAP, total: report.totalSurviving })}
      </p>
    {/if}

    <div
      class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line bg-bg0/55 px-3 py-2"
      data-testid="preflight-repeats"
    >
      <div class="flex min-w-0 flex-col gap-0.5">
        <span class="text-xs font-medium text-fg tabular-nums">
          {m.export_preflight_repeats_recommend({
            repeats: report.repeats.recommendedRepeats,
            steps: report.repeats.recommendedStepsPerEpoch,
            kind: KIND_LABEL[report.repeats.kind](),
            min: report.repeats.targetRange[0],
            max: report.repeats.targetRange[1],
          })}
        </span>
        {#if layout === "kohya"}
          <span class="font-mono text-2xs text-fg3 tabular-nums" data-testid="preflight-repeats-current">
            {m.export_preflight_repeats_current({
              repeats: report.repeats.currentRepeats,
              images: report.repeats.imageCount,
              steps: report.repeats.currentStepsPerEpoch,
            })}
          </span>
        {/if}
      </div>
      {#if layout === "kohya"}
        {@const applied = report.repeats.currentRepeats === report.repeats.recommendedRepeats}
        <Button
          variant="outline"
          size="xs"
          disabled={applied}
          onclick={() => onapplyRepeats(report.repeats.recommendedRepeats)}
          data-testid="preflight-apply-repeats"
        >
          {applied
            ? m.export_preflight_applied_repeats()
            : m.export_preflight_apply_repeats({ repeats: report.repeats.recommendedRepeats })}
        </Button>
      {/if}
    </div>

    <div class="grid gap-3 md:grid-cols-2">
      <div class="flex flex-col gap-2 rounded-md border border-line bg-bg0/45 px-3 py-2.5" data-testid="preflight-resolution">
        <div class="flex items-baseline justify-between gap-2">
          <h3 class="text-2xs font-medium tracking-wide text-fg2 uppercase">{m.export_preflight_resolution()}</h3>
          {#if report.resolution.medianWidth !== null && report.resolution.minWidth !== null}
            <span class="font-mono text-2xs text-fg3 tabular-nums" data-testid="preflight-res-stats">
              {m.export_preflight_res_stats({
                median: `${report.resolution.medianWidth}×${report.resolution.medianHeight}`,
                min: `${report.resolution.minWidth}×${report.resolution.minHeight}`,
              })}
            </span>
          {/if}
        </div>

        {#if report.resolution.buckets.length > 0}
          <div class="flex flex-col gap-1">
            <span class="text-2xs text-fg3">{m.export_preflight_aspect_buckets()}</span>
            <ul class="flex flex-col gap-1" data-testid="preflight-buckets">
              {#each report.resolution.buckets as bucket (bucket.key)}
                {@const pct = Math.round(bucket.share * 100)}
                <li class="grid grid-cols-[54px_minmax(0,1fr)_58px] items-center gap-2 text-2xs" data-bucket={bucket.key}>
                  <span class={cn("font-mono", bucket.key === "extreme" || bucket.key === "unknown" ? "text-warn" : "text-fg2")}>
                    {bucketLabel(bucket.key)}
                  </span>
                  <div class="h-2 overflow-hidden rounded-[2px] bg-bg2">
                    <div
                      class={cn(
                        "h-full origin-left rounded-[2px]",
                        bucket.key === "extreme" || bucket.key === "unknown" ? "bg-warn/75" : "bg-fg2/65",
                      )}
                      style:transform="scaleX({Math.max(0.03, bucket.count / maxBucketCount)})"
                    ></div>
                  </div>
                  <span class="text-right font-mono text-fg3 tabular-nums">{bucket.count} ({pct}%)</span>
                </li>
              {/each}
            </ul>
          </div>
        {/if}

        {#if report.resolution.lowRes.length > 0}
          <details class="mt-0.5 rounded-sm border border-warn/35 bg-warn-12/35 px-2.5 py-1.5" data-testid="preflight-lowres">
            <summary class="cursor-pointer text-2xs font-medium text-warn" data-testid="preflight-lowres-toggle">
              {m.export_preflight_low_res({ count: report.resolution.lowRes.length })}
            </summary>
            <ul class="mt-1.5 flex max-h-36 flex-col gap-0.5 overflow-y-auto">
              {#each report.resolution.lowRes as item, index (item.asset_id)}
                <li>
                  <button
                    type="button"
                    class="flex w-full items-center justify-between gap-2 rounded-sm px-1.5 py-1 text-left font-mono text-2xs text-fg2 hover:bg-bg2/80 hover:text-fg"
                    onclick={() => openLowRes(index)}
                    data-testid="preflight-lowres-item"
                  >
                    <span class="min-w-0 flex-1 truncate">{item.relative_path || item.name}</span>
                    <span class="flex-none text-warn tabular-nums">
                      {item.width > 0 && item.height > 0 ? `${item.width}×${item.height}` : "0×0"}
                    </span>
                  </button>
                </li>
              {/each}
            </ul>
          </details>
        {/if}
      </div>

      <div class="flex flex-col gap-2 rounded-md border border-line bg-bg0/45 px-3 py-2.5" data-testid="preflight-captions">
        <h3 class="text-2xs font-medium tracking-wide text-fg2 uppercase">{m.export_preflight_captions_health()}</h3>
        {#if report.captions === null}
          <p class="text-2xs text-fg3">
            {captionsUnavailable ? m.export_preflight_captions_unavailable() : m.export_preflight_loading()}
          </p>
        {:else}
          {@const cap = report.captions}
          {@const hasCaptionIssues =
            cap.empty.length > 0 || cap.short.length > 0 || cap.overTokenLimit.length > 0 || cap.missingTrigger.length > 0}
          {#if !hasCaptionIssues}
            <p class="text-2xs text-ok tabular-nums" data-testid="preflight-captions-ok">
              {m.export_preflight_captions_ok({ avg: cap.averageTokens, max: cap.maxTokens })}
            </p>
          {:else}
            <ul class="flex flex-col gap-1 text-2xs tabular-nums">
              {#if cap.empty.length > 0}
                <li class="text-danger" data-testid="preflight-captions-empty">
                  {m.export_preflight_captions_empty({ count: cap.empty.length })}
                </li>
              {/if}
              {#if cap.overTokenLimit.length > 0}
                <li class="text-danger" data-testid="preflight-captions-tokens">
                  {m.export_preflight_captions_tokens_risk({ count: cap.overTokenLimit.length, max: cap.maxTokens })}
                </li>
              {/if}
              {#if cap.missingTrigger.length > 0}
                <li class="text-danger" data-testid="preflight-captions-missing-trigger">
                  {m.export_preflight_captions_missing_trigger({ count: cap.missingTrigger.length })}
                </li>
              {/if}
              {#if cap.short.length > 0}
                <li class="text-warn" data-testid="preflight-captions-short">
                  {m.export_preflight_captions_short({ count: cap.short.length })}
                </li>
              {/if}
            </ul>
          {/if}

          {#if cap.dirtyTags.length > 0}
            <div class="mt-0.5 flex flex-col gap-1.5 rounded-sm border border-warn/35 bg-warn-12/35 px-2.5 py-2" data-testid="preflight-dirty-tags">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="text-2xs font-medium text-warn tabular-nums">
                  {m.export_preflight_dirty_tags({ count: cap.dirtyTags.length })}
                </span>
                <Button
                  variant="outline"
                  size="xs"
                  onclick={() => onaddBlacklist(cap.dirtyTags.map((item) => item.tag))}
                  data-testid="preflight-add-dirty"
                >
                  <BanIcon class="size-3" />
                  {m.export_preflight_dirty_add()}
                </Button>
              </div>
              <ul class="flex flex-wrap gap-1">
                {#each cap.dirtyTags.slice(0, 12) as item (item.tag)}
                  <li class="rounded-sm border border-line2 bg-bg1 px-1.5 py-0.5 font-mono text-2xs text-fg2 tabular-nums">
                    {item.tag} ×{item.count}
                  </li>
                {/each}
              </ul>
            </div>
          {/if}
        {/if}
      </div>
    </div>
  {/if}
</section>

<Viewer items={viewerItems} bind:index={viewerIndex} bind:open={viewerOpen} />
