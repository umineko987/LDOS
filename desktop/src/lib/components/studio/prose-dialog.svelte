<script lang="ts">
  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    importProse, proseOps, type CaptionBatchResult, type CaptionItem, type ProseImportRequest,
    type ProseImportResult, type ProseOpsRequest,
  } from "#lib/api/queries/captions.ts";
  import { galleryProseOps } from "#lib/api/queries/gallery-studio.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Textarea } from "#lib/components/ui/textarea/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { usePlatform } from "#lib/platform/context.ts";
  import ProseDiff from "./prose-diff.svelte";
  import WriteScope from "./write-scope.svelte";
  import { writeAction, type WriteTarget } from "./write-target.ts";

  let { ownerId, target, importing, items, onclose, onwritten }: {
    ownerId: string;
    target: WriteTarget;
    importing: boolean;
    items: readonly CaptionItem[];
    onclose: () => void;
    onwritten: (result: CaptionBatchResult) => Promise<void>;
  } = $props();

  const gallery = $derived(target.kind !== "dataset");
  const api = useApi();
  const platform = usePlatform();
  let format = $state<ProseImportRequest["format"]>("caption");
  let path = $state("");
  let includeLayout = $state(false);
  let action = $state<ProseOpsRequest["action"]>("replace");
  let find = $state("");
  let replacement = $state("");
  let busy = $state(false);
  let error = $state("");
  let preview = $state.raw<{
    result: CaptionBatchResult;
    imported?: ProseImportResult;
    apply: () => Promise<CaptionBatchResult>;
  } | null>(null);
  const changes = $derived(preview ? preview.result.stats.new + preview.result.stats.changed : 0);
  const names = $derived(new Map(items.map((item) => [item.asset_id, item.name])));
  const valid = $derived(importing ? Boolean(path.trim()) : items.length > 0 && (action === "cleanup" || find.length > 0));
  useOverlay(() => true, { id: "prose-dialog" });

  async function browse() {
    try {
      path = (await platform.selectDirectory("gallery_import")) ?? path;
    } catch (cause) {
      error = apiErrorMessage(cause);
    }
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (busy || (!preview && !valid)) return;
    busy = true;
    error = "";
    try {
      if (preview) {
        if (!changes) return;
        const result = await preview.apply();
        await onwritten(result);
        onclose();
      } else if (importing) {
        const trimmedPath = path.trim();
        const request = { path: trimmedPath, format, include_layout: format === "jsonl" && includeLayout };
        const imported = await importProse(api, ownerId, { ...request, dry_run: true });
        preview = {
          result: imported, imported,
          apply: () => importProse(api, ownerId, { ...request, dry_run: false, preview_token: imported.preview_token }),
        };
      } else {
        // Keep exactly the same directory scope, texts and versions between preview and write.
        const request = {
          action, ...(action === "replace" ? { find, replacement } : {}),
          asset_ids: items.map((item) => item.asset_id),
          expected_versions: Object.fromEntries(items.map((item) => [item.asset_id, item.version])),
        };
        const run = (dry_run: boolean) => (gallery ? galleryProseOps : proseOps)(api, ownerId, { ...request, dry_run });
        preview = { result: await run(true), apply: () => run(false) };
      }
    } catch (cause) {
      error = apiErrorMessage(cause);
      preview = null;
    } finally {
      busy = false;
    }
  }
</script>

<Dialog.Root open onOpenChange={(open) => { if (!open && !busy) onclose(); }}>
  <Dialog.Content class="top-[6vh] max-h-[88vh] grid-cols-1 gap-3 overflow-y-auto bg-bg1 p-5 sm:max-w-[640px]" data-testid="prose-dialog" showCloseButton={!busy}
    escapeKeydownBehavior={busy ? "ignore" : "close"} interactOutsideBehavior={busy ? "ignore" : "close"}>
    <Dialog.Header>
      <Dialog.Title>{importing ? m.prose_import() : m.prose_batch()}</Dialog.Title>
      <Dialog.Description class="text-xs text-fg2">{importing ? m.prose_import_hint() : m.studio_op_hint()}</Dialog.Description>
    </Dialog.Header>
    <WriteScope {target} extension=".caption" />
    <form class="flex min-w-0 flex-col gap-4 text-sm" onsubmit={submit}>
      <fieldset class="flex min-w-0 flex-col items-start gap-3" disabled={busy || !!preview}>
        {#if importing}
          <Segmented label={m.prose_format()} size="sm" options={[
            { value: "caption" as const, label: ".caption" }, { value: "txt" as const, label: ".txt" },
            { value: "jsonl" as const, label: "LabelFlow .jsonl" },
          ]} value={format} onchange={(value) => { format = value; path = ""; }} />
          <div class="flex w-full items-end gap-2">
            <label class="flex min-w-0 flex-1 flex-col gap-1 text-xs">
              {format === "jsonl" ? m.prose_file() : m.prose_directory()}
              <Input bind:value={path} data-testid="prose-path" />
            </label>
            {#if format !== "jsonl" && platform.capabilities.selectDirectory}
              <Button type="button" variant="outline" onclick={browse}>{m.prose_browse()}</Button>
            {/if}
          </div>
          {#if format === "jsonl"}
            <label class="flex items-center gap-2 text-xs"><input type="checkbox" bind:checked={includeLayout} />{m.prose_layout()}</label>
          {/if}
        {:else}
          <Segmented label={m.prose_batch()} size="sm" options={[
            { value: "replace" as const, label: m.prose_replace() }, { value: "cleanup" as const, label: m.prose_cleanup() },
          ]} value={action} onchange={(value) => (action = value)} />
          {#if action === "replace"}
            <div class="grid w-full grid-cols-2 gap-3 text-xs">
              <label class="flex flex-col gap-1">{m.prose_find()}<Textarea rows={2} bind:value={find} data-testid="prose-find" /></label>
              <label class="flex flex-col gap-1">{m.prose_replacement()}<Textarea rows={2} bind:value={replacement} data-testid="prose-replacement" /></label>
            </div>
          {:else}
            <p class="text-xs text-fg2">{m.prose_cleanup_hint()}</p>
          {/if}
          <p class="text-xs text-fg2">{m.prose_scope({ count: items.length })}</p>
        {/if}
      </fieldset>
      {#if preview}
        {@const stats = preview.result.stats}
        <div role="status" data-testid="prose-stats">
          <p>{m.studio_op_stats({ changed: changes, total: stats.total })}</p>
          {#if preview.imported}
            <p class="text-xs text-fg2">{m.prose_import_stats({ unmatched: preview.imported.unmatched_count, ambiguous: preview.imported.ambiguous_count, layout: preview.imported.layout_skipped, tags: preview.imported.tags_skipped })}</p>
          {/if}
          {#if stats.skipped || stats.failed || stats.conflicts}
            <p class="text-xs text-warn">{m.prose_skipped({ skipped: stats.skipped, failed: stats.failed, conflicts: stats.conflicts })}</p>
          {/if}
        </div>
        {#if preview.result.samples.length}
          <ul class="max-h-[32vh] overflow-y-auto border-y border-line" data-testid="prose-samples">
            {#each preview.result.samples as sample (sample.asset_id)}
              <li class="flex min-w-0 flex-col gap-1 border-b border-line py-2 last:border-0">
                <span class="truncate text-xs font-medium">{names.get(sample.asset_id) ?? sample.asset_id}</span>
                <ProseDiff {sample} />
              </li>
            {/each}
          </ul>
        {/if}
      {/if}
      {#if error}<p class="text-xs text-danger" role="alert">{error}</p>{/if}
      <Dialog.Footer>
        <Button type="button" variant="ghost" disabled={busy} onclick={onclose}>{m.common_cancel()}</Button>
        {#if preview}
          <Button type="button" variant="outline" disabled={busy} onclick={() => (preview = null)}>{m.prose_revise()}</Button>
        {/if}
        <Button type="submit" variant={gallery && preview ? "destructive" : "primary"}
          disabled={busy || (preview ? !changes || (importing && !preview.imported?.preview_token) : !valid)} data-testid="prose-submit">
          {preview ? writeAction(target, changes, ".caption") : m.prose_preview()}
        </Button>
      </Dialog.Footer>
    </form>
  </Dialog.Content>
</Dialog.Root>
