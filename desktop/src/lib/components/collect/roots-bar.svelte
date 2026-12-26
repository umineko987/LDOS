<script lang="ts">
  import XIcon from "@lucide/svelte/icons/x";

  import { resolve } from "$app/paths";
  import type { DatasetCrawl, DatasetRoot } from "#lib/api/queries/datasets.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  // 根目录与尚未挂上的在线批次保持在一行，避免挤压下方的图片网格。
  let {
    roots,
    crawls,
    onremove,
  }: {
    roots: readonly DatasetRoot[];
    crawls: readonly DatasetCrawl[];
    onremove: (root: DatasetRoot) => void;
  } = $props();

  const ORIGINS = {
    import: m.collect_origin_import,
    library: m.collect_origin_library,
    crawl: m.collect_origin_crawl,
  } as const;

  const ORIGIN_TONE = {
    import: "text-fg2",
    library: "text-info",
    crawl: "text-ok",
  } as const;

  const pending = $derived(crawls.filter((crawl) => crawl.state !== "attached"));
</script>

<ul class="flex items-center divide-x divide-line2 overflow-x-auto py-1 whitespace-nowrap" aria-label={m.collect_roots()} data-testid="collect-roots">
  {#each roots as root (root.root_id)}
    <li
      class="flex h-control shrink-0 items-center gap-2 px-3 text-xs first:pl-0"
      data-root={root.root_id}
      data-origin={root.origin}
      title={root.relative_path ? `${root.source_display_name} / ${root.relative_path}` : root.source_display_name}
    >
      <span class={ORIGIN_TONE[root.origin]} data-testid="root-origin">
        {ORIGINS[root.origin]()}
      </span>
      <span class="max-w-[min(18vw,240px)] truncate text-sm text-fg">{root.name || root.source_display_name}</span>
      <span class="text-fg2 tabular-nums">{root.recursive_asset_count}</span>
      {#if !root.available}<span class="text-warn">{m.collect_root_unavailable()}</span>{/if}
      <button
        type="button"
        class="flex size-6 items-center justify-center rounded-sm text-fg3 transition-colors hover:bg-bg3 hover:text-fg"
        aria-label={m.collect_root_remove({ name: root.name || root.source_display_name })}
        onclick={() => onremove(root)}
      >
        <XIcon class="size-3" />
      </button>
    </li>
  {/each}
  {#each pending as crawl (crawl.batch_id)}
    <li>
      <a
        href={resolve("/jobs/crawls/[batchId]", { batchId: crawl.batch_id })}
        class={cn(
          "flex h-control items-center gap-2 px-3 text-xs text-fg2 transition-colors hover:text-fg hover:underline focus-visible:-outline-offset-2",
          crawl.state === "failed" && "text-danger",
        )}
        data-crawl={crawl.batch_id}
        data-state={crawl.state}
      >
        <span>{ORIGINS.crawl()}</span>
        {crawl.state === "failed"
          ? m.collect_crawl_failed({ code: crawl.error_code || crawl.batch_status || "" })
          : m.collect_crawl_pending({ status: crawl.batch_status ?? "" })}
      </a>
    </li>
  {/each}
</ul>
