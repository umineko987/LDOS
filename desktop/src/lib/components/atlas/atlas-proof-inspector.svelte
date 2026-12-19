<script lang="ts">
  import CheckIcon from "@lucide/svelte/icons/check";
  import Columns2Icon from "@lucide/svelte/icons/columns-2";
  import CrosshairIcon from "@lucide/svelte/icons/crosshair";
  import Maximize2Icon from "@lucide/svelte/icons/maximize-2";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import XIcon from "@lucide/svelte/icons/x";

  import { Button } from "#lib/components/ui/button/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import type { AtlasModel } from "#lib/domain/atlas-model.ts";
  import { diffTagSets, type ComparePeer } from "#lib/domain/atlas-review.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  interface Props {
    model: AtlasModel;
    focusIndex: number;
    peer: ComparePeer | null;
    marked: boolean;
    overridden?: boolean;
    removedMode?: boolean;
    thumbUrl: (index: number, size?: 256 | 512) => string;
    clusterLabel: (cluster: number) => string;
    clusterSwatch: (cluster: number) => string;
    tagsOf: (index: number) => readonly string[];
    dateOf: (index: number) => string | null;
    ontoggle: (index: number) => void;
    onsetverdict: (index: number, marked: boolean) => void;
    onopencompare: (index: number) => void;
    oninspect: (index: number) => void;
    onlocate: (index: number) => void;
  }

  let {
    model,
    focusIndex,
    peer,
    marked,
    overridden = false,
    removedMode = false,
    thumbUrl,
    clusterLabel,
    clusterSwatch,
    tagsOf,
    dateOf,
    ontoggle,
    onsetverdict,
    onopencompare,
    oninspect,
    onlocate,
  }: Props = $props();

  const validFocus = $derived(focusIndex >= 0 && focusIndex < model.count);
  const focusName = $derived(validFocus ? (model.names[focusIndex] ?? model.ids[focusIndex]!) : "");
  const focusCluster = $derived(validFocus ? model.clusters[focusIndex]! : 0);
  const focusDate = $derived(validFocus ? dateOf(focusIndex) : null);
  const focusOutlier = $derived(validFocus ? (model.outlier[focusIndex] ?? 0) : 0);
  const focusStyleDist = $derived(validFocus ? (model.styleDistance[focusIndex] ?? Number.NaN) : Number.NaN);

  const peerName = $derived(peer ? (model.names[peer.index] ?? model.ids[peer.index]!) : "");
  const peerCluster = $derived(peer ? model.clusters[peer.index]! : 0);

  const tagDiff = $derived.by(() => {
    if (!validFocus || !peer) return null;
    const a = tagsOf(focusIndex);
    const b = tagsOf(peer.index);
    if (!a.length || !b.length) return null;
    return diffTagSets(a, b);
  });

  function peerReasonLabel(role: ComparePeer["role"]): string {
    switch (role) {
      case "nearest_kept":
        return m.atlas_inspector_ref_kept_hint();
      case "style_core":
      case "cluster_core":
        return m.atlas_inspector_ref_core_hint();
      case "queue_peer":
      case "pinned":
        return m.atlas_inspector_ref_peer_hint();
    }
  }
</script>

<aside
  class="hidden w-[276px] flex-none flex-col border-l border-line bg-bg1 lg:flex xl:w-[304px]"
  aria-label={m.atlas_inspector_title()}
  data-testid="atlas-proof-inspector"
>
  {#if !validFocus}
    <div class="flex flex-1 items-center justify-center p-6 text-center text-xs leading-5 text-fg3">
      {m.atlas_inspector_empty()}
    </div>
  {:else}
    <!-- 上半区：当前核查图 + 即时留删按钮 -->
    <div class="flex min-h-0 flex-1 flex-col border-b border-line">
      <div class="flex h-8 flex-none items-center gap-1.5 border-b border-line/75 px-3 text-2xs">
        <span class="rounded-sm border border-gold/45 bg-gold-12 px-1.5 py-0 font-medium text-gold">
          {m.atlas_inspector_candidate_hint()}
        </span>
        {#if overridden}
          <span class="rounded-sm border border-warn/45 bg-warn-12 px-1.5 py-0 font-medium text-warn">
            {m.atlas_review_overridden()}
          </span>
        {/if}
        <span class="grow"></span>
        <Button
          variant="ghost"
          size="icon-xs"
          title={m.atlas_compare_open_full()}
          aria-label={m.atlas_compare_open_full()}
          onclick={() => onopencompare(focusIndex)}
        >
          <Columns2Icon />
        </Button>
        <Button
          variant="ghost"
          size="icon-xs"
          title={m.atlas_viewer_open()}
          aria-label={m.atlas_viewer_open()}
          onclick={() => oninspect(focusIndex)}
        >
          <Maximize2Icon />
        </Button>
        <Button
          variant="ghost"
          size="icon-xs"
          title={m.atlas_review_locate()}
          aria-label={m.atlas_review_locate()}
          onclick={() => onlocate(focusIndex)}
        >
          <CrosshairIcon />
        </Button>
      </div>

      <button
        type="button"
        class="relative min-h-0 flex-1 overflow-hidden bg-bg0 p-2 outline-none focus-visible:ring-2 focus-visible:ring-gold focus-visible:ring-inset"
        title={m.atlas_viewer_open()}
        onclick={() => oninspect(focusIndex)}
      >
        <img
          crossorigin="anonymous"
          src={thumbUrl(focusIndex, 512)}
          alt={focusName}
          class={cn(
            "size-full object-contain transition-opacity duration-(--t-color)",
            !removedMode && marked && "opacity-70",
          )}
        />
      </button>

      <div class="flex flex-none flex-col gap-1.5 border-t border-line/75 bg-bg1 px-3 py-2">
        <div class="flex min-w-0 items-center gap-1.5 text-2xs">
          <span class="min-w-0 flex-1 truncate font-medium text-fg" title={focusName}>{focusName}</span>
          <span class="size-2 shrink-0 rounded-full" style:background={clusterSwatch(focusCluster)} aria-hidden="true"></span>
          <span class="max-w-[92px] truncate text-fg3">{clusterLabel(focusCluster)}</span>
          {#if model.lens === "style" && Number.isFinite(focusStyleDist)}
            <span class="shrink-0 font-mono text-[10px] text-fg3 tabular-nums">
              {m.atlas_style_distance_metric({ dist: focusStyleDist.toFixed(2) })}
            </span>
          {:else if focusOutlier >= model.outlierThreshold}
            <span class="shrink-0 font-mono text-[10px] font-medium text-warn tabular-nums">
              {m.atlas_outlier_score({ score: focusOutlier.toFixed(2) })}
            </span>
          {:else if focusDate}
            <span class="shrink-0 font-mono text-[10px] text-fg3 tabular-nums">{focusDate}</span>
          {/if}
        </div>

        <div class="flex items-center gap-1.5">
          {#if removedMode}
            <Button
              size="xs"
              class="flex-1"
              variant={marked ? "primary" : "outline"}
              onclick={() => ontoggle(focusIndex)}
            >
              <RotateCcwIcon />{marked ? m.atlas_review_stamp_restore() : m.atlas_review_flip_to_restore()} <Kbd>X</Kbd>
            </Button>
          {:else}
            <Button
              size="xs"
              class={cn("flex-1", !marked ? "border-ok/45 bg-ok-12 text-ok hover:bg-ok-12" : "text-fg2")}
              variant={!marked ? "secondary" : "outline"}
              onclick={() => onsetverdict(focusIndex, false)}
            >
              <CheckIcon />{m.atlas_review_stamp_keep()} <Kbd>K</Kbd>
            </Button>
            <Button
              size="xs"
              class="flex-1"
              variant={marked ? "destructive" : "outline"}
              onclick={() => onsetverdict(focusIndex, true)}
            >
              <XIcon />{m.atlas_review_stamp_drop()} <Kbd>X</Kbd>
            </Button>
          {/if}
        </div>
      </div>
    </div>

    <!-- 下半区：自动配对参照样图 -->
    <div class="flex min-h-0 flex-1 flex-col bg-bg1/60">
      {#if !peer}
        <div class="flex flex-1 items-center justify-center p-4 text-center text-2xs text-fg3">
          {m.atlas_compare_no_ref()}
        </div>
      {:else}
        <div class="flex h-8 flex-none items-center gap-1.5 border-b border-line/75 px-3 text-2xs">
          <span class="truncate rounded-sm border border-info/35 bg-info-12 px-1.5 py-0 font-medium text-info">
            {peerReasonLabel(peer.role)}
          </span>
          <span class="grow"></span>
          <Button
            variant="ghost"
            size="icon-xs"
            title={m.atlas_viewer_open()}
            aria-label={m.atlas_viewer_open()}
            onclick={() => oninspect(peer.index)}
          >
            <Maximize2Icon />
          </Button>
        </div>

        <button
          type="button"
          class="relative min-h-0 flex-1 overflow-hidden bg-bg0 p-2 outline-none focus-visible:ring-2 focus-visible:ring-gold focus-visible:ring-inset"
          title={m.atlas_viewer_open()}
          onclick={() => oninspect(peer.index)}
        >
          <img
            crossorigin="anonymous"
            src={thumbUrl(peer.index, 512)}
            alt={peerName}
            class="size-full object-contain"
          />
        </button>

        <div class="flex flex-none flex-col gap-1 border-t border-line/75 px-3 py-2 text-2xs">
          <div class="flex min-w-0 items-center gap-1.5">
            <span class="min-w-0 flex-1 truncate font-medium text-fg2" title={peerName}>{peerName}</span>
            <span class="size-2 shrink-0 rounded-full" style:background={clusterSwatch(peerCluster)} aria-hidden="true"></span>
            <span class="max-w-[92px] truncate text-fg3">{clusterLabel(peerCluster)}</span>
            {#if peer.distance !== null && Number.isFinite(peer.distance)}
              <span class="shrink-0 font-mono text-[10px] text-fg3 tabular-nums">
                {m.atlas_compare_dist({ dist: peer.distance.toFixed(2) })}
              </span>
            {/if}
          </div>

          {#if tagDiff && (tagDiff.onlyFocus.length > 0 || tagDiff.onlyPeer.length > 0)}
            <div class="flex flex-wrap items-center gap-1">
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
        </div>
      {/if}
    </div>
  {/if}
</aside>
