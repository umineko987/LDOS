<script lang="ts">
  import { m } from "#lib/paraglide/messages.js";
  import { Button } from "#lib/components/ui/button/index.ts";
  import Crop from "@lucide/svelte/icons/crop";
  import RotateCcw from "@lucide/svelte/icons/rotate-ccw";
  import { ratios, moveCrop } from "./darkroom.ts";
  import type { Darkroom } from "./darkroom.svelte.ts";
  let { room }: { room: Darkroom } = $props();
  const box = $derived(room.box);
  const size = $derived(room.visualSize);
  function nudge(event: KeyboardEvent) {
    if (
      !box ||
      !size ||
      !room.canEdit ||
      event.altKey ||
      event.ctrlKey ||
      event.metaKey ||
      !(event.target instanceof HTMLElement) ||
      event.target.closest("input, select, textarea")
    )
      return;
    const dx = Number(event.key === "ArrowRight") - Number(event.key === "ArrowLeft"),
      dy = Number(event.key === "ArrowDown") - Number(event.key === "ArrowUp");
    if (!dx && !dy) return;
    event.preventDefault();
    const step = event.shiftKey ? 10 : 1;
    room.box = moveCrop(box, size, dx * step, dy * step);
  }
</script>

<svelte:window onkeydown={nudge} />
{#if box && size}
  <div class="space-y-5" data-testid="dark-crop">
    <div class="space-y-2">
      <div class="flex items-center justify-between">
        <h3 class="font-medium text-fg">{m.dark_ratio()}</h3>
        <Button variant="ghost" size="xs" disabled={room.locked} onclick={() => room.setRatio(room.ratio)}>
          <RotateCcw />{m.dark_reset()}
        </Button>
      </div>
      <div class="grid grid-cols-4 gap-1.5">
        {#each ratios as ratio}
          <button
            class="h-8 rounded-md border border-line2 text-fg2 tabular-nums hover:bg-bg3 aria-pressed:border-gold aria-pressed:bg-gold/10 aria-pressed:text-gold"
            data-testid={"crop-" + ratio}
            disabled={room.locked}
            aria-pressed={ratio === room.ratio}
            onclick={() => room.setRatio(ratio)}
          >
            {ratio === "free" ? m.dark_free() : ratio}
          </button>
        {/each}
      </div>
    </div>
    <div class="space-y-1">
      <span class="text-fg2">{m.dark_size()}</span>
      <p class="text-xl font-medium tracking-tight text-fg tabular-nums" data-testid="crop-size">
        {box.width} × {box.height} <span class="text-xs font-normal text-fg3">px</span>
      </p>
      {#if Math.min(box.width, box.height) < 768}
        <p class="text-warn" data-testid="crop-small">{m.dark_small()}</p>
      {/if}
      <p class="pt-1 text-fg3">{m.dark_drag_hint()}</p>
    </div>
    <div class="space-y-2">
      <Button
        variant="primary"
        class="w-full"
        data-testid="crop-save"
        disabled={!room.canEdit || (box.width === size.width && box.height === size.height)}
        onclick={() => room.saveCrop()}
      >
        <Crop />{m.dark_apply()}
      </Button>
      <p class="text-2xs text-fg3">{m.dark_local()}</p>
    </div>
  </div>
{/if}
