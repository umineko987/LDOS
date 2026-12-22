<script lang="ts">
  import { onMount, untrack } from "svelte";
  import { useQueryClient } from "@tanstack/svelte-query";
  import Check from "@lucide/svelte/icons/check";
  import X from "@lucide/svelte/icons/x";
  import RotateCcw from "@lucide/svelte/icons/rotate-ccw";
  import ChevronLeft from "@lucide/svelte/icons/chevron-left";
  import ChevronRight from "@lucide/svelte/icons/chevron-right";
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import { data } from "#lib/api/client.ts";
  import { datasetKeys } from "#lib/api/queries/datasets.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { useAssistant, type EditorContext } from "./state.svelte.ts";
  import { media, money, type Version, type Schema } from "./model.ts";
  import { note, errorMessage } from "./labels.ts";
  import { bulkSelection, eligible, type View } from "./mask.ts";
  import ImageStage from "./image-stage.svelte";
  let { context, onedit }: { context: EditorContext; onedit: (v:Version) => void } = $props();
  const assistant = useAssistant();
  const api = assistant.api;
  const client = useQueryClient();
  const dataset_id = untrack(() => context.scope.dataset_id);
  const path = {dataset_id};
  const labels = {all:m.ai_all,candidate:m.ai_review_queue,risk:m.ai_risk,accepted:m.ai_accepted,rejected:m.ai_rejected};
  type Filter = keyof typeof labels;
  type Decision = Schema["AIVersionDecision"]["action"];
  let filter = $state<Filter>("all");
  let onlyRun = $state(untrack(() => !!context.run));
  let items = $state.raw<Version[]>([]);
  let versions = $state.raw<Schema["AIImageVersions"]>();
  let attempt = $state.raw<Schema["AIAttempt"]>();
  let id = $state("");
  let selected = $state.raw<string[]>([]);
  let busy = $state(false);
  let error = $state("");
  let notice = $state("");
  let ready = $state(false);
  let ack = $state(false);
  let hold = $state(false);
  let overlay = $state(false);
  let view = $state<View>("compare");
  let confirmMany = $state(false);
  let tick = 0;
  let timer:ReturnType<typeof setTimeout> | undefined;
  const rows = $derived(items.filter(v => filter === "all" || v.state === filter));
  const index = $derived(Math.max(0,rows.findIndex(v => v.id === id)));
  const item = $derived(rows[index]);
  const choices = $derived(bulkSelection(items,selected));
  const modes = [["compare",m.ai_compare],["slider",m.ai_slider],["difference",m.ai_difference]] as const;
  const selectedAssets = $derived(new Set(choices.map(v => v.asset_id)));
  function choose(value:string) {
    if (id !== value) ready = false;
    id = value;
    ack = false;
    hold = false;
    confirmMany = false;
    notice = error = "";
  }
  function next(delta:number) {
    if (!busy && rows[index+delta]) choose(rows[index+delta].id);
  }
  function toggle(v:Version) {
    confirmMany = false;
    selected = selected.includes(v.id) ? selected.filter(key => key !== v.id) : [...selected,v.id];
  }
  async function refresh() {
    const own = ++tick;
    try {
      const reply = await data(api.client.GET("/api/v1/datasets/{dataset_id}/image-versions", {
        params:{path,query:{run_id:onlyRun ? context.run?.id : undefined}},
      }));
      if (own !== tick) return;
      const before = item;
      items = reply.items;
      selected = bulkSelection(items,selected).map(v => v.id);
      if (before?.id !== item?.id || before?.revision !== item?.revision || before?.state !== item?.state) choose(item?.id ?? "");
    } catch (e) { error = errorMessage(e); }
  }
  onMount(() => { void refresh(); return () => {tick++; clearTimeout(timer);}; });
  useEvent("dataset.updated", event => {
    if (event.dataset_id !== dataset_id || !event.reason?.startsWith("image_") || timer || busy) return;
    timer = setTimeout(() => { timer=undefined; void refresh(); },400);
  });
  $effect(() => {
    const v = item;
    versions = undefined;
    attempt = undefined;
    if (!v) return;
    const controller = new AbortController();
    const signal = controller.signal;
    void data(api.client.GET("/api/v1/datasets/{dataset_id}/image-versions", {params:{path,query:{asset_id:v.asset_id}},signal}))
      .then(result => {if(!signal.aborted) versions = result;}).catch(e => {if(!signal.aborted) error = errorMessage(e);});
    void data(api.client.GET("/api/v1/agent/runs/{run_id}", {params:{path:{run_id:v.run_id}},signal}))
      .then(result => {if(!signal.aborted) attempt = result.attempts.find(x => x.id === v.attempt_id);}).catch(e => {if(!signal.aborted) error = errorMessage(e);});
    return () => controller.abort();
  });
  async function decide(action:Decision, list:Version[], restoreId?:string) {
    if (busy || !list.length) return;
    const original = item;
    busy = true;
    error = notice = "";
    try {
      await data(api.client.POST("/api/v1/datasets/{dataset_id}/image-versions", {params:{path},body:{action,items:list.map(v => ({
        asset_id:v.asset_id,revision:v.revision,version_id:restoreId ?? v.id,
        acknowledge_risk:action === "adopt" && list.length===1 && v.state === "risk" && ack,
      }))}}));
      await client.invalidateQueries({queryKey:datasetKeys.dataset(dataset_id)});
      selected = [];
      ack = confirmMany = false;
      await refresh();
      if (original.id === item?.id && action !== "reject") notice = m.ai_adopted();
    } catch(e) { error = errorMessage(e); }
    finally { busy = false; }
  }
  function keyboard(e:KeyboardEvent) {
    if (e.target instanceof HTMLElement && e.target.closest("input,select,textarea,[contenteditable]")) return;
    if (e.key === "ArrowLeft" || e.key === "ArrowRight") {e.preventDefault();next(e.key === "ArrowLeft" ? -1 : 1);}
    if (e.code === "Space" && !(e.target instanceof HTMLButtonElement)) { e.preventDefault(); hold = true; }
  }
</script>

<svelte:window onkeydown={keyboard} onkeyup={e => { if(e.code === "Space") hold=false; }} onblur={() => hold=false} />
<div class="ai-form grid min-h-0 flex-1 grid-cols-[clamp(172px,17vw,248px)_minmax(0,1fr)_clamp(280px,23vw,356px)] text-xs">
  <section class="flex min-h-0 min-w-0 flex-col border-r border-line bg-bg1">
    <div class="grid gap-2 p-3">
      <div class="flex items-center gap-1">
        <select aria-label={m.ai_filter()} value={filter} onchange={e => {filter=e.currentTarget.value as Filter; choose(rows[0]?.id ?? "");}} data-testid="ai-queue-filter">
          {#each Object.entries(labels) as [name,label]}
            <option value={name}>{label()} · {name === "all" ? items.length : items.filter(v => v.state === name).length}</option>
          {/each}
        </select>
        <Button size="icon" variant="ghost" aria-label={m.ai_refresh()} disabled={busy} onclick={() => refresh()}><RefreshCw /></Button>
      </div>
      {#if context.run}<label><input type="checkbox" bind:checked={onlyRun} onchange={() => {selected=[];void refresh();}} />{m.ai_only_run()}</label>{/if}
    </div>
    <div class="min-h-0 flex-1 overflow-auto border-y border-line p-1.5">
      {#each rows as v, i (v.id)}
        <div class="flex min-w-0 items-center gap-1.5 rounded-md p-1.5 hover:bg-bg2" class:bg-bg3={index===i}>
          <input type="checkbox" aria-label={m.ai_select_image({name:i+1})} checked={selected.includes(v.id)}
            disabled={busy || !eligible(v) || v.state !== "candidate" || selectedAssets.has(v.asset_id) && !selected.includes(v.id)} onchange={() => toggle(v)} />
          <button type="button" class="flex min-w-0 flex-1 items-center gap-2 text-left" aria-pressed={index===i} onclick={() => {if(index!==i) choose(v.id);}} data-testid="review-item" data-state={v.state}>
            <img crossorigin="anonymous" loading="lazy" src={media(api,dataset_id,v.asset_id,true,v.id)} alt="" class="size-12 shrink-0 rounded-sm bg-bg0 object-contain" />
            <span class="min-w-0">
              <span class="block truncate text-xs" class:text-warn={v.state === "risk"}>{v.current ? m.ai_current() : labels[v.state]()}</span>
              <span class="mt-1 block truncate font-mono text-2xs text-fg3">{v.asset_id.slice(0,8)} · {i+1}</span>
            </span>
          </button>
        </div>
      {:else}<p class="p-2 text-fg3">{m.ai_review_empty()}</p>{/each}
    </div>
    <div class="grid gap-2 p-3">
      <p class="text-2xs leading-relaxed text-fg3">{m.ai_bulk_hint()}</p>
      {#if choices.length>0}
        {#if confirmMany}<p class="text-2xs leading-relaxed text-warn">{m.ai_adoption_note()}</p><Button onclick={() => confirmMany=false}>{m.common_cancel()}</Button>{/if}
        <Button disabled={busy} variant={confirmMany ? "primary" : "default"} onclick={() => { if(confirmMany) void decide("adopt", choices); else confirmMany=true; }} data-testid="review-bulk">{m.ai_bulk({count:choices.length})}</Button>
      {/if}
      {#if context.run}<Button onclick={() => assistant.present(context.run!)} data-testid="review-return">{m.ai_review_action()}</Button>{/if}
    </div>
  </section>
{#if item}
    {@const v = item}
    {@const info = v.detail}
    {@const quality = info.quality}
    {@const problem = v.state === "risk"}
    <section class="flex min-h-0 min-w-0 flex-col">
      <div class="flex min-h-11 flex-wrap items-center gap-1 border-b border-line bg-bg1 px-2 py-1">
        {#each modes as [key,label]}
          <Button size="sm" variant={view===key ? "secondary" : "ghost"} aria-pressed={view===key} onclick={() => view=key} data-testid={"review-"+key}>{label()}</Button>
        {/each}
        {#if info.selection?.strokes?.length}<label class="mx-1 text-fg2"><input type="checkbox" bind:checked={overlay} />{m.ai_mask_overlay()}</label>{/if}
        <Button size="sm" class="ml-auto" onpointerdown={e => {hold=true; (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);}} onlostpointercapture={() => hold=false}
          onkeydown={e => { if(e.code === "Space") hold=true; }} onkeyup={() => hold=false} onblur={() => hold=false}>{m.ai_hold()}</Button>
      </div>
      {#key v.id + ":" + v.revision}
        <ImageStage source={media(api,dataset_id,v.asset_id,false,v.parent_id || "original")} candidate={media(api,dataset_id,v.asset_id,false,v.id)}
          mask={info.selection} {overlay} {view} {hold} onready={value => ready=value} />
      {/key}
      <div class="flex h-11 shrink-0 items-center justify-center gap-3 border-t border-line bg-bg1">
        <Button variant="ghost" size="icon" aria-label={m.ai_previous()} disabled={index===0 || busy} onclick={() => next(-1)}><ChevronLeft /></Button>
        <span class="tabular-nums text-fg2">{index+1} / {rows.length}</span>
        <Button variant="ghost" size="icon" aria-label={m.ai_next()} disabled={index+1===rows.length || busy} onclick={() => next(1)}><ChevronRight /></Button>
      </div>
    </section>
    <section class="flex min-h-0 min-w-0 flex-col border-l border-line bg-bg1">
      <div class="min-h-0 flex-1 space-y-4 overflow-y-auto p-4 text-fg2">
        <div class="space-y-1">
          <p class="flex items-center justify-between gap-2 font-medium text-fg"><span>{m.ai_private()}</span><span class:text-warn={problem} class:text-ok={v.current}>{v.current ? m.ai_current() : labels[v.state]()}</span></p>
          <p class="text-2xs break-all text-fg3">{v.asset_id}</p>
          <p class="text-2xs text-fg3">{v.width} × {v.height} · PNG · {new Date(v.created_at*1000).toLocaleString()}</p>
        </div>
        <div class="space-y-2 border-t border-line pt-3">
          <h3 class="font-medium text-fg">{m.ai_qa()}</h3>
          {#if quality.outside_verified}<p class="flex gap-1.5 text-ok" data-testid="review-verified"><Check class="size-3.5 shrink-0" />{m.ai_verify()}</p>{/if}
          {#each quality.warnings ?? [] as warning}<p class="leading-relaxed text-warn">{note(warning)}</p>{/each}
          {#if info.vision_pending}<p class="text-warn">{m.ai_inspect_pending()}</p>{/if}
          {#if info.vision}
            <div class="grid gap-1 border-l-2 border-line2 pl-2">
              <h4>{m.ai_qa_model()}</h4>
              {#each [["residual",m.ai_residual()],["redrawn",m.ai_redrawn()],["seam",m.ai_seam()],["subject_changed",m.ai_subject_changed()]] as [name,label]}
                {#if info.vision[name] === true}<p class="text-warn">{label}</p>{/if}
              {/each}
              <p class="break-words">{String(info.vision.reason ?? "")}</p>
            </div>
          {/if}
          <div class="flex justify-between gap-3"><span>{m.ai_changed_pixels()}</span><span class="tabular-nums">{quality.changed_pixels.toLocaleString()}</span></div>
          <div class="flex justify-between gap-3"><span>{m.ai_boundary()}</span><span class="tabular-nums">{quality.mean_boundary_change.toFixed(2)}</span></div>
        </div>
        <div class="space-y-1 border-t border-line pt-3 leading-relaxed">
          <p class="font-medium break-all text-fg">{info.provider.name} · {info.provider.model}</p>
          <p class="text-2xs break-all text-fg3">{info.provider.protocol} · {info.provider.endpoint}</p>
          <p>{m.ai_estimated()} · {money(info.provider.unit_price,info.provider.currency)}</p>
          {#if attempt}<p>{m.ai_elapsed()} · {Math.round((attempt.updated_at-attempt.created_at)*1000)} ms</p>{/if}
          <p>{m.ai_retry_count()} · {info.retries ?? 0}</p>
          <p class="break-words whitespace-pre-wrap">{info.prompt}</p>
          {#each [[m.ai_requested(),info.requested],[m.ai_sent(),info.sent],[m.ai_received(),info.received]] as [label,params]}
            <details class="ai-disclosure"><summary>{label}</summary><pre class="ai-code">{JSON.stringify(params,null,2)}</pre></details>
          {/each}
        </div>
        {#if versions?.history.length}
          <details class="ai-disclosure border-t border-line"><summary>{m.ai_version_history()} · {versions.history.length}</summary>
            {#each versions.history as h (h.revision)}
              <div class="flex items-center gap-2 border-b border-line py-1">
                <img crossorigin="anonymous" loading="lazy" src={media(api,dataset_id,v.asset_id,true,h.version_id||"original")} alt="" class="size-9 object-contain" />
                <span class="flex-1 text-2xs text-fg3">v{h.revision} · {new Date(h.created_at*1000).toLocaleString()}</span>
                {#if v.current_id !== h.version_id}<Button size="xs" disabled={busy} onclick={() => decide("restore",[v],h.version_id)}>{m.ai_restore()}</Button>{/if}
              </div>
            {/each}
          </details>
        {/if}
      </div>
      <div class="space-y-2 border-t border-line p-3">
        {#if error}<p class="text-danger" role="alert">{error}</p>{:else if notice}<p class="text-ok" role="status">{notice}</p>{/if}
        <p class="text-2xs leading-relaxed text-fg3">{m.ai_private_hint()} {m.ai_adoption_note()}</p>
        {#if (problem || v.state === "candidate") && !eligible(v) && !info.vision_pending}<p class="text-warn">{m.ai_risk_stale()}</p>{/if}
        {#if problem && eligible(v)}<label class="leading-relaxed text-warn"><input type="checkbox" disabled={!ready} bind:checked={ack} data-testid="review-ack" />{m.ai_ack()}</label>{/if}
        <div class="flex flex-wrap gap-2">
          {#if problem || v.state === "candidate"}
            <Button variant="primary" data-testid="review-adopt" disabled={busy || !ready || !eligible(v) || problem && !ack} onclick={() => decide("adopt",[v])}><Check />{m.ai_adopt()}</Button>
            <Button data-testid="review-reject" disabled={busy} onclick={() => decide("reject",[v])}><X />{m.ai_reject()}</Button>
          {:else if v.state === "accepted" && !v.current}
            <Button disabled={busy || !ready} onclick={() => decide("restore",[v])} data-testid="review-restore">{m.ai_restore()}</Button>
          {/if}
          <Button variant="ghost" disabled={busy} onclick={() => onedit(v)}>{m.ai_reedit()}</Button>
          {#if v.revision>0}
            <Button disabled={busy} onclick={() => decide("undo",[v])} data-testid="review-undo"><RotateCcw />{m.ai_undo()}</Button>
          {/if}
          {#if v.current_id}<Button variant="ghost" disabled={busy} onclick={() => decide("restore",[v],"")}>{m.ai_restore_source()}</Button>{/if}
        </div>
      </div>
    </section>
  {:else}
    <div class="col-span-2 grid place-items-center text-fg3">{error || m.ai_no_versions()}</div>
  {/if}
</div>
