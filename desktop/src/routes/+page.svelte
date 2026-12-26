<script lang="ts">
  import PlusIcon from "@lucide/svelte/icons/plus";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { tick } from "svelte";

  import { goto } from "$app/navigation";
  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { createDataset, datasetKeys, datasetListQuery, type DatasetDetail } from "#lib/api/queries/datasets.ts";
  import { useDatasetEvents } from "#lib/api/queries/datasets-live.svelte.ts";
  import type { DatasetFormValues } from "#lib/components/dataset/context.ts";
  import DatasetCard from "#lib/components/dataset/dataset-card.svelte";
  import DatasetDialog from "#lib/components/dataset/dataset-dialog.svelte";
  import FirstRun from "#lib/components/dataset/first-run.svelte";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { useBindings } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { takeFirstHomeVisit } from "#lib/prefs/prefs.ts";

  // 首页：数据集列表。每行一张卡片（封面、名称、迷你漏斗、可导出张数），↑/↓ 或 J/K 移动，Enter 打开，N 新建。
  const api = useApi();
  const client = useQueryClient();
  const list = createQuery(() => datasetListQuery(api));
  useDatasetEvents();

  const datasets = $derived(list.data ?? []);
  let createOpen = $state(false);
  const keymap = useKeymap();
  let tutorialOpen = $state(false);
  let focus = $state(-1);
  const cards: (HTMLAnchorElement | null | undefined)[] = $state([]);

  $effect(() => {
    // 列表尚未返回时，手动打开也算看过，避免关闭后又被空列表触发。
    if (!list.isSuccess && !tutorialOpen) return;
    if (!takeFirstHomeVisit() || tutorialOpen) return;
    if (!datasets.length && !createOpen && !keymap.overlayOpen) tutorialOpen = true;
  });
  $effect(() => {
    if (focus >= datasets.length) focus = datasets.length - 1;
  });

  async function create(values: DatasetFormValues) {
    const dataset = await createDataset(api, {
      name: values.name,
      kind: values.kind,
      trigger_word: values.triggerWord,
    });
    void client.invalidateQueries({ queryKey: datasetKeys.list() });
    await goto(`#/datasets/${encodeURIComponent(dataset.dataset_id)}/collect`);
  }

  async function move(delta: number) {
    if (datasets.length === 0) return;
    focus = focus < 0 ? (delta > 0 ? 0 : datasets.length - 1) : Math.min(datasets.length - 1, Math.max(0, focus + delta));
    await tick();
    cards[focus]?.focus();
  }

  const group = m.keys_group_dataset;
  useBindings("page", () => [
    {
      id: "home.create",
      keys: "n",
      label: m.home_key_create,
      group,
      palette: true,
      run: () => {
        createOpen = true;
      },
    },
    {
      id: "home.next",
      keys: ["arrowdown", "j"],
      label: m.home_key_next,
      group,
      when: () => datasets.length > 0,
      run: () => void move(1),
    },
    {
      id: "home.prev",
      keys: ["arrowup", "k"],
      label: m.home_key_prev,
      group,
      when: () => datasets.length > 0,
      run: () => void move(-1),
    },
    {
      id: "home.open",
      keys: "enter",
      label: m.home_key_open,
      group,
      // 链接和按钮上的 Enter 由浏览器处理，包括从卡片切到教程入口的情况。
      when: () => focus >= 0 && document.activeElement === document.body,
      run: () => cards[focus]?.click(),
    },
  ]);
</script>

<PageHeader title={m.nav_datasets()} subtitle={list.data ? m.home_count({ count: datasets.length }) : undefined}>
  {#snippet actions()}
    <FirstRun bind:open={tutorialOpen} oncreate={() => (createOpen = true)} />
    <Button variant="primary" onclick={() => (createOpen = true)} data-testid="dataset-create">
      <PlusIcon />{m.home_create()} <Kbd class="ml-1 border-gold-ink/20 bg-gold-ink/12 text-gold-ink shadow-none">N</Kbd>
    </Button>
  {/snippet}
</PageHeader>

<div class="min-h-0 flex-1 overflow-y-auto px-7 py-5" data-testid="dataset-list">
  {#if list.isPending}
    <div class="grid max-w-[1280px] grid-cols-1 gap-3 xl:grid-cols-2" role="status" aria-label={m.home_loading()}>
      {#each [0, 1, 2, 3] as idx (idx)}
        <div class="flex h-[126px] items-center gap-4 rounded-lg border border-line bg-bg1/70 p-3.5">
          <div class="h-[98px] w-[74px] flex-none rounded-md bg-bg2"></div>
          <div class="flex flex-1 flex-col gap-2.5">
            <div class="h-4 w-40 rounded-sm bg-bg2"></div>
            <div class="h-3 w-56 rounded-sm bg-bg2/80"></div>
            <div class="mt-2 h-6 w-full rounded-sm bg-bg2/60"></div>
          </div>
        </div>
      {/each}
    </div>
  {:else if list.isError}
    <div class="flex max-w-[600px] items-center gap-3 rounded-lg border border-danger/30 bg-danger-12/50 px-4 py-3 text-sm text-danger" role="alert">
      <span class="min-w-0 flex-1">{m.home_load_failed({ reason: apiErrorMessage(list.error) })}</span>
      <Button variant="outline" size="sm" onclick={() => list.refetch()}>{m.common_retry()}</Button>
    </div>
  {:else if datasets.length === 0}
    <div
      class="flex max-w-[520px] flex-col items-start gap-3 rounded-lg border border-dashed border-line2 bg-bg1/55 p-6"
      data-testid="dataset-empty"
    >
      <h2 class="text-base font-semibold text-fg">{m.home_empty_title()}</h2>
      <p class="text-sm leading-relaxed text-fg2">{m.home_empty_hint()}</p>
      <Button variant="primary" onclick={() => (createOpen = true)}><PlusIcon />{m.home_create()}</Button>
    </div>
  {:else}
    <ul class="grid max-w-[1280px] grid-cols-1 gap-3 xl:grid-cols-2" aria-label={m.nav_datasets()}>
      {#each datasets as dataset, index (dataset.dataset_id)}
        <li class="min-w-0">
          <DatasetCard
            {dataset}
            funnel={client.getQueryData<DatasetDetail>(datasetKeys.detail(dataset.dataset_id))?.funnel}
            focused={focus === index}
            bind:ref={cards[index]}
          />
        </li>
      {/each}
    </ul>
  {/if}
</div>

<DatasetDialog bind:open={createOpen} mode="create" onsubmit={create} />
