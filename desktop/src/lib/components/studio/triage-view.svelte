<script lang="ts">
  import ChevronLeftIcon from "@lucide/svelte/icons/chevron-left";
  import ChevronRightIcon from "@lucide/svelte/icons/chevron-right";
  import ImageOffIcon from "@lucide/svelte/icons/image-off";
  import { ThumbCell } from "#lib/components/grid/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import type { StudioItem } from "./caption-studio.svelte";

  let { item, results, position, approved, src, thumb, saving, onstep }: {
    item: StudioItem;
    results: readonly StudioItem[];
    position: number;
    approved: boolean;
    src: string;
    thumb: (assetId: string) => string;
    saving: boolean;
    onstep: (delta: number) => void;
  } = $props();

  let failedSrc = $state<string | null>(null);
  let stripWidth = $state(0);
  // Keep the current frame near the middle without rendering or scrolling the whole collection.
  const capacity = $derived(Math.max(1, Math.min(15, Math.floor((stripWidth + 4) / 52))));
  const first = $derived(Math.max(0, Math.min(position - Math.floor(capacity / 2), results.length - capacity)));
  const frames = $derived(results.slice(first, first + capacity));
</script>

<div class="flex min-h-0 min-w-0 flex-1 flex-col" data-testid="studio-triage" data-asset={item.asset_id} data-approved={approved}>
  <div class="flex min-h-0 flex-1 items-center justify-center bg-bg0 p-2" data-testid="studio-canvas">
    {#if failedSrc === src}
      <div class="text-fg3" role="img" aria-label={item.name}><ImageOffIcon class="size-6" /></div>
    {:else}
      {#key src}
        <img crossorigin="anonymous" {src} alt={item.name} draggable="false" class="h-full w-auto max-w-full object-contain"
          onerror={() => (failedSrc = src)} />
      {/key}
    {/if}
  </div>

  <div class="flex shrink-0 items-center gap-2 border-t border-line bg-bg1 px-3 py-2">
    <div bind:clientWidth={stripWidth} class="flex h-12 min-w-0 flex-1 items-center justify-center gap-1 overflow-hidden"
      role="group" aria-label={m.studio_filmstrip()} data-testid="studio-filmstrip">
      {#each frames as frame, offset (frame.asset_id)}
        {@const index = first + offset}
        <button type="button" class="size-12 shrink-0 rounded-sm border-2 border-transparent bg-bg0 p-px transition-colors duration-(--t-color) hover:border-line3 aria-[current=true]:border-gold focus-visible:-outline-offset-2"
          aria-label={frame.name} title={frame.name} aria-current={position === index} data-asset={frame.asset_id}
          disabled={saving} onclick={() => onstep(index - position)}>
          <ThumbCell src={thumb(frame.asset_id)} alt="" fit="contain" />
        </button>
      {/each}
    </div>
    <div class="flex items-center gap-1 text-xs text-fg2 tabular-nums">
      <Button variant="ghost" size="icon" disabled={saving || position <= 0} onclick={() => onstep(-1)}
        aria-label={m.studio_triage_prev()} aria-keyshortcuts="ArrowLeft H" title={`${m.studio_triage_prev()} · ← / H`}>
        <ChevronLeftIcon />
      </Button>
      <span class="min-w-14 text-center" data-testid="studio-triage-position" aria-live="polite">{position + 1} / {results.length}</span>
      <Button variant="ghost" size="icon" disabled={saving || position >= results.length - 1} onclick={() => onstep(1)}
        aria-label={m.studio_triage_next()} aria-keyshortcuts="ArrowRight L" title={`${m.studio_triage_next()} · → / L`}>
        <ChevronRightIcon />
      </Button>
    </div>
  </div>
</div>
