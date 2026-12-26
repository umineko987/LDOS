<script lang="ts">
  import CheckCircle2Icon from "@lucide/svelte/icons/check-circle-2";
  import ClipboardCheckIcon from "@lucide/svelte/icons/clipboard-check";
  import CopyIcon from "@lucide/svelte/icons/copy";
  import FolderOpenIcon from "@lucide/svelte/icons/folder-open";
  import { toast } from "svelte-sonner";

  import type { Job } from "#lib/api/queries/jobs.ts";
  import { isActiveExport, type DatasetExport, type ExportStatus } from "#lib/api/queries/exports.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Progress } from "#lib/components/ui/progress/index.ts";
  import { formatTimestamp } from "#lib/domain/elapsed.ts";
  import { exportProgress } from "#lib/domain/export-plan.ts";
  import { formatBytes } from "#lib/domain/models.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  let {
    record,
    job,
    prominent = false,
    primary = false,
    counts = null,
    canReveal,
    reviewHref = null,
    busy,
    oncancel,
    onresume,
    onreveal,
    onanother,
  }: {
    record: DatasetExport;
    job?: Job | null;
    prominent?: boolean;
    primary?: boolean;
    counts?: { captions: number; prose: number } | null;
    canReveal: boolean;
    reviewHref?: string | null;
    busy: boolean;
    oncancel: (record: DatasetExport) => void;
    onresume: (record: DatasetExport) => void;
    onreveal: (record: DatasetExport) => void;
    onanother?: () => void;
  } = $props();

  async function copyPath() {
    try {
      await navigator.clipboard.writeText(record.output_path);
      toast(m.export_path_copied());
    } catch {
      toast.error(m.export_copy_failed());
    }
  }

  const STATUS: Record<ExportStatus, () => string> = {
    queued: m.export_status_queued,
    running: m.export_status_running,
    succeeded: m.export_status_succeeded,
    failed: m.export_status_failed,
    cancelled: m.export_status_cancelled,
    interrupted: m.export_status_interrupted,
  };
  const ERRORS: Readonly<Record<string, () => string>> = {
    copy_io_error: m.export_error_copy_io,
    export_interrupted: m.export_error_interrupted,
    export_target_exists: m.export_error_target_exists,
    internal_error: m.export_error_internal,
    target_not_writable: m.export_error_not_writable,
  };

  const active = $derived(isActiveExport(record.status));
  const done = $derived(record.status === "succeeded");
  const progress = $derived(exportProgress(record, job));
  const reason = $derived(
    record.error_code ? (Object.hasOwn(ERRORS, record.error_code) ? ERRORS[record.error_code]!() : record.error_code) : "",
  );
  const tone = $derived(record.status === "failed" ? "text-danger" : record.status === "interrupted" ? "text-warn" : active ? "text-info" : "text-fg2");
  const size = (bytes: number) => formatBytes(bytes, i18n.current) ?? "";
  const secondary = $derived(prominent ? "outline" : "ghost");
  const actionSize = $derived(prominent ? "default" : "sm");
</script>

<article
  class={cn("flex min-w-0 flex-col", prominent ? "gap-3" : "gap-1 py-3")}
  data-testid={prominent ? "export-current" : "export-record"}
  data-status={record.status}
  data-export={record.export_id}
>
  <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
    <div class="flex min-w-0 items-center gap-2" aria-live={prominent ? "polite" : undefined}>
      {#if done && prominent}<CheckCircle2Icon class="size-5 shrink-0 text-ok" />{/if}
      <span class={cn(prominent ? "text-base font-semibold" : "text-xs font-medium", done && prominent ? "text-fg" : tone)} data-testid="export-status">
        {STATUS[record.status]()}
      </span>
      {#if !prominent}<span class="truncate font-mono text-xs text-fg" title={record.folder_name}>{record.folder_name}</span>{/if}
    </div>
    <span class="ml-auto text-2xs text-fg3 tabular-nums">{formatTimestamp(record.finished_at ?? record.created_at, i18n.current)}</span>
    {#if active}
      <Button variant="outline" size={actionSize} disabled={busy} onclick={() => oncancel(record)} data-testid="export-cancel">{m.export_cancel()}</Button>
    {/if}
  </div>

  <p class={cn("font-mono select-text", prominent ? "text-base wrap-anywhere text-fg" : "truncate text-xs text-fg2")} title={record.output_path} data-testid="export-output">{record.output_path}</p>

  {#if done}
    <div class="flex flex-wrap items-baseline gap-x-4 gap-y-1 text-xs text-fg2 tabular-nums" data-testid="export-result-stats">
      <span class={prominent ? "text-sm font-medium text-fg" : ""}>
        {m.export_done_stats({ count: record.total_items, size: size(record.total_bytes) })}
      </span>
      {#if !record.options.include_captions}
        <span>{m.export_mode_images()}</span>
      {:else if counts}
        <span>{m.export_result_txt({ count: counts.captions, size: size(record.txt_bytes) })}</span>
        {#if counts.prose}<span>{m.export_plan_prose_stats({ count: counts.prose, size: size(record.prose_bytes ?? 0) })}</span>{/if}
      {:else}
        <!-- Jobs store byte totals, not the number of non-empty sidecars. -->
        <span>.txt · {size(record.txt_bytes)}</span>
        {#if record.prose_bytes}<span>.caption · {size(record.prose_bytes)}</span>{/if}
      {/if}
      {#if record.metadata_bytes}<span>metadata.jsonl · {size(record.metadata_bytes)}</span>{/if}
    </div>
    {#if record.gallery_warning}
      <p class="text-xs text-warn" role="status" data-testid="export-gallery-warning">
        {record.gallery_warning === "gallery_scan_failed" ? m.export_gallery_scan_warning() : m.export_gallery_registration_warning()}
      </p>
    {/if}
    <div class="flex flex-wrap items-center gap-2">
      {#if canReveal}
        <Button variant={primary ? "primary" : secondary} size={actionSize} onclick={() => onreveal(record)} data-testid="export-reveal">
          <FolderOpenIcon />{m.export_reveal()}
        </Button>
      {/if}
      {#if reviewHref}
        <Button variant={primary && !canReveal ? "primary" : secondary} size={actionSize} href={reviewHref} data-testid="export-review-copy">
          <ClipboardCheckIcon />{m.export_review_copy()}
        </Button>
      {/if}
      <Button variant={primary && !canReveal && !reviewHref ? "primary" : "ghost"} size={actionSize} onclick={copyPath} data-testid="export-copy-path">
        <CopyIcon />{m.export_copy_path()}
      </Button>
      {#if onanother}
        <Button class="ml-auto" variant="outline" onclick={onanother} data-testid="export-another">{m.export_another()}</Button>
      {/if}
    </div>
    {#if prominent}<p class="text-xs leading-5 text-fg2">{m.export_receipt_scope()}</p>{/if}
  {:else}
    {#if active || prominent}
      <div class="flex items-center gap-3">
        {#if progress.fraction !== null}
          <Progress class="min-w-0 flex-1" value={Math.round(progress.fraction * 100)} max={100} aria-label={m.export_status_running()} data-testid="export-progress" />
        {/if}
        <span class="text-sm text-fg2 tabular-nums" data-testid="export-progress-count">
          {m.export_progress({ done: progress.done, total: progress.total })}
        </span>
      </div>
    {/if}
    {#if reason}<p class={cn("text-xs wrap-anywhere", tone)} data-testid="export-error">{reason}</p>{/if}
    {#if record.resumable}
      <div class="flex flex-wrap items-center gap-2">
        <p class="mr-auto text-xs text-fg2">{m.export_resume_hint()}</p>
        <Button variant="ghost" size={actionSize} disabled={busy} onclick={() => oncancel(record)}>{m.export_discard()}</Button>
        <Button variant={primary ? "primary" : "outline"} size={actionSize} disabled={busy} onclick={() => onresume(record)} data-testid="export-resume">
          {m.export_resume()}
        </Button>
      </div>
    {/if}
  {/if}
</article>
