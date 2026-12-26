<script lang="ts">
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import BanIcon from "@lucide/svelte/icons/ban";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import LockIcon from "@lucide/svelte/icons/lock";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onDestroy } from "svelte";
  import { toast } from "svelte-sonner";

  import { resolve } from "$app/paths";
  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { atlasQuery } from "#lib/api/queries/atlas.ts";
  import {
    captionBatchesQuery,
    captionsFromTagger,
    captionsQuery,
    proseCaptionsQuery,
    type CaptionsFromTaggerRequest,
  } from "#lib/api/queries/captions.ts";
  import { useCaptionEvents } from "#lib/api/queries/captions-live.svelte.ts";
  import { datasetKeys, datasetStageRunsQuery, updateDataset, type DatasetDetail, type DatasetKind } from "#lib/api/queries/datasets.ts";
  import {
    entityProfileToCharacterPrior,
    indexResolvedTags,
    datasetEntityProfile,
    knowledgeTarget,
    knowledgeEntityPriorQuery,
    normalizeResolveTags,
    resolvedTagsToLookup,
    resolveKnowledgeTagsQuery,
    tagResolveSignature,
  } from "#lib/api/queries/knowledge-studio.ts";
  import {
    cancelTagger,
    candidatesQuery,
    invalidateCandidates,
    runTagStage,
    taggerModelsQuery,
  } from "#lib/api/queries/tagger.ts";
  import { useCaptionFeedback } from "#lib/components/captions/batch-feedback.svelte.ts";
  import TagDiff from "#lib/components/captions/tag-diff.svelte";
  import { TAG_CATEGORY_LABEL, TAG_TEXT_CLASS } from "#lib/components/captions/tag-colors.ts";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import { ModelGate } from "#lib/components/model-install/index.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import DatasetStudio from "#lib/components/studio/dataset-studio.svelte";
  import ProseStudio from "#lib/components/studio/prose-studio.svelte";
  import { leakageTerms } from "#lib/components/studio/prose.ts";
  import {
    atlasClusterMap,
    buildCandidateScoreRows,
    otherNamesTooltip,
    primaryOtherName,
  } from "#lib/components/studio/semantic-helpers.ts";
  import { taggerModelGuide } from "#lib/components/tag/model-guidance.ts";
  import ThresholdSlider from "#lib/components/tag/threshold-slider.svelte";
  import SyncGalleryDialog from "#lib/components/tag/sync-gallery-dialog.svelte";
  import WriteDialog from "#lib/components/tag/write-dialog.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import { Kbd, KbdGroup } from "#lib/components/ui/kbd/index.ts";
  import { Progress } from "#lib/components/ui/progress/index.ts";
  import { categoryIndex, dedupe, normalizeTag, type CaptionMode } from "#lib/domain/captions.ts";
  import { distillSemanticTags } from "#lib/domain/distill.ts";
  import { blacklistOf, candidateCategoryLookup, withBlacklist } from "#lib/domain/studio.ts";
  import { readTrainingBrief } from "#lib/domain/training-brief.ts";
  import {
    activeCategories,
    categoryOptions,
    composeTags,
    fromTaggerRequest,
    indexCandidates,
    lastRunInterrupted,
    latestTagBatch,
    planTagging,
    roundThreshold,
    savedTagSettings,
    settingsPolicy,
    sliderCategories,
    thresholdMin,
    thresholdOverrides,
    THRESHOLD_MAX,
    THRESHOLD_STEP,
    type OutputCategory,
    type TagSettings,
  } from "#lib/domain/tag-plan.ts";
  import { DEFAULT_TAG_FORMAT, type SelectionModel, type TagFormat, type Thresholds } from "#lib/domain/tagger-select.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { isActiveJob, jobProgress } from "#lib/events/jobs.ts";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { useBindings } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  // 打标段：选模型 → 计算分数（tag 阶段运行，分数进缓存，不写 caption）→ 拖阈值，在浏览器里按候选分数
  // 实时重算每张图的标签、频率表和「相比现有 caption 改动几张」→ 预览写入（后端 dry-run）→ 写入，可撤销。
  // 设置不单独保存：打开页面时沿用最近一次打标写入的参数。
  const api = useApi();
  const client = useQueryClient();
  const workspace = useWorkspace();
  const dataset = useDataset();
  const jobs = useJobs();
  const keymap = useKeymap();
  const id = $derived(dataset.id);
  const image = useDatasetMedia(() => id);
  const feedback = useCaptionFeedback(() => id);
  useCaptionEvents(() => id);

  const MAX_MODELS = 8;
  const FREQUENCY_ROWS = 60;
  const SAMPLE_ROWS = 6;

  const taggerModels = createQuery(() => taggerModelsQuery(api));
  const batches = createQuery(() => captionBatchesQuery(api, id));
  // 只在模型就绪后的分支里读 caption 列表：默认的属性追踪下，列表先于就绪返回就不会再通知，预览一直是 0 / 0。
  const captions = createQuery(() => ({ ...captionsQuery(api, id), notifyOnChangeProps: "all" as const }));

  let selected = $state.raw<readonly string[]>([]);
  let overrides = $state.raw<Readonly<Record<string, Thresholds>>>({});
  let chosenCategories = $state.raw<readonly string[] | null>(null);
  let format = $state.raw<TagFormat>(DEFAULT_TAG_FORMAT);
  let mode = $state<CaptionMode>("merge");
  let view = $state<"tagger" | "studio" | "prose">("tagger");
  let focusAsset = $state<string | null>(null);
  let proseLocked = $state(false);
  const prose = createQuery(() => ({ ...proseCaptionsQuery(api, id), enabled: view === "prose" || (workspace.request?.to === "writeback" && workspace.request.dataset === id) }));
  let ready = $state(false);
  let showAll = $state(false);
  let writeOpen = $state(false);
  let initializedFor = "";

  // 模型表和批次历史都到了以后初始化一次：沿用最近一次打标写入的设置，否则选第一个已安装的模型。
  $effect(() => {
    const models = taggerModels.data;
    if (initializedFor === id || !models || batches.isPending) return;
    initializedFor = id;
    const known = new Set(models.map((model) => model.key));
    const latest = latestTagBatch(batches.data);
    const saved = latest ? savedTagSettings(latest.params) : null;
    if (saved && saved.models.every((key) => known.has(key))) {
      selected = saved.models;
      overrides = saved.thresholds;
      chosenCategories = saved.categories;
      format = saved.format;
      return;
    }
    const first = models.find((model) => model.installed) ?? models[0];
    selected = first ? [first.key] : [];
    overrides = {};
    chosenCategories = null;
    format = DEFAULT_TAG_FORMAT;
  });

  const installedKeys = $derived((taggerModels.data ?? []).filter((model) => model.installed).map((model) => model.key));
  const selectedInstalled = $derived(selected.filter((key) => installedKeys.includes(key)));
  const candidateModels = $derived(view === "studio" ? (selectedInstalled.length > 0 ? selectedInstalled : installedKeys) : selected);
  const candidatesEnabled = $derived(view === "studio" ? candidateModels.length > 0 : ready && selected.length > 0);
  const candidates = createQuery(() => ({
    ...candidatesQuery(api, id, candidateModels),
    enabled: candidatesEnabled,
  }));

  const index = $derived(candidates.data ? indexCandidates(candidates.data.candidates) : null);
  const models = $derived<readonly SelectionModel[]>(index?.models ?? []);
  const options = $derived(categoryOptions(models));
  const categories = $derived(activeCategories(options, chosenCategories));
  const stats = $derived(candidates.data?.candidates.stats);
  const floor = $derived(index?.floor ?? 0.01);
  const categoryOf = $derived(index ? categoryIndex(index.models.map((model) => model.tags)) : undefined);
  const studioCategoryOf = $derived(candidateCategoryLookup(candidates.data?.candidates.models));
  const entries = $derived(captions.data?.list.items ?? []);
  const trackEntries = $derived(view === "prose" ? prose.data?.list.items ?? [] : entries);
  const overlayCount = $derived(trackEntries.filter((item) => item.overlay).length);
  const names = $derived(new Map(trackEntries.map((item) => [item.asset_id, item.name])));
  const nameOf = (assetId: string) => names.get(assetId) ?? assetId;

  // 拖动滑块时设置立即变（数值跟手），重算按帧合并：每帧最多算一次。
  const draft = $derived<TagSettings>({ thresholds: thresholdOverrides(models, overrides), categories, format });
  let live = $state.raw<TagSettings | null>(null);
  let frame = 0;
  $effect(() => {
    void draft;
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      live = draft;
    });
  });
  onDestroy(() => cancelAnimationFrame(frame));
  const settings = $derived(live ?? draft);

  const composed = $derived(index && settings.categories?.length ? composeTags(index, settings) : null);
  const plan = $derived(
    composed ? planTagging(entries, composed, { mode, triggerWord: dataset.triggerWord, categoryOf }) : null,
  );
  const currentBlacklist = $derived(blacklistOf(dataset.detail?.config));
  const brief = $derived(readTrainingBrief(dataset.detail?.config));
  let viewDataset = $state("");
  $effect(() => {
    if (viewDataset === id) return;
    writeOpen = false;
    if (!dataset.detail) return;
    viewDataset = id;
    view = brief.annotationTarget === "prose" ? "prose" : "tagger";
    focusAsset = null;
    proseLocked = false;
  });
  const target = $derived(knowledgeTarget(brief, dataset.kind, dataset.triggerWord, dataset.name));
  const entityPrior = createQuery(() => knowledgeEntityPriorQuery(api, target.kind, target.tag));
  const profile = $derived(datasetEntityProfile(entityPrior.data, brief.unlistedOc));
  const characterPrior = $derived(entityProfileToCharacterPrior(profile));
  const atlas = createQuery(() => ({ ...atlasQuery(api, id), retry: false }));
  const clusterOf = $derived(atlasClusterMap(atlas.data?.atlas));
  const candidateScores = $derived(
    settings.categories?.length && (clusterOf || characterPrior?.looks.length)
      ? buildCandidateScoreRows(candidates.data?.candidates, entries, settings.format, settingsPolicy(settings))
      : null,
  );

  // 汇总待解析标签并对变化做防抖，拖动打标滑块时不频繁触发 /knowledge/tags/resolve。
  const rawTagsToResolve = $derived.by(() => {
    const bag: string[] = [...currentBlacklist, ...(characterPrior?.looks ?? []), ...(characterPrior?.outfit ?? [])];
    for (const item of entries) {
      for (const tag of item.tags) bag.push(tag);
    }
    for (const row of plan?.frequency ?? []) bag.push(row.tag);
    return normalizeResolveTags(bag);
  });
  const rawTagSignature = $derived(tagResolveSignature(rawTagsToResolve));
  let debouncedTags = $state.raw<readonly string[]>([]);
  let debouncedSignature = "";
  $effect(() => {
    const nextTags = rawTagsToResolve;
    const nextSig = rawTagSignature;
    if (nextSig === debouncedSignature) return;
    if (!debouncedSignature && nextTags.length > 0) {
      debouncedTags = nextTags;
      debouncedSignature = nextSig;
      return;
    }
    const timer = setTimeout(() => {
      debouncedTags = nextTags;
      debouncedSignature = nextSig;
    }, 200);
    return () => clearTimeout(timer);
  });

  const resolvedTags = createQuery(() =>
    resolveKnowledgeTagsQuery(api, debouncedTags, {
      datasetId: id,
      entityTag: target.tag,
    }),
  );
  const knowledgeLookup = $derived(resolvedTagsToLookup(resolvedTags.data, profile));
  const resolvedByTag = $derived(indexResolvedTags(resolvedTags.data));
  const protectedTerms = $derived(dataset.kind ? leakageTerms(entries, {
    kind: dataset.kind, brief, triggerWord: dataset.triggerWord, blacklist: currentBlacklist,
    knowledge: knowledgeLookup, characterPrior, categoryOf: studioCategoryOf,
  }, resolvedByTag) : currentBlacklist);

  const existingCaptionTexts = $derived(
    entries.map((item) => item.text || item.tags.join(", ")).filter(Boolean),
  );

  const semanticDistill = $derived(
    plan && dataset.kind
      ? distillSemanticTags({
          kind: dataset.kind,
          total: plan.total,
          entries: plan.frequency,
          captions:
            mode === "overwrite"
              ? undefined
              : existingCaptionTexts.length > 0
                ? existingCaptionTexts
                : undefined,
          triggerWord: dataset.triggerWord,
          blacklist: currentBlacklist,
          brief,
          knowledge: knowledgeLookup,
          characterPrior,
          clusterOf,
          candidateScores,
        })
      : null,
  );
  const pendingBlacklistCandidates = $derived(
    semanticDistill
      ? [
          ...semanticDistill.quadrants.absorb,
          ...semanticDistill.tagHygiene.filter((item) => item.actionKind === "remove_tag"),
        ].filter((item) => item.autoChecked && !item.blacklisted)
      : [],
  );
  const totalRecommendedForBlacklist = $derived(
    semanticDistill
      ? [
          ...semanticDistill.quadrants.absorb,
          ...semanticDistill.tagHygiene.filter((item) => item.actionKind === "remove_tag"),
        ].filter((item) => item.autoChecked).length
      : 0,
  );
  let blacklistingDistill = $state(false);
  const estimate = $derived(mode === "merge");
  const frequency = $derived(plan ? (showAll ? plan.frequency : plan.frequency.slice(0, FREQUENCY_ROWS)) : []);
  const maxFrequency = $derived(Math.max(1, plan?.frequency[0]?.count ?? 1));
  const request = $derived<CaptionsFromTaggerRequest | null>(
    models.length && categories.length ? fromTaggerRequest({ models, thresholds: overrides, categories, format, mode }) : null,
  );

  // ---- 模型和阈值 ----

  function toggleModel(key: string, on: boolean) {
    const next = new Set(selected);
    if (on) next.add(key);
    else next.delete(key);
    selected = (taggerModels.data ?? []).map((model) => model.key).filter((item) => next.has(item)).slice(0, MAX_MODELS);
  }

  const thresholdOf = (model: SelectionModel, category: string) =>
    overrides[model.key]?.[category] ?? model.default_thresholds[category] ?? 0;

  function setThreshold(model: SelectionModel, category: string, value: number) {
    overrides = { ...overrides, [model.key]: { ...overrides[model.key], [category]: roundThreshold(value) } };
  }

  function toggleCategory(category: OutputCategory, on: boolean) {
    const next = new Set(categories);
    if (on) next.add(category);
    else next.delete(category);
    chosenCategories = options.filter((item) => next.has(item));
  }

  // ---- 计算分数（tag 阶段运行） ----

  let runJobId = $state<string | null>(null);
  let starting = $state(false);
  const tagJob = $derived(jobs.active.find((job) => job.kind === "tagger.tag" && job.ref.dataset_id === id));
  const tagging = $derived(tagJob !== undefined);
  const progress = $derived(tagJob ? jobProgress(tagJob) : null);
  const tagRuns = createQuery(() => datasetStageRunsQuery(api, id, "tag"));
  const interrupted = $derived(lastRunInterrupted(tagRuns.data));

  useEvent("job.updated", ({ job }) => {
    if (job.kind !== "tagger.tag" || job.ref.dataset_id !== id || isActiveJob(job)) return;
    void invalidateCandidates(client, id);
    void client.invalidateQueries({ queryKey: datasetKeys.stageRuns(id, "tag") });
    if (job.status === "succeeded" && job.id === runJobId) toast.success(m.tag_run_done());
  });

  async function runTagger() {
    if (!selected.length || starting || tagging) return;
    starting = true;
    try {
      const run = await runTagStage(api, id, { models: [...selected] });
      runJobId = run.ref_id || null;
    } catch (error) {
      toast.error(m.tag_run_failed({ reason: apiErrorMessage(error) }));
    } finally {
      starting = false;
    }
  }

  async function cancelRun(jobId: string) {
    try {
      await cancelTagger(api, jobId);
    } catch (error) {
      toast.error(m.tag_cancel_failed({ reason: apiErrorMessage(error) }));
    }
  }

  // 候选或标注更新会产生新请求。确认框只允许提交实际预览过的那一份。
  const writeRequest = $derived.by(() => {
    if (!writeOpen || !request) return null;
    const versions: Record<string, string> = {};
    for (const item of entries) {
      if (item.version) versions[item.asset_id] = item.version;
    }
    return { ...request, expected_versions: versions };
  });

  async function refreshWriteInputs() {
    await Promise.all([captions.refetch({ throwOnError: true }), candidates.refetch({ throwOnError: true })]);
  }

  const previewWrite = (body: CaptionsFromTaggerRequest) =>
    captionsFromTagger(api, id, { ...body, dry_run: true, sample_limit: SAMPLE_ROWS });

  async function applyWrite(body: CaptionsFromTaggerRequest) {
    const result = await captionsFromTagger(api, id, { ...body, dry_run: false, sample_limit: 0 });
    feedback.written(result, m.tag_written({ count: result.stats.written }));
  }


  const needsTagging = $derived(ready && selected.length > 0 && !!stats?.missing_scores && !tagging);
  // 合并预估没有上次写入的来源信息。即使预计改动为 0，也要能用后端预览核对。
  const previewReady = $derived(ready && candidates.isSuccess && captions.isSuccess && request !== null && !!plan?.planned);
  const canWrite = () => view === "tagger" && previewReady && !writeOpen;
  const group = m.keys_group_tag;
  useBindings("page", () => [
    {
      id: "tag.write",
      keys: "mod+enter",
      label: m.tag_key_write,
      group,
      palette: true,
      when: canWrite,
      run: () => (writeOpen = true),
    },
    {
      id: "tag.run",
      label: m.tag_key_run,
      group,
      palette: true,
      when: () => view === "tagger" && ready && selected.length > 0 && !tagging,
      run: () => void runTagger(),
    },
  ]);

  $effect(() => {
    const req = workspace.request;
    if (!req || !["studio", "prose", "audit", "rewrite", "tag", "thresholds", "writeback"].includes(req.to) || req.dataset !== id || viewDataset !== id) return;
    if (proseLocked) {
      workspace.request = null;
      toast.info(m.ai_finish_prose());
      return;
    }
    if (req.to === "writeback") {
      // Keep the current track whenever it has changes. The shortcut only
      // locates the existing review trigger and never starts a write.
      if (captions.isPending || prose.isPending) return;
      workspace.request = null;
      if (overlayCount) return;
      if (entries.some((item) => item.overlay)) view = "studio";
      else if (prose.data?.list.items.some((item) => item.overlay)) view = "prose";
      else toast.info(captions.isError || prose.isError ? m.ai_target_unavailable() : m.ai_no_private_annotations());
      return;
    }
    if(req.to==="audit" || req.to==="rewrite"){
      view=req.to==="audit"?"studio":"prose";
      return;
    }
    view = req.to === "studio" || req.to === "prose" ? req.to : "tagger";
    if (req.to !== "studio" || !req.ids?.length) workspace.request = null;
  });
  const viewOptions = $derived([
    { value: "tagger" as const, label: m.tag_view_tagger() },
    { value: "studio" as const, label: m.tag_view_studio() },
    { value: "prose" as const, label: m.prose_track() },
  ]);
  const modes = [
    { value: "merge" as const, label: m.tag_mode_merge() },
    { value: "overwrite" as const, label: m.tag_mode_overwrite() },
    { value: "fill_empty" as const, label: m.tag_mode_fill_empty() },
  ];
  const modeHint = { merge: m.tag_mode_merge_hint, overwrite: m.tag_mode_overwrite_hint, fill_empty: m.tag_mode_fill_empty_hint };
  const KIND_LABEL: Readonly<Record<DatasetKind, () => string>> = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  };
  const formatDelta = (delta: number) => (delta > 0 ? `+${delta}` : delta < 0 ? `−${-delta}` : "");

  async function blacklistRecommended() {
    if (!semanticDistill || !pendingBlacklistCandidates.length || blacklistingDistill) return;
    blacklistingDistill = true;
    try {
      const additions = pendingBlacklistCandidates.map((item) => item.tag);
      const latestDetail = client.getQueryData<DatasetDetail>(datasetKeys.detail(id));
      const baseConfig = latestDetail?.config ?? dataset.detail?.config;
      const merged = dedupe([...blacklistOf(baseConfig), ...additions]);
      const updated = await updateDataset(api, id, { config: withBlacklist(baseConfig, merged), expected_config: baseConfig ?? {} });
      client.setQueryData(datasetKeys.detail(id), updated);
      void client.invalidateQueries({ queryKey: datasetKeys.list() });
      const batch = updated.blacklist_batch_id;
      toast.success(m.tag_distill_blacklisted_done({ count: additions.length }), batch ? {
        action: {label:m.captions_undo(),onClick:()=> void feedback.undo(batch)},
      } : undefined);
    } catch (error) {
      toast.error(m.tag_distill_blacklisted_failed({ reason: apiErrorMessage(error) }));
    } finally {
      blacklistingDistill = false;
    }
  }
</script>

{#snippet section(title: string)}
  <h3 class="text-sm font-semibold text-fg">{title}</h3>
{/snippet}

<div class="@container/tag flex min-h-0 flex-1 flex-col overflow-hidden" data-testid="tag-page">
  <div class="flex flex-none flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-4 py-1" data-testid="tag-subbar">
    <fieldset class="flex min-w-0 disabled:opacity-60" disabled={proseLocked}>
      <Segmented
        options={viewOptions}
        value={view}
        onchange={(next) => (view = next)}
        label={m.tag_view_label()}
        size="sm"
        class="h-row items-stretch gap-1 overflow-visible rounded-none border-0 bg-transparent p-0 [&>button]:text-sm [&>button[aria-pressed=true]]:shadow-none"
        data-testid="tag-view-mode"
      />
    </fieldset>
    <span class="text-xs text-fg2" data-testid="tag-edit-scope">{m.tag_edit_scope()}</span>
    <div class={cn(
      "ml-auto flex min-w-0 items-center gap-2 empty:hidden",
      view === "studio" && dataset.triggerWord && "basis-full @min-[1100px]/tag:flex-1",
    )}>
      {#if view === "studio" && dataset.triggerWord}
        <span class="mr-auto min-w-0 text-xs text-fg2" title={dataset.triggerWord} data-testid="tag-studio-trigger">
          {m.tag_trigger_pinned()} <span class="font-mono break-all text-tag-character">{dataset.triggerWord}</span>
        </span>
      {/if}
      {#if overlayCount > 0}
        {#key id + ":" + view}
          <SyncGalleryDialog {id} track={view === "prose" ? "prose" : "tags"} count={overlayCount} disabled={proseLocked} {nameOf} />
        {/key}
      {/if}
      {#if view !== "tagger"}
        <Button variant="ghost" size="sm" href={resolve("/datasets/[id]/atlas", { id })} data-testid="tag-studio-atlas">
          {m.tag_next_stage()}<ArrowRightIcon data-icon="inline-end" />
        </Button>
      {/if}
    </div>
  </div>

  {#if view === "tagger"}
    <div class="flex min-h-0 flex-1 overflow-hidden">
      <aside class="flex min-h-0 w-[min(320px,36%)] min-w-[276px] flex-none flex-col overflow-hidden border-r border-line bg-bg1" aria-label={m.tag_settings()}>
    <div class="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto p-4">
      <section class="flex flex-col gap-2">
        {@render section(m.tag_models())}
        {#if taggerModels.isError}
          <p class="text-xs text-danger" role="alert">{apiErrorMessage(taggerModels.error)}</p>
        {:else if taggerModels.isPending}
          <p class="text-xs text-fg3" role="status">{m.tag_loading()}</p>
        {:else}
          <ul class="-mx-1 divide-y divide-line" data-testid="tag-models">
            {#each taggerModels.data ?? [] as model (model.key)}
              {@const on = selected.includes(model.key)}
              {@const guide = taggerModelGuide(model.key)}
              <li>
                <label class="flex cursor-pointer items-start gap-2 px-1 py-2 text-sm transition-colors hover:bg-bg2">
                  <Checkbox
                    checked={on}
                    disabled={!on && selected.length >= MAX_MODELS}
                    onCheckedChange={(next) => toggleModel(model.key, next === true)}
                    aria-label={model.key}
                    data-model={model.key}
                    class="mt-0.5"
                  />
                  <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                    <div class="flex items-center gap-1.5">
                      <span class={cn("min-w-0 flex-1 font-medium", on ? "text-fg" : "text-fg2")}>{guide.title}</span>
                      {#if model.gated}<LockIcon class="size-3 flex-none text-fg3" aria-label={m.tag_model_gated()} />{/if}
                      {#if !model.installed}<span class="flex-none text-2xs text-fg3">{m.tag_model_missing()}</span>{/if}
                    </div>
                    <span class="text-xs text-fg2">{guide.description}</span>
                  </div>
                </label>
              </li>
            {/each}
          </ul>
          {#if (taggerModels.data?.length ?? 0) > 0}
            <details class="text-xs text-fg3" data-testid="tag-models-tech">
              <summary class="cursor-pointer select-none hover:text-fg2">{m.tag_model_tech_details()}</summary>
              <ul class="mt-1.5 flex flex-col gap-1 font-mono">
                {#each taggerModels.data ?? [] as model (model.key)}
                  <li class="flex flex-col border-t border-line/60 pt-1 first:border-t-0 first:pt-0">
                    <span class="text-fg2">{model.key}</span>
                    {#if model.repo}<span class="truncate text-fg3">{model.repo}</span>{/if}
                  </li>
                {/each}
              </ul>
            </details>
          {/if}
        {/if}
      </section>

      {#if models.length}
        <section class="flex flex-col gap-3" data-testid="tag-thresholds">
          {@render section(m.tag_thresholds())}
          {#each models as model (model.key)}
            <div class="flex flex-col gap-3">
              {#if models.length > 1}<span class="font-mono text-2xs text-fg2">{model.key}</span>{/if}
              {#each sliderCategories(model) as category (category)}
                {@const fallback = model.default_thresholds[category] ?? 0}
                <ThresholdSlider
                  label={TAG_CATEGORY_LABEL[category]()}
                  tone={TAG_TEXT_CLASS[category]}
                  value={thresholdOf(model, category)}
                  defaultValue={fallback}
                  min={thresholdMin(category, fallback, floor)}
                  max={THRESHOLD_MAX}
                  step={THRESHOLD_STEP}
                  muted={!categories.includes(category)}
                  onchange={(value) => setThreshold(model, category, value)}
                  testid={`tag-threshold-${model.key}-${category}`}
                />
              {/each}
            </div>
          {/each}
        </section>

        <section class="flex flex-col gap-2">
          {@render section(m.tag_categories())}
          <p class="text-xs text-fg2">{m.tag_categories_hint()}</p>
          <div class="flex flex-wrap gap-x-3 gap-y-1.5" data-testid="tag-categories">
            {#each options as category (category)}
              <label class="flex cursor-pointer items-center gap-1.5 text-xs">
                <Checkbox
                  checked={categories.includes(category)}
                  onCheckedChange={(next) => toggleCategory(category, next === true)}
                  data-category={category}
                />
                <span class={TAG_TEXT_CLASS[category]}>{TAG_CATEGORY_LABEL[category]()}</span>
              </label>
            {/each}
          </div>
          {#if !categories.length}<p class="text-xs text-warn">{m.tag_categories_none()}</p>{/if}
        </section>

        <section class="flex flex-col gap-2">
          {@render section(m.tag_format())}
          <label class="flex cursor-pointer items-center gap-2 text-xs">
            <Checkbox
              checked={format.underscore_to_space}
              onCheckedChange={(next) => (format = { ...format, underscore_to_space: next === true })}
            />
            {m.tag_format_spaces()}
          </label>
          <label class="flex cursor-pointer items-center gap-2 text-xs">
            <Checkbox
              checked={format.escape_parens}
              onCheckedChange={(next) => (format = { ...format, escape_parens: next === true })}
            />
            {m.tag_format_escape()}
          </label>
        </section>
      {/if}

      <section class="flex flex-col gap-2">
        {@render section(m.tag_mode())}
        <Segmented options={modes} value={mode} onchange={(next) => (mode = next)} label={m.tag_mode()} size="sm" data-testid="tag-mode" />
        <p class="text-xs text-fg2">{modeHint[mode]()}</p>
        {#if dataset.triggerWord}
          <p class="text-xs break-all text-fg2" data-testid="tag-trigger">
            {m.tag_trigger_pinned()} <span class="font-mono text-tag-character">{dataset.triggerWord}</span>
          </p>
        {/if}
      </section>
    </div>

    <div class="flex flex-none flex-col gap-2 border-t border-line bg-bg1 px-4 py-3 empty:hidden">
      {#if needsTagging}
        <Button variant="primary" class="h-row" disabled={starting} onclick={runTagger} data-testid="tag-run">
          {m.tag_run()}
        </Button>
      {/if}
      {#if previewReady}
        <Button variant={needsTagging || tagging || !plan?.changes.length ? "outline" : "primary"}
          class="h-row" disabled={!canWrite()} onclick={() => (writeOpen = true)} data-testid="tag-write">
          {m.tag_write()}
          <span aria-hidden="true">
            <KbdGroup>{#each formatChord("mod+enter", keymap.isMac) as part}<Kbd class="border-current/25 bg-transparent text-current shadow-none">{part}</Kbd>{/each}</KbdGroup>
          </span>
        </Button>
      {/if}
      {#if latestTagBatch(batches.data)}
        <div class="flex flex-wrap justify-between gap-1">
          <Button variant="ghost" size="sm" onclick={() => (view = "studio")} data-testid="tag-open-studio">
            {m.tag_open_studio()}<ArrowRightIcon data-icon="inline-end" />
          </Button>
          <Button variant="ghost" size="sm" href={resolve("/datasets/[id]/atlas", { id })}>
            {m.tag_next_stage()}<ArrowRightIcon data-icon="inline-end" />
          </Button>
        </div>
      {/if}
    </div>
  </aside>

  <div class="@container flex min-w-0 flex-1 flex-col gap-4 overflow-y-auto px-5 py-4">
    <ModelGate keys={selected} block={false} bind:ready title={m.tag_gate_title()} />

    {#if !selected.length && taggerModels.isSuccess}
      <p class="text-sm text-fg2" data-testid="tag-no-model">{m.tag_pick_model()}</p>
    {:else if ready}
      <section class="flex min-h-control flex-none items-center gap-3" data-testid="tag-scores">
        {#if tagJob}
          {@const jobId = tagJob.id}
          <LoaderCircleIcon class="size-3.5 flex-none animate-spin text-fg3" />
          <div class="flex min-w-0 flex-1 flex-col gap-1.5">
            <span class="text-xs text-fg2">
              {m.tag_running({ done: tagJob.current ?? 0, total: tagJob.total ?? 0 })}
            </span>
            <Progress value={(progress ?? 0) * 100} max={100} />
          </div>
          {#key jobId}
            <Button variant="ghost" size="sm" onclick={() => void cancelRun(jobId)}>{m.tag_cancel()}</Button>
          {/key}
        {:else}
          <span class="min-w-0 flex-1 text-sm text-fg2 tabular-nums" role="status">
            {#if candidates.isError}
              <span class="text-danger" role="alert">{apiErrorMessage(candidates.error)}</span>
            {:else if !stats}
              {m.tag_loading()}
            {:else if !stats.total}
              {m.tag_scores_empty()}
            {:else if stats.missing_scores}
              {m.tag_scores_missing({ count: stats.missing_scores, total: stats.total })}
            {:else if stats.ok}
              {m.tag_scores_ready({ count: stats.ok })}
            {:else}
              {m.tag_scores_unavailable()}
            {/if}
            {#if previewReady && plan}
              <span class="text-fg" data-testid="tag-preview-status"> · {m.tag_scores_preview({ count: plan.changes.length })}</span>
            {/if}
            {#if stats && stats.decode_error + stats.unreadable + stats.unavailable > 0}
              <span class="text-fg3"> · {m.tag_scores_unreadable({ count: stats.decode_error + stats.unreadable + stats.unavailable })}</span>
            {/if}
          </span>
          {#if !needsTagging && (stats?.total || candidates.isError)}
            <Button variant="ghost" size="sm" disabled={starting} onclick={runTagger} data-testid="tag-run">
              {stats?.ok ? m.tag_run_again() : m.tag_run()}
            </Button>
          {/if}
        {/if}
      </section>
      {#if stats?.ok || stats?.missing_scores}
        <p class="-mt-3 text-xs text-fg2" data-testid="tag-run-hint">{m.tag_run_hint()}</p>
      {/if}
      {#if interrupted && !tagging}
        <p class="-mt-2 text-xs text-warn" role="status" data-testid="tag-interrupted">{m.tag_run_interrupted()}</p>
      {/if}

      {#if previewReady && plan}
        <section
          class="flex flex-none flex-wrap items-baseline gap-x-6 gap-y-1 border-y border-line py-3"
          data-testid="tag-stats"
        >
          {#snippet stat(label: string, value: string, testid: string, count: number, tone = "text-fg")}
            <div class="flex items-baseline gap-2" data-testid={testid} data-count={count}>
              <span class="text-xs text-fg2">{label}</span>
              <span class={cn("text-base font-semibold tabular-nums", tone)}>{value}</span>
            </div>
          {/snippet}
          {@render stat(
            estimate ? m.tag_stat_changed_estimate() : m.tag_stat_changed(),
            m.tag_stat_of({ count: plan.changes.length, total: plan.total }),
            "tag-changed",
            plan.changes.length,
          )}
          {@render stat(m.tag_stat_average(), plan.averageTags.toFixed(1), "tag-average", plan.averageTags)}
          {@render stat(
            m.tag_stat_added(),
            plan.added > 0 ? `+${plan.added}` : "0",
            "tag-added",
            plan.added,
            plan.added > 0 ? "text-ok" : "text-fg3",
          )}
          {@render stat(
            m.tag_stat_removed(),
            plan.removed > 0 ? `−${plan.removed}` : "0",
            "tag-removed",
            plan.removed,
            plan.removed > 0 ? "text-danger" : "text-fg3",
          )}
        </section>
        {#if estimate}<p class="-mt-2 text-xs text-fg2">{m.tag_estimate_hint()}</p>{/if}
        {#if plan.skipped}<p class="-mt-2 text-xs text-fg2">{m.tag_skipped({ count: plan.skipped })}</p>{/if}

        <section class="flex flex-none flex-col gap-2">
          <div class="flex items-baseline gap-3">
            {@render section(m.tag_frequency())}
            <span class="text-2xs text-fg3 tabular-nums">{m.tag_frequency_count({ count: plan.frequency.length })}</span>
          </div>
          {#if semanticDistill && plan.frequency.length}
            {#if semanticDistill.naturalLanguageMode}
              <div
                class="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-2"
                data-testid="tag-distill-summary"
              >
                <p class="min-w-0 flex-1 text-xs text-fg2" data-testid="tag-nl-mode-banner">
                  {m.studio_nl_mode_banner()}
                </p>
                <Button variant="ghost" size="sm" onclick={() => (view = "studio")} data-testid="tag-distill-studio">
                  {m.tag_distill_open_studio()}
                </Button>
              </div>
            {:else}
              {@const previewTags = pendingBlacklistCandidates.slice(0, 6).map((item) => item.tag)}
              {@const interferenceTotal = semanticDistill.creatorGroups.counts.interference + semanticDistill.tagHygiene.length}
              <div
                class="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-2"
                data-testid="tag-distill-summary"
              >
                <div class="flex min-w-0 flex-auto basis-72 flex-col gap-1">
                  <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span class="text-xs font-medium text-fg">
                      {m.tag_distill_title({ kind: KIND_LABEL[semanticDistill.kind]() })}
                    </span>
                    <span class="text-xs text-fg2 tabular-nums">
                      {m.studio_creator_groups_summary({
                        kind: KIND_LABEL[semanticDistill.kind](),
                        bind: semanticDistill.creatorGroups.counts.bindToTrigger,
                        keep: semanticDistill.creatorGroups.counts.keepForPrompt,
                        interference: interferenceTotal,
                      })}
                    </span>
                    {#if semanticDistill.counts.imageExclusions > 0}
                      <span class="text-xs text-danger tabular-nums">
                        {m.tag_distill_antipattern_alert({ count: semanticDistill.counts.imageExclusions })}
                      </span>
                    {/if}
                  </div>
                  {#if previewTags.length > 0}
                    <p class="truncate text-xs text-fg2" title={previewTags.join(", ")}>
                      {m.tag_distill_preview_tags({ tags: previewTags.join(", ") })}
                    </p>
                  {:else if totalRecommendedForBlacklist > 0}
                    <p class="text-xs text-fg3">{m.tag_distill_all_blacklisted()}</p>
                  {:else}
                    <p class="text-xs text-fg3">{m.tag_distill_none()}</p>
                  {/if}
                </div>
                <div class="flex flex-wrap items-center gap-2">
                  {#if pendingBlacklistCandidates.length > 0}
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={blacklistingDistill}
                      onclick={() => void blacklistRecommended()}
                      data-testid="tag-distill-blacklist"
                    >
                      <BanIcon class="size-3" />
                      {m.tag_distill_add_blacklist({ count: pendingBlacklistCandidates.length })}
                    </Button>
                  {/if}
                  <Button variant="ghost" size="sm" onclick={() => (view = "studio")} data-testid="tag-distill-studio">
                    {m.tag_distill_open_studio()}
                  </Button>
                </div>
              </div>
            {/if}
          {/if}
          {#if plan.frequency.length}
            <ol class="grid gap-x-6 @min-[560px]:grid-cols-2" data-testid="tag-frequency">
              {#each frequency as row (row.tag)}
                {@const resolved = resolvedByTag.get(normalizeTag(row.tag))}
                {@const otherName = primaryOtherName(resolved, row.tag)}
                <li
                  class="relative grid h-row grid-cols-[minmax(0,1fr)_auto_3.5rem] items-center gap-2 overflow-hidden border-b border-line px-2 text-sm"
                  data-tag={row.tag}
                  data-count={row.count}
                  data-delta={row.delta}
                  title={otherNamesTooltip(row.tag, resolved)}
                >
                  <span
                    aria-hidden="true"
                    class="pointer-events-none absolute inset-y-0.5 left-0 w-full origin-left rounded-[3px] bg-bg2/85"
                    style:transform="scaleX({Math.min(1, row.count / maxFrequency)})"
                  ></span>
                  <span class={cn("relative flex min-w-0 items-baseline gap-1.5", TAG_TEXT_CLASS[row.category])}>
                    <span class="truncate">{row.tag}</span>
                    {#if otherName}
                      <span class="max-w-[45%] flex-none truncate text-2xs text-fg3">{otherName}</span>
                    {/if}
                  </span>
                  <span class="relative font-mono text-fg2 tabular-nums">{row.count}</span>
                  <span class={cn("relative text-right font-mono text-xs font-medium tabular-nums", row.delta > 0 ? "text-ok" : row.delta < 0 ? "text-danger" : "text-fg3")}>
                    {formatDelta(row.delta)}
                  </span>
                </li>
              {/each}
            </ol>
            {#if plan.frequency.length > FREQUENCY_ROWS}
              <Button variant="ghost" size="xs" class="self-start" onclick={() => (showAll = !showAll)}>
                {showAll ? m.tag_frequency_less() : m.tag_frequency_all({ count: plan.frequency.length })}
              </Button>
            {/if}
          {:else}
            <p class="text-xs text-fg3">{m.tag_frequency_empty()}</p>
          {/if}
        </section>

        <section class="flex flex-none flex-col gap-2 pb-4">
          {@render section(m.tag_samples())}
          {#if plan.changes.length}
            <ul class="divide-y divide-line" data-testid="tag-samples">
              {#each plan.changes.slice(0, SAMPLE_ROWS) as change (change.asset_id)}
                <li class="flex items-center gap-3 py-2">
                  <img
                    crossorigin="anonymous"
                    src={image(change.asset_id,256)}
                    alt=""
                    class="size-14 flex-none bg-bg1 object-contain"
                    loading="lazy"
                  />
                  <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span class="truncate font-mono text-2xs text-fg2">{nameOf(change.asset_id)}</span>
                    <TagDiff added={change.added} removed={change.removed} />
                  </div>
                </li>
              {/each}
            </ul>
          {:else}
            <p class="text-xs text-fg3" data-testid="tag-no-changes">{m.tag_no_changes()}</p>
          {/if}
        </section>
      {:else if index && !categories.length}
        <p class="text-xs text-fg3">{m.tag_categories_none()}</p>
      {:else if captions.isError}
        <p class="text-xs text-danger" role="alert">{apiErrorMessage(captions.error)}</p>
      {:else if stats?.ok && plan?.skipped && captions.isSuccess}
        <p class="text-xs text-fg3">{m.tag_skipped({ count: plan.skipped })}</p>
      {/if}
    {/if}
      </div>
    </div>
  {:else if view === "prose"}
    {#key id}
      <ProseStudio ownerId={id} items={prose.data?.list.items} tags={entries} terms={protectedTerms}
        datasetName={dataset.detail?.name ?? id}
        initialAsset={focusAsset} bind:locked={proseLocked} error={prose.error ?? captions.error}
        retry={() => Promise.all([prose.refetch(), captions.refetch()])} />
    {/key}
  {:else}
    {#key id}
      <DatasetStudio
        onfocusAsset={(assetId) => (focusAsset = assetId)}
        datasetId={id}
        datasetName={dataset.detail?.name ?? id}
        datasetKind={dataset.kind}
        triggerWord={dataset.triggerWord}
        datasetConfig={dataset.detail?.config}
        {captions}
        {batches}
        categoryOf={studioCategoryOf}
        {brief}
        knowledge={knowledgeLookup}
        {resolvedByTag}
        {characterPrior}
        {clusterOf}
        {candidateScores}
      />
    {/key}
  {/if}
</div>

<WriteDialog bind:open={writeOpen} request={writeRequest} {nameOf} preview={previewWrite} apply={applyWrite} refresh={refreshWriteInputs} />
