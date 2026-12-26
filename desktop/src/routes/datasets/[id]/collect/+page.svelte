<script lang="ts">
  import EditedBadge from "#lib/components/ai/edited-badge.svelte";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import FolderPlusIcon from "@lucide/svelte/icons/folder-plus";
  import GlobeIcon from "@lucide/svelte/icons/globe";
  import HashIcon from "@lucide/svelte/icons/hash";
  import LibraryIcon from "@lucide/svelte/icons/library";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import SearchIcon from "@lucide/svelte/icons/search";
  import { createInfiniteQuery, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    addDatasetRoot,
    applyFunnel,
    datasetCrawlsQuery,
    datasetHashingQuery,
    datasetKeys,
    datasetMembersQuery,
    datasetRootsQuery,
    decideMembers,
    invalidateForDatasetEvent,
    removeDatasetRoot,
    startHashing,
    type DatasetMember,
    type DatasetMemberPage,
    type DatasetRoot,
    type DatasetRootCreate,
    type MemberFilter,
  } from "#lib/api/queries/datasets.ts";
  import {
    cancelSubscriptionCheck,
    invalidateSubscriptions,
    startSubscriptionCheck,
    subscriptionsQuery,
  } from "#lib/api/queries/subscriptions.ts";
  import { useSubscriptionEvents } from "#lib/api/queries/subscriptions-live.svelte.ts";
  import LibraryPicker from "#lib/components/collect/library-picker.svelte";
  import PathDialog from "#lib/components/collect/path-dialog.svelte";
  import RootsBar from "#lib/components/collect/roots-bar.svelte";
  import SubscriptionStrip from "#lib/components/subscriptions/subscription-strip.svelte";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import { GridSelection, ThumbCell, VirtualGrid } from "#lib/components/grid/index.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { Viewer, type ViewerItem } from "#lib/components/viewer/index.ts";
  import { useBindings, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { PlatformCapabilityError } from "#lib/platform/adapter.ts";
  import { usePlatform } from "#lib/platform/context.ts";

  // 采集段：把图片挂进数据集（本机文件夹、图库目录、在线采集），浏览成员并排除不要的。
  // 排除只记在采集段：后面各段的输入随之减少，轨道计数立即更新（决定接口返回新漏斗）。
  const api = useApi();
  const client = useQueryClient();
  const platform = usePlatform();
  const dataset = useDataset();
  const id = $derived(dataset.id);

  type Filter = "all" | "kept" | "excluded";
  let filter = $state<Filter>("all");
  let search = $state("");
  let query = $state("");
  let thumbSize = $state(128);
  let focus = $state(-1);
  let searchInput = $state<HTMLInputElement | null>(null);
  let gridHost = $state<HTMLDivElement | null>(null);
  const selection = new GridSelection();

  let pathOpen = $state(false);
  let libraryOpen = $state(false);
  let removing = $state<DatasetRoot | null>(null);
  let viewerOpen = $state(false);
  let viewerIndex = $state(0);
  let checkingSubs = $state(false);
  let cancellingSubs = $state(false);

  // 搜索框停顿 250ms 再查。
  $effect(() => {
    const next = search.trim();
    const timer = setTimeout(() => (query = next), 250);
    return () => clearTimeout(timer);
  });

  const memberFilter = $derived<MemberFilter>({
    stage: "collect",
    decision: filter === "kept" ? "kept" : filter === "excluded" ? "excluded" : undefined,
    query,
  });

  const roots = createQuery(() => datasetRootsQuery(api, id));
  const crawls = createQuery(() => datasetCrawlsQuery(api, id));
  const subscriptions = createQuery(() => ({
    ...subscriptionsQuery(api, id),
    retry: false,
  }));
  useSubscriptionEvents(() => id);
  // 哈希进度靠 dataset.updated（reason=hashing）刷新，见 datasetInvalidation。
  const hashing = createQuery(() => datasetHashingQuery(api, id));
  const members = createInfiniteQuery(() => datasetMembersQuery(api, id, memberFilter));

  const items = $derived(members.data?.pages.flatMap((page) => page.items) ?? []);
  const total = $derived(members.data?.pages[0]?.total ?? 0);
  const order = $derived(items.map((member) => member.asset_id));
  const collect = $derived(dataset.stage("collect"));
  const rootList = $derived(roots.data ?? []);
  const subList = $derived(subscriptions.data?.items ?? []);
  const subSummary = $derived(subscriptions.data?.summary ?? null);
  const hasSources = $derived(rootList.length > 0 || (crawls.data ?? []).some((crawl) => crawl.state !== "attached"));

  const isExcluded = (member: DatasetMember) =>
    member.decisions.some((decision) => decision.stage === "collect" && decision.decision === "exclude");

  const filters = $derived([
    { value: "all" as const, label: m.collect_filter_all({ count: collect?.input ?? 0 }) },
    { value: "kept" as const, label: m.collect_filter_kept({ count: collect?.output ?? 0 }) },
    { value: "excluded" as const, label: m.collect_filter_excluded({ count: collect?.removed ?? 0 }) },
  ]);
  const sizes = [
    { value: "96", label: m.collect_size_small() },
    { value: "128", label: m.collect_size_medium() },
    { value: "176", label: m.collect_size_large() },
  ] as const;

  const image = useDatasetMedia(() => id);
  const thumb = (member: DatasetMember) => api.resourceUrl(member.thumbnail_url);
  const viewerItems = $derived<ViewerItem[]>(
    items.map((member) => ({
      id: member.asset_id,
      name: member.name,
      src: image(member.asset_id),
      thumb: thumb(member),
      width: member.width,
      height: member.height,
      meta: `${member.width}×${member.height} · ${member.format.toUpperCase()}`,
    })),
  );

  // ---- 来源 ----

  function refreshSources() {
    invalidateForDatasetEvent(client, "dataset.updated", { dataset_id: id, reason: "roots" });
  }

  async function addRoot(body: DatasetRootCreate, label: string) {
    await addDatasetRoot(api, id, body);
    refreshSources();
    toast.success(m.collect_root_added({ name: label }));
  }

  async function pickFolder() {
    if (!platform.capabilities.selectDirectory) {
      pathOpen = true;
      return;
    }
    let path: string | null;
    try {
      path = await platform.selectDirectory("gallery_import");
    } catch (error) {
      if (error instanceof PlatformCapabilityError) pathOpen = true;
      else toast.error(apiErrorMessage(error));
      return;
    }
    if (!path) return;
    try {
      await addRoot({ path }, path);
    } catch (error) {
      toast.error(apiErrorMessage(error));
    }
  }

  async function confirmRemove() {
    const root = removing;
    if (!root) return;
    try {
      await removeDatasetRoot(api, id, root.root_id);
      removing = null;
      refreshSources();
      toast.success(m.collect_root_removed({ name: root.name || root.source_display_name }));
    } catch (error) {
      toast.error(apiErrorMessage(error));
    }
  }

  function openWorkbench() {
    void goto(resolve("/datasets/[id]/collect/online", { id }));
  }

  async function checkSubscriptions() {
    if (checkingSubs) return;
    checkingSubs = true;
    try {
      const res = await startSubscriptionCheck(api, id, { mode: "incremental" });
      invalidateSubscriptions(client, id);
      toast.success(m.subs_check_started({ count: res.subscription_ids.length }));
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      checkingSubs = false;
    }
  }

  async function cancelSubscriptions(jobId: string) {
    if (cancellingSubs) return;
    cancellingSubs = true;
    try {
      await cancelSubscriptionCheck(api, id, { job_id: jobId });
      invalidateSubscriptions(client, id);
      toast.success(m.subs_check_cancelled());
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      cancellingSubs = false;
    }
  }

  async function hash() {
    try {
      client.setQueryData(datasetKeys.hashing(id), await startHashing(api, id));
    } catch (error) {
      toast.error(apiErrorMessage(error));
    }
  }

  // ---- 排除 / 恢复 ----

  const DECISION_BATCH = 5000;

  function patchMembers(ids: ReadonlySet<string>, exclude: boolean) {
    client.setQueriesData<{ pages: DatasetMemberPage[]; pageParams: unknown[] }>(
      { queryKey: datasetKeys.membersAll(id) },
      (data) =>
        data && {
          ...data,
          pages: data.pages.map((page) => ({
            ...page,
            items: page.items.map((member) =>
              ids.has(member.asset_id)
                ? {
                    ...member,
                    decisions: [
                      ...member.decisions.filter((decision) => decision.stage !== "collect"),
                      ...(exclude ? [{ stage: "collect" as const, decision: "exclude" as const, reason: "" }] : []),
                    ],
                  }
                : member,
            ),
          })),
        },
    );
  }

  async function decide(ids: readonly string[], exclude: boolean) {
    if (ids.length === 0) return;
    patchMembers(new Set(ids), exclude);
    try {
      for (let start = 0; start < ids.length; start += DECISION_BATCH) {
        const result = await decideMembers(api, id, {
          stage: "collect",
          asset_ids: ids.slice(start, start + DECISION_BATCH),
          decision: exclude ? "exclude" : "clear",
          reason: "",
        });
        applyFunnel(client, result.funnel);
      }
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      void client.invalidateQueries({ queryKey: datasetKeys.membersAll(id) });
      void client.invalidateQueries({ queryKey: datasetKeys.list() });
    }
  }

  /** X / Delete：目标全部已排除时恢复，否则排除。 */
  function toggleExclusion() {
    const targets = selection.targets(order, focus);
    if (targets.length === 0) return;
    const byId = new Map(items.map((member) => [member.asset_id, member]));
    const allExcluded = targets.every((target) => {
      const member = byId.get(target);
      return member !== undefined && isExcluded(member);
    });
    void decide(targets, !allExcluded);
  }

  function selectionExcluded(exclude: boolean) {
    const byId = new Map(items.map((member) => [member.asset_id, member]));
    const targets = selection.targets(order, focus).filter((target) => {
      const member = byId.get(target);
      return member !== undefined && isExcluded(member) !== exclude;
    });
    void decide(targets, exclude);
  }

  // ---- 查看器 ----

  function preview(_member: DatasetMember, index: number) {
    viewerIndex = index;
    viewerOpen = true;
  }

  function originOf(_item: ViewerItem, index: number) {
    return gridHost?.querySelector<HTMLElement>(`[data-index="${index}"] img`) ?? null;
  }

  const group = m.keys_group_collect;
  useBindings("page", () => [
    {
      id: "collect.toggle-exclude",
      keys: ["x", "delete"],
      label: m.collect_key_exclude,
      group,
      when: () => items.length > 0 && !members.isError && !!gridHost,
      blockedBy: () => selection.size > 0 || focus >= 0 ? undefined : m.keys_target_image(),
      run: toggleExclusion,
    },
    {
      id: "collect.search",
      keys: "/",
      label: m.collect_key_search,
      group,
      when: () => !!searchInput,
      run: () => searchInput?.focus(),
    },
    { id: "collect.folder", label: m.collect_add_folder, group, palette: true, run: () => void pickFolder() },
    {
      id: "collect.library",
      label: m.collect_add_library,
      group,
      palette: true,
      run: () => {
        libraryOpen = true;
      },
    },
    {
      id: "collect.crawl",
      label: m.collect_add_crawl,
      group,
      palette: true,
      run: () => {
        openWorkbench();
      },
    },
  ]);

  useOverlay(() => removing !== null, { id: "collect-remove-root" });
</script>

{#snippet addButtons(size: "sm" | "default")}
  <Button variant={size === "default" ? "primary" : "ghost"} {size} onclick={pickFolder} data-testid="collect-add-folder">
    <FolderPlusIcon />{m.collect_add_folder()}
  </Button>
  <Button variant={size === "default" ? "outline" : "ghost"} {size} onclick={() => (libraryOpen = true)} data-testid="collect-add-library">
    <LibraryIcon />{m.collect_add_library()}
  </Button>
  <Button variant="ghost" {size} href={resolve("/datasets/[id]/collect/online", { id })} data-testid="collect-add-crawl">
    <GlobeIcon />{m.collect_add_crawl()}
  </Button>
{/snippet}

<div class="@container flex min-h-0 flex-1 flex-col" data-testid="collect">
  {#if subList.length > 0 && subSummary}
    <SubscriptionStrip
      datasetId={id}
      items={subList}
      summary={subSummary}
      checking={checkingSubs}
      cancelling={cancellingSubs}
      oncheck={() => void checkSubscriptions()}
      oncancel={(jobId) => void cancelSubscriptions(jobId)}
    />
  {/if}
  {#if roots.isPending || (roots.isSuccess && !rootList.length && crawls.isPending)}
    <p class="px-4 py-3 text-sm text-fg2" role="status">{m.collect_loading()}</p>
  {:else if roots.isSuccess && !hasSources}
    <div class="flex min-h-0 flex-1 flex-col overflow-y-auto px-6 py-6" data-testid="collect-empty">
      <div class="mx-auto my-auto flex w-full max-w-[640px] flex-col items-start gap-3">
        <h2 class="text-lg font-semibold">{m.collect_empty_title()}</h2>
        <p class="max-w-[68ch] text-sm leading-6 text-fg2">{m.collect_empty_hint()}</p>
        <div class="flex flex-wrap items-center gap-2 py-1">{@render addButtons("default")}</div>
        {#if subList.length === 0}
          <p class="max-w-[68ch] border-t border-line pt-3 text-xs leading-5 text-fg3" data-testid="collect-empty-subs-hint">{m.collect_empty_subs_hint()}</p>
        {/if}
      </div>
    </div>
  {:else}
    <div class="flex flex-none flex-wrap items-center gap-x-3 border-b border-line bg-bg1 px-4 py-1">
      <div class="min-w-48 flex-1">
        {#if roots.isError}
          <p class="text-xs text-danger" role="alert">{apiErrorMessage(roots.error)}</p>
        {:else}
          <RootsBar roots={rootList} crawls={crawls.data ?? []} onremove={(root) => (removing = root)} />
        {/if}
      </div>
      {#if hashing.data && (hashing.data.pending > 0 || hashing.data.hashed_count < hashing.data.member_count)}
        {@const status = hashing.data}
        <span class="flex items-center gap-1.5 text-xs text-fg2 tabular-nums" data-testid="collect-hashing">
          {#if status.pending > 0}
            <LoaderCircleIcon class="size-3 animate-spin" />
            {m.collect_hashing_running({ done: status.hashed_count, total: status.member_count })}
          {:else}
            <HashIcon class="size-3" />
            {m.collect_hashing_partial({ done: status.hashed_count, total: status.member_count })}
            <Button variant="ghost" size="sm" onclick={hash}>{m.collect_hashing_start()}</Button>
          {/if}
        </span>
      {/if}
      <div class="ml-auto flex flex-wrap items-center gap-1">
        {@render addButtons("sm")}
        {#if collect && collect.output > 0 && dataset.stage("clean")?.status === "idle"}
          <Button class="ml-2" variant="primary" href={resolve("/datasets/[id]/clean", { id })} data-testid="collect-next">
            {m.collect_next({ count: collect.output })}
          </Button>
        {/if}
      </div>
    </div>

    <div class="flex flex-none flex-wrap items-center gap-x-3 gap-y-1 border-b border-line px-4 py-2" data-testid="collect-toolbar">
      <Segmented
        options={filters}
        value={filter}
        onchange={(next) => {
          filter = next;
          focus = -1;
        }}
        label={m.collect_filter()}
        size="sm"
        data-testid="collect-filter"
      />
      <div class="order-last flex h-control min-w-0 basis-full items-center gap-1 @min-[900px]:order-none @min-[900px]:flex-1">
        {#if selection.size > 0}
          <span class="mr-1 text-sm font-medium whitespace-nowrap text-fg tabular-nums" role="status" data-testid="collect-selection">
            {m.collect_selected({ count: selection.size })}
          </span>
          <Button variant="ghost" size="sm" onclick={() => selectionExcluded(true)}>{m.collect_exclude()}</Button>
          <Button variant="ghost" size="sm" onclick={() => selectionExcluded(false)}>{m.collect_restore()}</Button>
          <Button variant="ghost" size="sm" onclick={() => selection.clear()}>
            {m.collect_clear_selection()}<Kbd class="hidden @min-[1024px]:inline-flex">Esc</Kbd>
          </Button>
        {:else if items.length && !members.isError}
          <span class="flex items-center gap-1 text-xs whitespace-nowrap text-fg3">
            {#if focus < 0}
              <Kbd>{m.keys_arrows()}</Kbd>{m.grid_key_move()}
            {:else}
              <Kbd>X</Kbd>{m.collect_key_exclude()}
              <span class="ml-2 hidden items-center gap-1 @min-[1120px]:inline-flex"><Kbd>Space</Kbd>{m.grid_key_preview()}</span>
            {/if}
          </span>
        {/if}
      </div>
      <div class="ml-auto flex items-center gap-3">
        <div class="group relative w-40 @min-[1024px]:w-48">
          <SearchIcon class="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-fg3" />
          <Input
            bind:ref={searchInput}
            bind:value={search}
            type="search"
            class="h-control pl-7 text-sm placeholder-shown:pr-8"
            aria-keyshortcuts="/"
            placeholder={m.collect_search()}
            aria-label={m.collect_search()}
            onkeydown={(event) => {
              if (event.key === "Escape" && search) {
                event.stopPropagation();
                search = "";
              }
            }}
          />
          {#if !search}<Kbd aria-hidden="true" class="absolute top-1/2 right-2 -translate-y-1/2 group-focus-within:hidden">/</Kbd>{/if}
        </div>
        <Segmented
          options={sizes}
          value={String(thumbSize) as "96" | "128" | "176"}
          onchange={(next) => (thumbSize = Number(next))}
          label={m.collect_size()}
          size="sm"
        />
      </div>
    </div>

    <div bind:this={gridHost} class="flex min-h-0 flex-1 flex-col">
      {#if members.isError}
        <div class="flex items-center gap-3 px-7 py-4 text-sm text-danger" role="alert">
          {apiErrorMessage(members.error)}
          <Button variant="outline" size="sm" onclick={() => members.refetch()}>{m.common_retry()}</Button>
        </div>
      {:else}
        <VirtualGrid
          {items}
          key={(member) => member.asset_id}
          label={m.collect_members({ count: total })}
          itemLabel={(member) => (isExcluded(member) ? m.collect_member_excluded({ name: member.name }) : member.name)}
          {selection}
          bind:focus
          {thumbSize}
          hasMore={members.hasNextPage}
          loading={members.isFetchingNextPage}
          onendreached={() => void members.fetchNextPage()}
          onpreview={preview}
        >
          {#snippet cell({ item })}
            {@const excluded = isExcluded(item)}
            <ThumbCell
              fit="contain"
              imageWidth={item.width}
              imageHeight={item.height}
              src={thumb(item)}
              alt={item.name}
              dimmed={excluded}
              stamp={excluded ? m.collect_stamp_excluded() : undefined}
            >
              {#snippet bottomLeft()}{#if item.image_version_id}<EditedBadge />{/if}{/snippet}
            </ThumbCell>
          {/snippet}
          {#snippet empty()}
            {#if members.isPending}
              <span role="status">{m.collect_loading()}</span>
            {:else if query}
              {m.collect_no_match({ query })}
            {:else if filter === "excluded"}
              {m.collect_none_excluded()}
            {:else}
              {m.collect_no_members()}
            {/if}
          {/snippet}
        </VirtualGrid>
      {/if}
    </div>
  {/if}
</div>

<Viewer datasetId={id}
  items={viewerItems}
  bind:index={viewerIndex}
  bind:open={viewerOpen}
  origin={originOf}
  hasMore={members.hasNextPage}
  onendreached={() => void members.fetchNextPage()}
  onclose={(index) => (focus = index)}
>
  {#snippet actions(item, index)}
    {@const member = items[index]}
    {#if member && member.asset_id === item.id}
      <Button variant="outline" size="sm" onclick={() => void decide([member.asset_id], !isExcluded(member))}>
        {isExcluded(member) ? m.collect_restore() : m.collect_exclude()}
      </Button>
    {/if}
  {/snippet}
</Viewer>

<PathDialog bind:open={pathOpen} onsubmit={(path) => addRoot({ path }, path)} />
<LibraryPicker bind:open={libraryOpen} onsubmit={addRoot} />

<Dialog.Root
  open={removing !== null}
  onOpenChange={(next) => {
    if (!next) removing = null;
  }}
>
  <Dialog.Content data-testid="collect-remove-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.collect_remove_title({ name: removing?.name || removing?.source_display_name || "" })}</Dialog.Title>
      <Dialog.Description>{m.collect_remove_hint({ count: removing?.recursive_asset_count ?? 0 })}</Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}<Button variant="ghost" {...props}>{m.common_cancel()}</Button>{/snippet}
      </Dialog.Close>
      <Button variant="destructive" onclick={confirmRemove}>{m.collect_remove_confirm()}</Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
