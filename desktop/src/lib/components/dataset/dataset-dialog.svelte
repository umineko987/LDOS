<script lang="ts">
  import SearchIcon from "@lucide/svelte/icons/search";
  import XIcon from "@lucide/svelte/icons/x";
  import { useQueryClient } from "@tanstack/svelte-query";
  import { untrack } from "svelte";

  import { useApi } from "#lib/api/context.ts";
  import { isAbortError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { DATASET_KINDS, datasetKeys, updateDataset, type DatasetDetail, type DatasetKind } from "#lib/api/queries/datasets.ts";
  import {
    searchKnowledgeEntities,
    type KnowledgeEntitySearchResult,
    type KnowledgeSearchKind,
  } from "#lib/api/queries/knowledge.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Label } from "#lib/components/ui/label/index.ts";
  import type { BasePriorTier } from "#lib/domain/knowledge-types.ts";
  import {
    bindEntityToTrainingBrief,
    withTrainingBrief,
    type BindableEntityInput,
  } from "#lib/domain/training-brief.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  import type { DatasetFormValues } from "./context.ts";

  // 新建 / 编辑数据集：名称、类型（角色 / 画风 / 概念）、可选知识库实体绑定、触发词。提交失败时留在对话框里显示错误。

  type DatasetDialogSubmitValues = DatasetFormValues & {
    readonly boundEntity?: BindableEntityInput | null;
  };

  let {
    open = $bindable(false),
    mode,
    initial,
    focusField = "name",
    onsubmit,
  }: {
    open?: boolean;
    mode: "create" | "edit";
    initial?: Partial<DatasetFormValues>;
    /** 打开时聚焦哪个输入框（点触发词打开编辑时聚焦触发词）。 */
    focusField?: "name" | "trigger";
    onsubmit: (values: DatasetDialogSubmitValues) => Promise<void>;
  } = $props();

  const api = useApi();
  const client = useQueryClient();

  let name = $state("");
  let kind = $state<DatasetKind>("character");
  let triggerWord = $state("");
  let error = $state<string | null>(null);
  let submitting = $state(false);
  let nameInput = $state<HTMLInputElement | null>(null);
  let triggerInput = $state<HTMLInputElement | null>(null);

  let entityQuery = $state("");
  let entitySearching = $state(false);
  let entityResults = $state.raw<KnowledgeEntitySearchResult[]>([]);
  let selectedEntity = $state<BindableEntityInput | null>(null);

  const KIND_LABELS: Record<DatasetKind, () => string> = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  };
  const PRIOR_LABELS: Record<BasePriorTier, () => string> = {
    strong: m.knowledge_prior_strong,
    moderate: m.knowledge_prior_moderate,
    sparse: m.knowledge_prior_sparse,
    unlisted: m.knowledge_prior_unlisted,
  };
  const PRIOR_TONE: Record<BasePriorTier, string> = {
    strong: "border-ok/35 bg-ok-12 text-ok",
    moderate: "border-info/35 bg-info-12 text-info",
    sparse: "border-warn/35 bg-warn-12 text-warn",
    unlisted: "border-line2 bg-bg2 text-fg2",
  };
  const kinds = $derived(DATASET_KINDS.map((value) => ({ value, label: KIND_LABELS[value]() })));
  const trimmed = $derived(name.trim());
  const entitySearchKind = $derived<KnowledgeSearchKind>(
    kind === "style" ? "artist" : kind === "character" ? "character" : "",
  );

  function reset() {
    name = initial?.name ?? "";
    kind = initial?.kind ?? "character";
    triggerWord = initial?.triggerWord ?? "";
    entityQuery = "";
    entitySearching = false;
    entityResults = [];
    selectedEntity = null;
    error = null;
    submitting = false;
  }

  // 父组件直接改 open 时 bits-ui 不调 onOpenChange，所以在这里按 open 的变化重置。
  $effect.pre(() => {
    if (open) untrack(reset);
  });

  $effect(() => {
    if (!open || selectedEntity) {
      entityResults = [];
      entitySearching = false;
      return;
    }
    const q = entityQuery.trim();
    const searchKind = entitySearchKind;
    if (!q) {
      entityResults = [];
      entitySearching = false;
      return;
    }
    const controller = new AbortController();
    const timer = setTimeout(async () => {
      entitySearching = true;
      try {
        const res = await searchKnowledgeEntities(api, { q, kind: searchKind, limit: 6 }, controller.signal);
        if (!controller.signal.aborted) entityResults = res.items;
      } catch (failure) {
        if (!isAbortError(failure) && !controller.signal.aborted) {
          entityResults = [];
        }
      } finally {
        if (!controller.signal.aborted) entitySearching = false;
      }
    }, 220);

    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  });

  function selectEntity(item: KnowledgeEntitySearchResult) {
    selectedEntity = {
      canonical_tag: item.canonical_tag,
      kind: item.kind,
      display_name: item.display_name || item.other_names[0] || item.canonical_tag,
      base_prior_tier: item.base_prior_tier,
      copyright: item.copyright,
      danbooru_count: item.danbooru_count,
      solo_count: item.solo_count,
      e621_count: item.e621_count,
      is_banned: item.is_banned,
    };
    if (!triggerWord.trim()) {
      triggerWord = item.canonical_tag;
    }
    entityQuery = "";
    entityResults = [];
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (!trimmed || submitting) return;
    submitting = true;
    error = null;
    const entity = selectedEntity;
    try {
      await onsubmit({
        name: trimmed,
        kind,
        triggerWord: triggerWord.trim(),
        ...(entity ? { boundEntity: entity } : {}),
      });
      if (mode === "create" && entity && typeof window !== "undefined") {
        const match = /^#\/datasets\/([^/?#]+)/.exec(window.location.hash);
        if (match?.[1]) {
          const createdId = decodeURIComponent(match[1]);
          try {
            const nextBrief = bindEntityToTrainingBrief(null, kind, entity);
            const updated = await updateDataset(api, createdId, {
              config: withTrainingBrief(undefined, nextBrief), expected_config: {},
            });
            client.setQueryData<DatasetDetail>(datasetKeys.detail(createdId), updated);
            void client.invalidateQueries({ queryKey: datasetKeys.list() });
          } catch {
            // Non-blocking: dataset creation already succeeded.
          }
        }
      }
      open = false;
    } catch (failure) {
      error = apiErrorMessage(failure);
    } finally {
      submitting = false;
    }
  }

  // mode 在一个实例里不变（新建、编辑各用一个实例）。
  // svelte-ignore state_referenced_locally
  useOverlay(() => open, { id: `dataset-${mode}` });
</script>

<Dialog.Root bind:open>
  <Dialog.Content
    data-testid="dataset-dialog"
    onOpenAutoFocus={(event) => {
      event.preventDefault();
      (focusField === "trigger" ? triggerInput : nameInput)?.focus();
    }}
    onCloseAutoFocus={(event) => {
      if (mode === "create") event.preventDefault();
    }}
  >
    <Dialog.Header>
      <Dialog.Title>{mode === "create" ? m.dataset_create_title() : m.dataset_edit_title()}</Dialog.Title>
      {#if mode === "create"}<Dialog.Description>{m.dataset_create_hint()}</Dialog.Description>{/if}
    </Dialog.Header>
    <form class="flex flex-col gap-4" onsubmit={submit} id="dataset-form-{mode}">
      <div class="flex flex-col gap-1.5">
        <Label for="dataset-name-{mode}">{m.dataset_field_name()}</Label>
        <Input
          id="dataset-name-{mode}"
          bind:ref={nameInput}
          bind:value={name}
          maxlength={120}
          autocomplete="off"
          placeholder={m.dataset_field_name_placeholder()}
        />
      </div>
      <div class="flex flex-col gap-1.5">
        <span class="text-xs text-fg2">{m.dataset_field_kind()}</span>
        <Segmented options={kinds} value={kind} onchange={(next) => (kind = next)} label={m.dataset_field_kind()} size="sm" />
      </div>
      <div class="flex flex-col gap-1.5">
        <Label for="dataset-entity-{mode}">{m.dataset_field_entity()}</Label>
        {#if selectedEntity}
          {@const tier = (selectedEntity.base_prior_tier || "unlisted") as BasePriorTier}
          <div
            class="flex items-center gap-1.5 rounded-md border border-line2 bg-bg2/80 px-2.5 py-1.5 text-xs"
            data-testid="dataset-entity-selected"
          >
            <Badge variant="outline" class="px-1 py-0 text-2xs">
              {selectedEntity.kind === "artist"
                ? m.brief_search_kind_artist()
                : selectedEntity.kind === "concept"
                  ? m.brief_search_kind_concept()
                  : m.brief_search_kind_character()}
            </Badge>
            <span class="truncate font-mono text-fg">{selectedEntity.canonical_tag}</span>
            <span class="shrink-0 rounded-sm border px-1 py-0 text-2xs {PRIOR_TONE[tier] ?? PRIOR_TONE.unlisted}">
              {PRIOR_LABELS[tier]?.() ?? tier}
            </span>
            <button
              type="button"
              class="ml-auto rounded p-0.5 text-fg3 transition-colors hover:bg-bg3 hover:text-danger"
              aria-label={m.dataset_field_entity_clear()}
              onclick={() => (selectedEntity = null)}
            >
              <XIcon class="size-3.5" />
            </button>
          </div>
        {:else}
          <div class="relative">
            <SearchIcon class="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-fg3" />
            <Input
              id="dataset-entity-{mode}"
              type="search"
              class="h-8 pl-8 text-xs"
              autocomplete="off"
              placeholder={m.dataset_field_entity_placeholder()}
              bind:value={entityQuery}
              data-testid="dataset-entity-search"
            />
          </div>
          {#if entitySearching}
            <span class="text-2xs text-fg3" role="status">{m.brief_search_loading()}</span>
          {:else if entityResults.length > 0}
            <ul
              class="flex max-h-36 flex-col divide-y divide-line overflow-y-auto rounded-md border border-line bg-bg0/80"
              data-testid="dataset-entity-results"
            >
              {#each entityResults as item (`${item.kind}:${item.canonical_tag}`)}
                <li>
                  <button
                    type="button"
                    class="flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-bg2/70"
                    onclick={() => selectEntity(item)}
                  >
                    <Badge variant="outline" class="shrink-0 px-1 py-0 text-2xs">
                      {item.kind === "artist"
                        ? m.brief_search_kind_artist()
                        : item.kind === "concept"
                          ? m.brief_search_kind_concept()
                          : m.brief_search_kind_character()}
                    </Badge>
                    <span class="min-w-0 flex-1 truncate font-mono text-fg">{item.canonical_tag}</span>
                    <span class="shrink-0 rounded-sm border px-1 py-0 text-2xs {PRIOR_TONE[item.base_prior_tier]}">
                      {PRIOR_LABELS[item.base_prior_tier]()}
                    </span>
                    <span class="shrink-0 font-mono text-2xs text-fg3 tabular-nums">
                      {item.danbooru_count.toLocaleString()}
                    </span>
                  </button>
                </li>
              {/each}
            </ul>
          {/if}
        {/if}
        <span class="text-2xs text-fg3">{m.dataset_field_entity_hint()}</span>
      </div>
      <div class="flex flex-col gap-1.5">
        <Label for="dataset-trigger-{mode}">{m.dataset_field_trigger()}</Label>
        <Input
          id="dataset-trigger-{mode}"
          bind:ref={triggerInput}
          bind:value={triggerWord}
          maxlength={120}
          autocomplete="off"
          spellcheck="false"
          class="font-mono"
          placeholder={m.dataset_field_trigger_placeholder()}
        />
        <span class="text-2xs text-fg3">{m.dataset_field_trigger_hint()}</span>
      </div>
      {#if error}<p class="text-xs text-danger" role="alert">{error}</p>{/if}
    </form>
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}<Button variant="ghost" {...props}>{m.common_cancel()}</Button>{/snippet}
      </Dialog.Close>
      <Button variant="primary" type="submit" form="dataset-form-{mode}" disabled={!trimmed || submitting}>
        {mode === "create" ? m.dataset_create_submit() : m.common_save()}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
