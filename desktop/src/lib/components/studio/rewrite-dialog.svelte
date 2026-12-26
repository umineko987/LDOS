<script lang="ts">
  import { onDestroy, untrack } from "svelte";
  import { readTextPreferencesEnabled } from "#lib/prefs/prefs.ts";
  import ArrowLeft from "@lucide/svelte/icons/arrow-left";
  import ChevronLeft from "@lucide/svelte/icons/chevron-left";
  import ChevronRight from "@lucide/svelte/icons/chevron-right";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { isPlainRecord } from "#lib/api/sanitize.ts";
  import type { CaptionBatchResult, CaptionItem } from "#lib/api/queries/captions.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useDatasetMedia } from "../ai/dataset-media.svelte.ts";
  import { errorMessage } from "../ai/labels.ts";
  import Preferences from "../ai/preferences.svelte";
  import {
    estimate,
    rewriteScope,
    selectable,
    runSequential,
    type RewritePreset,
    type RewriteRow,
  } from "./text-tools.ts";
  import type { StudioSession } from "./text-session.svelte.ts";
  import TextService from "./text-service.svelte";
  import { useTextServices } from "./text-services.svelte.ts";
  import RewriteRowView from "./rewrite-row.svelte";

  let {
    session,
    datasetName,
    items,
    filtered,
    current,
    pattern,
    onclose,
    onwritten,
  }: {
    session: StudioSession;
    datasetName: string;
    items: readonly CaptionItem[];
    filtered: readonly CaptionItem[];
    current?: CaptionItem;
    pattern: RegExp | null;
    onclose: () => void;
    onwritten: (result: CaptionBatchResult) => Promise<void>;
  } = $props();
  const api = useApi();
  const form = untrack(() => session.rewrite);
  const params = untrack(() => ({ path: { dataset_id: session.dataset } }));
  if (!untrack(() => session.runProvider)) form.preferences = readTextPreferencesEnabled();
  const services = useTextServices(form, () => !!session.runProvider);
  const media = useDatasetMedia(() => session.dataset);
  const presets = {
    decouple: [m.rewrite_decouple, m.rewrite_decouple_prompt],
    cleanup: [m.rewrite_cleanup, m.rewrite_cleanup_prompt],
    leakage: [m.rewrite_leakage, m.rewrite_leakage_prompt],
    custom: [m.rewrite_custom, () => ""],
  } as const;
  const scopes = { current: m.rewrite_current, filtered: m.rewrite_filtered, all: m.rewrite_all };
  const allowed = $derived(rewriteScope(items, filtered, current));
  const targets = $derived(allowed[form.scope]);
  const provider = $derived(session.runProvider ?? services.current);
  const rows = $derived(session.rows);
  const started = $derived(!!session.runProvider);
  const waiting = $derived(rows.filter((row) => row.state === "waiting"));
  const failed = $derived(rows.filter((row) => row.state === "failed"));
  const same = $derived(rows.filter((row) => row.state === "done" && row.revised === row.original.text));
  const changed = $derived(rows.filter(selectable));
  const selected = $derived(changed.filter((row) => row.checked));
  const count = $derived(started ? waiting.length : targets.length);
  let running = $state.raw<AbortController>();
  let saving = $state(false),
    editing = $state(false),
    resetting = $state(false),
    onlyFailed = $state(false);
  let message = $state(""),
    error = $state("");
  let progress = $state({ done: 0, total: 0 });
  const locked = $derived(!!running || saving);
  const valid = $derived(!locked && !!provider && !!form.instruction.trim());
  const pageSize = 16;
  let page = $state(0);
  const showing = $derived(onlyFailed ? failed : rows);
  const totalPages = $derived(Math.ceil((started ? showing.length : targets.length) / pageSize));
  const offset = $derived(page * pageSize);
  let list = $state<HTMLDivElement>();
  function go(n: number) {
    page = n;
    list?.scrollTo({ top: 0 });
  }
  useOverlay(() => true, { id: "rewrite-dialog" });
  onDestroy(() => running?.abort());
  function clear() {
    if (!resetting) {
      resetting = true;
      return;
    }
    resetRun();
  }
  function resetRun() {
    form.preferences = readTextPreferencesEnabled();
    if (!services.current) form.provider = services.items[0]?.id ?? "";
    session.rows = [];
    session.runProvider = undefined;
    session.runPattern = null;
    error = message = "";
    resetting = onlyFailed = false;
    go(0);
  }
  function preset(key: RewritePreset) {
    form.preset = key;
    form.instruction = presets[key][1]();
  }
  async function run(mode: "trial" | "rest" | "retry") {
    const p = provider;
    if (!valid || !p) return;
    if (!started) {
      if (!targets.length) return;
      session.runProvider = p;
      session.runPattern = pattern;
      session.rows = targets.map((original) => ({
        original,
        state: "waiting",
        revised: "",
        checked: false,
        reason: "",
      }));
    }
    const queue = mode === "retry" ? failed : mode === "trial" ? waiting.slice(0, 3) : waiting;
    if (!queue.length) return;
    const controller = new AbortController();
    const signal = controller.signal;
    running = controller;
    onlyFailed = resetting = false;
    progress = { done: 0, total: queue.length };
    message = error = "";
    go(Math.floor(rows.indexOf(queue[0]!) / pageSize));
    try {
      await runSequential(queue, signal, async (row: RewriteRow) => {
        const previous = row.state;
        row.state = "working";
        const { asset_id, version, text } = row.original;
        const leak =
          form.preset === "leakage" && session.runPattern ? [...new Set(text.match(session.runPattern) ?? [])] : [];
        try {
          const result = await data(
            api.client.POST("/api/v1/datasets/{dataset_id}/ai/rewrite", {
              params,
              headers: services.nextRequest(),
              signal,
              body: {
                asset_id,
                expected_version: version,
                instruction: form.instruction.trim(),
                include_preferences: form.preferences,
                provider_id: p.id,
                provider_revision: p.revision,
                ...(leak.length ? { leakage_terms: leak } : {}),
              },
            }),
          );
          if (signal.aborted) {
            row.state = previous;
            return;
          }
          row.revised = result.text;
          row.checked = row.revised !== text;
          row.state = "done";
          row.reason = "";
        } catch (e) {
          if (signal.aborted) {
            row.state = previous;
            return;
          }
          row.state = "failed";
          const failure = isApiError(e) ? e : undefined;
          const details = failure?.details;
          const problem = isPlainRecord(details) ? details : null;
          // Only an explicit, certain per-item failure permits another paid dispatch.
          const unknown = !failure?.status || typeof problem?.stop_batch !== "boolean";
          row.reason = errorMessage(e);
          if (unknown && !problem?.uncertain) row.reason += " " + m.ai_result_uncertain();
          if (unknown || problem?.stop_batch || problem?.uncertain) {
            error = m.rewrite_stopped_error({ reason: row.reason });
            controller.abort();
          }
        }
        progress.done++;
      });
    } finally {
      if (signal.aborted && !error) message = m.text_ai_stop();
      running = undefined;
    }
  }
  async function apply() {
    if (!selected.length || locked) return;
    const entries = selected.slice();
    const changes = entries.map(({ original, revised }) => ({
      asset_id: original.asset_id,
      expected_version: original.version,
      text: revised,
    }));
    if (new Blob([JSON.stringify({ changes })]).size > 16 * 1024 * 1024) {
      error = m.rewrite_limit();
      return;
    }
    saving = true;
    error = message = "";
    resetting = false;
    try {
      const result = await data(
        api.client.POST("/api/v1/datasets/{dataset_id}/captions/rewrites", { params, body: { changes } }),
      );
      const { written, conflicts, skipped } = result.stats;
      const issues = new Set([...result.conflicts, ...result.skipped, ...result.failed].map((item) => item.asset_id));
      for (const row of entries) {
        row.checked = false;
        if (issues.has(row.original.asset_id)) {
          row.state = "skipped";
          row.reason = result.conflicts.some((item) => item.asset_id === row.original.asset_id)
            ? m.text_ai_conflict()
            : m.text_ai_removed();
        } else if (issues.size + written === entries.length) {
          row.state = "saved";
        }
      }
      if (conflicts || skipped) error = m.rewrite_conflicts({ written, conflicts, skipped });
      else message = m.prose_written({ count: written }) + " · " + m.text_ai_saved();
      await onwritten(result);
      if (!error && !waiting.length && !failed.length && !changed.length) {
        resetRun();
        onclose();
      }
    } catch (e) {
      error = apiErrorMessage(e);
    } finally {
      saving = false;
    }
  }
</script>

<Dialog.Root
  open
  onOpenChange={(open) => {
    if (!open && !locked) onclose();
  }}
>
  <Dialog.Content
    class="ai-form top-[6vh] flex h-[88vh] w-[min(1216px,95vw)] flex-col gap-0 overflow-hidden bg-bg1 p-0"
    data-testid="rewrite-dialog"
    escapeKeydownBehavior={locked ? "ignore" : "close"}
    interactOutsideBehavior="ignore"
    showCloseButton={!locked}
  >
    <header class="shrink-0 space-y-1.5 border-b border-line px-5 py-4 pr-12">
      <Dialog.Title class="text-base font-medium">{m.rewrite_title()}</Dialog.Title>
      <Dialog.Description class="text-xs leading-5 text-fg2">{m.rewrite_intro()}</Dialog.Description>
    </header>
    {#if editing}
      <Preferences ondefault={(value) => (form.preferences = value)} />
      <div class="border-t border-line px-5 py-3">
        <Button variant="ghost" size="sm" onclick={() => (editing = false)}><ArrowLeft />{m.text_ai_return()}</Button>
      </div>
    {:else}
      <div
        class="grid min-h-0 flex-1 grid-cols-[minmax(256px,28%)_minmax(0,1fr)] max-md:grid-cols-[minmax(210px,38%)_minmax(0,1fr)]"
      >
        <aside class="flex min-h-0 flex-col gap-4 overflow-y-auto border-r border-line p-4 text-xs">
          <fieldset disabled={started || locked} class="min-w-0 space-y-4">
            <label class="ai-field">
              {m.rewrite_scope()}
              <select data-testid="rewrite-scope" bind:value={form.scope} onchange={() => go(0)}>
                {#each Object.entries(scopes) as [key, title]}
                  <option value={key}>
                    {title()} · {started && key === form.scope
                      ? rows.length
                      : allowed[key as keyof typeof scopes].length}
                  </option>
                {/each}
              </select>
            </label>
            <label class="ai-field">
              {m.rewrite_preset()}
              <select
                data-testid="rewrite-preset"
                value={form.preset}
                onchange={(e) => preset(e.currentTarget.value as RewritePreset)}
              >
                {#each Object.entries(presets) as [key, labels]}<option value={key}>{labels[0]()}</option>{/each}
              </select>
            </label>
            <label class="ai-field">
              {m.rewrite_instruction()}<textarea
                rows="5"
                maxlength="2000"
                placeholder={m.rewrite_example()}
                bind:value={form.instruction}
                data-testid="rewrite-instruction"></textarea>
            </label>
          </fieldset>
          {#if services.loading && !started}<p role="status">{m.text_ai_loading()}</p>
          {:else if services.error && !started}<p role="alert" class="text-danger">
              {services.error}
              <Button size="sm" onclick={services.load}>{m.common_retry()}</Button>
            </p>
          {:else}<TextService
              providers={session.runProvider ? [session.runProvider] : services.items}
              bind:chosen={form.provider}
              bind:preferences={form.preferences}
              locked={started || locked}
              onedit={() => (editing = true)}
            />{/if}
          {#if started && !locked}
            <div class="flex flex-wrap gap-1">
              <Button
                variant={resetting ? "destructive" : "outline"}
                size="sm"
                class="h-auto min-h-6 whitespace-normal"
                data-testid="rewrite-reset"
                onclick={clear}
              >
                {resetting ? m.rewrite_discard() : m.rewrite_reset()}
              </Button>
              {#if resetting}<Button variant="ghost" size="sm" onclick={() => (resetting = false)}>
                  {m.common_cancel()}
                </Button>{/if}
            </div>
          {/if}
          {#if provider}
            <div class="mt-auto space-y-2 border-t border-line pt-3 leading-5 text-fg2">
              {#if running}
                <p role="status" data-testid="rewrite-progress">
                  {m.rewrite_progress(progress)}
                  {#if services.characters}· {m.text_ai_receiving({ count: services.characters })}{/if}
                </p>
                <div class="h-1 overflow-hidden rounded-sm bg-bg3">
                  <div
                    class="h-full origin-left bg-info"
                    style:transform={"scaleX(" + progress.done / progress.total + ")"}
                  ></div>
                </div>
                <Button
                  size="default"
                  class="w-full text-xs"
                  data-testid="rewrite-stop"
                  onclick={() => running?.abort()}
                >
                  {m.rewrite_stop()}
                </Button>
              {:else}
                {#if count || failed.length}
                  <p data-testid="rewrite-send">
                    {m.rewrite_send({ count: count || failed.length })}
                    {#if form.preset === "leakage"}{m.rewrite_terms()}{/if}
                  </p>
                {/if}
                {#if count}
                  {#if !started && count > 3}
                    <p class="wrap-anywhere text-fg2">{estimate(provider, 3)}</p>
                    <Button
                      variant="outline"
                      class="w-full text-xs"
                      disabled={!valid}
                      data-testid="rewrite-trial"
                      onclick={() => run("trial")}
                    >
                      {m.rewrite_trial()}
                    </Button>
                  {/if}
                  <p class="font-medium wrap-anywhere text-fg">{estimate(provider, count)}</p>
                  <Button
                    variant={started && selected.length ? "outline" : "primary"}
                    class="w-full text-xs"
                    data-testid="rewrite-run"
                    disabled={!valid}
                    onclick={() => run("rest")}
                  >
                    {started ? m.rewrite_more({ count }) : m.rewrite_run({ count })}
                  </Button>
                {/if}
                {#if failed.length}
                  <p class="wrap-anywhere text-fg">{estimate(provider, failed.length)}</p>
                  <Button
                    variant="outline"
                    class="w-full text-xs"
                    data-testid="rewrite-retry"
                    disabled={!valid}
                    onclick={() => run("retry")}
                  >
                    {m.rewrite_retry({ count: failed.length })}
                  </Button>
                {/if}
              {/if}
            </div>
          {/if}
        </aside>
        <section class="flex min-h-0 min-w-0 flex-col bg-bg0">
          <header class="flex shrink-0 flex-wrap items-center gap-3 border-b border-line bg-bg1 px-4 py-3 text-xs">
            <h3 class="font-medium">{started ? m.rewrite_review() : m.rewrite_before()}</h3>
            {#if started}<span class="text-fg2 tabular-nums" role="status" data-testid="rewrite-summary">
                {m.rewrite_summary({ changed: changed.length, same: same.length, failed: failed.length })}
              </span>
              {#if failed.length || onlyFailed}<label class="ml-auto">
                  <input
                    type="checkbox"
                    bind:checked={onlyFailed}
                    disabled={locked}
                    onchange={() => go(0)}
                  />{m.rewrite_failed()}
                </label>{/if}
            {:else}<span class="text-fg2 tabular-nums" data-testid="rewrite-count">{count}</span>{/if}
          </header>
          {#if message || error}<p
              class={["border-b border-line px-4 py-2 text-xs leading-5", error ? "text-warn" : "text-fg2"]}
              role="status"
              data-testid="rewrite-notice"
            >
              {error || message}
            </p>{/if}
          <div class="min-h-0 flex-1 overflow-y-auto px-4" bind:this={list}>
            {#if started}
              {#each showing.slice(offset, offset + pageSize) as row (row.original.asset_id)}
                <RewriteRowView
                  {row}
                  onchange={(patch) => Object.assign(row, patch)}
                  thumbnail={media(row.original.asset_id, 256)}
                  locked={saving}
                />
              {/each}
            {:else}
              {#each targets.slice(offset, offset + pageSize) as item (item.asset_id)}
                <div class="flex items-start gap-3 border-b border-line py-3">
                  <img
                    src={media(item.asset_id, 256)}
                    alt={item.name}
                    crossorigin="anonymous"
                    loading="lazy"
                    class="max-h-20 w-14 shrink-0 rounded-sm object-contain"
                  />
                  <div class="min-w-0">
                    <h4 class="truncate text-xs font-medium text-fg2">{item.name}</h4>
                    <p class="mt-1 text-[13px] leading-5 wrap-anywhere whitespace-pre-wrap">{item.text}</p>
                  </div>
                </div>
              {:else}<p class="p-6 text-center text-xs text-fg2">{m.rewrite_no_items()}</p>{/each}
            {/if}
          </div>
          {#if totalPages > 1}
            <div class="flex items-center justify-end gap-2 border-t border-line px-4 py-1 text-xs tabular-nums">
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={m.studio_triage_prev()}
                disabled={page === 0}
                onclick={() => go(page - 1)}
              >
                <ChevronLeft />
              </Button>
              {page + 1} / {totalPages}
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={m.studio_triage_next()}
                disabled={page + 1 >= totalPages}
                onclick={() => go(page + 1)}
              >
                <ChevronRight />
              </Button>
            </div>
          {/if}
        </section>
      </div>
      <footer class="flex shrink-0 flex-wrap items-center gap-3 border-t border-line px-5 py-3 text-xs">
        <span class="mr-auto min-w-0 max-w-full text-fg2" data-testid="studio-write-scope" data-kind="dataset">
          <bdi class="font-medium wrap-anywhere text-fg">{datasetName}</bdi> · {m.rewrite_private()}
        </span>
        {#if started}
          <label>
            <input
              data-testid="rewrite-all"
              type="checkbox"
              checked={!!changed.length && changed.length === selected.length}
              disabled={locked || !changed.length}
              onchange={(event) => {
                for (const row of changed) row.checked = event.currentTarget.checked;
              }}
            />{m.rewrite_select_all()}
          </label>
          <Button
            variant={selected.length ? "primary" : "outline"}
            class="text-xs"
            disabled={locked || !selected.length}
            data-testid="rewrite-apply"
            onclick={apply}
          >
            {m.rewrite_write({ count: selected.length })}
          </Button>
        {/if}
      </footer>
    {/if}
  </Dialog.Content>
</Dialog.Root>
