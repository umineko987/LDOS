<script lang="ts">
  import BookOpenIcon from "@lucide/svelte/icons/book-open";
  import CheckIcon from "@lucide/svelte/icons/check";
  import ExternalLinkIcon from "@lucide/svelte/icons/external-link";
  import EyeOffIcon from "@lucide/svelte/icons/eye-off";
  import ImageOffIcon from "@lucide/svelte/icons/image-off";
  import LayersIcon from "@lucide/svelte/icons/layers";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";

  import type { SubscriptionInboxItem } from "#lib/api/queries/subscriptions.ts";
  import type { PreviewQueue, PreviewState } from "#lib/components/collect/preview-queue.ts";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as ContextMenu from "#lib/components/ui/context-menu/index.ts";
  import { ehPickPagesHref } from "#lib/domain/subscriptions.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import { siteLabel } from "./labels.ts";

  let {
    datasetId,
    item,
    index,
    previewUrl = null,
    previews,
    selected = false,
    focused = false,
    selectable = true,
    showSubscriptionLabel = true,
    onclick,
    onignore,
    onrestore,
  }: {
    datasetId: string;
    item: SubscriptionInboxItem;
    index: number;
    previewUrl?: string | null;
    previews: PreviewQueue;
    selected?: boolean;
    focused?: boolean;
    selectable?: boolean;
    showSubscriptionLabel?: boolean;
    onclick: (index: number, event: MouseEvent) => void;
    onignore?: (item: SubscriptionInboxItem) => void;
    onrestore?: (item: SubscriptionInboxItem) => void;
  } = $props();

  const cardId = $props.id();
  let selectButton: HTMLButtonElement;
  let attempt = $state(0);
  let previewState = $state<PreviewState>("waiting");

  const previewLabel = $derived(
    !previewUrl
      ? m.collect_v2_card_preview_missing()
      : previewState === "waiting"
        ? m.collect_v2_card_preview_queued()
        : previewState === "loading"
          ? m.collect_v2_card_preview_loading()
          : previewState === "failed"
            ? m.collect_v2_card_preview_failed()
            : null,
  );

  function retryPreview() {
    selectButton.focus({ preventScroll: true });
    attempt += 1;
  }

  function safeExternalUrl(raw: string): string | null {
    try {
      const parsed = new URL(raw);
      return parsed.protocol === "https:" || parsed.protocol === "http:" ? parsed.toString() : null;
    } catch {
      return null;
    }
  }

  const isEhGallery = $derived(item.site === "exhentai" && item.kind === "eh_gallery");
  const pickPagesHref = $derived(isEhGallery && item.canonical_url ? ehPickPagesHref(datasetId, item.canonical_url) : null);
  const externalUrl = $derived(safeExternalUrl(item.canonical_url));
  const title = $derived(item.title || `#${item.work_id}`);
  const metaText = $derived.by(() => {
    const parts: string[] = [];
    if (item.author) parts.push(item.author);
    if (item.width > 0 && item.height > 0) parts.push(`${item.width}×${item.height}`);
    if (item.file_ext) parts.push(item.file_ext.toUpperCase());
    return parts.join(" · ");
  });
  const unavailable = $derived(!item.downloadable && item.local_state !== "in_library");
  const unavailableText = $derived(
    !item.unavailable_reason || item.unavailable_reason === "no_collectible_images"
      ? m.collect_v2_card_no_collectible_images()
      : item.unavailable_reason,
  );
</script>

<ContextMenu.Root>
  <ContextMenu.Trigger class="relative block min-w-0">
    <div
      class={cn(
        "group relative flex w-full flex-col overflow-hidden rounded-lg border bg-bg1 transition-[border-color,background-color]",
        selected
          ? "border-gold/75 bg-bg2 shadow-[inset_0_0_0_1px_rgb(230_189_117/0.22)]"
          : "border-line hover:border-line3 hover:bg-bg2/60",
        focused && "outline-[1.5px] outline-offset-1 outline-gold outline-solid",
        unavailable && "opacity-65",
      )}
      data-inbox-card={item.id}
      data-work-id={item.work_id}
      data-local-state={item.local_state}
      data-selected={selected ? "true" : "false"}
    >
      <button
        bind:this={selectButton}
        type="button"
        class="flex w-full flex-col text-left outline-none focus-visible:ring-2 focus-visible:ring-gold"
        aria-pressed={selected}
        aria-describedby={previewLabel ? `${cardId}-preview` : undefined}
        disabled={!selectable}
        onclick={(event) => onclick(index, event)}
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
                class={cn(
                  "size-full object-cover transition-transform duration-150 group-hover:scale-[1.02]",
                  previewState !== "ready" && "opacity-0",
                )}
              />
            {/key}
          {/if}

          <div class="pointer-events-none absolute top-1.5 left-1.5 flex flex-wrap items-center gap-1">
            <Badge variant="secondary" class="bg-bg0/85 px-1.5 py-0 text-2xs">
              {siteLabel(item.site)}
            </Badge>
            {#if item.media_count > 1}
              <Badge variant="secondary" class="bg-bg0/85 px-1.5 py-0 text-2xs tabular-nums">
                <LayersIcon class="size-3" aria-hidden="true" />
                {m.subs_badge_pages({ count: item.media_count })}
              </Badge>
            {/if}
            {#if isEhGallery}
              <Badge variant="secondary" class="bg-bg0/85 px-1.5 py-0 text-2xs">
                {m.subs_badge_eh_gallery()}
              </Badge>
            {/if}
          </div>

          {#if selected}
            <span
              class="pointer-events-none absolute top-1.5 right-1.5 flex size-5 items-center justify-center rounded-full bg-gold text-bg0"
              aria-hidden="true"
            >
              <CheckIcon class="size-3.5 stroke-[2.5]" />
            </span>
          {/if}

          {#if item.local_state === "in_dataset"}
            <div class="pointer-events-none absolute inset-x-0 bottom-0 bg-bg0/90 px-2 py-0.5 text-2xs font-medium text-fg2">
              {m.subs_badge_in_dataset()}
            </div>
          {:else if item.local_state === "in_library"}
            <div
              class="pointer-events-none absolute inset-x-0 bottom-0 bg-bg0/90 px-2 py-0.5 text-2xs font-medium text-ok"
              data-testid="inbox-badge-in-library"
            >
              {m.subs_badge_in_library()}
            </div>
          {:else if !item.downloadable}
            <div class="pointer-events-none absolute inset-x-0 bottom-0 truncate bg-bg0/90 px-2 py-0.5 text-2xs text-danger">
              {unavailableText}
            </div>
          {/if}
        </div>

        <div class="flex min-w-0 flex-col gap-0.5 px-2 py-1.5">
          <span id={`${cardId}-title`} class="truncate text-xs font-medium text-fg" {title}>
            {title}
          </span>
          {#if metaText}
            <span class="truncate text-2xs text-fg3 tabular-nums">{metaText}</span>
          {/if}
          {#if showSubscriptionLabel && item.subscription_label}
            <span class="truncate text-2xs text-fg3">{item.subscription_label}</span>
          {/if}
        </div>
      </button>

      {#if pickPagesHref}
        <div class="flex items-center justify-end border-t border-line/70 px-2 py-1">
          <a
            href={pickPagesHref}
            class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-2xs font-medium text-fg2 transition-colors hover:bg-bg3 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-gold"
            data-testid={`inbox-eh-pick-pages-${item.id}`}
          >
            <BookOpenIcon class="size-3" aria-hidden="true" />
            {m.subs_action_pick_pages()}
          </a>
        </div>
      {/if}

      {#if previewLabel}
        <div class="pointer-events-none absolute inset-x-0 top-0 flex aspect-[4/3] flex-col items-center justify-center gap-1.5 px-2 text-center text-xs text-fg2">
          {#if !previewUrl}
            <ImageOffIcon class="size-5" aria-hidden="true" />
          {/if}
          <span id={`${cardId}-preview`} aria-live={attempt ? "polite" : "off"}>{previewLabel}</span>
          {#if previewUrl && previewState === "failed"}
            <Button
              type="button"
              size="xs"
              variant="outline"
              class="pointer-events-auto"
              aria-describedby={`${cardId}-title`}
              onclick={retryPreview}
            >
              {m.collect_v2_card_preview_retry()}
            </Button>
          {/if}
        </div>
      {/if}
    </div>
  </ContextMenu.Trigger>

  <ContextMenu.Content>
    <ContextMenu.Group>
      {#if selectable}
        <ContextMenu.Item onclick={() => onclick(index, new MouseEvent("click"))}>
          <CheckIcon class="size-4" />
          {selected ? m.subs_action_clear_selection() : m.collect_v2_menu_include()}
        </ContextMenu.Item>
      {/if}
      {#if item.status === "pending" && onignore}
        <ContextMenu.Item disabled={!selectable} onclick={() => onignore(item)}>
          <EyeOffIcon class="size-4" />
          {m.subs_action_ignore_one()}
        </ContextMenu.Item>
      {/if}
      {#if item.status === "ignored" && onrestore}
        <ContextMenu.Item disabled={!selectable} onclick={() => onrestore(item)}>
          <RotateCcwIcon class="size-4" />
          {m.subs_action_restore_one()}
        </ContextMenu.Item>
      {/if}
      {#if pickPagesHref}
        <ContextMenu.Item>
          {#snippet child({ props })}
            <a {...props} href={pickPagesHref}>
              <BookOpenIcon class="size-4" />
              {m.subs_action_pick_pages()}
            </a>
          {/snippet}
        </ContextMenu.Item>
      {/if}
      {#if externalUrl}
        <ContextMenu.Separator />
        <ContextMenu.Item>
          {#snippet child({ props })}
            <a {...props} href={externalUrl} target="_blank" rel="noopener noreferrer">
              <ExternalLinkIcon class="size-4" />
              {m.subs_action_open_web()}
            </a>
          {/snippet}
        </ContextMenu.Item>
      {/if}
    </ContextMenu.Group>
  </ContextMenu.Content>
</ContextMenu.Root>
