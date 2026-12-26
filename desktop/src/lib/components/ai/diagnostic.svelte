<script lang="ts">
  import X from "@lucide/svelte/icons/x";
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import Arrow from "@lucide/svelte/icons/arrow-up-right";
  import Search from "@lucide/svelte/icons/search";
  import { tick } from "svelte";
  import { toast } from "svelte-sonner";
  import { data } from "#lib/api/client.ts";
  import { useApi } from "#lib/api/context.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useWorkspace } from "./workspace.svelte.ts";
  import { errorMessage } from "./labels.ts";
  import GuideLink from "./guide-link.svelte";
  import InspectionExclusions from "./inspection-exclusions.svelte";
  import { guides, searchGuides } from "./guide.ts";
  import { openGuide } from "./open-guide.ts";
  import { usable, type Schema } from "./model.ts";

  const api = useApi();
  const jobs = useJobs();
  const workspace = useWorkspace();
  const dataset = $derived(workspace.route?.dataset_id);
  let result = $state.raw<Schema["DatasetInspection"]>();
  let datasetCount = $state<number>();
  let refresh = $state(0);
  let textReady = $state(false);
  let busy = $state(false);
  let error = $state("");
  let query = $state("");
  const links = $derived(textReady && !query.trim() ? ["audit", "rewrite", ...searchGuides(query, !!dataset)] as const : searchGuides(query, !!dataset));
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
  let review = $state.raw<{
    dataset: string;
    stage: "collect" | "tag" | "export";
    origin: "user" | "auto";
    ids: string[];
    trigger: HTMLButtonElement;
  } | null>(null);
  let refreshButton = $state<HTMLElement | null>(null);
  $effect(() => {
    if (!workspace.open || review?.dataset !== dataset) review = null;
  });

  function openGroup(group: Schema["InspectionGroup"], trigger: HTMLButtonElement) {
    if (group.kind !== "auto" && group.kind !== "user") return openGuide(workspace, "studio", dataset, group.asset_ids);
    const stage = group.stage;
    if (!dataset || !stage || stage === "atlas" || !group.asset_ids.length) {
      toast.info(m.ai_target_unavailable());
      return;
    }
    if (stage === "clean" || stage === "dedup") {
      return openGuide(workspace, stage, dataset, group.asset_ids, undefined, group.kind === "auto");
    }
    // Other stages have no review deck. Keep the current page and its selection intact.
    workspace.request = null;
    review = { dataset, stage, origin: group.kind, ids: group.asset_ids, trigger };
  }

  async function backToInspection() {
    const trigger = review?.trigger;
    review = null;
    await tick();
    (trigger?.isConnected ? trigger : refreshButton)?.focus();
  }
  $effect(() => {
    const id = dataset;
    const lens = workspace.lens;
    void refresh;
    const controller = new AbortController();
    const signal = controller.signal;
    error = "";
    busy = true;
    result = undefined;
    datasetCount = undefined;
    textReady = false;
    if (id) {
      // Both endpoints read local state only. A settings failure cannot hide inspection results.
      void data(api.client.GET("/api/v1/ai/services", { signal }))
        .then(({ items }) => {
          if (!signal.aborted) textReady = items.some((p) => p.capabilities.includes("text") && usable(p));
        })
        .catch(() => {});
    }
    void (async () => {
      try {
        if (id) {
          const reply = await data(
            api.client.GET("/api/v1/datasets/{dataset_id}/inspection", {
              params: { path: { dataset_id: id }, query: { lens } },
              signal,
            }),
          );
          if (!signal.aborted) result = reply;
        } else {
          const reply = await data(api.client.GET("/api/v1/datasets", { signal }));
          if (!signal.aborted) datasetCount = reply.items.length;
        }
      } catch (e) {
        if (!signal.aborted) error = errorMessage(e);
      } finally {
        if (!signal.aborted) busy = false;
      }
    })();
    return () => controller.abort();
  });
  useEvent("dataset.updated", (e) => {
    if (!dataset || e.dataset_id === dataset) refresh++;
  });
  useEvent("resync", () => refresh++);
</script>

<aside class="flex h-full min-h-0 min-w-0 flex-col bg-bg1" aria-label={m.ai_diagnostics()} data-testid="ai-diagnostics">
  <header class="flex shrink-0 items-center gap-2 border-b border-line px-4 py-3">
    <div class="min-w-0 flex-1">
      <h2 class="truncate text-sm font-medium">{m.ai_diagnostics()}</h2>
      <p class="truncate text-2xs text-fg3">{m.ai_local_only()}</p>
    </div>
    {#if !review}
      <Button bind:ref={refreshButton} variant="ghost" size="icon" aria-label={m.ai_refresh()} disabled={busy} onclick={() => refresh++}>
        <RefreshCw />
      </Button>
    {/if}
    <Button variant="ghost" size="icon" aria-label={m.common_close()} onclick={() => workspace.close()}><X /></Button>
  </header>
  {#if review && review.dataset === dataset}
    <InspectionExclusions dataset={review.dataset} stage={review.stage} origin={review.origin} ids={review.ids}
      title={`${labels[review.origin]()} · ${stages[review.stage]()}`} onback={backToInspection} onchanged={() => refresh++} />
  {/if}
  <div hidden={!!review} class="min-h-0 flex-1 space-y-5 overflow-y-auto p-5 text-xs">
    {#if error}<p role="alert" class="text-danger">{error}</p>{/if}
    {#if !dataset}
      <section class="space-y-2">
        <h3 class="font-medium">{m.ai_diagnostics_ready()}</h3>
        <p class="leading-relaxed text-fg2">{m.ai_diagnostics_no_dataset()}</p>
        <div class="flex flex-wrap items-center gap-x-3 tabular-nums">
          {#if datasetCount != null}<GuideLink
              to="home"
              label={m.ai_diagnostics_dataset_count({ count: datasetCount })}
            />{/if}
          {#if jobs.loaded}<GuideLink to="jobs" label={m.ai_diagnostics_jobs({ count: jobs.active.length })} />{/if}
        </div>
      </section>
    {:else if result}
      <section class="space-y-3" data-testid="inspection-funnel">
        <h3 class="truncate text-sm font-medium">{workspace.route?.name}</h3>
        <div class="flex items-end justify-between border-b border-line pb-3">
          <p class="text-fg2">
            {m.ai_diagnostics_members()}<strong class="mt-1 block text-xl font-medium text-fg tabular-nums">
              {result.member_count}
            </strong>
          </p>
          <p class="text-right text-fg2">
            {m.ai_diagnostics_exportable()}<strong class="mt-1 block text-xl font-medium text-gold tabular-nums">
              {result.output_count}
            </strong>
          </p>
        </div>
        <h4 class="sr-only">{m.ai_diagnostics_funnel()}</h4>
        {#each result.stages as stage (stage.stage)}
          <button
            class="flex w-full items-center gap-2 rounded-sm text-left hover:text-gold"
            onclick={() => openGuide(workspace, stage.stage, dataset)}
          >
            <span class="w-14 shrink-0">{stages[stage.stage]()}</span>
            <span class="h-1.5 min-w-5 flex-1 overflow-hidden rounded-sm bg-bg3">
              <span
                class="block h-full bg-gold"
                style:width={(result.member_count ? Math.min(100, (stage.output / result.member_count) * 100) : 0) +
                  "%"}
              ></span>
            </span>
            {#if stage.excluded}<span class="text-2xs text-fg3">
                {m.ai_diagnostics_excluded({ count: stage.excluded })}
              </span>{/if}
            {#if stage.stale}<span class="text-2xs text-warn">{m.ai_diagnostics_stale()}</span>{/if}
            <span class="min-w-10 text-right tabular-nums text-fg2">{stage.output}/{stage.input}</span>
          </button>
        {/each}
      </section>
      <section class="space-y-2">
        <h3 class="font-medium">{m.ai_diagnostics_clues()}</h3>
        {#if result.output_count === 0}<GuideLink to="export" {dataset} label={m.ai_diagnostics_no_output()} />{/if}
        {#if workspace.blockers?.length}<GuideLink
            to="export"
            {dataset}
            label={m.ai_diagnostics_blockers({ count: workspace.blockers.length })}
          />{/if}
        <div class="divide-y divide-line border-y border-line">
          {#each result.groups as group (group.kind + group.stage)}
            <button
              type="button"
              class="flex w-full items-center gap-2 py-2.5 text-left hover:text-gold"
              data-testid={"inspection-" + group.kind}
              data-stage={group.stage}
              onclick={(event) => openGroup(group, event.currentTarget)}
            >
              <span class="min-w-0 flex-1">
                {labels[group.kind]()}{#if group.stage && group.stage !== "atlas"}
                  · {stages[group.stage]()}{/if}
              </span>
              {#if group.asset_ids.length < group.count}<span class="text-2xs text-fg3">
                  {m.ai_diagnostics_limited({ count: group.asset_ids.length })}
                </span>{/if}
              <strong class="font-medium tabular-nums">{group.count}</strong>
              <Arrow class="size-3.5 text-fg3" />
            </button>
          {:else}
            {#if result.output_count && !workspace.blockers?.length}<p class="py-2 text-fg2">
                {m.ai_diagnostics_ok()}
              </p>{/if}
          {/each}
        </div>
        <p class="text-2xs leading-relaxed text-fg3">
          {m.ai_diagnostics_evidence({
            sizes: result.sizes_known,
            tags: result.tags_read,
          })}{#if result.output_count && !result.score_coverage_known}<br
            />{m.ai_diagnostics_scores_unknown()}{/if}{#if result.atlas_status === "stale"}<br
            />{m.ai_diagnostics_atlas_stale()}{:else if result.atlas_status === "unavailable"}<br
            />{m.ai_diagnostics_atlas_unavailable()}{/if}
        </p>
      </section>
    {:else if busy}<p class="py-8 text-center text-fg3">{m.ai_diagnostics_loading()}</p>{/if}
    <section class="space-y-2 border-t border-line pt-4">
      <h3 class="font-medium">{m.ai_diagnostics_direct()}</h3>
      <label class="flex items-center gap-2 rounded-md border border-line2 bg-bg0 px-2.5 focus-within:border-gold">
        <Search class="size-3.5 shrink-0 text-fg3" /><input
          type="search"
          bind:value={query}
          placeholder={m.ai_diagnostics_search()}
          aria-label={m.ai_diagnostics_search()}
          class="h-8 min-w-0 flex-1 bg-transparent outline-none"
          data-testid="inspection-search"
        />
      </label>
      <div class="grid grid-cols-2 gap-x-3 gap-y-1">
        {#each links as key (key)}<GuideLink
            to={key}
            {dataset}
            primary={textReady && !query.trim() && (key === "audit" || key === "rewrite")}
            label={guides[key][0]()}
          />{:else}<p class="col-span-2 py-2 text-fg3">
            {m.ai_diagnostics_no_results()}
          </p>{/each}
      </div>
      {#if !query.trim() && !textReady}<GuideLink to="ai" />{/if}
    </section>
  </div>
</aside>
