<script lang="ts">
  import { useQueryClient } from "@tanstack/svelte-query";
  import { useWorkspace } from "../ai/workspace.svelte.ts";
  import { localDecisions } from "./text-tools.ts";
  import TagAudit from "./tag-audit.svelte";
  import { setContext, untrack } from "svelte";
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
  import { frequencyScope, matchingIds, dedupe, normalizeTag, type CaptionOp, type CategoryLookup } from "#lib/domain/captions.ts";
  import { distillSemanticTags, type CandidateScoreRow, type DistillInputTag, type SubThresholdRepairItem } from "#lib/domain/distill.ts";
  import type { CharacterPriorProfile, KnowledgeLookup, LoraSlot } from "#lib/domain/knowledge-types.ts";
  import { estimateClipTokens, PREFLIGHT_CLIP_TOKEN_LIMIT } from "#lib/domain/preflight.ts";
  import {
    blacklistOf,
    toggleBlacklist,
    withBlacklist,
  } from "#lib/domain/studio.ts";
  import { primaryTargetEntity, readTrainingBrief, type TrainingBrief } from "#lib/domain/training-brief.ts";
  import { m } from "#lib/paraglide/messages.js";

  import CaptionStudio, { type StudioItem } from "./caption-studio.svelte";
  import { setDistillContext, type DistillScope } from "./distill-context.ts";
  import { createGalleryReviewActions } from "./gallery-studio-state.ts";
  import OpDialog from "./op-dialog.svelte";
  import { primaryOtherName } from "./semantic-helpers.ts";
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
    datasetName,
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
    datasetName: string;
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
  const actions = createGalleryReviewActions((busy) => (saving = busy), (available) => (canUndo = available));
  const feedback = useCaptionFeedback(() => datasetId, { runUndo: actions.run });

  const target = $derived({ kind: "dataset" as const, name: datasetName });
  const items = $derived(captions.data?.list.items ?? []);
  const itemById = $derived(new Map(items.map((item) => [item.asset_id, item])));
  const effectiveTrigger = $derived(triggerWord || captions.data?.list.trigger_word || "");
  const effectiveBrief = $derived(brief ?? readTrainingBrief(datasetConfig));
  const nameOf = (assetId: string) => itemById.get(assetId)?.name ?? assetId;

  const workspace=useWorkspace();
  const session=untrack(()=>workspace.textTools(datasetId));
  let auditOpen=$state(false);
  $effect(()=>{
    const req=workspace.request;
    if(req?.dataset===datasetId && req.to==="audit" && !saving){workspace.request=null;auditOpen=true;}
  });

  function buildScope(rows: readonly StudioItem[]): DistillScope {
    const { table, idsByTag } = frequencyScope(rows, { triggerWord: effectiveTrigger, categoryOf });
    const entries: DistillInputTag[] = [];
    if (table.trigger) entries.push({ ...table.trigger, category: "character" });
    for (const { category, rows } of table.groups) {
      for (const row of rows) entries.push({ ...row, category });
    }
    const members = candidateScores?.length && rows !== items
      ? new Set(rows.map((item) => item.asset_id))
      : itemById;
    return {
      table, idsByTag, entries,
      captions: rows.map((item) => item.text || item.tags.join(", ")),
      candidateScores: candidateScores?.filter((row) => members.has(row.assetId)) ?? null,
      overTokenBudget: rows.some((item) => estimateClipTokens(item.tags) > PREFLIGHT_CLIP_TOKEN_LIMIT),
    };
  }

  function summarize({ table, entries, captions, candidateScores, overTokenBudget }: DistillScope) {
    if (!datasetKind) return null;
    return distillSemanticTags({
      kind: datasetKind, total: table.total, entries, captions, brief: effectiveBrief, triggerWord: effectiveTrigger,
      blacklist, knowledge, characterPrior, clusterOf, candidateScores, activeThreshold, overTokenBudget,
    });
  }

  // The audit always reviews the dataset, even when opened from a filtered result.
  const datasetScope = $derived(buildScope(items));
  const datasetSummary = $derived(summarize(datasetScope));
  const rules = $derived(localDecisions(datasetSummary));
  let pendingBlacklist = $state.raw<readonly string[] | null>(null);
  let blacklistEpoch = 0;
  let blacklistInFlight = Promise.resolve(true);
  const blacklist = $derived(pendingBlacklist ?? blacklistOf(datasetConfig));

  function commitBlacklist(next: readonly string[]) {
    const current = pendingBlacklist ?? blacklistOf(datasetConfig);
    if (next.length === current.length && next.every((item, index) => item === current[index])) return Promise.resolve(true);
    if (next.length > 500) { toast.error(m.audit_over_limit()); return Promise.resolve(false); }
    // A queued click is based on the preceding local click, never on a newly
    // fetched snapshot whose changes the user could not have seen.
    const queued = !!pendingBlacklist;
    const base = pendingBlacklist ? withBlacklist(datasetConfig,pendingBlacklist) : datasetConfig ?? {};
    pendingBlacklist = next;
    const epoch = ++blacklistEpoch;
    const ownerId = datasetId;
    blacklistInFlight = blacklistInFlight.then(async (ok) => {
      try {
        if (queued && !ok) return false;
        const updated = await updateDataset(api, ownerId, { config: withBlacklist(base, next), expected_config: base });
        client.setQueryData(datasetKeys.detail(ownerId), updated);
        void client.invalidateQueries({ queryKey: datasetKeys.list() });
        void client.invalidateQueries({ queryKey: captionKeys.batches(ownerId) });
        const batch = updated.blacklist_batch_id;
        if (batch) {
          actions.remember({kind:"caption",batchId:batch});
          toast.success(m.text_ai_saved(),{position:"bottom-left",action:{label:m.captions_undo(),onClick:()=>void feedback.undo(batch)}});
        }
        return true;
      } catch (error) {
        void client.invalidateQueries({queryKey:datasetKeys.detail(ownerId)});
        toast.error(m.studio_blacklist_failed({reason:apiErrorMessage(error)}));
        return false;
      } finally {
        if (blacklistEpoch === epoch) pendingBlacklist = null;
      }
    });
    return blacklistInFlight;
  }

  function toggleBlacklisted(tag: string) {
    const current = pendingBlacklist ?? blacklistOf(datasetConfig);
    commitBlacklist(toggleBlacklist(current, tag));
  }

  function addBlacklistTags(tags: readonly string[]) {
    return commitBlacklist(dedupe([...blacklist, ...tags]));
  }

  function versionsFor(ids: readonly string[]) {
    const versions: Record<string, string> = {};
    for (const id of ids) versions[id] = itemById.get(id)!.version;
    return versions;
  }

  let distillOpOpen = $state(false);
  let removal = $state.raw<{
    tags: readonly string[];
    ids: readonly string[];
    targets: readonly StudioItem[];
    versions: Record<string, string>;
    remember: readonly string[];
  }>();

  function openDistillBatchRemove(tags: readonly string[], ids: readonly string[], remember: readonly string[] = []) {
    if (saving || !ids.length) return;
    removal = { tags, ids, targets: ids.map((id) => itemById.get(id)!), versions: versionsFor(ids), remember };
    distillOpOpen = true;
  }

  async function applyHygiene(ids: readonly string[], op: CaptionOp, message: (count: number) => string) {
    if (saving || !ids.length) return;
    const versions = versionsFor(ids);
    try {
      await actions.run(async () => {
        const result = await opRequest(ids, op, versions, false);
        if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
        await feedback.written(result, message(result.stats.written));
      });
    } catch (error) {
      toast.error(m.studio_hygiene_op_failed({ reason: apiErrorMessage(error) }));
    }
  }

  let repairOpen = $state(false);
  let activeRepair = $state.raw<SubThresholdRepairItem | null>(null);

  let repairAssets = $state.raw<RepairCandidateAsset[]>([]);
  let repairVersions: Record<string, string> = {};

  const repairOtherName = $derived(
    activeRepair ? primaryOtherName(resolvedByTag.get(normalizeTag(activeRepair.tag)), activeRepair.tag) : null,
  );

  function openSubThresholdRepair(repair: SubThresholdRepairItem) {
    if (saving || !repair.missedAssetIds.length) return;
    activeRepair = repair;
    repairVersions = versionsFor(repair.missedAssetIds);
    repairAssets = repair.missedAssetIds.map((assetId) => {
      const item = itemById.get(assetId)!;
      return {
        assetId, name: item.name, score: repair.scores[assetId]!,
        captionPreview: item.tags.slice(0, 8).join(", "),
      };
    });
    repairOpen = true;
  }

  async function confirmSubThresholdRepair(tag: string, assetIds: readonly string[]) {
    if (!assetIds.length) return;
    const versions: Record<string, string> = {};
    for (const id of assetIds) versions[id] = repairVersions[id]!;
    const applied = await actions.run(async () => {
      const result = await opRequest(assetIds, { op: "add", tags: [tag], position: "back" }, versions, false);
      if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
      await feedback.written(result, m.studio_repair_done({ count: result.stats.written, tag }));
      return true;
    });
    if (!applied) throw new Error(m.studio_gallery_busy());
  }

  const STUDIO_DISTILL_EXTRAS_KEY = Symbol.for("ldos:studio-distill-extras");

  const targetEntityTag = $derived(
    primaryTargetEntity(
      effectiveBrief,
      datasetKind === "style" ? "artist" : datasetKind === "character" ? "character" : undefined,
    )?.canonicalTag ?? null,
  );

  async function refreshDecisions(owner: string) {
    await Promise.all([
      invalidateCaptions(client, owner),
      client.invalidateQueries({ queryKey: datasetKeys.membersAll(owner) }),
      client.invalidateQueries({ queryKey: datasetKeys.list() }),
    ]);
  }

  async function excludeAntiPatternImages(tag: string, ids: readonly string[]) {
    if (saving || !ids.length) return;
    const owner = datasetId;
    // Keep the committed prefix, even on a partial failure. Undo advances only after each successful clear.
    let excluded = 0;
    let restored = 0;
    async function decide(decision: "exclude" | "clear") {
      const excluding = decision === "exclude";
      const end = excluding ? ids.length : excluded;
      let cursor = excluding ? excluded : restored;
      try {
        while (cursor < end) {
          const chunk = ids.slice(cursor, Math.min(cursor + DECISION_BATCH, end));
          const result = await decideMembers(api, owner, {
            stage: "tag", asset_ids: chunk, decision, reason: excluding ? "antipattern" : "",
          });
          cursor += chunk.length;
          if (excluding) excluded = cursor;
          else restored = cursor;
          applyFunnel(client, result.funnel);
        }
      } catch (error) {
        toast.error(m.studio_hygiene_exclude_failed({ reason: apiErrorMessage(error) }));
      }
    }

    async function restore() {
      const previous = restored;
      await decide("clear");
      if (restored !== previous) await refreshDecisions(owner);
      if (restored !== excluded) return false;
      toast.success(m.studio_hygiene_exclude_undone({ count: restored, tag }));
      return true;
    }

    await actions.run(async () => {
      await decide("exclude");
      if (!excluded) return;
      const step = { kind: "exclude", restore } as const;
      actions.remember(step);
      await refreshDecisions(owner);
      toast.success(m.studio_hygiene_exclude_done({ count: excluded, tag }), {
        action: { label: m.captions_undo(), onClick: () => void actions.undo(restore, step) },
      });
    });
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
    scopeFor: (results) => results.length === items.length ? datasetScope : buildScope(results),
    semanticFor: (scope) => scope.table.total === items.length ? datasetSummary : summarize(scope),
    get saving() {
      return saving;
    },
    onaudit: () => auditOpen = true,
    get auditCount() {return session.suggestions?.items.length ?? 0;},
    onaddBlacklist: addBlacklistTags,
    onbatchRemove: openDistillBatchRemove,
    onreplaceAlias: (from, to, ids) => void applyHygiene(ids, { op: "replace", from, to },
      (count) => m.studio_hygiene_replace_done({ from, to, count })),
    onmergeSynonym: (tag, target, ids) => void applyHygiene(ids, { op: "merge", tags: [tag], into: target },
      (count) => m.studio_hygiene_merge_done({ tag, target, count })),
    onopenRepair: openSubThresholdRepair,
    onexcludeAntiPattern: excludeAntiPatternImages,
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
    const { ids, versions, remember } = removal!;
    const applied = await actions.run(async () => {
      const result = await opRequest(ids, op, versions, false);
      if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
      await feedback.written(result, m.studio_op_done({ count: result.stats.written }));
      if (remember.length && result.stats.written === ids.length) {
        await rememberTagsPreference(remember, "bind_to_trigger");
      }
      return true;
    });
    if (!applied) throw new Error(m.studio_gallery_busy());
  }
</script>

<CaptionStudio
  {target}
  {items}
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
  onundoBatch={feedback.undo}
  onrefresh={() => void invalidateCaptions(client, datasetId)}
/>

{#if auditOpen}
  <TagAudit {session} idsByTag={datasetScope.idsByTag} {blacklist} {rules} {saving} {targetEntityTag}
    onclose={()=>auditOpen=false}
    onfocus={(ids)=>{auditOpen=false;workspace.request={dataset:datasetId,to:"studio",ids};}}
    onremove={(tags) => {
      auditOpen = false;
      openDistillBatchRemove(tags, matchingIds(datasetScope.idsByTag, tags));
    }}
    onblacklist={addBlacklistTags}
    onremember={rememberTagsPreference}/>
{/if}

{#if removal && distillOpOpen}
  {@const batch = removal}
  <OpDialog
    {target}
    bind:open={distillOpOpen}
    removeTags={batch.tags}
    targets={batch.targets}
    triggerWord={effectiveTrigger}
    {nameOf}
    preview={(op) => opRequest(batch.ids, op, batch.versions, true)}
    apply={applyDistillOp}
  />
{/if}

<SubThresholdRepairDialog
  {datasetId}
  {datasetName}
  bind:open={repairOpen}
  repair={activeRepair}
  otherName={repairOtherName}
  assets={repairAssets}
  onconfirm={confirmSubThresholdRepair}
/>
