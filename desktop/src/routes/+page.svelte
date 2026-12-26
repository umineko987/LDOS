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

  // 列表按更新时间排序。按 ID 保留焦点，刷新后顺序变动也能从同一个数据集继续。
  const api = useApi();
  const client = useQueryClient();
  const list = createQuery(() => datasetListQuery(api));
  useDatasetEvents();

  const datasets = $derived(list.data ?? []);
  let createOpen = $state(false);
  const keymap = useKeymap();
  let tutorialOpen = $state(false);
  const empty = $derived(list.isSuccess && !datasets.length);
  let focusedId = $state<string>();
  const cards: Record<string, HTMLAnchorElement | null | undefined> = $state({});

  $effect(() => {
    // 列表尚未返回时，手动打开也算看过，避免关闭后又被空列表触发。
    if (!list.isSuccess && !tutorialOpen) return;
    if (!takeFirstHomeVisit() || tutorialOpen) return;
    if (!datasets.length && !createOpen && !keymap.overlayOpen) tutorialOpen = true;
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
    const index = datasets.findIndex((dataset) => dataset.dataset_id === focusedId);
    const next = index < 0 ? (delta > 0 ? 0 : datasets.length - 1) : Math.min(datasets.length - 1, Math.max(0, index + delta));
    const id = datasets[next]!.dataset_id;
    await tick();
    cards[id]?.focus();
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
      when: () => datasets.length > 0,
      blockedBy: () => focusedId && cards[focusedId] ? undefined : m.keys_focus_dataset(),
      run: () => {
        // 链接和按钮上的 Enter 由浏览器处理，包括从卡片切到教程入口的情况。
        if (document.activeElement !== document.body) return false;
        cards[focusedId!]?.click();
      },
    },
  ]);
</script>

{#snippet createButton()}
  <Button variant="primary" onclick={() => (createOpen = true)} data-testid="dataset-create">
    <PlusIcon />{m.home_create()} <Kbd class="ml-1 border-gold-ink/20 bg-gold-ink/12 text-gold-ink shadow-none">N</Kbd>
  </Button>
{/snippet}

<PageHeader title={m.nav_datasets()} subtitle={datasets.length ? m.home_count({ count: datasets.length }) : undefined}>
  {#snippet actions()}
    <FirstRun bind:open={tutorialOpen} oncreate={() => (createOpen = true)} />
    {#if !empty}{@render createButton()}{/if}
  {/snippet}
</PageHeader>

<div class="min-h-0 flex-1 overflow-y-auto px-7 py-6" data-testid="dataset-list">
  {#if list.isPending}
    <div class="flex h-56 max-w-[1280px] items-center gap-7" role="status" aria-label={m.home_loading()}>
      <div class="h-full w-[56%] rounded-sm bg-bg1"></div>
      <div class="grid flex-1 gap-4">
        <div class="h-4 w-2/3 rounded-sm bg-bg2"></div>
        <div class="h-3 w-1/2 rounded-sm bg-bg1"></div>
      </div>
    </div>
  {:else if list.isError}
    <div class="flex max-w-[600px] items-center gap-3 rounded-lg border border-danger/30 bg-danger-12/50 px-4 py-3 text-sm text-danger" role="alert">
      <span class="min-w-0 flex-1">{m.home_load_failed({ reason: apiErrorMessage(list.error) })}</span>
      <Button variant="outline" size="sm" onclick={() => list.refetch()}>{m.common_retry()}</Button>
    </div>
  {:else if empty}
    <div class="mx-auto flex min-h-4/5 max-w-[424px] flex-col items-start justify-center gap-3" data-testid="dataset-empty">
      <h2 class="text-lg font-semibold text-fg">{m.home_empty_title()}</h2>
      <p class="mb-2 text-base text-pretty text-fg2">{m.home_empty_hint()}</p>
      {@render createButton()}
      <p class="mt-3 w-full border-t border-line pt-4 text-xs text-pretty text-fg3">{m.home_empty_scope()}</p>
    </div>
  {:else}
    <ul class="grid grid-cols-[repeat(auto-fill,minmax(min(420px,100%),1fr))] gap-6" aria-label={m.nav_datasets()}>
      {#each datasets as dataset, index (dataset.dataset_id)}
        <li class="@container min-w-0" class:col-span-full={index === 0 || datasets.length === 2}>
          <DatasetCard
            {dataset}
            funnel={client.getQueryData<DatasetDetail>(datasetKeys.detail(dataset.dataset_id))?.funnel}
            focused={focusedId === dataset.dataset_id}
            onfocus={() => (focusedId = dataset.dataset_id)}
            bind:ref={cards[dataset.dataset_id]}
          />
        </li>
      {/each}
    </ul>
  {/if}
</div>

<DatasetDialog bind:open={createOpen} mode="create" onsubmit={create} />
