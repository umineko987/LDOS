<script lang="ts">
  import ArrowUpRightIcon from "@lucide/svelte/icons/arrow-up-right";
  import Columns2Icon from "@lucide/svelte/icons/columns-2";
  import InfoIcon from "@lucide/svelte/icons/info";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import Maximize2Icon from "@lucide/svelte/icons/maximize-2";
  import ShieldAlertIcon from "@lucide/svelte/icons/shield-alert";

  import type { DatasetKind } from "#lib/api/queries/datasets.ts";
  import type { SameFaceAuditResponse } from "#lib/api/queries/knowledge.ts";
  import { ModelGate } from "#lib/components/model-install/index.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import type { AtlasLens, AtlasModel } from "#lib/domain/atlas-model.ts";
  import type { KeepPlan } from "#lib/domain/atlas-ops.ts";
  import type { AttentionQueue } from "#lib/domain/atlas-review.ts";
  import {
    hasAuthorCoverage,
    type BackfillQuerySuggestion,
    type DatasetCoverageReport,
    type FormClusterStatus,
    type SubjectBucketKey,
  } from "#lib/domain/coverage.ts";
  import { CLUSTER_PALETTE, clusterColorIndex, rgbCss } from "#lib/gfx/atlas/scene.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 地图右侧面板：
  // 1) 总览与簇：选区缩略预览与审查台直达、跨透镜最远点采样、过占比提示、离群图、画风偏离边缘、簇列表；
  // 2) 覆盖与审计：角色形态矩阵（可直达审查台）+ 四维覆盖雷达 + 定向补采，或画风同脸审计（可直达对比审查）+ 主体多样性。

  interface Props {
    model: AtlasModel;
    liveTotal: number;
    method: string | null;
    datasetKind?: DatasetKind;
    lens?: AtlasLens;
    carriedSelection?: boolean;
    selection: { readonly live: readonly number[]; readonly removed: readonly number[] };
    keepN: number;
    plan: KeepPlan | null;
    flaggedQueues?: readonly AttentionQueue[];
    styleFarIndices?: readonly number[];
    showRemoved: boolean;
    busy: boolean;
    coverage?: DatasetCoverageReport | null;
    sameFaceAudit?: SameFaceAuditResponse | null;
    sameFaceBusy?: boolean;
    thumbnailUrl: (index: number) => string;
    thumbnailByAssetId?: (assetId: string) => string;
    clusterLabel: (cluster: number) => string;
    onkeepn: (n: number) => void;
    onpreview: () => void;
    onapply: () => void;
    oncancelplan: () => void;
    onclear: () => void;
    ontag: () => void;
    onremove: () => void;
    onrestore: () => void;
    onselectcluster: (cluster: number, additive: boolean) => void;
    onselectassets?: (assetIds: readonly string[], additive?: boolean) => void;
    onfocus: (index: number) => void;
    onshowremoved: (show: boolean) => void;
    onrunsameface?: (force: boolean) => void;
    onbackfill?: (query: string, site: "danbooru" | "pixiv") => void;
    onopenreviewselection?: (split?: boolean) => void;
    onopenreviewoutliers?: (focusIdx?: number) => void;
    onopenreviewstylefar?: () => void;
    onopenreviewsameface?: (clusterId: number, assetIds: readonly string[]) => void;
    onopenreviewform?: (clusterId: string | number, label: string, assetIds: readonly string[], status: FormClusterStatus) => void;
    onopenqueue?: (queue: AttentionQueue) => void;
    oninspectselection?: (index: number) => void;
  }

  let {
    model,
    liveTotal,
    method,
    datasetKind = "character",
    lens = "content",
    carriedSelection = false,
    selection,
    keepN,
    plan,
    flaggedQueues = [],
    styleFarIndices = [],
    showRemoved,
    busy,
    coverage = null,
    sameFaceAudit = null,
    sameFaceBusy = false,
    thumbnailUrl,
    thumbnailByAssetId,
    clusterLabel,
    onkeepn,
    onpreview,
    onapply,
    oncancelplan,
    onclear,
    ontag,
    onremove,
    onrestore,
    onselectcluster,
    onselectassets,
    onfocus,
    onshowremoved,
    onrunsameface,
    onbackfill,
    onopenreviewselection,
    onopenreviewoutliers,
    onopenreviewstylefar,
    onopenreviewsameface,
    onopenreviewform,
    onopenqueue,
    oninspectselection,
  }: Props = $props();

  const MAX_OUTLIERS = 24;
  const MAX_PREVIEW_STRIP = 6;
  type PanelTab = "overview" | "audit";
  let tab = $state<PanelTab>("overview");
  let ccipReady = $state(false);

  function localizedBackfillReason(item: BackfillQuerySuggestion): string {
    switch (item.reasonCode) {
      case "low_full_body":
        return m.atlas_gap_low_full_body();
      case "low_close_up":
        return m.atlas_gap_low_close_up();
      case "missing_side_back_views":
        return m.atlas_gap_missing_side_back_views();
      case "missing_dynamic_angles":
        return m.atlas_gap_missing_dynamic_angles();
      case "simple_background_bias":
        return m.atlas_gap_simple_background_bias();
      case "single_artist_dominance":
        return m.atlas_gap_single_artist_dominance({ author: item.reasonParams.author ?? "" });
      case "tail_outfit":
        return m.atlas_gap_tail_outfit({
          label: item.reasonParams.label ?? "",
          count: item.reasonParams.count ?? 0,
          maxImages: item.reasonParams.maxImages ?? 6,
        });
      case "dominant_outfit":
        return m.atlas_gap_dominant_outfit({ label: item.reasonParams.label ?? "" });
      case "subject_monoculture":
        return m.atlas_gap_subject_monoculture();
      case "missing_scenery":
        return m.atlas_gap_missing_scenery();
      case "same_face_contamination":
        return m.atlas_gap_same_face_contamination();
      default:
        return item.reason;
    }
  }

  const tabOptions = $derived<{ value: PanelTab; label: string }[]>([
    { value: "overview", label: m.atlas_tab_overview() },
    { value: "audit", label: m.atlas_tab_audit() },
  ]);

  const selectedCount = $derived(selection.live.length + selection.removed.length);
  const crossTabQueues = $derived(
    flaggedQueues.filter(
      (q) => q.kind === "same_face" || q.kind === "form_tail" || q.kind === "form_dominant" || q.kind === "era_window",
    ),
  );
  const previewIndices = $derived(
    (selection.live.length ? selection.live : selection.removed).slice(0, MAX_PREVIEW_STRIP),
  );
  const clusters = $derived(model.clusterList.filter((cluster) => cluster.liveSize > 0));
  const over = $derived(
    model.clusterList.filter((cluster) => cluster.overRepresented).sort((a, b) => b.liveShare - a.liveShare),
  );
  const outliers = $derived(model.outliers.slice(0, MAX_OUTLIERS));
  const styleFarPreview = $derived(styleFarIndices.slice(0, MAX_PREVIEW_STRIP));
  const percent = (share: number) => Math.round(share * 100);
  const swatch = (cluster: number) => rgbCss(CLUSTER_PALETTE[clusterColorIndex(cluster, CLUSTER_PALETTE.length)]!);

  const FORM_STATUS_LABELS: Record<FormClusterStatus, () => string> = {
    tail: m.atlas_form_status_tail,
    dominant: m.atlas_form_status_dominant,
    balanced: m.atlas_form_status_balanced,
  };
  const FORM_STATUS_TONE: Record<FormClusterStatus, string> = {
    tail: "border-warn/35 bg-warn-12 text-warn",
    dominant: "border-warn/35 bg-warn-12 text-warn",
    balanced: "border-ok/30 bg-ok-12 text-ok",
  };

  const SUBJECT_LABELS: Record<SubjectBucketKey, () => string> = {
    solo_female: m.atlas_subject_solo_female,
    solo_male: m.atlas_subject_solo_male,
    multi_subject: m.atlas_subject_multi,
    scenery_no_humans: m.atlas_subject_scenery,
    other: m.atlas_subject_other,
  };

  // 四维覆盖雷达的 4 个归一化得分（0.1..1.0），用于暗房 SVG 菱形图。
  const radarScores = $derived.by(() => {
    const r = coverage?.radar;
    if (!r || r.totalAssets === 0) return null;
    const shareOf = <K extends string>(list: readonly { key: K; share: number }[], key: K) =>
      list.find((item) => item.key === key)?.share ?? 0;

    const sideBack = shareOf(r.viewpoint, "profile") + shareOf(r.viewpoint, "from_behind") + shareOf(r.viewpoint, "from_above_below");
    const viewpointScore = Math.min(1, 0.2 + sideBack * 2.2);

    const framingBalanced =
      (shareOf(r.framing, "full_body") >= 0.15 ? 0.45 : shareOf(r.framing, "full_body") * 3) +
      (shareOf(r.framing, "close_up") >= 0.1 ? 0.3 : shareOf(r.framing, "close_up") * 3) +
      (shareOf(r.framing, "upper_body") + shareOf(r.framing, "cowboy_shot") > 0 ? 0.25 : 0);
    const framingScore = Math.min(1, Math.max(0.15, framingBalanced));

    const complexBg = shareOf(r.background, "complex");
    const simpleBg = shareOf(r.background, "simple");
    const bgScore = Math.min(1, Math.max(0.15, complexBg > 0 ? 0.35 + complexBg * 0.85 : 1 - simpleBg * 0.8));

    const authorScore =
      !hasAuthorCoverage(r.authorDiversity.knownAuthorCount, r.totalAssets)
        ? 0.35
        : Math.min(1, Math.max(0.15, 1 - Math.max(0, r.authorDiversity.dominantShare - 0.25)));

    return { viewpointScore, framingScore, bgScore, authorScore };
  });

  const radarPolygon = $derived.by(() => {
    if (!radarScores) return "";
    const cx = 82;
    const cy = 62;
    const maxR = 42;
    const pts: [number, number][] = [
      [cx, cy - radarScores.viewpointScore * maxR],
      [cx + radarScores.framingScore * maxR, cy],
      [cx, cy + radarScores.bgScore * maxR],
      [cx - radarScores.authorScore * maxR, cy],
    ];
    return pts.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(" ");
  });

  function selectAssetsAndOverview(assetIds: readonly string[], additive = false) {
    onselectassets?.(assetIds, additive);
    tab = "overview";
  }

  function riskTone(risk: "low" | "moderate" | "high"): string {
    if (risk === "high") return "border-danger/40 bg-danger-12 text-danger";
    if (risk === "moderate") return "border-warn/40 bg-warn-12 text-warn";
    return "border-ok/35 bg-ok-12 text-ok";
  }

  function riskLabel(risk: "low" | "moderate" | "high"): string {
    if (risk === "high") return m.atlas_same_face_risk_high();
    if (risk === "moderate") return m.atlas_same_face_risk_moderate();
    return m.atlas_same_face_risk_low();
  }
</script>

<aside class="flex min-h-0 flex-col gap-3.5 overflow-y-auto border-l border-line bg-bg1 p-4" data-testid="atlas-panel">
  <div class="flex flex-col gap-2">
    <div class="flex flex-col gap-0.5">
      <h2 class="text-sm font-semibold text-fg">{m.atlas_title()}</h2>
      <span class="text-xs text-fg3" data-testid="atlas-summary">
        {#if method}{method} · {/if}{m.atlas_summary({ count: liveTotal, clusters: clusters.length })}
      </span>
    </div>

    <Segmented
      size="sm"
      label={m.atlas_title()}
      value={tab}
      options={tabOptions}
      onchange={(next) => (tab = next)}
      class="w-full"
      data-testid="atlas-panel-tabs"
    />
  </div>

  {#if tab === "overview"}
    {#if selectedCount}
      <section class="flex flex-col gap-2.5 rounded-lg border border-line2 bg-bg2 p-3" data-testid="atlas-selection" data-count={selectedCount}>
        <div class="flex items-center gap-2">
          <h3 class="text-sm font-medium text-fg">{m.atlas_selected({ count: selectedCount })}</h3>
          <span class="grow"></span>
          <Button variant="ghost" size="xs" onclick={onclear}>{m.atlas_clear()} <Kbd>Esc</Kbd></Button>
        </div>

        <!-- 选中缩略预览条：点击单张即开原图，直接进入审查台对比 -->
        {#if previewIndices.length > 0}
          <div class="flex items-center gap-1">
            {#each previewIndices as idx (idx)}
              <button
                type="button"
                class="size-10 flex-none overflow-hidden rounded-sm border border-line bg-bg0 transition-colors hover:border-gold"
                title={model.names[idx] ?? model.ids[idx] ?? ""}
                onclick={() => oninspectselection?.(idx)}
              >
                <img crossorigin="anonymous" src={thumbnailUrl(idx)} alt="" loading="lazy" class="size-full object-cover" />
              </button>
            {/each}
            {#if selectedCount > previewIndices.length}
              <span class="px-1 font-mono text-2xs text-fg3 tabular-nums">+{selectedCount - previewIndices.length}</span>
            {/if}
          </div>
        {/if}

        {#if onopenreviewselection}
          <div class="flex items-center gap-1.5">
            <Button
              variant="primary"
              size="sm"
              class="flex-1"
              onclick={() => onopenreviewselection(Boolean(plan))}
              data-testid="atlas-open-review"
            >
              <Columns2Icon />
              {m.atlas_review_open_selection({ count: selectedCount })}
              <Kbd class="border-gold-ink/25 bg-transparent text-current shadow-none">R</Kbd>
            </Button>
            {#if selection.live.length === 1 && oninspectselection}
              <Button
                variant="outline"
                size="sm"
                onclick={() => oninspectselection(selection.live[0]!)}
                title={m.atlas_viewer_open()}
                data-testid="atlas-inspect-single"
              >
                <Maximize2Icon />
              </Button>
            {/if}
          </div>
        {/if}

        {#if carriedSelection}
          <p class="rounded-sm border border-info/30 bg-info-12 px-2 py-1 text-2xs leading-4 text-info" data-testid="atlas-dual-space-hint">
            {m.atlas_dual_space_hint({ count: selection.live.length })}
          </p>
        {/if}

        {#if selection.live.length >= 2}
          {#if model.vectors}
            <div class="flex items-center gap-1.5 text-xs text-fg2">
              <span>{lens === "content" && carriedSelection ? m.atlas_keep_content_label() : m.atlas_keep_prefix()}</span>
              <Input
                type="number"
                class="h-6 w-16 px-1.5 text-xs tabular-nums"
                min={1}
                max={selection.live.length}
                value={keepN}
                aria-label={m.atlas_keep_label()}
                oninput={(event) => onkeepn(Number((event.currentTarget as HTMLInputElement).value))}
                data-testid="atlas-keep-n"
              />
              <span>{m.atlas_keep_suffix()}</span>
              <span class="grow"></span>
              <Button variant="outline" size="sm" onclick={onpreview} data-testid="atlas-keep-preview">{m.atlas_keep_preview()}</Button>
            </div>
            {#if plan}
              <p class="text-xs leading-5 text-fg2" data-testid="atlas-keep-hint">
                {m.atlas_keep_hint({ keep: plan.keep.length, drop: plan.drop.length })}
              </p>
              <div class="flex flex-wrap items-center gap-1.5">
                {#if onopenreviewselection}
                  <Button
                    variant="outline"
                    size="sm"
                    onclick={() => onopenreviewselection(true)}
                    data-testid="atlas-keep-review"
                  >
                    <Columns2Icon />{m.atlas_keep_review()}
                  </Button>
                {/if}
                <Button
                  variant="destructive"
                  size="sm"
                  onclick={onapply}
                  disabled={busy || !plan.drop.length}
                  data-testid="atlas-keep-apply"
                >
                  {m.atlas_keep_apply({ count: plan.drop.length })}
                </Button>
                <Button variant="ghost" size="sm" onclick={oncancelplan}>{m.atlas_keep_cancel()}</Button>
              </div>
            {/if}
          {:else}
            <p class="text-xs text-fg3">{m.atlas_keep_unavailable()}</p>
          {/if}
        {/if}

        <div class="flex flex-wrap items-center gap-1.5">
          {#if selection.live.length}
            <Button variant="outline" size="sm" onclick={ontag} disabled={busy} data-testid="atlas-tag">
              {m.atlas_tag()} <Kbd>T</Kbd>
            </Button>
            <Button variant="destructive" size="sm" onclick={onremove} disabled={busy} data-testid="atlas-remove">
              {m.atlas_remove({ count: selection.live.length })} <Kbd>X</Kbd>
            </Button>
          {/if}
          {#if selection.removed.length}
            <Button variant="outline" size="sm" onclick={onrestore} disabled={busy} data-testid="atlas-restore">
              {m.atlas_restore({ count: selection.removed.length })}
            </Button>
          {/if}
        </div>
      </section>
    {:else if flaggedQueues.length > 0 && onopenqueue}
      <section
        class="flex flex-col gap-2.5 rounded-lg border border-line2 bg-bg2/85 p-3"
        data-testid="atlas-attention-inbox"
      >
        <div class="flex flex-col gap-1">
          <div class="flex items-center gap-1.5">
            <span class="size-2 shrink-0 rounded-full bg-warn" aria-hidden="true"></span>
            <h3 class="text-xs font-semibold text-fg">
              {m.atlas_attention_banner_title({ count: flaggedQueues.length })}
            </h3>
          </div>
          <p class="text-2xs leading-4 text-fg2">{m.atlas_attention_banner_desc()}</p>
        </div>

        <Button
          variant="primary"
          size="sm"
          class="w-full"
          onclick={() => onopenqueue(flaggedQueues[0]!)}
          data-testid="atlas-start-guided-review"
        >
          <Columns2Icon />
          {m.atlas_attention_banner_start()}
          <Kbd class="border-gold-ink/25 bg-transparent text-current shadow-none">R</Kbd>
        </Button>

        {#if crossTabQueues.length > 0}
          <div class="flex flex-col gap-1 border-t border-line/80 pt-2">
            {#each crossTabQueues as q (q.id)}
              <button
                type="button"
                class="flex items-center gap-1.5 rounded-sm px-2 py-1 text-left text-xs text-fg2 transition-colors hover:bg-bg3 hover:text-fg"
                onclick={() => onopenqueue(q)}
              >
                <span class="size-1.5 shrink-0 rounded-full {q.severity === 'high' ? 'bg-danger' : 'bg-warn'}" aria-hidden="true"></span>
                <span class="min-w-0 flex-1 truncate">{q.label}</span>
                <span class="shrink-0 font-mono text-2xs text-fg3 tabular-nums">{q.indices.length}</span>
              </button>
            {/each}
          </div>
        {/if}
      </section>
    {/if}

    {#each over as cluster (cluster.id)}
      <section
        class="flex flex-col items-start gap-2 rounded-lg border border-warn/35 bg-warn-12/45 p-3 text-xs leading-5 text-fg2"
        data-testid="atlas-hint-cluster"
        data-cluster={cluster.id}
      >
        <p class="text-fg">{m.atlas_hint_over({ cluster: clusterLabel(cluster.id), share: percent(cluster.liveShare) })}</p>
        <Button variant="outline" size="sm" onclick={(event) => onselectcluster(cluster.id, event.shiftKey)}>
          {m.atlas_hint_select()}
        </Button>
      </section>
    {/each}

    {#if outliers.length}
      <section class="flex flex-col gap-2" data-testid="atlas-outliers" data-count={model.outliers.length}>
        <div class="flex items-center justify-between gap-2">
          <h3 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.atlas_outliers({ count: model.outliers.length })}</h3>
          {#if onopenreviewoutliers}
            <Button
              variant="outline"
              size="xs"
              onclick={() => onopenreviewoutliers()}
              data-testid="atlas-outliers-review"
            >
              <Columns2Icon />{m.atlas_outliers_review({ count: model.outliers.length })}
            </Button>
          {/if}
        </div>
        <div class="flex flex-wrap gap-1.5">
          {#each outliers as index (index)}
            <button
              type="button"
              class="size-[46px] overflow-hidden rounded-sm border border-line bg-bg3 transition-colors duration-(--t-color) hover:border-line3 focus-visible:border-fg"
              title={m.atlas_outlier_score({ score: model.outlier[index]!.toFixed(2) })}
              onclick={() => onfocus(index)}
              ondblclick={() => onopenreviewoutliers?.(index)}
              data-asset={model.ids[index]}
            >
              <img crossorigin="anonymous" src={thumbnailUrl(index)} alt="" loading="lazy" class="size-full object-cover" />
            </button>
          {/each}
        </div>
      </section>
    {/if}

    {#if lens === "style" && styleFarIndices.length > 0}
      <section
        class="flex flex-col gap-2 rounded-lg border border-warn/30 bg-bg2/55 p-3"
        data-testid="atlas-style-far"
        data-count={styleFarIndices.length}
      >
        <div class="flex items-center justify-between gap-2">
          <h3 class="text-xs font-medium text-fg">{m.atlas_style_far_title({ count: styleFarIndices.length })}</h3>
        </div>
        <div class="flex flex-wrap gap-1.5">
          {#each styleFarPreview as index (index)}
            <button
              type="button"
              class="size-[42px] overflow-hidden rounded-sm border border-line bg-bg0 transition-colors hover:border-line3"
              title={m.atlas_style_distance_metric({ dist: (model.styleDistance[index] ?? 0).toFixed(3) })}
              onclick={() => onfocus(index)}
            >
              <img crossorigin="anonymous" src={thumbnailUrl(index)} alt="" loading="lazy" class="size-full object-cover" />
            </button>
          {/each}
        </div>
        {#if onopenreviewstylefar}
          <Button
            variant="outline"
            size="xs"
            class="self-start"
            onclick={onopenreviewstylefar}
            data-testid="atlas-style-far-review"
          >
            <Columns2Icon />{m.atlas_style_far_review({ count: styleFarIndices.length })}
          </Button>
        {/if}
      </section>
    {/if}

    {#if clusters.length}
      <section class="flex flex-col gap-0.5" data-testid="atlas-clusters">
        <div class="flex items-baseline gap-2 pb-1">
          <h3 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.atlas_clusters()}</h3>
          <span class="grow"></span>
          <span class="text-2xs text-fg3">{m.atlas_share_threshold({ share: percent(model.shareThreshold) })}</span>
        </div>
        {#each clusters as cluster (cluster.id)}
          <button
            type="button"
            class="relative grid h-7 grid-cols-[10px_minmax(0,1fr)_auto_36px] items-center gap-2 overflow-hidden rounded-sm px-2 text-left text-xs text-fg2 transition-colors duration-(--t-color) hover:bg-bg2 hover:text-fg"
            onclick={(event) => onselectcluster(cluster.id, event.shiftKey)}
            data-testid="atlas-cluster"
            data-cluster={cluster.id}
            data-over={cluster.overRepresented || undefined}
          >
            <span
              aria-hidden="true"
              class="pointer-events-none absolute inset-y-0.5 left-0 w-full origin-left rounded-sm {cluster.overRepresented ? 'bg-warn-12/60' : 'bg-bg2/80'}"
              style:transform="scaleX({Math.min(1, cluster.liveShare)})"
            ></span>
            <span class="relative size-2.5 rounded-full" style:background={swatch(cluster.id)}></span>
            <span class="relative truncate">{clusterLabel(cluster.id)}</span>
            <span class="relative font-mono text-2xs text-fg3 tabular-nums">{cluster.liveSize}</span>
            <span class="relative text-right font-mono text-2xs tabular-nums {cluster.overRepresented ? 'font-medium text-warn' : 'text-fg3'}">
              {percent(cluster.liveShare)}%
            </span>
          </button>
        {/each}
      </section>
    {/if}

    {#if model.removedCount}
      <label class="flex items-center gap-2 text-xs text-fg2">
        <Checkbox checked={showRemoved} onCheckedChange={(value) => onshowremoved(value === true)} data-testid="atlas-show-removed" />
        {m.atlas_show_removed({ count: model.removedCount })}
      </label>
    {/if}

    <p class="mt-auto text-2xs leading-4 text-fg3">{m.atlas_key_hints()}</p>
  {:else}
    <!-- 覆盖与审计页签 -->
    <div class="flex flex-col gap-4" data-testid="atlas-audit-tab">
      {#if coverage?.naturalLanguageMode}
        <div
          class="flex items-start gap-2 rounded-md border border-info/35 bg-info-12/30 p-2.5 text-2xs leading-4 text-fg2"
          data-testid="atlas-nl-mode-note"
        >
          <InfoIcon class="mt-0.5 size-3.5 shrink-0 text-info" aria-hidden="true" />
          <p>{m.atlas_nl_mode_note()}</p>
        </div>
      {/if}

      {#if datasetKind === "style"}
        <!-- Style 数据集：Reverse-CCIP 同脸 / OC 污染审计 -->
        <section class="flex flex-col gap-2.5 rounded-lg border border-line bg-bg2/55 p-3" data-testid="atlas-same-face-card">
          <div class="flex items-start justify-between gap-2">
            <div class="flex items-center gap-1.5">
              <ShieldAlertIcon class="size-3.5 shrink-0 text-fg2" aria-hidden="true" />
              <h3 class="text-xs font-semibold text-fg">{m.atlas_same_face_title()}</h3>
            </div>
            {#if sameFaceAudit && sameFaceAudit.status !== "none"}
              <span class="shrink-0 rounded-sm border px-1.5 py-0 text-2xs font-medium {riskTone(sameFaceAudit.concentration_risk)}">
                {riskLabel(sameFaceAudit.concentration_risk)}
              </span>
            {/if}
          </div>
          <p class="text-2xs leading-4 text-fg3">{m.atlas_same_face_desc()}</p>

          <ModelGate keys={["ccip"]} block={false} bind:ready={ccipReady} title={m.atlas_same_face_gate_title()} />

          {#if onrunsameface}
            <Button
              type="button"
              size="xs"
              variant={sameFaceAudit?.status === "ready" ? "outline" : "primary"}
              disabled={sameFaceBusy || !ccipReady}
              onclick={() => onrunsameface(sameFaceAudit?.status === "ready")}
              data-testid="atlas-same-face-run"
            >
              {#if sameFaceBusy}
                <LoaderCircleIcon class="size-3.5 animate-spin" data-icon="inline-start" />
                {m.atlas_same_face_running()}
              {:else if sameFaceAudit && sameFaceAudit.status !== "none"}
                {m.atlas_same_face_rerun()}
              {:else}
                {m.atlas_same_face_run()}
              {/if}
            </Button>
          {/if}

          {#if sameFaceAudit && sameFaceAudit.status !== "none"}
            <p class="font-mono text-2xs text-fg2 tabular-nums">
              {m.atlas_same_face_summary({
                share: percent(sameFaceAudit.max_cluster_share),
                sampled: sameFaceAudit.sampled_count,
                total: sameFaceAudit.total_count,
              })}
            </p>
            {#if sameFaceAudit.clusters.length === 0}
              <p class="text-2xs text-ok">{m.atlas_same_face_clean()}</p>
            {:else}
              <ul class="flex flex-col gap-1.5">
                {#each sameFaceAudit.clusters as cluster (cluster.cluster_id)}
                  <li class="flex flex-col gap-1.5 rounded-md border border-line bg-bg1 p-2" data-testid="atlas-same-face-cluster">
                    <div class="flex items-center gap-2">
                      {#if thumbnailByAssetId && cluster.representative_asset_id}
                        <img
                          crossorigin="anonymous"
                          src={thumbnailByAssetId(cluster.representative_asset_id)}
                          alt=""
                          loading="lazy"
                          class="size-9 shrink-0 rounded-sm bg-bg3 object-cover"
                        />
                      {/if}
                      <div class="flex min-w-0 flex-1 flex-col">
                        <span class="text-xs font-medium text-fg tabular-nums">
                          {m.atlas_same_face_cluster({
                            id: cluster.cluster_id + 1,
                            count: cluster.size,
                            share: percent(cluster.share),
                          })}
                        </span>
                        <span class="font-mono text-[10px] text-fg3 tabular-nums">
                          {m.atlas_same_face_distance({ distance: cluster.mean_internal_distance.toFixed(3) })}
                        </span>
                      </div>
                    </div>
                    <div class="flex flex-wrap items-center gap-1.5">
                      {#if onopenreviewsameface}
                        <Button
                          type="button"
                          size="xs"
                          variant="primary"
                          onclick={() => onopenreviewsameface(cluster.cluster_id, cluster.asset_ids)}
                          data-testid="atlas-same-face-review"
                        >
                          <Columns2Icon />{m.atlas_same_face_review()}
                        </Button>
                      {/if}
                      {#if onselectassets}
                        <Button
                          type="button"
                          size="xs"
                          variant="outline"
                          onclick={() => selectAssetsAndOverview(cluster.asset_ids)}
                          data-testid="atlas-same-face-select"
                        >
                          {m.atlas_same_face_select()}
                        </Button>
                      {/if}
                    </div>
                  </li>
                {/each}
              </ul>
            {/if}
          {/if}
        </section>

        <!-- Kaloscope 画风凝聚度摘要 -->
        {#if model.styleSummary || model.topArtists.length > 0}
          <section class="flex flex-col gap-2 rounded-lg border border-line bg-bg2/45 p-3">
            <h3 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.atlas_style_summary_title()}</h3>
            {#if model.styleSummary}
              <p class="font-mono text-xs text-fg2 tabular-nums">
                {m.atlas_style_summary_metrics({
                  median: model.styleSummary.median_centroid_distance.toFixed(3),
                  p90: model.styleSummary.p90_centroid_distance.toFixed(3),
                })}
              </p>
            {/if}
            {#if model.topArtists.length > 0}
              <div class="flex flex-wrap gap-1">
                {#each model.topArtists.slice(0, 6) as item (item.artist)}
                  <Badge variant="outline" class="font-mono text-2xs tabular-nums">
                    {item.artist} {Math.round(item.mean_score * 100)}%
                  </Badge>
                {/each}
              </div>
            {/if}
          </section>
        {/if}

        <!-- 主体多样性摘要 -->
        {#if coverage && !coverage.naturalLanguageMode}
          <section class="flex flex-col gap-2" data-testid="atlas-style-diversity">
            <h3 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.atlas_style_diversity_title()}</h3>
            <div class="flex flex-col gap-1.5">
              {#each coverage.styleDiversity.subjects as bucket (bucket.key)}
                <div class="flex flex-col gap-0.5 text-2xs">
                  <div class="flex items-center justify-between text-fg2">
                    <span>{SUBJECT_LABELS[bucket.key]()}</span>
                    <span class="font-mono text-fg3 tabular-nums">{bucket.count} ({percent(bucket.share)}%)</span>
                  </div>
                  <div class="h-1.5 overflow-hidden rounded-full bg-bg2">
                    <div
                      class="h-full rounded-full bg-info/65"
                      style:width={`${Math.max(bucket.count > 0 ? 3 : 0, Math.round(bucket.share * 100))}%`}
                    ></div>
                  </div>
                </div>
              {/each}
            </div>
          </section>
        {/if}
      {:else}
        <!-- Character / Concept 数据集：形态/服装矩阵 -->
        {#if coverage}
          {#if !coverage.naturalLanguageMode}
            <section class="flex flex-col gap-2" data-testid="atlas-form-matrix">
              <div class="flex items-center justify-between gap-2">
                <h3 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.atlas_forms_title()}</h3>
                {#if coverage.forms.clusters.length > 0}
                  <span class="font-mono text-2xs text-fg3 tabular-nums">
                    {m.atlas_forms_effective({ count: coverage.forms.effectiveFormCount.toFixed(1) })}
                  </span>
                {/if}
              </div>

              {#if coverage.forms.clusters.length === 0}
                <p class="text-2xs text-fg3">{m.atlas_forms_empty()}</p>
              {:else}
                <div class="flex flex-col gap-1.5">
                  {#each coverage.forms.clusters as form (form.clusterId)}
                    <div
                      class="flex flex-col gap-1.5 rounded-md border border-line bg-bg2/45 p-2 transition-colors hover:border-line2"
                      data-testid="atlas-form-cluster"
                    >
                      <button
                        type="button"
                        class="flex flex-col gap-1 text-left"
                        onclick={() => selectAssetsAndOverview(form.assetIds)}
                      >
                        <div class="flex items-center justify-between gap-1.5 text-xs">
                          <span class="truncate font-medium text-fg">{form.label}</span>
                          <span class="shrink-0 rounded-sm border px-1 py-0 text-[10px] leading-4 {FORM_STATUS_TONE[form.status]}">
                            {FORM_STATUS_LABELS[form.status]()}
                          </span>
                        </div>
                        <div class="flex items-center gap-2 text-2xs text-fg3 tabular-nums">
                          <div class="h-1.5 flex-1 overflow-hidden rounded-full bg-bg0">
                            <div
                              class="h-full rounded-full {form.status === 'balanced' ? 'bg-ok/65' : 'bg-warn/70'}"
                              style:width={`${Math.max(4, Math.round(form.share * 100))}%`}
                            ></div>
                          </div>
                          <span class="font-mono">{form.count} ({percent(form.share)}%)</span>
                        </div>
                      </button>
                      {#if onopenreviewform}
                        <div class="flex items-center justify-end">
                          <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            onclick={() => onopenreviewform(form.clusterId, form.label, form.assetIds, form.status)}
                            data-testid="atlas-form-review"
                          >
                            <Columns2Icon />{m.atlas_form_review()}
                          </Button>
                        </div>
                      {/if}
                    </div>
                  {/each}
                </div>
              {/if}
            </section>
          {/if}

          <!-- 四维覆盖雷达（视角 / 景别 / 背景 / 画师分散度） -->
          <section class="flex flex-col gap-2.5 rounded-lg border border-line bg-bg2/45 p-3" data-testid="atlas-coverage-radar">
            <h3 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.atlas_radar_title()}</h3>

            {#if !coverage.naturalLanguageMode && radarPolygon}
              <div class="flex items-center justify-center">
                <svg viewBox="0 0 164 124" class="h-[118px] w-[158px]" aria-hidden="true">
                  <polygon points="82,20 124,62 82,104 40,62" fill="none" stroke="var(--line2)" stroke-width="1" />
                  <polygon points="82,41 103,62 82,83 61,62" fill="none" stroke="var(--line)" stroke-width="1" />
                  <line x1="82" y1="20" x2="82" y2="104" stroke="var(--line)" stroke-width="1" />
                  <line x1="40" y1="62" x2="124" y2="62" stroke="var(--line)" stroke-width="1" />
                  <polygon points={radarPolygon} fill="var(--info-12)" stroke="var(--info)" stroke-width="1.5" />
                  <text x="82" y="12" text-anchor="middle" fill="var(--fg3)" font-size="8">{m.atlas_radar_viewpoint()}</text>
                  <text x="129" y="65" text-anchor="start" fill="var(--fg3)" font-size="8">{m.atlas_radar_framing()}</text>
                  <text x="82" y="118" text-anchor="middle" fill="var(--fg3)" font-size="8">{m.atlas_radar_background()}</text>
                  <text x="35" y="65" text-anchor="end" fill="var(--fg3)" font-size="8">{m.atlas_radar_authors_short()}</text>
                </svg>
              </div>
            {/if}

            <div class="flex flex-col gap-2 text-2xs">
              {#if !coverage.naturalLanguageMode}
                <div class="flex flex-col gap-0.5">
                  <span class="font-medium text-fg2">{m.atlas_radar_viewpoint()}</span>
                  <div class="flex flex-wrap gap-x-2.5 gap-y-0.5 font-mono text-fg3 tabular-nums">
                    <span>{m.atlas_radar_front()} {percent(coverage.radar.viewpoint.find((b) => b.key === "front")?.share ?? 0)}%</span>
                    <span>{m.atlas_radar_profile()} {percent(coverage.radar.viewpoint.find((b) => b.key === "profile")?.share ?? 0)}%</span>
                    <span>{m.atlas_radar_behind()} {percent(coverage.radar.viewpoint.find((b) => b.key === "from_behind")?.share ?? 0)}%</span>
                    <span>{m.atlas_radar_angles()} {percent(coverage.radar.viewpoint.find((b) => b.key === "from_above_below")?.share ?? 0)}%</span>
                  </div>
                </div>

                <div class="flex flex-col gap-0.5">
                  <span class="font-medium text-fg2">{m.atlas_radar_framing()}</span>
                  <div class="flex flex-wrap gap-x-2.5 gap-y-0.5 font-mono text-fg3 tabular-nums">
                    <span>{m.atlas_radar_close_up()} {percent(coverage.radar.framing.find((b) => b.key === "close_up")?.share ?? 0)}%</span>
                    <span>{m.atlas_radar_upper()} {percent(coverage.radar.framing.find((b) => b.key === "upper_body")?.share ?? 0)}%</span>
                    <span>{m.atlas_radar_cowboy()} {percent(coverage.radar.framing.find((b) => b.key === "cowboy_shot")?.share ?? 0)}%</span>
                    <span>{m.atlas_radar_full()} {percent(coverage.radar.framing.find((b) => b.key === "full_body")?.share ?? 0)}%</span>
                  </div>
                </div>

                <div class="flex flex-col gap-0.5">
                  <span class="font-medium text-fg2">{m.atlas_radar_background()}</span>
                  <div class="flex flex-wrap gap-x-2.5 gap-y-0.5 font-mono text-fg3 tabular-nums">
                    <span>{m.atlas_radar_bg_simple()} {percent(coverage.radar.background.find((b) => b.key === "simple")?.share ?? 0)}%</span>
                    <span>{m.atlas_radar_bg_complex()} {percent(coverage.radar.background.find((b) => b.key === "complex")?.share ?? 0)}%</span>
                  </div>
                </div>
              {/if}

              <div class="flex flex-col gap-0.5">
                <span class="font-medium text-fg2">{m.atlas_radar_authors()}</span>
                <span class="font-mono text-fg3 tabular-nums">
                  {#if hasAuthorCoverage(coverage.radar.authorDiversity.knownAuthorCount, coverage.radar.totalAssets)}
                    {m.atlas_radar_authors_summary({
                      unique: coverage.radar.authorDiversity.uniqueAuthors,
                      share: percent(coverage.radar.authorDiversity.dominantShare),
                    })}
                  {:else}
                    {m.atlas_radar_authors_unknown()}
                  {/if}
                </span>
              </div>
            </div>
          </section>
        {/if}
      {/if}

      <!-- 缺口定向补采（角色 & 画风共用） -->
      {#if coverage}
        <section class="flex flex-col gap-2" data-testid="atlas-backfill-section">
          <h3 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.atlas_backfill_title()}</h3>
          {#if coverage.backfillQueries.length === 0}
            <p class="text-2xs text-fg3">
              {coverage.naturalLanguageMode ? m.atlas_backfill_nl_note() : m.atlas_backfill_none()}
            </p>
          {:else}
            <div class="flex flex-col gap-2">
              {#each coverage.backfillQueries as item (`${item.gap}:${item.query}`)}
                <div
                  class="flex flex-col gap-1.5 rounded-md border p-2.5 text-2xs {item.severity === 'high'
                    ? 'border-warn/35 bg-warn-12/35'
                    : 'border-line bg-bg2/45'}"
                  data-testid="atlas-backfill-item"
                >
                  <p class="leading-4 text-fg">{localizedBackfillReason(item)}</p>
                  <code class="truncate rounded-sm bg-bg0/80 px-1.5 py-0.5 font-mono text-[10px] text-fg2">{item.query}</code>
                  {#if onbackfill}
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      class="self-start"
                      onclick={() => onbackfill(item.query, item.site)}
                      data-testid="atlas-backfill-btn"
                    >
                      {m.atlas_backfill_action()}
                      <ArrowUpRightIcon class="size-3" data-icon="inline-end" />
                    </Button>
                  {/if}
                </div>
              {/each}
            </div>
          {/if}
        </section>
      {/if}
    </div>
  {/if}
</aside>
