<script lang="ts">
  import ArrowUpDownIcon from "@lucide/svelte/icons/arrow-up-down";
  import CheckIcon from "@lucide/svelte/icons/check";
  import CompassIcon from "@lucide/svelte/icons/compass";
  import PanelLeftCloseIcon from "@lucide/svelte/icons/panel-left-close";
  import PanelLeftOpenIcon from "@lucide/svelte/icons/panel-left-open";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import TagIcon from "@lucide/svelte/icons/tag";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import { untrack } from "svelte";

  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import type { AtlasModel, FlagState } from "#lib/domain/atlas-model.ts";
  import {
    filterReviewIndices,
    formatYearMonth,
    publishedAtOf,
    sortReviewIndices,
    type AttentionQueue,
    type CompareRefMode,
    type ProvenanceTimestampLookup,
    type ReviewCardSize,
    type ReviewFilterMode,
    type ReviewSortMode,
    type ReviewSubView,
  } from "#lib/domain/atlas-review.ts";
  import { CLUSTER_PALETTE, clusterColorIndex, rgbCss } from "#lib/gfx/atlas/scene.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import AtlasCompareDeck from "./atlas-compare-deck.svelte";
  import AtlasReviewCard from "./atlas-review-card.svelte";

  interface Props {
    model: AtlasModel;
    pending: Pick<FlagState, "pendingRemoved" | "pendingRestored">;
    queues: readonly AttentionQueue[];
    activeQueue: AttentionQueue | null;
    subView: ReviewSubView;
    compareRefMode: CompareRefMode;
    focusIndex: number;
    stagedDropIds: ReadonlySet<string>;
    suggestedDropIds: ReadonlySet<string>;
    stagedRestoreIds: ReadonlySet<string>;
    keepN: number;
    busy: boolean;
    provenanceByAsset: Readonly<Record<string, { readonly published_at?: number | null; readonly site?: string | null; readonly author?: string | null }>>;
    tagsOf: (index: number) => readonly string[];
    clusterLabel: (cluster: number) => string;
    thumbUrl: (index: number, size?: 256 | 512) => string;
    contentUrl: (index: number) => string;
    onselectqueue: (queue: AttentionQueue) => void;
    onselectcluster: (clusterId: number) => void;
    onsubview: (view: ReviewSubView) => void;
    onrefmode: (mode: CompareRefMode) => void;
    onfocuschange: (index: number) => void;
    ontoggleitem: (index: number, shiftKey: boolean, visibleOrder: readonly number[]) => void;
    onsetverdict: (index: number, marked: boolean) => void;
    onbulkverdict: (indices: readonly number[], action: "keep" | "drop" | "invert") => void;
    onkeepn: (n: number) => void;
    onproposediverse: (indices: readonly number[]) => void;
    oncommit: () => void;
    ontag: () => void;
    onbacktomap: (focusIdx?: number) => void;
    oninspect: (indices: readonly number[], index: number) => void;
  }

  let {
    model,
    pending,
    queues,
    activeQueue,
    subView,
    compareRefMode,
    focusIndex,
    stagedDropIds,
    suggestedDropIds,
    stagedRestoreIds,
    keepN,
    busy,
    provenanceByAsset,
    tagsOf,
    clusterLabel,
    thumbUrl,
    contentUrl,
    onselectqueue,
    onselectcluster,
    onsubview,
    onrefmode,
    onfocuschange,
    ontoggleitem,
    onsetverdict,
    onbulkverdict,
    onkeepn,
    onproposediverse,
    oncommit,
    ontag,
    onbacktomap,
    oninspect,
  }: Props = $props();

  const PAGE_STEP = 120;

  let railOpen = $state(true);
  let filterMode = $state<ReviewFilterMode>("all");
  let sortMode = $state<ReviewSortMode>("attention");
  let fitMode = $state<"contain" | "cover">("contain");
  let cardSize = $state<ReviewCardSize>("md");
  let renderLimit = $state(PAGE_STEP);
  let customPinned = $state.raw<number[]>([]);
  let compareDeck = $state<ReturnType<typeof AtlasCompareDeck>>();

  const removedMode = $derived(Boolean(activeQueue?.removedMode));
  const stagedIds = $derived(removedMode ? stagedRestoreIds : stagedDropIds);

  // 切换队列时复位筛选、分页和自选固定列表。
  $effect(() => {
    void activeQueue?.id;
    untrack(() => {
      filterMode = "all";
      sortMode = "attention";
      renderLimit = PAGE_STEP;
      customPinned = [];
    });
  });

  const rawIndices = $derived(activeQueue?.indices ?? []);
  const sortedIndices = $derived(
    sortReviewIndices(model, rawIndices, sortMode, provenanceByAsset as ProvenanceTimestampLookup),
  );
  const filteredIndices = $derived(
    filterReviewIndices(model, sortedIndices, filterMode, stagedIds),
  );
  const visibleIndices = $derived(filteredIndices.slice(0, renderLimit));

  const keptIndices = $derived(sortedIndices.filter((idx) => !stagedIds.has(model.ids[idx]!)));
  const markedIndices = $derived(sortedIndices.filter((idx) => stagedIds.has(model.ids[idx]!)));

  const markedCount = $derived(markedIndices.length);
  const keptCount = $derived(keptIndices.length);
  const totalCount = $derived(sortedIndices.length);

  const flaggedQueues = $derived(queues.filter((q) => !q.removedMode));
  const removedQueue = $derived(queues.find((q) => q.removedMode) ?? null);
  const liveClusters = $derived(model.clusterList.filter((cluster) => cluster.liveSize > 0));

  const swatch = (cluster: number) => rgbCss(CLUSTER_PALETTE[clusterColorIndex(cluster, CLUSTER_PALETTE.length)]!);
  const percent = (share: number) => Math.round(share * 100);

  const dateOf = (index: number) => formatYearMonth(publishedAtOf(model, index, provenanceByAsset as ProvenanceTimestampLookup));
  const authorOf = (index: number) => model.authors[index] ?? provenanceByAsset[model.ids[index]!]?.author ?? null;
  const siteOf = (index: number) => {
    const site = model.sites[index] ?? provenanceByAsset[model.ids[index]!]?.site ?? null;
    if (!site) return null;
    if (site === "twitter" || site === "x") return "X";
    return site.charAt(0).toUpperCase() + site.slice(1);
  };

  function togglePin(index: number) {
    if (customPinned.includes(index)) {
      customPinned = customPinned.filter((item) => item !== index);
    } else if (customPinned.length < 3) {
      customPinned = [...customPinned, index];
    } else {
      customPinned = [...customPinned.slice(1), index];
    }
  }

  function openCompareFor(index: number, mode?: CompareRefMode) {
    onfocuschange(index);
    if (mode) onrefmode(mode);
    onsubview("compare");
  }

  export function resetCompareZoom() {
    compareDeck?.resetZoom();
  }

  export function stepCompare(delta: number) {
    compareDeck?.step(delta);
  }

  export function visibleOrder(): readonly number[] {
    return subView === "compare" ? sortedIndices : filteredIndices;
  }

  const gridClass = $derived.by(() => {
    if (cardSize === "sm") return "grid-cols-[repeat(auto-fill,minmax(164px,1fr))]";
    if (cardSize === "lg") return "grid-cols-[repeat(auto-fill,minmax(268px,1fr))]";
    return "grid-cols-[repeat(auto-fill,minmax(206px,1fr))]";
  });

  const splitGridClass = $derived.by(() => {
    if (cardSize === "sm") return "grid-cols-[repeat(auto-fill,minmax(148px,1fr))]";
    if (cardSize === "lg") return "grid-cols-[repeat(auto-fill,minmax(224px,1fr))]";
    return "grid-cols-[repeat(auto-fill,minmax(176px,1fr))]";
  });

  const subViewOptions = $derived<{ value: ReviewSubView; label: string }[]>(
    removedMode
      ? [
          { value: "grid", label: m.atlas_review_view_grid() },
          { value: "compare", label: m.atlas_review_view_compare() },
        ]
      : [
          { value: "grid", label: m.atlas_review_view_grid() },
          { value: "split", label: m.atlas_review_view_split() },
          { value: "compare", label: m.atlas_review_view_compare() },
        ],
  );

  const filterOptions = $derived<{ value: ReviewFilterMode; label: string }[]>(
    removedMode
      ? [
          { value: "all", label: m.atlas_review_filter_all({ count: totalCount }) },
          { value: "drop", label: m.atlas_review_filter_restore({ count: markedCount }) },
          { value: "keep", label: m.atlas_review_stamp_removed() },
        ]
      : [
          { value: "all", label: m.atlas_review_filter_all({ count: totalCount }) },
          { value: "drop", label: m.atlas_review_filter_drop({ count: markedCount }) },
          { value: "keep", label: m.atlas_review_filter_keep({ count: keptCount }) },
        ],
  );

  const fitOptions = $derived<{ value: "contain" | "cover"; label: string }[]>([
    { value: "contain", label: m.atlas_review_crop_contain() },
    { value: "cover", label: m.atlas_review_crop_cover() },
  ]);

  const sizeOptions = $derived<{ value: ReviewCardSize; label: string }[]>([
    { value: "sm", label: m.atlas_review_size_sm() },
    { value: "md", label: m.atlas_review_size_md() },
    { value: "lg", label: m.atlas_review_size_lg() },
  ]);

  function severityDot(severity: AttentionQueue["severity"]): string {
    if (severity === "high") return "bg-danger";
    if (severity === "warn") return "bg-warn";
    if (severity === "info") return "bg-info";
    return "bg-fg3";
  }
</script>

<div class="flex min-h-0 flex-1 overflow-hidden bg-bg0" data-testid="atlas-review-workbench" data-subview={subView}>
  <!-- 左侧关注队列与簇导航栏 -->
  {#if railOpen}
    <aside
      class="flex w-[248px] flex-none flex-col gap-3 overflow-y-auto border-r border-line bg-bg1 p-3"
      data-testid="atlas-review-rail"
    >
      <section class="flex flex-col gap-1.5">
        <div class="flex items-center justify-between px-1">
          <h3 class="text-2xs font-medium tracking-[0.04em] text-fg3 uppercase">{m.atlas_review_queue_flagged()}</h3>
          <span class="font-mono text-2xs text-fg3 tabular-nums">{flaggedQueues.length}</span>
        </div>

        {#if flaggedQueues.length === 0}
          <p class="rounded-md border border-line bg-bg2/40 px-2.5 py-2 text-2xs leading-4 text-fg3">
            {m.atlas_review_queue_all_clear()}
          </p>
        {:else}
          <div class="flex flex-col gap-1">
            {#each flaggedQueues as queue (queue.id)}
              {@const active = activeQueue?.id === queue.id}
              <button
                type="button"
                class={cn(
                  "flex flex-col gap-0.5 rounded-md border px-2.5 py-2 text-left transition-[color,background-color,border-color] duration-(--t-color)",
                  active
                    ? "border-line3 bg-bg3 text-fg"
                    : "border-transparent bg-bg2/45 text-fg2 hover:border-line2 hover:bg-bg2 hover:text-fg",
                )}
                aria-current={active ? "true" : undefined}
                onclick={() => onselectqueue(queue)}
                data-testid="atlas-queue-item"
                data-queue-id={queue.id}
                data-queue-kind={queue.kind}
              >
                <div class="flex items-center gap-1.5">
                  <span class={cn("size-2 shrink-0 rounded-full", severityDot(queue.severity))} aria-hidden="true"></span>
                  <span class="min-w-0 flex-1 truncate text-xs font-medium">{queue.label}</span>
                  <span class="shrink-0 font-mono text-2xs text-fg3 tabular-nums">{queue.indices.length}</span>
                </div>
                <span class="truncate pl-3.5 text-2xs text-fg3">{queue.detail}</span>
              </button>
            {/each}
          </div>
        {/if}
      </section>

      {#if liveClusters.length > 0}
        <section class="flex flex-col gap-1 border-t border-line/75 pt-3">
          <div class="flex items-center justify-between px-1 pb-0.5">
            <h3 class="text-2xs font-medium tracking-[0.04em] text-fg3 uppercase">{m.atlas_review_queue_clusters()}</h3>
            <span class="font-mono text-2xs text-fg3 tabular-nums">{liveClusters.length}</span>
          </div>
          <div class="flex flex-col gap-0.5">
            {#each liveClusters as cluster (cluster.id)}
              {@const active = activeQueue?.id === `cluster:${cluster.id}` || activeQueue?.id === `over:${cluster.id}`}
              <button
                type="button"
                class={cn(
                  "grid h-7 grid-cols-[10px_minmax(0,1fr)_auto_32px] items-center gap-1.5 rounded-sm px-2 text-left text-xs transition-colors duration-(--t-color)",
                  active ? "bg-bg3 text-fg" : "text-fg2 hover:bg-bg2 hover:text-fg",
                )}
                onclick={() => onselectcluster(cluster.id)}
                data-testid="atlas-rail-cluster"
                data-cluster={cluster.id}
              >
                <span class="size-2 rounded-full" style:background={swatch(cluster.id)} aria-hidden="true"></span>
                <span class="truncate">{clusterLabel(cluster.id)}</span>
                <span class="font-mono text-2xs text-fg3 tabular-nums">{cluster.liveSize}</span>
                <span
                  class={cn(
                    "text-right font-mono text-2xs tabular-nums",
                    cluster.overRepresented ? "font-medium text-warn" : "text-fg3",
                  )}
                >
                  {percent(cluster.liveShare)}%
                </span>
              </button>
            {/each}
          </div>
        </section>
      {/if}

      {#if removedQueue}
        <section class="mt-auto border-t border-line/75 pt-3">
          <button
            type="button"
            class={cn(
              "flex w-full items-center gap-2 rounded-md border px-2.5 py-2 text-left text-xs transition-colors duration-(--t-color)",
              activeQueue?.id === removedQueue.id
                ? "border-line3 bg-bg3 text-fg"
                : "border-line bg-bg2/40 text-fg2 hover:border-line2 hover:text-fg",
            )}
            onclick={() => onselectqueue(removedQueue)}
            data-testid="atlas-queue-removed"
          >
            <RotateCcwIcon class="size-3.5 shrink-0 text-fg3" />
            <span class="min-w-0 flex-1 truncate font-medium">{removedQueue.label}</span>
            <span class="font-mono text-2xs text-fg3 tabular-nums">{removedQueue.indices.length}</span>
          </button>
        </section>
      {/if}
    </aside>
  {/if}

  <!-- 右侧审查主区 -->
  <div class="flex min-h-0 min-w-0 flex-1 flex-col">
    <!-- 顶行：队列标题 + 三态布局切换 -->
    <div class="flex flex-none flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-line bg-bg1/65 px-4 py-2">
      <Button
        variant="ghost"
        size="icon-sm"
        onclick={() => (railOpen = !railOpen)}
        title={m.atlas_review_rail_toggle()}
        aria-label={m.atlas_review_rail_toggle()}
        data-testid="atlas-review-rail-toggle"
      >
        {#if railOpen}<PanelLeftCloseIcon />{:else}<PanelLeftOpenIcon />{/if}
      </Button>

      {#if activeQueue}
        <div class="flex min-w-0 items-baseline gap-2">
          <h2 class="truncate text-sm font-semibold text-fg" data-testid="atlas-review-title">{activeQueue.label}</h2>
          <span class="hidden truncate text-xs text-fg3 sm:inline">{activeQueue.detail}</span>
        </div>
      {:else}
        <h2 class="text-sm font-semibold text-fg">{m.atlas_mode_review()}</h2>
      {/if}

      <div class="ml-auto flex flex-wrap items-center gap-2">
        <Segmented
          size="sm"
          label={m.atlas_review_view_label()}
          value={removedMode && subView === "split" ? "grid" : subView}
          options={subViewOptions}
          onchange={onsubview}
          data-testid="atlas-review-subview"
        />
      </div>
    </div>

    {#if !activeQueue || totalCount === 0}
      <div class="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center" data-testid="atlas-review-empty">
        <p class="max-w-[440px] text-sm text-fg2">{m.atlas_review_empty_queue()}</p>
        <Button variant="outline" size="sm" onclick={() => onbacktomap()}>
          <CompassIcon />{m.atlas_mode_map()}
        </Button>
      </div>
    {:else}
      <!-- 第二行：筛选 / 排序 / 画面比例 / 智能建议抽稀 / 批量翻转（并排对照时隐藏以让渡纵向画面空间） -->
      {#if subView !== "compare"}
      <div
        class="flex flex-none flex-wrap items-center gap-x-2 gap-y-1.5 border-b border-line/80 bg-bg1/35 px-4 py-1.5"
        data-testid="atlas-review-controls"
      >
        {#if subView === "grid"}
          <Segmented
            size="xs"
            label={m.atlas_review_view_grid()}
            value={filterMode}
            options={filterOptions}
            onchange={(next) => (filterMode = next)}
            data-testid="atlas-review-filter"
          />
        {/if}

        <label class="inline-flex items-center gap-1.5 text-2xs text-fg3">
          <ArrowUpDownIcon class="size-3" aria-hidden="true" />
          <span class="sr-only">{m.atlas_review_sort_label()}</span>
          <select
            class="h-6 rounded-sm border border-line2 bg-bg2 px-2 text-xs text-fg outline-none focus-visible:border-gold"
            value={sortMode}
            onchange={(event) => (sortMode = (event.currentTarget as HTMLSelectElement).value as ReviewSortMode)}
            data-testid="atlas-review-sort"
          >
            <option value="attention">{m.atlas_review_sort_attention()}</option>
            <option value="outlier_desc">{m.atlas_review_sort_outlier()}</option>
            {#if model.hasStyleDistance}
              <option value="style_dist_desc">{m.atlas_review_sort_style_dist()}</option>
            {/if}
            {#if model.hasPublishedAt}
              <option value="date_desc">{m.atlas_review_sort_date_desc()}</option>
              <option value="date_asc">{m.atlas_review_sort_date_asc()}</option>
            {/if}
            <option value="cluster">{m.atlas_review_sort_cluster()}</option>
            <option value="name">{m.atlas_review_sort_name()}</option>
          </select>
        </label>

        <Segmented
          size="xs"
          label={m.atlas_review_fit_label()}
          value={fitMode}
          options={fitOptions}
          onchange={(next) => (fitMode = next)}
          data-testid="atlas-review-fit"
        />
        <Segmented
          size="xs"
          label={m.atlas_review_size_label()}
          value={cardSize}
          options={sizeOptions}
          onchange={(next) => (cardSize = next)}
          data-testid="atlas-review-size"
        />

        {#if !removedMode && model.vectors && totalCount >= 3}
          <div class="flex items-center gap-1 rounded-md border border-line bg-bg2/60 px-2 py-0.5 text-2xs text-fg2">
            <SparklesIcon class="size-3 shrink-0 text-gold" aria-hidden="true" />
            <span>{m.atlas_keep_prefix()}</span>
            <Input
              type="number"
              class="h-5 w-14 px-1.5 text-xs tabular-nums"
              min={1}
              max={totalCount}
              value={keepN}
              aria-label={m.atlas_keep_label()}
              oninput={(event) => onkeepn(Number((event.currentTarget as HTMLInputElement).value))}
              data-testid="atlas-review-keep-n"
            />
            <span>{m.atlas_keep_suffix()}</span>
            <Button
              variant="outline"
              size="xs"
              onclick={() => onproposediverse(sortedIndices)}
              data-testid="atlas-review-propose"
            >
              {m.atlas_review_propose_diverse()}
            </Button>
          </div>
        {/if}

        <div class="ml-auto flex flex-wrap items-center gap-1">
          {#if removedMode}
            <Button variant="ghost" size="xs" onclick={() => onbulkverdict(sortedIndices, "drop")} data-testid="atlas-review-all-restore">
              {m.atlas_review_all_restore()}
            </Button>
            <Button variant="ghost" size="xs" onclick={() => onbulkverdict(sortedIndices, "keep")} data-testid="atlas-review-clear-restore">
              {m.atlas_review_clear_restore()}
            </Button>
          {:else}
            <Button variant="ghost" size="xs" onclick={() => onbulkverdict(sortedIndices, "keep")} data-testid="atlas-review-all-keep">
              {m.atlas_review_all_keep()}
            </Button>
            <Button variant="ghost" size="xs" onclick={() => onbulkverdict(sortedIndices, "drop")} data-testid="atlas-review-all-drop">
              {m.atlas_review_all_drop()}
            </Button>
            <Button variant="ghost" size="xs" onclick={() => onbulkverdict(sortedIndices, "invert")} data-testid="atlas-review-invert">
              {m.atlas_review_invert()}
            </Button>
          {/if}
        </div>
      </div>
      {/if}

      <!-- 主观察对比区：网格 / 分栏 / 并排对照 -->
      {#if subView === "compare"}
        <AtlasCompareDeck
          bind:this={compareDeck}
          {model}
          queueIndices={sortedIndices}
          {focusIndex}
          refMode={compareRefMode}
          {pending}
          {stagedIds}
          {removedMode}
          {customPinned}
          {clusterLabel}
          {thumbUrl}
          {contentUrl}
          {tagsOf}
          {dateOf}
          {authorOf}
          {siteOf}
          {onfocuschange}
          {onrefmode}
          ontoggle={(idx) => ontoggleitem(idx, false, sortedIndices)}
          {onsetverdict}
          ontogglepin={togglePin}
          oninspect={(idx) => oninspect(sortedIndices, idx)}
          onlocate={(idx) => onbacktomap(idx)}
        />
      {:else if subView === "split" && !removedMode}
        <div
          class="grid min-h-0 flex-1 grid-cols-1 divide-y divide-line overflow-hidden lg:grid-cols-2 lg:divide-x lg:divide-y-0"
          data-testid="atlas-review-split"
        >
          <!-- 左栏：保留 -->
          <section class="flex min-h-0 flex-col bg-bg0" data-testid="atlas-split-keep">
            <header class="flex h-9 flex-none items-center gap-2 border-b border-line bg-ok-12/25 px-4 text-xs">
              <CheckIcon class="size-3.5 text-ok" aria-hidden="true" />
              <span class="font-medium text-fg tabular-nums">
                {m.atlas_review_split_keep_title({ count: keptCount })}
              </span>
            </header>
            <div class="min-h-0 flex-1 overflow-y-auto p-3">
              {#if keptIndices.length === 0}
                <p class="p-4 text-xs text-fg3">{m.atlas_review_split_empty_keep()}</p>
              {:else}
                <div class={cn("grid gap-2.5", splitGridClass)}>
                  {#each keptIndices.slice(0, renderLimit) as idx (model.ids[idx])}
                    {@const assetId = model.ids[idx]!}
                    {@const cluster = model.clusters[idx]!}
                    <AtlasReviewCard
                      {model}
                      index={idx}
                      marked={false}
                      overridden={suggestedDropIds.has(assetId)}
                      focused={idx === focusIndex}
                      fit={fitMode}
                      thumbUrl={thumbUrl(idx, 512)}
                      clusterLabel={clusterLabel(cluster)}
                      clusterColor={swatch(cluster)}
                      dateLabel={dateOf(idx)}
                      authorLabel={authorOf(idx)}
                      siteLabel={siteOf(idx)}
                      ontoggle={(event) => ontoggleitem(idx, event.shiftKey, keptIndices)}
                      oncompare={() => openCompareFor(idx, "queue_peers")}
                      oninspect={() => oninspect(sortedIndices, idx)}
                      onlocate={() => onbacktomap(idx)}
                    />
                  {/each}
                </div>
              {/if}
            </div>
          </section>

          <!-- 右栏：待移除 -->
          <section class="flex min-h-0 flex-col bg-bg0" data-testid="atlas-split-drop">
            <header class="flex h-9 flex-none items-center gap-2 border-b border-line bg-danger-12/30 px-4 text-xs">
              <Trash2Icon class="size-3.5 text-danger" aria-hidden="true" />
              <span class="font-medium text-fg tabular-nums">
                {m.atlas_review_split_drop_title({ count: markedCount })}
              </span>
            </header>
            <div class="min-h-0 flex-1 overflow-y-auto p-3">
              {#if markedIndices.length === 0}
                <p class="p-4 text-xs text-fg3">{m.atlas_review_split_empty_drop()}</p>
              {:else}
                <div class={cn("grid gap-2.5", splitGridClass)}>
                  {#each markedIndices.slice(0, renderLimit) as idx (model.ids[idx])}
                    {@const assetId = model.ids[idx]!}
                    {@const cluster = model.clusters[idx]!}
                    <AtlasReviewCard
                      {model}
                      index={idx}
                      marked={true}
                      overridden={suggestedDropIds.size > 0 && !suggestedDropIds.has(assetId)}
                      focused={idx === focusIndex}
                      fit={fitMode}
                      thumbUrl={thumbUrl(idx, 512)}
                      clusterLabel={clusterLabel(cluster)}
                      clusterColor={swatch(cluster)}
                      dateLabel={dateOf(idx)}
                      authorLabel={authorOf(idx)}
                      siteLabel={siteOf(idx)}
                      compareHint={m.atlas_review_compare_nearest()}
                      ontoggle={(event) => ontoggleitem(idx, event.shiftKey, markedIndices)}
                      oncompare={() => openCompareFor(idx, "nearest_kept")}
                      oninspect={() => oninspect(sortedIndices, idx)}
                      onlocate={() => onbacktomap(idx)}
                    />
                  {/each}
                </div>
              {/if}
            </div>
          </section>
        </div>
      {:else}
        <!-- 检视网格 -->
        <div class="min-h-0 flex-1 overflow-y-auto p-4" data-testid="atlas-review-grid">
          {#if visibleIndices.length === 0}
            <div class="flex flex-col items-start gap-2 p-4 text-sm text-fg3">
              <p>{m.atlas_review_empty_filter()}</p>
              <Button variant="outline" size="xs" onclick={() => (filterMode = "all")}>
                {m.atlas_review_filter_all({ count: totalCount })}
              </Button>
            </div>
          {:else}
            <div class={cn("grid gap-3", gridClass)}>
              {#each visibleIndices as idx (model.ids[idx])}
                {@const assetId = model.ids[idx]!}
                {@const marked = stagedIds.has(assetId)}
                {@const cluster = model.clusters[idx]!}
                {@const overridden = !removedMode && suggestedDropIds.size > 0 && marked !== suggestedDropIds.has(assetId)}
                <AtlasReviewCard
                  {model}
                  index={idx}
                  {marked}
                  {overridden}
                  {removedMode}
                  focused={idx === focusIndex}
                  fit={fitMode}
                  thumbUrl={thumbUrl(idx, 512)}
                  clusterLabel={clusterLabel(cluster)}
                  clusterColor={swatch(cluster)}
                  dateLabel={dateOf(idx)}
                  authorLabel={authorOf(idx)}
                  siteLabel={siteOf(idx)}
                  compareHint={marked && !removedMode ? m.atlas_review_compare_nearest() : undefined}
                  ontoggle={(event) => ontoggleitem(idx, event.shiftKey, filteredIndices)}
                  oncompare={() => openCompareFor(idx, marked && !removedMode ? "nearest_kept" : activeQueue.defaultRefMode)}
                  oninspect={() => oninspect(filteredIndices, idx)}
                  onlocate={() => onbacktomap(idx)}
                />
              {/each}
            </div>

            {#if filteredIndices.length > renderLimit}
              <div class="mt-4 flex justify-center">
                <Button
                  variant="outline"
                  size="sm"
                  onclick={() => (renderLimit += PAGE_STEP)}
                  data-testid="atlas-review-load-more"
                >
                  {m.atlas_review_load_more({
                    count: Math.min(PAGE_STEP, filteredIndices.length - renderLimit),
                    remaining: filteredIndices.length - renderLimit,
                  })}
                </Button>
              </div>
            {/if}
          {/if}
        </div>
      {/if}

      <!-- 底部吸底决策确认栏 -->
      <footer
        class="flex flex-none flex-wrap items-center gap-x-3 gap-y-2 border-t border-line bg-bg1 px-4 py-2.5"
        data-testid="atlas-review-footer"
      >
        <div class="flex min-w-0 flex-col gap-0.5">
          <span class="font-mono text-xs font-medium text-fg tabular-nums" data-testid="atlas-review-summary">
            {#if removedMode}
              {m.atlas_review_summary_removed({ total: totalCount, restore: markedCount })}
            {:else}
              {m.atlas_review_summary_live({ total: totalCount, keep: keptCount, drop: markedCount })}
            {/if}
          </span>
          <span class="text-2xs text-fg3">
            {subView === "compare" ? m.atlas_review_decision_note() : m.atlas_review_key_hints()}
          </span>
        </div>

        <div class="ml-auto flex flex-wrap items-center gap-2">
          {#if !removedMode}
            <Button variant="outline" size="sm" onclick={ontag} disabled={busy || totalCount === 0} data-testid="atlas-review-tag">
              <TagIcon />{m.atlas_tag()} <Kbd>T</Kbd>
            </Button>
          {/if}

          <Button variant="ghost" size="sm" onclick={() => onbacktomap()} data-testid="atlas-review-back-map">
            <CompassIcon />{m.atlas_review_back_to_map()}
          </Button>

          {#if removedMode}
            <Button
              variant="primary"
              size="sm"
              disabled={busy || markedCount === 0}
              onclick={oncommit}
              data-testid="atlas-review-commit"
            >
              <RotateCcwIcon />{m.atlas_review_commit_restore({ count: markedCount })}
            </Button>
          {:else}
            <Button
              variant="destructive"
              size="sm"
              disabled={busy || markedCount === 0}
              onclick={oncommit}
              data-testid="atlas-review-commit"
            >
              <Trash2Icon />
              {markedCount > 0 ? m.atlas_review_commit_remove({ count: markedCount }) : m.atlas_review_commit_none()}
            </Button>
          {/if}
        </div>
      </footer>
    {/if}
  </div>
</div>
