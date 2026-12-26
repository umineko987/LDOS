<script lang="ts">
  import Brush from "@lucide/svelte/icons/brush";
  import EditedBadge from "#lib/components/ai/edited-badge.svelte";
  import * as ContextMenu from "#lib/components/ui/context-menu/index.ts";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import ChartBarIcon from "@lucide/svelte/icons/chart-bar";
  import CheckIcon from "@lucide/svelte/icons/check";
  import PanelRightIcon from "@lucide/svelte/icons/panel-right";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import CircleCheckIcon from "@lucide/svelte/icons/circle-check";
  import SearchIcon from "@lucide/svelte/icons/search";
  import Undo2Icon from "@lucide/svelte/icons/undo-2";
  import { tick, untrack } from "svelte";
  import { toast } from "svelte-sonner";

  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    type CaptionBatchResult,
    type CaptionBatchSummary,
  } from "#lib/api/queries/captions.ts";
  import { GridSelection, ThumbCell, VirtualGrid } from "#lib/components/grid/index.ts";
  import { gridLayout } from "#lib/components/grid/grid-model.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { Progress } from "#lib/components/ui/progress/index.ts";
  import { Viewer, type ViewerItem } from "#lib/components/viewer/index.ts";
  import {
    formatCaption,
    selectionSummary,
    type CaptionOp,
    type CaptionTarget,
    type CategoryLookup,
  } from "#lib/domain/captions.ts";
  import {
    EMPTY_DRAFT,
    expectedVersions,
    filterCaptions,
    indexCaptions,
    latestUndoable,
    triageCursor,
    type OpDraft,
  } from "#lib/domain/studio.ts";
  import { parseQuery, tokenizeQuery, toggleQueryTag, type QueryError } from "#lib/domain/tag-query.ts";
  import { useBindings, useEscape } from "#lib/keys/bindings.svelte.ts";
  import { isEditableTarget, type KeyboardEventLike } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import BatchHistory from "./batch-history.svelte";
  import type { WriteTarget } from "./write-target.ts";
  import FrequencyPane from "./frequency-pane.svelte";
  import {
    matchesReviewFilter,
    type createGalleryReviewActions,
    type ReviewFilter,
  } from "./gallery-studio-state.ts";
  import Inspector from "./inspector.svelte";
  import OpDialog from "./op-dialog.svelte";
  import PaneGutter from "./pane-gutter.svelte";
  import TriageView from "./triage-view.svelte";

  export interface StudioItem {
    readonly image_version_id?: string;
    readonly asset_id: string;
    readonly name: string;
    readonly state: string;
    readonly text: string;
    readonly tags: readonly string[];
    readonly version: string;
  }

  export interface StudioReviewAdapter {
    readonly approved: ReadonlySet<string>;
    readonly status: ReviewFilter;
    readonly onstatus: (next: ReviewFilter) => void;
    readonly filterEmptyMessage: string;
    readonly ondecide: (assetIds: readonly string[], kept: boolean) => Promise<readonly string[]>;
    readonly ontrash: (item: StudioItem) => Promise<{ operationId: string }>;
    readonly onundoKeep: (assetIds: readonly string[], kept: boolean) => Promise<readonly string[]>;
    readonly onundoTrash: (operationId: string) => Promise<void>;
  }

  type StudioActions = ReturnType<typeof createGalleryReviewActions>;

  let {
    target,
    items,
    ready,
    error,
    onretry,
    batches,
    batchesError,
    onretryBatches,
    historyLabel,
    triggerWord,
    opTriggerWord = triggerWord,
    categoryOf,
    categoryUnavailableMessage,
    blacklist,
    onblacklist,
    gallery = false,
    settings,
    workspaceLabel,
    viewControlsLabel,
    queryPlaceholder,
    emptyMessage,
    undoTestId = "studio-undo",
    undoLabel = m.studio_dataset_undo(),
    noTagsTestId = "studio-no-tags",
    dataSource = null,
    dataDirectory = null,
    dataDataset = null,
    actions,
    saving,
    canUndo,
    onedit,
    onpreviewOp,
    onapplyOp,
    onwritten,
    onundoBatch,
    onrefresh,
    onescapeUp,
    review,
    onfocusAsset,
  }: {
    target: WriteTarget;
    items: readonly StudioItem[];
    ready: boolean;
    error: unknown;
    onretry: () => void;
    batches: readonly CaptionBatchSummary[] | undefined;
    batchesError: unknown;
    onretryBatches: () => void;
    historyLabel: string;
    triggerWord: string;
    opTriggerWord?: string;
    categoryOf: CategoryLookup | undefined;
    categoryUnavailableMessage: string;
    blacklist: readonly string[];
    onblacklist: (tag: string) => void;
    gallery?: boolean;
    settings?: import("svelte").Snippet;
    workspaceLabel: string;
    viewControlsLabel: string;
    queryPlaceholder: string;
    emptyMessage: string;
    undoTestId?: string;
    undoLabel?: string;
    noTagsTestId?: string;
    dataSource?: string | null;
    dataDirectory?: string | null;
    dataDataset?: string | null;
    actions: StudioActions;
    saving: boolean;
    canUndo: boolean;
    onedit: (item: StudioItem, text: string) => Promise<{ batchId?: string | null }>;
    onpreviewOp: (assetIds: readonly string[], op: CaptionOp, expectedVersions: Record<string, string>) => Promise<CaptionBatchResult>;
    onapplyOp: (assetIds: readonly string[], op: CaptionOp, expectedVersions: Record<string, string>) => Promise<CaptionBatchResult>;
    onwritten: (result: CaptionBatchResult, message: string) => Promise<void>;
    onundoBatch: (batchId: string, options?: { lockHeld?: boolean }) => Promise<boolean>;
    onrefresh: () => void;
    onescapeUp?: () => void;
    review?: StudioReviewAdapter;
    onfocusAsset?: (assetId: string) => void;
  } = $props();

  const workspace = useWorkspace();
  function repair(ids: string[]) {
    if (dataDataset && ids.length && !saving) {
      workspace.edit({ dataset_id: dataDataset, asset_id: ids[0], asset_ids: ids, name: workspace.route?.name });
    }
  }
  const imageURL = useDatasetMedia(() => dataDataset);

  const LEFT = { min: 220, max: 460 };
  const RIGHT = { min: 260, max: 480 };
  const GRID = { minCellWidth: 172, gap: 8, aspect: 1.35, padding: 12 };
  let leftWidth = $state(256);
  let rightWidth = $state(312);
  let bulk = $state(false);
  let triage = $state(false);
  let showFrequency = $state(false);
  let width = $state(0);
  const compact = $derived(width < 960);
  const frequencyVisible = $derived(triage ? showFrequency : !bulk || !compact);
  const inspectorVisible = $derived(triage ? !showFrequency || !compact : bulk);
  let gridScroll = 0;
  let search = $state("");
  let searchInput = $state<HTMLInputElement | null>(null);
  let addInput = $state<HTMLInputElement | null>(null);
  let triageHost = $state<HTMLDivElement | null>(null);
  let gridHost = $state<HTMLDivElement | null>(null);
  let focus = $state(-1);
  let triageId = $state<string | null>(null);
  let triageHint = $state(0);
  const selection = new GridSelection();

  const byId = $derived(new Map(items.map((item) => [item.asset_id, item])));
  const nameOf = (assetId: string) => byId.get(assetId)?.name ?? assetId;
  const indexed = $derived(indexCaptions(items));
  const emptyApproved = new Set<string>();
  const approved = $derived(review?.approved ?? emptyApproved);
  const status = $derived(review?.status ?? "all");
  const parsed = $derived(parseQuery(search));
  const categoryUnavailable = $derived(!categoryOf && parsed.terms.some((term) => term.kind === "category"));
  let evidence = $state.raw<Set<string> | null>(null);
  let original: {
    search: string; selected: ReadonlySet<string>; focus: number; scroll: number; triage: boolean;
    current: string | null; hint: number; bulk: boolean; showFrequency: boolean;
  } | null = null;
  function scrollHost() { return gridHost?.querySelector<HTMLElement>('[data-testid="virtual-grid"]'); }
  async function inspectEvidence(ids: readonly string[]) {
    original ??= {
      search, selected: selection.ids, focus, scroll: scrollHost()?.scrollTop ?? gridScroll,
      triage, current: triageId, hint: triageHint, bulk, showFrequency,
    };
    triage = false;
    bulk = false;
    search = "";
    evidence = new Set(ids);
    focus = 0;
    selection.clear();
    await tick();
    selection.selectAll(order);
    scrollHost()?.scrollTo({top:0});
  }
  async function returnToStudio() {
    const saved = original;
    if (!saved) return;
    evidence = null;
    original = null;
    search = saved.search;
    triage = saved.triage;
    bulk = saved.bulk;
    showFrequency = saved.showFrequency;
    gridScroll = saved.scroll;
    triageId = saved.current;
    triageHint = saved.hint;
    focus = saved.focus;
    await tick();
    selection.clear();
    if (saved.selected.size) selection.selectAll(order.filter(id => saved.selected.has(id)));
    await tick();
    if (triage) triageHost?.focus({ preventScroll: true });
    else restoreGrid(saved.scroll);
  }
  $effect(() => {
    const req = workspace.request;
    if (ready && !saving && req?.to === "studio" && req.dataset === dataDataset && req.ids?.length) {
      const ids = req.ids;
      workspace.request = null;
      untrack(() => void inspectEvidence(ids));
    }
  });
  const results = $derived.by(() => {
    const filtered = filterCaptions(
      indexed,
      categoryUnavailable ? { ...parsed, terms: parsed.terms.filter((term) => term.kind !== "category") } : parsed,
      approved,
      { triggerWord, categoryOf },
    );
    if (evidence) return filtered.filter(item => evidence!.has(item.asset_id));
    return review ? filtered.filter((item) => matchesReviewFilter(approved, status, item.asset_id)) : filtered;
  });
  const order = $derived(results.map((item) => item.asset_id));
  const reviewed = $derived(review ? items.reduce((count, item) => count + Number(approved.has(item.asset_id)), 0) : 0);

  $effect(() => selection.retain(order));
  const selectedIds = $derived(order.filter((assetId) => selection.has(assetId)));
  const triageIndex = $derived(triageCursor(order, triageId, triageHint));
  const triageItem = $derived(results[triageIndex]);
  $effect(() => {
    const assetId = triage ? triageItem?.asset_id : order[focus] ?? selectedIds[0];
    if (assetId) onfocusAsset?.(assetId);
  });
  const scopeIds = $derived(
    !ready || categoryUnavailable ? [] : triage ? (triageItem ? [triageItem.asset_id] : []) : selectedIds.length ? selectedIds : order,
  );
  const scopeItems = $derived(scopeIds === order ? results : scopeIds.map((assetId) => byId.get(assetId)!));
  const summary = $derived(selectionSummary(scopeItems.map((item) => item.tags), triggerWord));
  const scopeApproved = $derived(review ? scopeItems.filter((item) => approved.has(item.asset_id)).length : 0);
  const hasLatestBatch = $derived(Boolean(latestUndoable(batches)));
  const undoEnabled = $derived(review ? canUndo : canUndo || hasLatestBatch);

  $effect(() => {
    if (!triage) return;
    const next = order[triageIndex + 1];
    if (!next) return;
    const image = new Image();
    image.crossOrigin = "anonymous";
    image.src = imageURL(next);
  });

  function pointAt(assetId: string | null, index: number) {
    triageId = assetId;
    triageHint = index;
  }

  const triageShortcut = {
    label: m.studio_key_triage,
    when: () => ready && !saving && !triage && order.length > 0,
  };

  async function enterTriage(index = focus) {
    if (!triageShortcut.when()) return;
    gridScroll = scrollHost()?.scrollTop ?? 0;
    const start = index >= 0 ? index : Math.max(0, order.findIndex((assetId) => selection.has(assetId)));
    pointAt(order[start] ?? order[0]!, start);
    triage = true;
    await tick();
    triageHost?.focus();
  }

  // The virtualizer remounts on return. Restore the exact offset unless the new cursor is outside it.
  async function restoreGrid(scroll: number, reveal = -1) {
    await tick();
    const grid = scrollHost();
    if (!grid) return;
    // Wait for the same first layout notification that sizes the virtual rows.
    const observer = new ResizeObserver(async () => {
      observer.disconnect();
      await tick();
      if (grid !== scrollHost()) return;
      if (reveal >= 0) {
        const layout = gridLayout(grid.clientWidth, GRID);
        const top = GRID.padding + Math.floor(reveal / layout.columns) * layout.rowHeight;
        const bottom = top + layout.cellHeight;
        if (bottom <= scroll || top >= scroll + grid.clientHeight) scroll = top - GRID.padding;
      }
      grid.scrollTop = scroll;
      grid.focus({ preventScroll: true });
    });
    observer.observe(grid);
  }

  function exitTriage() {
    if (saving || !triage) return;
    triage = false;
    focus = triageIndex;
    restoreGrid(gridScroll, focus);
  }

  function step(delta: number) {
    if (saving) return;
    const index = triageIndex + delta;
    const next = order[index];
    if (next) {
      pointAt(next, index);
      triageHost?.focus({ preventScroll: true });
    }
  }

  function advance(index: number, next: string | undefined, removed: boolean) {
    if (next) pointAt(next, index + (removed ? 0 : 1));
    else {
      if (removed) pointAt(null, index);
      toast(m.studio_triage_end());
    }
  }

  async function keepCurrent() {
    const adapter = review;
    const item = triageItem;
    if (!adapter || !item || !ready) return;
    const index = triageIndex;
    const next = order[index + 1];
    try {
      await actions.run(async () => {
        if (!approved.has(item.asset_id)) {
          const changed = await adapter.ondecide([item.asset_id], true);
          actions.remember({ kind: "keep", assetIds: changed, kept: false, focusId: item.asset_id });
        }
        advance(index, next, order[index] !== item.asset_id);
      });
    } catch (failure) {
      toast.error(m.studio_approve_failed({ reason: apiErrorMessage(failure) }));
    }
  }

  async function trashCurrent() {
    const adapter = review;
    const item = triageItem;
    if (!adapter || !item || !ready) return;
    const index = triageIndex;
    const next = order[index + 1];
    const failureId = `studio-trash:${item.asset_id}`;
    try {
      await actions.run(async () => {
        const operation = await adapter.ontrash(item);
        toast.dismiss(failureId);
        actions.remember({ kind: "trash", assetId: item.asset_id, operationId: operation.operationId });
        advance(index, next, true);
        toast(m.studio_gallery_trashed({ name: item.name }));
      });
    } catch (failure) {
      toast.error(m.studio_gallery_trash_failed({ reason: apiErrorMessage(failure) }), { id: failureId });
    }
  }

  async function editCurrent(tags: string[]): Promise<boolean> {
    const item = triageItem;
    if (!item || !ready) return false;
    try {
      return (
        (await actions.run(async () => {
          const response = await onedit(item, formatCaption(tags));
          if (response.batchId) actions.remember({ kind: "caption", assetId: item.asset_id, batchId: response.batchId });
          return true;
        })) ?? false
      );
    } catch (failure) {
      toast.error(m.studio_edit_failed({ reason: apiErrorMessage(failure) }));
      onrefresh();
      return false;
    }
  }

  async function decide(assetIds: readonly string[], kept: boolean) {
    const adapter = review;
    if (!adapter) return;
    const changed = assetIds.filter((assetId) => approved.has(assetId) !== kept);
    if (!ready || !changed.length) return;
    try {
      await actions.run(async () => {
        const saved = await adapter.ondecide(changed, kept);
        actions.remember({ kind: "keep", assetIds: saved, kept: !kept });
      });
    } catch (failure) {
      toast.error(m.studio_approve_failed({ reason: apiErrorMessage(failure) }));
    }
  }

  function toggleApproval() {
    if (!review || categoryUnavailable) return;
    const ids = selection.targets(order, focus);
    if (ids.length) void decide(ids, !ids.every((assetId) => approved.has(assetId)));
  }

  async function undoAction() {
    if (!undoEnabled) {
      toast(m.studio_undo_nothing());
      return;
    }
    if (canUndo) {
      let skipped = false;
      try {
        await actions.undo(async (last) => {
          if (last.kind === "exclude") return last.restore();
          if (last.kind === "keep" && review) {
            await review.onundoKeep(last.assetIds, last.kept);
            if (last.focusId) pointAt(last.focusId, triageHint);
            toast(m.studio_gallery_undone());
            return;
          }
          if (last.kind === "trash" && review) {
            await review.onundoTrash(last.operationId);
            pointAt(last.assetId, triageHint);
            toast(m.studio_gallery_undone());
            return;
          }
          if (last.kind === "caption") {
            if (batches?.some((batch) => batch.batch_id === last.batchId && batch.undone_at !== null)) {
              skipped = true;
              return true;
            }
            const complete = await onundoBatch(last.batchId, { lockHeld: true });
            if (complete && last.assetId) pointAt(last.assetId, triageHint);
            return complete;
          }
          return true;
        });
      } catch (failure) {
        toast.error(m.studio_gallery_undo_failed({ reason: apiErrorMessage(failure) }));
        return;
      }
      if (skipped && !review) await undoAction();
      return;
    }
    await undoLatest();
  }

  let opOpen = $state(false);
  let opDraft = $state.raw<OpDraft>(EMPTY_DRAFT);
  let opIds = $state.raw<readonly string[]>([]);
  let opTargets = $state.raw<readonly CaptionTarget[]>([]);
  let opVersions = $state.raw<Record<string, string>>({});

  function openOp(partial: Partial<OpDraft>) {
    if (saving || !scopeIds.length) return;
    opIds = scopeIds;
    opTargets = scopeItems;
    opVersions = expectedVersions(scopeItems, scopeIds);
    opDraft = { ...EMPTY_DRAFT, ...partial };
    opOpen = true;
  }

  const previewOp = (op: CaptionOp) => onpreviewOp(opIds, op, opVersions);

  async function applyOp(op: CaptionOp) {
    // Use the same targets and versions as the dry run; concurrent edits are not overwritten.
    const applied = await actions.run(async () => {
      const result = await onapplyOp(opIds, op, opVersions);
      if (result.batch_id && result.stats.written > 0) actions.remember({ kind: "caption", batchId: result.batch_id });
      await onwritten(result, m.studio_op_done({ count: result.stats.written }));
      return true;
    });
    if (!applied) throw new Error(m.studio_gallery_busy());
  }

  async function undoLatest() {
    const latest = latestUndoable(batches);
    if (latest) await onundoBatch(latest.batch_id);
    else toast(m.studio_undo_nothing());
  }

  function toggleTag(tag: string, negate: boolean) {
    if (saving) return;
    search = toggleQueryTag(search, tag, negate);
    focus = -1;
  }

  function queryError(queryFailure: QueryError): string {
    return queryFailure.kind === "unknown_category"
      ? m.studio_query_unknown_category({ value: queryFailure.value })
      : m.studio_query_unknown_state({ value: queryFailure.value });
  }

  let viewerOpen = $state(false);
  let viewerIndex = $state(0);
  const thumb = (assetId: string) => imageURL(assetId,256);
  const viewerItems = $derived<ViewerItem[]>(
    results.map((item) => ({
      id: item.asset_id,
      name: item.name,
      src: imageURL(item.asset_id),
      thumb: thumb(item.asset_id),
      meta: item.text,
    })),
  );

  function originOf(_item: ViewerItem, index: number) {
    return gridHost?.querySelector<HTMLElement>(`[data-index="${index}"] img`) ?? null;
  }

  function toggleNoTags() {
    const tokens = tokenizeQuery(search);
    const existing = tokens.filter((token) => !token.quoted && token.text.toLowerCase() === "untagged");
    const next = tokens.filter((token) => !existing.includes(token)).map((token) => search.slice(token.start, token.end));
    if (!existing.some((token) => !token.negate)) next.push("untagged");
    search = next.join(" ");
    focus = -1;
  }

  function changeStatus(value: ReviewFilter) {
    review?.onstatus(value);
    focus = -1;
  }

  function focusAdd() {
    if (triage) {
      if (compact) showFrequency = false;
    } else {
      if (!selection.size && order[focus]) selection.click(order, order[focus]!);
      bulk = true;
    }
    void tick().then(() => addInput?.focus());
  }

  useEscape("selection", () => {
    if (isEditableTarget(document.activeElement)) return false;
    if (triage) {
      exitTriage();
      return true;
    }
    if (selection.size) return false;
    if (search) {
      search = "";
      return true;
    }
    return false;
  });
  useEscape("up", () => {
    if (!onescapeUp) return false;
    onescapeUp();
    return true;
  });

  function keepShortcut(event?: KeyboardEventLike) {
    // A focused button or link still gets its native Enter action.
    if (event?.target instanceof Element && event.target.closest("button, a[href], summary")) return false;
    if (!(event instanceof KeyboardEvent && event.repeat)) void keepCurrent();
  }

  function trashShortcut(event?: KeyboardEventLike) {
    if (!(event instanceof KeyboardEvent && event.repeat)) void trashCurrent();
  }

  const group = m.keys_group_studio;
  const singleReady = () => triageItem !== undefined && ready && !saving;
  const canAdd = $derived(ready && !saving && order.length > 0 && (triage || !categoryUnavailable));
  useBindings("page", () => [
    { id: "studio.search", keys: "/", label: m.studio_key_search, group, when: () => !saving, run: () => searchInput?.focus() },
    { id: "studio.add", keys: "t", label: m.studio_key_add, group, when: () => canAdd, run: focusAdd },
    ...(review
      ? [
          {
            id: "studio.approve",
            keys: "a",
            label: m.studio_key_approve,
            group,
            when: () => ready && !saving && !triage && !categoryUnavailable && order.length > 0,
            blockedBy: () => selection.size > 0 || focus >= 0 ? undefined : m.keys_target_image(),
            run: toggleApproval,
          },
        ]
      : []),
    {
      id: "studio.undo",
      keys: "z",
      label: m.studio_key_undo,
      group,
      when: () => !saving,
      get sheet() { return undoEnabled || (!triage && hasLatestBatch); },
      run: () => void (triage || canUndo ? undoAction() : undoLatest()),
    },
    {
      id: "studio.triage",
      ...triageShortcut,
      group,
      palette: true,
      run: () => void enterTriage(),
    },
    ...(triage
      ? [
          ...(review
            ? [
                { id: "studio.triage.keep", keys: "enter", label: m.studio_gallery_keep_next, group, when: singleReady, run: keepShortcut },
                { id: "studio.triage.trash", keys: "delete", label: m.studio_gallery_trash, group, when: singleReady, run: trashShortcut },
              ]
            : []),
          { id: "studio.triage.prev", keys: ["arrowleft", "h"], label: m.studio_triage_prev, group, when: () => singleReady() && triageIndex > 0, run: () => step(-1) },
          { id: "studio.triage.next", keys: ["arrowright", "l"], label: m.studio_triage_next, group, when: () => singleReady() && triageIndex + 1 < order.length, run: () => step(1) },
        ]
      : []),
  ]);

  const modes = $derived([
    { value: "grid" as const, label: m.studio_mode_grid() },
    { value: "triage" as const, label: m.studio_mode_triage() },
  ]);
  const statuses = $derived([
    { value: "all" as const, label: m.studio_gallery_status_all() },
    { value: "pending" as const, label: m.studio_gallery_status_pending() },
    { value: "reviewed" as const, label: m.studio_gallery_status_reviewed() },
  ]);
</script>

{#snippet history()}
  {#if batchesError}
    <p class="flex flex-wrap items-center gap-2 border-t border-line p-3 text-xs text-danger" role="alert">
      {m.studio_gallery_history_failed({ reason: apiErrorMessage(batchesError) })}
      <Button variant="outline" size="sm" onclick={onretryBatches}>{m.common_retry()}</Button>
    </p>
  {:else}
    <BatchHistory {batches} label={historyLabel} locked={saving || !ready} onundo={(batchId) => onundoBatch(batchId)} />
  {/if}
{/snippet}

<div
  bind:clientWidth={width}
  class="@container/studio flex min-h-0 min-w-0 flex-1 flex-col bg-bg0"
  data-testid="studio"
  data-source={dataSource ?? undefined}
  data-directory={dataDirectory ?? undefined}
  data-dataset={dataDataset ?? undefined}
>
  <fieldset disabled={saving} class="flex min-w-0 flex-none flex-wrap items-center gap-2 border-b border-line bg-bg1 px-3 py-2" data-testid="studio-toolbar">
    <legend class="sr-only">{viewControlsLabel}</legend>
    <Segmented options={modes} value={triage ? "triage" : "grid"} onchange={(next) => (next === "triage" ? enterTriage() : exitTriage())}
      label={m.studio_mode()} size="sm" class="shrink-0 [&>button]:text-sm" data-testid="studio-mode" />
    <div class="group relative min-w-28 flex-1">
      <SearchIcon class="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-fg3" />
      <Input bind:ref={searchInput} bind:value={search} type="search" class="h-control pl-7 text-sm placeholder-shown:pr-8" aria-keyshortcuts="/"
        placeholder={queryPlaceholder} aria-label={m.studio_query()} aria-invalid={parsed.errors.length > 0 || categoryUnavailable}
        data-testid="studio-query" oninput={() => (focus = -1)}
        onkeydown={(event) => {
          if (event.key === "Escape" && search) {
            event.stopPropagation();
            search = "";
          }
        }} />
      {#if !search && !saving}<Kbd aria-hidden="true" class="absolute top-1/2 right-2 -translate-y-1/2 group-focus-within:hidden">/</Kbd>{/if}
    </div>
    <Button variant="outline" size="sm" class="h-control aria-pressed:bg-bg3" aria-pressed={parsed.terms.some((term) => term.kind === "untagged" && !term.negate)}
      onclick={() => toggleNoTags()} data-testid={noTagsTestId}>{m.studio_gallery_no_tags()}</Button>
    {#if review}
      <fieldset disabled={!ready} class="flex shrink-0">
        <legend class="sr-only">{m.studio_gallery_status()}</legend>
        <Segmented options={statuses} value={status} onchange={changeStatus} size="sm" label={m.studio_gallery_status()} data-testid="studio-gallery-status" />
      </fieldset>
    {/if}
    <span class="shrink-0 text-xs text-fg2 tabular-nums" class:sr-only={triage && results.length === items.length} data-testid="studio-count" data-count={results.length}>
      {m.studio_results({ count: results.length, total: items.length })}
    </span>
    {#if review}
      <span class="flex shrink-0 items-center gap-2 text-xs text-fg2 tabular-nums" data-testid="studio-reviewed" data-count={reviewed}>
        <Progress value={reviewed} max={Math.max(1, items.length)} class="hidden w-10 @min-[1100px]/studio:block" aria-label={m.studio_reviewed_label()} />
        {m.studio_reviewed({ count: reviewed, total: items.length })}
      </span>
    {/if}
    <Button variant="ghost" size="sm" class="h-control" disabled={!undoEnabled || saving} aria-label={undoLabel} title={undoLabel}
      onclick={() => void undoAction()} data-testid={undoTestId}>
      <Undo2Icon /><span class="hidden @min-[1000px]/studio:inline">{undoLabel}</span><Kbd>Z</Kbd>
    </Button>
    {#if triage}
      <Button variant="outline" size="sm" class="h-control" aria-expanded={showFrequency} aria-label={m.studio_frequency()} title={m.studio_frequency()}
        onclick={() => (showFrequency = !showFrequency)} data-testid="studio-frequency-toggle">
        <ChartBarIcon /><span class="hidden @min-[1000px]/studio:inline">{m.studio_frequency()}</span>
      </Button>
    {/if}
  </fieldset>

    {#if evidence}
      <div class="flex flex-none flex-wrap items-center justify-between gap-1 border-b border-line bg-bg2 px-4 py-1 text-xs text-fg2" data-testid="evidence-filter">
        <span>{m.ai_temporary({count:results.length})}</span>
        <Button variant="ghost" size="xs" onclick={returnToStudio} data-testid="evidence-filter-back">{m.ai_studio_back()}</Button>
      </div>
    {/if}
    {#if parsed.errors.length || categoryUnavailable}
      <p class="flex-none border-b border-line px-4 py-1 text-xs text-warn" role="status" data-testid="studio-query-errors">
        {[...parsed.errors.map(queryError), ...(categoryUnavailable ? [categoryUnavailableMessage] : [])].join(" · ")}
      </p>
    {/if}
  <div class="flex min-h-0 min-w-0 flex-1">
    <aside class={cn("min-h-0 min-w-0 flex-none flex-col bg-bg1", frequencyVisible ? "flex" : "hidden")}
      style:width="min({leftWidth}px, max(220px, 30%))" aria-label={m.studio_frequency()}>
      <FrequencyPane {results} {triggerWord} {categoryOf} query={parsed} {blacklist} ontoggle={toggleTag}
        oninspect={inspectEvidence} {onblacklist} {gallery} {settings} />
      {#if !inspectorVisible && (batchesError || batches?.length)}{@render history()}{/if}
    </aside>
    {#if frequencyVisible}
      <PaneGutter bind:width={leftWidth} limits={LEFT} side="left" label={m.studio_resize_left()} />
    {/if}

    <section class="flex min-w-0 flex-1 flex-col" aria-label={workspaceLabel}>
    {#if error}
      <div class="flex items-center gap-3 px-4 py-4 text-sm text-danger" role="alert">
        {apiErrorMessage(error)}
        <Button variant="outline" size="sm" onclick={onretry}>
          {m.common_retry()}
        </Button>
      </div>
    {:else if !ready}
      <p class="px-4 py-6 text-sm text-fg3" role="status">{m.studio_loading()}</p>
    {:else if triage}
      {#if triageItem}
        <div bind:this={triageHost} role="region" aria-label={m.studio_mode_triage()} tabindex="-1" class="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden outline-none">
          <TriageView item={triageItem} {results} position={triageIndex} approved={approved.has(triageItem.asset_id)}
            src={imageURL(triageItem.asset_id)} {thumb} {saving} onstep={step} />
        </div>
      {:else}
        <p class="px-4 py-6 text-sm text-fg3">{review && status !== "all" ? review.filterEmptyMessage : emptyMessage}</p>
      {/if}
    {:else}
      <div bind:this={gridHost} class="flex min-h-0 flex-1 flex-col">
        <VirtualGrid
          items={results}
          key={(item) => item.asset_id}
          label={m.studio_grid({ count: results.length })}
          itemLabel={(item) => (approved.has(item.asset_id) ? m.studio_item_approved({ name: item.name }) : item.name)}
          {selection}
          bind:focus
          thumbSize={GRID.minCellWidth}
          aspect={GRID.aspect}
          gap={GRID.gap}
          padding={GRID.padding}
          paddingY={GRID.padding}
          onopen={(_item, index) => enterTriage(index)}
          openShortcut={triageShortcut}
          onpreview={(_item, index) => {
            viewerIndex = index;
            viewerOpen = true;
          }}
        >
          {#snippet cell({ item })}
            {#snippet tile()}
              <div class="flex size-full flex-col">
                <div class="min-h-0 flex-1">
                  <ThumbCell src={thumb(item.asset_id)} alt={item.name} fit="contain">
                    {#snippet bottomLeft()}
                      {#if item.image_version_id}<EditedBadge />{/if}
                    {/snippet}
                    {#snippet topRight()}
                      {#if approved.has(item.asset_id)}
                        <CircleCheckIcon class="size-3.5 rounded-full bg-bg0/80 text-ok" aria-hidden="true" data-approved />
                      {/if}
                    {/snippet}
                  </ThumbCell>
                </div>
                <p
                  class={cn(
                    "line-clamp-2 h-9 flex-none px-2 pt-1 text-xs leading-4 wrap-anywhere",
                    item.tags.length ? "text-fg2" : "text-fg3 italic",
                  )}
                  data-caption
                >
                  {item.tags.length ? item.tags.join(", ") : m.studio_no_caption()}
                </p>
              </div>
            {/snippet}
            {#if dataDataset}
              <ContextMenu.Root>
                <ContextMenu.Trigger class="block size-full">{@render tile()}</ContextMenu.Trigger>
                <ContextMenu.Content>
                  <ContextMenu.Item disabled={saving} data-testid="studio-context-edit" onclick={() => repair([item.asset_id])}>
                    <Brush />{m.dark_edit()}
                  </ContextMenu.Item>
                  {#if selection.has(item.asset_id) && selectedIds.length > 1}
                    <ContextMenu.Item disabled={saving} data-testid="studio-context-edit-many" onclick={() => repair(selectedIds)}>
                      {m.dark_edit_many({ count: selectedIds.length })}
                    </ContextMenu.Item>
                  {/if}
                </ContextMenu.Content>
              </ContextMenu.Root>
            {:else}
              {@render tile()}
            {/if}
          {/snippet}
          {#snippet empty()}
            {#if search}
              {m.studio_no_match({ query: search })}
            {:else if review && status !== "all"}
              {review.filterEmptyMessage}
            {:else}
              {emptyMessage}
            {/if}
          {/snippet}
        </VirtualGrid>
      </div>
    {/if}
    </section>

    {#if inspectorVisible}
      <PaneGutter bind:width={rightWidth} limits={RIGHT} side="right" label={m.studio_resize_right()} />
      <aside class="flex min-h-0 min-w-0 flex-none flex-col bg-bg1" style:width="min({rightWidth}px, max(260px, 40%))" aria-label={m.studio_inspector()}>
        {#key triage}
          <Inspector {summary}
            scope={triage ? "current" : selectedIds.length ? "selection" : "results"}
            item={triage ? triageItem : undefined}
            {categoryOf} approved={scopeApproved} locked={saving || !ready}
            bind:addInput onop={openOp} onedit={editCurrent}
            onapprove={review ? (kept) => void decide(scopeIds, kept) : undefined} />
        {/key}
        {@render history()}
        {#if triage && triageItem}
          {@const current = triageItem}
          <div class="flex flex-none flex-wrap items-center justify-end gap-2 border-t border-line p-3">
            {#if dataDataset}
              <Button variant="outline" class="w-full" disabled={saving} onclick={() => repair([current.asset_id])} data-testid="studio-triage-edit"><Brush />{m.dark_edit()}</Button>
            {/if}
            {#if review}
              <Button variant="ghost" size="sm" class="h-control" aria-label={m.studio_gallery_trash()} title={m.studio_gallery_trash()}
                disabled={saving} onclick={() => void trashCurrent()} data-testid="studio-gallery-trash">
                <Trash2Icon />{m.studio_gallery_trash()} <Kbd>Del</Kbd>
              </Button>
              <Button variant="primary" class="flex-1" disabled={saving} onclick={() => void keepCurrent()} data-testid="studio-triage-approve">
                <CheckIcon />{m.studio_gallery_keep_next()} <Kbd>Enter</Kbd>
              </Button>
            {/if}
          </div>
        {/if}
      </aside>
    {/if}
  </div>

  {#if !triage}
    <div class="flex min-h-control flex-none items-center gap-3 border-t border-line bg-bg1 px-3 py-2 text-xs text-fg2">
      {#if selectedIds.length}
        <div class="flex min-w-0 items-center gap-2" data-testid="studio-selection">
          <span class="truncate text-sm text-fg tabular-nums">{m.studio_selected({ count: selectedIds.length })}</span>
          {#if dataDataset}
            <Button variant="outline" size="sm" class="h-control" disabled={saving} onclick={() => repair(selectedIds)} data-testid="studio-edit"><Brush />{m.dark_edit()}</Button>
          {/if}
          <Button variant="ghost" size="sm" class="h-control" onclick={() => selection.clear()}>{m.studio_clear_selection()} <Kbd>Esc</Kbd></Button>
        </div>
      {/if}
      {#if triageShortcut.when()}
        <span class={cn("items-center gap-2 whitespace-nowrap", selectedIds.length ? "hidden @min-[1000px]/studio:flex" : "flex")}>
          {#if focus < 0}
            <Kbd>{m.keys_arrows()}</Kbd>{m.grid_key_move()}
          {:else}
            <Kbd>Enter</Kbd>{m.studio_mode_triage()}
            <Kbd class="ml-2">Space</Kbd>{m.grid_key_preview()}
          {/if}
          {#if canAdd}<Kbd class="ml-2">T</Kbd>{m.studio_key_add()}{/if}
        </span>
      {/if}
      <Button class="ml-auto" variant="outline" aria-expanded={bulk} onclick={() => (bulk = !bulk)} data-testid="studio-inspector-toggle">
        <PanelRightIcon />{selectedIds.length ? m.studio_bulk_selection() : m.studio_bulk_results()}
      </Button>
    </div>
  {/if}
</div>

<OpDialog
  {target}
  bind:open={opOpen}
  initial={opDraft}
  targets={opTargets}
  triggerWord={opTriggerWord}
  {nameOf}
  preview={previewOp}
  apply={applyOp}
/>

<Viewer datasetId={dataDataset ?? undefined}
  items={viewerItems}
  bind:index={viewerIndex}
  bind:open={viewerOpen}
  origin={originOf}
  onclose={(index) => (focus = index)}
/>
