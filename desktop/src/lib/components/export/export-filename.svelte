<script lang="ts">
  let { path, source, showTitle = true }: {
    path: string;
    source?: string;
    showTitle?: boolean;
  } = $props();

  // Output paths may already be relative to the named export folder.
  const name = $derived(path.slice(path.lastIndexOf("/") + 1));
</script>

{#snippet tail(text: string, title?: string)}
  <!-- Only the clipping box puts the ellipsis on the left. Keep the filename
       isolated in filesystem order, including punctuation and numeric stems. -->
  <span class="min-w-0 max-w-max flex-1 truncate text-left" dir="rtl" {title}><bdi dir="ltr">{text}</bdi></span>
{/snippet}

{@render tail(name, showTitle ? path : undefined)}
{#if source && source !== name}
  <span class="shrink-0 text-fg3">←</span>
  <span class="flex min-w-0 max-w-max flex-1 text-fg3">{@render tail(source, source)}</span>
{/if}
