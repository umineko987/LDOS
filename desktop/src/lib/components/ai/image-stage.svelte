<script lang="ts">
  import ZoomIn from "@lucide/svelte/icons/zoom-in";
  import ZoomOut from "@lucide/svelte/icons/zoom-out";
  import Maximize from "@lucide/svelte/icons/maximize-2";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { clampPan, dragPan, RESET, wheelZoom, type PanState, type Size } from "#lib/components/viewer/viewer-model.ts";
  import { paint, point, type Stroke, type Tool, type View } from "./mask.ts";
  import type { Mask } from "./model.ts";
  let { source, candidate, mask, tool = "pan", brush = 36, view = "edit", overlay = true, hold = false,
        onstroke, onready, crop }: {
    source: string; candidate?: string; mask?: Mask; tool?: Tool; brush?: number; view?: View; overlay?: boolean;
    hold?: boolean; onstroke?: (stroke:Stroke) => void; onready?: (ready:boolean) => void;
    crop?: { x:number; y:number; width:number; height:number };
  } = $props();
  let width = $state(1);
  let height = $state(1);
  let natural = $state<Size>({width:1,height:1});
  let sourceReady = $state(false);
  let candidateReady = $state(false);
  let failed = $state(false);
  let pan = $state.raw<PanState>(RESET);
  let space = $state(false);
  let stroke = $state<Stroke>();
  let dragging: {x:number;y:number;pan:PanState;id:number} | undefined;
  let divider = $state(50);
  let canvas = $state<HTMLCanvasElement>();
  let cursor = $state<{x:number;y:number}>();
  const sideBySide = $derived(view === "compare");
  const viewport = $derived({width:Math.max(1,sideBySide ? (width-1)/2 : width),height:Math.max(height,1)});
  const zoom = $derived(clampPan(pan,natural,viewport));
  const fit = $derived(Math.min(viewport.width/natural.width,viewport.height/natural.height));
  const realScale = $derived(fit*zoom.scale);
  const draw = $derived(tool !== "pan" && view === "edit" && !space && !!onstroke);
  const display = $derived(`width:${natural.width*realScale}px;height:${natural.height*realScale}px;transform:translate(calc(-50% + ${zoom.x}px),calc(-50% + ${zoom.y}px))`);
  const bitmapScale = $derived(Math.min(1,3072/Math.max(natural.width,natural.height)));
  const ready = $derived(!failed && sourceReady && (!candidate || candidateReady));
  $effect(() => { onready?.(ready); });
  $effect(() => {
    if (!canvas || !sourceReady || !overlay) return;
    void bitmapScale;
    void natural;
    const drawing = $state.snapshot([...(mask?.strokes ?? []), ...(stroke ? [stroke] : [])]);
    const layer = canvas;
    const frame = requestAnimationFrame(() => paint(layer,drawing));
    return () => cancelAnimationFrame(frame);
  });
  function loaded(el: HTMLImageElement) {
    natural = {width:el.naturalWidth,height:el.naturalHeight};
    sourceReady = true;
  }
  function keyboard(e: KeyboardEvent) {
    if (e.code !== "Space" || e.target instanceof HTMLElement && e.target.closest("input,textarea,button,select,[contenteditable]")) return;
    e.preventDefault();
    space = view === "edit";
  }
  function wheel(e: WheelEvent & {currentTarget: HTMLElement}) {
    e.preventDefault();
    const box = e.currentTarget.getBoundingClientRect();
    pan = wheelZoom(zoom, e.deltaY, { x:e.clientX-box.left-box.width/2,y:e.clientY-box.top-box.height/2 },natural,viewport);
  }
  function scaleBy(factor: number) { pan = clampPan({...zoom,scale:zoom.scale*factor},natural,viewport); }
  type Pointer = PointerEvent & {currentTarget:HTMLElement};
  function start(e: Pointer) {
    if (!ready || e.button > 1 || dragging) return;
    const xy = point(e.clientX,e.clientY,e.currentTarget.getBoundingClientRect());
    e.currentTarget.setPointerCapture(e.pointerId);
    dragging = {x:e.clientX,y:e.clientY,pan:zoom,id:e.pointerId};
    if (e.button === 1 || !draw || tool === "pan") return;
    if (tool === "rect") stroke = {kind:"rect",points:[xy,xy]};
    else stroke = {kind:tool,points:[xy],radius:Math.min(.5,brush/(2*Math.min(natural.width,natural.height)))};
  }
  function move(e: Pointer) {
    const box = e.currentTarget.getBoundingClientRect();
    cursor = point(e.clientX,e.clientY,box);
    if (dragging?.id !== e.pointerId) return;
    if (!stroke) pan = dragPan(dragging.pan,e.clientX-dragging.x,e.clientY-dragging.y,natural,viewport);
    else if (stroke.points) {
      const last = stroke.points.at(-1)!;
      if (stroke.kind === "rect") stroke.points[1] = cursor;
      else if ((Math.abs(cursor.x-last.x)+Math.abs(cursor.y-last.y))>.0002 && stroke.points.length < 8192) stroke.points.push(cursor);
    }
  }
  function finish(e: Pointer) {
    if (e.pointerId !== dragging?.id) return;
    move(e);
    if (stroke?.points) {
      const [a,b] = stroke.points;
      if (stroke.kind !== "rect" || a.x !== b.x && a.y !== b.y) onstroke?.($state.snapshot(stroke));
    }
    stop();
  }
  function stop() { dragging = undefined; stroke = undefined; }
</script>
<svelte:window onkeydown={keyboard} onkeyup={e => { if(e.code === "Space") space = false; }} onblur={() => {space=false; stop();}} />

<div class="relative flex min-h-0 min-w-0 flex-1 flex-col bg-bg0">
  <div class="relative flex min-h-0 flex-1 gap-px overflow-hidden bg-line" bind:clientWidth={width} bind:clientHeight={height}>
    {#each sideBySide ? [false,true] : [false] as second}
      <div class="relative min-w-0 flex-1 overflow-hidden bg-[#070809]" role="group" aria-label={second ? m.ai_after() : m.ai_before()} onwheel={wheel}>
        <div class="absolute top-1/2 left-1/2 isolate touch-none select-none checker" style={display}
          class:cursor-crosshair={draw} class:cursor-grab={!draw} class:active:cursor-grabbing={!draw}
          role="application" aria-label={m.ai_mask_canvas()} data-testid={second ? "ai-candidate-image" : "ai-canvas"}
          onpointerdown={start} onpointermove={move} onpointerup={finish} onlostpointercapture={stop}
          onpointerleave={() => cursor = undefined}>
          {#if !second}
            <img crossorigin="anonymous" class="pointer-events-none absolute inset-0 size-full" src={source} draggable="false" alt={m.ai_before()} onload={e => loaded(e.currentTarget as HTMLImageElement)} onerror={() => failed=true} />
          {/if}
          {#if candidate && (second || !sideBySide)}
            {#if second && hold}<img crossorigin="anonymous" src={source} alt="" class="pointer-events-none absolute inset-0 size-full" />{/if}
            <img crossorigin="anonymous" src={candidate} alt={m.ai_after()} class="pointer-events-none absolute inset-0 size-full" class:opacity-0={hold}
              class:mix-blend-difference={view === "difference"} style:clip-path={view === "slider" ? `inset(0 0 0 ${divider}%)` : undefined}
              draggable="false" onload={() => candidateReady=true} onerror={() => failed=true} />
            {#if view === "slider" && !hold}<span class="pointer-events-none absolute inset-y-0 w-px bg-white shadow" style:left={divider+"%"}></span>{/if}
          {/if}
          {#if overlay && !hold && (!sideBySide || second)}
            <canvas class="pointer-events-none absolute inset-0 size-full opacity-55" width={Math.max(1,Math.round(natural.width*bitmapScale))}
              height={Math.max(1,Math.round(natural.height*bitmapScale))} bind:this={canvas} aria-hidden="true"></canvas>
          {/if}
          {#if crop && view === "edit"}
            <span class="pointer-events-none absolute border-2 border-dashed border-white" style:left={crop.x+"%"} style:top={crop.y+"%"} style:width={crop.width+"%"} style:height={crop.height+"%"}></span>
          {/if}
          {#if draw && cursor && (tool === "brush" || tool === "erase")}
            <span class="pointer-events-none absolute -translate-x-1/2 -translate-y-1/2 rounded-full border border-white shadow-[0_0_0_1px_black]"
              style:left={cursor.x*100+"%"} style:top={cursor.y*100+"%"} style:width={brush*realScale+"px"} style:height={brush*realScale+"px"}></span>
          {/if}
        </div>
        {#if sideBySide}<span class="pointer-events-none absolute top-3 left-3 rounded-sm bg-black/65 px-2 py-1 text-xs text-white">{second && !hold ? m.ai_after() : m.ai_before()}</span>{/if}
      </div>
    {/each}
    {#if failed}<p class="absolute inset-0 grid place-items-center bg-bg0 p-4 text-center text-warn" role="alert">{m.ai_cannot_load()}</p>{/if}
  </div>
  <div class="ai-form flex min-h-10 shrink-0 flex-wrap items-center gap-1 border-t border-line bg-bg1 px-3 py-1 text-2xs text-fg3">
    <Button aria-label={m.ai_zoom_out()} size="icon-sm" variant="ghost" disabled={zoom.scale<=1} onclick={() => scaleBy(1/1.25)}><ZoomOut /></Button>
    <button class="min-w-12 rounded-sm py-1 tabular-nums hover:text-fg" title={m.ai_zoom_100()} onclick={() => scaleBy(1/realScale)}>{Math.round(realScale*100)}%</button>
    <Button aria-label={m.ai_zoom_in()} size="icon-sm" variant="ghost" disabled={zoom.scale>=8} onclick={() => scaleBy(1.25)}><ZoomIn /></Button>
    <Button aria-label={m.ai_zoom_reset()} title={m.ai_zoom_reset()} size="icon-sm" variant="ghost" onclick={() => pan=RESET}><Maximize /></Button>
    {#if view === "slider"}
      <span>{m.ai_before()}</span><input class="mx-2 min-w-24 flex-1" type="range" min="0" max="100" bind:value={divider} aria-label={m.ai_slider()} /><span>{m.ai_after()}</span>
    {:else if view === "edit"}<span class="ml-2 truncate">{m.ai_zoom_hint()}</span>{/if}
    {#if sourceReady}<span class="ml-auto tabular-nums">{natural.width} × {natural.height}</span>{/if}
  </div>
</div>

<style>
  .checker { background-color: #16181c; background-image: conic-gradient(#212329 25%,transparent 0 50%,#212329 0 75%,transparent 0); background-size: 18px 18px; }
</style>
