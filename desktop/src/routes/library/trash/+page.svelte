<script lang="ts">
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import { createInfiniteQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    emptyTrash,
    invalidateLibrary,
    libraryKeys,
    libraryTrashQuery,
    purgeTrash,
    restoreTrash,
    type LibraryTrashOperation,
  } from "#lib/api/queries/library.ts";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { formatTimestamp } from "#lib/domain/elapsed.ts";
  import { formatBytes } from "#lib/domain/models.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { useBindings, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 回收区：每次「移到回收区」是一组。可以整组恢复到原位置，或永久删除（不可撤销）。
  const api = useApi();
  const client = useQueryClient();

  const trash = createInfiniteQuery(() => libraryTrashQuery(api));
  const operations = $derived(trash.data?.pages.flatMap((page) => page.operations) ?? []);

  type Confirm =
    | { readonly kind: "one"; readonly operation: LibraryTrashOperation }
    | { readonly kind: "all"; readonly preview: readonly LibraryTrashOperation[] | null };
  let confirming = $state<Confirm | null>(null);
  let busy = $state<string | null>(null);
  let purging = $state(false);
  const targets = $derived(confirming?.kind === "one"
    ? [confirming.operation]
    : confirming?.kind === "all"
      ? confirming.preview ?? []
      : []);
  const locations = $derived([...new Set(targets.flatMap((op) =>
    op.source_paths?.length ? op.source_paths : op.source_names ?? [],
  ))]);
  // Emptying affects the whole trash, not just the pages visible in the list.
  const incomplete = $derived(confirming?.kind === "all" && confirming.preview === null
    && (trash.hasNextPage || trash.isError || trash.isFetching));
  $effect(() => {
    if (incomplete && !trash.isFetching && !trash.isError) void trash.fetchNextPage();
  });
  $effect(() => {
    const current = confirming;
    if (current?.kind !== "all" || current.preview !== null || trash.hasNextPage || trash.isError || trash.isFetching) return;
    const uniquePreview = [...new Map(operations.map((operation) => [operation.operation_id, operation])).values()];
    confirming = { ...current, preview: uniquePreview };
  });

  function confirmEmptyTrash() {
    confirming = { kind: "all", preview: null };
  }

  async function restore(operation: LibraryTrashOperation) {
    busy = operation.operation_id;
    try {
      const result = await restoreTrash(api, operation.operation_id);
      toast.success(m.library_trash_restored({ count: result.item_count }));
      void invalidateLibrary(client);
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      busy = null;
    }
  }

  async function confirmPurge() {
    const target = confirming;
    if (!target || !targets.length || incomplete || purging || busy) return;
    purging = true;
    try {
      if (target.kind === "all") {
        const operationIds = targets.map((operation) => operation.operation_id);
        const result = await emptyTrash(api, operationIds);
        toast.success(m.library_trash_emptied({ count: result.purged_items }));
      } else {
        await purgeTrash(api, target.operation.operation_id);
        toast.success(m.library_trash_purged({ count: target.operation.item_count }));
      }
      confirming = null;
      void invalidateLibrary(client);
    } catch (error) {
      if (target.kind === "all" && isApiError(error) && error.code === "trash_changed") {
        confirming = null;
        await client.resetQueries({ queryKey: libraryKeys.trash() });
        toast.error(m.library_trash_changed());
        return;
      }
      const details = isApiError(error) ? error.details : null;
      if (target.kind === "all" && details && typeof details === "object"
        && "purged_operations" in details && typeof details.purged_operations === "number"
        && "unattempted_operations" in details && typeof details.unattempted_operations === "number") {
        toast.error(m.library_trash_partial({ done: details.purged_operations, remaining: details.unattempted_operations, reason: apiErrorMessage(error) }));
        confirming = null;
        void invalidateLibrary(client);
      } else {
        toast.error(apiErrorMessage(error));
      }
    } finally {
      purging = false;
    }
  }

  const group = m.keys_group_library;
  useBindings("page", () => [
    {
      id: "library.trash.empty",
      label: m.library_trash_empty,
      group,
      palette: true,
      when: () => operations.length > 0,
      run: confirmEmptyTrash,
    },
  ]);

  useOverlay(() => confirming !== null, { id: "library-trash-confirm" });
</script>

<PageHeader title={m.library_trash()} subtitle={m.library_trash_subtitle()}>
  {#snippet actions()}
    <Button
      variant="destructive"
      size="sm"
      disabled={operations.length === 0}
      onclick={confirmEmptyTrash}
      data-testid="library-trash-empty"
    >
      {m.library_trash_empty()}
    </Button>
  {/snippet}
</PageHeader>

<div class="flex min-h-0 flex-1 flex-col overflow-y-auto" data-testid="library-trash">
  {#if trash.isPending}
    <p class="px-7 py-4 text-sm text-fg3" role="status">{m.library_loading()}</p>
  {:else if trash.isError}
    <div class="flex items-center gap-3 px-7 py-4 text-sm text-danger" role="alert">
      {apiErrorMessage(trash.error)}
      <Button variant="outline" size="sm" onclick={() => trash.refetch()}>{m.common_retry()}</Button>
    </div>
  {:else if operations.length === 0}
    <p class="px-7 py-6 text-sm text-fg3" data-testid="library-trash-none">{m.library_trash_none()}</p>
  {:else}
    <ul class="flex flex-col" aria-label={m.library_trash()}>
      {#each operations as operation (operation.operation_id)}
        {@const samples = operation.sample_names ?? []}
        {@const sources = operation.source_names ?? []}
        {@const sourcePaths = operation.source_paths ?? []}
        {@const remaining = Math.max(0, operation.item_count - samples.length)}
        <li
          class="grid min-h-row grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 border-b border-line px-7 py-2"
          data-operation={operation.operation_id}
        >
          <div class="flex min-w-0 flex-col gap-0.5">
            <div class="flex min-w-0 items-baseline gap-2">
              <span class="shrink-0 text-sm text-fg tabular-nums">{m.library_trash_items({ count: operation.item_count })}</span>
              {#if samples.length > 0}
                <span
                  class="min-w-0 truncate font-mono text-xs text-fg2"
                  title={samples.join("\n")}
                  data-testid="library-trash-samples"
                >
                  {samples.join(", ")}{#if remaining > 0}&nbsp;{m.library_trash_samples_more({ count: remaining })}{/if}
                </span>
              {/if}
            </div>
            <span class="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-2xs text-fg3 tabular-nums">
              <span>{formatTimestamp(operation.created_at, i18n.current)}</span>
              {#if sources.length > 0 || sourcePaths.length > 0}
                <span
                  class="max-w-[420px] truncate text-fg2"
                  title={sourcePaths.length ? sourcePaths.join(", ") : sources.join(", ")}
                  data-testid="library-trash-source"
                >
                  {#if sources.length > 0}{sources.join(", ")}{/if}{#if sources.length > 0 && sourcePaths.length > 0}&nbsp;·&nbsp;{/if}{#if sourcePaths.length > 0}<span class="font-mono text-fg3">{sourcePaths.join(", ")}</span>{/if}
                </span>
              {/if}
              {#if operation.has_txt_count}<span>{m.library_trash_txt({ count: operation.has_txt_count })}</span>{/if}
              <span>{formatBytes(operation.disk_usage_bytes, i18n.current)}</span>
              {#if operation.item_error_count}
                <span class="text-danger">{m.library_trash_errors({ count: operation.item_error_count })}</span>
              {/if}
            </span>
          </div>
          <div class="flex items-center gap-1">
            <Button
              variant="outline"
              size="xs"
              disabled={busy === operation.operation_id}
              onclick={() => restore(operation)}
              data-testid="library-trash-restore"
            >
              <RotateCcwIcon />{m.library_trash_restore()}
            </Button>
            <Button variant="ghost" size="xs" onclick={() => (confirming = { kind: "one", operation })} data-testid="library-trash-purge">
              {m.library_trash_purge()}
            </Button>
          </div>
        </li>
      {/each}
    </ul>
    {#if trash.hasNextPage}
      <div class="px-7 py-3">
        <Button variant="outline" size="sm" disabled={trash.isFetchingNextPage} onclick={() => trash.fetchNextPage()}>
          {m.library_load_more()}
        </Button>
      </div>
    {/if}
  {/if}
</div>

<Dialog.Root
  open={confirming !== null}
  onOpenChange={(next) => {
    if (!next && !purging) confirming = null;
  }}
>
  <Dialog.Content data-testid="library-trash-confirm">
    <Dialog.Header>
      <Dialog.Title>
        {#if confirming?.kind === "one"}
          {m.library_trash_purge_title({ count: confirming.operation.item_count })}
        {:else}
          {m.library_trash_empty_title()}
        {/if}
      </Dialog.Title>
      <Dialog.Description>{m.library_trash_purge_hint()}</Dialog.Description>
    </Dialog.Header>
    {#if incomplete}
      {#if trash.isError}
        <p class="text-xs text-danger" role="alert">{apiErrorMessage(trash.error)}</p>
      {:else}
        <p class="text-xs text-fg2" role="status">{m.library_loading()}</p>
      {/if}
    {:else if targets.length}
      <div class="space-y-1 text-xs text-fg2" data-testid="library-trash-impact">
        <p class="font-medium text-fg">
          {m.library_trash_impact({ batches: targets.length, count: targets.reduce((sum, op) => sum + op.item_count, 0) })}
        </p>
        {#if locations.length}
          <ul class="max-h-48 overflow-y-auto font-mono break-all select-text" data-testid="library-trash-confirm-paths">
            {#each locations as location (location)}<li>{location}</li>{/each}
          </ul>
        {/if}
        {#if confirming?.kind === "one" && confirming.operation.sample_names?.length}
          <p class="break-all">{confirming.operation.sample_names.join(", ")}</p>
        {/if}
      </div>
    {/if}
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}<Button variant="ghost" disabled={purging} {...props}>{m.common_cancel()}</Button>{/snippet}
      </Dialog.Close>
      <Button variant="destructive" onclick={confirmPurge} disabled={purging || busy !== null || incomplete || !targets.length}
        data-testid="library-trash-confirm-submit">
        {confirming?.kind === "all" ? m.library_trash_empty() : m.library_trash_purge()}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
