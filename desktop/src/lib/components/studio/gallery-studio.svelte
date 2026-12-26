<script lang="ts">
  import ArrowLeftIcon from "@lucide/svelte/icons/arrow-left";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { untrack } from "svelte";
  import { goto } from "$app/navigation";

  import { useApi } from "#lib/api/context.ts";
  import type { CaptionOpsRequest } from "#lib/api/queries/captions.ts";
  import {
    cacheGalleryCaptionEdit,
    dropGalleryCaption,
    editGalleryCaption,
    galleryCaptionBatchesQuery,
    galleryCaptionOps,
    galleryCaptionsQuery,
    galleryKeptQuery,
    galleryStudioDirectoryQuery,
    galleryStudioExportQuery,
    invalidateGalleryCaptions,
    saveGalleryKept,
  } from "#lib/api/queries/gallery-studio.ts";
  import { invalidateLibrary, librarySourceQuery, trashItems, undoOperation } from "#lib/api/queries/library.ts";
  import { useCaptionFeedback } from "#lib/components/captions/batch-feedback.svelte.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import type { FileTarget } from "./write-target.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import ProseStudio from "./prose-studio.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Textarea } from "#lib/components/ui/textarea/index.ts";
  import { normalizeTag, type CaptionOp } from "#lib/domain/captions.ts";
  import { joinSourcePath, libraryPath } from "#lib/domain/library.ts";
  import { toggleBlacklist } from "#lib/domain/studio.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  import CaptionStudio, { type StudioItem } from "./caption-studio.svelte";
  import {
    createGalleryReviewActions,
    galleryCategories,
    galleryStudioPath,
    readGalleryStudioPreferences,
    saveGalleryStudioPreferences,
    type GalleryStudioPreferences,
    type ReviewFilter,
  } from "./gallery-studio-state.ts";

  const props: { sourceId: string; directoryId: string | null; exportId: string | null } = $props();
  // This instance belongs to one route scope, even if an async write settles after navigation.
  const { sourceId, directoryId } = untrack(() => ({ sourceId: props.sourceId, directoryId: props.directoryId }));
  const api = useApi();
  const client = useQueryClient();
  const source = createQuery(() => librarySourceQuery(api, sourceId));
  const directory = createQuery(() => ({ ...galleryStudioDirectoryQuery(api, directoryId ?? ""), enabled: directoryId !== null }));
  const folder = $derived(directory.data?.source_id === sourceId && directory.data.directory_id === directoryId ? directory.data : null);
  const exported = createQuery(() => galleryStudioExportQuery(api, directoryId ? props.exportId ?? "" : ""));
  const reviewingCopy = $derived(exported.isSuccess && exported.data?.source_id === sourceId && exported.data.directory_id === directoryId);
  const checkingCopy = $derived(Boolean(directoryId && props.exportId && exported.isPending));
  const target = $derived.by((): FileTarget | null => {
    if (!source.data || (directoryId && !folder) || checkingCopy) return null;
    const path = joinSourcePath(source.data.root_path, folder?.relative_path);
    if (!path) return null;
    return { kind: reviewingCopy ? "copy" : "source", name: source.data.display_name, path };
  });
  const captions = createQuery(() => galleryCaptionsQuery(api, sourceId, directoryId));
  const batches = createQuery(() => galleryCaptionBatchesQuery(api, sourceId));
  const approvals = createQuery(() => galleryKeptQuery(api, sourceId));
  const back = $derived(libraryPath(sourceId, directoryId, source.data?.root_directory_id));

  let track = $state<"tags" | "prose">("tags");
  let proseLocked = $state(false);
  let focusAsset = $state<string | null>(null);
  const prose = createQuery(() => ({ ...galleryCaptionsQuery(api, sourceId, directoryId, "prose"), enabled: track === "prose" }));
  let status = $state<ReviewFilter>("all");
  let saving = $state(false);
  let canUndo = $state(false);
  const actions = createGalleryReviewActions((busy) => (saving = busy), (available) => (canUndo = available));
  const refresh = () => invalidateGalleryCaptions(client, sourceId);
  const feedback = useCaptionFeedback(() => sourceId, { refresh: () => invalidateLibrary(client), runUndo: actions.run });
  useEvent("resync", () => void invalidateLibrary(client));

  let preferences = $state.raw(untrack(() => readGalleryStudioPreferences(sourceId)));
  let triggerDraft = $state(untrack(() => preferences.triggerWord));
  let categoryDraft = $state(untrack(() => preferences.categories));
  let settingsError = $state(false);
  let categoryError = $state(false);
  const triggerWord = $derived(preferences.triggerWord);
  const categories = $derived(galleryCategories(preferences.categories));
  const categoryOf = $derived(categories?.size ? (tag: string) => categories?.get(normalizeTag(tag)) : undefined);
  const items = $derived(captions.data?.items ?? []);
  const approved = $derived(approvals.data ?? new Set<string>());
  const ready = $derived(captions.isSuccess && approvals.isSuccess);

  function persistPreferences(next: GalleryStudioPreferences) {
    try {
      saveGalleryStudioPreferences(sourceId, next);
      preferences = next;
      settingsError = false;
    } catch {
      settingsError = true;
    }
  }

  function saveSettings(event: SubmitEvent) {
    event.preventDefault();
    categoryError = galleryCategories(categoryDraft) === null;
    if (!categoryError) persistPreferences({ ...preferences, triggerWord: triggerDraft.trim(), categories: categoryDraft });
  }

  function toggleBlacklisted(tag: string) {
    persistPreferences({ ...preferences, blacklist: toggleBlacklist(preferences.blacklist, tag) });
  }

  async function handleEdit(item: StudioItem, text: string) {
    const response = await editGalleryCaption(api, sourceId, item.asset_id, { text, expected_version: item.version });
    await cacheGalleryCaptionEdit(client, sourceId, response);
    return { batchId: response.batch_id };
  }

  function opRequest(
    assetIds: readonly string[],
    op: CaptionOp,
    expectedVersions: Record<string, string>,
    dryRun: boolean,
  ) {
    const body: CaptionOpsRequest = {
      asset_ids: [...assetIds],
      ops: [op] as CaptionOpsRequest["ops"],
      expected_versions: expectedVersions,
      dry_run: dryRun,
      sample_limit: dryRun ? 6 : 0,
    };
    return galleryCaptionOps(api, sourceId, body);
  }
</script>

<header class="flex flex-none flex-col gap-1 border-b border-line bg-bg1 px-4 py-2" data-testid="studio-gallery-scope">
  <div class="flex items-center gap-3">
    <h1 class="shrink-0 text-sm font-semibold">{m.studio_gallery_review()}</h1>
    <span class="min-w-0 flex-1 truncate text-sm text-fg2" title={target?.path}>
      {source.data?.display_name}{#if target} <span class="ml-2 text-xs text-fg3" dir="ltr">{target.path}</span>{/if}
    </span>
    <fieldset class="flex min-w-0 disabled:opacity-60" disabled={proseLocked || saving}>
      <Segmented size="sm" label={m.prose_track_label()} value={track} data-testid="studio-track"
        options={[{ value: "tags" as const, label: m.prose_tags() }, { value: "prose" as const, label: m.prose_track() }]}
        onchange={(value) => (track = value)} />
    </fieldset>
    <Button variant="ghost" size="sm" href={`#${back}`} data-testid="studio-gallery-back">
      <ArrowLeftIcon data-icon="inline-start" />{m.studio_gallery_back()}
    </Button>
  </div>
  <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs leading-5 text-fg2">
    {#if target}
      <span class="font-medium text-fg" data-testid="studio-gallery-edit-scope">
        {reviewingCopy ? m.studio_gallery_edit_copy() : m.studio_gallery_edit_source()}
      </span>
      {#if track === "tags"}<span>{m.studio_gallery_shared_txt()}</span>{/if}
    {/if}
    {#if directoryId}
      <span>{m.studio_gallery_subtree()}</span>
      <a class="underline underline-offset-2 hover:text-fg" href={`#${galleryStudioPath(sourceId)}`} data-testid="studio-gallery-source-scope">{m.studio_gallery_source_scope()}</a>
    {:else}
      <span>{m.studio_gallery_entire_source()}</span>
    {/if}
  </div>
</header>

{#if !target}
  {#if source.isPending || (directoryId && directory.isPending) || checkingCopy}
    <p class="p-4 text-sm text-fg2" role="status">{m.studio_loading()}</p>
  {:else}
    <div class="flex items-center gap-3 p-4 text-sm text-danger" role="alert">
      {source.error || directory.error ? apiErrorMessage(source.error ?? directory.error) : m.studio_target_unavailable()}
      <Button variant="outline" size="sm" onclick={() => {
        void source.refetch();
        if (directoryId) void directory.refetch();
      }}>{m.common_retry()}</Button>
    </div>
  {/if}
{:else if track === "prose"}
  <ProseStudio fileTarget={target} ownerId={sourceId} items={prose.data?.items} tags={items} terms={preferences.blacklist}
    initialAsset={focusAsset} bind:locked={proseLocked} error={prose.error ?? captions.error}
    retry={() => Promise.all([prose.refetch(), captions.refetch()])} />
{:else}
<CaptionStudio
  {target}
  {items}
  {ready}
  error={captions.isError || approvals.isError ? (captions.error ?? approvals.error) : null}
  onretry={() => {
    if (captions.isError) void captions.refetch();
    if (approvals.isError) void approvals.refetch();
  }}
  batches={batches.data}
  batchesError={batches.isError ? batches.error : null}
  onretryBatches={() => void batches.refetch()}
  historyLabel={m.studio_gallery_source_history()}
  {triggerWord}
  opTriggerWord=""
  {categoryOf}
  categoryUnavailableMessage={m.studio_gallery_category_unavailable()}
  blacklist={preferences.blacklist}
  onblacklist={toggleBlacklisted}
  gallery
  workspaceLabel={m.studio_gallery_review()}
  viewControlsLabel={m.studio_gallery_view_controls()}
  queryPlaceholder={m.studio_gallery_query_placeholder()}
  emptyMessage={m.studio_no_results()}
  undoTestId="studio-gallery-undo"
  undoLabel={m.studio_gallery_undo()}
  noTagsTestId="studio-gallery-no-tags"
  dataSource={sourceId}
  onfocusAsset={(id) => (focusAsset = id)}
  dataDirectory={directoryId}
  {actions}
  {saving}
  {canUndo}
  onedit={handleEdit}
  onpreviewOp={(assetIds, op, versions) => opRequest(assetIds, op, versions, true)}
  onapplyOp={(assetIds, op, versions) => opRequest(assetIds, op, versions, false)}
  onwritten={feedback.written}
  onundoBatch={feedback.undo}
  onrefresh={() => void refresh()}
  onescapeUp={() => {
    void goto(`#${back}`);
  }}
  review={{
    approved,
    status,
    onstatus: (next) => (status = next),
    filterEmptyMessage: m.studio_gallery_filter_empty(),
    ondecide: (assetIds, kept) => saveGalleryKept(api, client, sourceId, assetIds, kept),
    ontrash: async (item) => {
      const operation = await trashItems(api, { asset_ids: [item.asset_id] });
      await dropGalleryCaption(client, sourceId, item.asset_id);
      void invalidateLibrary(client);
      return { operationId: operation.operation_id };
    },
    onundoKeep: (assetIds, kept) => saveGalleryKept(api, client, sourceId, assetIds, kept),
    onundoTrash: async (operationId) => {
      await undoOperation(api, operationId);
      await invalidateLibrary(client);
    },
  }}
>
  {#snippet settings()}
    <details class="max-h-[45%] flex-none overflow-y-auto border-t border-line px-4 py-2 text-xs" data-testid="studio-gallery-settings">
      <summary class="cursor-pointer font-medium">{m.studio_gallery_settings()}</summary>
      <p class="mt-2 text-2xs text-fg3">{m.studio_gallery_settings_hint()}</p>
      <form class="mt-2 flex flex-col gap-2" onsubmit={saveSettings}>
        <label class="flex flex-col gap-1">
          {m.studio_gallery_trigger()}
          <Input bind:value={triggerDraft} class="h-7 text-xs" />
        </label>
        <label class="flex flex-col gap-1">
          {m.studio_gallery_category()}
          <Textarea bind:value={categoryDraft} rows={2} placeholder="character: character_name" aria-invalid={categoryError} />
        </label>
        <p class="text-2xs text-fg3">{m.studio_gallery_category_help()}</p>
        {#if categoryError}<p class="text-2xs text-danger" role="alert">{m.studio_gallery_category_error()}</p>{/if}
        <Button type="submit" variant="outline" size="xs" class="self-start">{m.studio_gallery_save_settings()}</Button>
      </form>
    </details>
    {#if settingsError}<p class="px-4 pb-2 text-2xs text-danger" role="alert">{m.studio_gallery_settings_failed()}</p>{/if}
  {/snippet}
</CaptionStudio>
{/if}
