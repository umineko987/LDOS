<script lang="ts">
  import Brush from "@lucide/svelte/icons/brush";
  import Eraser from "@lucide/svelte/icons/eraser";
  import Hand from "@lucide/svelte/icons/hand";
  import RectangleHorizontal from "@lucide/svelte/icons/rectangle-horizontal";
  import Undo from "@lucide/svelte/icons/undo-2";
  import Contrast from "@lucide/svelte/icons/contrast";
  import Trash from "@lucide/svelte/icons/trash-2";
  import Copy from "@lucide/svelte/icons/copy";
  import ImagePlus from "@lucide/svelte/icons/image-plus";
  import { onMount, untrack } from "svelte";
  import { resolve } from "$app/paths";
  import { data } from "#lib/api/client.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { act, budget, complete, media, parseParameters, supports, maskNames, type Edit, type Mask, type Provider, type Run, type Schema, type Step, type Version } from "./model.ts";
  import { errorMessage, note, photoCount } from "./labels.ts";
  import { autoMasks, regionStroke, type Tool, type Stroke } from "./mask.ts";
  import { useAssistant, type EditorContext } from "./state.svelte.ts";
  import ImageStage from "./image-stage.svelte";
  import Budget from "./budget.svelte";
  import Parameters from "./parameters.svelte";
  import Presets from "./presets.svelte";

  let { context, version, active }: { context: EditorContext; version?: Version; active: boolean } = $props();
  const assistant = useAssistant();
  const api = assistant.api;
  const { scope, run } = untrack(() => context);
  const picked = untrack(() => version);
  const dataset_id = scope.dataset_id;
  const step = run?.steps[run.index];
  const configure = run && !complete(run) && step?.edit ? run : undefined;
  const detection = run?.steps.findLast(s => s.locations);
  const start = step?.single ?? step?.edit ?? run?.edit;
  const detected = autoMasks(detection?.locations);
  const remaining = step?.assets?.slice(step.cursor).map(v => v.asset_id);
  const limitedTo = step?.cursor && remaining?.length ? remaining : detection?.assets?.map(v => v.asset_id) ?? (scope.asset_ids?.length ? scope.asset_ids : scope.viewing_id ? [scope.viewing_id] : []);
  const limited = limitedTo.length > 0;
  const isLocate = step?.tool === "image_locate";
  const sourceMasks = start?.selections ?? (picked?.detail.selection?.strokes?.length ? {[picked.asset_id]:picked.detail.selection} : detected);
  const initial = start?.mode === "whole" ? "whole" : isLocate ? "scan" : "local";
  const regionLabels = {watermark:m.ai_watermark,signature:m.ai_signature,scene:m.ai_scene,speech:m.ai_speech,uncertain:m.ai_uncertain};
  const tools = [
    ["rect",RectangleHorizontal,m.ai_draw_rect], ["brush",Brush,m.ai_draw_brush], ["erase",Eraser,m.ai_draw_erase], ["pan",Hand,m.ai_draw_pan],
  ] as const;
  type Member = Schema["DatasetMemberResponse"];
  type Mode = "local"|"whole"|"scan";
  let members = $state.raw<Member[]>([]);
  let cursor = $state<string|null>(null);
  let loading = $state(false);
  let submitting = $state(false);
  let profiles = $state.raw<Provider[]>([]);
  let catalog = $state.raw<Schema["AIModel"][]>([]);
  let error = $state("");
  let notice = $state("");
  let query = $state("");
  let preview = $state.raw<Step>();
  let showScope = $state(limited);
  let mode = $state<Mode>(initial);
  let vision = $state(start?.vision_id ?? "");
  let provider = $state(start?.provider_id ?? picked?.detail.provider.id ?? "");
  let instruction = $state(start?.prompt || picked?.detail.prompt || m.ai_watermark_prompt());
  let raw = $state(JSON.stringify(start?.parameters ?? picked?.detail.requested ?? {},null,2));
  let maskMode = $state<NonNullable<Edit["mask_mode"]>|"">(start?.mask_mode ?? "");
  let sample = $state(start?.sample || 2);
  let check = $state(start?.check ?? false);
  let scanAll = $state(start?.all ?? false);
  let onlyDetect = $state(isLocate ?? false);
  let limits = $state({...run?.budget ?? budget()});
  let tool = $state<Tool>("rect");
  let brush = $state(36);
  let overlay = $state(true);
  let masks = $state.raw<Record<string, Mask>>({...sourceMasks});
  let references = $state.raw<string[]>(start?.references ?? []);
  let selected = $state.raw<string[]>(remaining?.length ? [...remaining] : detection ? limitedTo.filter(key => !!sourceMasks[key]) : [...limitedTo]);
  let id = $state(untrack(() => selected[0] ?? limitedTo[0] ?? ""));
  let ready = $state(false);
  const memberMap = $derived(new Map(members.map(v => [v.asset_id,v])));
  const selectedSet = $derived(new Set(selected));
  const allowed = new Set(limitedTo);
  const visible = $derived(members.filter(v => (!showScope || allowed.has(v.asset_id)) && v.name.toLowerCase().includes(query.toLowerCase())));
  const current = $derived(memberMap.get(id));
  const mask = $derived(masks[id] ?? {strokes:[],feather:2});
  const profile = $derived(profiles.find(p => p.id === provider));
  const model = $derived(catalog.find(item => item.id === profile?.preset));
  const regions = $derived(detection?.locations?.[id]);
  const local = $derived(mode === "local");
  const scan = $derived(mode === "scan");
  const scanScope = $derived(scan && !limited && !scope.filter && !selected.length);
  const refLimit = $derived((model?.max_inputs || 16)-1);
  const missing = $derived(local && selected.some(a => !masks[a]?.strokes?.length));
  const canGenerate = $derived(!loading && !submitting && (selected.length || scanScope) && (!scan || vision) &&
    (scan && onlyDetect || provider && instruction.trim() && (!check || vision)) && !missing);
  const crop = $derived.by(() => {
    const g = preview?.preview?.geometry as { width:number;height:number;crop:{Min:{X:number;Y:number};Max:{X:number;Y:number}} } | undefined;
    if (!g?.crop?.Min || !local) return undefined;
    const {Min,Max} = g.crop;
    return {x:Min.X/g.width*100,y:Min.Y/g.height*100,width:(Max.X-Min.X)/g.width*100,height:(Max.Y-Min.Y)/g.height*100};
  });
  const controller = new AbortController();
  const signal = controller.signal;
  async function loadMembers(all = false) {
    do {
      const page = await data(api.client.GET("/api/v1/datasets/{dataset_id}/members", {
        params:{path:{dataset_id},query:{cursor,query:scope.filter || null,limit:200}}, signal,
      }));
      members = [...members,...page.items.filter(v => v.lifecycle_state === "active")];
      cursor = page.next_cursor;
    } while (cursor && (all || [...limitedTo,...references,...selected].some(a => !memberMap.has(a))) && !signal.aborted);
    if (!id) id = members[0]?.asset_id ?? "";
  }
  async function load(more = false) {
    if (loading) return;
    loading = true;
    error = "";
    try {
      if (more) { await loadMembers(); return; }
      const [settings, models] = await Promise.all([
        data(api.client.GET("/api/v1/ai/providers",{signal})), data(api.client.GET("/api/v1/ai/models",{signal})), loadMembers(),
      ]);
      profiles = settings.items;
      catalog = models.items;
      if (!vision) vision = profiles.find(p => p.roles.includes("vision"))?.id ?? "";
      if (!provider) provider = profiles.find(p => p.roles.includes("edit"))?.id ?? "";
      if (start?.selection) masks = Object.fromEntries((limited ? limitedTo : step?.assets?.map(s => s.asset_id) ?? [id]).map(key => [key, start.selection!]));
      if (!selected.length && !detection && !scan && id) selected = [id];
    } catch (e) { if(!signal.aborted) error = errorMessage(e); }
    finally { loading = false; }
  }
  onMount(() => { void load(); return () => controller.abort(); });
  function changed() { preview = undefined; notice = error = ""; }
  function focus(assetId: string) { if (assetId !== id) { changed(); id = assetId; ready = false; } }
  function toggle(assetId:string) {
    changed();
    selected = selectedSet.has(assetId) ? selected.filter(a => a !== assetId) : [...selected,assetId];
  }
  function ref(assetId:string) {
    changed();
    if (!references.includes(assetId)) {
      references = [...references,assetId];
      selected = selected.filter(a => a !== assetId);
    } else references = references.filter(a => a !== assetId);
  }
  function updateMask(strokes:Stroke[],feather=mask.feather) {
    changed();
    masks = {...masks,[id]:{strokes,feather}};
    if (strokes.length && !selectedSet.has(id)) selected = [...selected,id];
    if (references.includes(id)) references = references.filter(a => a !== id);
    overlay = true;
  }
  function add(stroke:Stroke) {updateMask([...mask.strokes,stroke]);}
  function copy() {
    changed();
    masks = {...masks,...Object.fromEntries(selected.map(asset => [asset, mask]))};
    notice = m.ai_copy_result({count:selected.length});
  }
  function changeMode(value:Mode) {
    changed();
    mode = value;
    if (value === "scan" && !limited && !scope.filter) selected = [];
    else if (!selected.length && id) selected = [id];
  }
  function keyboard(e: KeyboardEvent) {
    if (!active || !local || e.target instanceof HTMLElement && e.target.closest("input,textarea,select,[contenteditable]")) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "z" && mask.strokes.length) { e.preventDefault(); updateMask(mask.strokes.slice(0,-1)); }
  }
async function submit(previewOnly=false) {
    if (submitting || loading) return;
    changed();
    submitting = true;
    try {
      const ids = previewOnly ? [id] : configure && step?.cursor ? limitedTo.filter(key => selectedSet.has(key)) : selected;
      if (!ids.length && !scanScope) throw new Error("scope_empty");
      if (local && ids.some(a => !masks[a]?.strokes?.length)) { error = m.ai_missing_mask(); return; }
      const refs = scan && onlyDetect ? [] : references;
      const inputs = Object.fromEntries([...ids,...refs].map(key => {
        const member = memberMap.get(key);
        if (!member || member.image_conflict || member.content_version == null) throw new Error("image_version_changed");
        return [key,{revision:member.image_revision ?? 0,content_version:member.content_version}];
      }));
      const edit: Edit = {
        asset_ids: ids.length ? ids : undefined, inputs: ids.length ? inputs : undefined,
        action: scan ? (onlyDetect ? "locate" : "workflow") : "edit", mode: mode === "whole" ? "whole" : "local",
        prompt: instruction.trim(), provider_id: provider || undefined, vision_id: vision || undefined,
        all: scanAll || !scanScope, check, sample, mask_mode: mode !== "whole" && maskMode || undefined,
        selections: local ? Object.fromEntries(ids.map(a => [a,masks[a]])) : undefined,
        references: refs, parameters: scan && onlyDetect ? {} : parseParameters(raw),
        omit: start?.omit, encoding: start?.encoding,
      };
      if (previewOnly) {
        preview = await data(api.client.POST("/api/v1/datasets/{dataset_id}/image-edits/preview", {
          params: {path:{dataset_id}}, body: { asset_id:id,edit },
        }));
        return;
      }
      let result: Run;
      if (configure) {
        result = await act(api, configure, "configure",{ edit, budget:limits });
      } else {
        result = await data(api.client.POST("/api/v1/datasets/{dataset_id}/image-edits", {
          params:{path:{dataset_id}}, body:{
            scope:{dataset_id, stage:scope.stage || "images", asset_ids: ids.length ? ids : undefined,filter:scope.filter},
            budget: limits, edit, session_id: run?.session_id,
          },
        }));
      }
      assistant.present(result);
    } catch (e) {
      error = e instanceof Error && ["image_version_changed","scope_empty"].includes(e.message) ? note(e.message) : errorMessage(e);
    } finally { submitting = false; }
  }
  function settings() { assistant.editor = null; assistant.close(); }
</script>

<svelte:window onkeydown={keyboard} />
<div class="ai-form grid min-h-0 flex-1 grid-cols-[clamp(175px,17vw,245px)_minmax(0,1fr)_clamp(288px,24vw,365px)] text-xs">
  <section class="flex min-h-0 min-w-0 flex-col border-r border-line bg-bg1">
    <div class="space-y-2 p-3">
      <div class="flex flex-wrap items-center justify-between gap-2"><h3 class="font-medium">{m.ai_edit_queue()}</h3><span class="text-fg3">{selected.length} / {visible.length}</span></div>
      <input type="search" placeholder={m.ai_search()} aria-label={m.ai_search()} bind:value={query} />
      <div class="flex flex-wrap items-center gap-2 text-fg2">
        <button onclick={() => {changed(); selected = [...new Set([...selected,...visible.map(v => v.asset_id).filter(a => !references.includes(a) && (!configure || !limited || allowed.has(a)))])];}} class="hover:underline" data-testid="ai-select-all">{m.ai_select_all()}</button>
        <button onclick={() => {changed();selected=[];}} class="hover:underline">{m.ai_clear_selection()}</button>
        {#if limited}<label><input type="checkbox" bind:checked={showScope} />{m.ai_context()}</label>{/if}
      </div>
    </div>
    <div class="min-h-0 flex-1 overflow-auto border-t border-line p-1.5">
      {#each visible as asset (asset.asset_id)}
        {@const key = asset.asset_id}
        {@const reference = references.includes(key)}
        {@const outside = !!configure && limited && !allowed.has(key)}
        <div class="group flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1.5 hover:bg-bg2" class:bg-bg3={id===key} data-testid="ai-member">
          <input type="checkbox" checked={selectedSet.has(key)} disabled={outside || reference || asset.image_conflict}
            aria-label={m.ai_select_image({name:asset.name})} onchange={() => toggle(key)} />
          <button class="flex min-w-0 flex-1 items-center gap-2 text-left" onclick={() => focus(key)} title={asset.name} aria-pressed={id===key}>
            <img crossorigin="anonymous" class="size-11 shrink-0 rounded-sm bg-bg0 object-contain" src={media(api,dataset_id,key,true,"",asset.image_revision)} alt="" loading="lazy" />
            <span class="grid min-w-0 gap-1">
              <span class="truncate text-xs" class:text-fg2={id!==key}>{asset.name}</span>
              <span class="truncate text-2xs text-fg3" class:text-warn={asset.image_conflict}>
                {asset.image_conflict ? m.ai_risk() : reference ? m.ai_references() : masks[key]?.strokes?.length ? m.ai_mask()+" · "+masks[key].strokes.length : asset.width + " × " + asset.height}
              </span>
            </span>
          </button>
          {#if !scan || !onlyDetect}
            <Button variant="ghost" size="icon-xs" aria-pressed={reference} class="opacity-40 group-hover:opacity-100 focus-visible:opacity-100 aria-pressed:bg-gold-12 aria-pressed:opacity-100" disabled={!reference && references.length>=refLimit}
              aria-label={reference ? m.ai_remove_reference() : m.ai_use_as_reference()} title={reference ? m.ai_remove_reference() : m.ai_use_as_reference()} onclick={() => ref(key)}><ImagePlus /></Button>
          {/if}
        </div>
      {:else}{#if !loading}<p class="p-3 text-fg3">{m.ai_no_images()}</p>{/if}{/each}
      {#if cursor}<Button class="mt-2 w-full" variant="ghost" onclick={() => load(true)} disabled={loading}>{m.ai_load_more()}</Button>{/if}
    </div>
  </section>
  <div class="flex min-h-0 min-w-0 flex-col">
    {#if local}
      <div class="flex min-h-11 shrink-0 flex-wrap items-center gap-1 border-b border-line bg-bg1 px-2 py-1">
        {#each tools as [key,Icon,label]}
          <Button variant={tool === key ? "secondary" : "ghost"} size="sm" title={label()} aria-label={label()} aria-pressed={tool===key}
            onclick={() => {tool=key;overlay=true;}} data-testid={"ai-tool-"+key}><Icon /><span class="hidden min-[1300px]:inline">{label()}</span></Button>
        {/each}
        <span class="mx-1 h-4 w-px bg-line2"></span>
        <Button variant="ghost" size="icon-sm" aria-label={m.ai_draw_undo()} title={m.ai_draw_undo()} disabled={!mask.strokes.length} onclick={() => updateMask(mask.strokes.slice(0,-1))}><Undo /></Button>
        <Button variant="ghost" size="icon-sm" title={m.ai_draw_invert()} aria-label={m.ai_draw_invert()} disabled={!id} onclick={() => add({kind:"invert"})}><Contrast /></Button>
        <Button variant="ghost" size="icon-sm" title={m.ai_draw_clear()} aria-label={m.ai_draw_clear()} disabled={!mask.strokes.length} onclick={() => updateMask([])}><Trash /></Button>
        <Button variant="ghost" size="sm" class="ml-auto" title={m.ai_copy_mask()} aria-label={m.ai_copy_mask()} disabled={!mask.strokes.length || selected.length<2} onclick={copy} data-testid="ai-copy-mask"><Copy /><span class="hidden min-[1150px]:inline">{m.ai_copy_mask()}</span></Button>
      </div>
    {/if}
    {#if current && active}
      {#key id + ":" + current.image_revision}
        <ImageStage source={media(api,dataset_id,id,false,"",current.image_revision)} mask={local ? mask : undefined} tool={local ? tool : "pan"}
          {brush} overlay={local && overlay} {crop} onstroke={configure && limited && !allowed.has(id) ? undefined : add} onready={value => ready=value} />
      {/key}
    {:else}<div class="grid flex-1 place-items-center text-fg3">{loading ? "…" : m.ai_no_images()}</div>{/if}
    {#if local}
      <div class="flex min-h-11 flex-wrap items-center gap-3 border-t border-line bg-bg1 px-3 py-2 text-fg2">
        <label class="flex min-w-32 flex-1 items-center gap-2 whitespace-nowrap">{m.ai_brush_size()}<input type="range" class="min-w-10 flex-1" min="2" max="300" step="2" bind:value={brush} /><span class="tabular-nums">{brush}px</span></label>
        <label class="flex min-w-32 flex-1 items-center gap-2 whitespace-nowrap">{m.ai_feather()}<input type="range" class="min-w-10 flex-1" min="0" max="128" value={mask.feather} oninput={e => updateMask(mask.strokes,e.currentTarget.valueAsNumber)} /><span class="tabular-nums">{mask.feather}px</span></label>
        <label><input type="checkbox" bind:checked={overlay} />{m.ai_mask_overlay()}</label>
      </div>
    {/if}
  </div>
<form class="flex min-h-0 min-w-0 flex-col border-l border-line bg-bg1" onsubmit={e => {e.preventDefault(); if(canGenerate) void submit();}}>
    <fieldset disabled={submitting} class="min-h-0 min-w-0 flex-1 space-y-3.5 overflow-auto p-4" oninput={changed}>
      <label class="ai-field">{m.ai_mode()}
        <select value={mode} disabled={!!configure && isLocate} onchange={e => changeMode(e.currentTarget.value as Mode)} data-testid="edit-mode">
          <option value="local">{m.ai_local_edit()}</option><option value="whole">{m.ai_whole_edit()}</option>
          {#if !configure || isLocate}<option value="scan">{m.ai_locate()}</option>{/if}
        </select>
      </label>
      {#if scan}
        <div class="space-y-2 leading-normal text-fg2">
          {#if !configure}
            <label><input type="radio" bind:group={onlyDetect} value={false} />{m.ai_workflow()}</label>
            <label><input type="radio" bind:group={onlyDetect} value={true} />{m.ai_scan()}</label>
          {/if}
          {#if scanScope}
            <label><input type="checkbox" bind:checked={scanAll} data-testid="ai-full-scan" />{m.ai_all_scan()}</label>
            {#if !scanAll}<p class="text-2xs text-fg3">{m.ai_tagged()}</p>{/if}
          {:else}<p>{m.ai_scope_note({count:selected.length})}</p>{/if}
          <p class="text-2xs leading-relaxed text-fg3">{m.ai_selection_hint()}</p>
        </div>
      {:else if local}
        <p class="text-2xs leading-relaxed text-fg3">{m.ai_selection_hint_manual()}</p>
        {#if regions}
          <h4>{m.ai_confirmations()} · {regions.length}</h4>
          {#each regions as region}
            <div class="border-l-2 border-line2 pl-2">
              <div class="flex items-center gap-1">
                <span>{regionLabels[region.kind]()}</span>
                <span class="tabular-nums text-fg3" class:text-warn={region.confidence<.85}>{Math.round(100*region.confidence)}%</span>
                <Button variant="ghost" size="xs" class="ml-auto" onclick={() => add(regionStroke(region))}>{m.ai_include()}</Button>
              </div>
              <p class="mt-1 text-2xs break-words text-fg2">{region.reason}</p>
            </div>
          {:else}<p class="text-xs text-fg3">{m.ai_locations_empty()}</p>{/each}
        {/if}
      {:else}<p class="leading-relaxed text-warn">{note("whole_image")}</p>{/if}
      {#if !scan || !onlyDetect}
        <label class="ai-field">{m.ai_edit()}
          <select bind:value={provider} onchange={() => maskMode=""} data-testid="edit-profile">
            <option value="">{m.ai_unset()}</option>
            {#each profiles as p}<option value={p.id}>{p.name} · {p.model}</option>{/each}
          </select>
        </label>
        {#if profile}
          <p class="-mt-2 text-2xs break-all text-fg3">{profile.base_url} · {profile.protocol}</p>
          {#if model?.family === "gemini"}<p class="text-2xs text-warn">{m.ai_synthid()}</p>{/if}
          {#if local}
            <label class="ai-field">{m.ai_mask()}
              <select bind:value={maskMode}>
                <option value="">{m.ai_model_default()}</option><option value="local">{m.ai_mask_local()}</option>
                {#if ["images_edits","responses"].includes(profile.protocol) && (!model || model.mask==="alpha")}<option value="alpha">{maskNames.alpha()}</option>{/if}
                {#if profile.protocol==="gemini_interactions" && model?.mask==="binary"}<option value="binary">{maskNames.binary()}</option>{/if}
                {#if ["images_edits","openrouter"].includes(profile.protocol) && model?.parameters.includes("markup")}<option value="markup">{maskNames.markup()}</option>{/if}
              </select>
            </label>
          {/if}
        {/if}
        <label class="ai-field">{m.ai_instruction()}<textarea required rows="4" maxlength="8000" bind:value={instruction} data-testid="edit-instruction"></textarea></label>
        <Presets bind:instruction bind:raw onchange={changed} />
        {#if references.length}
          <div class="space-y-2"><h4>{m.ai_references()} · {references.length} / {refLimit}</h4>
            <div class="flex flex-wrap gap-1.5">
              {#each references as key}
                <button type="button" class="relative" aria-label={m.ai_remove_reference()} onclick={() => ref(key)}>
                  <img crossorigin="anonymous" class="size-12 rounded-sm object-contain" alt={memberMap.get(key)?.name ?? key} src={media(api,dataset_id,key,true)} /><span class="absolute right-0 bottom-0 rounded-sm bg-black/75 px-1 text-white">×</span>
                </button>
              {/each}
            </div>
          </div>
        {/if}
        <div class="flex items-center gap-2">
          <span class="mr-auto">{m.ai_sample()}</span>
          {#each [1,2] as n}<label><input type="radio" bind:group={sample} value={n} />{photoCount(n)}</label>{/each}
        </div>
        <label class="text-fg2"><input type="checkbox" bind:checked={check} data-testid="edit-qa" />{m.ai_check()}</label>
        {#if check}<p class="-mt-2 text-2xs leading-normal text-fg3">{m.ai_check_hint()}</p>{/if}
      {/if}
      {#if scan || check}
        <label class="ai-field">{m.ai_vision()}
          <select bind:value={vision} data-testid="edit-vision">
            <option value="">{m.ai_unset()}</option>
            {#each profiles.filter(p => supports(p,"vision")) as p}<option value={p.id}>{p.name} · {p.model}</option>{/each}
          </select>
        </label>
      {/if}
      {#if (!provider && (!scan || !onlyDetect)) || (!vision && (scan || check))}
        <Button variant="outline" href={resolve("/settings/ai")} onclick={settings}>{m.ai_open_services()}</Button>
      {/if}
      {#if !scan || !onlyDetect}<Parameters {profile} {model} bind:raw />{/if}
      <details class="ai-disclosure border-t border-line"><summary>{m.ai_budget()} · {m.ai_request_count({count:limits.max_requests})}</summary><Budget bind:value={limits} /></details>
      {#if !scan && id && profile}
        <Button class="w-full" disabled={!ready || loading || local && !mask.strokes.length || references.includes(id)} onclick={() => submit(true)} data-testid="edit-preview">{local ? m.ai_preview_crop() : m.ai_preview()}</Button>
      {/if}
      {#if preview}
        {#if crop}<p class="text-2xs leading-relaxed text-fg2">{m.ai_preview_tip()}</p>{/if}
        {#each preview.warnings ?? [] as warning}<p class="text-2xs text-warn">{note(warning)}</p>{/each}
        <pre class="ai-code" data-testid="edit-preview-record">{JSON.stringify(preview.preview,null,2)}</pre>
      {/if}
    </fieldset>
    <div class="space-y-2 border-t border-line p-3">
      {#if error}<p class="break-words text-danger" role="alert">{error}</p>
      {:else if notice}<p role="status" class="text-ok">{notice}</p>
      {:else if !scanScope && !selected.length}<p class="text-fg3">{m.ai_no_selection()}</p>
      {:else if missing}<p class="text-fg3">{m.ai_missing_mask()}</p>
      {:else}<p class="text-2xs leading-relaxed text-fg3">{m.ai_local_preview()}</p>{/if}
      <Button variant="primary" class="w-full" type="submit" disabled={!canGenerate} data-testid="edit-plan">
        {configure ? m.ai_set_selection() : m.ai_plan_preview()}{scanScope ? "" : " · "+selected.length}
      </Button>
    </div>
  </form>
</div>
