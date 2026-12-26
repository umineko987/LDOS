<script lang="ts">
  import Brush from "@lucide/svelte/icons/brush";
  import EditedBadge from "#lib/components/ai/edited-badge.svelte";
  import * as ContextMenu from "#lib/components/ui/context-menu/index.ts";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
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
  let leftWidth = $state(260);
  let rightWidth = $state(284);
  let search = $state("");
  let searchInput = $state<HTMLInputElement | null>(null);
  let addInput = $state<HTMLInputElement | null>(null);
  let triageInput = $state<HTMLInputElement | null>(null);
  let triageHost = $state<HTMLDivElement | null>(null);
  let gridHost = $state<HTMLDivElement | null>(null);
  let focus = $state(-1);
  let triage = $state(false);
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
  let original: { search: string; selected: ReadonlySet<string>; focus: number; scroll: number; triage: boolean; current: string | null; hint: number } | null = null;
  function scrollHost() { return gridHost?.querySelector<HTMLElement>('[data-testid="virtual-grid"]'); }
  async function inspectEvidence(ids: readonly string[]) {
    original ??= {search, selected: selection.ids, focus, scroll: scrollHost()?.scrollTop ?? 0, triage, current: triageId, hint: triageHint};
    triage = false;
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
    triageId = saved.current;
    triageHint = saved.hint;
    focus = saved.focus;
    await tick();
    selection.clear();
    if (saved.selected.size) selection.selectAll(order.filter(id => saved.selected.has(id)));
    await tick();
    requestAnimationFrame(() => { const grid = scrollHost(); if (grid) {grid.scrollTop = saved.scroll; grid.focus({preventScroll:true});} });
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

  async function enterTriage(index = focus) {
    if (!ready || saving || !order.length) return;
    const start = index >= 0 ? index : Math.max(0, order.findIndex((assetId) => selection.has(assetId)));
    pointAt(order[start] ?? order[0]!, start);
    triage = true;
    await tick();
    triageHost?.focus();
  }

  function exitTriage() {
    if (saving) return;
    triage = false;
    focus = triageIndex;
  }

  function step(delta: number) {
    if (saving) return;
    const index = triageIndex + delta;
    const next = order[index];
    if (next) pointAt(next, index);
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
    try {
      await actions.run(async () => {
        const operation = await adapter.ontrash(item);
        actions.remember({ kind: "trash", assetId: item.asset_id, operationId: operation.operationId });
        advance(index, next, true);
        toast(m.studio_gallery_trashed({ name: item.name }));
      });
    } catch (failure) {
      toast.error(m.studio_gallery_trash_failed({ reason: apiErrorMessage(failure) }));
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
    if (triage) return triageInput?.focus();
    if (!selection.size && order[focus]) selection.click(order, order[focus]!);
    requestAnimationFrame(() => addInput?.focus());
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
  useBindings("page", () => [
    { id: "studio.search", keys: "/", label: m.studio_key_search, group, run: () => searchInput?.focus() },
    { id: "studio.add", keys: "t", label: m.studio_key_add, group, when: () => ready && !saving && order.length > 0, run: focusAdd },
    ...(review
      ? [
          {
            id: "studio.approve",
            keys: "a",
            label: m.studio_key_approve,
            group,
            when: () => ready && !saving && !triage && (selection.size > 0 || focus >= 0),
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
      run: () => void (triage || canUndo ? undoAction() : undoLatest()),
    },
    {
      id: "studio.triage",
      label: m.studio_key_triage,
      group,
      palette: true,
      when: () => ready && !saving && !triage && order.length > 0,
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
          { id: "studio.triage.prev", keys: ["arrowleft", "h"], label: m.studio_triage_prev, group, when: singleReady, run: () => step(-1) },
          { id: "studio.triage.next", keys: ["arrowright", "l"], label: m.studio_triage_next, group, when: singleReady, run: () => step(1) },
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

<div
  class="flex min-h-0 flex-1"
  data-testid="studio"
  data-source={dataSource ?? undefined}
  data-directory={dataDirectory ?? undefined}
  data-dataset={dataDataset ?? undefined}
>
  <aside class="flex flex-none flex-col border-r border-line bg-bg1/45" style:width="min({leftWidth}px, 26vw)" aria-label={m.studio_frequency()}>
    <FrequencyPane {results} {triggerWord} {categoryOf} query={parsed} {blacklist} ontoggle={toggleTag}
      oninspect={inspectEvidence} {onblacklist} {gallery} {settings} />
  </aside>
  <PaneGutter bind:width={leftWidth} limits={LEFT} side="left" label={m.studio_resize_left()} />

  <section class="flex min-w-0 flex-1 flex-col bg-bg0" aria-label={workspaceLabel}>
    <fieldset disabled={saving} class="flex min-w-0 flex-none flex-wrap items-center gap-x-2.5 gap-y-1.5 border-b border-line bg-bg1/30 px-4 py-1.5" data-testid="studio-toolbar">
      <legend class="sr-only">{viewControlsLabel}</legend>
      <Segmented options={modes} value={triage ? "triage" : "grid"} onchange={(next) => (next === "triage" ? enterTriage() : exitTriage())}
        label={m.studio_mode()} size="sm" data-testid="studio-mode" />
      <div class="relative min-w-32 flex-1">
        <SearchIcon class="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-fg3" />
        <Input bind:ref={searchInput} bind:value={search} type="search" class="h-7 pl-7 font-mono text-xs"
          placeholder={queryPlaceholder} aria-label={m.studio_query()} aria-invalid={parsed.errors.length > 0 || categoryUnavailable}
          data-testid="studio-query" oninput={() => (focus = -1)}
          onkeydown={(event) => {
            if (event.key === "Escape" && search) {
              event.stopPropagation();
              search = "";
            }
          }} />
      </div>
      <Button variant="outline" size="xs" aria-pressed={parsed.terms.some((term) => term.kind === "untagged" && !term.negate)}
        onclick={() => toggleNoTags()} data-testid={noTagsTestId}>{m.studio_gallery_no_tags()}</Button>
      {#if !review}
        <span class="text-xs text-fg2 tabular-nums" data-testid="studio-count" data-count={results.length}>
          {m.studio_results({ count: results.length, total: items.length })}
        </span>
        <Button variant="ghost" size="xs" disabled={!undoEnabled || saving} onclick={() => void undoAction()} data-testid={undoTestId}>
          <Undo2Icon data-icon="inline-start" />{undoLabel} <Kbd>Z</Kbd>
        </Button>
      {/if}
    </fieldset>
    {#if review}
      <div class="flex flex-none flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-bg1/15 px-4 py-1.5">
        <fieldset disabled={saving || !ready} class="min-w-0">
          <legend class="sr-only">{m.studio_gallery_status()}</legend>
          <Segmented options={statuses} value={status} onchange={changeStatus} label={m.studio_gallery_status()} data-testid="studio-gallery-status" />
        </fieldset>
        <span class="text-xs text-fg2 tabular-nums" data-testid="studio-count" data-count={results.length}>
          {m.studio_results({ count: results.length, total: items.length })}
        </span>
        <span class="flex items-center gap-1.5 text-2xs text-fg3" data-testid="studio-reviewed" data-count={reviewed}>
          <Progress value={reviewed} max={Math.max(1, items.length)} class="w-10" aria-label={m.studio_reviewed_label()} />
          {m.studio_reviewed({ count: reviewed, total: items.length })}
        </span>
        <Button variant="ghost" size="xs" class="ml-auto" disabled={!undoEnabled || saving} onclick={() => void undoAction()} data-testid={undoTestId}>
          <Undo2Icon data-icon="inline-start" />{undoLabel} <Kbd>Z</Kbd>
        </Button>
      </div>
    {/if}
    {#if evidence}
      <div class="flex flex-none flex-wrap items-center justify-between gap-1 border-b border-line bg-bg2 px-4 py-1 text-xs text-fg2" data-testid="evidence-filter">
        <span>{m.ai_temporary({count:results.length})}</span>
        <Button variant="ghost" size="xs" onclick={returnToStudio} data-testid="evidence-filter-back">{m.ai_studio_back()}</Button>
      </div>
    {/if}
    {#if parsed.errors.length || categoryUnavailable}
      <p class="flex-none border-b border-line px-4 py-1 text-2xs text-warn" role="status" data-testid="studio-query-errors">
        {[...parsed.errors.map(queryError), ...(categoryUnavailable ? [categoryUnavailableMessage] : [])].join(" · ")}
      </p>
    {/if}
    {#if selectedIds.length > 0 && !triage}
      <div class="flex h-9 flex-none items-center gap-2 border-b border-line px-4 text-xs" data-testid="studio-selection">
        <span class="text-fg2">{m.studio_selected({ count: selectedIds.length })}</span>
        {#if dataDataset}
          <Button variant="outline" size="xs" disabled={saving} onclick={() => repair(selectedIds)} data-testid="studio-edit"><Brush />{m.dark_edit()}</Button>
        {/if}
        <Button variant="ghost" size="xs" onclick={() => selection.clear()}>{m.studio_clear_selection()} <Kbd>Esc</Kbd></Button>
      </div>
    {/if}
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
          {#key triageItem.asset_id}
            <TriageView
              item={triageItem}
              position={triageIndex}
              total={order.length}
              approved={approved.has(triageItem.asset_id)}
              {triggerWord}
              {categoryOf}
              src={imageURL(triageItem.asset_id)}
              {saving}
              bind:addInput={triageInput}
              onrepair={dataDataset ? () => repair([triageItem!.asset_id]) : undefined}
              onedit={editCurrent}
              onapprove={review ? () => void keepCurrent() : undefined}
              ontrash={review ? () => void trashCurrent() : undefined}
              onstep={step}
            />
          {/key}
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
          thumbSize={152}
          aspect={1.35}
          onopen={(_item, index) => enterTriage(index)}
          onpreview={(_item, index) => {
            viewerIndex = index;
            viewerOpen = true;
          }}
        >
          {#snippet cell({ item })}
            {#snippet tile()}
              <div class="flex size-full flex-col">
                <div class="min-h-0 flex-1">
                  <ThumbCell src={thumb(item.asset_id)} alt={item.name}>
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
                    "line-clamp-2 h-8 flex-none border-t border-line/60 bg-bg1/80 px-1.5 pt-1 text-2xs leading-tight break-words",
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

  <PaneGutter bind:width={rightWidth} limits={RIGHT} side="right" label={m.studio_resize_right()} />
  <aside class="flex min-h-0 flex-none flex-col border-l border-line bg-bg1/45" style:width={`min(${rightWidth}px, 29vw)`} aria-label={m.studio_inspector()}>
    <div class="flex min-h-0 flex-1 flex-col">
    {#if batchesError}
      <p class="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2 text-xs text-danger" role="alert">
        {m.studio_gallery_history_failed({ reason: apiErrorMessage(batchesError) })}
        <Button variant="outline" size="xs" onclick={onretryBatches}>{m.common_retry()}</Button>
      </p>
    {/if}
    <Inspector
      {summary}
      scope={triage ? "current" : selectedIds.length > 0 ? "selection" : "results"}
      {categoryOf}
      approved={scopeApproved}
      {batches}
      {historyLabel}
      locked={saving || !ready}
      quickAdd={!triage}
      bind:addInput
      onop={openOp}
      onapprove={review ? (kept) => void decide(scopeIds, kept) : undefined}
      onundo={(batchId) => onundoBatch(batchId)}
    />
    </div>
  </aside>
</div>

<OpDialog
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
