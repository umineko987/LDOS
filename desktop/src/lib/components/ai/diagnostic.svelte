<script lang="ts">
  import ArrowLeft from "@lucide/svelte/icons/arrow-left";
  import ChevronRight from "@lucide/svelte/icons/chevron-right";
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import X from "@lucide/svelte/icons/x";
  import { tick } from "svelte";
  import { toast } from "svelte-sonner";

  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Sheet from "#lib/components/ui/sheet/index.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  import GuideLink from "./guide-link.svelte";
  import InspectionExclusions from "./inspection-exclusions.svelte";
  import { errorMessage } from "./labels.ts";
  import type { Schema } from "./model.ts";
  import { openGuide } from "./open-guide.ts";
  import { useWorkspace } from "./workspace.svelte.ts";

  type Group = Schema["InspectionGroup"];
  const stages = {
    collect: m.stage_collect,
    clean: m.stage_clean,
    dedup: m.stage_dedup,
    tag: m.stage_tag,
    export: m.stage_export,
  };
  const labels = {
    auto: m.ai_diagnostics_auto,
    user: m.ai_diagnostics_user,
    untagged: m.ai_diagnostics_untagged,
    scored_only: m.ai_diagnostics_scored_only,
    low_resolution: m.ai_diagnostics_low_resolution,
    outlier: m.ai_diagnostics_outlier,
    tags_unavailable: m.ai_diagnostics_tags_unavailable,
    image_conflict: m.ai_diagnostics_image_conflict,
  };

  const api = useApi();
  const workspace = useWorkspace();
  const dataset = $derived(workspace.route?.dataset_id);
  const scope = $derived(workspace.inspectionStage);
  let result = $state.raw<Schema["DatasetInspection"]>();
  let refresh = $state(0);
  let busy = $state(false);
  let error = $state("");
  let refreshButton = $state<HTMLElement | null>(null);
  let summary: HTMLDivElement;
  let review = $state.raw<{
    dataset: string;
    stage: "collect" | "tag" | "export";
    origin: "user" | "auto";
    ids: string[];
    trigger: HTMLButtonElement;
  } | null>(null);

  const groups = $derived.by(() => {
    const exclusions: Group[] = [];
    const issues: Group[] = [];
    for (const group of result?.groups ?? []) {
      if (group.kind === "auto" || group.kind === "user") {
        if (!scope || scope === group.stage) exclusions.push(group);
      } else if (!scope) issues.push(group);
    }
    return { exclusions, issues };
  });

  const gaps = $derived.by(() => {
    const notes: string[] = [];
    if (!result) return notes;
    for (const stage of result.stages) {
      if (stage.stale && (!scope || scope === stage.stage)) {
        notes.push(m.ai_diagnostics_stale({ stage: stages[stage.stage]() }));
      }
    }
    if (scope || !result.output_count) return notes;
    if (result.sizes_known < result.output_count || result.tags_read < result.output_count) {
      notes.push(m.ai_diagnostics_evidence({ sizes: result.sizes_known, tags: result.tags_read, total: result.output_count }));
    }
    if (!result.score_coverage_known) notes.push(m.ai_diagnostics_scores_unknown());
    if (result.atlas_status === "none") notes.push(m.ai_diagnostics_atlas_none());
    if (result.atlas_status === "stale") notes.push(m.ai_diagnostics_atlas_stale());
    if (result.atlas_status === "unavailable") notes.push(m.ai_diagnostics_atlas_unavailable());
    return notes;
  });

  function openGroup(group: Group, trigger: HTMLButtonElement) {
    if (!dataset || !group.asset_ids.length) return toast.info(m.ai_target_unavailable());
    if (group.kind !== "auto" && group.kind !== "user") return openGuide(workspace, "studio", dataset, group.asset_ids);
    const stage = group.stage;
    if (!stage || stage === "atlas") return toast.info(m.ai_target_unavailable());
    if (stage === "clean" || stage === "dedup") {
      return openGuide(workspace, stage, dataset, group.asset_ids, group.kind === "auto");
    }
    // Keep the IDs and origin from the clicked row even as the overview refreshes.
    workspace.request = null;
    review = { dataset, stage, origin: group.kind, ids: group.asset_ids, trigger };
  }

  async function backToInspection() {
    const trigger = review?.trigger ?? summary.querySelector<HTMLButtonElement>("button[data-stage]");
    review = null;
    workspace.inspectionStage = undefined;
    await tick();
    (trigger?.isConnected ? trigger : refreshButton)?.focus();
  }

  $effect(() => {
    const id = dataset;
    if (!workspace.open || !id) {
      review = null;
      return;
    }
    const lens = workspace.lens;
    void refresh;
    const controller = new AbortController();
    const { signal } = controller;
    error = "";
    busy = true;
    void (async () => {
      try {
        const reply = await data(api.client.GET("/api/v1/datasets/{dataset_id}/inspection", {
          params: { path: { dataset_id: id }, query: { lens } },
          signal,
        }));
        if (!signal.aborted) result = reply;
      } catch (cause) {
        if (!signal.aborted) {
          result = undefined;
          error = errorMessage(cause);
        }
      } finally {
        if (!signal.aborted) busy = false;
      }
    })();
    return () => controller.abort();
  });
  useEvent("dataset.updated", (event) => {
    if (event.dataset_id === dataset) refresh++;
  });
  useEvent("resync", () => refresh++);
</script>

{#snippet groupRow(group: Group)}
  <button
    type="button"
    class="flex min-h-row w-full items-center gap-2 px-1.5 py-1.5 text-left transition-colors hover:bg-bg2 focus-visible:outline-offset-[-2px] active:bg-bg3 disabled:text-fg3"
    data-testid={"inspection-" + group.kind}
    data-stage={group.stage}
    disabled={busy}
    onclick={(event) => openGroup(group, event.currentTarget)}
  >
    <span class="min-w-0 flex-1 wrap-anywhere">
      {!scope && group.stage && group.stage !== "atlas" ? `${stages[group.stage]()} · ${labels[group.kind]()}` : labels[group.kind]()}
    </span>
    {#if group.asset_ids.length < group.count}
      <span class="text-2xs text-fg3">{m.ai_diagnostics_limited({ count: group.asset_ids.length })}</span>
    {/if}
    <span class="shrink-0 tabular-nums">{m.ai_diagnostics_count({ count: group.count })}</span>
    <ChevronRight class="size-3.5 shrink-0 text-fg3" aria-hidden="true" />
  </button>
{/snippet}

<aside class="flex h-full min-h-0 min-w-0 flex-col bg-bg1" aria-label={m.ai_diagnostics()} data-testid="ai-diagnostics">
  <header class="flex shrink-0 items-center gap-2 border-b border-line px-4 py-2">
    <Sheet.Title class="shrink-0 font-medium">{m.ai_diagnostics()}</Sheet.Title>
    <span class="min-w-0 flex-1 truncate text-xs text-fg3" title={workspace.route?.name}>{workspace.route?.name}</span>
    {#if !review}
      <Button bind:ref={refreshButton} variant="ghost" size="icon" aria-label={m.ai_refresh()} disabled={busy} onclick={() => refresh++}>
        <RefreshCw />
      </Button>
    {/if}
    <Button variant="ghost" class="gap-2 px-1" aria-label={m.common_close()} onclick={() => workspace.close()}>
      <kbd class="font-mono text-2xs text-fg3" aria-hidden="true">Esc</kbd><X />
    </Button>
  </header>
  {#if review && review.dataset === dataset}
    <InspectionExclusions dataset={review.dataset} stage={review.stage} origin={review.origin} ids={review.ids}
      title={`${labels[review.origin]()} · ${stages[review.stage]()}`} onback={backToInspection} onchanged={() => refresh++} />
  {/if}
  <div bind:this={summary} hidden={!!review} class="min-h-0 flex-1 overflow-y-auto px-4 pb-4 text-sm" aria-busy={busy}>
    {#if scope}
      <Button variant="ghost" size="sm" class="mt-2" onclick={backToInspection}>
        <ArrowLeft />{m.ai_diagnostics_review_back()}
      </Button>
    {/if}
    {#if error}
      <div class="flex items-center justify-between gap-2 py-3" role="alert">
        <span class="wrap-anywhere text-danger">{error}</span>
        <Button variant="outline" size="sm" onclick={() => refresh++}>{m.common_retry()}</Button>
      </div>
    {:else if !result && busy}
      <p role="status" class="py-4 text-xs text-fg2">{m.ai_diagnostics_loading()}</p>
    {/if}
    {#if result && !scope}
      <div class="flex items-center justify-between gap-3 py-3" data-testid="inspection-summary">
        <span class="text-fg2">{m.ai_diagnostics_retained()}</span>
        <strong class="font-medium tabular-nums">{result.output_count} / {m.ai_diagnostics_count({ count: result.member_count })}</strong>
      </div>
    {/if}
    {#if !scope && (result?.output_count === 0 || workspace.blockers?.length)}
      <div class="flex flex-col items-start gap-1 pb-2">
        {#if result?.output_count === 0}<GuideLink to="export" {dataset} label={m.ai_diagnostics_no_output()} />{/if}
        {#if workspace.blockers?.length}
          <GuideLink to="export" {dataset} label={m.ai_diagnostics_blockers({ count: workspace.blockers.length })} />
        {/if}
      </div>
    {/if}
    {#if result && (scope || groups.exclusions.length)}
      <section data-testid="inspection-exclusion-groups">
        <h3 class={scope ? "py-3 font-medium" : "sr-only"}>
          {scope ? `${stages[scope]()} · ${m.ai_diagnostics_exclusions()}` : m.ai_diagnostics_exclusions()}
        </h3>
        <div class="divide-y divide-line border-y border-line">
          {#each groups.exclusions as group (group.kind + group.stage)}
            {@render groupRow(group)}
          {:else}
            <p role="status" class="py-2 text-xs text-fg2">{m.ai_diagnostics_review_empty()}</p>
          {/each}
        </div>
      </section>
    {/if}
    {#if result && !scope && result.output_count > 0}
      <section class="mt-4" data-testid="inspection-issues">
        <h3 class="mb-1.5 text-xs font-medium text-fg2">{m.ai_diagnostics_issues()}</h3>
        {#if groups.issues.length}
          <div class="divide-y divide-line border-y border-line">
            {#each groups.issues as group (group.kind)}
              {@render groupRow(group)}
            {/each}
          </div>
        {:else if !gaps.length && !workspace.blockers?.length}
          <p class="text-xs text-fg2">{m.ai_diagnostics_ok()}</p>
        {/if}
      </section>
    {/if}
    {#if gaps.length}
      <ul class="mt-3 space-y-1 text-xs text-fg2" data-testid="inspection-evidence">
        {#each gaps as note (note)}<li>{note}</li>{/each}
      </ul>
    {/if}
  </div>
</aside>
