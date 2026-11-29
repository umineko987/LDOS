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
  import { datasetKeys, updateDataset, type DatasetDetail } from "#lib/api/queries/datasets.ts";
  import { useCaptionFeedback } from "#lib/components/captions/batch-feedback.svelte.ts";
  import type { CaptionOp, CategoryLookup } from "#lib/domain/captions.ts";
  import { blacklistOf, toggleBlacklist, withBlacklist } from "#lib/domain/studio.ts";
  import { m } from "#lib/paraglide/messages.js";

  import CaptionStudio, { type StudioItem } from "./caption-studio.svelte";
  import { createGalleryReviewActions } from "./gallery-studio-state.ts";

  interface QueryLike<T> {
    readonly data: T | undefined;
    readonly isSuccess: boolean;
    readonly isError: boolean;
    readonly error: unknown;
    readonly refetch: () => Promise<unknown>;
  }

  const {
    datasetId,
    triggerWord,
    datasetConfig,
    captions,
    batches,
    categoryOf,
  }: {
    datasetId: string;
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

  let pendingBlacklist = $state.raw<readonly string[] | null>(null);
  let blacklistEpoch = 0;
  let blacklistFlushScheduled = false;
  let blacklistInFlight = Promise.resolve();
  const blacklist = $derived(pendingBlacklist ?? blacklistOf(datasetConfig));

  function toggleBlacklisted(tag: string) {
    const current = pendingBlacklist ?? blacklistOf(datasetConfig);
    const next = toggleBlacklist(current, tag);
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
