<script lang="ts">
  import { useQueryClient } from "@tanstack/svelte-query";
  import { setContext } from "svelte";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    applyCaptionEdit,
    captionKeys,
    captionOps,
    editCaption,
    invalidateCaptions,
    type CaptionBatchSummary,
    type CaptionOpsRequest,
    type CaptionsSnapshot,
  } from "#lib/api/queries/captions.ts";
  import {
    applyFunnel,
    datasetKeys,
    decideMembers,
    updateDataset,
    type DatasetDetail,
    type DatasetKind,
  } from "#lib/api/queries/datasets.ts";
  import {
    invalidateKnowledgePersonal,
    upsertKnowledgeOverride,
  } from "#lib/api/queries/knowledge.ts";
  import {
    invalidateKnowledgeStudioTags,
    savePersonalTagOverride,
    type KnowledgeResolvedTag,
  } from "#lib/api/queries/knowledge-studio.ts";
  import { useCaptionFeedback } from "#lib/components/captions/batch-feedback.svelte.ts";
  import { dedupe, normalizeTag, type CaptionOp, type CategoryLookup } from "#lib/domain/captions.ts";
  import type { CandidateScoreRow, SubThresholdRepairItem } from "#lib/domain/distill.ts";
  import type { CharacterPriorProfile, KnowledgeLookup, LoraSlot } from "#lib/domain/knowledge-types.ts";
  import { estimateClipTokens, PREFLIGHT_CLIP_TOKEN_LIMIT } from "#lib/domain/preflight.ts";
  import {
    blacklistOf,
    EMPTY_DRAFT,
    expectedVersions,
    toggleBlacklist,
    withBlacklist,
    type OpDraft,
  } from "#lib/domain/studio.ts";
  import { primaryTargetEntity, readTrainingBrief, type TrainingBrief } from "#lib/domain/training-brief.ts";
  import { m } from "#lib/paraglide/messages.js";

  import CaptionStudio, { type StudioItem } from "./caption-studio.svelte";
  import { setDistillContext } from "./distill-context.ts";
  import { createGalleryReviewActions } from "./gallery-studio-state.ts";
  import OpDialog from "./op-dialog.svelte";
  import { primaryOtherName, quoteSearchTag } from "./semantic-helpers.ts";
  import SubThresholdRepairDialog, { type RepairCandidateAsset } from "./sub-threshold-repair-dialog.svelte";

  interface QueryLike<T> {
    readonly data: T | undefined;
    readonly isSuccess: boolean;
    readonly isError: boolean;
    readonly error: unknown;
    readonly refetch: () => Promise<unknown>;
  }

  const EMPTY_RESOLVED_MAP: ReadonlyMap<string, KnowledgeResolvedTag> = new Map();
  const DECISION_BATCH = 500;

  const {
    datasetId,
    datasetKind,
    triggerWord,
    datasetConfig,
    captions,
    batches,
    categoryOf,
    brief = null,
    knowledge = null,
    resolvedByTag = EMPTY_RESOLVED_MAP,
    characterPrior = null,
    clusterOf = null,
    candidateScores = null,
    activeThreshold = 0.35,
    onfocusAsset,
  }: {
    datasetId: string;
    datasetKind?: DatasetKind;
    triggerWord: string;
    datasetConfig: Readonly<Record<string, unknown>> | null | undefined;
    captions: QueryLike<CaptionsSnapshot>;
    batches: QueryLike<readonly CaptionBatchSummary[]>;
    categoryOf: CategoryLookup | undefined;
    brief?: TrainingBrief | null;
    knowledge?: KnowledgeLookup | null;
    resolvedByTag?: ReadonlyMap<string, KnowledgeResolvedTag>;
    characterPrior?: CharacterPriorProfile | null;
    clusterOf?: ReadonlyMap<string, number | string> | null;
    candidateScores?: readonly CandidateScoreRow[] | null;
    activeThreshold?: number | ((tag: string) => number);
    onfocusAsset?: (assetId: string) => void;
  } = $props();

  const api = useApi();
  const client = useQueryClient();

  let saving = $state(false);
  let canUndo = $state(false);
  let studioSearch = $state("");
  const actions = createGalleryReviewActions((busy) => (saving = busy), (available) => (canUndo = available));
  const feedback = useCaptionFeedback(() => datasetId, { runUndo: actions.run });

  const items = $derived(captions.data?.list.items ?? []);
  const itemById = $derived(new Map(items.map((item) => [item.asset_id, item])));
  const effectiveTrigger = $derived(triggerWord || captions.data?.list.trigger_word || "");
  const effectiveBrief = $derived(brief ?? readTrainingBrief(datasetConfig));
  const overTokenBudget = $derived(
    items.some((item) => estimateClipTokens(item.tags) > PREFLIGHT_CLIP_TOKEN_LIMIT),
  );
  const nameOf = (assetId: string) => itemById.get(assetId)?.name ?? assetId;

  let pendingBlacklist = $state.raw<readonly string[] | null>(null);
  let blacklistEpoch = 0;
  let blacklistFlushScheduled = false;
  let blacklistInFlight = Promise.resolve();
  const blacklist = $derived(pendingBlacklist ?? blacklistOf(datasetConfig));

  function commitBlacklist(next: readonly string[]) {
    const current = pendingBlacklist ?? blacklistOf(datasetConfig);
    if (next.length === current.length && next.every((item, index) => item === current[index])) return;
    pendingBlacklist = next;
    blacklistEpoch += 1;
    if (blacklistFlushScheduled) return;
    blacklistFlushScheduled = true;
    queueMicrotask(() => {
      blacklistFlushScheduled = false;
      const target = pendingBlacklist;
      if (!target) return;
      const snapshotEpoch = blacklistEpoch;
      const ownerId = datasetId;
      blacklistInFlight = blacklistInFlight.then(async () => {
        try {
          const latestDetail = client.getQueryData<DatasetDetail>(datasetKeys.detail(ownerId));
          const updated = await updateDataset(api, ownerId, { config: withBlacklist(latestDetail?.config ?? datasetConfig, target) });
          client.setQueryData(datasetKeys.detail(ownerId), updated);
          void client.invalidateQueries({ queryKey: datasetKeys.list() });
          if (blacklistEpoch === snapshotEpoch) pendingBlacklist = null;
        } catch (error) {
          if (blacklistEpoch === snapshotEpoch) pendingBlacklist = null;
          toast.error(m.studio_blacklist_failed({ reason: apiErrorMessage(error) }));
        }
      });
    });
  }

  function toggleBlacklisted(tag: string) {
    const current = pendingBlacklist ?? blacklistOf(datasetConfig);
    commitBlacklist(toggleBlacklist(current, tag));
  }

  function addBlacklistTags(tags: readonly string[]) {
    const current = pendingBlacklist ?? blacklistOf(datasetConfig);
    const additions = tags.map((tag) => tag.trim()).filter(Boolean);
    if (!additions.length) return;
    commitBlacklist(dedupe([...current, ...additions]));
  }

  let distillOpOpen = $state(false);
  let distillOpDraft = $state.raw<OpDraft>(EMPTY_DRAFT);
  let distillOpIds = $state.raw<readonly string[]>([]);
  let distillOpTargets = $state.raw<readonly StudioItem[]>([]);
  let distillOpVersions = $state.raw<Record<string, string>>({});

  function openDistillBatchRemove(tags: readonly string[]) {
    const cleaned = dedupe(tags.map((tag) => tag.trim()).filter(Boolean));
    if (saving || !cleaned.length || !items.length) return;
    const ids = items.map((item) => item.asset_id);
    distillOpIds = ids;
    distillOpTargets = items;
    distillOpVersions = expectedVersions(items, ids);
    distillOpDraft = { ...EMPTY_DRAFT, kind: "remove", tags: cleaned.join(", ") };
    distillOpOpen = true;
  }

  function assetIdsCarryingTag(tag: string): string[] {
    const key = normalizeTag(tag);
    if (!key) return [];
    const matched: string[] = [];
    for (const item of items) {
      if (item.tags.some((t) => normalizeTag(t) === key)) matched.push(item.asset_id);
    }
    return matched;
  }

  async function replaceDeprecatedAlias(from: string, to: string) {
    const ids = assetIdsCarryingTag(from);
    if (saving || !ids.length) return;
    const versions = expectedVersions(items, ids);
    try {
      await actions.run(async () => {
        const result = await opRequest(ids, { op: "replace", from, to }, versions, false);
        if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
        await feedback.written(result, m.studio_hygiene_replace_done({ from, to, count: result.stats.written }));
      });
    } catch (error) {
      toast.error(m.studio_hygiene_op_failed({ reason: apiErrorMessage(error) }));
    }
  }

  async function mergeNearSynonym(tag: string, target: string) {
    const ids = assetIdsCarryingTag(tag);
    if (saving || !ids.length) return;
    const versions = expectedVersions(items, ids);
    try {
      await actions.run(async () => {
        const result = await opRequest(ids, { op: "merge", tags: [tag], into: target }, versions, false);
        if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
        await feedback.written(result, m.studio_hygiene_merge_done({ tag, target, count: result.stats.written }));
      });
    } catch (error) {
      toast.error(m.studio_hygiene_op_failed({ reason: apiErrorMessage(error) }));
    }
  }

  let repairOpen = $state(false);
  let activeRepair = $state.raw<SubThresholdRepairItem | null>(null);

  const repairAssets = $derived.by((): RepairCandidateAsset[] => {
    if (!activeRepair) return [];
    return activeRepair.missedAssetIds.map((assetId) => {
      const item = itemById.get(assetId);
      return {
        assetId,
        name: item?.name ?? assetId,
        score: activeRepair!.scores[assetId] ?? 0,
        captionPreview: item?.tags.slice(0, 8).join(", ") ?? "",
      };
    });
  });

  const repairOtherName = $derived(
    activeRepair ? primaryOtherName(resolvedByTag.get(normalizeTag(activeRepair.tag)), activeRepair.tag) : null,
  );

  function openSubThresholdRepair(repair: SubThresholdRepairItem) {
    if (saving || !repair.missedAssetIds.length) return;
    activeRepair = repair;
    repairOpen = true;
  }

  async function confirmSubThresholdRepair(tag: string, assetIds: readonly string[]) {
    if (!assetIds.length) return;
    const versions = expectedVersions(items, assetIds);
    const applied = await actions.run(async () => {
      const result = await opRequest(assetIds, { op: "add", tags: [tag], position: "back" }, versions, false);
      if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
      await feedback.written(result, m.studio_repair_done({ count: result.stats.written, tag }));
      return true;
    });
    if (!applied) throw new Error(m.studio_gallery_busy());
  }

  function filterStudioByTag(tag: string) {
    studioSearch = quoteSearchTag(tag);
  }

  const EXCLUDE_UNDO_PREFIX = "__ldos_tag_exclude__:";
  let excludeUndoSeq = 0;
  const excludedUndoMap = new Map<string, { readonly assetIds: readonly string[]; readonly tag: string }>();

  const STUDIO_DISTILL_EXTRAS_KEY = Symbol.for("ldos:studio-distill-extras");

  const targetEntityTag = $derived(
    primaryTargetEntity(
      effectiveBrief,
      datasetKind === "style" ? "artist" : datasetKind === "character" ? "character" : undefined,
    )?.canonicalTag ?? null,
  );
  const captionTexts = $derived(items.map((item) => item.text || item.tags.join(", ")));

  async function restoreExcludedImages(
    assetIds: readonly string[],
    tag: string,
    options?: { readonly lockHeld?: boolean },
  ): Promise<boolean> {
    if (!assetIds.length) return false;
    const execute = async (): Promise<boolean> => {
      try {
        for (let start = 0; start < assetIds.length; start += DECISION_BATCH) {
          const result = await decideMembers(api, datasetId, {
            stage: "tag",
            asset_ids: assetIds.slice(start, start + DECISION_BATCH),
            decision: "clear",
            reason: "",
          });
          applyFunnel(client, result.funnel);
        }
        await Promise.all([
          invalidateCaptions(client, datasetId),
          client.invalidateQueries({ queryKey: datasetKeys.membersAll(datasetId) }),
          client.invalidateQueries({ queryKey: datasetKeys.list() }),
        ]);
        toast.success(m.studio_hygiene_exclude_undone({ count: assetIds.length, tag }));
        return true;
      } catch (error) {
        toast.error(m.studio_hygiene_exclude_failed({ reason: apiErrorMessage(error) }));
        return false;
      }
    };
    if (options?.lockHeld) return execute();
    return (await actions.run(execute)) ?? false;
  }

  async function handleUndoBatch(batchId: string, options?: { lockHeld?: boolean }): Promise<boolean> {
    if (batchId.startsWith(EXCLUDE_UNDO_PREFIX)) {
      const entry = excludedUndoMap.get(batchId);
      if (!entry) return true;
      excludedUndoMap.delete(batchId);
      return restoreExcludedImages(entry.assetIds, entry.tag, options);
    }
    return feedback.undo(batchId, options);
  }

  async function excludeAntiPatternImages(tag: string) {
    const matchedIds = assetIdsCarryingTag(tag);
    if (saving || !matchedIds.length) return;
    try {
      await actions.run(async () => {
        for (let start = 0; start < matchedIds.length; start += DECISION_BATCH) {
          const result = await decideMembers(api, datasetId, {
            stage: "tag",
            asset_ids: matchedIds.slice(start, start + DECISION_BATCH),
            decision: "exclude",
            reason: "antipattern",
          });
          applyFunnel(client, result.funnel);
        }
        const trimmedSearch = studioSearch.trim();
        if (trimmedSearch === quoteSearchTag(tag) || trimmedSearch === tag.trim()) {
          studioSearch = "";
        }
        const undoToken = `${EXCLUDE_UNDO_PREFIX}${++excludeUndoSeq}`;
        excludedUndoMap.set(undoToken, { assetIds: matchedIds, tag });
        actions.remember({ kind: "caption", batchId: undoToken });
        await Promise.all([
          invalidateCaptions(client, datasetId),
          client.invalidateQueries({ queryKey: datasetKeys.membersAll(datasetId) }),
          client.invalidateQueries({ queryKey: datasetKeys.list() }),
        ]);
        toast.success(m.studio_hygiene_exclude_done({ count: matchedIds.length, tag }), {
          action: {
            label: m.captions_undo(),
            onClick: () => {
              excludedUndoMap.delete(undoToken);
              void restoreExcludedImages(matchedIds, tag);
            },
          },
        });
      });
    } catch (error) {
      toast.error(m.studio_hygiene_exclude_failed({ reason: apiErrorMessage(error) }));
    }
  }

  async function rememberTagPreference(
    tag: string,
    preference: "bind_to_trigger" | "keep_for_prompt" | "antipattern" | "clear_antipattern",
    options: { readonly scope?: "entity" | "global"; readonly currentSlot?: LoraSlot | null } = {},
  ) {
    const scope =
      options.scope === "global" || !targetEntityTag ? "global" : `entity:${targetEntityTag}`;
    const lora_slot: LoraSlot =
      preference === "bind_to_trigger"
        ? datasetKind === "style"
          ? "style_medium"
          : "identity_permanent"
        : preference === "keep_for_prompt"
          ? options.currentSlot === "expression_pose"
            ? "expression_pose"
            : "identity_mutable"
          : (options.currentSlot ?? "style_medium");
    const image_action_hint = preference === "antipattern" ? "exclude_image" : "";
    try {
      await upsertKnowledgeOverride(api, {
        scope,
        tag,
        lora_slot,
        image_action_hint,
      });
      await Promise.all([
        invalidateKnowledgePersonal(client),
        invalidateKnowledgeStudioTags(client),
      ]);
      toast.success(m.studio_preference_saved({ tag }));
    } catch (error) {
      toast.error(m.studio_override_failed({ reason: apiErrorMessage(error) }));
    }
  }

  async function rememberTagsPreference(
    tags: readonly string[],
    preference: "bind_to_trigger" | "keep_for_prompt",
  ) {
    const cleaned = dedupe(tags.map((tag) => tag.trim()).filter(Boolean));
    if (!cleaned.length) return;
    const scope = targetEntityTag ? `entity:${targetEntityTag}` : "global";
    const lora_slot: LoraSlot =
      preference === "bind_to_trigger"
        ? datasetKind === "style"
          ? "style_medium"
          : "identity_permanent"
        : "identity_mutable";
    try {
      await Promise.all(
        cleaned.map((tag) =>
          upsertKnowledgeOverride(api, {
            scope,
            tag,
            lora_slot,
            image_action_hint: "",
          }),
        ),
      );
      await Promise.all([
        invalidateKnowledgePersonal(client),
        invalidateKnowledgeStudioTags(client),
      ]);
      toast.success(m.studio_preference_saved_batch({ count: cleaned.length }));
    } catch (error) {
      toast.error(m.studio_override_failed({ reason: apiErrorMessage(error) }));
    }
  }

  async function handleOverrideSlot(
    tag: string,
    slot: LoraSlot | "",
    scope: "dataset" | "global",
    imageActionHint?: "" | "exclude_image",
  ) {
    try {
      await savePersonalTagOverride(api, {
        scope: scope === "dataset" ? `dataset:${datasetId}` : "global",
        tag,
        lora_slot: slot,
        ...(imageActionHint !== undefined ? { image_action_hint: imageActionHint } : {}),
      });
      await invalidateKnowledgeStudioTags(client);
      toast.success(m.studio_override_saved({ tag }));
    } catch (error) {
      toast.error(m.studio_override_failed({ reason: apiErrorMessage(error) }));
    }
  }

  setContext(STUDIO_DISTILL_EXTRAS_KEY, {
    get captions() {
      return captionTexts;
    },
    get targetEntityTag() {
      return targetEntityTag;
    },
    onrememberPreference: rememberTagPreference,
    onrememberPreferences: rememberTagsPreference,
  });

  setDistillContext({
    get datasetId() {
      return datasetId;
    },
    get datasetKind() {
      return datasetKind;
    },
    get brief() {
      return effectiveBrief;
    },
    get knowledge() {
      return knowledge;
    },
    get resolvedByTag() {
      return resolvedByTag;
    },
    get characterPrior() {
      return characterPrior;
    },
    get clusterOf() {
      return clusterOf;
    },
    get candidateScores() {
      return candidateScores;
    },
    get activeThreshold() {
      return activeThreshold;
    },
    get overTokenBudget() {
      return overTokenBudget;
    },
    get saving() {
      return saving;
    },
    onaddBlacklist: addBlacklistTags,
    onbatchRemove: openDistillBatchRemove,
    onreplaceAlias: (from, to) => void replaceDeprecatedAlias(from, to),
    onmergeSynonym: (tag, target) => void mergeNearSynonym(tag, target),
    onopenRepair: openSubThresholdRepair,
    onfilterTag: filterStudioByTag,
    onexcludeAntiPattern: (tag) => void excludeAntiPatternImages(tag),
    onoverrideSlot: handleOverrideSlot,
  });

  async function handleEdit(item: StudioItem, text: string) {
    const response = await editCaption(api, datasetId, item.asset_id, { text, expected_version: item.version });
    applyCaptionEdit(client, datasetId, response);
    void client.invalidateQueries({ queryKey: captionKeys.batches(datasetId) });
    return { batchId: response.batch_id };
  }

  function opRequest(
    assetIds: readonly string[],
    op: CaptionOp,
    expectedVersions: Record<string, string>,
    dryRun: boolean,
  ) {
    return captionOps(api, datasetId, {
      asset_ids: [...assetIds],
      ops: [op] as CaptionOpsRequest["ops"],
      expected_versions: expectedVersions,
      dry_run: dryRun,
      sample_limit: dryRun ? 6 : 0,
    });
  }

  async function applyDistillOp(op: CaptionOp) {
    const applied = await actions.run(async () => {
      const result = await opRequest(distillOpIds, op, distillOpVersions, false);
      if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
      await feedback.written(result, m.studio_op_done({ count: result.stats.written }));
      return true;
    });
    if (!applied) throw new Error(m.studio_gallery_busy());
  }
</script>

<CaptionStudio
  {items}
  bind:search={studioSearch}
  {onfocusAsset}
  ready={captions.isSuccess}
  error={captions.isError ? captions.error : null}
  onretry={() => void captions.refetch()}
  batches={batches.data}
  batchesError={batches.isError ? batches.error : null}
  onretryBatches={() => void batches.refetch()}
  historyLabel={m.studio_dataset_history()}
  triggerWord={effectiveTrigger}
  {categoryOf}
  categoryUnavailableMessage={m.studio_dataset_category_unavailable()}
  {blacklist}
  onblacklist={toggleBlacklisted}
  workspaceLabel={m.studio_dataset_title()}
  viewControlsLabel={m.studio_dataset_view_controls()}
  queryPlaceholder={m.studio_dataset_query_placeholder()}
  emptyMessage={m.studio_dataset_no_results()}
  dataDataset={datasetId}
  {actions}
  {saving}
  {canUndo}
  onedit={handleEdit}
  onpreviewOp={(assetIds, op, versions) => opRequest(assetIds, op, versions, true)}
  onapplyOp={(assetIds, op, versions) => opRequest(assetIds, op, versions, false)}
  onwritten={feedback.written}
  onundoBatch={handleUndoBatch}
  onrefresh={() => void invalidateCaptions(client, datasetId)}
/>

<OpDialog
  bind:open={distillOpOpen}
  initial={distillOpDraft}
  targets={distillOpTargets}
  triggerWord={effectiveTrigger}
  {nameOf}
  preview={(op) => opRequest(distillOpIds, op, distillOpVersions, true)}
  apply={applyDistillOp}
/>

<SubThresholdRepairDialog
  {datasetId}
  bind:open={repairOpen}
  repair={activeRepair}
  otherName={repairOtherName}
  assets={repairAssets}
  onconfirm={confirmSubThresholdRepair}
/>
