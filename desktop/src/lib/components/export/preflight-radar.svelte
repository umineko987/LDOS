<script lang="ts">
  import BanIcon from "@lucide/svelte/icons/ban";
  import BookmarkPlusIcon from "@lucide/svelte/icons/bookmark-plus";
  import ExternalLinkIcon from "@lucide/svelte/icons/external-link";
  import Undo2Icon from "@lucide/svelte/icons/undo-2";

  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import type { DatasetKind } from "#lib/api/queries/datasets.ts";
  import type { ExportLayout } from "#lib/api/queries/exports.ts";
  import type { KnowledgeResolvedTag } from "#lib/api/queries/knowledge-studio.ts";
  import {
    collectOnlineHref,
    otherNamesTooltip,
    primaryOtherName,
  } from "#lib/components/studio/semantic-helpers.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Viewer, type ViewerItem } from "#lib/components/viewer/index.ts";
  import { normalizeTag } from "#lib/domain/captions.ts";
  import type { BackfillQuerySuggestion, CoverageGapCode } from "#lib/domain/coverage.ts";
  import type { BasePriorTier } from "#lib/domain/knowledge-types.ts";
  import {
    PREFLIGHT_MEMBER_CAP,
    type AccidentalAbsorptionRisk,
    type AccidentalRiskCode,
    type AspectBucketKey,
    type BasePriorGuidanceCode,
    type CaptionStrategy,
    type PreflightReport,
    type PreflightStatus,
  } from "#lib/domain/preflight.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  const EMPTY_RESOLVED: ReadonlyMap<string, KnowledgeResolvedTag> = new Map();

  let {
    report,
    loading,
    captionsUnavailable = false,
    proseUnavailable = false,
    layout,
    datasetId = "",
    originalImages = false,
    triggerWord = "",
    resolvedByTag = EMPTY_RESOLVED,
    backfillQueries = [],
    onretry,
    onapplyRepeats,
    onaddBlacklist,
    onremoveBlacklist,
    onsavePersonalCard,
  }: {
    report: PreflightReport | null;
    loading: boolean;
    captionsUnavailable?: boolean;
    proseUnavailable?: boolean;
    layout: ExportLayout;
    datasetId?: string;
    originalImages?: boolean;
    triggerWord?: string;
    resolvedByTag?: ReadonlyMap<string, KnowledgeResolvedTag>;
    backfillQueries?: readonly BackfillQuerySuggestion[];
    onretry: () => void;
    onapplyRepeats: (repeats: number) => void;
    onaddBlacklist: (tags: readonly string[]) => void;
    onremoveBlacklist?: (tags: readonly string[]) => void;
    onsavePersonalCard?: () => void;
  } = $props();

  const image = useDatasetMedia(() => datasetId);

  let expanded = $state(false);
  let viewerOpen = $state(false);
  let viewerIndex = $state(0);

  const KIND_LABEL: Readonly<Record<DatasetKind, () => string>> = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  };

  const STATUS: Readonly<Record<PreflightStatus, () => string>> = {
    ready: m.export_preflight_status_ready,
    attention: m.export_preflight_status_attention,
    warning: m.export_preflight_status_warning,
  };


  const PRIOR_TIER_LABEL: Readonly<Record<BasePriorTier, () => string>> = {
    strong: m.preflight_prior_tier_strong,
    moderate: m.preflight_prior_tier_moderate,
    sparse: m.preflight_prior_tier_sparse,
    unlisted: m.preflight_prior_tier_unlisted,
  };

  const CAPTION_STRATEGY_LABEL: Readonly<Record<CaptionStrategy, () => string>> = {
    minimal_delta: m.preflight_strategy_minimal_delta,
    standard_booru: m.preflight_strategy_standard_booru,
    rich_descriptive: m.preflight_strategy_rich_descriptive,
  };

  const OVERFIT_RISK: Readonly<Record<"low" | "moderate" | "high", () => string>> = {
    low: m.preflight_overfit_low,
    moderate: m.preflight_overfit_moderate,
    high: m.preflight_overfit_high,
  };

  const GUIDANCE_NOTE_LABEL: Readonly<Record<BasePriorGuidanceCode, () => string>> = {
    strong_prior_light_budget: m.export_subject_common,
    unlisted_oc_needs_diversity: m.preflight_note_unlisted_oc_needs_diversity,
    under_recommended_images: m.preflight_note_under_recommended_images,
    low_cluster_diversity: m.preflight_note_low_cluster_diversity,
    healthy_budget_and_diversity: m.preflight_note_healthy_budget_and_diversity,
  };

  const RISK_TITLE: Readonly<Record<AccidentalRiskCode, () => string>> = {
    blacklisted_bias_tag: m.preflight_risk_blacklisted_bias_title,
    style_character_tag_blacklisted: m.preflight_risk_style_char_blacklisted_title,
    untagged_visual_leak: m.preflight_risk_untagged_leak_title,
    style_same_face_concentration: m.preflight_risk_same_face_title,
    character_single_artist_dominance: m.preflight_risk_single_artist_title,
    anti_pattern_surviving: m.preflight_risk_antipattern_title,
  };

  const GAP_LABEL: Readonly<Record<CoverageGapCode, () => string>> = {
    low_full_body: m.preflight_gap_low_full_body,
    low_close_up: m.preflight_gap_low_close_up,
    missing_side_back_views: m.preflight_gap_missing_side_back,
    missing_dynamic_angles: m.preflight_gap_missing_dynamic_angles,
    simple_background_bias: m.preflight_gap_simple_background,
    single_artist_dominance: m.preflight_gap_single_artist,
    tail_outfit: m.preflight_gap_tail_outfit,
    dominant_outfit: m.preflight_gap_dominant_outfit,
    subject_monoculture: m.preflight_gap_subject_monoculture,
    missing_scenery: m.preflight_gap_missing_scenery,
    same_face_contamination: m.preflight_gap_same_face,
  };

  function riskDescription(risk: AccidentalAbsorptionRisk): string {
    const pct = Math.round(risk.ratio * 100);
    switch (risk.code) {
      case "blacklisted_bias_tag":
        return m.preflight_risk_blacklisted_bias_desc({ count: risk.tags.length });
      case "style_character_tag_blacklisted":
        return m.preflight_risk_style_char_blacklisted_desc({ count: risk.tags.length });
      case "untagged_visual_leak":
        return m.preflight_risk_untagged_leak_desc({ count: risk.count, pct });
      case "style_same_face_concentration":
        return m.preflight_risk_same_face_desc({ count: risk.count, pct });
      case "character_single_artist_dominance":
        return m.preflight_risk_single_artist_desc({ artist: risk.tags[0] ?? "", pct });
      case "anti_pattern_surviving":
        return m.preflight_risk_antipattern_desc({ count: risk.count });
    }
  }

  function bucketLabel(key: AspectBucketKey): string {
    if (key === "extreme") return m.export_preflight_bucket_extreme();
    if (key === "unknown") return m.export_preflight_bucket_unknown();
    return key;
  }

  const artistBackfill = $derived(backfillQueries.find((item) => item.gap === "single_artist_dominance"));

  function backfillHref({ query, site }: BackfillQuerySuggestion): string {
    const kindParam = report?.repeats.kind === "style" ? "artist" : report?.repeats.kind === "character" ? "character" : "tag";
    return collectOnlineHref(datasetId, query, kindParam, site);
  }

  const maxBucketCount = $derived(
    report ? Math.max(1, ...report.resolution.buckets.map((bucket) => bucket.count)) : 1,
  );

  const viewerItems = $derived<ViewerItem[]>(
    (report?.resolution.lowRes ?? []).map((item) => ({
      id: item.asset_id,
      name: item.relative_path || item.name,
      src: image(item.asset_id, undefined, originalImages),
      thumb: image(item.asset_id, 256, originalImages),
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

<details
  bind:open={expanded}
  class="@container border-y border-line text-xs leading-5 text-fg2"
  data-testid="export-preflight"
  data-status={report?.status ?? (loading ? "loading" : "idle")}
>
  <summary class="cursor-pointer py-3 text-sm font-medium text-fg hover:text-fg2" data-testid="export-preflight-toggle">
    {m.export_preflight_title()}
    {#if report}
      <span class="ml-2 text-xs font-normal text-fg2" data-testid="preflight-status">{STATUS[report.status]()}</span>
    {:else if loading}
      <span class="ml-2 text-xs font-normal text-fg2" role="status">{m.export_preflight_loading()}</span>
    {/if}
  </summary>

  {#if expanded && report}
    {@const ledger = report.absorption}
    {@const guidance = ledger.basePriorGuidance}
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <span class="tabular-nums" data-testid="preflight-surviving">{m.export_preflight_total_images({ count: report.totalSurviving })}</span>
      {#if onsavePersonalCard && report.totalSurviving > 0}
        <Button variant="outline" size="sm" onclick={onsavePersonalCard} data-testid="preflight-save-personal-card">
          <BookmarkPlusIcon />{m.preflight_save_personal_card()}
        </Button>
      {/if}
    </div>

    {#if report.sampledCap}
      <p class="text-2xs text-fg3" data-testid="preflight-sampled-cap">
        {m.export_preflight_sampled_cap({ cap: PREFLIGHT_MEMBER_CAP, total: report.totalSurviving })}
      </p>
    {/if}

    <div class="flex flex-col gap-3 pb-4" data-testid="preflight-absorption-ledger">
      <div class="flex flex-wrap items-baseline justify-between gap-2">
        <h3 class="text-sm font-medium wrap-anywhere text-fg">
          {m.preflight_ledger_title()}
          {#if triggerWord.trim()}<span class="ml-1 font-mono text-xs text-fg2">{triggerWord.trim()}</span>{/if}
        </h3>
        <span class="text-xs text-fg2 tabular-nums">
          {#if report.naturalLanguageMode}
            {m.preflight_ledger_nl_counts({ risks: ledger.accidentalRisks.length })}
          {:else}
            {m.preflight_ledger_counts({
              absorbed: ledger.expectedAbsorbed.length,
              risks: ledger.accidentalRisks.length,
            })}
          {/if}
        </span>
      </div>

      {#if report.naturalLanguageMode}
        <p data-testid="preflight-nl-mode-note">{m.export_preflight_prose_note()}</p>
      {/if}

      {#if ledger.accidentalRisks.length > 0}
        <div class="space-y-2" data-testid="preflight-accidental-risks">
          <h4 class="font-medium text-fg">{m.preflight_risks_heading({ count: ledger.accidentalRisks.length })}</h4>
          <ul class="space-y-3">
            {#each ledger.accidentalRisks as risk (risk.code)}
              <li class="space-y-1" data-risk-code={risk.code} data-severity={risk.severity}>
                <div class="flex flex-wrap items-start justify-between gap-2">
                  <div class="min-w-0 flex-[1_1_224px] wrap-anywhere">
                    <span class={risk.severity === "high" ? "font-medium text-warn" : "font-medium text-fg"}>{RISK_TITLE[risk.code]()}</span>
                    <p>{riskDescription(risk)}</p>
                  </div>
                  <div class="flex flex-wrap items-center gap-2">
                    {#if (risk.code === "blacklisted_bias_tag" || risk.code === "style_character_tag_blacklisted") && onremoveBlacklist && risk.tags.length > 0}
                      <Button
                        variant="outline"
                        size="sm"
                        onclick={() => onremoveBlacklist(risk.tags)}
                        data-testid="preflight-unblacklist-bias"
                      >
                        <Undo2Icon class="size-3" />
                        {m.preflight_risk_unblacklist()}
                      </Button>
                    {:else if (risk.code === "untagged_visual_leak" || risk.code === "anti_pattern_surviving") && datasetId}
                      <a
                        href={`#/datasets/${encodeURIComponent(datasetId)}/tag`}
                        class="inline-flex min-h-control items-center gap-1 text-fg underline decoration-line3 underline-offset-4 hover:decoration-fg"
                      >
                        {m.preflight_risk_open_studio()}
                        <ExternalLinkIcon class="size-2.5" />
                      </a>
                    {:else if risk.code === "style_same_face_concentration" && datasetId}
                      <a
                        href={`#/datasets/${encodeURIComponent(datasetId)}/atlas`}
                        class="inline-flex min-h-control items-center gap-1 text-fg underline decoration-line3 underline-offset-4 hover:decoration-fg"
                      >
                        {m.preflight_risk_open_atlas()}
                        <ExternalLinkIcon class="size-2.5" />
                      </a>
                    {:else if risk.code === "character_single_artist_dominance" && datasetId && artistBackfill}
                      <a
                        href={backfillHref(artistBackfill)}
                        class="inline-flex min-h-control items-center gap-1 text-fg underline decoration-line3 underline-offset-4 hover:decoration-fg"
                      >
                        {m.preflight_backfill_action()}
                        <ExternalLinkIcon class="size-2.5" />
                      </a>
                    {/if}
                  </div>
                </div>
                {#if risk.tags.length > 0}
                  <ul class="flex flex-wrap gap-x-3 gap-y-1">
                    {#each risk.tags.slice(0, 10) as tag (tag)}
                      {@const resolved = resolvedByTag.get(normalizeTag(tag))}
                      {@const other = primaryOtherName(resolved, tag)}
                      <li
                        class="font-mono text-xs wrap-anywhere text-fg2"
                        title={otherNamesTooltip(tag, resolved)}
                      >
                        {tag}{#if other} <span class="font-sans text-fg3">· {other}</span>{/if}
                      </li>
                    {/each}
                  </ul>
                {/if}
              </li>
            {/each}
          </ul>
        </div>
      {/if}

      {#if !report.naturalLanguageMode}
        <div class="space-y-1" data-testid="preflight-expected-absorbed">
          <h4 class="font-medium text-fg">{m.preflight_expected_heading({ count: ledger.expectedAbsorbed.length })}</h4>
          {#if ledger.expectedAbsorbed.length > 0}
            <p>{m.preflight_expected_hint()}</p>
            <ul class="flex flex-wrap gap-x-3 gap-y-1">
              {#each ledger.expectedAbsorbed.slice(0, 24) as item (item.tag)}
                {@const resolved = resolvedByTag.get(normalizeTag(item.tag))}
                {@const other = primaryOtherName(resolved, item.tag)}
                <li
                  class="inline-flex min-w-0 flex-wrap items-center gap-1 wrap-anywhere"
                  title={otherNamesTooltip(item.tag, resolved)}
                >
                  <span class="font-mono text-fg">{item.tag}</span>
                  {#if other}
                    <span class="text-fg3">{other}</span>
                  {/if}
                  <span class="text-2xs text-fg2 tabular-nums">
                    {item.source === "prior_omitted"
                      ? m.preflight_absorbed_prior()
                      : `${Math.round(item.ratio * 100)}%`}
                  </span>
                </li>
              {/each}
            </ul>
          {:else}
            <p>{m.preflight_expected_empty()}</p>
          {/if}
        </div>
      {/if}

      <div class="space-y-2 border-t border-line pt-4" data-testid="preflight-base-prior">
        <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h3 class="text-sm font-medium text-fg">{m.export_subject_guidance()}</h3>
          <span>{PRIOR_TIER_LABEL[guidance.priorTier]()}</span>
          <span>{OVERFIT_RISK[guidance.overfitRisk]()}</span>
        </div>

        <div class="flex flex-wrap items-center gap-x-4 gap-y-1 tabular-nums">
          <span>
            {m.preflight_recommended_range({
              current: guidance.imageCount,
              min: guidance.recommendedImageRange[0],
              max: guidance.recommendedImageRange[1],
            })}
          </span>
          <span>
            {m.preflight_caption_strategy({ strategy: CAPTION_STRATEGY_LABEL[guidance.captionStrategy]() })}
          </span>
          {#if guidance.effectiveClusterCount !== null && guidance.diversityEntropy !== null}
            <span data-testid="preflight-cluster-diversity">
              {m.preflight_cluster_diversity({
                clusters: guidance.effectiveClusterCount.toFixed(1),
                entropy: Math.round(guidance.diversityEntropy * 100),
              })}
            </span>
          {/if}
        </div>

        {#if guidance.notes.length > 0}
          <ul class="list-disc space-y-1 pl-4">
            {#each guidance.notes as code (code)}
              <li>{GUIDANCE_NOTE_LABEL[code]()}</li>
            {/each}
          </ul>
        {/if}

        {#if backfillQueries.length > 0 && datasetId}
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1" data-testid="preflight-backfill-gaps">
            <span>{m.preflight_backfill_heading()}</span>
            {#each backfillQueries.slice(0, 4) as suggestion, idx (`${suggestion.gap}:${idx}`)}
              <a
                href={backfillHref(suggestion)}
                class="inline-flex min-h-control items-center gap-1 wrap-anywhere text-fg underline decoration-line3 underline-offset-4 hover:decoration-fg"
                title={suggestion.query}
                data-testid="preflight-backfill-link"
              >
                <span>
                  {suggestion.targetClusterLabel
                    ? `${GAP_LABEL[suggestion.gap]()} · ${suggestion.targetClusterLabel}`
                    : GAP_LABEL[suggestion.gap]()}
                </span>
                <ExternalLinkIcon class="size-2.5 flex-none" />
              </a>
            {/each}
          </div>
        {/if}
      </div>
    </div>

    <div
      class="flex flex-wrap items-center justify-between gap-2 border-t border-line py-4"
      data-testid="preflight-repeats"
    >
      <div class="flex min-w-0 flex-col gap-0.5">
        <span class="text-sm font-medium text-fg tabular-nums">
          {m.export_preflight_repeats_recommend({
            repeats: report.repeats.recommendedRepeats,
            steps: report.repeats.recommendedStepsPerEpoch,
            kind: KIND_LABEL[report.repeats.kind](),
            min: report.repeats.targetRange[0],
            max: report.repeats.targetRange[1],
          })}
        </span>
        {#if layout === "kohya"}
          <span class="tabular-nums" data-testid="preflight-repeats-current">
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
          size="sm"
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

    <div class="grid gap-5 border-t border-line py-4 @2xl:grid-cols-2">
      <div class="flex min-w-0 flex-col gap-2" data-testid="preflight-resolution">
        <div class="flex flex-wrap items-baseline justify-between gap-2">
          <h3 class="text-sm font-medium text-fg">{m.export_preflight_resolution()}</h3>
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
          <details data-testid="preflight-lowres">
            <summary class="cursor-pointer py-1 font-medium text-fg2 hover:text-fg" data-testid="preflight-lowres-toggle">
              {m.export_preflight_low_res({ count: report.resolution.lowRes.length })}
            </summary>
            <ul class="mt-1.5 flex max-h-36 flex-col gap-0.5 overflow-y-auto">
              {#each report.resolution.lowRes as item, index (item.asset_id)}
                <li>
                  <button
                    type="button"
                    class="flex min-h-control w-full items-center justify-between gap-2 rounded-sm px-2 py-1 text-left font-mono text-xs text-fg2 hover:bg-bg2 hover:text-fg"
                    onclick={() => openLowRes(index)}
                    data-testid="preflight-lowres-item"
                  >
                    <span class="min-w-0 flex-1 truncate">{item.relative_path || item.name}</span>
                    <span class="flex-none text-fg2 tabular-nums">
                      {item.width > 0 && item.height > 0 ? `${item.width}×${item.height}` : "0×0"}
                    </span>
                  </button>
                </li>
              {/each}
            </ul>
          </details>
        {/if}
      </div>

      <div class="flex min-w-0 flex-col gap-2" data-testid="preflight-captions">
        {#if report.prose}
          {@const prose = report.prose}
          <h3 class="text-sm font-medium text-fg" data-testid="preflight-prose">{m.export_preflight_prose_budget({ limit: prose.tokenLimit })}</h3>
          {#if prose.empty.length}
            <p class="tabular-nums" data-testid="preflight-prose-empty">{m.export_prose_missing_count({ count: prose.empty.length })}</p>
          {/if}
          {#if prose.overTokenLimit.length}
            <p class="tabular-nums" data-testid="preflight-prose-tokens">
              {m.export_preflight_prose_long({ count: prose.overTokenLimit.length, max: prose.maxTokens })}
            </p>
          {:else if prose.empty.length < prose.total}
            <p class="tabular-nums">{m.export_preflight_prose_ok({ avg: prose.averageTokens, max: prose.maxTokens })}</p>
          {/if}
        {:else if proseUnavailable}
          <p>{m.export_prose_unavailable()}</p>
        {/if}
        {#if !report.naturalLanguageMode && report.captions === null}
          <p class="text-2xs text-fg3">
            {captionsUnavailable ? m.export_preflight_captions_unavailable() : m.export_preflight_loading()}
          </p>
        {:else if report.captions}
          {@const cap = report.captions}
          <h3 class="text-sm font-medium text-fg">{m.export_preflight_tags_budget({ limit: cap.tokenLimit })}</h3>
          {@const hasCaptionIssues =
            cap.empty.length > 0 || cap.short.length > 0 || cap.overTokenLimit.length > 0 || cap.missingTrigger.length > 0}
          {#if !hasCaptionIssues}
            <p class="tabular-nums" data-testid="preflight-captions-ok">
              {m.export_preflight_captions_ok({ avg: cap.averageTokens, max: cap.maxTokens })}
            </p>
          {:else}
            <ul class="flex flex-col gap-1 tabular-nums">
              {#if cap.empty.length > 0}
                <li data-testid="preflight-captions-empty">
                  {m.export_preflight_captions_empty({ count: cap.empty.length })}
                </li>
              {/if}
              {#if cap.overTokenLimit.length > 0}
                <li data-testid="preflight-captions-tokens">
                  {m.export_preflight_captions_tokens_risk({ count: cap.overTokenLimit.length, max: cap.maxTokens })}
                </li>
              {/if}
              {#if cap.missingTrigger.length > 0}
                <li data-testid="preflight-captions-missing-trigger">
                  {m.export_preflight_captions_missing_trigger({ count: cap.missingTrigger.length })}
                </li>
              {/if}
              {#if cap.short.length > 0}
                <li data-testid="preflight-captions-short">
                  {m.export_preflight_captions_short({ count: cap.short.length })}
                </li>
              {/if}
            </ul>
          {/if}

          {#if cap.dirtyTags.length > 0}
            <div class="space-y-2" data-testid="preflight-dirty-tags">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="font-medium text-fg tabular-nums">
                  {m.export_preflight_dirty_tags({ count: cap.dirtyTags.length })}
                </span>
                <Button
                  variant="outline"
                  size="sm"
                  onclick={() => onaddBlacklist(cap.dirtyTags.map((item) => item.tag))}
                  data-testid="preflight-add-dirty"
                >
                  <BanIcon class="size-3" />
                  {m.export_preflight_dirty_add()}
                </Button>
              </div>
              <ul class="flex flex-wrap gap-x-3 gap-y-1">
                {#each cap.dirtyTags.slice(0, 12) as item (item.tag)}
                  <li class="font-mono text-xs wrap-anywhere tabular-nums">
                    {item.tag} ×{item.count}
                  </li>
                {/each}
              </ul>
            </div>
          {/if}
        {/if}
      </div>
    </div>
    <Viewer {datasetId} items={viewerItems} bind:index={viewerIndex} bind:open={viewerOpen} />
  {:else if expanded && !loading}
    <p class="flex flex-wrap items-center gap-2 pb-3" role="status">
      {m.export_preflight_unavailable()}
      <Button variant="outline" size="sm" onclick={onretry}>{m.common_retry()}</Button>
    </p>
  {/if}
</details>
