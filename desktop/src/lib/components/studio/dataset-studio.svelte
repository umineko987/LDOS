<script lang="ts">
  import { useQueryClient } from "@tanstack/svelte-query";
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
  import { datasetKeys, updateDataset, type DatasetDetail, type DatasetKind } from "#lib/api/queries/datasets.ts";
  import { useCaptionFeedback } from "#lib/components/captions/batch-feedback.svelte.ts";
  import { dedupe, type CaptionOp, type CategoryLookup } from "#lib/domain/captions.ts";
  import {
    blacklistOf,
    EMPTY_DRAFT,
    expectedVersions,
    toggleBlacklist,
    withBlacklist,
    type OpDraft,
  } from "#lib/domain/studio.ts";
  import { m } from "#lib/paraglide/messages.js";

  import CaptionStudio, { type StudioItem } from "./caption-studio.svelte";
  import { setDistillContext } from "./distill-context.ts";
  import { createGalleryReviewActions } from "./gallery-studio-state.ts";
  import OpDialog from "./op-dialog.svelte";

  interface QueryLike<T> {
    readonly data: T | undefined;
    readonly isSuccess: boolean;
    readonly isError: boolean;
    readonly error: unknown;
    readonly refetch: () => Promise<unknown>;
  }

  const {
    datasetId,
    datasetKind,
    triggerWord,
    datasetConfig,
    captions,
    batches,
    categoryOf,
  }: {
    datasetId: string;
    datasetKind?: DatasetKind;
    triggerWord: string;
    datasetConfig: Readonly<Record<string, unknown>> | null | undefined;
    captions: QueryLike<CaptionsSnapshot>;
    batches: QueryLike<readonly CaptionBatchSummary[]>;
    categoryOf: CategoryLookup | undefined;
  } = $props();

  const api = useApi();
  const client = useQueryClient();

  let saving = $state(false);
  let canUndo = $state(false);
  const actions = createGalleryReviewActions((busy) => (saving = busy), (available) => (canUndo = available));
  const feedback = useCaptionFeedback(() => datasetId, { runUndo: actions.run });

  const items = $derived(captions.data?.list.items ?? []);
  const effectiveTrigger = $derived(triggerWord || captions.data?.list.trigger_word || "");
  const nameMap = $derived(new Map(items.map((item) => [item.asset_id, item.name])));
  const nameOf = (assetId: string) => nameMap.get(assetId) ?? assetId;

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

  setDistillContext({
    get datasetKind() {
      return datasetKind;
    },
    onaddBlacklist: addBlacklistTags,
    onbatchRemove: openDistillBatchRemove,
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

<OpDialog
  bind:open={distillOpOpen}
  initial={distillOpDraft}
  targets={distillOpTargets}
  triggerWord={effectiveTrigger}
  {nameOf}
  preview={(op) => opRequest(distillOpIds, op, distillOpVersions, true)}
  apply={applyDistillOp}
/>
