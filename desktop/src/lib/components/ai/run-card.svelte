<script lang="ts">
  import Check from "@lucide/svelte/icons/check";
  import Pause from "@lucide/svelte/icons/pause";
  import Square from "@lucide/svelte/icons/square";
  import { untrack } from "svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useAssistant } from "./state.svelte.ts";
  import { batchEnd, complete, live, media, money, type Run, type Schema } from "./model.ts";
  import { note, statusLabel, stageLabel, toolLabel, photoCount } from "./labels.ts";
  import CandidateStrip from "./candidate-strip.svelte";
  import Budget from "./budget.svelte";
  import ToolResult from "./tool-result.svelte";
  import Trace from "./trace.svelte";

  let { run, latest }: { run: Run; latest:boolean } = $props();
  const assistant = useAssistant();
  const step = $derived(run.steps[run.index]);
  const dataset = $derived(run.scope.dataset_id || "");
  const current = $derived(step?.assets?.slice(step.cursor, step.single ? step.cursor+1 : step.limit) ?? []);
  const imageEdit = $derived(step?.single ?? step?.edit);
  const approving = $derived(run.status === "waiting_approval");
  const reviewing = $derived(run.status === "waiting_review");
  const batch = $derived(batchEnd(run));
  const detection = $derived(run.steps.findLast(s => !!s.locations));
  const generated = $derived(run.steps.findLast(s => s.versions?.length));
  const canConfigure = $derived(!!imageEdit && !live(run) && !complete(run) && !step.remote_id && !step.inspecting && !["samples", "candidates"].includes(run.review ?? ""));
  let remember = $state(false);
  let showBudget = $state(false);
  let limits = $state(untrack(() => ({...run.budget})));
  let confirm = $state<"retry" | "replan" | "fallback" | null>(null);
  let showAll = $state(false);
  const act = assistant.action.bind(assistant);
  function paid(action: "retry" | "replan" | "fallback") {
    if (confirm !== action) { confirm = action; return; }
    confirm = null;
    void act(run, action, action === "retry" && showBudget ? { budget: limits } : {});
  }
</script>

{#snippet target(t: Schema["AITarget"])}
  <p class="font-medium break-all">{t.name} · {t.model}</p>
  <p class="font-mono text-2xs break-all text-fg3">{t.protocol} · {t.endpoint}</p>
{/snippet}

<article class="min-w-0 space-y-3 py-4" data-testid="ai-run" data-run={run.id} data-status={run.status}>
  <div class="ml-auto w-fit max-w-[94%] rounded-lg bg-bg3 px-3 py-2 text-sm leading-relaxed break-words whitespace-pre-wrap">{run.prompt || m.ai_manual()}</div>
  <div class="flex items-center gap-2 text-xs text-fg3" aria-live="polite">
    <span class="font-medium text-fg">{run.kind === "chat" ? m.ai_title() : m.ai_manual()}</span>
    <span class="min-w-0 flex-1 truncate" title={run.planner?.endpoint}>{run.planner?.model ?? step?.target?.model ?? ""}</span>
    <span class:text-ok={run.status === "succeeded"} class:text-warn={!!run.error || reviewing || approving} data-testid="ai-status">{statusLabel(run.status)}</span>
  </div>
  {#if run.answer}<p class="text-sm leading-relaxed break-words whitespace-pre-wrap">{run.answer}</p>{/if}
  {#if dataset}
    <details class="ai-disclosure text-2xs text-fg3">
      <summary title={dataset}>{stageLabel(run.scope.stage || "overview")} · {run.scope.asset_ids?.length ? m.ai_selection({count: run.scope.asset_ids.length}) : run.scope.viewing_id ? m.ai_context_current() : run.scope.filter || m.ai_scope_all()} · {dataset.slice(0, 12)}</summary>
      <pre class="ai-code">{JSON.stringify(run.scope, null, 2)}</pre>
    </details>
  {/if}
  {#if run.steps.length}
    <ol aria-label={m.ai_plan()} class="divide-y divide-line border-y border-line text-xs">
      {#each run.steps as item, i}
        {@const active = i === run.index}
        {@const included = approving && i >= run.index && i < batch}
        <li class="space-y-1.5 py-2" data-tool={item.tool} aria-current={active ? "step" : undefined}>
          <div class="flex items-center gap-2" class:text-fg3={!active && !included}>
            {#if item.status === "succeeded"}<Check class="size-3.5 text-ok" />{:else}<span class="w-3.5 text-center font-mono tabular-nums">{i+1}</span>{/if}
            <span class="min-w-0 flex-1 font-medium">{toolLabel(item.tool)}</span>
            {#if item.assets?.length}<span class="text-2xs text-fg3 tabular-nums">{item.cursor} / {item.assets.length}</span>{/if}
            <span class={included ? "text-warn" : "text-2xs text-fg3"}>{statusLabel(included ? "waiting_approval" : item.status)}</span>
          </div>
          {#if Object.keys(item.args).length && !item.edit}
            <details class="ai-disclosure ml-5" open={included}><summary>{m.ai_args()}</summary><pre class="ai-code">{JSON.stringify(item.args,null,2)}</pre></details>
          {/if}
          {#if active && item.target}
            <div class="ml-5 grid min-w-0 gap-2 text-fg2">
              <div>{@render target(item.target)}</div>
              {#if item.inspector}<div>{m.ai_qa_model()}{@render target(item.inspector)}</div>{/if}
              {#if current.length && !reviewing}
                <div class="flex flex-wrap justify-between gap-1">
                  <span>{m.ai_per_batch()} · {photoCount(current.length)}</span>
                  <span>{m.ai_request_count({count: item.requests})}</span>
                </div>
                <div class="flex max-h-40 flex-wrap gap-1 overflow-auto">
                  {#each current.slice(0, showAll ? current.length : 6) as snap}
                    <img crossorigin="anonymous" loading="lazy" class="size-10 rounded-sm bg-bg0 object-contain" alt={snap.asset_id} title={snap.asset_id} src={media(assistant.api, dataset, snap.asset_id, true, snap.version_id || "original")} />
                  {/each}
                  {#if current.length > 6 && !showAll}<Button size="sm" onclick={() => showAll = true}>+{current.length-6}</Button>{/if}
                </div>
                {#if item.references?.length}
                  <span>{m.ai_references()} · {item.references.length}</span>
                  <div class="flex flex-wrap gap-1">{#each item.references as ref}<img crossorigin="anonymous" class="size-10 object-contain" src={media(assistant.api, dataset, ref.asset_id, true, ref.version_id || "original")} alt={ref.asset_id} />{/each}</div>
                {/if}
                <span class="tabular-nums">{m.ai_estimated()} · {money(item.cost, item.target.currency)}</span>
              {/if}
              {#if imageEdit?.prompt && item.tool === "image_edit"}<p class="break-words whitespace-pre-wrap">{imageEdit.prompt}</p>{/if}
              {#if item.remote_id}<p class="text-info">{m.ai_no_repost()} · {item.remote_id}</p>{/if}
              {#each item.warnings ?? [] as warning}<p class="text-2xs leading-relaxed text-warn">{note(warning)}</p>{/each}
            </div>
          {/if}
          {#if item.preview && included && !item.edit && ["export_run","tags_apply","tag_merge"].includes(item.tool)}
            <ToolResult step={item} {dataset} preview />
          {:else if item.preview}
            <details class="ai-disclosure ml-5" open={included && !item.edit}><summary>{m.ai_preview()}</summary>
              <pre class="ai-code">{JSON.stringify(item.preview, null, 2)}</pre>
              {#if item.edit}<pre class="ai-code">{JSON.stringify(item.single ?? item.edit, null, 2)}</pre>{/if}
            </details>
          {/if}
          {#if item.locations}<details class="ai-disclosure ml-5"><summary>{m.ai_range()} · {Object.keys(item.locations).length}</summary><pre class="ai-code">{JSON.stringify(item.locations,null,2)}</pre></details>{/if}
          <ToolResult step={item} {dataset} />
        </li>
      {/each}
    </ol>
  {/if}
  {#if run.error}
    <div class="space-y-1 border-l-2 border-warn pl-3 text-xs leading-relaxed text-warn" role="alert">
      <p>{run.error.http || ""} {note(run.error.code, run.error.parameter)}</p>
      {#if run.error.retry_after}<p>{m.ai_retry_after()} · {run.error.retry_after}</p>{/if}
      {#if run.error.uncertain}<p>{m.ai_bill_warning()}</p>{/if}
    </div>
  {/if}
  {#if run.proposal}
    {@const proposal = run.proposal}
    <div class="ai-form space-y-2 rounded-md border border-line2 bg-bg2 p-3 text-xs leading-relaxed" data-testid="ai-proposal">
      <h4 class="font-medium">{m.ai_fallback()}</h4>
      <p class="font-mono break-all">{proposal.parameter} · {JSON.stringify(proposal.before)} → {proposal.kind === "omit" ? m.ai_omitted() : JSON.stringify(proposal.after)}</p>
      <p class="text-warn">{note(proposal.impact)}</p>
      <p class="text-fg2">{m.ai_requests_extra({count: step?.requests || 1})} {current.length ? photoCount(current.length) : ""}</p>
      {#if step && ["omit","encoding","resize"].includes(proposal.kind)}
        <label><input type="checkbox" bind:checked={remember} />{m.ai_remember()}</label>
      {/if}
      <div class="flex flex-wrap gap-2">
        {#if step}
          <Button size="sm" disabled={assistant.busy} data-testid="ai-fallback" onclick={() => act(run,"fallback",{remember})}>{m.ai_use_fallback()}</Button>
          {#if !remember && current.length > 1}<Button size="sm" disabled={assistant.busy} onclick={() => act(run,"fallback",{only_one:true})}>{m.ai_only_one()}</Button>{/if}
        {:else}
          <Button disabled={assistant.busy} onclick={() => paid("fallback")}>{confirm === "fallback" ? m.ai_retry_paid() : m.ai_use_fallback()}</Button>
        {/if}
      </div>
    </div>
  {/if}
{#if reviewing && run.review === "selection"}
    <p class="text-sm font-medium">{m.ai_selection_review()}</p><p class="text-xs leading-relaxed text-fg2">{m.ai_selection_hint()}</p>
  {:else if reviewing && run.review === "samples"}<p class="text-sm font-medium">{m.ai_samples()}</p>{/if}
  {#if generated?.versions?.length && !live(run)}
    <CandidateStrip {run} />
  {/if}
  <Trace {run} />
  <div class="flex flex-wrap items-center gap-2 text-2xs text-fg3">
    <span>{run.cost_unknown ? m.ai_unknown_cost() : money(run.spent, run.currency)}{run.budget.max_cost != null ? " / " + run.budget.max_cost : ""}</span>
    {#if !live(run) && !complete(run) && !reviewing && !step?.remote_id}
      <button class="rounded-sm text-fg2 hover:underline" aria-expanded={showBudget} onclick={() => { limits = {...run.budget}; showBudget = !showBudget; }}>{m.ai_change_budget()}</button>
    {/if}
  </div>
  {#if showBudget && !live(run) && !complete(run)}
    <form class="grid gap-2" onsubmit={(e) => { e.preventDefault(); if(step) { void act(run,"configure",{budget:limits}); showBudget=false; } }}>
      <Budget bind:value={limits} />
      {#if step}<Button type="submit" disabled={assistant.busy}>{m.ai_apply_budget()}</Button>{/if}
    </form>
  {/if}
  {#if approving && step?.target}<p class="text-2xs leading-relaxed text-fg3">{m.ai_confirm_plan()}</p>{/if}
  {#if confirm}
    <p role="alert" class="text-xs text-warn">{m.ai_retry_hint()}</p>
    <Button size="sm" variant="ghost" onclick={() => confirm = null}>{m.common_cancel()}</Button>
  {/if}
  <div class="flex flex-wrap items-center gap-2" class:action-dock={latest && (approving || reviewing || live(run))}>
    {#if live(run)}
      <Button disabled={assistant.busy} onclick={() => act(run,"pause")}><Pause />{m.ai_pause()}</Button>
    {:else if approving}
      <Button variant="primary" disabled={assistant.busy || showBudget} data-testid="ai-approve" onclick={() => act(run,"approve")}>
        {batch > run.index+1 ? m.ai_approve_steps({first:run.index+1,last:batch}) : m.ai_approval()}
      </Button>
    {:else if reviewing || (run.status === "paused" && !run.error)}
      {#if run.review === "selection"}<Button variant="primary" onclick={() => assistant.editRun(run)} data-testid="ai-selection">{m.ai_inspect_selection()}</Button>{/if}
      {#if generated}<Button variant="primary" onclick={() => assistant.editRun(run, true)} data-testid="ai-review">{m.ai_review()}</Button>{/if}
      <Button disabled={assistant.busy} data-testid="ai-continue" onclick={() => act(run,"continue")}>
        {run.review === "selection" ? m.ai_use_selection() : run.review === "samples" ? m.ai_samples_next() : run.review === "candidates" ? m.ai_finish_review() : m.ai_continue()}
      </Button>
    {:else if !complete(run)}
      {#if step?.remote_id}
        <Button disabled={assistant.busy} onclick={() => act(run,"query")}>{m.ai_query()}</Button>
      {:else if run.error?.code === "no_watermark_tags" && imageEdit}
        <Button disabled={assistant.busy} onclick={() => act(run,"configure",{edit: {...imageEdit!,all:true}})}>{m.ai_scan_all()}</Button>
      {:else if step}
        <Button disabled={assistant.busy} onclick={() => act(run,"retry")} data-testid="ai-retry">{m.ai_retry_preview()}</Button>
      {:else}
        <Button disabled={assistant.busy} onclick={() => paid("retry")}>{confirm === "retry" ? m.ai_retry_paid() : m.common_retry()}</Button>
      {/if}
    {/if}
    {#if canConfigure && run.review !== "selection"}<Button disabled={assistant.busy} onclick={() => assistant.editRun(run)}>{m.ai_edit_plan()}</Button>{/if}
    {#if generated && !live(run) && !reviewing}<Button onclick={() => assistant.editRun(run, true)}>{m.ai_review()}</Button>
    {:else if detection && !generated && complete(run)}<Button onclick={() => assistant.editRun(run)}>{m.ai_inspect_selection()}</Button>{/if}
    {#if !live(run) && run.kind === "chat"}
      <Button variant="ghost" size="sm" disabled={assistant.busy} onclick={() => paid("replan")}>{confirm === "replan" ? m.ai_retry_paid() : m.ai_replan()}</Button>
    {/if}
    {#if !complete(run)}<Button variant="ghost" disabled={assistant.busy} onclick={() => act(run,"cancel")} data-testid="ai-stop"><Square />{m.ai_stop()}</Button>{/if}
  </div>
</article>

<style>
  .action-dock { position:sticky;bottom:0;z-index:2;background:var(--bg1);border-top:1px solid var(--line);padding-block:8px; }
</style>
