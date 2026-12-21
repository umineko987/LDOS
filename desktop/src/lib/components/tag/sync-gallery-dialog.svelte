<script lang="ts">
  import HardDriveUploadIcon from "@lucide/svelte/icons/hard-drive-upload";
  import { useQueryClient } from "@tanstack/svelte-query";
  import { SvelteMap } from "svelte/reactivity";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    invalidateCaptions,
    syncCaptionsToGallery,
    type CaptionSyncToGalleryResponse,
    type CaptionTrack,
  } from "#lib/api/queries/captions.ts";
  import TagDiff from "#lib/components/captions/tag-diff.svelte";
  import ProseDiff from "#lib/components/studio/prose-diff.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { id, track, count, disabled, nameOf }: {
    id: string;
    track: CaptionTrack;
    count: number;
    disabled: boolean;
    nameOf: (assetId: string) => string;
  } = $props();

  const api = useApi();
  const client = useQueryClient();
  const extension = $derived(track === "prose" ? ".caption" : ".txt");
  const title = $derived(track === "prose" ? m.prose_sync_title() : m.tag_sync_gallery_title());
  const reasons = {
    disk_changed: m.tag_sync_review_disk_changed,
    target_changed: m.tag_sync_review_target_changed,
    unknown_base: m.tag_sync_review_unknown_base,
  };
  let open = $state(false);
  let loading = $state(false);
  let applying = $state(false);
  let error = $state<string | null>(null);
  let preview = $state.raw<CaptionSyncToGalleryResponse | null>(null);
  // Keep only decisions across pages, never the full text of previous pages.
  const approved = new SvelteMap<string, { create: boolean; path: string }>();
  const creates = $derived([...approved.values()].filter((item) => item.create).length);
  const regular = $derived(preview ? preview.stats.changed + preview.stats.new : 0);
  const pending = $derived(regular + approved.size);
  const directories = $derived.by(() => {
    const dirs = new Set(preview?.target_directories);
    for (const { path } of approved.values()) dirs.add(path.slice(0, path.lastIndexOf("/")) || "/");
    return [...dirs].sort();
  });

  useOverlay(() => open, { id: "tag-sync-gallery" });

  function fail(cause: unknown) {
    approved.clear();
    preview = null;
    error = isApiError(cause) && cause.code === "sync_preview_changed" ? m.tag_sync_gallery_changed() : apiErrorMessage(cause);
  }

  async function load(page?: number) {
    if (loading || applying) return;
    loading = true;
    error = null;
    if (page === undefined) {
      preview = null;
      approved.clear();
    }
    try {
      preview = await syncCaptionsToGallery(api, id, {
        dry_run: true,
        sample_limit: 6,
        ...(page !== undefined && preview ? { review_page: page, preview_token: preview.preview_token } : {}),
      }, track);
    } catch (cause) {
      fail(cause);
    } finally {
      loading = false;
    }
  }

  async function confirm() {
    if (loading || applying || !preview || !pending) return;
    applying = true;
    try {
      const result = await syncCaptionsToGallery(api, id, {
        dry_run: false,
        sample_limit: 0,
        preview_token: preview.preview_token,
        approved_review_ids: [...approved.keys()],
      }, track);
      open = false;
      void invalidateCaptions(client, id);
      const { written, skipped, conflicts, failed } = result.stats;
      if (skipped || conflicts || failed) {
        toast.warning(m.tag_sync_gallery_done_partial({ extension, written, skipped, conflicts, failed }));
      } else {
        toast.success(m.tag_sync_gallery_done({ extension, written }));
      }
    } catch (cause) {
      fail(cause);
    } finally {
      applying = false;
    }
  }
</script>

<Dialog.Root {open} onOpenChange={(next) => {
  if (applying) return;
  open = next;
  if (next) void load();
}}>
  <Dialog.Trigger disabled={disabled || loading}>
    {#snippet child({ props })}
      <Button {...props} variant="outline" size="xs" {title} data-testid="tag-sync-gallery">
        <HardDriveUploadIcon data-icon="inline-start" />{track === "prose" ? m.prose_sync({ count }) : m.tag_sync_gallery_action({ count })}
      </Button>
    {/snippet}
  </Dialog.Trigger>
  <Dialog.Content class="top-1/2 flex max-h-[calc(100vh-32px)] w-[min(640px,92vw)] -translate-y-1/2 flex-col" data-testid="tag-sync-gallery-dialog">
    <Dialog.Header>
      <Dialog.Title>{title}</Dialog.Title>
      <Dialog.Description>{track === "prose" ? m.prose_sync_hint() : m.tag_sync_gallery_hint()}</Dialog.Description>
    </Dialog.Header>
    {#if error}
      <p class="text-sm text-danger" role="alert">{error}</p>
    {:else if !preview}
      <p class="text-xs text-fg3" role="status">{m.tag_write_loading()}</p>
    {:else}
      {@const { stats, review, samples } = preview}
      <p class="text-sm text-fg tabular-nums" aria-live="polite" data-testid="tag-sync-gallery-stats">
        {pending || stats.skipped
          ? m.tag_sync_gallery_stats({ extension, overlay: stats.overlay, changed: stats.changed + approved.size - creates, newCount: stats.new + creates, skipped: stats.skipped - approved.size })
          : track === "prose" ? m.prose_sync_none() : m.tag_sync_gallery_none()}
      </p>
      <div class="min-h-0 space-y-4 overflow-y-auto text-xs" aria-busy={loading}>
        {#if review}
          <section aria-label={m.tag_sync_review_title({ total: review.total, selected: approved.size })} data-testid="sync-review">
            <div class="flex items-center justify-between gap-2">
              <h3 class="font-medium text-warn tabular-nums">{m.tag_sync_review_title({ total: review.total, selected: approved.size })}</h3>
              {#if review.pages > 1}
                <div class="flex items-center gap-2">
                  <Button size="xs" variant="outline" disabled={applying || loading || review.page === 0} onclick={() => load(review.page - 1)}>{m.crawl_tasks_previous()}</Button>
                  <span class="tabular-nums" role="status">{loading ? m.tag_write_loading() : `${review.page + 1} / ${review.pages}`}</span>
                  <Button size="xs" variant="outline" disabled={applying || loading || review.page + 1 >= review.pages} onclick={() => load(review.page + 1)}>{m.crawl_tasks_next()}</Button>
                </div>
              {/if}
            </div>
            <p class="mt-1 mb-2 text-fg2">{m.tag_sync_review_hint()}</p>
            <ul class="divide-y divide-line2 border-y border-line2">
              {#each review.items as item (item.asset_id)}
                <li class="grid gap-1.5 py-3">
                  <label class="flex cursor-pointer items-start gap-2">
                    <Checkbox
                      disabled={applying || loading}
                      aria-label={m.tag_sync_review_approve({ path: item.target_path })}
                      checked={approved.has(item.asset_id)}
                      onCheckedChange={(checked) => {
                        if (checked) approved.set(item.asset_id, { create: item.before === null, path: item.target_path });
                        else approved.delete(item.asset_id);
                      }}
                    />
                    <span class="flex-1 font-mono wrap-anywhere">{item.target_path}</span>
                    <span class="text-warn">{reasons[item.reason]()}</span>
                  </label>
                  <dl class="grid min-w-0 grid-cols-[auto_1fr] gap-x-3 gap-y-1 pl-6 leading-5 select-text">
                    <dt class="text-fg3">{m.tag_sync_review_before()}</dt>
                    <dd class="max-h-32 min-w-0 overflow-y-auto wrap-anywhere whitespace-pre-wrap text-fg2">{item.before === null ? m.tag_sync_review_missing() : item.before || m.prose_blank()}</dd>
                    <dt class="text-fg3">{m.tag_sync_review_after()}</dt>
                    <dd class="max-h-32 min-w-0 overflow-y-auto wrap-anywhere whitespace-pre-wrap">{item.after || m.prose_blank()}</dd>
                  </dl>
                </li>
              {/each}
            </ul>
          </section>
        {/if}
        {#if directories.length}
          <div class="space-y-1 text-fg2" data-testid="tag-sync-directories">
            <p>{m.tag_sync_directories({ count: directories.length })}</p>
            <ul class="max-h-20 overflow-y-auto font-mono break-all select-text">
              {#each directories as dir (dir)}<li>{dir}</li>{/each}
            </ul>
          </div>
        {/if}
        {#if samples.length}
          <div class="space-y-1">
            <p class="text-fg2">{m.tag_sync_samples({ shown: samples.length, total: regular })}</p>
            <ul class="divide-y divide-line border-y border-line" data-testid="tag-sync-gallery-samples">
              {#each samples as sample (sample.asset_id)}
                <li class="flex flex-col gap-0.5 py-1.5">
                  <span class="wrap-anywhere text-fg2">{nameOf(sample.asset_id)}</span>
                  {#if track === "prose"}
                    <ProseDiff {sample} />
                  {:else}
                    <TagDiff added={sample.added} removed={sample.removed} />
                  {/if}
                </li>
              {/each}
            </ul>
          </div>
        {/if}
      </div>
      {#if pending || review}<p class="text-xs text-fg2">{m.tag_sync_gallery_conflict_hint()}</p>{/if}
    {/if}
    <Dialog.Footer>
      <Button variant="ghost" disabled={applying} onclick={() => (open = false)}>{m.common_cancel()}</Button>
      {#if error}
        <Button variant="outline" onclick={() => load()}>{m.tag_sync_review_retry()}</Button>
      {:else}
        <Button variant="destructive" disabled={loading || applying || !preview || !pending} onclick={confirm} data-testid="tag-sync-gallery-confirm">
          {track === "prose" ? m.prose_sync_confirm() : m.tag_sync_gallery_confirm()}
        </Button>
      {/if}
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
