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

  import ExportFilename from "./export-filename.svelte";
  import ExportSamples from "./export-samples.svelte";

  // 计划预览（dry_run 的结果）：统计、输出位置、不能开始的原因、标注样例、文件树（后端最多列 100 张）。
  let { plan, stale, busy, approvedToken = $bindable(), oneditfolder, oneditcaptions }: {
    plan: ExportPlan;
    stale: boolean;
    busy: boolean;
    approvedToken: string | null;
    oneditfolder: () => void;
    oneditcaptions: () => void;
  } = $props();

  const pageSize = 50;
  let page = $state(0);
  const pages = $derived(Math.ceil(plan.reintroduced_count / pageSize));
  const review = $derived(pages > 1 ? plan.reintroduced.slice(page * pageSize, (page + 1) * pageSize) : plan.reintroduced);
  const stageName = (stage: string) => stage === "clean" ? m.stage_clean() : stage === "dedup" ? m.stage_dedup() : stage;

  const tree = $derived(planRows(plan));
  const proseItem = $derived(plan.items.find((item) => item.prose_output_relative_path && item.prose_preview));
  const sample = $derived(proseItem?.caption_preview || captionSample(plan));
  const captionPath = $derived(proseItem?.caption_preview
    ? proseItem.caption_output_relative_path
    : plan.items.find((item) => item.caption_output_relative_path && item.caption_preview)?.caption_output_relative_path);
  const size = (bytes: number) => formatBytes(bytes, i18n.current) ?? "";
  const BLOCKERS: Record<string, (args: { count: number }) => string> = {
    source_offline: m.export_blocker_source_offline,
    caption_unreadable: m.export_blocker_caption_unreadable,
    missing_prose: m.export_blocker_missing_prose,
    prose_unreadable: m.export_blocker_prose_unreadable,
  };
</script>

<section class="flex min-w-0 flex-none flex-col gap-4" data-testid="export-plan" data-stale={stale || undefined}>
  <div class="space-y-2">
    <div class="flex flex-wrap items-baseline justify-between gap-2">
      <h2 class="text-base font-semibold">{stale ? m.export_plan_previous() : m.export_plan_title()}</h2>
      <span class="text-sm tabular-nums" data-testid="export-plan-stats">
        {m.export_plan_stats({ images: plan.image_count, captions: plan.caption_count, size: size(plan.total_bytes) })}
      </span>
    </div>
    {#if stale}<p class="text-sm text-warn" role="status" data-testid="export-plan-stale">{m.export_plan_stale()}</p>{/if}
    <div class="flex items-start gap-2">
      <FolderIcon class="mt-1 size-4 shrink-0 text-fg2" />
      <p class="font-mono text-base wrap-anywhere select-text" data-testid="export-plan-output">{plan.output_path}</p>
    </div>
    {#if plan.prose_count || plan.metadata_bytes}
      <div class="flex flex-wrap gap-x-4 gap-y-1 text-xs text-fg2 tabular-nums">
        {#if plan.prose_count}
          <span data-testid="export-plan-prose-stats">{m.export_plan_prose_stats({ count: plan.prose_count, size: size(plan.prose_bytes ?? 0) })}</span>
        {/if}
        {#if plan.metadata_bytes}<span>metadata.jsonl · {size(plan.metadata_bytes)}</span>{/if}
      </div>
    {/if}
  </div>

  {#if !stale && (plan.target_exists || plan.blockers.length || !plan.image_count)}
    <div class="space-y-2 border-y border-line py-3 text-sm">
      {#if plan.target_exists}
        <div class="flex flex-wrap items-center justify-between gap-2">
          <p class="wrap-anywhere text-danger" role="alert" data-testid="export-plan-exists">{m.export_plan_target_exists({ name: plan.folder_name })}</p>
          <Button variant="outline" size="sm" onclick={oneditfolder} data-testid="export-edit-folder">{m.export_edit_folder()}</Button>
        </div>
      {/if}
      {#each plan.blockers as blocker (blocker.code)}
        <div class="flex flex-wrap items-center justify-between gap-2">
          <p class="text-danger" role="alert" data-testid="export-plan-blocker">
            {(BLOCKERS[blocker.code] ?? m.export_blocker_other)({ count: blocker.count })}
          </p>
          {#if blocker.code === "source_offline"}
            <Button variant="outline" size="sm" href="#/library">{m.nav_library()}</Button>
          {:else if blocker.code === "missing_prose" && plan.options.caption_mode === "nl_txt"}
            <Button variant="outline" size="sm" onclick={oneditcaptions} data-testid="export-edit-missing">{m.export_edit_missing()}</Button>
          {:else}
            <Button variant="outline" size="sm" href={`#/datasets/${encodeURIComponent(plan.dataset_id)}/tag`}>{m.preflight_risk_open_studio()}</Button>
          {/if}
        </div>
      {/each}
      {#if !plan.image_count}
        <div class="flex flex-wrap items-center gap-2">
          <p class="text-warn" role="status">{m.export_plan_empty()}</p>
          <Button variant="outline" size="sm" href={`#/datasets/${encodeURIComponent(plan.dataset_id)}/collect`}>{m.stage_collect()}</Button>
        </div>
      {/if}
    </div>
  {/if}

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
      <label class="flex min-h-control items-center gap-2 text-sm">
        <Checkbox checked={!stale && approvedToken === plan.preview_token} disabled={stale || busy || !plan.preview_token}
          onCheckedChange={(checked) => (approvedToken = checked ? plan.preview_token : null)} data-testid="export-approve-reintroduced" />
        {m.export_plan_reintroduced_confirm({ count: plan.reintroduced_count })}
      </label>
    </div>
  {/if}

  {#if plan.collision_count}
    <details class="text-xs text-fg2" data-testid="export-collisions">
      <summary class="cursor-pointer py-1 text-sm hover:text-fg">{m.export_plan_collisions({ count: plan.collision_count })}</summary>
      <ul class="max-h-40 overflow-y-auto font-mono select-text">
        {#each plan.collisions as item (item.asset_id)}
          <li class="py-1 wrap-anywhere">{item.name} → {item.output_name}</li>
        {/each}
        {#if plan.collision_count > plan.collisions.length}
          <li class="text-fg3">{m.export_plan_more({ count: plan.collision_count - plan.collisions.length })}</li>
        {/if}
      </ul>
    </details>
  {/if}

  {#if !stale && plan.items.length}
    <ExportSamples datasetId={plan.dataset_id} items={plan.items} originalImages={plan.options.image_source === "original"} />
  {/if}
  {#if sample}
    <div class="space-y-1">
      <h3 class="flex items-baseline gap-2 text-sm font-medium">
        {m.export_plan_caption_sample()}
        {#if captionPath}
          <span class="flex min-w-0 flex-1 font-mono text-xs text-fg2"><ExportFilename path={captionPath} /></span>
        {/if}
      </h3>
      <p class="max-h-32 overflow-y-auto font-mono text-xs leading-5 wrap-anywhere whitespace-pre-wrap text-fg2 select-text" data-testid="export-plan-caption">{sample}</p>
    </div>
  {/if}
  {#if proseItem}
    <div class="space-y-1">
      <h3 class="flex items-baseline gap-2 text-sm font-medium">
        {m.export_plan_prose_sample()}
        {#if proseItem.prose_output_relative_path}
          <span class="flex min-w-0 flex-1 font-mono text-xs text-fg2"><ExportFilename path={proseItem.prose_output_relative_path} /></span>
        {/if}
      </h3>
      <p class="max-h-32 overflow-y-auto text-sm leading-5 wrap-anywhere whitespace-pre-wrap text-fg2 select-text" data-testid="export-plan-prose">{proseItem.prose_preview}</p>
    </div>
  {/if}

  <h3 class="border-t border-line pt-4 text-sm font-medium">{m.export_plan_tree()}</h3>
  <ol class="-mt-2 max-h-52 overflow-y-auto font-mono text-xs select-text" aria-label={m.export_plan_tree()} data-testid="export-plan-tree">
    {#each tree.rows as row (row.key)}
      <li class="flex h-control items-center gap-2 pr-2 {row.kind === 'folder' ? 'text-fg' : 'pl-5 text-fg2'}">
        {#if row.kind === "folder"}
          <FolderIcon class="size-3.5 flex-none text-fg3" /><span class="truncate" title={row.path}>{row.path}</span>
        {:else if row.kind === "image"}
          <ImageIcon class="size-3.5 flex-none text-fg3" />
          <ExportFilename path={row.path} source={row.source} />
          <span class="ml-auto flex-none text-fg3 tabular-nums">{size(row.size)}</span>
        {:else}
          <FileTextIcon class="size-3.5 flex-none text-fg3" /><ExportFilename path={row.path} />
        {/if}
      </li>
    {/each}
    {#if tree.more}<li class="pt-1 pl-5 text-fg3">{m.export_plan_more({ count: tree.more })}</li>{/if}
  </ol>
</section>
