<script lang="ts">
  import Brush from "@lucide/svelte/icons/brush";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import BookOpenIcon from "@lucide/svelte/icons/book-open";
  import DownloadIcon from "@lucide/svelte/icons/download";
  import EllipsisIcon from "@lucide/svelte/icons/ellipsis";
  import PencilIcon from "@lucide/svelte/icons/pencil";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import { useQueryClient } from "@tanstack/svelte-query";
  import type { Snippet } from "svelte";
  import { toast } from "svelte-sonner";

  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { datasetKeys, deleteDataset, updateDataset, type DatasetDetail } from "#lib/api/queries/datasets.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import * as DropdownMenu from "#lib/components/ui/dropdown-menu/index.ts";
  import type { BasePriorTier } from "#lib/domain/knowledge-types.ts";
  import {
    bindEntityToTrainingBrief,
    effectivePriorTier,
    primaryTargetEntity,
    storedTrainingBrief,
    withTrainingBrief,
    type AnnotationTarget,
    type BindableEntityInput,
  } from "#lib/domain/training-brief.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";

  import type { DatasetContext, DatasetFormValues } from "./context.ts";
  import DatasetDialog from "./dataset-dialog.svelte";
  import TrainingBriefDialog from "./training-brief-dialog.svelte";

  // 名称和可编辑的训练信息共用首行；阶段轨道放在 children。
  let { dataset, showExport, children }: { dataset: DatasetContext; showExport: boolean; children?: Snippet } = $props();

  const api = useApi();
  const workspace = useWorkspace();
  const keymap = useKeymap();
  const inspectionKey = formatChord("mod+i", keymap.isMac).join("+");
  const client = useQueryClient();

  let menuOpen = $state(false);
  let editOpen = $state(false);
  let editFocus = $state<"name" | "trigger">("name");
  let briefOpen = $state(false);
  let deleteOpen = $state(false);
  let deleting = $state(false);

  const storedBrief = $derived(storedTrainingBrief(dataset.detail?.config));
  const primaryEntity = $derived(
    storedBrief
      ? primaryTargetEntity(
          storedBrief,
          dataset.kind === "style" ? "artist" : dataset.kind === "concept" ? "concept" : "character",
        ) ?? primaryTargetEntity(storedBrief)
      : null,
  );
  const priorTier = $derived<BasePriorTier>(storedBrief ? effectivePriorTier(storedBrief) : "unlisted");

  const ANNOTATION_LABEL: Record<AnnotationTarget, () => string> = {
    tags: m.brief_annotation_tags,
    prose: m.brief_annotation_prose,
    both: m.brief_annotation_both,
  };

  const PRIOR_TIER_SHORT: Record<BasePriorTier, () => string> = {
    strong: m.knowledge_prior_strong,
    moderate: m.knowledge_prior_moderate,
    sparse: m.knowledge_prior_sparse,
    unlisted: m.knowledge_prior_unlisted,
  };

  const briefBadge = $derived.by(() => {
    if (!storedBrief) return null;
    const targetLabel = ANNOTATION_LABEL[storedBrief.annotationTarget]();
    if (storedBrief.unlistedOc) return targetLabel;
    if (storedBrief.targetEntities.length > 0 && priorTier !== "unlisted") {
      return `${targetLabel} ${PRIOR_TIER_SHORT[priorTier]()}`;
    }
    return targetLabel;
  });

  const briefTone = $derived.by(() => {
    if (storedBrief?.unlistedOc || priorTier === "moderate") return "text-info";
    if (priorTier === "strong") return "text-ok";
    if (priorTier === "sparse") return "text-warn";
    return "text-fg3";
  });

  const KIND_LABELS = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  } as const;

  function edit(field: "name" | "trigger") {
    editFocus = field;
    editOpen = true;
  }

  async function save(values: DatasetFormValues & { readonly boundEntity?: BindableEntityInput | null }) {
    const nextConfig = values.boundEntity
      ? withTrainingBrief(
          dataset.detail?.config,
          bindEntityToTrainingBrief(storedBrief, values.kind, values.boundEntity),
        )
      : undefined;
    const updated = await updateDataset(api, dataset.id, {
      name: values.name,
      kind: values.kind,
      trigger_word: values.triggerWord,
      ...(nextConfig ? { config: nextConfig, expected_config: dataset.detail?.config ?? {} } : {}),
    });
    client.setQueryData<DatasetDetail>(datasetKeys.detail(dataset.id), updated);
    void client.invalidateQueries({ queryKey: datasetKeys.list() });
  }

  async function remove() {
    deleting = true;
    try {
      await deleteDataset(api, dataset.id);
      client.removeQueries({ queryKey: datasetKeys.dataset(dataset.id) });
      void client.invalidateQueries({ queryKey: datasetKeys.list() });
      deleteOpen = false;
      toast.success(m.dataset_deleted({ name: dataset.name }));
      await goto("#/");
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      deleting = false;
    }
  }

  useOverlay(() => menuOpen, { id: "dataset-menu" });
  useOverlay(() => deleteOpen, { id: "dataset-delete" });
</script>

<header class="@container flex shrink-0 flex-col border-b border-line bg-bg1" data-testid="dataset-header">
  <div class="flex h-[calc(var(--control)+16px)] items-center gap-3 border-b border-line px-4 @min-[900px]:px-7">
    <h1 class="max-w-[44%] truncate text-[16px] leading-6 font-semibold text-fg" title={dataset.name}>{dataset.name}</h1>
    {#if dataset.detail}
      <div class="flex min-w-40 items-center gap-1 text-xs text-fg2 @min-[660px]:min-w-60">
        {#if dataset.kind}
          <span class="mr-1 shrink-0 border-l border-line2 pl-3 text-fg3 @max-[660px]:sr-only" data-testid="dataset-kind">
            {KIND_LABELS[dataset.kind]()}
          </span>
        {/if}
        <button
          type="button"
          class="flex h-control min-w-16 max-w-[220px] items-center gap-1.5 rounded-sm px-2 font-mono transition-colors hover:bg-bg3 hover:text-fg active:bg-bg4"
          title={dataset.triggerWord ? `${m.dataset_trigger_edit()} · ${dataset.triggerWord}` : m.dataset_trigger_edit()}
          data-testid="dataset-trigger"
          onclick={() => edit("trigger")}
        >
          <PencilIcon class="size-3 shrink-0 text-fg3" aria-hidden="true" />
          <span class="truncate">{dataset.triggerWord || m.dataset_trigger_empty()}</span>
        </button>
        <button
          type="button"
          class="flex h-control min-w-20 max-w-[320px] items-center gap-2 rounded-sm px-2 transition-colors hover:bg-bg3 hover:text-fg active:bg-bg4"
          title={m.brief_annotation_edit()}
          data-testid="dataset-brief"
          onclick={() => (briefOpen = true)}
        >
          <BookOpenIcon class="size-3.5 shrink-0 text-fg3" aria-hidden="true" />
          {#if storedBrief}
            <span class="truncate text-fg">
              {#if storedBrief.unlistedOc}
                {m.brief_capsule_oc()}
              {:else if primaryEntity}
                {primaryEntity.displayName}
                {#if storedBrief.targetEntities.length > 1}
                  <span class="text-fg3"> {m.brief_capsule_more({ count: storedBrief.targetEntities.length - 1 })}</span>
                {/if}
              {:else}
                {m.brief_dialog_title()}
              {/if}
            </span>
            {#if briefBadge}
              <span class="max-w-[55%] shrink-0 truncate text-2xs @max-[900px]:sr-only {briefTone}">
                {briefBadge}
              </span>
            {/if}
          {:else}
            <span class="truncate text-fg2">{m.brief_capsule_unset()}</span>
          {/if}
        </button>
      </div>
      <div class="ml-auto flex shrink-0 items-center gap-1">
        <Button
          variant="ghost"
          class="px-2 text-xs"
          data-nav="inspection"
          aria-haspopup="dialog"
          aria-expanded={workspace.open}
          aria-keyshortcuts={keymap.isMac ? "Meta+i" : "Control+i"}
          title={`${m.ai_diagnostics()} (${inspectionKey})`}
          onkeydown={(event: KeyboardEvent) => {
            if (event.key === "Enter" || event.key === " ") event.stopPropagation();
          }}
          onclick={() => workspace.toggle()}
        >
          {m.ai_diagnostics()}
          <kbd class="font-mono text-2xs text-fg3 @max-[680px]:hidden" aria-hidden="true">{inspectionKey}</kbd>
        </Button>
        {#if showExport}
          <Button variant="ghost" class="px-2 text-xs" title={m.dataset_export_direct()} href={resolve("/datasets/[id]/export", { id: dataset.id })} data-testid="dataset-export-direct">
            <DownloadIcon /><span class="@max-[900px]:sr-only">{m.dataset_export_direct()}</span>
          </Button>
        {/if}
        <Button variant="outline" class="px-2 text-xs" title={m.ai_studio()} data-testid="dataset-editor" onclick={() => workspace.edit({ dataset_id: dataset.id, name: dataset.name })}>
          <Brush /><span class="@max-[900px]:sr-only">{m.ai_studio()}</span>
        </Button>
        <DropdownMenu.Root bind:open={menuOpen}>
          <DropdownMenu.Trigger>
            {#snippet child({ props })}
              <Button variant="ghost" size="icon" aria-label={m.dataset_menu()} {...props}><EllipsisIcon /></Button>
            {/snippet}
          </DropdownMenu.Trigger>
          <DropdownMenu.Content align="end" class="min-w-40">
            <DropdownMenu.Item onSelect={() => edit("name")}><PencilIcon />{m.dataset_edit()}</DropdownMenu.Item>
            <DropdownMenu.Separator />
            <DropdownMenu.Item class="text-danger" onSelect={() => (deleteOpen = true)}>
              <Trash2Icon />{m.dataset_delete()}
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Root>
      </div>
    {/if}
  </div>
  {@render children?.()}
</header>

<DatasetDialog
  bind:open={editOpen}
  mode="edit"
  focusField={editFocus}
  initial={{ name: dataset.name, kind: dataset.kind, triggerWord: dataset.triggerWord }}
  onsubmit={save}
/>

<TrainingBriefDialog bind:open={briefOpen} {dataset} />

<Dialog.Root bind:open={deleteOpen}>
  <Dialog.Content data-testid="dataset-delete-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.dataset_delete_title({ name: dataset.name })}</Dialog.Title>
      <Dialog.Description>{m.dataset_delete_hint()}</Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}<Button variant="ghost" {...props}>{m.common_cancel()}</Button>{/snippet}
      </Dialog.Close>
      <Button variant="destructive" disabled={deleting} onclick={remove}>{m.dataset_delete_confirm()}</Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
