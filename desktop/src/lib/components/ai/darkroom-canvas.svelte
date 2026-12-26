<script lang="ts">
  import Brush from "@lucide/svelte/icons/brush";
  import Eraser from "@lucide/svelte/icons/eraser";
  import Hand from "@lucide/svelte/icons/hand";
  import RectangleHorizontal from "@lucide/svelte/icons/rectangle-horizontal";
  import Undo from "@lucide/svelte/icons/undo-2";
  import Contrast from "@lucide/svelte/icons/contrast";
  import Trash from "@lucide/svelte/icons/trash-2";
  import Eye from "@lucide/svelte/icons/eye";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import type { View } from "./mask.ts";
  import ImageStage from "./image-stage.svelte";
  import type { Darkroom } from "./darkroom.svelte.ts";
  let { room }: { room: Darkroom } = $props();
  const tools = [
    ["rect", RectangleHorizontal, m.ai_draw_rect],
    ["brush", Brush, m.ai_draw_brush],
    ["erase", Eraser, m.ai_draw_erase],
    ["pan", Hand, m.ai_draw_pan],
  ] as const;
  const modes = [
    ["compare", m.ai_compare],
    ["slider", m.ai_slider],
    ["difference", m.ai_difference],
  ] as const;
  let view = $state<View>("compare");
  let hold = $state(false);
  let overlay = $state(false);
  const v = $derived(room.review);
  const source = $derived(room.url(room.id, false, v ? v.parent_id || "original" : ""));
  const editMask = $derived(!v && room.tab === "ai" && !room.whole && !!room.repair.editors.length);
  const crop = $derived(!v && room.tab === "crop");
  const mask = $derived(room.mask);
  const locked = $derived(room.locked || !room.ready);
  function keyboard(e: KeyboardEvent) {
    if (
      !v ||
      e.code !== "Space" ||
      (e.target instanceof HTMLElement && e.target.closest("input,textarea,select,summary,[contenteditable]"))
    )
      return;
    e.preventDefault();
    hold = true;
  }
</script>

<svelte:window
  onkeydown={keyboard}
  onkeyup={(e) => {
    if (e.code === "Space") hold = false;
  }}
  onblur={() => (hold = false)}
/>
<main class="flex min-h-0 min-w-0 flex-col">
  {#if v}
    <div class="flex min-h-11 flex-wrap items-center gap-1 border-b border-line bg-bg1 px-2 py-1">
      {#each modes as [name, label]}
        <Button
          variant={view === name ? "secondary" : "ghost"}
          size="sm"
          aria-pressed={view === name}
          data-testid={"review-" + name}
          onclick={() => (view = name)}
        >
          {label()}
        </Button>
      {/each}
      {#if v.detail.selection?.strokes.length}
        <label class="mx-1 text-2xs text-fg2">
          <input type="checkbox" bind:checked={overlay} data-testid="review-mask" />{m.ai_mask_overlay()}
        </label>
      {/if}
      <Button
        size="sm"
        variant="ghost"
        class="ml-auto"
        aria-label={m.ai_hold()}
        title={m.ai_hold()}
        aria-pressed={hold}
        data-testid="review-hold"
        onpointerdown={() => (hold = true)}
        onpointerup={() => (hold = false)}
        onpointerleave={() => (hold = false)}
        onpointercancel={() => (hold = false)}
        onkeydown={(e) => {
          if (e.code === "Space" || e.code === "Enter") hold = true;
        }}
        onkeyup={() => (hold = false)}
      >
        <Eye /><span class="hidden min-[1120px]:inline">{m.ai_hold()}</span><span class="text-2xs text-fg3">Space</span>
      </Button>
    </div>
  {:else if editMask}
    <div class="flex min-h-11 flex-wrap items-center gap-1 border-b border-line bg-bg1 px-2 py-1">
      {#each tools as [key, Icon, label]}
        <Button
          variant={room.tool === key ? "secondary" : "ghost"}
          size="sm"
          title={label()}
          aria-label={label()}
          aria-pressed={room.tool === key}
          onclick={() => {
            room.tool = key;
            room.overlay = true;
          }}
          data-testid={"ai-tool-" + key}
        >
          <Icon /><span class="hidden min-[1280px]:inline">{label()}</span>
        </Button>
      {/each}
      <span class="mx-1 h-4 w-px bg-line2"></span>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={locked || !mask.strokes.length}
        aria-label={m.ai_draw_undo()}
        title={m.ai_draw_undo()}
        onclick={() => room.setMask(mask.strokes.slice(0, -1))}
      >
        <Undo />
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={locked}
        aria-label={m.ai_draw_invert()}
        title={m.ai_draw_invert()}
        onclick={() => room.setMask([...mask.strokes, { kind: "invert" }])}
      >
        <Contrast />
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        disabled={locked || !mask.strokes.length}
        aria-label={m.ai_draw_clear()}
        title={m.ai_draw_clear()}
        onclick={() => room.setMask([])}
      >
        <Trash />
      </Button>
    </div>
  {:else}
    <div class="flex h-11 shrink-0 items-center gap-3 border-b border-line bg-bg1 px-4">
      <span class="truncate text-fg2">{room.current?.name}</span>
      <span class="ml-auto shrink-0 text-2xs text-fg3">
        {room.current?.version_id ? m.ai_private() : m.ai_before()}
      </span>
    </div>
  {/if}
  {#if room.current}
    {#key source + room.reviewID + ":" + room.current.content_version}
      <ImageStage
        {source}
        candidate={v ? room.url(room.id, false, v.id) : undefined}
        view={v ? view : "edit"}
        hold={!!v && hold}
        mask={v ? v.detail.selection : editMask ? mask : undefined}
        overlay={v ? overlay && !!v.detail.selection : editMask && room.overlay}
        tool={editMask ? room.tool : "pan"}
        brush={room.brush}
        crop={v ? v.detail.crop : crop ? room.box : undefined}
        ratio={room.ratio}
        oncrop={crop && !locked ? (box) => (room.box = box) : undefined}
        onstroke={editMask && !locked ? (stroke) => room.setMask([...room.mask.strokes, stroke]) : undefined}
        onready={(ready, size) => room.canvasReady(ready, v ? undefined : size)}
      />
    {/key}
  {:else}<div class="grid flex-1 place-items-center text-fg3">
      {room.loading ? m.text_ai_loading() : m.ai_no_images()}
    </div>{/if}
  {#if editMask}
    <div class="flex min-h-11 flex-wrap items-center gap-3 border-t border-line bg-bg1 px-3 py-2 text-fg2">
      <label class="flex min-w-32 flex-1 items-center gap-2 whitespace-nowrap">
        {m.ai_brush_size()}<input
          type="range"
          class="min-w-10 flex-1"
          min="2"
          max="300"
          step="2"
          bind:value={room.brush}
        /><span class="tabular-nums">{room.brush}px</span>
      </label>
      <label class="flex min-w-32 flex-1 items-center gap-2 whitespace-nowrap">
        {m.ai_feather()}<input
          type="range"
          class="min-w-10 flex-1"
          min="0"
          max="128"
          disabled={locked}
          value={mask.feather}
          oninput={(e) => room.setMask(mask.strokes, e.currentTarget.valueAsNumber)}
        /><span class="tabular-nums">{mask.feather}px</span>
      </label>
      <label><input type="checkbox" bind:checked={room.overlay} />{m.ai_mask_overlay()}</label>
    </div>
  {/if}
</main>
