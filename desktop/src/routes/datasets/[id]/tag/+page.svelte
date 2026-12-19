<script lang="ts">
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import BanIcon from "@lucide/svelte/icons/ban";
  import HardDriveUploadIcon from "@lucide/svelte/icons/hard-drive-upload";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import LockIcon from "@lucide/svelte/icons/lock";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onDestroy } from "svelte";
  import { toast } from "svelte-sonner";

  import { resolve } from "$app/paths";
  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { atlasQuery } from "#lib/api/queries/atlas.ts";
  import {
    assetThumbnailPath,
    captionBatchesQuery,
    captionsFromTagger,
    captionsQuery,
    invalidateCaptions,
    syncCaptionsToGallery,
    proseCaptionsQuery,
    type CaptionsFromTaggerRequest,
    type CaptionSyncToGalleryResponse,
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
  import ProseDiff from "#lib/components/studio/prose-diff.svelte";
  import { leakageTerms } from "#lib/components/studio/prose.ts";
  import {
    atlasClusterMap,
    buildCandidateScoreRows,
    effectiveTagThreshold,
    otherNamesTooltip,
    primaryOtherName,
  } from "#lib/components/studio/semantic-helpers.ts";
  import { taggerModelGuide } from "#lib/components/tag/model-guidance.ts";
  import ThresholdSlider from "#lib/components/tag/threshold-slider.svelte";
  import WriteDialog from "#lib/components/tag/write-dialog.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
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
  import { useBindings, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  // 打标段：选模型 → 计算分数（tag 阶段运行，分数进缓存，不写 caption）→ 拖阈值，在浏览器里按候选分数
  // 实时重算每张图的标签、频率表和「相比现有 caption 改动几张」→ 预览写入（后端 dry-run）→ 写入，可撤销。
  // 设置不单独保存：打开页面时沿用最近一次打标写入的参数。
  const api = useApi();
  const client = useQueryClient();
  const dataset = useDataset();
  const jobs = useJobs();
  const keymap = useKeymap();
  const id = $derived(dataset.id);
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
  const prose = createQuery(() => ({ ...proseCaptionsQuery(api, id), enabled: view === "prose" }));
  let ready = $state(false);
  let showAll = $state(false);
  let writeOpen = $state(false);
  let frozenWriteRequest = $state.raw<CaptionsFromTaggerRequest | null>(null);
  let syncTrack = $state<"tags" | "prose">("tags");
  let syncOpen = $state(false);
  let syncLoading = $state(false);
  let syncApplying = $state(false);
  let syncError = $state<string | null>(null);
  let syncPreview = $state.raw<CaptionSyncToGalleryResponse | null>(null);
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
  const overlayCount = $derived((view === "prose" ? prose.data?.list.items ?? [] : entries).filter((item) => item.overlay).length);
  const names = $derived(new Map(entries.map((item) => [item.asset_id, item.name])));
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
  let viewDataset = "";
  $effect(() => {
    if (viewDataset === id || !dataset.detail) return;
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
  const candidateScores = $derived(buildCandidateScoreRows(candidates.data?.candidates, entries, format));
  const activeThreshold = $derived(effectiveTagThreshold(candidates.data?.candidates, overrides));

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
          activeThreshold,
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

  // ---- 写入（冻结预览时的 expected_versions 防止并发覆盖，W01） ----

  function openWriteDialog() {
    if (!request) return;
    const versions: Record<string, string> = {};
    for (const item of entries) {
      if (item.version) versions[item.asset_id] = item.version;
    }
    frozenWriteRequest = Object.keys(versions).length ? { ...request, expected_versions: versions } : request;
    writeOpen = true;
  }

  const previewWrite = (body: CaptionsFromTaggerRequest) =>
    captionsFromTagger(api, id, { ...body, dry_run: true, sample_limit: SAMPLE_ROWS });

  async function applyWrite(body: CaptionsFromTaggerRequest) {
    const result = await captionsFromTagger(api, id, { ...body, dry_run: false, sample_limit: 0 });
    feedback.written(result, m.tag_written({ count: result.stats.written }));
  }

  // 显式同步当前轨道，确认时校验预览版本。

  async function openSyncDialog() {
    syncTrack = view === "prose" ? "prose" : "tags";
    syncOpen = true;
    syncLoading = true;
    syncError = null;
    syncPreview = null;
    try {
      syncPreview = await syncCaptionsToGallery(api, id, { dry_run: true, sample_limit: SAMPLE_ROWS }, syncTrack);
    } catch (error) {
      syncError = apiErrorMessage(error);
    } finally {
      syncLoading = false;
    }
  }

  const syncPendingChanges = $derived(syncPreview ? syncPreview.stats.changed + syncPreview.stats.new : 0);

  async function confirmSyncToGallery() {
    if (syncApplying || !syncPreview || syncPendingChanges === 0) return;
    syncApplying = true;
    syncError = null;
    try {
      const result = await syncCaptionsToGallery(api, id, { dry_run: false, sample_limit: 0, preview_token: syncPreview.preview_token }, syncTrack);
      syncOpen = false;
      void invalidateCaptions(client, id);
      const { written, conflicts, failed } = result.stats;
      if (conflicts > 0 || failed > 0) {
        toast.warning(m.tag_sync_gallery_done_partial({ written, conflicts, failed }));
      } else {
        toast.success(m.tag_sync_gallery_done({ written }));
      }
    } catch (error) {
      syncPreview = null;
      syncError = isApiError(error) && error.code === "sync_preview_changed" ? m.tag_sync_gallery_changed() : apiErrorMessage(error);
    } finally {
      syncApplying = false;
    }
  }

  useOverlay(() => syncOpen, { id: "tag-sync-gallery" });

  const canWrite = () => view === "tagger" && request !== null && plan !== null && !writeOpen;
  const group = m.keys_group_tag;
  useBindings("page", () => [
    {
      id: "tag.write",
      keys: "mod+enter",
      label: m.tag_key_write,
      group,
      palette: true,
      when: canWrite,
      run: () => openWriteDialog(),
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
      const updated = await updateDataset(api, id, { config: withBlacklist(baseConfig, merged) });
      client.setQueryData(datasetKeys.detail(id), updated);
      void client.invalidateQueries({ queryKey: datasetKeys.list() });
      toast.success(m.tag_distill_blacklisted_done({ count: additions.length }));
    } catch (error) {
      toast.error(m.tag_distill_blacklisted_failed({ reason: apiErrorMessage(error) }));
    } finally {
      blacklistingDistill = false;
    }
  }
</script>

{#snippet section(title: string)}
  <h3 class="text-2xs font-medium tracking-wide text-fg3 uppercase">{title}</h3>
{/snippet}

<div class="flex min-h-0 flex-1 flex-col overflow-hidden" data-testid="tag-page">
  <div class="flex flex-none flex-wrap items-center gap-3 border-b border-line bg-bg1/40 px-7 py-2" data-testid="tag-subbar">
    <fieldset class="min-w-0 disabled:opacity-60" disabled={proseLocked}>
    <Segmented
      options={viewOptions}
      value={view}
      onchange={(next) => (view = next)}
      label={m.tag_view_label()}
      size="sm"
      data-testid="tag-view-mode"
    />
    </fieldset>
    {#if view === "studio"}
      {#if dataset.triggerWord}
        <span class="text-xs text-fg3" data-testid="tag-studio-trigger">
          {m.tag_trigger_pinned()} <span class="font-mono text-tag-character">{dataset.triggerWord}</span>
        </span>
      {/if}
    {/if}
    <div class="ml-auto flex items-center gap-2">
      {#if overlayCount > 0}
        <Button variant="outline" size="xs" disabled={proseLocked} onclick={() => void openSyncDialog()} data-testid="tag-sync-gallery">
          <HardDriveUploadIcon data-icon="inline-start" />{view === "prose" ? m.prose_sync({ count: overlayCount }) : m.tag_sync_gallery_action({ count: overlayCount })}
        </Button>
      {/if}
      {#if view !== "tagger"}
        <Button variant="ghost" size="xs" href={resolve("/datasets/[id]/atlas", { id })} data-testid="tag-studio-atlas">
          {m.tag_next_stage()}<ArrowRightIcon data-icon="inline-end" />
        </Button>
      {/if}
    </div>
  </div>

  {#if view === "tagger"}
    <div class="flex min-h-0 flex-1 overflow-hidden">
      <aside class="flex min-h-0 w-[304px] flex-none flex-col overflow-hidden border-r border-line bg-bg1/50" aria-label={m.tag_settings()}>
    <div class="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-5 py-5">
      <section class="flex flex-col gap-2">
        {@render section(m.tag_models())}
        {#if taggerModels.isError}
          <p class="text-xs text-danger" role="alert">{apiErrorMessage(taggerModels.error)}</p>
        {:else if taggerModels.isPending}
          <p class="text-xs text-fg3" role="status">{m.tag_loading()}</p>
        {:else}
          <ul class="flex flex-col gap-2" data-testid="tag-models">
            {#each taggerModels.data ?? [] as model (model.key)}
              {@const on = selected.includes(model.key)}
              {@const guide = taggerModelGuide(model.key)}
              <li>
                <label class="flex cursor-pointer items-start gap-2 rounded-sm px-1 py-1 text-xs hover:bg-bg2/60">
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
                      <span class={cn("min-w-0 flex-1 truncate font-medium", on ? "text-fg" : "text-fg2")}>{guide.title}</span>
                      {#if model.gated}<LockIcon class="size-3 flex-none text-fg3" aria-label={m.tag_model_gated()} />{/if}
                      {#if !model.installed}<span class="flex-none text-2xs text-fg3">{m.tag_model_missing()}</span>{/if}
                    </div>
                    <span class="text-2xs leading-4 text-fg3">{guide.description}</span>
                  </div>
                </label>
              </li>
            {/each}
          </ul>
          {#if (taggerModels.data?.length ?? 0) > 0}
            <details class="rounded-sm border border-line/80 bg-bg0/40 px-2.5 py-1.5 text-2xs text-fg3" data-testid="tag-models-tech">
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
          <p class="text-2xs text-fg3">{m.tag_categories_hint()}</p>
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
          {#if !categories.length}<p class="text-2xs text-warn">{m.tag_categories_none()}</p>{/if}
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
        <p class="text-2xs text-fg3">{modeHint[mode]()}</p>
        {#if dataset.triggerWord}
          <p class="text-2xs text-fg3" data-testid="tag-trigger">
            {m.tag_trigger_pinned()} <span class="font-mono text-tag-character">{dataset.triggerWord}</span>
          </p>
        {/if}
      </section>
    </div>

    <div class="flex flex-none flex-col gap-2 border-t border-line bg-bg1 px-5 py-3.5">
      <Button variant="primary" disabled={!canWrite()} onclick={openWriteDialog} data-testid="tag-write">
        {m.tag_write()}
      </Button>
      <p class="flex items-center justify-center gap-1 text-2xs text-fg3">
        <KbdGroup>{#each formatChord("mod+enter", keymap.isMac) as part}<Kbd>{part}</Kbd>{/each}</KbdGroup>
      </p>
      {#if latestTagBatch(batches.data)}
        <Button variant="outline" onclick={() => (view = "studio")} data-testid="tag-open-studio">
          {m.tag_open_studio()}<ArrowRightIcon data-icon="inline-end" />
        </Button>
        <Button variant="outline" href={resolve("/datasets/[id]/atlas", { id })}>
          {m.tag_next_stage()}<ArrowRightIcon data-icon="inline-end" />
        </Button>
      {/if}
    </div>
  </aside>

  <div class="flex min-w-0 flex-1 flex-col gap-5 overflow-y-auto px-7 py-4">
    <ModelGate keys={selected} block={false} bind:ready title={m.tag_gate_title()} />

    {#if !selected.length && taggerModels.isSuccess}
      <p class="text-sm text-fg2" data-testid="tag-no-model">{m.tag_pick_model()}</p>
    {:else if ready}
      <section class="flex items-center gap-3 rounded-lg border border-line bg-bg1 px-4 py-2.5" data-testid="tag-scores">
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
          <span class="min-w-0 flex-1 text-xs text-fg2">
            {#if candidates.isError}
              <span class="text-danger" role="alert">{apiErrorMessage(candidates.error)}</span>
            {:else if !stats}
              {m.tag_loading()}
            {:else if stats.missing_scores}
              {m.tag_scores_missing({ count: stats.missing_scores, total: stats.total })}
            {:else}
              {m.tag_scores_ready({ count: stats.ok })}
            {/if}
            {#if stats && stats.decode_error + stats.unreadable + stats.unavailable > 0}
              <span class="text-fg3"> · {m.tag_scores_unreadable({ count: stats.decode_error + stats.unreadable + stats.unavailable })}</span>
            {/if}
          </span>
          <Button
            variant={!stats || stats.missing_scores ? "default" : "ghost"}
            size="sm"
            disabled={starting || !selected.length}
            onclick={runTagger}
            data-testid="tag-run"
          >
            {!stats || stats.missing_scores ? m.tag_run() : m.tag_run_again()}
          </Button>
        {/if}
      </section>
      <p class="-mt-3 text-2xs text-fg3">{m.tag_run_hint()}</p>
      {#if interrupted && !tagging}
        <p class="-mt-3 text-2xs text-warn" role="status" data-testid="tag-interrupted">{m.tag_run_interrupted()}</p>
      {/if}

      {#if plan}
        <section
          class="grid flex-none grid-cols-4 gap-px overflow-hidden rounded-lg border border-line bg-line"
          data-testid="tag-stats"
        >
          {#snippet tile(label: string, value: string, testid: string, count: number, tone = "text-fg")}
            <div class="flex flex-col gap-1 bg-bg1 px-4 py-3" data-testid={testid} data-count={count}>
              <span class="text-2xs font-medium tracking-[0.04em] text-fg3">{label}</span>
              <span class={cn("font-mono text-[20px] leading-6 font-semibold tabular-nums", tone)}>{value}</span>
            </div>
          {/snippet}
          {@render tile(
            estimate ? m.tag_stat_changed_estimate() : m.tag_stat_changed(),
            m.tag_stat_of({ count: plan.changes.length, total: plan.total }),
            "tag-changed",
            plan.changes.length,
          )}
          {@render tile(m.tag_stat_average(), plan.averageTags.toFixed(1), "tag-average", plan.averageTags)}
          {@render tile(
            m.tag_stat_added(),
            plan.added > 0 ? `+${plan.added}` : "0",
            "tag-added",
            plan.added,
            plan.added > 0 ? "text-ok" : "text-fg3",
          )}
          {@render tile(
            m.tag_stat_removed(),
            plan.removed > 0 ? `−${plan.removed}` : "0",
            "tag-removed",
            plan.removed,
            plan.removed > 0 ? "text-danger" : "text-fg3",
          )}
        </section>
        {#if estimate}<p class="-mt-3 text-2xs text-fg3">{m.tag_estimate_hint()}</p>{/if}
        {#if plan.skipped}<p class="-mt-3 text-2xs text-fg3">{m.tag_skipped({ count: plan.skipped })}</p>{/if}

        <section class="flex flex-none flex-col gap-2">
          <div class="flex items-baseline gap-3">
            {@render section(m.tag_frequency())}
            <span class="text-2xs text-fg3 tabular-nums">{m.tag_frequency_count({ count: plan.frequency.length })}</span>
          </div>
          {#if semanticDistill && plan.frequency.length}
            {#if semanticDistill.naturalLanguageMode}
              <div
                class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-info/35 bg-info-12/30 px-3.5 py-2.5"
                data-testid="tag-distill-summary"
              >
                <p class="min-w-0 flex-1 text-2xs leading-4 text-fg2" data-testid="tag-nl-mode-banner">
                  {m.studio_nl_mode_banner()}
                </p>
                <Button variant="ghost" size="xs" onclick={() => (view = "studio")} data-testid="tag-distill-studio">
                  {m.tag_distill_open_studio()}
                </Button>
              </div>
            {:else}
              {@const previewTags = pendingBlacklistCandidates.slice(0, 6).map((item) => item.tag)}
              {@const interferenceTotal = semanticDistill.creatorGroups.counts.interference + semanticDistill.tagHygiene.length}
              <div
                class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line bg-bg1/75 px-3.5 py-2.5"
                data-testid="tag-distill-summary"
              >
                <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                  <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                    <span class="flex items-center gap-1.5 text-xs font-medium text-fg">
                      <SparklesIcon class="size-3.5 text-warn" />
                      {m.tag_distill_title({ kind: KIND_LABEL[semanticDistill.kind]() })}
                    </span>
                    <span class="font-mono text-2xs text-fg3 tabular-nums">
                      {m.studio_creator_groups_summary({
                        kind: KIND_LABEL[semanticDistill.kind](),
                        bind: semanticDistill.creatorGroups.counts.bindToTrigger,
                        keep: semanticDistill.creatorGroups.counts.keepForPrompt,
                        interference: interferenceTotal,
                      })}
                    </span>
                    {#if semanticDistill.counts.imageExclusions > 0}
                      <span class="rounded-sm border border-danger/35 bg-danger-12 px-1.5 py-0.5 font-mono text-2xs text-danger tabular-nums">
                        {m.tag_distill_antipattern_alert({ count: semanticDistill.counts.imageExclusions })}
                      </span>
                    {/if}
                  </div>
                  {#if previewTags.length > 0}
                    <p class="truncate text-2xs text-fg2">
                      {m.tag_distill_preview_tags({ tags: previewTags.join(", ") })}
                    </p>
                  {:else if totalRecommendedForBlacklist > 0}
                    <p class="text-2xs text-fg3">{m.tag_distill_all_blacklisted()}</p>
                  {:else}
                    <p class="text-2xs text-fg3">{m.tag_distill_none()}</p>
                  {/if}
                </div>
                <div class="flex flex-none items-center gap-1.5">
                  {#if pendingBlacklistCandidates.length > 0}
                    <Button
                      variant="outline"
                      size="xs"
                      disabled={blacklistingDistill}
                      onclick={() => void blacklistRecommended()}
                      data-testid="tag-distill-blacklist"
                    >
                      <BanIcon class="size-3" />
                      {m.tag_distill_add_blacklist({ count: pendingBlacklistCandidates.length })}
                    </Button>
                  {/if}
                  <Button variant="ghost" size="xs" onclick={() => (view = "studio")} data-testid="tag-distill-studio">
                    {m.tag_distill_open_studio()}
                  </Button>
                </div>
              </div>
            {/if}
          {/if}
          {#if plan.frequency.length}
            <ol class="grid grid-cols-2 gap-x-6" data-testid="tag-frequency">
              {#each frequency as row (row.tag)}
                {@const resolved = resolvedByTag.get(normalizeTag(row.tag))}
                {@const otherName = primaryOtherName(resolved, row.tag)}
                <li
                  class="relative grid h-7 grid-cols-[minmax(0,1fr)_auto_3.5rem] items-center gap-2 overflow-hidden border-b border-line/80 px-1.5 text-xs"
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
                  <span class={cn("relative text-right font-mono text-2xs font-medium tabular-nums", row.delta > 0 ? "text-ok" : "text-danger")}>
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
            <ul class="flex flex-col gap-1.5" data-testid="tag-samples">
              {#each plan.changes.slice(0, SAMPLE_ROWS) as change (change.asset_id)}
                <li class="flex items-center gap-3 rounded-md border border-line bg-bg1/70 px-3 py-2">
                  <img
                    crossorigin="anonymous"
                    src={api.resourceUrl(assetThumbnailPath(change.asset_id, 256))}
                    alt=""
                    class="size-10 flex-none rounded-sm border border-line2/60 bg-bg2 object-cover"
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
      {/if}
    {/if}
      </div>
    </div>
  {:else if view === "prose"}
    {#key id}
      <ProseStudio ownerId={id} items={prose.data?.list.items} tags={entries} terms={protectedTerms}
        initialAsset={focusAsset} bind:locked={proseLocked} error={prose.error ?? captions.error}
        retry={() => Promise.all([prose.refetch(), captions.refetch()])} />
    {/key}
  {:else}
    {#key id}
      <DatasetStudio
        onfocusAsset={(assetId) => (focusAsset = assetId)}
        datasetId={id}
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
        {activeThreshold}
      />
    {/key}
  {/if}
</div>

<WriteDialog bind:open={writeOpen} request={frozenWriteRequest ?? request} {nameOf} preview={previewWrite} apply={applyWrite} />

<Dialog.Root
  open={syncOpen}
  onOpenChange={(next) => {
    if (!next && !syncApplying) syncOpen = false;
  }}
>
  <Dialog.Content class="sm:max-w-[560px]" data-testid="tag-sync-gallery-dialog">
    <Dialog.Header>
      <Dialog.Title>{syncTrack === "prose" ? m.prose_sync_title() : m.tag_sync_gallery_title()}</Dialog.Title>
      <Dialog.Description>{syncTrack === "prose" ? m.prose_sync_hint() : m.tag_sync_gallery_hint()}</Dialog.Description>
    </Dialog.Header>

    {#if syncLoading}
      <p class="text-xs text-fg3" role="status">{m.tag_write_loading()}</p>
    {:else if syncPreview}
      {@const stats = syncPreview.stats}
      <p class="text-sm text-fg" data-testid="tag-sync-gallery-stats">
        {syncPendingChanges > 0
          ? m.tag_sync_gallery_stats({ overlay: stats.overlay, changed: stats.changed, newCount: stats.new, skipped: stats.skipped })
          : syncTrack === "prose" ? m.prose_sync_none() : m.tag_sync_gallery_none()}
      </p>
      {#if syncPreview.samples.length}
        <ul class="flex max-h-[260px] flex-col overflow-y-auto border-y border-line" data-testid="tag-sync-gallery-samples">
          {#each syncPreview.samples as sample (sample.asset_id)}
            <li class="flex flex-col gap-0.5 border-b border-line py-1.5 last:border-b-0">
              <span class="truncate text-xs text-fg2">{nameOf(sample.asset_id)}</span>
              {#if syncTrack === "prose"}
                <ProseDiff {sample} />
              {:else}
                <TagDiff added={sample.added} removed={sample.removed} />
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    {/if}
    {#if syncError}<p class="text-xs text-danger" role="alert">{syncError}</p>{/if}

    <Dialog.Footer>
      <Button variant="ghost" disabled={syncApplying} onclick={() => (syncOpen = false)}>{m.common_cancel()}</Button>
      {#if syncError}
        <Button variant="outline" onclick={() => void openSyncDialog()}>{m.common_retry()}</Button>
      {:else}
        <Button
          variant="destructive"
          disabled={syncLoading || syncApplying || !syncPreview || syncPendingChanges === 0}
          onclick={() => void confirmSyncToGallery()}
          data-testid="tag-sync-gallery-confirm"
        >
          {syncTrack === "prose" ? m.prose_sync_confirm() : m.tag_sync_gallery_confirm()}
        </Button>
      {/if}
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
