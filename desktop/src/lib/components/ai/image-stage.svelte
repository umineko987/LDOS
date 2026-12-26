<script lang="ts">
  import { untrack } from "svelte";
  import ZoomIn from "@lucide/svelte/icons/zoom-in";
  import ZoomOut from "@lucide/svelte/icons/zoom-out";
  import Maximize from "@lucide/svelte/icons/maximize-2";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import {
    clampPan,
    dragPan,
    RESET,
    wheelZoom,
    type PanState,
    type Size,
  } from "#lib/components/viewer/viewer-model.ts";
  import { paint, point, type Stroke, type Tool, type View } from "./mask.ts";
  import { dragCrop, moveCrop, placement, type Box, type Corner, type Ratio } from "./darkroom.ts";
  import type { Mask } from "./model.ts";
  let {
    source,
    candidate,
    mask,
    tool = "pan",
    brush = 36,
    view = "edit",
    overlay = true,
    hold = false,
    onstroke,
    onready,
    crop,
    oncrop,
    ratio = "free",
  }: {
    source: string;
    candidate?: string;
    mask?: Mask;
    tool?: Tool;
    brush?: number;
    view?: View;
    overlay?: boolean;
    hold?: boolean;
    onstroke?: (stroke: Stroke) => void;
    onready?: (ready: boolean, sourceSize: Size) => void;
    crop?: Box;
    oncrop?: (b: Box) => void;
    ratio?: Ratio;
  } = $props();
  let width = $state(1);
  let height = $state(1);
  let child = $state.raw<Size>();
  let parent = $state.raw<Size>({ width: 1, height: 1 });
  let sourceReady = $state(false);
  const natural = $derived(placement(parent, child ?? parent, view !== "edit" ? crop : undefined));
  let failed = $state(false);
  let pan = $state.raw<PanState>(RESET);
  let space = $state(false);
  let stroke = $state<Stroke>();
  type Pixel = { x: number; y: number };
  type CropDrag = { from: Pixel; box: Box; corner?: Corner; move: boolean };
  let dragging: { x: number; y: number; pan: PanState; id: number; crop?: CropDrag } | undefined;
  let divider = $state(50);
  let canvas = $state<HTMLCanvasElement>();
  let cursor = $state<{ x: number; y: number }>();
  const sideBySide = $derived(view === "compare");
  const viewport = $derived({ width: Math.max(1, sideBySide ? (width - 1) / 2 : width), height: Math.max(height, 1) });
  const zoom = $derived(clampPan(pan, natural, viewport));
  const fit = $derived(Math.min(viewport.width / natural.width, viewport.height / natural.height));
  const realScale = $derived(fit * zoom.scale);
  const draw = $derived(tool !== "pan" && view === "edit" && !space && !!onstroke);
  const cropping = $derived(view === "edit" && !space && !!oncrop && !!crop);
  const corners = ["nw", "ne", "sw", "se"] as const;
  const rectStyle = (r: Box) =>
    `left:${(r.x * 100) / natural.width}%;top:${(r.y * 100) / natural.height}%;width:${(r.width * 100) / natural.width}%;height:${(r.height * 100) / natural.height}%`;
  const display = $derived(
    `width:${natural.width * realScale}px;height:${natural.height * realScale}px;transform:translate(calc(-50% + ${zoom.x}px),calc(-50% + ${zoom.y}px))`,
  );
  const bitmapScale = $derived(Math.min(1, 3072 / Math.max(natural.width, natural.height)));
  const ready = $derived(!failed && sourceReady && (!candidate || child !== undefined));
  $effect(() => {
    const loaded = ready;
    const size = parent;
    // The parent reads crop state while initializing it; don't subscribe this
    // stage to those changes, especially as the keyed source is replaced.
    untrack(() => onready?.(loaded, size));
  });
  $effect(() => {
    if (!canvas || !sourceReady || !overlay) return;
    void bitmapScale;
    void natural;
    const drawing = $state.snapshot([...(mask?.strokes ?? []), ...(stroke ? [stroke] : [])]);
    const layer = canvas;
    const frame = requestAnimationFrame(() => paint(layer, drawing));
    return () => cancelAnimationFrame(frame);
  });
  function loaded(el: HTMLImageElement, second = false) {
    const size = { width: el.naturalWidth, height: el.naturalHeight };
    if (second) child = size;
    else {
      parent = size;
      sourceReady = true;
    }
  }
  function keyboard(e: KeyboardEvent) {
    if (
      e.code !== "Space" ||
      (e.target instanceof HTMLElement && e.target.closest("input,textarea,button,select,[contenteditable]"))
    )
      return;
    if (view === "edit") {
      e.preventDefault();
      space = true;
    }
  }
  function wheel(e: WheelEvent & { currentTarget: HTMLElement }) {
    e.preventDefault();
    const box = e.currentTarget.getBoundingClientRect();
    pan = wheelZoom(
      zoom,
      e.deltaY,
      { x: e.clientX - box.left - box.width / 2, y: e.clientY - box.top - box.height / 2 },
      natural,
      viewport,
    );
  }
  function scaleBy(factor: number) {
    pan = clampPan({ ...zoom, scale: zoom.scale * factor }, natural, viewport);
  }
  type Pointer = PointerEvent & { currentTarget: HTMLElement };
  function pixel(p: Pixel) {
    return { x: Math.round(p.x * parent.width), y: Math.round(p.y * parent.height) };
  }
  function start(e: Pointer) {
    if (!ready || e.button > 1 || dragging) return;
    const xy = point(e.clientX, e.clientY, e.currentTarget.getBoundingClientRect());
    e.currentTarget.setPointerCapture(e.pointerId);
    dragging = { x: e.clientX, y: e.clientY, pan: zoom, id: e.pointerId };
    if (e.button === 1 || space) return;
    if (cropping && crop) {
      const corner = e.target instanceof HTMLElement ? (e.target.dataset.corner as Corner | undefined) : undefined;
      const p = pixel(xy);
      const from = corner
        ? {
            x: crop.x + (corner.endsWith("w") ? crop.width : 0),
            y: crop.y + (corner.startsWith("n") ? crop.height : 0),
          }
        : p;
      const move =
        !corner && p.x >= crop.x && p.x <= crop.x + crop.width && p.y >= crop.y && p.y <= crop.y + crop.height;
      dragging.crop = { from, box: crop, corner, move };
      return;
    }
    if (!draw || tool === "pan") return;
    if (tool === "rect") stroke = { kind: "rect", points: [xy, xy] };
    else
      stroke = {
        kind: tool,
        points: [xy],
        radius: Math.min(0.5, brush / (2 * Math.min(natural.width, natural.height))),
      };
  }
  function move(e: Pointer) {
    const box = e.currentTarget.getBoundingClientRect();
    cursor = point(e.clientX, e.clientY, box);
    if (dragging?.id !== e.pointerId) return;
    if (dragging.crop) {
      const c = dragging.crop,
        p = pixel(cursor);
      if (!c.move && Math.abs(e.clientX - dragging.x) + Math.abs(e.clientY - dragging.y) < 2) return;
      oncrop?.(
        c.move ? moveCrop(c.box, parent, p.x - c.from.x, p.y - c.from.y) : dragCrop(c.from, p, parent, ratio, c.corner),
      );
    } else if (!stroke) pan = dragPan(dragging.pan, e.clientX - dragging.x, e.clientY - dragging.y, natural, viewport);
    else if (stroke.points) {
      const last = stroke.points.at(-1)!;
      if (stroke.kind === "rect") stroke.points[1] = cursor;
      else if (Math.abs(cursor.x - last.x) + Math.abs(cursor.y - last.y) > 0.0002 && stroke.points.length < 8192)
        stroke.points.push(cursor);
    }
  }
  function finish(e: Pointer) {
    if (e.pointerId !== dragging?.id) return;
    move(e);
    if (stroke?.points) {
      const [a, b] = stroke.points;
      if (stroke.kind !== "rect" || (a.x !== b.x && a.y !== b.y)) onstroke?.($state.snapshot(stroke));
    }
    stop();
  }
  function stop() {
    dragging = undefined;
    stroke = undefined;
  }
</script>

<svelte:window
  onkeydown={keyboard}
  onkeyup={(e) => {
    if (e.code === "Space") space = false;
  }}
  onblur={() => {
    space = false;
    stop();
  }}
/>

<div class="relative flex min-h-0 min-w-0 flex-1 flex-col bg-bg0">
  <div
    class="relative flex min-h-0 flex-1 gap-px overflow-hidden bg-line"
    bind:clientWidth={width}
    bind:clientHeight={height}
  >
    {#each sideBySide ? [false, true] : [false] as second}
      <div
        class="relative min-w-0 flex-1 overflow-hidden bg-[#070809]"
        role="group"
        aria-label={second ? m.ai_after() : m.ai_before()}
        onwheel={wheel}
      >
        <div
          class="absolute top-1/2 left-1/2 isolate touch-none select-none checker"
          style={display}
          class:cursor-crosshair={draw || cropping}
          class:cursor-grab={!draw && !cropping}
          class:active:cursor-grabbing={!draw && !cropping}
          role="application"
          aria-label={m.ai_mask_canvas()}
          data-testid={second ? "ai-candidate-image" : "ai-canvas"}
          onpointerdown={start}
          onpointermove={move}
          onpointerup={finish}
          onlostpointercapture={stop}
          onpointerleave={() => (cursor = undefined)}
        >
          {#if !second || hold}
            <img
              crossorigin="anonymous"
              class="pointer-events-none absolute max-w-none"
              style={rectStyle(natural.parent)}
              src={source}
              draggable="false"
              alt={m.ai_before()}
              onload={(e) => {
                if (!second) loaded(e.currentTarget as HTMLImageElement);
              }}
              onerror={() => (failed = true)}
            />
          {/if}
          {#if candidate && (second || !sideBySide)}
            <div
              class="pointer-events-none absolute inset-0"
              class:opacity-0={hold}
              class:mix-blend-difference={view === "difference"}
              class:checker={view === "slider"}
              style:clip-path={view === "slider" ? `inset(0 0 0 ${divider}%)` : undefined}
            >
              <img
                crossorigin="anonymous"
                src={candidate}
                alt={m.ai_after()}
                class="absolute max-w-none"
                style={rectStyle(natural.child)}
                draggable="false"
                onload={(e) => loaded(e.currentTarget as HTMLImageElement, true)}
                onerror={() => (failed = true)}
              />
            </div>
            {#if view === "slider" && !hold}<span
                class="pointer-events-none absolute inset-y-0 w-px bg-white shadow"
                style:left={divider + "%"}
              ></span>{/if}
          {/if}
          {#if overlay && !hold && (!sideBySide || second)}
            <canvas
              class="pointer-events-none absolute opacity-55"
              style={rectStyle(natural.parent)}
              width={Math.max(1, Math.round(parent.width * bitmapScale))}
              height={Math.max(1, Math.round(parent.height * bitmapScale))}
              bind:this={canvas}
              aria-hidden="true"
            ></canvas>
          {/if}
          {#if crop && view === "edit" && ready}
            <div class="pointer-events-none absolute inset-0 overflow-hidden">
              <span class="crop-shade absolute" style={rectStyle(crop)}></span>
            </div>
            <div
              data-testid="crop-frame"
              class="absolute outline-1 -outline-offset-1 outline-white"
              class:cursor-move={cropping}
              style={rectStyle(crop)}
            >
              {#each [1, 2] as n}
                <i
                  class="pointer-events-none absolute inset-y-0 border-l border-white/40"
                  style:left={(n * 100) / 3 + "%"}
                ></i>
                <i
                  class="pointer-events-none absolute inset-x-0 border-t border-white/40"
                  style:top={(n * 100) / 3 + "%"}
                ></i>
              {/each}
              {#each corners as corner}
                <i data-corner={corner} class="crop-handle" class:pointer-events-none={!cropping}></i>
              {/each}
            </div>
          {/if}
          {#if draw && cursor && (tool === "brush" || tool === "erase")}
            <span
              class="pointer-events-none absolute -translate-x-1/2 -translate-y-1/2 rounded-full border border-white shadow-[0_0_0_1px_black]"
              style:left={cursor.x * 100 + "%"}
              style:top={cursor.y * 100 + "%"}
              style:width={brush * realScale + "px"}
              style:height={brush * realScale + "px"}
            ></span>
          {/if}
        </div>
        {#if sideBySide}<span
            class="pointer-events-none absolute top-3 left-3 rounded-sm bg-black/65 px-2 py-1 text-xs text-white"
          >
            {second && !hold ? m.ai_after() : m.ai_before()}
          </span>{/if}
      </div>
    {/each}
    {#if failed}<p class="absolute inset-0 grid place-items-center bg-bg0 p-4 text-center text-warn" role="alert">
        {m.ai_cannot_load()}
      </p>{/if}
  </div>
  <div
    class="ai-form flex min-h-10 shrink-0 flex-wrap items-center gap-1 border-t border-line bg-bg1 px-3 py-1 text-2xs text-fg3"
  >
    <Button
      aria-label={m.ai_zoom_out()}
      size="icon-sm"
      variant="ghost"
      disabled={zoom.scale <= 1}
      onclick={() => scaleBy(1 / 1.25)}
    >
      <ZoomOut />
    </Button>
    <button
      class="min-w-12 rounded-sm py-1 tabular-nums hover:text-fg"
      title={m.ai_zoom_100()}
      onclick={() => scaleBy(1 / realScale)}
    >
      {Math.round(realScale * 100)}%
    </button>
    <Button
      aria-label={m.ai_zoom_in()}
      size="icon-sm"
      variant="ghost"
      disabled={zoom.scale >= 8}
      onclick={() => scaleBy(1.25)}
    >
      <ZoomIn />
    </Button>
    <Button
      aria-label={m.ai_zoom_reset()}
      title={m.ai_zoom_reset()}
      size="icon-sm"
      variant="ghost"
      onclick={() => (pan = RESET)}
    >
      <Maximize />
    </Button>
    {#if view === "slider"}
      <span>{m.ai_before()}</span><input
        class="mx-2 min-w-24 flex-1"
        type="range"
        min="0"
        max="100"
        bind:value={divider}
        aria-label={m.ai_slider()}
      /><span>{m.ai_after()}</span>
    {:else if view === "edit"}<span class="ml-2 truncate">{m.ai_zoom_hint()}</span>{/if}
    {#if sourceReady}<span class="ml-auto tabular-nums">
        {parent.width} × {parent.height}{#if child && (child.width !== parent.width || child.height !== parent.height)}
          → {child.width} × {child.height}{/if}
      </span>{/if}
  </div>
</div>

<style>
  .checker {
    background-color: #16181c;
    background-image: conic-gradient(#212329 25%, transparent 0 50%, #212329 0 75%, transparent 0);
    background-size: 18px 18px;
  }
  .crop-shade {
    box-shadow: 0 0 0 100vmax #050608a8;
  }
  .crop-handle {
    position: absolute;
    width: 17px;
    height: 17px;
    filter: drop-shadow(0 1px 2px #0009);
    border-color: white;
  }
  [data-corner^="n"] {
    top: 0;
    border-top-width: 3px;
  }
  [data-corner^="s"] {
    bottom: 0;
    border-bottom-width: 3px;
  }
  [data-corner$="w"] {
    left: 0;
    border-left-width: 3px;
  }
  [data-corner$="e"] {
    right: 0;
    border-right-width: 3px;
  }
  [data-corner="se"],
  [data-corner="nw"] {
    cursor: nwse-resize;
  }
  [data-corner="sw"],
  [data-corner="ne"] {
    cursor: nesw-resize;
  }
</style>
