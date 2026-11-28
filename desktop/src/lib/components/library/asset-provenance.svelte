<script lang="ts">
  import type { LibraryAsset } from "#lib/api/queries/library.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { provenance }: { provenance?: LibraryAsset["provenance"] } = $props();
  const titleId = $props.id();
  const siteLabels = $derived<Record<string, string>>({
    danbooru: m.collect_v2_site_danbooru(),
    pixiv: m.collect_v2_site_pixiv(),
    twitter: m.collect_v2_site_twitter(),
    exhentai: m.collect_v2_site_exhentai(),
    pawchive: m.collect_v2_site_pawchive(),
  });
  const quality = $derived(provenance?.quality === "original" ? m.library_provenance_original()
    : provenance?.quality === "display" ? m.library_provenance_display() : null);
  const originalUrl = $derived.by(() => {
    if (!provenance?.source_url) return null;
    try {
      const url = new URL(provenance.source_url);
      return (url.protocol === "https:" || url.protocol === "http:") && !url.username && !url.password
        ? url.href : null;
    } catch {
      return null;
    }
  });
</script>

{#if provenance}
  <section aria-labelledby={titleId} class="flex flex-col items-start gap-2 border-t border-line p-4" data-testid="library-asset-provenance">
    <h2 id={titleId} class="text-xs font-medium text-fg2">{m.library_provenance_title()}</h2>
    <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
      <dt class="text-fg3">{m.library_provenance_site()}</dt>
      <dd class="wrap-anywhere">{siteLabels[provenance.site] ?? provenance.site}</dd>
      <dt class="text-fg3">{m.library_provenance_work_id()}</dt>
      <dd class="wrap-anywhere tabular-nums">{provenance.work_id}</dd>
      <dt class="text-fg3">{m.library_provenance_page()}</dt>
      <dd class="tabular-nums">{provenance.page}</dd>
      {#if quality}
        <dt class="text-fg3">{m.library_provenance_quality()}</dt>
        <dd>{quality}</dd>
      {/if}
      {#if provenance.title}
        <dt class="text-fg3">{m.library_provenance_work_title()}</dt>
        <dd class="wrap-anywhere">{provenance.title}</dd>
      {/if}
      {#if provenance.author}
        <dt class="text-fg3">{m.library_provenance_author()}</dt>
        <dd class="wrap-anywhere">{provenance.author}</dd>
      {/if}
      {#if provenance.date}
        <dt class="text-fg3">{m.library_provenance_date()}</dt>
        <dd class="wrap-anywhere">{provenance.date}</dd>
      {/if}
      {#if provenance.tags?.length}
        <dt class="text-fg3">{m.library_provenance_tags()}</dt>
        <dd class="wrap-anywhere">{provenance.tags.join(", ")}</dd>
      {/if}
    </dl>
    {#if originalUrl}
      <a href={originalUrl} target="_blank" rel="noopener noreferrer" class="text-xs text-fg underline underline-offset-2">
        {m.library_provenance_open()}
      </a>
    {/if}
  </section>
{/if}
