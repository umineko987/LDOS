<script lang="ts">
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { ApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { libraryAnnotationQuery, libraryAssetQuery, libraryKeys, saveAnnotation, type LibraryAnnotation } from "#lib/api/queries/library.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Kbd, KbdGroup } from "#lib/components/ui/kbd/index.ts";
  import { Textarea } from "#lib/components/ui/textarea/index.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";
  import AssetProvenance from "./asset-provenance.svelte";

  // 查看器右侧的同名 TXT：读出来可以直接改，Mod+Enter 或「保存」写回（带版本检查，别处改过时提示并重读）。
  let { assetId }: { assetId: string } = $props();

  const api = useApi();
  const client = useQueryClient();
  const keymap = useKeymap();

  const annotation = createQuery(() => libraryAnnotationQuery(api, assetId));
  const asset = createQuery(() => libraryAssetQuery(api, assetId));
  // null 表示没有本地编辑，直接显示当前磁盘基线。换图时父级按 assetId 重建面板。
  let edit = $state<string | null>(null);
  let saving = $state(false);
  let conflict = $state(false);
  let error = $state<string | null>(null);

  type TxtState = LibraryAnnotation["txt_state"];
  const READ_ONLY: ReadonlySet<TxtState> = new Set(["invalid_encoding", "pair_conflict", "io_error"]);
  const STATES: Partial<Record<TxtState, () => string>> = {
    missing: m.library_txt_missing,
    blank: m.library_txt_blank,
    invalid_encoding: m.library_txt_invalid_encoding,
    pair_conflict: m.library_txt_pair_conflict,
    io_error: m.library_txt_io_error,
  };

  const base = $derived(annotation.data);
  const diskContent = $derived(base?.content ?? "");
  const draft = $derived(edit ?? diskContent);
  const readOnly = $derived(base ? READ_ONLY.has(base.txt_state) : true);
  const dirty = $derived(base !== undefined && draft !== diskContent);
  const awaitingDisk = $derived(conflict && (annotation.isFetching || annotation.isError));
  const canSave = $derived(dirty && !readOnly && !saving && !awaitingDisk);

  function changeDraft(value: string) {
    edit = value === diskContent && !saving ? null : value;
  }

  async function save() {
    if (!base || !canSave) return;
    const submitted = draft;
    saving = true;
    error = null;
    try {
      const next = await saveAnnotation(api, assetId, {
        content: submitted,
        expected_disk_version: base.disk_version,
        expected_txt_version: base.txt_version,
      });
      if (draft === submitted) edit = null;
      client.setQueryData(libraryKeys.annotation(assetId), next);
      conflict = false;
      toast.success(m.library_txt_saved());
    } catch (failure) {
      if (failure instanceof ApiError && failure.status === 409) {
        conflict = true;
        await annotation.refetch();
      } else {
        error = apiErrorMessage(failure);
      }
    } finally {
      saving = false;
    }
  }
</script>

<section class="flex flex-col gap-2 p-4" data-testid="library-annotation" aria-labelledby="library-annotation-title">
  <h2 id="library-annotation-title" class="text-xs font-medium text-fg2">{m.library_txt_title()}</h2>
  {#if annotation.isPending}
    <p class="text-xs text-fg3" role="status">{m.library_loading()}</p>
  {:else if base}
    {#if STATES[base.txt_state]}<p class="text-2xs text-fg3" data-txt-state={base.txt_state}>{STATES[base.txt_state]!()}</p>{/if}
    <Textarea
      bind:value={() => draft, changeDraft}
      class="min-h-40 font-mono text-xs"
      aria-label={m.library_txt_title()}
      disabled={readOnly}
      spellcheck="false"
      onkeydown={(event) => {
        if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
          event.preventDefault();
          void save();
        }
      }}
    />
    {#if conflict}
      <p class="text-xs text-danger" role="alert">{m.library_txt_conflict()}</p>
      {#if !awaitingDisk}
        <details class="text-xs text-fg2">
          <summary>{m.library_txt_disk_content()}</summary>
          <pre class="mt-1 whitespace-pre-wrap break-words">{diskContent}</pre>
        </details>
      {/if}
    {/if}
    {#if annotation.isError}
      <p class="flex items-center gap-2 text-xs text-danger" role="alert">
        {apiErrorMessage(annotation.error)}
        <Button variant="ghost" size="xs" disabled={annotation.isFetching} onclick={() => annotation.refetch()}>{m.common_retry()}</Button>
      </p>
    {/if}
    {#if error}<p class="text-xs text-danger" role="alert">{error}</p>{/if}
    <div class="flex items-center gap-2">
      <Button variant="outline" size="sm" onclick={save} disabled={!canSave} data-testid="library-annotation-save">
        {m.library_txt_save()} <KbdGroup>{#each formatChord("mod+enter", keymap.isMac) as part}<Kbd>{part}</Kbd>{/each}</KbdGroup>
      </Button>
      {#if dirty}
        <Button variant="ghost" size="sm" disabled={awaitingDisk} onclick={() => {
          changeDraft(diskContent);
          conflict = false;
        }}>{m.library_txt_revert()}</Button>
      {/if}
    </div>
  {:else if annotation.isError}
    <p class="text-xs text-danger" role="alert">{apiErrorMessage(annotation.error)}</p>
  {/if}
</section>

<AssetProvenance provenance={asset.data?.provenance} />
