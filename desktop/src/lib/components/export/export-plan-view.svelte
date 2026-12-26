<script lang="ts">
  import FileTextIcon from "@lucide/svelte/icons/file-text";
  import FolderIcon from "@lucide/svelte/icons/folder";
  import ImageIcon from "@lucide/svelte/icons/image";

  import type { ExportPlan } from "#lib/api/queries/exports.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import { captionSample, planRows } from "#lib/domain/export-plan.ts";
  import { formatBytes } from "#lib/domain/models.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 计划预览（dry_run 的结果）：统计、输出位置、不能开始的原因、标注样例、文件树（后端最多列 100 张）。
  let { plan, stale, busy, approvedToken = $bindable() }: {
    plan: ExportPlan;
    stale: boolean;
    busy: boolean;
    approvedToken: string | null;
  } = $props();

  const pageSize = 50;
  let page = $state(0);
  const pages = $derived(Math.ceil(plan.reintroduced_count / pageSize));
  const review = $derived(pages > 1 ? plan.reintroduced.slice(page * pageSize, (page + 1) * pageSize) : plan.reintroduced);
  const stageName = (stage: string) => stage === "clean" ? m.stage_clean() : stage === "dedup" ? m.stage_dedup() : stage;

  const tree = $derived(planRows(plan));
  const proseItem = $derived(plan.items.find((item) => item.prose_output_relative_path && item.prose_preview));
  const sample = $derived(proseItem?.caption_preview || captionSample(plan));
  const size = (bytes: number) => formatBytes(bytes, i18n.current) ?? "";
  const BLOCKERS: Record<string, (args: { count: number }) => string> = {
    source_offline: m.export_blocker_source_offline,
    caption_unreadable: m.export_blocker_caption_unreadable,
    missing_prose: m.export_blocker_missing_prose,
    prose_unreadable: m.export_blocker_prose_unreadable,
  };
</script>

<section class="flex flex-none flex-col gap-3" data-testid="export-plan" data-stale={stale || undefined}>
  <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
    <h2 class="text-sm font-medium">{m.export_plan_title()}</h2>
    <span class="text-xs text-fg2 tabular-nums" data-testid="export-plan-stats">
      {m.export_plan_stats({ images: plan.image_count, captions: plan.caption_count, size: size(plan.total_bytes) })}
    </span>
    {#if plan.prose_count}
      <span class="text-xs text-fg2 tabular-nums" data-testid="export-plan-prose-stats">
        {m.export_plan_prose_stats({ count: plan.prose_count, size: size(plan.prose_bytes ?? 0) })}
      </span>
    {/if}
    {#if plan.metadata_bytes}
      <span class="text-xs text-fg2 tabular-nums">metadata.jsonl · {size(plan.metadata_bytes)}</span>
    {/if}
  </div>
  <p class="truncate font-mono text-2xs text-fg2" title={plan.output_path} data-testid="export-plan-output">{plan.output_path}</p>

  {#if stale}<p class="text-xs text-warn" role="status">{m.export_plan_stale()}</p>{/if}
  {#if plan.target_exists}
    <p class="text-xs text-danger" role="alert" data-testid="export-plan-exists">{m.export_plan_target_exists({ name: plan.folder_name })}</p>
  {/if}
  {#each plan.blockers as blocker (blocker.code)}
    <p class="text-xs text-danger" role="alert" data-testid="export-plan-blocker">
      {(BLOCKERS[blocker.code] ?? m.export_blocker_other)({ count: blocker.count })}
    </p>
  {/each}
  {#if plan.image_count === 0}<p class="text-xs text-warn" role="status">{m.export_plan_empty()}</p>{/if}
  {#if plan.collision_count}<p class="text-xs text-fg2">{m.export_plan_collisions({ count: plan.collision_count })}</p>{/if}

  {#if plan.reintroduced_count}
    <div class="flex flex-col gap-2 text-xs" data-testid="export-reintroduced">
      <p class="text-warn tabular-nums" role="status">{m.export_plan_reintroduced({ count: plan.reintroduced_count })}</p>
      {#key page}
        <ul class="max-h-40 divide-y divide-line overflow-y-auto border-y border-line select-text">
          {#each review as item (item.asset_id)}
            <li class="flex items-baseline justify-between gap-3 py-1.5">
              <span class="min-w-0 wrap-anywhere font-mono text-fg2" title={item.asset_id}>
                {item.name}
                {#if item.source_relative_path !== item.name}
                  <span class="block text-2xs text-fg3">{item.source_relative_path}</span>
                {/if}
              </span>
              <span class="shrink-0 text-fg2">{item.stages.map(stageName).join(" · ")}</span>
            </li>
          {/each}
        </ul>
      {/key}
      {#if pages > 1}
        <div class="flex items-center gap-2 self-end">
          <Button size="xs" variant="outline" disabled={!page} onclick={() => page--}>{m.crawl_tasks_previous()}</Button>
          <span class="tabular-nums" role="status">{page + 1} / {pages}</span>
          <Button size="xs" variant="outline" disabled={page + 1 >= pages} onclick={() => page++}>{m.crawl_tasks_next()}</Button>
        </div>
      {/if}
      <label class="flex items-center gap-2">
        <Checkbox checked={!stale && approvedToken === plan.preview_token} disabled={stale || busy || !plan.preview_token}
          onCheckedChange={(checked) => (approvedToken = checked ? plan.preview_token : null)} data-testid="export-approve-reintroduced" />
        {m.export_plan_reintroduced_confirm({ count: plan.reintroduced_count })}
      </label>
    </div>
  {/if}

  {#if sample}
    <div class="flex flex-col gap-1">
      <span class="text-2xs text-fg3">{m.export_plan_caption_sample()}</span>
      <p class="max-h-32 overflow-y-auto rounded-md border border-line bg-bg1 px-3 py-2 font-mono text-2xs leading-4 break-words whitespace-pre-wrap text-fg2" data-testid="export-plan-caption">{sample}</p>
    </div>
  {/if}
  {#if proseItem}
    <div class="flex flex-col gap-1">
      <span class="text-2xs break-all text-fg3">{m.export_plan_prose_sample()} · {proseItem.prose_output_relative_path}</span>
      <p class="max-h-32 overflow-y-auto rounded-md border border-line bg-bg1 px-3 py-2 font-mono text-2xs leading-4 break-words whitespace-pre-wrap text-fg2" data-testid="export-plan-prose">{proseItem.prose_preview}</p>
    </div>
  {/if}

  <ol class="max-h-80 overflow-y-auto rounded-md border border-line bg-bg1 py-1.5 font-mono text-2xs" aria-label={m.export_plan_tree()} data-testid="export-plan-tree">
    {#each tree.rows as row (row.key)}
      <li class="flex h-6 items-center gap-2 px-3 {row.kind === 'folder' ? 'text-fg' : 'pl-7 text-fg2'}">
        {#if row.kind === "folder"}
          <FolderIcon class="size-3.5 flex-none text-fg3" /><span class="truncate">{row.path}</span>
        {:else if row.kind === "image"}
          <ImageIcon class="size-3.5 flex-none text-fg3" />
          <span class="truncate" title={row.renamed ? `${row.source} → ${row.path}` : row.path}>{row.path}</span>
          {#if row.renamed}<span class="truncate text-fg3">← {row.source}</span>{/if}
          <span class="ml-auto flex-none text-fg3 tabular-nums">{size(row.size)}</span>
        {:else}
          <FileTextIcon class="size-3.5 flex-none text-fg3" /><span class="truncate">{row.path}</span>
        {/if}
      </li>
    {/each}
    {#if tree.more}<li class="px-3 pt-1 pl-7 text-fg3">{m.export_plan_more({ count: tree.more })}</li>{/if}
  </ol>
</section>
