<script lang="ts">
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import Undo2Icon from "@lucide/svelte/icons/undo-2";
  import { createInfiniteQuery, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { recommendDatasetAnchors, type AnchorRecommendation } from "#lib/api/queries/knowledge.ts";
  import { diagnosticsConfigQuery } from "#lib/api/queries/system.ts";
  import { useTriageEvents, useTriageSettled } from "#lib/api/queries/triage-live.svelte.ts";
  import {
    CLEAN_REASONS,
    cleanItemsQuery,
    FILTER_MODELS,
    invalidateTriage,
    runTriageStage,
    triageKeys,
    triagePhase,
    triageSummaryQuery,
    type CleanReason,
    type StageRunRequest,
  } from "#lib/api/queries/triage.ts";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import { ModelGate } from "#lib/components/model-install/index.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import DeckCard from "#lib/components/triage/deck-card.svelte";
  import GroupStrip from "#lib/components/triage/group-strip.svelte";
  import KeyHints from "#lib/components/triage/key-hints.svelte";
  import ReferencePicker from "#lib/components/triage/reference-picker.svelte";
  import { toggleAt, useTriageKeys } from "#lib/components/triage/triage-keys.svelte.ts";
  import { TriageSession } from "#lib/components/triage/triage-session.svelte.ts";
  import TriageStatus from "#lib/components/triage/triage-status.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { Viewer, type ViewerItem } from "#lib/components/viewer/index.ts";
  import { CLEAN_BATCH, cleanBatches, cleanDecisions } from "#lib/domain/triage-groups.ts";
  import { currentGroup, groupStatus, keepOf } from "#lib/keys/triage.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 清洗段：用模型标出黑白图、线稿、角色不符的图，一批 8 张逐批确认。命中的图默认移除，数字键改为保留。
  // 移除的图进回收区，可以恢复。标题和阶段导航在 ../+layout.svelte。
  const api = useApi();
  const client = useQueryClient();
  const dataset = useDataset();
  const id = $derived(dataset.id);
  const filterId = $props.id();

  const MAX_REFERENCES = 20;
  type Filter = "filter_monochrome" | "filter_sketch" | "filter_character";
  type ReasonFilter = "all" | CleanReason;

  let running = $state(false);
  let modelsReady = $state(false);
  /** 就绪后点了“重新运行”：先显示运行选项。 */
  let configuring = $state(false);
  let reason = $state<ReasonFilter>("all");
  let filters = $state<Record<Filter, boolean>>({ filter_monochrome: true, filter_sketch: true, filter_character: false });
  let references = $state.raw<string[]>([]);
  let recommendedAnchors = $state.raw<readonly AnchorRecommendation[]>([]);
  let recommending = $state(false);
  let pickerOpen = $state(false);
  let viewerOpen = $state(false);
  let viewerIndex = $state(0);

  async function recommendReferences() {
    if (!modelsReady || running || recommending) return;
    recommending = true;
    try {
      const res = await recommendDatasetAnchors(api, id);
      const ids = (res.recommended_asset_ids?.length ? res.recommended_asset_ids : res.asset_ids ?? []).slice(0, MAX_REFERENCES);
      recommendedAnchors = res.recommendations ?? [];
      if (ids.length === 0) {
        toast(m.clean_recommend_empty());
        return;
      }
      references = ids;
      const msg =
        res.total_clusters > 0
          ? m.clean_recommend_done({
              count: ids.length,
              covered: res.clusters_covered?.length ?? 0,
              total: res.total_clusters,
            })
          : m.clean_recommend_done_simple({ count: ids.length });
      toast.success(msg);
    } catch (error) {
      toast.error(m.clean_recommend_failed({ reason: apiErrorMessage(error) }));
    } finally {
      recommending = false;
    }
  }

  const diagnostics = createQuery(() => diagnosticsConfigQuery(api));
  const summary = createQuery(() => triageSummaryQuery(api, id, "clean"));
  useTriageEvents(() => id, "clean");
  const phase = $derived(triagePhase(summary.data));
  useTriageSettled(() => id, () => phase);
  const ready = $derived(phase === "ready");
  const runId = $derived(summary.data?.run?.run_id ?? null);
  const counts = $derived(summary.data?.counts);
  const memberCount = $derived(dataset.stage("clean")?.input ?? dataset.detail?.member_count ?? 0);

  // ---- 运行选项 ----

  const modelKeys = $derived([...new Set((Object.keys(filters) as Filter[]).filter((key) => filters[key]).map((key) => FILTER_MODELS[key]))]);
  const modelHelp = {
    monochrome: m.clean_model_monochrome,
    completeness: m.clean_model_completeness,
    ccip: m.clean_model_ccip,
  };
  const modelTech = {
    monochrome: m.clean_model_monochrome_tech,
    completeness: m.clean_model_completeness_tech,
    ccip: m.clean_model_ccip_tech,
  };
  const anyFilter = $derived(filters.filter_monochrome || filters.filter_sketch || filters.filter_character);
  const runIssue = $derived(
    !anyFilter ? m.clean_need_filter() : filters.filter_character && references.length === 0 ? m.clean_need_references() : null,
  );
  const canRun = $derived(runIssue === null && modelsReady && diagnostics.data?.dedupEnabled === true);

  const runBody = $derived<StageRunRequest>({
    options: { ...filters, reference_asset_ids: filters.filter_character ? references : [] },
  });

  async function run() {
    if (running || !canRun) return;
    running = true;
    try {
      client.setQueryData(triageKeys.summary(id, "clean"), await runTriageStage(api, id, "clean", runBody));
      reason = "all";
      configuring = false;
      void invalidateTriage(client, id, "clean");
    } catch (error) {
      toast.error(m.triage_run_failed({ reason: apiErrorMessage(error) }));
    } finally {
      running = false;
    }
  }

  // ---- 卡组 ----

  const items = createInfiniteQuery(() => ({
    ...cleanItemsQuery(api, id, { reason: reason === "all" ? null : reason }),
    enabled: ready,
  }));
  const flagged = $derived(items.data?.pages.flatMap((page) => page.items) ?? []);
  const flaggedTotal = $derived(items.data?.pages[0]?.total ?? 0);
  const batches = $derived(cleanBatches(flagged));
  const batchById = $derived(new Map(batches.map((batch) => [batch.id, batch])));

  const session = new TriageSession({
    api,
    client,
    id: () => id,
    stage: "clean",
    runId: () => runId,
    groups: () => batches,
    key: () => `${id}:${runId ?? ""}:${reason}`,
    decisions: (group, keep) => {
      const batch = batchById.get(group);
      return batch ? cleanDecisions(batch, keep) : [];
    },
    serverUndoDepth: () => summary.data?.undo_depth ?? 0,
  });

  const triage = $derived(session.state);
  const focusBatch = $derived(currentGroup(triage));
  const batch = $derived(focusBatch ? batchById.get(focusBatch.id) : undefined);
  const keep = $derived(focusBatch ? keepOf(triage, focusBatch.id) : new Set<string>());
  const status = $derived(focusBatch ? groupStatus(triage, focusBatch.id) : "pending");
  const totalBatches = $derived(Math.max(Math.ceil(flaggedTotal / CLEAN_BATCH), batches.length));
  const finished = $derived(!!counts && counts.flagged > 0 && counts.pending_groups === 0);

  $effect(() => {
    if (triage.group >= batches.length - 2 && items.hasNextPage && !items.isFetchingNextPage) void items.fetchNextPage();
  });

  const reasonLabels: Record<CleanReason, () => string> = {
    monochrome: m.clean_reason_monochrome,
    rough: m.clean_reason_rough,
    filter_character: m.clean_reason_filter_character,
    unreadable: m.clean_reason_unreadable,
  };
  const reasonTone: Record<CleanReason, string> = {
    monochrome: "border-info/30 bg-info-12 text-info",
    rough: "border-warn/30 bg-warn-12 text-warn",
    filter_character: "border-danger/30 bg-danger-12 text-danger",
    unreadable: "border-danger/40 bg-danger-12 text-danger",
  };
  const reasonOptions = $derived([
    { value: "all" as const, label: m.clean_reason_all() },
    ...CLEAN_REASONS.map((value) => ({ value, label: reasonLabels[value]() })),
  ]);

  const workspace = useWorkspace();
  // Navigate by asset ID without changing any review decision.
  $effect(() => {
    const req = workspace.request;
    if (req?.to !== "clean" || req.dataset !== id || !req.ids?.length || summary.isPending || session.busy) return;
    if (reason !== "all") { reason = "all"; return; }
    if (ready && (items.isPending || items.isFetching)) return;
    const asset = req.ids[0]!;
    const group = batches.findIndex(row => row.items.includes(asset));
    if (group < 0 && ready && !items.isError && items.hasNextPage) {
      void items.fetchNextPage();
      return;
    }
    workspace.request = null;
    if (!ready || group < 0) { toast.info(m.ai_target_unavailable()); return; }
    session.dispatch({type:"goto", group});
    session.dispatch({type:"select", index:batches[group]!.items.indexOf(asset)});
  });
  const viewerItems = $derived<ViewerItem[]>(
    (batch?.members ?? []).map((member) => ({
      id: member.asset_id,
      name: member.name,
      src: api.resourceUrl(member.image_url),
      thumb: api.resourceUrl(member.thumbnail_url),
      width: member.width,
      height: member.height,
      meta: member.reasons.map((item) => reasonLabels[item as CleanReason]?.() ?? item).join(" · "),
    })),
  );

  function setAll(kept: boolean) {
    if (batch) session.dispatch({ type: "set", keep: kept ? batch.items : [] });
  }

  function preview() {
    if (!batch) return;
    viewerIndex = Math.max(0, triage.item);
    viewerOpen = true;
  }

  const group = m.keys_group_clean;
  const deckActive = () => ready && !configuring && batch !== undefined;
  useTriageKeys(session, {
    prefix: "clean",
    group,
    enabled: () => deckActive(),
    onpreview: preview,
    extra: () => [
      { id: "clean.keep-all", label: m.clean_keep_all, group, palette: true, when: deckActive, run: () => setAll(true) },
      { id: "clean.drop-all", label: m.clean_drop_all, group, palette: true, when: deckActive, run: () => setAll(false) },
      { id: "clean.rerun", label: m.triage_rerun, group, palette: true, when: () => ready && !configuring && !running && !session.busy, run: () => void (configuring = true) },
    ],
  });
</script>

{#snippet filterRow(key: Filter, label: string)}
  {@const descriptionId = `${filterId}-${key}`}
  {@const modelKey = FILTER_MODELS[key]}
  <div class="flex flex-col gap-1">
    <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
      <label class="flex items-center gap-2 text-sm text-fg">
        <Checkbox
          checked={filters[key]}
          onCheckedChange={(value) => (filters = { ...filters, [key]: value === true })}
          aria-describedby={filters[key] ? descriptionId : undefined}
          data-testid={`clean-${key}`}
        />
        {label}
      </label>
      {#if key === "filter_character" && filters[key]}
        <Button variant="outline" size="xs" onclick={() => (pickerOpen = true)} data-testid="clean-references">
          {references.length ? m.clean_references_picked({ count: references.length }) : m.clean_references_pick()}
        </Button>
        <Button
          variant="outline"
          size="xs"
          disabled={!modelsReady || running || recommending}
          onclick={() => void recommendReferences()}
          data-testid="clean-recommend-anchors"
        >
          {#if recommending}
            <LoaderCircleIcon class="size-3.5 animate-spin" data-icon="inline-start" />
            {m.clean_recommend_loading()}
          {:else}
            <SparklesIcon class="size-3.5" data-icon="inline-start" />
            {m.clean_recommend_anchors()}
          {/if}
        </Button>
      {/if}
    </div>
    {#if filters[key]}
      <!-- 判定参数对应 dedup/review_filter_models.py 和 review_filters.py。 -->
      <p id={descriptionId} class="ps-6 text-xs leading-5 text-fg2">
        {modelHelp[modelKey]()}
        {#if key === "filter_sketch" && filters.filter_monochrome}
          {m.clean_models_combined()}
        {/if}
      </p>
      <details class="ps-6 text-2xs text-fg3" data-testid={`clean-tech-${key}`}>
        <summary class="w-fit cursor-pointer select-none hover:text-fg2">{m.clean_tech_summary()}</summary>
        <p class="mt-0.5 font-mono leading-4 text-fg3">{modelTech[modelKey]()}</p>
      </details>
    {/if}
  </div>
{/snippet}

{#snippet runOptions()}
  <div class="flex w-full flex-col gap-3 rounded-lg border border-line bg-bg1 px-4 py-3" data-testid="clean-options">
    <div class="flex flex-col gap-2">
      {@render filterRow("filter_monochrome", m.clean_filter_monochrome())}
      {@render filterRow("filter_sketch", m.clean_filter_sketch())}
      {#if memberCount > 0}
        {@render filterRow("filter_character", m.clean_filter_character())}
      {:else}
        <p class="text-xs text-fg3" data-testid="clean-character-unavailable">{m.clean_character_unavailable()}</p>
      {/if}
    </div>
    {#if modelKeys.length}
      <ModelGate keys={modelKeys} block={false} bind:ready={modelsReady} title={m.clean_models_title()} />
    {/if}
    {#if diagnostics.isError || diagnostics.data?.dedupEnabled === false}
      <div class="flex items-center gap-2 text-xs text-warn" role="alert">
        <span>{diagnostics.isError ? m.dedup_model_status_unknown() : m.triage_disabled()}</span>
        <Button size="xs" variant="outline" onclick={() => diagnostics.refetch()}>{m.common_retry()}</Button>
      </div>
    {/if}
    {#if runIssue}<p class="text-xs text-warn" role="status" data-testid="clean-run-issue">{runIssue}</p>{/if}
  </div>
{/snippet}

<div class="flex min-h-0 flex-1 flex-col" data-testid="clean">
  {#if !ready || summary.isError || configuring}
    <TriageStatus
      {phase}
      summary={summary.data}
      error={summary.error}
      loading={summary.isPending}
      busy={running}
      {canRun}
      title={configuring ? m.clean_rerun_title() : m.clean_idle_title()}
      hint={configuring ? m.clean_rerun_body() : m.clean_idle_body()}
      runLabel={m.clean_run()}
      onrun={() => void run()}
      onretry={() => void summary.refetch()}
      oncancel={configuring ? () => (configuring = false) : undefined}
      options={runOptions}
    />
  {:else}
    <div class="flex h-10 flex-none items-center gap-3 border-b border-line bg-bg1/30 px-7" data-testid="clean-toolbar">
      <Segmented
        options={reasonOptions}
        value={reason}
        onchange={(next) => (reason = next)}
        label={m.clean_reason_filter()}
        size="sm"
        data-testid="clean-reason"
      />
      <span class="text-xs text-fg2 tabular-nums" data-testid="clean-progress">
        {m.clean_counts({ flagged: counts?.flagged ?? 0, pending: counts?.pending_groups ?? 0 })}
      </span>
      {#if session.pending > 0}<span class="text-2xs text-fg3" role="status">{m.triage_saving()}</span>{/if}
      <span class="grow"></span>
      <Button variant="ghost" size="sm" onclick={() => (configuring = true)} disabled={running || session.busy} data-testid="clean-rerun">
        <RotateCcwIcon />{m.triage_rerun()}
      </Button>
    </div>

    {#if items.isError}
      <div class="flex items-center gap-3 px-7 py-4 text-sm text-danger" role="alert">
        {m.triage_load_failed({ reason: apiErrorMessage(items.error) })}
        <Button variant="outline" size="sm" onclick={() => items.refetch()}>{m.common_retry()}</Button>
      </div>
    {:else if items.isPending}
      <span class="px-7 py-4 text-xs text-fg3" role="status">{m.triage_loading()}</span>
    {:else if batches.length === 0}
      <div class="flex flex-1 flex-col items-start justify-center gap-3 px-7" data-testid="clean-none">
        <h2 class="text-base font-medium">{reason === "all" ? m.clean_none_title() : m.clean_none_reason()}</h2>
        {#if reason === "all"}<p class="max-w-[520px] text-sm text-fg2">{m.clean_none_body()}</p>{/if}
        <Button variant="outline" href={`#/datasets/${encodeURIComponent(id)}/dedup`}>{m.clean_next_stage()}<ArrowRightIcon /></Button>
      </div>
    {:else}
      {#if finished}
        <div class="flex items-center gap-3 border-b border-ok/25 bg-ok-12/50 px-7 py-2 text-xs" role="status" data-testid="clean-done">
          <span class="font-medium text-ok">{m.clean_done_title()}</span>
          {#if counts}
            {@const removed = counts.rejected + counts.automatic_excluded}
            <span class="text-fg2">{m.triage_done_body({ kept: counts.input - removed, removed })}</span>
          {/if}
          <span class="grow"></span>
          <Button variant="primary" size="sm" href={`#/datasets/${encodeURIComponent(id)}/dedup`}>{m.clean_next_stage()}<ArrowRightIcon /></Button>
        </div>
      {/if}
      <div class="flex flex-none flex-wrap items-center gap-x-3 gap-y-1.5 px-7 pt-2.5 pb-1.5" data-testid="clean-deckbar">
        <h2 class="text-sm font-semibold tabular-nums" data-testid="clean-counter">
          {m.triage_group_counter({ n: triage.group + 1, total: totalBatches })}
        </h2>
        <span class="text-xs text-fg3">{m.clean_batch_hint({ count: CLEAN_BATCH })}</span>
        <span class="grow"></span>
        <Button variant="ghost" size="sm" onclick={() => setAll(true)} disabled={!batch}>{m.clean_keep_all()}</Button>
        <Button variant="ghost" size="sm" onclick={() => setAll(false)} disabled={!batch}>{m.clean_drop_all()}</Button>
        <Button variant="ghost" size="sm" onclick={() => session.undo()} disabled={session.undoing} data-testid="clean-undo">
          <Undo2Icon />{m.triage_undo()} <Kbd>Z</Kbd>
        </Button>
        <Button variant={finished ? "outline" : "primary"} size="sm" onclick={() => session.adopt()}
          disabled={!batch || session.undoing || (finished && status === "decided")} data-testid="clean-adopt">
          {finished ? m.triage_update() : m.triage_adopt()} <Kbd class="border-current/25 bg-transparent text-current shadow-none">Enter</Kbd>
        </Button>
      </div>
      <div class="px-7 pb-2"><GroupStrip state={triage} ongoto={(index) => session.dispatch({ type: "goto", group: index })} /></div>
      <div class="min-h-0 flex-1 overflow-y-auto px-7">
        {#if batch}
          <div class="grid max-w-[1240px] grid-cols-2 gap-3 md:grid-cols-4" data-testid="clean-deck">
            {#each batch.members as member, index (member.asset_id)}
              <DeckCard
                {index}
                src={api.resourceUrl(member.thumbnail_url)}
                alt={member.name}
                kept={keep.has(member.asset_id)}
                {status}
                focused={index === triage.item}
                failed={member.disposition === "failed"}
                onclick={() => toggleAt(session, index)}
              >
                {#snippet chips()}
                  {#each member.reasons as item (item)}
                    <span
                      class="rounded-sm border px-1.5 py-px text-2xs font-medium {reasonTone[item as CleanReason] ?? 'border-line2 bg-bg2 text-fg2'}"
                      data-testid="clean-reason-chip"
                    >
                      {reasonLabels[item as CleanReason]?.() ?? item}
                    </span>
                  {/each}
                {/snippet}
                {#snippet meta()}
                  <span class="font-mono text-2xs text-fg3 tabular-nums">{member.width}×{member.height}</span>
                {/snippet}
              </DeckCard>
            {/each}
          </div>
        {/if}
      </div>
      <div class="border-t border-line/70 px-7 py-2"><KeyHints count={batch?.members.length ?? 0} /></div>
    {/if}
  {/if}
</div>

<ReferencePicker
  bind:open={pickerOpen}
  dataset={id}
  value={references}
  max={MAX_REFERENCES}
  recommendations={recommendedAnchors}
  recommendDisabled={!modelsReady || running}
  onrecommended={(recs) => (recommendedAnchors = recs)}
  onsubmit={(ids) => (references = ids)}
/>
<Viewer datasetId={id} items={viewerItems} bind:index={viewerIndex} bind:open={viewerOpen} onclose={(index) => session.dispatch({ type: "select", index })} />
