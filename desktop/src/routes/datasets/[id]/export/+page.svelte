<script lang="ts">
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import FolderSearchIcon from "@lucide/svelte/icons/folder-search";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onDestroy, untrack } from "svelte";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { atlasQuery } from "#lib/api/queries/atlas.ts";
  import { captionsQuery, proseCaptionsQuery } from "#lib/api/queries/captions.ts";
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
    datasetEntityProfile,
    knowledgeTarget,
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
    suggestedCaptionMode,
    type ExportForm,
    type ExportFormIssue,
  } from "#lib/domain/export-plan.ts";
  import { buildPreflightReport } from "#lib/domain/preflight.ts";
  import { candidateCategoryLookup, storedBlacklist } from "#lib/domain/studio.ts";
  import { readTrainingBrief } from "#lib/domain/training-brief.ts";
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
  const prose = createQuery(() => ({ ...proseCaptionsQuery(api, id), notifyOnChangeProps: "all" as const }));
  const proseItems = $derived(prose.data?.list.items);
  const hasProse = $derived(proseItems?.some((item) => item.text.trim()) ?? false);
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
  const target = $derived(knowledgeTarget(brief, dataset.kind, dataset.triggerWord, dataset.name));
  const entityPrior = createQuery(() => knowledgeEntityPriorQuery(api, target.kind, target.tag));
  const profile = $derived(datasetEntityProfile(entityPrior.data, brief.unlistedOc));
  const characterPrior = $derived(entityProfileToCharacterPrior(profile));
  const artistPrior = $derived(entityProfileToArtistPrior(profile));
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

  let originalImages = $state(false);
  let form = $state<Form>(exportFormDefaults(""));
  let initialized = $state(false);
  let initialTarget = $state<typeof brief.annotationTarget>("both");
  let modeEdited = $state(false);
  // 黑名单默认同步打标阶段「标签工作室」（dataset.config.tag_blacklist），用户在这里改过以后仅作用于本次导出。
  const studioBlacklist = $derived(storedBlacklist(dataset.detail?.config));
  let blacklistEdited = $state(false);
  let initialBlacklist = "";
  let approvedToken = $state<string | null>(null);
  let plan = $state.raw<ExportPlan | null>(null);
  let planKey = $state<string | null>(null);
  let planning = $state(false);
  let planError = $state<string | null>(null);
  let starting = $state(false);
  let acting = $state(false);
  let currentId = $state<string | null>(null);
  let reportPane = $state<HTMLDivElement | null>(null);

  $effect(() => {
    owner = scope;
    form = exportFormDefaults("");
    originalImages = false;
    initialized = false;
    blacklistEdited = false;
    modeEdited = false;
    approvedToken = null;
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
    // 回到导出页时，保留正在运行的这条记录，完成后仍能直接审查。
    currentId = history.data?.find((record) => record.dataset_id === id && isActiveExport(record.status))?.export_id ?? null;
    untrack(() => {
      initialTarget = brief.annotationTarget;
      form = { ...exportFormDefaults(dataset.triggerWord, last, null, brief.annotationTarget) };
      initialBlacklist = form.blacklist;
      initialized = true;
    });
  });

  $effect(() => {
    const tags = studioBlacklist;
    if (!initialized || blacklistEdited) return;
    untrack(() => (form.blacklist = tags?.join(", ") ?? initialBlacklist));
  });

  // 在导出页编辑训练配置时，未手动选过的输出方式随目标更新。
  $effect(() => {
    if (!initialized || modeEdited || initialTarget === brief.annotationTarget) return;
    initialTarget = brief.annotationTarget;
    form.captionMode = suggestedCaptionMode(brief.annotationTarget);
  });
  const request = $derived({ ...exportRequest(form), ...(originalImages ? { image_source: "original" as const } : {}) });
  const usesProse = $derived(form.captions && (form.captionMode !== "tags_txt" || form.metadata));
  const usesTags = $derived(form.captions && (form.captionMode !== "nl_txt" || form.metadata || form.missingProse === "fallback_tags"));
  const outputTarget = $derived(!form.captions ? brief.annotationTarget
    : form.captionMode === "nl_txt" ? "prose" : form.captionMode === "tags_txt" ? "tags" : "both");
  const issue = $derived(exportFormIssue(form));
  const hint = $derived(folderHint(form, dataset.name));
  const exportStage = $derived(dataset.funnel.find(({ stage }) => stage === "export"));
  const previewKey = $derived(JSON.stringify([
    request, inputRevision, exportStage?.input_digest, exportStage?.output, preflightMembers.data?.total,
    form.captions ? captions.data?.etag : null, usesProse ? prose.data?.etag : null, hint,
  ]));
  const fresh = $derived(plan !== null && planKey === previewKey);
  // 改过选项再改回来也不能复用先前的勾选。
  $effect(() => {
    if (!fresh) approvedToken = null;
  });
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
      (!fresh || (plan !== null && !plan.target_exists && plan.blockers.length === 0 && plan.image_count > 0 &&
        (!plan.reintroduced_count || (!!plan.preview_token && approvedToken === plan.preview_token)))),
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
      entityTag: target.tag,
    }),
  );
  const knowledgeLookup = $derived(resolvedTagsToLookup(resolvedTags.data, profile));
  const resolvedByTag = $derived(indexResolvedTags(resolvedTags.data));

  const preflightLoading = $derived(preflightMembers.isPending || dataset.loading ||
    (outputTarget !== "tags" && prose.isPending) || (outputTarget !== "prose" && captions.isPending));
  const preflightReport = $derived(
    !preflightLoading && preflightMembers.data && dataset.kind
      ? buildPreflightReport({
          kind: dataset.kind,
          members: preflightMembers.data.items,
          totalSurviving: preflightMembers.data.total,
          sampledCap: preflightMembers.data.capped,
          captions: captions.data?.list.items ?? null,
          prose: proseItems,
          proseTrigger: request.nl_trigger_placement !== "none",
          triggerWord: form.trigger,
          pinTrigger: form.pinTrigger,
          blacklist: form.blacklist,
          currentRepeats: form.repeats,
          brief: { ...brief, annotationTarget: outputTarget },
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

  const workspace = useWorkspace();
  $effect(() => {
    workspace.blockers = fresh ? plan?.blockers : undefined;
    return () => { workspace.blockers = undefined; };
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
      artistPrior,
    });
    cardKind = draft.kind;
    cardName = draft.name;
    cardCanonicalTag = draft.canonical_tag ?? "";
    cardIsOc = Boolean(draft.is_oc);
    cardLooksText = (draft.looks ?? []).join(", ");
    cardStyleMediumText = (draft.style_medium_tags ?? []).join(", ");
    cardNotes = draft.notes ?? "";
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
    reportPane?.scrollTo({ top: 0 });
    const visit = scope;
    planning = true;
    approvedToken = null;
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
      const body = fresh && plan?.preview_token ? { ...request, preview_token: plan.preview_token } : request;
      const record = await startExport(api, visit.id, body);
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
      // 导出开始时已重算；之前的预览不再代表当前状态。
      planKey = null;
      if (isApiError(error) && error.code === "approval_expired") {
        starting = false;
        toast.warning(m.export_plan_review_required());
        await preview();
      } else {
        toast.error(m.export_start_failed({ reason: apiErrorMessage(error) }));
      }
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
    return `#${galleryStudioPath(location.source_id, location.directory_id, record.export_id)}`;
  }

  const layouts = [
    { value: "kohya" as const, label: m.export_layout_kohya() },
    { value: "flat" as const, label: m.export_layout_flat() },
  ];
  const renames = [
    { value: "none" as const, label: m.export_rename_none() },
    { value: "sequential" as const, label: m.export_rename_sequential() },
  ];

  const selectClass = "h-8 w-full min-w-0 rounded-md border border-line2 bg-bg2 px-2 text-xs text-fg hover:border-line3";
  const optionClass = "grid grid-cols-[112px_minmax(0,1fr)] items-center gap-3 text-xs text-fg2";
  const summaryClass = "cursor-pointer py-1.5 text-xs font-medium text-fg2 hover:text-fg";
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

{#snippet imageSourceControl()}
  <label class="flex items-center gap-2 text-xs text-fg2">
    <input class="accent-gold" type="checkbox" bind:checked={originalImages} data-testid="export-original-images" />
    {m.ai_original()}
  </label>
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
  <select
    class={selectClass}
    aria-label={m.export_annotation_mode()}
    data-testid="export-caption-mode"
    value={form.captions ? form.captionMode : "images"}
    onchange={(event) => {
      const mode = event.currentTarget.value as Form["captionMode"] | "images";
      modeEdited = true;
      form.captions = mode !== "images";
      if (mode !== "images") form.captionMode = mode;
    }}
  >
    <option value="separate_files">{m.export_mode_separate()}</option>
    <option value="tags_txt">{m.export_mode_tags()}</option>
    <option value="nl_txt">{m.export_mode_prose()}</option>
    <option value="hybrid_txt">{m.export_mode_hybrid()}</option>
    <option value="images">{m.export_mode_images()}</option>
  </select>
  {#if form.captions && form.captionMode === "separate_files"}
    <span class="text-2xs text-fg3">{m.export_separate_hint()}</span>
  {:else if form.captions && form.captionMode === "hybrid_txt"}
    <span class="text-2xs text-fg3">{m.export_hybrid_hint()}</span>
  {/if}
{/snippet}

{#snippet captionOptions()}
  <div class="flex flex-col gap-3">
    {#if form.captionMode === "hybrid_txt"}
      <label class={optionClass}>{m.export_hybrid_separator()}
        <select class={selectClass} bind:value={form.hybridSeparator} data-testid="export-hybrid-separator">
          <option value="newline">{m.export_hybrid_newline()}</option>
          <option value="period">{m.export_hybrid_period()}</option>
        </select>
      </label>
      <label class={optionClass}>{m.export_hybrid_order()}
        <select class={selectClass} bind:value={form.hybridOrder} data-testid="export-hybrid-order">
          <option value="tags_first">{m.export_hybrid_tags_first()}</option>
          <option value="nl_first">{m.export_hybrid_prose_first()}</option>
        </select>
      </label>
      <label class={optionClass}>{m.export_hybrid_scope()}
        <select class={selectClass} bind:value={form.hybridTags} data-testid="export-hybrid-tags">
          <option value="full_cleaned">{m.export_hybrid_all()}</option>
          <option value="anchors_only">{m.export_hybrid_anchors()}</option>
        </select>
      </label>
    {/if}
    {#if form.captionMode === "nl_txt"}
      <label class={optionClass}>{m.export_missing_prose()}
        <select class={selectClass} bind:value={form.missingProse} data-testid="export-missing-prose">
          <option value="block">{m.export_missing_block()}</option>
          <option value="empty">{m.export_missing_empty()}</option>
          <option value="fallback_tags">{m.export_missing_fallback()}</option>
        </select>
      </label>
    {/if}
    {@render check(form.metadata, (value) => (form.metadata = value), m.export_metadata(), "export-metadata")}
    {#if usesProse && (hasProse || form.captionMode === "nl_txt" || form.captionMode === "hybrid_txt" || form.proseTrigger !== "none")}
      <label class={optionClass}>{m.export_prose_trigger()}
        <select class={selectClass} bind:value={form.proseTrigger} data-testid="export-prose-trigger">
          <option value="none">{m.export_trigger_none()}</option>
          <option value="prefix">{m.export_trigger_prefix()}</option>
          <option value="suffix">{m.export_trigger_suffix()}</option>
        </select>
      </label>
    {/if}
    {#if usesTags}
      {@render check(form.pinTrigger, (value) => (form.pinTrigger = value), m.export_tags_pin(), "export-pin-trigger")}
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
<div class="grid min-h-0 flex-1 grid-cols-[minmax(380px,460px)_minmax(0,1fr)] grid-rows-[fit-content(40%)_minmax(0,1fr)] overflow-hidden" data-testid="export">
  <form
    class="row-span-2 flex min-h-0 flex-col gap-4 overflow-y-auto border-r border-line bg-bg1/45 px-7 py-5"
    onsubmit={(event) => {
      event.preventDefault();
      void preview();
    }}
    data-testid="export-form"
  >
    {@render field(m.export_target(), targetControl)}
    {@render field(m.export_layout(), layoutControl, form.layout === "kohya" ? m.export_layout_kohya_hint() : m.export_layout_flat_hint())}
    {@render field(m.ai_image_source(), imageSourceControl, originalImages ? undefined : m.ai_effective())}
    {@render field(m.export_annotation_mode(), captionControl)}
    <details class="border-t border-line pt-2">
      <summary class={summaryClass} data-testid="export-file-options">
        {m.export_file_options()}
        {#if hint}<span class="ml-2 text-2xs break-all text-fg3">{m.export_folder_hint({ name: hint })}</span>{/if}
      </summary>
      <div class="flex flex-col gap-3 pt-2">
        {#if form.layout === "kohya"}
          {@render field(m.export_repeats(), repeatsControl)}
        {/if}
        {#if form.layout === "kohya" || form.captions}
          {@render field(m.export_trigger(), triggerControl)}
        {/if}
        {@render field(m.export_folder(), folderControl)}
        {@render field(m.export_rename(), renameControl, form.rename === "sequential" ? m.export_rename_sequential_hint() : undefined)}
      </div>
    </details>
    {#if form.captions}
      <details class="border-t border-line pt-2">
        <summary class={summaryClass} data-testid="export-caption-options">
          {m.export_annotation_options()}
          {#if form.metadata}<span class="ml-2 text-2xs text-fg2">metadata.jsonl</span>{/if}
        </summary>
        <div class="pt-2">{@render captionOptions()}</div>
      </details>
    {/if}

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
    <p class="text-xs leading-5 text-fg2" data-testid="export-copy-hint">{m.export_copy_hint()}</p>
  </form>

  <!-- 当前记录留在检查列表之外，任务完成时不改变用户正在查看的位置。 -->
  {#if pinned}
    <div class="min-h-0 overflow-y-auto px-7 pt-5">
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
    </div>
  {/if}

  <div bind:this={reportPane} class="col-start-2 row-start-2 flex min-h-0 flex-col gap-5 overflow-y-auto px-7 py-5">
    {#if plan}
      {#key plan}
        <ExportPlanView {plan} stale={!fresh} busy={planning || starting} bind:approvedToken />
      {/key}
    {/if}
    <PreflightRadar
      report={preflightReport}
      loading={preflightLoading}
      captionsUnavailable={captions.isError}
      proseUnavailable={outputTarget !== "tags" && prose.isError}
      layout={form.layout}
      datasetId={id}
      {originalImages}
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

    {#if !plan && !pinned}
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
