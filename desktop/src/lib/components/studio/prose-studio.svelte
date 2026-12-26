<script lang="ts">
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import ChevronLeftIcon from "@lucide/svelte/icons/chevron-left";
  import ChevronRightIcon from "@lucide/svelte/icons/chevron-right";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { untrack } from "svelte";
  import { toast } from "svelte-sonner";
  import { beforeNavigate } from "$app/navigation";
  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    applyCaptionEdit, captionBatchesQuery, captionKeys, editCaption, type CaptionItem,
  } from "#lib/api/queries/captions.ts";
  import { cacheGalleryCaptionEdit, editGalleryCaption, galleryCaptionBatchesQuery } from "#lib/api/queries/gallery-studio.ts";
  import { invalidateLibrary } from "#lib/api/queries/library.ts";
  import { useCaptionFeedback } from "#lib/components/captions/batch-feedback.svelte.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Textarea } from "#lib/components/ui/textarea/index.ts";
  import { triageCursor } from "#lib/domain/studio.ts";
  import { useBindings } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import BatchHistory from "./batch-history.svelte";
  import {useWorkspace} from "../ai/workspace.svelte.ts";
  import RewriteDialog from "./rewrite-dialog.svelte";
  import ProseDialog from "./prose-dialog.svelte";
  import type { FileTarget, WriteTarget } from "./write-target.ts";
  import { canEditProse, leakagePattern, missingProse, proseEditText } from "./prose.ts";

  let {
    ownerId, fileTarget, datasetName, items, tags, terms = [], retry, error, initialAsset, locked = $bindable(false),
  }: ({ fileTarget: FileTarget; datasetName?: never } | { datasetName: string; fileTarget?: never }) & {
    ownerId: string;
    items: readonly CaptionItem[] | undefined;
    tags: readonly CaptionItem[];
    terms?: readonly string[];
    retry: () => Promise<unknown>;
    error: unknown;
    initialAsset?: string | null;
    locked?: boolean;
  } = $props();

  const target = $derived<WriteTarget>(fileTarget ?? { kind: "dataset", name: datasetName! });
  const gallery = $derived(target.kind !== "dataset");
  const workspace = useWorkspace();
  const session = untrack(()=>gallery ? undefined : workspace.textTools(ownerId));
  let rewriteOpen = $state(false);
  $effect(()=>{
    const req=workspace.request;
    if(session && req?.to==="rewrite" && req.dataset===ownerId && items && !blocked){workspace.request=null;rewriteOpen=true;}
  });
  const api = useApi();
  const client = useQueryClient();
  const history = untrack(() => gallery)
    ? createQuery(() => galleryCaptionBatchesQuery(api, ownerId, "prose"))
    : createQuery(() => captionBatchesQuery(api, ownerId, undefined, "prose"));
  const feedback = useCaptionFeedback(() => ownerId, untrack(() => gallery ? { refresh: () => invalidateLibrary(client) } : {}));
  let selected = $state(untrack(() => initialAsset ?? null));
  let hint = $state(0);
  let filter = $state<"all" | "missing" | "review">("all");
  let dialog = $state<"batch" | "import" | null>(null);
  let draft = $state<{ item: CaptionItem; text: string } | null>(null);
  let saving = $state(false);
  let failure = $state("");
  let conflict = $state(false);
  const pattern = $derived(leakagePattern(terms));
  const tagMap = $derived(new Map(tags.map((item) => [item.asset_id, item])));
  const editable = $derived((items ?? []).filter(canEditProse));
  const missing = $derived(editable.filter(missingProse));
  const review = $derived(pattern ? editable.filter((item) => item.text.search(pattern!) >= 0) : []);
  const filtered = $derived(filter === "missing" ? missing : filter === "review" ? review : items ?? []);
  const targets = $derived(filtered.filter((item) => canEditProse(item) && !missingProse(item)));
  const order = $derived(filtered.map((item) => item.asset_id));
  const index = $derived(triageCursor(order, selected, hint));
  const current = $derived(draft?.item ?? filtered[index]);
  const image = useDatasetMedia(() => gallery ? null : ownerId);
  const latest = $derived(draft ? items?.find((item) => item.asset_id === draft?.item.asset_id) : undefined);
  const changed = $derived(!!draft && (conflict || latest?.version !== draft.item.version));
  const text = $derived(draft?.text ?? current?.text ?? "");
  const matches = $derived(pattern ? [...new Set(text.match(pattern) ?? [])] : []);
  const blocked = $derived(!!draft || saving);
  $effect(() => { locked = blocked; });
  beforeNavigate(({ cancel }) => {
    if (saving || (draft && !window.confirm(m.prose_discard_confirm()))) cancel();
  });

  function move(delta: number) {
    if (blocked || !order[index + delta]) return;
    hint = index + delta;
    selected = order[hint]!;
  }

  useBindings("page", () => [
    { id: "prose.prev", keys: "arrowleft", label: m.studio_triage_prev, group: m.keys_group_tag, when: () => !blocked && index > 0, run: () => move(-1) },
    { id: "prose.next", keys: "arrowright", label: m.studio_triage_next, group: m.keys_group_tag, when: () => !blocked && !!order[index + 1], run: () => move(1) },
  ]);

  function discard() {
    draft = null;
    failure = "";
    conflict = false;
  }

  function edit(item: CaptionItem, value: string) {
    const next = proseEditText(item.text, value);
    if (next === item.text && !changed) discard();
    else draft = { item, text: next };
  }

  async function save() {
    if (saving || !draft || changed) return;
    saving = true;
    failure = "";
    const { item, text } = draft;
    const body = { text, expected_version: item.version };
    try {
      if (gallery) {
        const response = await editGalleryCaption(api, ownerId, item.asset_id, body, "prose");
        await cacheGalleryCaptionEdit(client, ownerId, response, "prose");
      } else {
        const response = await editCaption(api, ownerId, item.asset_id, body, "prose");
        await client.cancelQueries({ queryKey: captionKeys.list(ownerId, "prose") });
        applyCaptionEdit(client, ownerId, response, "prose");
        void history.refetch();
      }
      discard();
      toast.success(m.prose_saved({ name: item.name }));
    } catch (cause) {
      if (isApiError(cause) && cause.status === 409) {
        conflict = true;
        await retry();
      } else failure = apiErrorMessage(cause);
    } finally {
      saving = false;
    }
  }
</script>

<section class="flex min-h-0 min-w-0 flex-1 flex-col" aria-label={m.prose_track()} data-testid="prose-studio">
  {#if error}
    <div class="flex items-center gap-2 p-3 text-xs text-danger" role="alert">
      {apiErrorMessage(error)} <Button variant="outline" size="xs" onclick={retry}>{m.common_retry()}</Button>
    </div>
  {/if}
  {#if items || draft}
    <fieldset disabled={blocked} class="flex min-w-0 flex-none flex-wrap items-center gap-2 border-b border-line px-4 py-2">
      <legend class="sr-only">{m.prose_track()}</legend>
      <Button variant="outline" size="xs" class="aria-pressed:border-gold aria-pressed:text-gold" aria-pressed={filter === "missing"} data-testid="prose-missing"
        onclick={() => (filter = filter === "missing" ? "all" : "missing")}>{m.prose_missing({ count: missing.length })}</Button>
      {#if pattern || filter === "review"}
        <Button variant="outline" size="xs" class="aria-pressed:border-gold aria-pressed:text-gold" aria-pressed={filter === "review"} data-testid="prose-review" title={m.prose_leak_hint()}
          onclick={() => (filter = filter === "review" ? "all" : "review")}>{m.prose_review({ count: review.length })}</Button>
      {/if}
      <div class="ml-auto flex items-center gap-2">
        {#if targets.length > 0}
          <Button variant="outline" size="xs" onclick={() => (dialog = "batch")} data-testid="prose-batch">{m.prose_batch()}</Button>
        {/if}
        {#if !gallery}
          <Button variant="outline" size="xs" onclick={() => rewriteOpen=true} data-testid="rewrite-open">{m.rewrite_open()}</Button>
          <Button variant="outline" size="xs" onclick={() => (dialog = "import")} data-testid="prose-import">{m.prose_import()}</Button>
        {/if}
      </div>
    </fieldset>
    <div class="flex min-h-0 flex-1 max-lg:flex-col">
      {#if current}
        <div class="flex min-h-0 min-w-0 flex-1 flex-col bg-bg0" data-asset={current.asset_id}>
          <div class="flex min-h-0 flex-1 items-center justify-center p-4">
            <img crossorigin="anonymous" src={image(current.asset_id)} alt={current.name} class="max-h-full max-w-full object-contain" />
          </div>
          <div class="flex items-center gap-2 border-t border-line px-4 py-2 text-xs text-fg2">
            <span class="min-w-0 flex-1 truncate" title={current.name}>{current.name}</span>
            <Button variant="ghost" size="xs" aria-label={m.studio_triage_prev()} aria-keyshortcuts="ArrowLeft" title={`${m.studio_triage_prev()} · ←`}
              disabled={blocked || index <= 0} onclick={() => move(-1)}><ChevronLeftIcon /></Button>
            <span class="tabular-nums">{index + 1} / {order.length}</span>
            <Button variant="ghost" size="xs" aria-label={m.studio_triage_next()} aria-keyshortcuts="ArrowRight" title={`${m.studio_triage_next()} · →`}
              disabled={blocked || index >= order.length - 1} onclick={() => move(1)}><ChevronRightIcon /></Button>
          </div>
        </div>
      {:else}
        <p class="m-auto flex-1 p-6 text-center text-sm text-fg2" role="status">{m.studio_no_results()}</p>
      {/if}
      <aside class="flex min-h-0 min-w-0 flex-col border-l border-line bg-bg1/40 max-lg:h-[60%] lg:w-[52%]">
        <div class="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
          <p class="text-xs leading-5 text-fg2">{target.kind === "copy" ? m.studio_target_copy_undo({ extension: ".caption" }) : gallery ? m.prose_gallery_hint() : m.prose_private_hint()}</p>
          {#if current}
            {@const item = current}
            {@const tagItem = tagMap.get(item.asset_id)}
            <div class="grid gap-4 xl:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
              <div class="flex min-w-0 flex-col gap-2">
                <h3 class="text-xs font-medium">{m.prose_tags()}</h3>
                <p class="max-h-36 overflow-y-auto text-xs leading-5 wrap-anywhere whitespace-pre-wrap text-fg2 xl:max-h-80" data-testid="prose-tags">{tagItem?.text || m.studio_triage_no_tags()}</p>
              </div>
              <div class="flex min-w-0 flex-col gap-2">
                <div class="flex flex-wrap items-center justify-between gap-1 text-xs">
                  <label class="font-medium" for="prose-editor">{m.prose_label()}</label>
                  <span class="text-fg2 tabular-nums">{m.prose_count({ count: Array.from(text).length })}</span>
                </div>
                <Textarea id="prose-editor" data-testid="prose-editor" class="max-h-[42vh] min-h-40 resize-y" rows={9} value={text}
                  placeholder={m.prose_placeholder()} disabled={saving || !canEditProse(item)}
                  oninput={(event) => edit(item, event.currentTarget.value)}
                  aria-keyshortcuts={draft && !changed && !saving ? "Control+Enter Meta+Enter" : undefined}
                  onkeydown={(event) => {
                    if (!event.isComposing && event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
                      event.preventDefault();
                      void save();
                    }
                  }} />
                {#if !canEditProse(item)}<p class="text-xs text-warn">{m.prose_unavailable()}</p>{/if}
                {#if matches.length}
                  <div class="text-xs leading-5 text-fg2" data-testid="prose-warning">
                    {m.prose_leak_hint()}
                    {#each matches as match}<mark class="ml-1 bg-warn/15 text-warn">{match}</mark>{/each}
                  </div>
                {/if}
              </div>
            </div>
            {#if changed}
              <div class="flex flex-col gap-2 text-xs" role="alert">
                <p class="text-warn">{m.prose_conflict()}</p>
                {#if latest && canEditProse(latest) && latest.version !== item.version}
                  <p class="max-h-40 overflow-y-auto wrap-anywhere whitespace-pre-wrap text-fg2" data-testid="prose-latest">{latest.text || m.prose_blank()}</p>
                  <Button size="xs" variant="outline" class="self-start" onclick={() => { if (latest) { conflict = false; edit(latest, text); } }}>{m.prose_keep()}</Button>
                {:else}
                  <Button size="xs" class="self-start" variant="outline" onclick={retry}>{m.common_retry()}</Button>
                {/if}
              </div>
            {/if}
            {#if failure}<p class="text-xs text-danger" role="alert">{failure}</p>{/if}
            <div class="flex items-center justify-end gap-2">
              {#if draft}<Button size="sm" variant="ghost" disabled={saving} onclick={discard}>{m.prose_discard()}</Button>{/if}
              <Button size="sm" variant="primary" data-testid="prose-save" disabled={!draft || saving || changed} onclick={save}>{gallery ? m.prose_write_file() : m.common_save()}</Button>
            </div>
          {/if}
        </div>
        {#if history.isError}
          <p class="px-4 text-xs text-danger" role="alert">{m.studio_gallery_history_failed({ reason: apiErrorMessage(history.error) })}</p>
          <Button variant="ghost" size="sm" onclick={() => history.refetch()}>{m.common_retry()}</Button>
        {:else}
          <BatchHistory batches={history.data} label={gallery ? m.prose_gallery_history() : m.prose_history()} locked={blocked} onundo={feedback.undo} />
        {/if}
      </aside>
    </div>
  {:else if !error}
    <p class="p-4 text-xs text-fg2" role="status">{m.studio_loading()}</p>
  {/if}
</section>

{#if dialog}
  <ProseDialog {ownerId} {target} items={dialog === "import" ? items ?? [] : targets}
    importing={dialog === "import"} onclose={() => (dialog = null)}
    onwritten={(result) => feedback.written(result, m.prose_written({ count: result.stats.written }))} />
{/if}

{#if rewriteOpen && session && items}
  <RewriteDialog datasetName={target.name} {session} {items} {filtered} {current} {pattern} onclose={()=>rewriteOpen=false}
    onwritten={(result)=>feedback.written(result,m.prose_written({count:result.stats.written}))}/>
{/if}
