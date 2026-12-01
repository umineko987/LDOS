<script lang="ts">
  import CheckIcon from "@lucide/svelte/icons/check";
  import ExternalLinkIcon from "@lucide/svelte/icons/external-link";
  import ImageOffIcon from "@lucide/svelte/icons/image-off";
  import LayersIcon from "@lucide/svelte/icons/layers";
  import StepForwardIcon from "@lucide/svelte/icons/step-forward";
  import XIcon from "@lucide/svelte/icons/x";

  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as ContextMenu from "#lib/components/ui/context-menu/index.ts";
  import type { CollectBrowseItem } from "#lib/domain/collect-range.ts";
  import { isCollectableItem } from "#lib/domain/collect-range.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";
  import type { PreviewQueue, PreviewState } from "./preview-queue.ts";

  let {
    item,
    index,
    previewUrl = null,
    previews,
    selected = false,
    excluded = false,
    onclick,
    onselectuntil,
  }: {
    item: CollectBrowseItem;
    index: number;
    previewUrl?: string | null;
    previews: PreviewQueue;
    selected?: boolean;
    excluded?: boolean;
    onclick: (index: number, shiftKey: boolean) => void;
    onselectuntil: (index: number) => void;
  } = $props();

  const cardId = $props.id();
  let selectButton: HTMLButtonElement;
  let attempt = $state(0);
  let previewState = $state<PreviewState>("waiting");
  const previewLabel = $derived(!previewUrl ? m.collect_v2_card_preview_missing()
    : previewState === "waiting" ? m.collect_v2_card_preview_queued()
    : previewState === "loading" ? m.collect_v2_card_preview_loading()
    : previewState === "failed" ? m.collect_v2_card_preview_failed() : null);

  function retryPreview() {
    selectButton.focus({ preventScroll: true });
    attempt++;
  }
  const collectable = $derived(isCollectableItem(item));
  const skippedCount = $derived(item.skipped_media_count ?? 0);
  const imageCount = $derived(item.media_count - skippedCount);
  const existingCount = $derived(item.existing_image_count ?? 0);
  const partial = $derived(existingCount > 0 && existingCount < imageCount);
  const noCollectibleImages = $derived(item.unavailable_reason === "no_collectible_images");
  const title = $derived(item.title || `#${item.id}`);
  const metaText = $derived.by(() => {
    const parts: string[] = [];
    if (item.author) parts.push(item.author);
    if (item.width && item.height) parts.push(`${item.width}×${item.height}`);
    if (item.file_ext) parts.push(item.file_ext.toUpperCase());
    return parts.join(" · ");
  });

  function safeExternalUrl(raw: string): string | null {
    try {
      const u = new URL(raw);
      return u.protocol === "https:" || u.protocol === "http:" ? u.toString() : null;
    } catch {
      return null;
    }
  }

  const externalUrl = $derived(safeExternalUrl(item.url));
</script>

<ContextMenu.Root>
  <ContextMenu.Trigger class="relative block min-w-0">
    <button
      bind:this={selectButton}
      type="button"
      class={cn(
        "group relative flex w-full flex-col overflow-hidden rounded-lg border bg-bg1 text-left transition-[border-color,background-color] outline-none focus-visible:ring-2 focus-visible:ring-gold",
        selected
          ? "border-gold/75 bg-bg2 shadow-[inset_0_0_0_1px_rgb(230_189_117/0.22)]"
          : "border-line hover:border-line3 hover:bg-bg2/60",
        !collectable && "cursor-not-allowed opacity-60",
        excluded && "opacity-55",
      )}
      disabled={!collectable}
      aria-pressed={selected}
      aria-describedby={previewLabel ? `${cardId}-preview` : undefined}
      data-collect-card={item.id}
      data-selected={selected ? "true" : "false"}
      data-excluded={excluded ? "true" : "false"}
      onclick={(event) => onclick(index, event.shiftKey)}
    >
      <div class="relative aspect-[4/3] w-full overflow-hidden bg-bg2">
        {#if previewUrl}
          {#key `${attempt}:${previewUrl}`}
            <img
              {@attach previews.image(previewUrl, index, (state) => (previewState = state))}
              alt={title}
              decoding="async"
              crossorigin="anonymous"
              aria-hidden={previewState !== "ready"}
              class={cn("size-full object-cover transition-transform duration-150 group-hover:scale-[1.02]", previewState !== "ready" && "opacity-0")}
            />
          {/key}
        {/if}

        <div class="pointer-events-none absolute top-1.5 left-1.5 flex flex-wrap items-center gap-1">
          {#if item.page != null}
            <Badge variant="secondary" class="bg-bg0/85 px-1.5 py-0 text-2xs tabular-nums">
              {m.collect_v2_page_label({ page: item.page })}
            </Badge>
          {/if}
          {#if imageCount > 1}
            <Badge variant="secondary" class="bg-bg0/85 px-1.5 py-0 text-2xs tabular-nums">
              <LayersIcon class="size-3" aria-hidden="true" />
              {m.collect_v2_badge_pages({ count: imageCount })}
            </Badge>
          {/if}
        </div>

        <div class="pointer-events-none absolute top-1.5 right-1.5 flex items-center gap-1">
          {#if selected}
            <span
              class="flex size-5 items-center justify-center rounded-full bg-gold text-bg0"
              aria-hidden="true"
            >
              <CheckIcon class="size-3.5 stroke-[2.5]" />
            </span>
          {:else if excluded}
            <span
              class="flex size-5 items-center justify-center rounded-full border border-line2 bg-bg0/90 text-fg3"
              title={m.collect_v2_badge_excluded()}
              aria-hidden="true"
            >
              <XIcon class="size-3" />
            </span>
          {/if}
        </div>

        {#if noCollectibleImages}
          <div class="pointer-events-none absolute inset-x-0 bottom-0 bg-bg0/90 px-2 py-0.5 text-2xs text-danger">
            {m.collect_v2_card_no_collectible_images()}
          </div>
        {:else if item.local_state === "in_dataset"}
          <div class="pointer-events-none absolute inset-x-0 bottom-0 bg-bg0/90 px-2 py-0.5 text-2xs font-medium text-fg2">
            {m.collect_v2_badge_in_dataset()}
          </div>
        {:else if item.local_state === "in_library"}
          <div class="pointer-events-none absolute inset-x-0 bottom-0 bg-bg0/90 px-2 py-0.5 text-2xs font-medium text-ok">
            {m.collect_v2_badge_in_library()}
          </div>
        {:else if !item.downloadable && item.unavailable_reason}
          <div class="pointer-events-none absolute inset-x-0 bottom-0 truncate bg-bg0/90 px-2 py-0.5 text-2xs text-danger">
            {item.unavailable_reason}
          </div>
        {/if}
      </div>

      <div class="flex min-w-0 flex-col gap-0.5 px-2 py-1.5">
        <span id={`${cardId}-title`} class={cn("truncate text-xs font-medium text-fg", excluded && "line-through text-fg3")}>
          {title}
        </span>
        {#if metaText}
          <span class="truncate text-2xs text-fg3 tabular-nums">{metaText}</span>
        {/if}
        {#if partial}
          <span class="text-2xs text-fg2 tabular-nums">
            {m.collect_v2_card_existing_images({ count: existingCount, total: imageCount })}
          </span>
        {/if}
        {#if skippedCount > 0 && !noCollectibleImages}
          <span class="text-2xs text-fg3">{m.collect_v2_card_skipped_media({ count: skippedCount })}</span>
        {/if}
      </div>
    </button>
    {#if previewLabel}
      <div class="pointer-events-none absolute inset-x-0 top-0 flex aspect-[4/3] flex-col items-center justify-center gap-1.5 px-2 text-center text-xs text-fg2">
        {#if !previewUrl}
          <ImageOffIcon class="size-5" aria-hidden="true" />
        {/if}
        <span id={`${cardId}-preview`} aria-live={attempt ? "polite" : "off"}>{previewLabel}</span>
        {#if previewUrl && previewState === "failed"}
          <Button size="sm" variant="outline" class="pointer-events-auto" aria-describedby={`${cardId}-title`} onclick={retryPreview}>
            {m.collect_v2_card_preview_retry()}
          </Button>
        {/if}
      </div>
    {/if}
  </ContextMenu.Trigger>

  <ContextMenu.Content>
    <ContextMenu.Group>
      <ContextMenu.Item disabled={!collectable} onclick={() => onclick(index, false)}>
        {#if selected}
          <XIcon class="size-4" />
          {m.collect_v2_menu_exclude()}
        {:else}
          <CheckIcon class="size-4" />
          {m.collect_v2_menu_include()}
        {/if}
      </ContextMenu.Item>
      <ContextMenu.Item onclick={() => onselectuntil(index)}>
        <StepForwardIcon class="size-4" />
        {m.collect_v2_menu_select_until()}
      </ContextMenu.Item>
      {#if externalUrl}
        <ContextMenu.Separator />
        <ContextMenu.Item>
          {#snippet child({ props })}
            <a {...props} href={externalUrl} target="_blank" rel="noopener noreferrer">
              <ExternalLinkIcon class="size-4" />
              {m.collect_v2_menu_open_web()}
            </a>
          {/snippet}
        </ContextMenu.Item>
      {/if}
    </ContextMenu.Group>
  </ContextMenu.Content>
</ContextMenu.Root>
