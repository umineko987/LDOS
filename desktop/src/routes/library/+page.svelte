<script lang="ts">
  import ClipboardCheckIcon from "@lucide/svelte/icons/clipboard-check";
  import FolderClosedIcon from "@lucide/svelte/icons/folder-closed";
  import FolderIcon from "@lucide/svelte/icons/folder";
  import FolderOpenIcon from "@lucide/svelte/icons/folder-open";
  import FolderPlusIcon from "@lucide/svelte/icons/folder-plus";
  import LinkIcon from "@lucide/svelte/icons/link";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import RefreshCwIcon from "@lucide/svelte/icons/refresh-cw";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import XIcon from "@lucide/svelte/icons/x";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onMount } from "svelte";
  import { toast } from "svelte-sonner";

  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    importSource,
    invalidateLibrary,
    librarySourcesQuery,
    relinkSource,
    removeSource,
    startScan,
    type LibrarySource,
    type TrashUnregisterAction,
  } from "#lib/api/queries/library.ts";
  import ContactSheet from "#lib/components/contact-sheet.svelte";
  import { useScans } from "#lib/components/library/scans.svelte.ts";
  import SourcePathDialog from "#lib/components/library/source-path-dialog.svelte";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import StatusDot from "#lib/components/status-dot.svelte";
  import { galleryStudioPath } from "#lib/components/studio/gallery-studio-state.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Label } from "#lib/components/ui/label/index.ts";
  import { Progress } from "#lib/components/ui/progress/index.ts";
  import { formatAgo } from "#lib/domain/elapsed.ts";
  import { libraryPath, SOURCE_DOT, sourceState, type SourceAvailability } from "#lib/domain/library.ts";
  import { assetThumbnailPath } from "#lib/domain/thumbnail.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { useBindings, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { PlatformCapabilityError } from "#lib/platform/adapter.ts";
  import { usePlatform } from "#lib/platform/context.ts";

  // 图库：已导入的本机文件夹和采集批次。可以扫描、重新关联离线的来源、移出图库；点名字进去浏览。
  const api = useApi();
  const client = useQueryClient();
  const platform = usePlatform();
  const scans = useScans();

  const sources = createQuery(() => librarySourcesQuery(api));
  const list = $derived(sources.data ?? []);
  const empty = $derived(sources.isSuccess && !list.length);

  let importOpen = $state(false);
  let relinkOpen = $state(false);
  let relinking = $state<LibrarySource | null>(null);
  let removing = $state<LibrarySource | null>(null);
  let deleteFiles = $state(false);
  let removingBusy = $state(false);
  let trashConflict = $state<{ batches: number; items: number; snapshot: string; mixedSources: boolean; stale: boolean } | null>(null);

  let now = $state(Date.now() / 1000);
  onMount(() => {
    const timer = setInterval(() => (now = Date.now() / 1000), 30_000);
    return () => clearInterval(timer);
  });

  const STATES: Record<SourceAvailability, () => string> = {
    available: m.library_state_available,
    offline: m.library_state_offline,
    conflict: m.library_state_conflict,
    scanning: m.library_state_scanning,
    error: m.library_state_error,
  };

  function stateOf(source: LibrarySource): SourceAvailability {
    return sourceState(source.availability, scans.running(source.source_id));
  }

  function lastScan(source: LibrarySource): string {
    if (!source.last_scanned_at) return m.library_never_scanned();
    return m.library_last_scan({ ago: formatAgo(now - source.last_scanned_at, i18n.current, m.jobs_just_now()) });
  }

  // ---- 添加 ----

  async function addFolder(path: string, displayName: string | null) {
    const source = await importSource(api, { root_path: path, display_name: displayName });
    // 导入后后端自动开始扫描。
    scans.started(source.source_id);
    void invalidateLibrary(client);
    toast.success(m.library_imported({ name: source.display_name }));
  }

  async function pickFolder() {
    if (!platform.capabilities.selectDirectory) {
      importOpen = true;
      return;
    }
    let path: string | null;
    try {
      path = await platform.selectDirectory("gallery_import");
    } catch (error) {
      if (error instanceof PlatformCapabilityError) importOpen = true;
      else toast.error(apiErrorMessage(error));
      return;
    }
    if (!path) return;
    try {
      await addFolder(path, null);
    } catch (error) {
      toast.error(apiErrorMessage(error));
    }
  }

  // ---- 扫描 / 重新关联 / 移出 ----

  async function scan(source: LibrarySource) {
    try {
      await startScan(api, source.source_id);
      scans.started(source.source_id);
    } catch (error) {
      toast.error(apiErrorMessage(error));
    }
  }

  async function revealLocation(path: string) {
    try {
      await platform.revealInFileManager(path);
    } catch {
      toast.error(m.library_location_open_failed());
    }
  }

  async function relinkTo(source: LibrarySource, path: string) {
    await relinkSource(api, source.source_id, path);
    scans.started(source.source_id);
    void invalidateLibrary(client);
    toast.success(m.library_relinked({ name: source.display_name }));
  }

  async function relink(source: LibrarySource) {
    relinking = source;
    if (!platform.capabilities.selectDirectory) {
      relinkOpen = true;
      return;
    }
    let path: string | null;
    try {
      path = await platform.selectDirectory("gallery_relink");
    } catch (error) {
      if (error instanceof PlatformCapabilityError) relinkOpen = true;
      else toast.error(apiErrorMessage(error));
      return;
    }
    if (!path) return;
    try {
      await relinkTo(source, path);
    } catch (error) {
      toast.error(apiErrorMessage(error));
    }
  }

  function askRemove(source: LibrarySource) {
    deleteFiles = false;
    trashConflict = null;
    removing = source;
  }

  function closeRemove() {
    if (removingBusy) return;
    removing = null;
    trashConflict = null;
  }

  async function confirmRemove(trashAction?: TrashUnregisterAction) {
    const source = removing;
    const conflict = trashConflict;
    if (!source || removingBusy || (trashAction && (!conflict || conflict.mixedSources))) return;
    removingBusy = true;
    try {
      if (trashAction && conflict) {
        await removeSource(api, source.source_id, source.kind === "crawl_batch" && deleteFiles, trashAction, conflict.snapshot);
      } else {
        await removeSource(api, source.source_id, source.kind === "crawl_batch" && deleteFiles);
      }
      removing = null;
      trashConflict = null;
      void invalidateLibrary(client);
      toast.success(m.library_removed({ name: source.display_name }));
    } catch (error) {
      if (isApiError(error) && error.code === "trash_changed") {
        removing = null;
        trashConflict = null;
        void invalidateLibrary(client);
        toast.error(m.library_remove_trash_reset());
      } else if (isApiError(error) && error.code === "source_has_trashed_items") {
        const details = error.details && typeof error.details === "object" ? (error.details as Record<string, unknown>) : {};
        const { trash_batch_count: batches, trash_item_count: items, trash_snapshot: snapshot, mixed_sources: mixedSources } = details;
        if (typeof batches !== "number" || batches <= 0 || typeof items !== "number" || items <= 0
          || typeof snapshot !== "string" || !snapshot || typeof mixedSources !== "boolean") {
          removing = null;
          trashConflict = null;
          void invalidateLibrary(client);
          toast.error(apiErrorMessage(error));
          return;
        }
        trashConflict = {
          batches,
          items,
          snapshot,
          mixedSources,
          stale: trashAction !== undefined,
        };
      } else {
        toast.error(apiErrorMessage(error));
      }
    } finally {
      removingBusy = false;
    }
  }

  const group = m.keys_group_library;
  useBindings("page", () => [
    { id: "library.add", label: m.library_add_folder, group, palette: true, run: () => void pickFolder() },
    { id: "library.trash", label: m.library_trash, group, palette: true, run: () => void goto("#/library/trash") },
  ]);

  useOverlay(() => removing !== null, { id: "library-remove" });
</script>

{#snippet addButton()}
  <Button variant="primary" onclick={pickFolder} data-testid="library-add">
    <FolderPlusIcon />{m.library_add_folder()}
  </Button>
{/snippet}

<PageHeader title={m.nav_library()} subtitle={list.length ? m.library_source_count({ count: list.length }) : undefined}>
  {#snippet actions()}
    <Button variant="ghost" href={resolve("/library/trash")} data-testid="library-trash-link">
      <Trash2Icon />{m.library_trash()}
    </Button>
    {#if !empty}{@render addButton()}{/if}
  {/snippet}
</PageHeader>

<div class="min-h-0 flex-1 overflow-y-auto px-7 py-6" data-testid="library">
  {#if sources.isPending}
    <div class="flex items-center gap-5 text-sm text-fg3" role="status">
      <div class="h-32 w-72 rounded-sm bg-bg1"></div>
      {m.library_loading()}
    </div>
  {:else if sources.isError}
    <div class="flex max-w-[600px] items-center gap-3 rounded-lg border border-danger/30 bg-danger-12/50 px-4 py-3 text-sm text-danger" role="alert">
      <span class="min-w-0 flex-1">{apiErrorMessage(sources.error)}</span>
      <Button variant="outline" size="sm" onclick={() => sources.refetch()}>{m.common_retry()}</Button>
    </div>
  {:else if empty}
    <div class="mx-auto flex min-h-4/5 max-w-[424px] flex-col items-start justify-center gap-3" data-testid="library-empty">
      <h2 class="text-lg font-semibold text-fg">{m.library_empty_title()}</h2>
      <p class="mb-2 text-base text-pretty text-fg2">{m.library_empty_hint()}</p>
      {@render addButton()}
    </div>
  {:else}
    <ul class="@container max-w-[1560px] divide-y divide-line" aria-label={m.library_sources()} data-testid="library-sources">
      {#each list as source (source.source_id)}
        {@const state = stateOf(source)}
        {@const job = scans.job(source.source_id)}
        {@const offline = source.availability === "offline"}
        <li
          class="grid items-center gap-x-4 gap-y-3 py-4 first:pt-0 last:pb-0 [--sheet:clamp(208px,30cqi,420px)] @min-[1000px]:grid-cols-[minmax(0,1fr)_auto]"
          data-source={source.source_id}
          data-state={state}
        >
          <a
            class="group grid min-w-0 grid-cols-[var(--sheet)_minmax(0,1fr)] items-center gap-5 rounded-sm transition-colors hover:bg-bg1 focus-visible:bg-bg1 active:bg-bg2"
            href={`#${libraryPath(source.source_id)}`}
            aria-label={source.display_name}
            aria-describedby={`source-info-${source.source_id}`}
            data-testid="library-source-link"
          >
            <ContactSheet
              class="h-[clamp(96px,13cqi,176px)]"
              paths={offline ? undefined : source.cover_asset_ids?.map((id) => assetThumbnailPath(id))}
            >
              {#snippet fallback()}
                {#if offline}
                  <FolderClosedIcon class="size-5" />
                {:else if !source.asset_count || state === "scanning"}
                  <FolderIcon class="size-5" />
                {:else}
                  {m.home_card_missing()}
                {/if}
              {/snippet}
            </ContactSheet>
            <div class="grid min-w-0 gap-2">
              <div class="flex min-w-0 items-center gap-3">
                <h2 class="truncate text-base font-semibold text-fg underline-offset-4 group-hover:underline" title={source.display_name}>
                  {source.display_name}
                </h2>
                {#if source.kind === "crawl_batch"}
                  <span class="shrink-0 text-xs text-fg3">{m.library_kind_crawl()}</span>
                {/if}
              </div>
              {#if source.root_path}
                <span
                  class="truncate font-mono text-xs text-fg3"
                  title={`${m.library_location_label()}: ${source.root_path}`}
                  aria-label={`${m.library_location_label()}: ${source.root_path}`}
                  data-testid="library-source-path"
                >{source.root_path}</span>
              {/if}
              <div id={`source-info-${source.source_id}`} class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg2 tabular-nums">
                <span data-testid="library-source-count">{m.library_asset_count({ count: source.asset_count })}</span>
                <span class="inline-flex items-center gap-2" data-testid="library-source-state">
                  {#if state === "scanning"}
                    <span class="inline-flex items-center gap-1 text-info" role="status" data-testid="library-scan-progress">
                      <LoaderCircleIcon class="size-3.5 animate-spin" aria-hidden="true" />
                      {#if job?.total}
                        {m.library_scan_progress({ done: job.current ?? 0, total: job.total })}
                      {:else if job?.current}
                        {m.library_scan_read({ count: job.current })}
                      {:else}
                        {job?.message || m.library_scanning()}
                      {/if}
                    </span>
                  {:else}
                    <StatusDot status={SOURCE_DOT[state]} />{STATES[state]()}
                  {/if}
                </span>
                {#if state !== "scanning"}
                  <span class="text-fg3">{lastScan(source)}</span>
                {:else if job?.total}
                  <Progress
                    class="w-24"
                    value={Math.min(job.current ?? 0, job.total)}
                    max={job.total}
                    aria-label={m.library_state_scanning()}
                    data-testid="library-scan-bar"
                  />
                {/if}
              </div>
            </div>
          </a>
          <div class="flex flex-wrap items-center gap-1 @max-[1000px]:pl-[calc(var(--sheet)+20px)]" role="group" aria-label={source.display_name}>
            <Button variant="outline" href={`#${galleryStudioPath(source.source_id)}`} data-testid="library-source-review">
              <ClipboardCheckIcon data-icon="inline-start" />{m.studio_gallery_review()}
            </Button>
            {#if offline}
              <Button variant="outline" onclick={() => relink(source)} data-testid="library-relink">
                <LinkIcon />{m.library_relink()}
              </Button>
            {/if}
            <Button variant="ghost" onclick={() => scan(source)} disabled={state === "scanning"} data-testid="library-scan">
              <RefreshCwIcon />{source.last_scanned_at ? m.library_rescan() : m.library_scan()}
            </Button>
            {#if platform.capabilities.revealInFileManager && source.root_path && !offline}
              <Button
                variant="ghost"
                size="icon"
                title={m.library_location_open()}
                aria-label={m.library_location_open()}
                onclick={() => void revealLocation(source.root_path!)}
                data-testid="library-source-reveal"
              >
                <FolderOpenIcon />
              </Button>
            {/if}
            <Button
              variant="ghost"
              size="icon"
              onclick={() => askRemove(source)}
              title={m.library_remove_label({ name: source.display_name })}
              aria-label={m.library_remove_label({ name: source.display_name })}
              data-testid="library-remove"
            >
              <XIcon />
            </Button>
          </div>
        </li>
      {/each}
    </ul>
  {/if}
</div>

<SourcePathDialog bind:open={importOpen} mode="import" onsubmit={addFolder} />
<SourcePathDialog
  bind:open={relinkOpen}
  mode="relink"
  sourceName={relinking?.display_name ?? ""}
  onsubmit={(path) => relinkTo(relinking!, path)}
/>

<Dialog.Root
  open={removing !== null}
  onOpenChange={(next) => {
    if (!next) closeRemove();
  }}
>
  <Dialog.Content data-testid="library-remove-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.library_remove_title({ name: removing?.display_name ?? "" })}</Dialog.Title>
      <Dialog.Description>
        {#if trashConflict?.mixedSources}
          {m.library_remove_trash_mixed({ batches: trashConflict.batches, items: trashConflict.items })}
        {:else if trashConflict?.stale}
          {m.library_remove_trash_changed({ batches: trashConflict.batches, items: trashConflict.items })}
        {:else if trashConflict}
          {m.library_remove_trash_conflict({ batches: trashConflict.batches, items: trashConflict.items })}
        {:else}
          {m.library_remove_hint()}
        {/if}
      </Dialog.Description>
    </Dialog.Header>
    {#if removing}
      <p class="text-xs text-fg2">{m.library_source_impact({ count: removing.asset_count })}</p>
    {/if}
    {#if removing?.root_path}
      <p class="font-mono text-xs break-all text-fg2 select-text">{removing.root_path}</p>
    {/if}
    {#if !trashConflict && removing?.kind === "crawl_batch"}
      <div class="flex items-center gap-2">
        <Checkbox id="library-remove-files" bind:checked={deleteFiles} disabled={removingBusy} />
        <Label for="library-remove-files" class="text-sm">{m.library_remove_files()}</Label>
      </div>
    {/if}
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}<Button variant="ghost" disabled={removingBusy} {...props}>{m.common_cancel()}</Button>{/snippet}
      </Dialog.Close>
      {#if trashConflict?.mixedSources}
        <Button variant="outline" disabled={removingBusy} onclick={() => void goto("#/library/trash")} data-testid="library-remove-trash-open">
          {m.library_remove_trash_open()}
        </Button>
      {:else if trashConflict}
        <Button
          variant="outline"
          disabled={removingBusy || !trashConflict.snapshot}
          onclick={() => void confirmRemove("restore")}
          data-testid="library-remove-trash-restore"
        >
          {m.library_remove_trash_restore()}
        </Button>
        <Button
          variant="destructive"
          disabled={removingBusy || !trashConflict.snapshot}
          onclick={() => void confirmRemove("purge")}
          data-testid="library-remove-trash-purge"
        >
          {m.library_remove_trash_purge()}
        </Button>
      {:else}
        <Button variant="destructive" disabled={removingBusy} onclick={() => void confirmRemove()} data-testid="library-remove-confirm">
          {deleteFiles && removing?.kind === "crawl_batch" ? m.library_remove_confirm_files() : m.library_remove_confirm()}
        </Button>
      {/if}
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
