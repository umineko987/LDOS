<script lang="ts">
  import CheckIcon from "@lucide/svelte/icons/check";
  import ChevronLeftIcon from "@lucide/svelte/icons/chevron-left";
  import ChevronRightIcon from "@lucide/svelte/icons/chevron-right";
  import CrosshairIcon from "@lucide/svelte/icons/crosshair";
  import Maximize2Icon from "@lucide/svelte/icons/maximize-2";
  import PinIcon from "@lucide/svelte/icons/pin";
  import PinOffIcon from "@lucide/svelte/icons/pin-off";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import XIcon from "@lucide/svelte/icons/x";
  import { untrack } from "svelte";

  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import type { AtlasModel, FlagState } from "#lib/domain/atlas-model.ts";
  import {
    diffTagSets,
    pickComparePeers,
    type ComparePeerRole,
    type CompareRefMode,
  } from "#lib/domain/atlas-review.ts";
  import {
    clampZoom,
    DECK_GAP,
    isZoomed,
    panBy,
    ZOOM_RESET,
    zoomAt,
    zoomTransform,
    type Zoom,
  } from "#lib/domain/compare-deck.ts";
  import { CLUSTER_PALETTE, clusterColorIndex, rgbCss } from "#lib/gfx/atlas/scene.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  interface Props {
    model: AtlasModel;
    queueIndices: readonly number[];
    focusIndex: number;
    refMode: CompareRefMode;
    pending: Pick<FlagState, "pendingRemoved" | "pendingRestored">;
    stagedIds: ReadonlySet<string>;
    removedMode: boolean;
    customPinned: readonly number[];
    clusterLabel: (cluster: number) => string;
    thumbUrl: (index: number, size?: 256 | 512) => string;
    contentUrl: (index: number) => string;
    tagsOf: (index: number) => readonly string[];
    dateOf: (index: number) => string | null;
    authorOf: (index: number) => string | null;
    siteOf: (index: number) => string | null;
    onfocuschange: (index: number) => void;
    onrefmode: (mode: CompareRefMode) => void;
    ontoggle: (index: number) => void;
    onsetverdict: (index: number, marked: boolean) => void;
    ontogglepin: (index: number) => void;
    oninspect: (index: number) => void;
    onlocate: (index: number) => void;
  }

  let {
    model,
    queueIndices,
    focusIndex,
    refMode,
    pending,
    stagedIds,
    removedMode,
    customPinned,
    clusterLabel,
    thumbUrl,
    contentUrl,
    tagsOf,
    dateOf,
    authorOf,
    siteOf,
    onfocuschange,
    onrefmode,
    ontoggle,
    onsetverdict,
    ontogglepin,
    oninspect,
    onlocate,
  }: Props = $props();

  const STAGE_PAD = 24;
  // 卡片上下固定框体高度：顶栏 32px + 底部信息与判决条约 92px + 边框 2px，留安全余量保证绝不垂直溢出。
  const CARD_CHROME = 132;
  const DRAG_SLOP = 4;
  const FILMSTRIP_RADIUS = 36;

  let host = $state<HTMLDivElement | null>(null);
  let hostWidth = $state(0);
  let hostHeight = $state(0);
  let zoom = $state.raw<Zoom>(ZOOM_RESET);
  let drag: { pointer: number; x: number; y: number; moved: boolean } | null = null;
  let naturalSizes = $state.raw<Record<string, { width: number; height: number }>>({});

  $effect.pre(() => {
    void focusIndex;
    void refMode;
    untrack(() => (zoom = ZOOM_RESET));
  });

  const queueSet = $derived(new Set(queueIndices));
  const focusPos = $derived(queueIndices.indexOf(focusIndex));
  const activeFocus = $derived(
    focusPos >= 0 ? focusIndex : queueIndices.length > 0 ? queueIndices[0]! : -1,
  );
  const activePos = $derived(activeFocus >= 0 ? Math.max(0, queueIndices.indexOf(activeFocus)) : -1);

  const peers = $derived(
    activeFocus >= 0
      ? pickComparePeers({
          model,
          focusIndex: activeFocus,
          mode: refMode,
          pending,
          queueIndices,
          stagedDropIds: removedMode ? new Set<string>() : stagedIds,
          customPinnedIndices: customPinned,
          maxPeers: refMode === "custom" ? 3 : 2,
        })
      : [],
  );

  interface CompareSlot {
    readonly index: number;
    readonly isCandidate: boolean;
    readonly role: ComparePeerRole | "candidate";
    readonly distance: number | null;
  }

  const slots = $derived<CompareSlot[]>(
    activeFocus < 0
      ? []
      : [
          { index: activeFocus, isCandidate: true, role: "candidate", distance: null },
          ...peers.map((peer) => ({ index: peer.index, isCandidate: false, role: peer.role, distance: peer.distance })),
        ],
  );

  // 严格按净可用视口计算等宽等高的对照卡尺寸：优先单行并排，保证卡片完整落在可视区内不溢出。
  const layout = $derived.by(() => {
    const count = slots.length;
    const innerW = Math.max(0, hostWidth - STAGE_PAD);
    const innerH = Math.max(0, hostHeight - STAGE_PAD);
    if (!count || innerW <= 0 || innerH <= 0) {
      return { columns: 0, rows: 0, cardWidth: 0, viewportHeight: 0 };
    }
    const singleRowCardW = (innerW - DECK_GAP * (count - 1)) / count;
    const columns = count <= 2 || singleRowCardW >= 210 ? count : Math.max(2, Math.ceil(count / 2));
    const rows = Math.ceil(count / columns);
    const maxCardW = Math.floor((innerW - DECK_GAP * (columns - 1)) / columns);
    const maxCardH = Math.floor((innerH - DECK_GAP * (rows - 1)) / rows);
    const viewportHeight = Math.max(100, maxCardH - CARD_CHROME);
    const cardWidth = Math.max(180, Math.min(maxCardW, Math.round(viewportHeight * 1.45)));
    return { columns, rows, cardWidth, viewportHeight };
  });

  const tileSize = $derived({ width: layout.cardWidth, height: layout.viewportHeight });
  const focusImageSize = $derived.by(() => {
    if (activeFocus < 0) return null;
    const size = naturalSizes[model.ids[activeFocus]!];
    return size ?? { width: 4, height: 5 };
  });
  const transform = $derived(isZoomed(zoom) ? zoomTransform(zoom) : undefined);

  const clamp = (next: Zoom) => clampZoom(next, focusImageSize, tileSize);

  function tileOf(target: EventTarget | null): HTMLElement | null {
    return target instanceof Element ? target.closest<HTMLElement>("[data-compare-viewport]") : null;
  }

  $effect(() => {
    const element = host;
    if (!element) return;
    const onwheel = (event: WheelEvent) => {
      const card = tileOf(event.target);
      if (!card) return;
      event.preventDefault();
      const rect = card.getBoundingClientRect();
      const anchor = { x: event.clientX - rect.left - rect.width / 2, y: event.clientY - rect.top - rect.height / 2 };
      const delta = event.deltaMode === 1 ? event.deltaY * 16 : event.deltaMode === 2 ? event.deltaY * 320 : event.deltaY;
      zoom = clamp(zoomAt(zoom, Math.max(-400, Math.min(400, delta)), anchor));
    };
    element.addEventListener("wheel", onwheel, { passive: false });
    return () => element.removeEventListener("wheel", onwheel);
  });

  function onpointerdown(event: PointerEvent) {
    if (event.button !== 0 || zoom.scale <= 1 || !tileOf(event.target)) return;
    drag = { pointer: event.pointerId, x: event.clientX, y: event.clientY, moved: false };
  }

  function onpointermove(event: PointerEvent) {
    if (!drag || drag.pointer !== event.pointerId) return;
    const dx = event.clientX - drag.x;
    const dy = event.clientY - drag.y;
    if (!drag.moved && Math.hypot(dx, dy) < DRAG_SLOP) return;
    if (!drag.moved) host?.setPointerCapture?.(event.pointerId);
    drag = { ...drag, x: event.clientX, y: event.clientY, moved: true };
    zoom = clamp(panBy(zoom, { x: dx, y: dy }));
  }

  function onpointerup(event: PointerEvent) {
    if (!drag || drag.pointer !== event.pointerId) return;
    drag = null;
  }

  export function resetZoom() {
    zoom = ZOOM_RESET;
  }

  export function step(delta: number) {
    if (!queueIndices.length) return;
    const nextPos = Math.max(0, Math.min(queueIndices.length - 1, activePos + delta));
    onfocuschange(queueIndices[nextPos]!);
  }

  function recordImageSize(assetId: string, img: HTMLImageElement) {
    if (!img.naturalWidth || !img.naturalHeight) return;
    const prev = naturalSizes[assetId];
    if (prev && prev.width === img.naturalWidth && prev.height === img.naturalHeight) return;
    naturalSizes = { ...naturalSizes, [assetId]: { width: img.naturalWidth, height: img.naturalHeight } };
  }

  const refModeOptions = $derived<{ value: CompareRefMode; label: string }[]>([
    { value: "nearest_kept", label: m.atlas_compare_mode_nearest_kept() },
    { value: "core_reference", label: m.atlas_compare_mode_core() },
    { value: "queue_peers", label: m.atlas_compare_mode_peers() },
    { value: "custom", label: m.atlas_compare_mode_custom() },
  ]);

  function roleLabel(role: CompareSlot["role"]): string {
    switch (role) {
      case "candidate":
        return m.atlas_compare_candidate();
      case "nearest_kept":
        return m.atlas_compare_ref_nearest_kept();
      case "style_core":
        return m.atlas_compare_ref_style_core();
      case "cluster_core":
        return m.atlas_compare_ref_cluster_core();
      case "queue_peer":
        return m.atlas_compare_ref_peer();
      case "pinned":
        return m.atlas_compare_ref_pinned();
    }
  }

  const swatch = (cluster: number) => rgbCss(CLUSTER_PALETTE[clusterColorIndex(cluster, CLUSTER_PALETTE.length)]!);
  const focusTags = $derived(activeFocus >= 0 ? tagsOf(activeFocus) : []);
  const pinnedSet = $derived(new Set(customPinned));

  const filmstripRange = $derived.by(() => {
    if (!queueIndices.length) return [0, 0] as const;
    const start = Math.max(0, activePos - FILMSTRIP_RADIUS);
    const end = Math.min(queueIndices.length, activePos + FILMSTRIP_RADIUS + 1);
    return [start, end] as const;
  });
</script>

<div class="flex min-h-0 flex-1 flex-col bg-bg0" data-testid="atlas-compare-deck">
  <!-- 并排对照顶部控制条 -->
  <div class="flex flex-none flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-line bg-bg1/75 px-4 py-1.5">
    <div class="flex items-center gap-1">
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={activePos <= 0}
        onclick={() => step(-1)}
        aria-label={m.viewer_prev()}
        data-testid="atlas-compare-prev"
      >
        <ChevronLeftIcon />
      </Button>
      <span class="min-w-[54px] text-center font-mono text-xs text-fg2 tabular-nums" data-testid="atlas-compare-counter">
        {queueIndices.length ? `${activePos + 1} / ${queueIndices.length}` : "0 / 0"}
      </span>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={activePos < 0 || activePos >= queueIndices.length - 1}
        onclick={() => step(1)}
        aria-label={m.viewer_next()}
        data-testid="atlas-compare-next"
      >
        <ChevronRightIcon />
      </Button>
    </div>

    <Segmented
      size="xs"
      label={m.atlas_review_view_compare()}
      value={refMode}
      options={refModeOptions}
      onchange={onrefmode}
      data-testid="atlas-compare-mode"
    />

    <span class="hidden text-2xs text-fg3 xl:inline">{m.atlas_compare_sync_hint()}</span>

    <div class="ml-auto flex items-center gap-2">
      {#if isZoomed(zoom)}
        <span class="rounded-sm border border-line2 bg-bg2 px-1.5 py-0.5 font-mono text-2xs text-fg2 tabular-nums">
          {Math.round(zoom.scale * 100)}%
        </span>
        <Button variant="outline" size="xs" onclick={resetZoom} data-testid="atlas-compare-reset">
          {m.atlas_compare_reset_zoom()} <Kbd>0</Kbd>
        </Button>
      {/if}
    </div>
  </div>

  <!-- 主同步缩放画布 -->
  {#if activeFocus < 0}
    <div class="flex flex-1 items-center justify-center p-8 text-sm text-fg3">{m.atlas_compare_empty()}</div>
  {:else}
    <div
      bind:this={host}
      bind:clientWidth={hostWidth}
      bind:clientHeight={hostHeight}
      class="relative flex min-h-0 flex-1 flex-wrap content-center items-start justify-center overflow-hidden p-3"
      style:gap={`${DECK_GAP}px`}
      role="group"
      aria-label={m.atlas_review_view_compare()}
      data-zoomed={isZoomed(zoom) || undefined}
      {onpointerdown}
      {onpointermove}
      {onpointerup}
      onpointercancel={onpointerup}
      ondblclick={resetZoom}
    >
      {#if layout.columns > 0}
        {#each slots as slot (`${slot.role}:${slot.index}`)}
          {@const assetId = model.ids[slot.index]!}
          {@const name = model.names[slot.index] ?? assetId}
          {@const marked = stagedIds.has(assetId)}
          {@const inQueue = queueSet.has(slot.index)}
          {@const peerTags = slot.isCandidate ? focusTags : tagsOf(slot.index)}
          {@const tagDiff = slot.isCandidate || !focusTags.length || !peerTags.length ? null : diffTagSets(focusTags, peerTags)}
          {@const cluster = model.clusters[slot.index]!}
          {@const outlierScore = model.outlier[slot.index] ?? 0}
          {@const styleDist = model.styleDistance[slot.index] ?? Number.NaN}
          {@const dateText = dateOf(slot.index)}
          {@const authorText = authorOf(slot.index)}
          {@const siteText = siteOf(slot.index)}

          <div
            class={cn(
              "flex flex-col overflow-hidden rounded-md border bg-bg1",
              slot.isCandidate
                ? marked && !removedMode
                  ? "border-danger/65 ring-1 ring-danger/40"
                  : "border-gold/70 ring-1 ring-gold/30"
                : "border-line2",
            )}
            style:width={`${layout.cardWidth}px`}
            data-testid={slot.isCandidate ? "atlas-compare-candidate" : "atlas-compare-peer"}
            data-asset={assetId}
          >
            <!-- 卡顶：角色身份 + 原图/定位按钮 -->
            <div class="flex h-8 flex-none items-center gap-1.5 border-b border-line bg-bg2/70 px-2">
              <span
                class={cn(
                  "shrink-0 rounded-sm border px-1.5 py-0 text-2xs font-medium",
                  slot.isCandidate
                    ? "border-gold/45 bg-gold-12 text-gold"
                    : "border-info/35 bg-info-12 text-info",
                )}
              >
                {roleLabel(slot.role)}
              </span>

              {#if slot.distance !== null && Number.isFinite(slot.distance)}
                <span class="shrink-0 font-mono text-[10px] text-fg3 tabular-nums">
                  {m.atlas_compare_dist({ dist: slot.distance.toFixed(2) })}
                </span>
              {/if}

              <span class="grow"></span>

              {#if refMode === "custom" && !slot.isCandidate}
                <Button
                  size="icon-xs"
                  variant="ghost"
                  title={m.atlas_compare_pin_remove()}
                  aria-label={m.atlas_compare_pin_remove()}
                  onclick={() => ontogglepin(slot.index)}
                >
                  <PinOffIcon />
                </Button>
              {/if}

              <Button
                size="icon-xs"
                variant="ghost"
                title={m.atlas_viewer_open()}
                aria-label={m.atlas_viewer_open()}
                onclick={() => oninspect(slot.index)}
                data-testid="atlas-compare-inspect"
              >
                <Maximize2Icon />
              </Button>
              <Button
                size="icon-xs"
                variant="ghost"
                title={m.atlas_review_locate()}
                aria-label={m.atlas_review_locate()}
                onclick={() => onlocate(slot.index)}
              >
                <CrosshairIcon />
              </Button>
            </div>

            <!-- 同步缩放图像视口 -->
            <div
              data-compare-viewport
              class={cn(
                "relative overflow-hidden bg-bg0 select-none",
                zoom.scale > 1 ? "cursor-grab active:cursor-grabbing" : "cursor-zoom-in",
              )}
              style:height={`${layout.viewportHeight}px`}
            >
              <img
                crossorigin="anonymous"
                src={contentUrl(slot.index)}
                alt={name}
                draggable="false"
                class={cn(
                  "size-full object-contain will-change-transform",
                  !removedMode && marked && "opacity-65",
                )}
                style:transform={transform}
                onload={(event) => recordImageSize(assetId, event.currentTarget as HTMLImageElement)}
                onerror={(event) => {
                  const img = event.currentTarget as HTMLImageElement;
                  const fallback = thumbUrl(slot.index, 512);
                  if (img.src !== fallback) img.src = fallback;
                }}
              />
            </div>

            <!-- 底部诊断信息、标签差异与留/删判决条 -->
            <div class="flex flex-none flex-col gap-1.5 border-t border-line bg-bg1 px-2.5 py-2 text-2xs">
              <div class="flex min-w-0 items-center gap-1.5">
                <span class="min-w-0 flex-1 truncate font-medium text-fg" title={name}>{name}</span>
                <span class="size-2 shrink-0 rounded-full" style:background={swatch(cluster)} aria-hidden="true"></span>
                <span class="max-w-[96px] truncate text-fg3">{clusterLabel(cluster)}</span>
              </div>

              <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-[10px] text-fg3 tabular-nums">
                <span class={outlierScore >= model.outlierThreshold ? "font-medium text-warn" : ""}>
                  {m.atlas_outlier_score({ score: outlierScore.toFixed(2) })}
                </span>
                {#if model.lens === "style" && Number.isFinite(styleDist)}
                  <span>{m.atlas_style_distance_metric({ dist: styleDist.toFixed(3) })}</span>
                {/if}
                {#if dateText}<span>{dateText}</span>{/if}
                {#if authorText}<span class="truncate font-sans">{authorText}</span>{/if}
                {#if siteText}<span class="font-sans">{siteText}</span>{/if}
              </div>

              {#if tagDiff}
                <div class="flex flex-wrap items-center gap-1">
                  <span class="rounded-sm border border-line bg-bg2 px-1 py-0 font-mono text-[10px] text-fg3 tabular-nums">
                    {m.atlas_compare_diff_shared({ count: tagDiff.shared.length })}
                  </span>
                  {#each tagDiff.onlyFocus.slice(0, 2) as tag (tag)}
                    <span class="rounded-sm border border-ok/30 bg-ok-12 px-1 py-0 font-mono text-[10px] text-ok" title={m.atlas_compare_diff_only_focus()}>
                      +{tag}
                    </span>
                  {/each}
                  {#each tagDiff.onlyPeer.slice(0, 2) as tag (tag)}
                    <span class="rounded-sm border border-info/30 bg-info-12 px-1 py-0 font-mono text-[10px] text-info" title={m.atlas_compare_diff_only_ref()}>
                      {tag}
                    </span>
                  {/each}
                </div>
              {/if}

              {#if slot.isCandidate}
                <div class="flex items-center gap-1.5 pt-0.5">
                  {#if removedMode}
                    <Button
                      size="xs"
                      class="flex-1"
                      variant={marked ? "primary" : "outline"}
                      onclick={() => ontoggle(slot.index)}
                      data-testid="atlas-compare-verdict"
                    >
                      <RotateCcwIcon />{marked ? m.atlas_review_stamp_restore() : m.atlas_review_flip_to_restore()}
                    </Button>
                  {:else}
                    <Button
                      size="xs"
                      class={cn("flex-1", !marked ? "border-ok/45 bg-ok-12 text-ok hover:bg-ok-12" : "text-fg3")}
                      variant={!marked ? "secondary" : "outline"}
                      onclick={() => onsetverdict(slot.index, false)}
                      data-testid="atlas-compare-keep"
                    >
                      <CheckIcon />{m.atlas_review_stamp_keep()} <Kbd>K</Kbd>
                    </Button>
                    <Button
                      size="xs"
                      class={cn("flex-1", !marked && "text-fg2 hover:text-danger")}
                      variant={marked ? "destructive" : "outline"}
                      onclick={() => onsetverdict(slot.index, true)}
                      data-testid="atlas-compare-drop"
                    >
                      <XIcon />{m.atlas_review_stamp_drop()} <Kbd>X</Kbd>
                    </Button>
                  {/if}
                </div>
              {:else if inQueue}
                <div class="flex items-center pt-0.5">
                  <Button
                    size="xs"
                    class="w-full"
                    variant={removedMode ? (marked ? "primary" : "outline") : marked ? "destructive" : "outline"}
                    onclick={() => ontoggle(slot.index)}
                    data-testid="atlas-compare-peer-toggle"
                  >
                    {#if removedMode}
                      {marked ? m.atlas_review_stamp_restore() : m.atlas_review_flip_to_restore()}
                    {:else if marked}
                      <XIcon />{m.atlas_review_stamp_drop()}
                    {:else}
                      <CheckIcon />{m.atlas_review_stamp_keep()}
                    {/if}
                  </Button>
                </div>
              {/if}
            </div>
          </div>
        {/each}

        {#if slots.length === 1}
          <div class="flex max-w-[260px] flex-col items-start justify-center gap-1.5 rounded-md border border-dashed border-line2 bg-bg1/60 p-4 text-xs text-fg3">
            <span class="font-medium text-fg2">{m.atlas_compare_no_ref()}</span>
            {#if refMode === "custom"}
              <p class="leading-5">{m.atlas_compare_custom_empty()}</p>
            {/if}
          </div>
        {/if}
      {/if}
    </div>
  {/if}

  <!-- 底部队列胶片导航条 -->
  {#if queueIndices.length > 0}
    <nav
      class="flex h-[74px] flex-none items-center gap-1.5 overflow-x-auto border-t border-line bg-bg1/85 px-3"
      aria-label={m.viewer_strip()}
      data-testid="atlas-compare-strip"
    >
      {#each queueIndices.slice(filmstripRange[0], filmstripRange[1]) as idx (model.ids[idx])}
        {@const assetId = model.ids[idx]!}
        {@const isCurrent = idx === activeFocus}
        {@const marked = stagedIds.has(assetId)}
        {@const isPinned = pinnedSet.has(idx)}
        <div class="relative flex-none">
          <button
            type="button"
            class={cn(
              "relative block h-13 w-11 overflow-hidden rounded-sm border bg-bg0 transition-opacity duration-(--t-color)",
              isCurrent
                ? "border-gold ring-1 ring-gold/60"
                : marked && !removedMode
                  ? "border-danger/60 opacity-60 hover:opacity-95"
                  : isPinned
                    ? "border-info/70 opacity-95"
                    : "border-line2 opacity-75 hover:opacity-100",
            )}
            aria-current={isCurrent ? "true" : undefined}
            title={model.names[idx] ?? assetId}
            onclick={() => onfocuschange(idx)}
          >
            <img
              crossorigin="anonymous"
              src={thumbUrl(idx, 256)}
              alt=""
              loading="lazy"
              class="size-full object-cover"
            />
            <span
              class={cn(
                "pointer-events-none absolute inset-x-0 top-0 h-[3px]",
                removedMode ? (marked ? "bg-ok" : "bg-fg3/40") : marked ? "bg-danger" : "bg-ok/75",
              )}
              aria-hidden="true"
            ></span>
          </button>
          {#if refMode === "custom" && !isCurrent}
            <button
              type="button"
              class={cn(
                "absolute -top-1 -right-1 inline-flex size-4 items-center justify-center rounded-full border text-[10px]",
                isPinned
                  ? "border-info bg-info text-bg0"
                  : "border-line2 bg-bg2 text-fg2 hover:border-line3 hover:text-fg",
              )}
              title={isPinned ? m.atlas_compare_pin_remove() : m.atlas_compare_add_pin()}
              aria-label={isPinned ? m.atlas_compare_pin_remove() : m.atlas_compare_add_pin()}
              onclick={() => ontogglepin(idx)}
            >
              <PinIcon class="size-2.5" />
            </button>
          {/if}
        </div>
      {/each}
    </nav>
  {/if}
</div>
