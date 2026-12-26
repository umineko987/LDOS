<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";

  import { afterNavigate, goto } from "$app/navigation";
  import { page } from "$app/state";
  import { useApi } from "#lib/api/context.ts";
  import { isApiError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { datasetDetailQuery } from "#lib/api/queries/datasets.ts";
  import { useDatasetEvents } from "#lib/api/queries/datasets-live.svelte.ts";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import { setDataset, type DatasetContext } from "#lib/components/dataset/context.ts";
  import DatasetHeader from "#lib/components/dataset/dataset-header.svelte";
  import StageRail from "#lib/components/dataset/stage-rail.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { adjacentStage, railStages } from "#lib/domain/funnel.ts";
  import { useBindings } from "#lib/keys/bindings.svelte.ts";
  import { STAGES, stageOf, type Stage } from "#lib/nav/routes.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { writeDatasetStage } from "#lib/prefs/dataset-stage.ts";

  // 数据集外框：标题栏（名称 · 类型 · 触发词）+ 阶段轨道。每个阶段页只渲染自己的内容，放在下面的 children 里，
  // 通过 useDataset()（#lib/components/dataset/context.ts）拿数据集、触发词和各段计数。
  let { children } = $props();

  const api = useApi();
  const id = $derived(page.params.id ?? "");
  const current = $derived(stageOf(page.route.id));

  const detail = createQuery(() => datasetDetailQuery(api, id));
  useDatasetEvents(() => id);

  const stages = $derived(railStages(detail.data?.funnel));
  const notFound = $derived(isApiError(detail.error) && detail.error.status === 404);

  $effect(() => {
    if (id && current) writeDatasetStage(id, current);
  });

  const dataset: DatasetContext = {
    get id() {
      return id;
    },
    get detail() {
      return detail.data;
    },
    get loading() {
      return detail.isPending;
    },
    get error() {
      return detail.error;
    },
    get name() {
      return detail.data?.name ?? m.page_dataset({ id });
    },
    get kind() {
      return detail.data?.kind;
    },
    get triggerWord() {
      return detail.data?.trigger_word ?? "";
    },
    get funnel() {
      return detail.data?.funnel ?? [];
    },
    get stages() {
      return stages;
    },
    stage: (name) => stages.find((item) => item.stage === name),
  };
  setDataset(dataset);
  const workspace = useWorkspace();
  const mountedId = $derived(notFound ? undefined : detail.data?.dataset_id);
  $effect(() => {
    if (!mountedId || mountedId !== id) return;
    workspace.route = {
      dataset_id: id,
      get name() { return dataset.name; },
    };
    return () => {
      workspace.close();
      workspace.route = undefined;
    };
  });

  // 连按 [ / ] 只在同一轮未完成的导航中累积；提交下一页后以可见路由为准。
  let pending: { from: typeof page.url; to: Stage } | null = null;
  afterNavigate(() => (pending = null));

  async function step(delta: 1 | -1) {
    const from = pending?.from === page.url ? pending.to : current;
    const to = adjacentStage(STAGES, from, delta);
    const intent = { from: page.url, to };
    pending = intent;
    try {
      await goto(`#/datasets/${encodeURIComponent(id)}/${to}`);
    } finally {
      if (pending === intent) pending = null;
    }
  }

  const group = m.keys_group_dataset;
  useBindings("page", () => notFound ? [] : [
    {
      id: "dataset.stage.prev",
      keys: "[",
      label: m.dataset_key_prev_stage,
      group,
      run: () => void step(-1),
    },
    {
      id: "dataset.stage.next",
      keys: "]",
      label: m.dataset_key_next_stage,
      group,
      run: () => void step(1),
    },
  ]);
</script>

{#if !notFound}
  <DatasetHeader {dataset} showExport={current !== "export"}>
    <StageRail {id} {current} {stages} oninspect={(stage) => workspace.toggle(stage)} />
  </DatasetHeader>
{/if}

<div class="flex min-h-0 flex-1 flex-col">
  {#if notFound}
    <div class="flex flex-1 flex-col items-center justify-center gap-3 text-sm text-fg2" data-testid="dataset-missing">
      <p>{m.dataset_not_found()}</p>
      <Button variant="outline" href="#/">{m.dataset_back_home()}</Button>
    </div>
  {:else}
    {#if detail.isError}
      <p class="flex items-center gap-3 border-b border-line px-7 py-2 text-xs text-danger" role="alert">
        {m.dataset_load_failed({ reason: apiErrorMessage(detail.error) })}
        <Button variant="ghost" size="xs" onclick={() => detail.refetch()}>{m.common_retry()}</Button>
      </p>
    {/if}
    {@render children()}
  {/if}
</div>
