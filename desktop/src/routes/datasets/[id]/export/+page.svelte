<script lang="ts">
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import FolderIcon from "@lucide/svelte/icons/folder";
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
  import ExportSamples from "#lib/components/export/export-samples.svelte";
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
  let planError = $state.raw<{ key: string; code: string; message: string } | null>(null);
  // Only a signed plan provides counts for the exact manifest that was copied.
  let receipt = $state.raw<{ id: string; captions: number; prose: number } | null>(null);
  let starting = $state(false);
  let acting = $state(false);
  let currentId = $state<string | null>(null);
  let reportPane = $state<HTMLDivElement | null>(null);
  let targetInput = $state<HTMLInputElement | null>(null);
  let folderInput = $state<HTMLInputElement | null>(null);
  let fileOptions = $state<HTMLDetailsElement>();
  let captionOptionsPanel = $state<HTMLDetailsElement>();
  let missingPolicy = $state<HTMLSelectElement>();
  let captionMode = $state<HTMLSelectElement>();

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
    receipt = null;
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
  const targetIssue = $derived(issue === "target_required" || issue === "target_not_absolute");
  const triggerRequired = $derived(form.layout === "kohya" && !form.folder.trim());
  const hint = $derived(folderHint(form, dataset.name));
  const destination = $derived.by(() => {
    if (!hint || issue === "repeats_invalid") return null;
    const path = request.target_path;
    if (issue) return hint;
    const separator = path.startsWith("\\\\") || /^[A-Za-z]:\\/.test(path) ? "\\" : "/";
    return `${path.endsWith("/") || path.endsWith(separator) ? path : path + separator}${hint}`;
  });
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
  const resumable = $derived(current ? null : (records.find((record) => record.resumable) ?? null));
  const pinned = $derived(current ?? resumable);
  const past = $derived(records.filter((record) => record.export_id !== pinned?.export_id));
  const exporting = $derived(records.some((record) => isActiveExport(record.status)));
  const showReceipt = $derived(pinned?.status === "succeeded");
  const recordPrimary = $derived(!plan && !!pinned && (showReceipt || pinned.resumable));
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

  function editFolder() {
    if (fileOptions) fileOptions.open = true;
    folderInput?.focus();
    folderInput?.select();
  }

  function editCaptions() {
    if (missingPolicy && captionOptionsPanel) {
      captionOptionsPanel.open = true;
      missingPolicy.focus();
    } else {
      captionMode?.focus();
    }
  }

  function anotherExport() {
    currentId = null;
    reportPane?.scrollTo({ top: 0 });
    targetInput?.focus();
    targetInput?.select();
  }

  function reportFailure(error: unknown, key: string, startFailed = false) {
    const code = isApiError(error) ? error.code : "";
    const reason = code === "export_empty" ? m.export_plan_empty() : apiErrorMessage(error);
    planError = { key, code, message: startFailed ? m.export_start_failed({ reason }) : reason };
    reportPane?.scrollTo({ top: 0 });
  }

  async function preview() {
    if (!canPreview) return;
    if (showReceipt) currentId = null;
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
      reportFailure(error, key);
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
    const key = previewKey;
    const signed = fresh && plan?.preview_token ? plan : null;
    try {
      const body = signed ? { ...request, preview_token: signed.preview_token } : request;
      const record = await startExport(api, visit.id, body);
      // 页面自己给反馈：成功时不再弹通用的任务完成提示。
      jobs.silence(record.job_id);
      upsertExport(client, record);
      if (!isCurrent(visit)) return;
      currentId = record.export_id;
      receipt = signed
        ? { id: record.export_id, captions: signed.caption_count, prose: signed.prose_count ?? 0 }
        : null;
      plan = null;
      planKey = null;
    } catch (error) {
      if (!isCurrent(visit)) return;
      // 导出开始时已重算；之前的预览不再代表当前状态。
      planKey = null;
      if (isApiError(error) && [
        "approval_expired", "export_target_exists", "export_source_offline",
        "export_caption_unreadable", "export_prose_unreadable", "export_missing_prose",
      ].includes(error.code)) {
        starting = false;
        if (error.code === "approval_expired") toast.warning(m.export_plan_review_required());
        await preview();
      } else {
        reportFailure(error, key, true);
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

  const selectClass = "h-row w-full min-w-0 rounded-md border border-line2 bg-bg2 px-2 text-sm text-fg hover:border-line3";
  const optionClass = "grid grid-cols-[minmax(80px,32%)_minmax(0,1fr)] items-center gap-2 text-xs text-fg2";
  const summaryClass = "cursor-pointer py-2 text-sm font-medium text-fg2 hover:text-fg";
  const group = m.keys_group_export;
  useBindings("page", () => [
    { id: "export.preview", label: m.export_preview, group, palette: true, when: () => canPreview, run: () => void preview() },
    { id: "export.start", label: m.export_start, group, palette: true, when: () => canStart, run: () => void start() },
    ...(platform.capabilities.selectDirectory
      ? [{ id: "export.pick", label: m.export_target_pick, group, palette: true, run: () => void pickTarget() }]
      : []),
  ]);
</script>

{#snippet formIssue()}
  {#if issue}
    <p class="text-xs {issue === 'target_required' ? 'text-fg2' : 'text-warn'}" role="status" id="export-issue" data-testid="export-issue">{ISSUES[issue]()}</p>
  {/if}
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
    bind:this={captionMode}
    id="export-caption-mode"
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
    <span class="text-xs text-fg2">{m.export_separate_hint()}</span>
  {:else if form.captions && form.captionMode === "hybrid_txt"}
    <span class="text-xs text-fg2">{m.export_hybrid_hint()}</span>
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
        <select class={selectClass} bind:this={missingPolicy} bind:value={form.missingProse} data-testid="export-missing-prose">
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
          class="h-row text-sm text-fg"
          placeholder={m.export_blacklist_placeholder()}
          data-testid="export-blacklist"
        />
        <span class="text-xs text-fg2" data-testid="export-blacklist-hint">{m.export_blacklist_sync_hint()}</span>
      </label>
    {/if}
  </div>
{/snippet}

{#if owner === scope}
<div class="@container grid min-h-0 min-w-0 flex-1 grid-cols-[clamp(292px,36%,416px)_minmax(0,1fr)] grid-rows-[fit-content(50%)_minmax(0,1fr)] overflow-hidden bg-bg0" data-testid="export">
  <form
    class="row-span-2 flex min-h-0 min-w-0 flex-col border-r border-line bg-bg1"
    onsubmit={(event) => {
      event.preventDefault();
      void preview();
    }}
    data-testid="export-form"
  >
    <div class="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 py-5 @4xl:px-5">
      <div class="space-y-1">
        <h2 class="text-base font-semibold">{pinned ? m.export_next() : m.export_settings()}</h2>
        <p class="text-xs text-fg2" data-testid="export-copy-hint">{m.export_copy_hint()}</p>
      </div>
      <div class="space-y-1">
        <label for="export-target" class="block text-sm font-medium">{m.export_target()}</label>
        <div class="flex gap-2">
          <Input
            id="export-target"
            bind:ref={targetInput}
            bind:value={form.target}
            class="h-row min-w-0 flex-1 font-mono text-sm"
            placeholder={m.export_target_placeholder()}
            aria-invalid={issue === "target_not_absolute"}
            aria-describedby={targetIssue ? "export-issue" : undefined}
            aria-required="true"
            spellcheck={false}
            data-testid="export-target"
          />
          {#if platform.capabilities.selectDirectory}
            <Button
              class="h-row"
              variant={issue === "target_required" && !recordPrimary ? "primary" : "outline"}
              onclick={pickTarget}
              data-testid="export-pick"
            ><FolderSearchIcon />{m.export_target_pick()}</Button>
          {/if}
        </div>
        {#if targetIssue}{@render formIssue()}{/if}
      </div>

      <div class="space-y-3">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-sm font-medium">{m.export_layout()}</span>
          <Segmented options={layouts} value={form.layout} onchange={(next: ExportLayout) => (form.layout = next)} label={m.export_layout()} size="sm" class="min-h-row" data-testid="export-layout" />
        </div>
        {#if form.layout === "kohya" || form.captions}
          <div class="flex items-start gap-3">
            <label class="flex min-w-0 flex-1 flex-col gap-1 text-sm text-fg2">
              <span>
                {m.export_trigger()}
                {#if triggerRequired && !form.trigger.trim()}
                  <span class="ml-1 text-xs text-fg" aria-hidden="true">{m.export_required()}</span>
                {/if}
              </span>
              <Input
                bind:value={form.trigger}
                class="h-row"
                placeholder={m.export_trigger_placeholder()}
                aria-label={m.export_trigger()}
                aria-required={triggerRequired}
                aria-invalid={issue === "trigger_required"}
                aria-describedby={issue === "trigger_required" ? "export-issue" : undefined}
                data-testid="export-trigger"
              />
            </label>
            {#if form.layout === "kohya"}
              <label class="flex w-20 flex-col gap-1 text-sm text-fg2">
                {m.export_repeats()}
                <Input
                  type="number"
                  min={EXPORT_REPEATS_MIN}
                  max={EXPORT_REPEATS_MAX}
                  step={1}
                  value={String(form.repeats)}
                  oninput={(event) => (form.repeats = Number((event.currentTarget as HTMLInputElement).value))}
                  class="h-row tabular-nums"
                  aria-label={m.export_repeats()}
                  aria-invalid={issue === "repeats_invalid"}
                  aria-describedby={issue === "repeats_invalid" ? "export-issue" : undefined}
                  data-testid="export-repeats"
                />
              </label>
            {/if}
          </div>
        {/if}
        {#if issue === "trigger_required" || issue === "repeats_invalid"}
          {@render formIssue()}
        {/if}
        <details bind:this={fileOptions}>
          <summary class={summaryClass} data-testid="export-file-options">
            {m.export_file_options()}
            {#if hint && issue !== "repeats_invalid"}<span class="ml-2 text-xs wrap-anywhere text-fg3">{m.export_folder_hint({ name: hint })}</span>{/if}
          </summary>
          <div class="flex flex-col gap-2 pt-1">
            <label class={optionClass}>
              {m.export_folder()}
              <Input bind:ref={folderInput} bind:value={form.folder} class="h-row font-mono text-sm" placeholder={m.export_folder_placeholder()} data-testid="export-folder" />
            </label>
            <p class="text-xs text-fg2">{form.layout === "kohya" ? m.export_layout_kohya_hint() : m.export_layout_flat_hint()}</p>
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-xs text-fg2">{m.export_rename()}</span>
              <Segmented options={renames} value={form.rename} onchange={(next: ExportRename) => (form.rename = next)} label={m.export_rename()} size="sm" class="min-h-row" data-testid="export-rename" />
            </div>
            {#if form.rename === "sequential"}<p class="text-xs text-fg2">{m.export_rename_sequential_hint()}</p>{/if}
          </div>
        </details>
      </div>

      <div class="space-y-2 border-t border-line pt-4">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-sm font-medium">{m.ai_image_source()}</span>
          <label class="flex min-h-control items-center gap-2 text-xs">
            <input class="size-3.5 accent-gold" type="checkbox" bind:checked={originalImages} data-testid="export-original-images" />
            {m.ai_original()}
          </label>
        </div>
        <label class="block text-sm font-medium" for="export-caption-mode">{m.export_annotation_mode()}</label>
        {@render captionControl()}
        {#if form.captions}
          <details bind:this={captionOptionsPanel}>
            <summary class={summaryClass} data-testid="export-caption-options">
              {m.export_annotation_options()}
              {#if form.metadata}<span class="ml-2 text-xs text-fg2">metadata.jsonl</span>{/if}
            </summary>
            <div class="py-2">{@render captionOptions()}</div>
          </details>
        {/if}
      </div>
    </div>

    <div class="flex shrink-0 flex-wrap gap-2 border-t border-line px-4 py-4 @4xl:px-5">
      <Button type="submit" class="h-row flex-1" variant={canPreview && !fresh && !recordPrimary ? "primary" : "outline"} disabled={!canPreview} data-testid="export-preview">
        {#if planning}<LoaderCircleIcon class="animate-spin" />{/if}
        {plan && !fresh ? m.export_refresh() : m.export_preview()}
      </Button>
      <Button type="button" class="h-row flex-1" variant={fresh && canStart && !recordPrimary ? "primary" : "outline"} disabled={!canStart} onclick={start} data-testid="export-start">
        {#if starting}<LoaderCircleIcon class="animate-spin" />{/if}{m.export_start()}
      </Button>
    </div>
  </form>

  <!-- Keep progress and the receipt independent of the draft and history scroll position. -->
  {#if pinned}
    <div class="col-start-2 row-start-1 min-h-0 overflow-y-auto border-b border-line px-4 py-5 @4xl:px-6">
      <ExportRecord
        record={pinned}
        job={isActiveExport(pinned.status) ? jobs.get(pinned.job_id) : null}
        prominent
        primary={recordPrimary}
        counts={pinned.export_id === receipt?.id ? receipt : null}
        canReveal={platform.capabilities.revealInFileManager}
        reviewHref={reviewHrefFor(pinned)}
        busy={acting}
        oncancel={cancel}
        onresume={resume}
        onreveal={reveal}
        onanother={anotherExport}
      />
    </div>
  {/if}

  <div bind:this={reportPane} class="col-start-2 row-start-2 flex min-h-0 min-w-0 flex-col gap-5 overflow-y-auto px-4 py-5 @4xl:px-6">
    {#if planError?.key === previewKey}
      <div class="flex flex-wrap items-center gap-2 text-sm" role="alert">
        <p class="wrap-anywhere text-danger" data-testid="export-plan-error">{planError.message}</p>
        {#if planError.code === "export_empty"}
          <Button variant="outline" size="sm" href={`#/datasets/${encodeURIComponent(id)}/collect`}>{m.stage_collect()}</Button>
        {:else if planError.code === "export_folder_name_invalid"}
          <Button variant="outline" size="sm" onclick={editFolder}>{m.export_edit_folder()}</Button>
        {:else if planError.code.startsWith("target_")}
          <Button variant="outline" size="sm" onclick={() => targetInput?.focus()}>{m.export_target()}</Button>
        {:else}
          <Button variant="outline" size="sm" disabled={!canPreview} onclick={preview}>{m.export_preview()}</Button>
        {/if}
      </div>
    {/if}
    {#if plan}
      {#if !fresh && destination && !issue && destination !== plan.output_path}
        <div class="space-y-1 border-b border-line pb-4">
          <h2 class="text-base font-semibold">{m.export_destination()}</h2>
          <p class="font-mono text-base wrap-anywhere select-text" data-testid="export-destination">{destination}</p>
        </div>
      {/if}
      {#key plan}
        <ExportPlanView
          {plan}
          stale={!fresh}
          busy={planning || starting}
          bind:approvedToken
          oneditfolder={editFolder}
          oneditcaptions={editCaptions}
        />
      {/key}
    {:else if !pinned}
      <section class="flex flex-col gap-4" data-testid="export-plan-empty">
        <div class="flex flex-wrap items-baseline justify-between gap-2">
          <h2 class="text-base font-semibold">{m.export_destination()}</h2>
          {#if preflightMembers.data}
            <span class="text-sm tabular-nums" data-testid="export-draft-count">{m.export_preflight_total_images({ count: preflightMembers.data.total })}</span>
          {/if}
        </div>
        {#if destination}
          <p class="flex min-w-0 items-start gap-2 font-mono text-base text-fg select-text" data-testid="export-destination">
            <FolderIcon class="mt-1 size-4 shrink-0 text-fg2" /><span class="wrap-anywhere">{destination}</span>
          </p>
        {/if}
        {#if preflightMembers.data?.items.length}
          <ExportSamples datasetId={id} items={preflightMembers.data.items} {originalImages} />
        {:else if preflightMembers.data?.total === 0}
          <div class="flex flex-wrap items-center gap-2 text-sm text-fg2">
            {m.export_plan_empty()}
            <Button variant="outline" size="sm" href={`#/datasets/${encodeURIComponent(id)}/collect`}>{m.stage_collect()}</Button>
          </div>
        {:else if preflightMembers.isPending}
          <p role="status" class="text-xs text-fg2">{m.export_preflight_loading()}</p>
        {/if}
        <p class="text-xs leading-5 text-fg2">{m.export_preview_guide_body()}</p>
      </section>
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
      onretry={() => void preflightMembers.refetch()}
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

    {#if history.isPending || history.isError || past.length > 0 || !pinned}
      <section class="flex flex-col gap-2" data-testid="export-history">
        <h2 class="text-sm font-semibold text-fg">{m.export_history()}</h2>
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
          <div class="divide-y divide-line">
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
