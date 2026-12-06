<script lang="ts">
  import FolderSearchIcon from "@lucide/svelte/icons/folder-search";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onDestroy, untrack } from "svelte";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { atlasQuery } from "#lib/api/queries/atlas.ts";
  import { captionsQuery } from "#lib/api/queries/captions.ts";
  import { useCaptionEvents } from "#lib/api/queries/captions-live.svelte.ts";
  import { useExportEvents } from "#lib/api/queries/exports-live.svelte.ts";
  import {
    cancelExport,
    datasetExportsQuery,
    exportPreflightQuery,
    isActiveExport,
    previewExport,
    resumeExport,
    startExport,
    upsertExport,
    type DatasetExport,
    type ExportLayout,
    type ExportPlan,
    type ExportRename,
  } from "#lib/api/queries/exports.ts";
  import type { KnowledgePersonalCardKind } from "#lib/api/queries/knowledge.ts";
  import {
    datasetProvenanceQuery,
    datasetSameFaceAuditQuery,
    entityProfileToArtistPrior,
    entityProfileToCharacterPrior,
    indexResolvedTags,
    invalidateKnowledgeStudioTags,
    knowledgeEntityPriorQuery,
    normalizeResolveTags,
    provenanceToPreflight,
    resolvedTagsToLookup,
    resolveKnowledgeTagsQuery,
    sameFaceToAuditInput,
    savePersonalEntityCard,
    tagResolveSignature,
    type KnowledgePersonalCard,
  } from "#lib/api/queries/knowledge-studio.ts";
  import { candidatesQuery, taggerModelsQuery } from "#lib/api/queries/tagger.ts";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import ExportPlanView from "#lib/components/export/export-plan-view.svelte";
  import ExportRecord from "#lib/components/export/export-record.svelte";
  import PreflightRadar from "#lib/components/export/preflight-radar.svelte";
  import Segmented from "#lib/components/segmented.svelte";
  import { galleryStudioPath } from "#lib/components/studio/gallery-studio-state.ts";
  import {
    atlasClusterMap,
    atlasClusterSizes,
    buildCandidateScoreRows,
    buildDistilledPersonalCard,
    removeFromTagList,
  } from "#lib/components/studio/semantic-helpers.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Textarea } from "#lib/components/ui/textarea/index.ts";
  import { analyzeDatasetCoverage, type CoverageAsset } from "#lib/domain/coverage.ts";
  import {
    appendTagList,
    EXPORT_REPEATS_MAX,
    EXPORT_REPEATS_MIN,
    exportFormDefaults,
    exportFormIssue,
    exportRequest,
    folderHint,
    parseTagList,
    type ExportForm,
    type ExportFormIssue,
  } from "#lib/domain/export-plan.ts";
  import { buildPreflightReport } from "#lib/domain/preflight.ts";
  import { candidateCategoryLookup, storedBlacklist } from "#lib/domain/studio.ts";
  import { primaryTargetEntity, readTrainingBrief } from "#lib/domain/training-brief.ts";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { useBindings, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { usePlatform } from "#lib/platform/context.ts";

  // 导出段：把最终的图和标注复制成训练目录（kohya `{repeats}_{触发词}` 或平铺）。
  // 预览不写文件；直接开始时后端同样会校验导出计划。
  // 中断（后端重启）或目标名字被占用的导出可以续传。标题和阶段导航在 ../+layout.svelte。
  const api = useApi();
  const client = useQueryClient();
  const platform = usePlatform();
  const jobs = useJobs();
  const dataset = useDataset();
  const id = $derived(dataset.id);
  // A -> B -> A is a new visit even if the first A request is still pending.
  const scope = $derived({ id });
  let owner = $state.raw<typeof scope | null>(null);
  let mounted = true;
  onDestroy(() => (mounted = false));
  const isCurrent = (visit: typeof scope) => mounted && visit === scope;

  type Form = { -readonly [K in keyof ExportForm]: ExportForm[K] };

  const history = createQuery(() => datasetExportsQuery(api, id));
  const captions = createQuery(() => ({ ...captionsQuery(api, id), notifyOnChangeProps: "all" as const }));
  const preflightMembers = createQuery(() => exportPreflightQuery(api, id));
  const provenance = createQuery(() => datasetProvenanceQuery(api, id));
  const sameFaceAudit = createQuery(() => ({
    ...datasetSameFaceAuditQuery(api, id),
    enabled: dataset.kind === "style" && Boolean(id),
  }));
  const atlas = createQuery(() => ({ ...atlasQuery(api, id), retry: false }));
  const taggerModels = createQuery(() => ({ ...taggerModelsQuery(api), retry: false }));
  const installedTaggerKeys = $derived(
    (taggerModels.data ?? []).filter((model) => model.installed).map((model) => model.key),
  );
  const cachedCandidates = createQuery(() => ({
    ...candidatesQuery(api, id, installedTaggerKeys),
    enabled: installedTaggerKeys.length > 0 && Boolean(id),
    retry: false,
  }));

  const brief = $derived(readTrainingBrief(dataset.detail?.config));
  const primaryEntity = $derived(
    primaryTargetEntity(brief, dataset.kind === "style" ? "artist" : dataset.kind === "character" ? "character" : undefined),
  );
  const entityPriorKind = $derived<"character" | "artist" | null>(
    primaryEntity?.kind === "character" || primaryEntity?.kind === "artist" ? primaryEntity.kind : null,
  );
  const entityPrior = createQuery(() => ({
    ...knowledgeEntityPriorQuery(api, entityPriorKind ?? "character", primaryEntity?.canonicalTag ?? ""),
    enabled: !brief.unlistedOc && entityPriorKind !== null && Boolean(primaryEntity?.canonicalTag),
  }));
  const characterPrior = $derived(brief.unlistedOc ? null : entityProfileToCharacterPrior(entityPrior.data));
  const artistPrior = $derived(brief.unlistedOc ? null : entityProfileToArtistPrior(entityPrior.data));
  const clusterMap = $derived(atlasClusterMap(atlas.data?.atlas));
  const clusterSizes = $derived(atlasClusterSizes(atlas.data?.atlas));
  const categoryOf = $derived(candidateCategoryLookup(cachedCandidates.data?.candidates.models));
  const taggerScores = $derived(
    buildCandidateScoreRows(cachedCandidates.data?.candidates, captions.data?.list.items ?? []),
  );
  const preflightProvenance = $derived(provenanceToPreflight(provenance.data));
  const preflightSameFace = $derived(sameFaceToAuditInput(sameFaceAudit.data));
  let inputRevision = $state(0);
  useExportEvents(() => id, (captionsOnly) => {
    if (!captionsOnly || form.captions) inputRevision += 1;
  });
  useCaptionEvents(() => id);

  let form = $state<Form>(exportFormDefaults(""));
  let initialized = $state(false);
  // 黑名单默认同步打标阶段「标签工作室」（dataset.config.tag_blacklist），用户在这里改过以后仅作用于本次导出。
  const studioBlacklist = $derived(storedBlacklist(dataset.detail?.config));
  let blacklistEdited = $state(false);
  let plan = $state.raw<ExportPlan | null>(null);
  let planKey = $state<string | null>(null);
  let planning = $state(false);
  let planError = $state<string | null>(null);
  let starting = $state(false);
  let acting = $state(false);
  let currentId = $state<string | null>(null);

  $effect(() => {
    owner = scope;
    form = exportFormDefaults("");
    initialized = false;
    blacklistEdited = false;
    plan = null;
    planKey = null;
    planError = null;
    planning = false;
    starting = false;
    acting = false;
    currentId = null;
  });

  // 选项默认沿用本数据集的上一次导出；只初始化一次。
  $effect(() => {
    if (owner !== scope || initialized || history.isPending || dataset.loading) return;
    if (dataset.detail && dataset.detail.dataset_id !== id) return;
    const last = history.data?.find((record) => record.dataset_id === id)?.options ?? null;
    untrack(() => {
      form = { ...exportFormDefaults(dataset.triggerWord, last, studioBlacklist) };
      initialized = true;
    });
  });

  $effect(() => {
    const tags = studioBlacklist;
    if (!initialized || blacklistEdited || tags === null) return;
    untrack(() => (form.blacklist = tags.join(", ")));
  });

  const request = $derived(exportRequest(form));
  const issue = $derived(exportFormIssue(form));
  const hint = $derived(folderHint(form, dataset.name));
  const exportStage = $derived(dataset.funnel.find(({ stage }) => stage === "export"));
  const previewKey = $derived(JSON.stringify([
    request, inputRevision, exportStage?.input_digest, exportStage?.output, preflightMembers.data?.total,
    form.captions ? captions.data?.etag : null, hint,
  ]));
  const fresh = $derived(plan !== null && planKey === previewKey);
  const records = $derived((history.data ?? []).filter((record) => record.dataset_id === id));
  const current = $derived(
    records.find((record) => record.export_id === currentId) ?? records.find((record) => isActiveExport(record.status)) ?? null,
  );
  const resumable = $derived(current ? null : (records.find((record) => record.resumable && record.status === "interrupted") ?? null));
  const pinned = $derived(current ?? resumable);
  const past = $derived(records.filter((record) => record.export_id !== pinned?.export_id));
  const exporting = $derived(records.some((record) => isActiveExport(record.status)));
  const canPreview = $derived(owner === scope && initialized && issue === null && !planning && !starting);
  const canStart = $derived(
    canPreview && !acting && !exporting &&
      (!fresh || (plan !== null && !plan.target_exists && plan.blockers.length === 0 && plan.image_count > 0)),
  );
  const rawTagsToResolve = $derived.by(() => {
    const bag: string[] = [
      ...parseTagList(form.blacklist),
      ...(characterPrior?.looks ?? []),
      ...(characterPrior?.outfit ?? []),
    ];
    for (const item of captions.data?.list.items ?? []) {
      for (const tag of item.tags) bag.push(tag);
    }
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
      entityTag: primaryEntity?.canonicalTag,
    }),
  );
  const knowledgeLookup = $derived(resolvedTagsToLookup(resolvedTags.data, entityPrior.data));
  const resolvedByTag = $derived(indexResolvedTags(resolvedTags.data));

  const preflightReport = $derived(
    preflightMembers.data && dataset.kind
      ? buildPreflightReport({
          kind: dataset.kind,
          members: preflightMembers.data.items,
          totalSurviving: preflightMembers.data.total,
          sampledCap: preflightMembers.data.capped,
          captions: captions.data?.list.items ?? null,
          triggerWord: form.trigger,
          pinTrigger: form.pinTrigger,
          blacklist: form.blacklist,
          currentRepeats: form.repeats,
          brief,
          knowledge: knowledgeLookup,
          characterPrior,
          categoryOf,
          provenance: preflightProvenance.length > 0 ? preflightProvenance : null,
          sameFaceAudit: preflightSameFace,
          taggerScores: taggerScores.length > 0 ? taggerScores : null,
          clusterSizes,
        })
      : null,
  );

  const coverageReport = $derived.by(() => {
    const capItems = captions.data?.list.items;
    if (!capItems?.length || !dataset.kind) return null;
    const provByAsset = provenance.data?.by_asset ?? {};
    const assets: CoverageAsset[] = capItems.map((item) => {
      const prov = provByAsset[item.asset_id];
      return {
        assetId: item.asset_id,
        tags: item.tags,
        text: item.text,
        clusterId: clusterMap?.get(item.asset_id) ?? null,
        author: prov?.author || null,
        artists: prov?.artists,
        characters: prov?.characters,
      };
    });
    return analyzeDatasetCoverage({
      kind: dataset.kind,
      assets,
      brief,
      knowledge: knowledgeLookup,
      characterPrior,
      categoryOf,
      triggerWord: form.trigger,
      sameFaceAudit: preflightSameFace,
    });
  });

  const hasSucceededExport = $derived(records.some((record) => record.status === "succeeded"));

  // ---- 保存为本地实体模板 ----
  let cardDialogOpen = $state(false);
  let cardSaving = $state(false);
  let cardError = $state<string | null>(null);
  let cardKind = $state<KnowledgePersonalCardKind>("character");
  let cardName = $state("");
  let cardCanonicalTag = $state("");
  let cardIsOc = $state(false);
  let cardLooksText = $state("");
  let cardStyleMediumText = $state("");
  let cardNotes = $state("");
  let cardOutfitClusters = $state.raw<readonly unknown[]>([]);

  useOverlay(() => cardDialogOpen, { id: "export-personal-card" });

  function openPersonalCardDialog() {
    if (!dataset.kind) return;
    const draft = buildDistilledPersonalCard({
      datasetId: id,
      datasetName: dataset.name,
      datasetKind: dataset.kind,
      triggerWord: form.trigger || dataset.triggerWord,
      brief,
      expectedAbsorbed: preflightReport?.absorption.expectedAbsorbed ?? [],
      captions: captions.data?.list.items ?? null,
      knowledge: knowledgeLookup,
      forms: coverageReport?.forms ?? null,
      artistPrior,
    });
    cardKind = draft.kind;
    cardName = draft.name;
    cardCanonicalTag = draft.canonical_tag ?? "";
    cardIsOc = Boolean(draft.is_oc);
    cardLooksText = (draft.looks ?? []).join(", ");
    cardStyleMediumText = (draft.style_medium_tags ?? []).join(", ");
    cardNotes = draft.notes ?? "";
    cardOutfitClusters = draft.outfit_clusters ?? [];
    cardError = null;
    cardDialogOpen = true;
  }

  async function confirmSavePersonalCard(event: SubmitEvent) {
    event.preventDefault();
    if (cardSaving || !cardName.trim()) return;
    cardSaving = true;
    cardError = null;
    try {
      const payload: KnowledgePersonalCard = {
        kind: cardKind,
        name: cardName.trim(),
        canonical_tag: cardCanonicalTag.trim() || undefined,
        is_oc: cardIsOc,
        looks: parseTagList(cardLooksText),
        outfit_clusters: [...cardOutfitClusters],
        style_medium_tags: parseTagList(cardStyleMediumText),
        source_dataset_id: id,
        notes: cardNotes.trim() || undefined,
      };
      await savePersonalEntityCard(api, payload);
      await invalidateKnowledgeStudioTags(client);
      cardDialogOpen = false;
      toast.success(m.preflight_card_saved({ name: payload.name }));
    } catch (error) {
      cardError = apiErrorMessage(error);
    } finally {
      cardSaving = false;
    }
  }

  const cardKinds = $derived([
    { value: "character" as const, label: m.dataset_kind_character() },
    { value: "style" as const, label: m.dataset_kind_style() },
    { value: "concept" as const, label: m.dataset_kind_concept() },
  ]);

  const ISSUES: Record<ExportFormIssue, () => string> = {
    target_required: m.export_issue_target_required,
    target_not_absolute: m.export_issue_target_not_absolute,
    trigger_required: m.export_issue_trigger_required,
    repeats_invalid: m.export_issue_repeats_invalid,
  };

  // 宿主的失败都报成 PlatformCapabilityError（取消选择是 null，不算失败）。
  async function pickTarget() {
    const visit = scope;
    try {
      const path = await platform.selectDirectory("export_target");
      if (path && isCurrent(visit)) form.target = path;
    } catch {
      if (isCurrent(visit)) toast.error(m.export_target_pick_failed());
    }
  }

  async function preview() {
    if (!canPreview) return;
    const visit = scope;
    planning = true;
    planError = null;
    const key = previewKey;
    try {
      const result = await previewExport(api, visit.id, request);
      if (!isCurrent(visit)) return;
      plan = result;
      planKey = key;
    } catch (error) {
      if (!isCurrent(visit)) return;
      planError = apiErrorMessage(error);
      plan = null;
      planKey = null;
    } finally {
      if (isCurrent(visit)) planning = false;
    }
  }

  async function start() {
    if (!canStart) return;
    const visit = scope;
    starting = true;
    planError = null;
    try {
      const record = await startExport(api, visit.id, request);
      // 页面自己给反馈：成功时不再弹通用的任务完成提示。
      jobs.silence(record.job_id);
      upsertExport(client, record);
      if (!isCurrent(visit)) return;
      currentId = record.export_id;
      plan = null;
      planKey = null;
      toast(m.export_started());
    } catch (error) {
      if (!isCurrent(visit)) return;
      toast.error(m.export_start_failed({ reason: apiErrorMessage(error) }));
      // 导出开始时已重算；之前的预览不再代表当前状态。
      planKey = null;
    } finally {
      if (isCurrent(visit)) starting = false;
    }
  }

  async function act(action: () => Promise<DatasetExport>, failure: (reason: string) => string) {
    if (owner !== scope || acting) return;
    const visit = scope;
    acting = true;
    try {
      const record = await action();
      upsertExport(client, record);
      return isCurrent(visit) ? record : undefined;
    } catch (error) {
      if (isCurrent(visit)) toast.error(failure(apiErrorMessage(error)));
    } finally {
      if (isCurrent(visit)) acting = false;
    }
  }

  async function cancel(record: DatasetExport) {
    const result = await act(() => cancelExport(api, record.export_id), (reason) => m.export_cancel_failed({ reason }));
    if (result?.status === "cancelled") toast(m.export_cancelled());
  }

  async function resume(record: DatasetExport) {
    const result = await act(() => resumeExport(api, record.export_id), (reason) => m.export_resume_failed({ reason }));
    if (result) {
      jobs.silence(result.job_id);
      currentId = result.export_id;
    }
  }

  async function reveal(record: DatasetExport) {
    const visit = scope;
    try {
      await platform.revealInFileManager(record.output_path);
    } catch {
      if (isCurrent(visit)) toast.error(m.export_reveal_failed());
    }
  }

  function reviewHrefFor(record: DatasetExport): string | null {
    const location = record.gallery_location;
    if (record.status !== "succeeded" || !location?.source_id || !location.directory_id) return null;
    return `#${galleryStudioPath(location.source_id, location.directory_id)}`;
  }

  const layouts = [
    { value: "kohya" as const, label: m.export_layout_kohya() },
    { value: "flat" as const, label: m.export_layout_flat() },
  ];
  const renames = [
    { value: "none" as const, label: m.export_rename_none() },
    { value: "sequential" as const, label: m.export_rename_sequential() },
  ];

  const group = m.keys_group_export;
  useBindings("page", () => [
    { id: "export.preview", label: m.export_preview, group, palette: true, when: () => canPreview, run: () => void preview() },
    { id: "export.start", label: m.export_start, group, palette: true, when: () => canStart, run: () => void start() },
    ...(platform.capabilities.selectDirectory
      ? [{ id: "export.pick", label: m.export_target_pick, group, palette: true, run: () => void pickTarget() }]
      : []),
  ]);
</script>

{#snippet field(label: string, control: import("svelte").Snippet, note?: string)}
  <div class="grid grid-cols-[112px_minmax(0,1fr)] items-start gap-3">
    <span class="pt-1.5 text-xs text-fg2">{label}</span>
    <div class="flex min-w-0 flex-col gap-1">
      {@render control()}
      {#if note}<span class="text-2xs text-fg3">{note}</span>{/if}
    </div>
  </div>
{/snippet}

{#snippet targetControl()}
  <div class="flex gap-2">
    <Input
      bind:value={form.target}
      class="h-8 min-w-0 flex-1 font-mono text-xs"
      placeholder={m.export_target_placeholder()}
      aria-label={m.export_target()}
      spellcheck={false}
      data-testid="export-target"
    />
    {#if platform.capabilities.selectDirectory}
      <Button variant="outline" size="sm" onclick={pickTarget} data-testid="export-pick"><FolderSearchIcon />{m.export_target_pick()}</Button>
    {/if}
  </div>
{/snippet}

{#snippet layoutControl()}
  <Segmented options={layouts} value={form.layout} onchange={(next: ExportLayout) => (form.layout = next)} label={m.export_layout()} size="sm" class="self-start" data-testid="export-layout" />
{/snippet}

{#snippet repeatsControl()}
  <Input
    type="number"
    min={EXPORT_REPEATS_MIN}
    max={EXPORT_REPEATS_MAX}
    step={1}
    value={String(form.repeats)}
    oninput={(event) => (form.repeats = Number((event.currentTarget as HTMLInputElement).value))}
    class="h-8 w-24 text-xs tabular-nums"
    aria-label={m.export_repeats()}
    data-testid="export-repeats"
  />
{/snippet}

{#snippet triggerControl()}
  <Input bind:value={form.trigger} class="h-8 text-xs" placeholder={m.export_trigger_placeholder()} aria-label={m.export_trigger()} data-testid="export-trigger" />
{/snippet}

{#snippet folderControl()}
  <Input bind:value={form.folder} class="h-8 font-mono text-xs" placeholder={m.export_folder_placeholder()} aria-label={m.export_folder()} data-testid="export-folder" />
{/snippet}

{#snippet renameControl()}
  <Segmented options={renames} value={form.rename} onchange={(next: ExportRename) => (form.rename = next)} label={m.export_rename()} size="sm" class="self-start" data-testid="export-rename" />
{/snippet}

{#snippet check(checked: boolean, onchange: (value: boolean) => void, label: string, testid: string)}
  <label class="flex items-center gap-2 text-xs text-fg">
    <Checkbox {checked} onCheckedChange={(value) => onchange(value === true)} data-testid={testid} />
    {label}
  </label>
{/snippet}

{#snippet captionControl()}
  <div class="flex flex-col gap-2 pt-1">
    {@render check(form.captions, (value) => (form.captions = value), m.export_captions(), "export-captions")}
    {#if form.captions}
      {@render check(form.pinTrigger, (value) => (form.pinTrigger = value), m.export_pin_trigger(), "export-pin-trigger")}
      {@render check(form.underscores, (value) => (form.underscores = value), m.export_underscores(), "export-underscores")}
      <label class="flex flex-col gap-1 pt-1 text-xs text-fg2">
        {m.export_blacklist()}
        <Input
          bind:value={form.blacklist}
          oninput={() => (blacklistEdited = true)}
          class="h-8 text-xs text-fg"
          placeholder={m.export_blacklist_placeholder()}
          data-testid="export-blacklist"
        />
        <span class="text-2xs text-fg3" data-testid="export-blacklist-hint">{m.export_blacklist_sync_hint()}</span>
      </label>
    {/if}
  </div>
{/snippet}

{#if owner === scope}
<div class="grid min-h-0 flex-1 grid-cols-[minmax(380px,460px)_minmax(0,1fr)] overflow-hidden" data-testid="export">
  <form
    class="flex min-h-0 flex-col gap-4 overflow-y-auto border-r border-line bg-bg1/45 px-7 py-5"
    onsubmit={(event) => {
      event.preventDefault();
      void preview();
    }}
    data-testid="export-form"
  >
    {@render field(m.export_target(), targetControl)}
    {@render field(m.export_layout(), layoutControl, form.layout === "kohya" ? m.export_layout_kohya_hint() : m.export_layout_flat_hint())}
    {#if form.layout === "kohya"}
      {@render field(m.export_repeats(), repeatsControl)}
      {@render field(m.export_trigger(), triggerControl)}
    {/if}
    {@render field(m.export_folder(), folderControl, hint ? m.export_folder_hint({ name: hint }) : undefined)}
    {@render field(m.export_rename(), renameControl, form.rename === "sequential" ? m.export_rename_sequential_hint() : undefined)}
    <div class="border-t border-line/80 pt-4">
      {@render field(m.export_captions_section(), captionControl)}
    </div>

    <!-- 还没填目录只是提示；其余是填错了。 -->
    {#if issue}
      <p class="text-xs {issue === 'target_required' ? 'text-fg3' : 'text-warn'}" role="status" data-testid="export-issue">{ISSUES[issue]()}</p>
    {/if}
    {#if planError}<p class="text-xs text-danger" role="alert" data-testid="export-plan-error">{planError}</p>{/if}

    <div class="mt-1 flex items-center gap-2 border-t border-line/80 pt-4">
      <Button type="submit" variant="outline" disabled={!canPreview} data-testid="export-preview">
        {#if planning}<LoaderCircleIcon class="animate-spin" />{/if}{m.export_preview()}
      </Button>
      <Button type="button" variant="primary" disabled={!canStart} onclick={start} data-testid="export-start">
        {#if starting}<LoaderCircleIcon class="animate-spin" />{/if}{m.export_start()}
      </Button>
    </div>
  </form>

  <div class="flex min-h-0 flex-col gap-5 overflow-y-auto px-7 py-5">
    <PreflightRadar
      report={preflightReport}
      loading={preflightMembers.isPending || dataset.loading}
      captionsUnavailable={captions.isError}
      layout={form.layout}
      datasetId={id}
      triggerWord={form.trigger}
      {resolvedByTag}
      backfillQueries={coverageReport?.backfillQueries ?? []}
      {hasSucceededExport}
      onapplyRepeats={(repeats) => (form.repeats = repeats)}
      onaddBlacklist={(tags) => {
        form.blacklist = appendTagList(form.blacklist, tags);
        blacklistEdited = true;
      }}
      onremoveBlacklist={(tags) => {
        form.blacklist = removeFromTagList(form.blacklist, tags);
        blacklistEdited = true;
      }}
      onsavePersonalCard={openPersonalCardDialog}
    />

    <!-- 这一页开始的导出、进行中的导出，或者可以续传的中断导出（后端重启过）。 -->
    {#if pinned}
      <ExportRecord
        record={pinned}
        job={isActiveExport(pinned.status) ? jobs.get(pinned.job_id) : null}
        prominent
        canReveal={platform.capabilities.revealInFileManager}
        reviewHref={reviewHrefFor(pinned)}
        busy={acting}
        oncancel={cancel}
        onresume={resume}
        onreveal={reveal}
      />
    {/if}

    {#if plan}
      <ExportPlanView {plan} stale={!fresh} />
    {:else if !pinned}
      <div class="flex max-w-[540px] flex-col gap-1.5 rounded-lg border border-dashed border-line2 bg-bg1/50 px-5 py-4" data-testid="export-plan-empty">
        <h2 class="text-sm font-semibold text-fg">{m.export_preview_guide_title()}</h2>
        <p class="text-xs leading-5 text-fg2">{m.export_plan_hint()}</p>
        <p class="text-xs leading-5 text-fg3">{m.export_preview_guide_body()}</p>
      </div>
    {/if}

    {#if history.isPending || history.isError || past.length > 0 || !pinned}
      <section class="flex flex-col gap-2" data-testid="export-history">
        <h2 class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.export_history()}</h2>
        {#if history.isPending}
          <span class="text-xs text-fg3" role="status">{m.export_history_loading()}</span>
        {:else if history.isError}
          <p class="flex items-center gap-3 text-xs text-danger" role="alert">
            {apiErrorMessage(history.error)}
            <Button variant="ghost" size="xs" onclick={() => history.refetch()}>{m.common_retry()}</Button>
          </p>
        {:else if past.length === 0}
          <span class="text-xs text-fg3">{m.export_history_empty()}</span>
        {:else}
          <div class="overflow-hidden rounded-lg border border-line bg-bg1/60 px-4">
            {#each past as record (record.export_id)}
              <ExportRecord
                {record}
                job={isActiveExport(record.status) ? jobs.get(record.job_id) : null}
                canReveal={platform.capabilities.revealInFileManager}
                reviewHref={reviewHrefFor(record)}
                busy={acting}
                oncancel={cancel}
                onresume={resume}
                onreveal={reveal}
              />
            {/each}
          </div>
        {/if}
      </section>
    {/if}
  </div>
</div>
{/if}

<Dialog.Root
  open={cardDialogOpen}
  onOpenChange={(next) => {
    if (!next && !cardSaving) cardDialogOpen = false;
  }}
>
  <Dialog.Content class="sm:max-w-[540px]" data-testid="preflight-personal-card-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.preflight_card_dialog_title()}</Dialog.Title>
      <Dialog.Description>{m.preflight_card_dialog_desc()}</Dialog.Description>
    </Dialog.Header>

    <form class="flex flex-col gap-3" onsubmit={confirmSavePersonalCard}>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <Segmented
          options={cardKinds}
          value={cardKind}
          onchange={(next) => (cardKind = next)}
          label={m.preflight_card_kind()}
          size="sm"
          data-testid="preflight-card-kind"
        />
        <label class="flex items-center gap-2 text-xs text-fg2">
          <Checkbox
            checked={cardIsOc}
            disabled={cardSaving}
            onCheckedChange={(next) => (cardIsOc = next === true)}
            data-testid="preflight-card-is-oc"
          />
          {m.preflight_card_is_oc()}
        </label>
      </div>

      <div class="grid gap-2.5 sm:grid-cols-2">
        <label class="flex flex-col gap-1 text-xs text-fg2">
          {m.preflight_card_name()}
          <Input
            bind:value={cardName}
            disabled={cardSaving}
            class="h-8 text-xs text-fg"
            placeholder={m.preflight_card_name_placeholder()}
            data-testid="preflight-card-name"
          />
        </label>
        <label class="flex flex-col gap-1 text-xs text-fg2">
          {m.preflight_card_canonical_tag()}
          <Input
            bind:value={cardCanonicalTag}
            disabled={cardSaving}
            class="h-8 font-mono text-xs text-fg"
            placeholder={m.preflight_card_canonical_placeholder()}
            data-testid="preflight-card-canonical"
          />
        </label>
      </div>

      <label class="flex flex-col gap-1 text-xs text-fg2">
        {cardKind === "concept" ? m.preflight_card_concept_tags() : m.preflight_card_looks()}
        <Input
          bind:value={cardLooksText}
          disabled={cardSaving}
          class="h-8 font-mono text-xs text-fg"
          placeholder={m.preflight_card_looks_placeholder()}
          data-testid="preflight-card-looks"
        />
      </label>

      <label class="flex flex-col gap-1 text-xs text-fg2">
        {m.preflight_card_style_medium()}
        <Input
          bind:value={cardStyleMediumText}
          disabled={cardSaving}
          class="h-8 font-mono text-xs text-fg"
          placeholder={m.preflight_card_style_medium_placeholder()}
          data-testid="preflight-card-style-medium"
        />
      </label>

      {#if cardOutfitClusters.length > 0}
        <div class="flex flex-col gap-1 rounded-sm border border-line bg-bg0/45 px-2.5 py-2">
          <span class="text-2xs font-medium text-fg3">
            {m.preflight_card_outfit_clusters({ count: cardOutfitClusters.length })}
          </span>
          <ul class="flex flex-wrap gap-1">
            {#each cardOutfitClusters as cluster, idx (idx)}
              {@const rec = cluster as { label?: string; count?: number }}
              <li class="rounded-sm border border-line2 bg-bg1 px-1.5 py-0.5 font-mono text-2xs text-fg2 tabular-nums">
                {rec.label ?? `#${idx + 1}`}{#if typeof rec.count === "number"} ({rec.count}){/if}
              </li>
            {/each}
          </ul>
        </div>
      {/if}

      <label class="flex flex-col gap-1 text-xs text-fg2">
        {m.preflight_card_notes()}
        <Textarea
          bind:value={cardNotes}
          disabled={cardSaving}
          rows={2}
          class="text-xs text-fg"
          placeholder={m.preflight_card_notes_placeholder()}
          data-testid="preflight-card-notes"
        />
      </label>

      {#if cardError}
        <p class="text-xs text-danger" role="alert">{cardError}</p>
      {/if}

      <Dialog.Footer>
        <Button type="button" variant="ghost" disabled={cardSaving} onclick={() => (cardDialogOpen = false)}>
          {m.common_cancel()}
        </Button>
        <Button
          type="submit"
          variant="primary"
          disabled={cardSaving || !cardName.trim()}
          data-testid="preflight-card-submit"
        >
          {#if cardSaving}<LoaderCircleIcon class="size-3.5 animate-spin" />{/if}
          {m.preflight_card_submit()}
        </Button>
      </Dialog.Footer>
    </form>
  </Dialog.Content>
</Dialog.Root>
