<script lang="ts">
  import History from "@lucide/svelte/icons/history";
  import PanelRight from "@lucide/svelte/icons/panel-right";
  import SquarePen from "@lucide/svelte/icons/square-pen";
  import Send from "@lucide/svelte/icons/arrow-up";
  import X from "@lucide/svelte/icons/x";
  import Settings from "@lucide/svelte/icons/settings-2";
  import Pencil from "@lucide/svelte/icons/brush";
  import Message from "@lucide/svelte/icons/message-square-text";
  import ChevronRight from "@lucide/svelte/icons/chevron-right";
  import { tick, untrack } from "svelte";
  import { resolve } from "$app/paths";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useAssistant, type Context } from "./state.svelte.ts";
  import { live, supports, media, money } from "./model.ts";
  import { statusLabel, stageLabel } from "./labels.ts";
  import RunCard from "./run-card.svelte";
  import Budget from "./budget.svelte";
  import "./controls.css";

  let { dockable, maximum }: { dockable: boolean; maximum: number } = $props();
  const a = useAssistant();
  const ctx = $derived(a.context);
  const planners = $derived(a.providers.filter(p => supports(p,"agent")));
  const planner = $derived(planners.find(p => p.id === a.planner));
  const active = $derived(a.runs.some(live));
  let field = $state<HTMLTextAreaElement>();
  let log = $state<HTMLDivElement>();
  let last = "";
  let lastPhase = "";
  let resizing = $state(false);
  let budgetOpen = $state(false);
  const scope = $derived.by(() => {
    const tags: [keyof Context, string][] = [];
    if (ctx.dataset_id) tags.push(["dataset_id",ctx.name || ctx.dataset_id]);
    if (ctx.stage) tags.push(["stage",stageLabel(ctx.stage)]);
    if (ctx.filter) tags.push(["filter",ctx.filterLabel || ctx.filter]);
    if (ctx.asset_ids?.length || ctx.unavailable) tags.push(["asset_ids",ctx.selectionLabel || m.ai_selection({count: ctx.asset_ids?.length ?? 0})]);
    if (ctx.viewing_id) tags.push(["viewing_id",m.ai_context_current()]);
    return tags;
  });
  function remove(key: keyof Context) {
    if (key === "dataset_id") { a.explicit = {}; return; }
    const next = {...ctx};
    delete next[key];
    if (key === "asset_ids") {delete next.selectionLabel; delete next.unavailable;}
    if (key === "filter") delete next.filterLabel;
    a.explicit = next;
  }
  function resize(x: number) { a.width = Math.min(maximum, Math.max(340,x)); }
  function submit(e: SubmitEvent) { e.preventDefault(); void a.send(); }
  $effect(() => {
    if (!active) return;
    const t = setInterval(() => void a.sync(), 2800);
    return () => clearInterval(t);
  });
  $effect(() => {
    void a.focus;
    if (!a.history && !a.editor && field) void tick().then(() => field?.focus({preventScroll:true}));
  });
  $effect(() => {
    const target = log;
    if (!target || a.history) return;
    const tail = a.runs.at(-1);
    const key = tail?.id ?? "";
    if (!key) { last = ""; return; }
    void tail?.revision;
    const follow = untrack(() => last !== key || target.scrollHeight - target.scrollTop - target.clientHeight < 110);
    last = key;
    const phase = key + "/" + tail?.status + "/" + tail?.index;
    const approval = phase !== lastPhase && tail?.status === "waiting_approval";
    lastPhase = phase;
    if (approval || follow) void tick().then(() => {
      const current = approval && target.querySelector<HTMLElement>("article:last-child [aria-current='step']");
      if (current) current.scrollIntoView({block:"start"});
      else target.scrollTop = target.scrollHeight;
    });
  });
</script>

<aside class="relative flex h-full min-h-0 min-w-0 flex-col bg-bg1" aria-label={m.ai_title()} data-testid="ai-assistant">
  <button type="button" class="absolute inset-y-0 -left-1 z-10 w-2 cursor-col-resize touch-none hover:bg-gold-20 focus-visible:bg-gold-20" class:bg-gold-30={resizing}
    aria-label={m.ai_resize()} title={m.ai_resize()}
    onpointerdown={e => { resizing = true; e.currentTarget.setPointerCapture(e.pointerId); }}
    onpointermove={e => { if(resizing) resize(window.innerWidth-e.clientX); }}
    onlostpointercapture={() => resizing = false}
    onkeydown={e => { if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') { e.preventDefault(); resize(a.width + (e.key === 'ArrowLeft' ? 20 : -20)); } }}
    ondblclick={() => resize(420)}></button>
  <header class="flex h-[50px] shrink-0 items-center gap-1 border-b border-line px-3">
    <Message class="mx-1 size-4 text-fg2" />
    <h2 class="min-w-0 flex-1 truncate text-[14px] font-medium">{a.history ? m.ai_history() : m.ai_title()}</h2>
    <Button variant="ghost" size="icon" disabled={a.busy} aria-label={m.ai_new_session()} title={m.ai_new_session()} data-testid="ai-new-session" onclick={() => a.select("")}><SquarePen /></Button>
    <Button variant="ghost" size="icon" aria-pressed={a.history} aria-label={m.ai_history()} title={m.ai_history()} data-testid="ai-history" onclick={() => {a.history = !a.history; if(a.history) void a.load();}}><History /></Button>
    <Button variant="ghost" size="icon" href={resolve("/settings/ai")} onclick={() => a.close()} aria-label={m.ai_services()} title={m.ai_services()}><Settings /></Button>
    {#if dockable}
      <Button variant="ghost" size="icon" aria-pressed={a.pinned} aria-label={a.pinned ? m.ai_unpin() : m.ai_pin()} title={a.pinned ? m.ai_unpin() : m.ai_pin()} onclick={() => a.pinned = !a.pinned}><PanelRight /></Button>
    {/if}
    <Button variant="ghost" size="icon" aria-label={m.common_close()} title={m.common_close()} onclick={() => a.close()}><X /></Button>
  </header>
  {#if a.history}
    <div class="min-h-0 flex-1 overflow-auto p-3">
      {#each a.sessions as session (session.id)}
        <button class="block w-full rounded-md border-b border-line p-3 text-left text-sm hover:bg-bg2 aria-pressed:bg-bg2" aria-pressed={session.id === a.session} onclick={() => a.select(session.id)}>
          <span class="mb-1 block truncate">{session.title || m.ai_manual()}</span>
          <span class="text-2xs text-fg3">{new Date(session.updated_at * 1000).toLocaleString()} · {statusLabel(session.status ?? "")}</span>
        </button>
      {:else}<p class="p-4 text-center text-fg3">{m.ai_no_history()}</p>{/each}
    </div>
    <Button variant="ghost" class="m-3" onclick={() => a.history = false}>{m.ai_back()}</Button>
  {:else}
    <div class="min-h-0 flex-1 divide-y divide-line overflow-y-auto px-4" bind:this={log}>
      {#each a.runs as run, i (run.id)}
        <RunCard {run} latest={i===a.runs.length-1} />
      {:else}
        {#if !a.loading}
          <section class="py-7">
            <h3 class="mb-2 font-medium">{m.ai_start()}</h3>
            <p class="mb-4 text-xs leading-relaxed text-fg2">{m.ai_intro()}</p>
            {#if !planners.length}
              <p class="mb-3 text-xs leading-relaxed text-fg3">{m.ai_chat_disabled()}</p>
              <Button href={resolve("/settings/ai")} onclick={() => a.close()} data-testid="ai-setup">{m.ai_open_services()}</Button>
            {:else}
              {#each (ctx.dataset_id ? [m.ai_example_stats,m.ai_example_sample,m.ai_example_export] : [m.ai_example_datasets,m.ai_example_tasks]) as example}
                <button class="flex w-full items-center justify-between gap-2 border-t border-line py-3 text-left text-xs text-fg2 hover:text-fg" onclick={() => { a.draft = example(); field?.focus(); }}>
                  {example()}<ChevronRight class="size-3.5 text-fg3" />
                </button>
              {/each}
            {/if}
          </section>
        {/if}
      {/each}
    </div>
    {#if a.error}
      <div role="alert" class="mx-3 flex items-center gap-2 rounded-md border border-danger/30 p-2 text-xs text-danger">
        <span class="min-w-0 flex-1 break-words">{a.error}</span><Button size="sm" onclick={() => a.load()}>{m.ai_refresh()}</Button>
      </div>
    {/if}
    <form class="ai-form shrink-0 space-y-2 border-t border-line p-3" onsubmit={submit}>
      <div class="flex flex-wrap items-center gap-1.5" role="group" aria-label={m.ai_context()}>
        {#each scope as [key,label]}
          <button type="button" class="inline-flex h-6 max-w-[160px] items-center gap-1 rounded-md border border-line2 bg-bg2 px-1.5 text-2xs text-fg2 hover:text-fg" title={label} aria-label={m.ai_remove_scope({label})} onclick={() => remove(key)}>
            {#if key === "viewing_id" && ctx.dataset_id && ctx.viewing_id}<img crossorigin="anonymous" class="size-4 object-contain" src={media(a.api,ctx.dataset_id,ctx.viewing_id,true)} alt="" />{/if}
            <span class="truncate">{label}</span><X class="size-3 shrink-0" />
          </button>
        {/each}
        {#if a.explicit}<Button variant="ghost" size="xs" onclick={() => a.explicit = null}>{m.ai_context_reset()}</Button>{/if}
        {#if ctx.dataset_id}<Button variant="ghost" size="sm" disabled={a.blocked} class="ml-auto" onclick={() => a.handoff(ctx,"edit")} data-testid="ai-manual"><Pencil />{m.ai_manual()}</Button>{/if}
      </div>
      {#if a.blocked}<p class="text-xs text-warn">{m.ai_limit_scope()}</p>{/if}
      {#if budgetOpen}<Budget bind:value={a.limits} />{/if}
      <div class="rounded-lg border border-line2 bg-bg0 p-1 focus-within:border-gold/60">
        <textarea bind:this={field} rows="3" class="max-h-44 border-none bg-transparent text-sm focus-visible:outline-none" aria-label={m.ai_message()} maxlength="16000" placeholder={m.ai_placeholder()} bind:value={a.draft}
          onkeydown={e => { if(e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); e.currentTarget.form?.requestSubmit(); } }} data-testid="ai-prompt"></textarea>
        <div class="flex items-center gap-1 px-1 pb-0.5">
          <select class="min-w-0 flex-1 border-none bg-bg0 p-1" aria-label={m.ai_choose_model()} bind:value={a.planner} data-testid="ai-planner">
            <option value="" disabled>{m.ai_choose_model()}</option>
            {#each planners as p}<option value={p.id}>{p.name} · {p.model}</option>{/each}
          </select>
          <Button variant="ghost" size="sm" aria-expanded={budgetOpen} onclick={() => budgetOpen = !budgetOpen}>{m.ai_budget()}</Button>
          <Button type="submit" variant="primary" size="icon" disabled={a.blocked || !planner || !a.draft.trim() || a.loading || active || a.busy} aria-label={m.ai_send()} title={m.ai_send()} data-testid="ai-send"><Send /></Button>
        </div>
      </div>
      {#if planner}
        <p class="truncate text-2xs text-fg3" title={planner.base_url}>{planner.base_url} · {money(planner.unit_price,planner.currency)}</p>
        <p class="text-2xs leading-relaxed text-fg3">{m.ai_chat_hint()}</p>
      {:else if !a.loading && a.runs.length}<a class="text-xs text-fg2 underline" href={resolve("/settings/ai")} onclick={() => a.close()}>{m.ai_open_services()}</a>{/if}
    </form>
  {/if}
</aside>
