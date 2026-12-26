<script lang="ts">
  import ImageOffIcon from "@lucide/svelte/icons/image-off";

  import AdaptiveThumbnail from "#lib/components/adaptive-thumbnail.svelte";
  import type { TriageGroupStatus } from "#lib/keys/triage.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  let {
    index,
    src,
    alt,
    kept,
    status,
    focused,
    suggested = false,
    failed = false,
    reasons,
    resolution,
    topRes = false,
    details,
    fill = false,
    imageWidth,
    imageHeight,
    transform,
    zoom,
    onclick,
  }: {
    index: number;
    src: string | null;
    alt: string;
    kept: boolean;
    status: TriageGroupStatus;
    focused: boolean;
    suggested?: boolean;
    failed?: boolean;
    reasons?: readonly string[];
    resolution?: string;
    topRes?: boolean;
    details?: string;
    /** 卡组用网格决定高度；首次使用教程没有固定高度。 */
    fill?: boolean;
    imageWidth?: number;
    imageHeight?: number;
    transform?: string;
    zoom?: number;
    onclick: () => void;
  } = $props();

  const committed = $derived(status === "decided" && !failed);
  const verdict = $derived(committed
    ? kept ? m.triage_chip_kept() : m.triage_chip_removed()
    : kept ? m.triage_chip_keep() : m.triage_chip_drop());
  const descriptionId = $props.id();
  const description = $derived([
    failed && m.triage_chip_failed(), suggested && m.triage_suggested_keep(), reasons?.join(" / "), resolution, details,
  ].filter(Boolean).join(" · "));
  let card = $state<HTMLButtonElement>();

  $effect(() => {
    if (focused && card?.parentElement && card.parentElement.scrollHeight > card.parentElement.clientHeight) {
      card.scrollIntoView({ block: "nearest", inline: "nearest" });
    }
  });
</script>

<button
  bind:this={card}
  type="button"
  class={cn(
    "group @container flex min-h-0 min-w-0 scroll-m-1 flex-col bg-bg1 text-left",
    focused && "outline-2 outline-offset-1 outline-gold outline-solid",
  )}
  aria-pressed={kept}
  aria-label={`${index + 1}. ${alt} · ${verdict}`}
  aria-describedby={description ? descriptionId : undefined}
  data-testid="deck-card"
  data-index={index}
  data-kept={kept || undefined}
  data-focused={focused || undefined}
  {onclick}
>
  <span
    class={cn("relative block w-full overflow-hidden", fill ? "min-h-0 flex-1" : "aspect-[5/4]")}
    data-zoom-tile={zoom !== undefined || undefined}
  >
    {#if src}
      <AdaptiveThumbnail
        {src}
        {alt}
        {imageWidth}
        {imageHeight}
        {zoom}
        class="absolute inset-0 size-full select-none"
        style={transform ? `transform: ${transform}` : undefined}
      />
    {:else}
      <ImageOffIcon class="absolute top-1/2 left-1/2 size-6 -translate-1/2 -translate-y-1/2 text-fg3" />
    {/if}
  </span>
  <span
    class="flex h-control w-full shrink-0 items-center gap-1 overflow-hidden border-t border-line bg-bg0 px-1 text-xs whitespace-nowrap tabular-nums transition-colors group-hover:bg-bg2 @min-[248px]:h-row @min-[248px]:gap-2 @min-[248px]:px-2"
    data-testid="deck-caption"
    title={description ? `${alt} · ${description}` : alt}
  >
    <span class="font-mono text-sm font-semibold" class:text-gold={focused}>{index + 1}</span>
    <span class={cn("text-sm font-medium", kept ? "text-ok" : committed ? "text-danger" : "text-fg2")} data-testid="deck-card-verdict">
      {verdict}
    </span>
    {#if failed}<span class="text-warn">{m.triage_chip_failed()}</span>{/if}
    {#if suggested}<span class="text-info">{kept ? m.triage_chip_suggested() : m.triage_suggested_keep()}</span>{/if}
    {#if reasons?.length}
      <span class="max-w-[42%] min-w-0 truncate text-fg2">
        {#each reasons as reason, i (reason)}
          {#if i > 0} / {/if}<span data-testid="clean-reason-chip">{reason}</span>
        {/each}
      </span>
    {/if}
    <span class="min-w-0 flex-1 truncate text-fg3" title={alt}>{alt}</span>
    {#if resolution}
      <span class={cn("hidden text-2xs @min-[248px]:inline", topRes ? "font-semibold text-fg" : "text-fg2")}>{resolution}</span>
    {/if}
    {#if details}<span class="hidden truncate text-2xs text-fg3 @min-[356px]:inline">{details}</span>{/if}
  </span>
</button>
{#if description}<span hidden id={descriptionId}>{description}</span>{/if}
