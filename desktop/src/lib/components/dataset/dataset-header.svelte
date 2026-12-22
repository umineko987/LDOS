<script lang="ts">
  import MessageSquare from "@lucide/svelte/icons/message-square-text";
  import Brush from "@lucide/svelte/icons/brush";
  import { useAssistant } from "#lib/components/ai/state.svelte.ts";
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
  import { m } from "#lib/paraglide/messages.js";

  import type { DatasetContext, DatasetFormValues } from "./context.ts";
  import DatasetDialog from "./dataset-dialog.svelte";
  import TrainingBriefDialog from "./training-brief-dialog.svelte";

  // 数据集标题栏：名称 · 类型 · 触发词 · 训练简报胶囊（点击编辑），右侧菜单里是编辑和删除。阶段轨道放在 children。
  let { dataset, showExport, children }: { dataset: DatasetContext; showExport: boolean; children?: Snippet } = $props();

  const api = useApi();
  const assistant = useAssistant();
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
    if (!storedBrief) return "border-line2 bg-bg2 text-fg3";
    if (storedBrief.unlistedOc) return "border-info/35 bg-info-12 text-info";
    if (priorTier === "strong") return "border-ok/35 bg-ok-12 text-ok";
    if (priorTier === "moderate") return "border-info/35 bg-info-12 text-info";
    if (priorTier === "sparse") return "border-warn/35 bg-warn-12 text-warn";
    return "border-line2 bg-bg2 text-fg2";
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
      ...(nextConfig ? { config: nextConfig } : {}),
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

<header class="flex flex-col border-b border-line bg-bg1/55 px-7 pt-3" data-testid="dataset-header">
  <div class="flex min-h-control items-center gap-2.5">
    <h1 class="truncate text-[17px] font-semibold tracking-[-0.01em] text-fg">{dataset.name}</h1>
    {#if dataset.detail}
      <span class="flex min-w-0 items-center gap-2 text-xs text-fg3">
        {#if dataset.kind}
          <span
            class="flex-none rounded-full border border-line2 bg-bg2 px-2 py-px text-2xs font-medium text-fg2"
            data-testid="dataset-kind"
          >
            {KIND_LABELS[dataset.kind]()}
          </span>
        {/if}
        <button
          type="button"
          class="max-w-[220px] truncate rounded-md border border-line2/80 bg-bg2/70 px-2 py-0.5 font-mono text-2xs text-fg2 transition-colors hover:border-line3 hover:bg-bg3 hover:text-fg"
          title={m.dataset_trigger_edit()}
          data-testid="dataset-trigger"
          onclick={() => edit("trigger")}
        >
          {dataset.triggerWord || m.dataset_trigger_empty()}
        </button>
        <button
          type="button"
          class="flex max-w-[300px] items-center gap-1.5 rounded-full border border-line2/80 bg-bg2/70 px-2.5 py-0.5 text-2xs text-fg2 transition-colors hover:border-line3 hover:bg-bg3 hover:text-fg"
          title={m.brief_annotation_edit()}
          data-testid="dataset-brief"
          onclick={() => (briefOpen = true)}
        >
          <BookOpenIcon class="size-3 shrink-0 text-fg3" aria-hidden="true" />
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
              <span class="shrink-0 rounded-full border px-1.5 py-0 text-[10px] leading-4 font-medium {briefTone}">
                {briefBadge}
              </span>
            {/if}
          {:else}
            <span class="truncate text-fg2">{m.brief_capsule_unset()}</span>
          {/if}
        </button>
      </span>
      <div class="ml-auto flex items-center gap-2">
        {#if showExport}
          <Button variant="outline" size="sm" href={resolve("/datasets/[id]/export", { id: dataset.id })} data-testid="dataset-export-direct">
            <DownloadIcon data-icon="inline-start" />{m.dataset_export_direct()}
          </Button>
        {/if}
        <Button variant="ghost" size="icon-sm" title={m.ai_open()} aria-label={m.ai_open()} data-testid="dataset-assistant"
          onclick={() => assistant.handoff({ ...assistant.route, ...assistant.workspace, dataset_id: dataset.id, name: dataset.name })}>
          <MessageSquare />
        </Button>
        <Button variant="outline" size="sm" disabled={assistant.workspace?.unavailable || (assistant.workspace?.asset_ids?.length ?? 0) > 5000} data-testid="dataset-editor" onclick={() => assistant.handoff({ ...assistant.route, ...assistant.workspace, dataset_id: dataset.id, name: dataset.name }, "edit")}>
          <Brush />{m.ai_studio()}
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
