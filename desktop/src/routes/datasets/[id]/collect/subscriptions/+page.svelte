<script lang="ts">
  import ArrowLeftIcon from "@lucide/svelte/icons/arrow-left";
  import CheckSquareIcon from "@lucide/svelte/icons/check-square";
  import DownloadIcon from "@lucide/svelte/icons/download";
  import EyeOffIcon from "@lucide/svelte/icons/eye-off";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import PanelLeftIcon from "@lucide/svelte/icons/panel-left";
  import PlusIcon from "@lucide/svelte/icons/plus";
  import RefreshCwIcon from "@lucide/svelte/icons/refresh-cw";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import SquareIcon from "@lucide/svelte/icons/square";
  import { createInfiniteQuery, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onDestroy, onMount, untrack } from "svelte";
  import { toast } from "svelte-sonner";

  import { goto } from "$app/navigation";
  import { resolve } from "$app/paths";
  import { page } from "$app/state";
  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { collectMediaUrl } from "#lib/api/queries/collect.ts";
  import { invalidateForDatasetEvent } from "#lib/api/queries/datasets.ts";
  import {
    cancelSubscriptionCheck,
    collectInboxItems,
    decideInboxItems,
    deleteSubscription,
    INBOX_ACTION_LIMIT,
    invalidateSubscriptions,
    patchSubscription,
    setSubscriptionAutoCheck,
    startSubscriptionCheck,
    subscriptionInboxQuery,
    subscriptionsQuery,
    type InboxStatus,
    type SubscriptionPatchRequest,
    type SubscriptionView,
  } from "#lib/api/queries/subscriptions.ts";
  import { useSubscriptionEvents } from "#lib/api/queries/subscriptions-live.svelte.ts";
  import { PreviewQueue } from "#lib/components/collect/preview-queue.ts";
  import { useDataset } from "#lib/components/dataset/context.ts";
  import { GridSelection } from "#lib/components/grid/index.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import InboxCard from "#lib/components/subscriptions/inbox-card.svelte";
  import SubscriptionEditDialog from "#lib/components/subscriptions/subscription-edit-dialog.svelte";
  import SubscriptionRail from "#lib/components/subscriptions/subscription-rail.svelte";
  import SubscriptionRunsDialog from "#lib/components/subscriptions/subscription-runs-dialog.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { Progress } from "#lib/components/ui/progress/index.ts";
  import { formatAgo } from "#lib/domain/elapsed.ts";
  import {
    createInboxCollectTracker,
    latestCheckedAt,
    overdueSubscriptionCount,
    SUBSCRIPTION_OVERDUE_DAYS,
    summarizeInboxSelection,
  } from "#lib/domain/subscriptions.ts";
  import { jobProgress } from "#lib/events/jobs.ts";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { useBindings, useEscape, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  const api = useApi();
  const client = useQueryClient();
  const dataset = useDataset();
  const jobs = useJobs();
  const id = $derived(dataset.id);

  const previews = new PreviewQueue();
  const selection = new GridSelection();
  const collectTracker = createInboxCollectTracker();

  let status = $state<InboxStatus>("pending");
  let selectedSubId = $state<string | null>(null);
  let appliedInitialSub = $state<string | null>(null);
  let thumbSize = $state<"96" | "128" | "176">("128");
  let railOpen = $state(false);
  let focus = $state(-1);
  let now = $state(Math.floor(Date.now() / 1000));

  let editingSub = $state<SubscriptionView | null>(null);
  let savingEdit = $state(false);
  let runsSub = $state<SubscriptionView | null>(null);
  let removingSub = $state<SubscriptionView | null>(null);
  let removingBusy = $state(false);

  let savingAutoCheck = $state(false);
  let checkingBusy = $state(false);
  let cancellingBusy = $state(false);
  let inboxAction = $state<"collect" | "ignore" | "restore" | null>(null);
  const inboxBusy = $derived(inboxAction !== null);
  let lastIgnoredIds = $state<string[]>([]);

  onMount(() => {
    previews.setLimit(6);
    const timer = setInterval(() => {
      now = Math.floor(Date.now() / 1000);
    }, 30_000);
    return () => clearInterval(timer);
  });

  onDestroy(() => {
    previews.setLimit(0);
  });

  // 支持从采集页订阅条点击来源胶囊直达对应过滤：?sub=<subscription_id>
  $effect(() => {
    const hash = typeof window !== "undefined" ? window.location.hash : "";
    const hashQueryIdx = hash.indexOf("?");
    const params = new URLSearchParams(
      page.url.search || (hashQueryIdx >= 0 ? hash.slice(hashQueryIdx + 1) : ""),
    );
    const initialSub = params.get("sub")?.trim() || null;
    const key = `${id}|${initialSub ?? ""}`;
    if (appliedInitialSub === key) return;
    untrack(() => {
      appliedInitialSub = key;
      selectedSubId = initialSub;
    });
  });

  const subsQuery = createQuery(() => subscriptionsQuery(api, id));
  const inboxQuery = createInfiniteQuery(() =>
    subscriptionInboxQuery(api, id, {
      status,
      subscriptionId: selectedSubId,
    }),
  );
  useSubscriptionEvents(() => id);

  const subList = $derived(subsQuery.data?.items ?? []);
  const summary = $derived(
    subsQuery.data?.summary ?? {
      total: 0,
      enabled: 0,
      pending_items: 0,
      queued_items: 0,
      active_job_id: null,
      auto_check: false,
    },
  );
  const inboxPages = $derived(inboxQuery.data?.pages ?? []);
  const inboxItems = $derived(inboxPages.flatMap((p) => p.items));
  const inboxCounts = $derived(
    inboxPages[0]?.counts ?? {
      pending: summary.pending_items,
      queued: summary.queued_items,
      collected: 0,
      ignored: 0,
    },
  );
  const itemOrder = $derived(inboxItems.map((item) => item.id));

  // 列表变化时保留仍存在的选区
  $effect(() => {
    const currentOrder = itemOrder;
    untrack(() => {
      selection.retain(currentOrder);
      if (focus >= currentOrder.length) focus = currentOrder.length - 1;
    });
  });

  const activeJobId = $derived(summary.active_job_id || null);
  const activeJob = $derived(activeJobId ? jobs.get(activeJobId) : undefined);
  const activeProgress = $derived(activeJob ? jobProgress(activeJob) : null);
  const isCheckRunning = $derived(Boolean(activeJobId) || checkingBusy);

  const overdueCount = $derived(overdueSubscriptionCount(subList, now));
  const lastChecked = $derived(latestCheckedAt(subList));
  const lastCheckedLabel = $derived(
    lastChecked
      ? m.subs_last_checked({ time: formatAgo(now - lastChecked, i18n.current, m.jobs_just_now()) })
      : m.subs_last_checked_never(),
  );

  const selectable = $derived(status === "pending" || status === "ignored");
  const selectionSummary = $derived(summarizeInboxSelection(selection.ids, inboxItems));

  const statusTabs = $derived([
    { value: "pending" as const, label: m.subs_tab_pending({ count: inboxCounts.pending }) },
    { value: "queued" as const, label: m.subs_tab_queued({ count: inboxCounts.queued }) },
    { value: "collected" as const, label: m.subs_tab_collected({ count: inboxCounts.collected }) },
    { value: "ignored" as const, label: m.subs_tab_ignored({ count: inboxCounts.ignored }) },
  ]);

  const sizeOptions = [
    { value: "96" as const, label: m.collect_size_small() },
    { value: "128" as const, label: m.collect_size_medium() },
    { value: "176" as const, label: m.collect_size_large() },
  ] as const;

  const gridClass = $derived(
    thumbSize === "96"
      ? "grid-cols-[repeat(auto-fill,minmax(136px,1fr))]"
      : thumbSize === "176"
        ? "grid-cols-[repeat(auto-fill,minmax(236px,1fr))]"
        : "grid-cols-[repeat(auto-fill,minmax(176px,1fr))]",
  );

  const collectHref = $derived(resolve("/datasets/[id]/collect", { id }));
  const addSourceHref = $derived(resolve("/datasets/[id]/collect/online", { id }));

  function changeStatus(next: InboxStatus) {
    if (status === next) return;
    status = next;
    selection.clear();
    collectTracker.reset();
    focus = -1;
  }

  function selectSubscription(nextSubId: string | null) {
    selectedSubId = nextSubId;
    selection.clear();
    collectTracker.reset();
    focus = -1;
    railOpen = false;
  }

  function onCardClick(index: number, event: MouseEvent) {
    if (!selectable || inboxBusy) return;
    const item = inboxItems[index];
    if (!item) return;
    const previous = selection.ids;
    selection.click(itemOrder, item.id, {
      range: event.shiftKey,
      toggle: !event.shiftKey || event.ctrlKey || event.metaKey,
    });
    if (selection.size > INBOX_ACTION_LIMIT) {
      selection.selectAll([...previous]);
      toast.info(m.subs_selection_limit({ limit: INBOX_ACTION_LIMIT }));
      return;
    }
    focus = index;
  }

  function selectAllCurrent() {
    if (!selectable || inboxBusy || inboxItems.length === 0) return;
    selection.selectAll(itemOrder.slice(0, INBOX_ACTION_LIMIT));
  }

  // ---- 检查操作 ----

  async function saveAutoCheck(enabled: boolean) {
    if (savingAutoCheck) return;
    savingAutoCheck = true;
    const datasetId = id;
    try {
      await setSubscriptionAutoCheck(api, datasetId, enabled);
      await invalidateSubscriptions(client, datasetId);
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      savingAutoCheck = false;
    }
  }

  async function runCheck(options: { subscriptionIds?: string[]; mode?: "incremental" | "resume" | "rebaseline" } = {}) {
    if (isCheckRunning) return;
    checkingBusy = true;
    try {
      const res = await startSubscriptionCheck(api, id, {
        ...(options.subscriptionIds?.length ? { subscription_ids: options.subscriptionIds } : {}),
        mode: options.mode ?? "incremental",
      });
      await invalidateSubscriptions(client, id);
      toast.info(options.mode === "resume"
        ? m.subs_check_resuming()
        : m.subs_check_started({ count: res.subscription_ids.length }));
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      checkingBusy = false;
    }
  }

  async function cancelCheck(jobId: string) {
    if (cancellingBusy) return;
    cancellingBusy = true;
    try {
      await cancelSubscriptionCheck(api, id, { job_id: jobId });
      invalidateSubscriptions(client, id);
      toast.success(m.subs_check_cancelled());
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      cancellingBusy = false;
    }
  }

  // ---- 订阅管理 ----

  async function saveEdit(sub: SubscriptionView, patch: SubscriptionPatchRequest) {
    savingEdit = true;
    try {
      const updated = await patchSubscription(api, id, sub.id, patch);
      editingSub = null;
      invalidateSubscriptions(client, id);
      toast.success(m.subs_edit_saved({ label: updated.label }));
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      savingEdit = false;
    }
  }

  async function confirmRemove() {
    const sub = removingSub;
    if (!sub || removingBusy || isCheckRunning) return;
    removingBusy = true;
    try {
      await deleteSubscription(api, id, sub.id);
      if (selectedSubId === sub.id) selectedSubId = null;
      removingSub = null;
      invalidateSubscriptions(client, id);
      toast.success(m.subs_remove_done({ label: sub.label }));
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      removingBusy = false;
    }
  }

  // ---- 待审箱决策与采入 ----

  async function applyDecision(itemIds: readonly string[], action: "ignore" | "restore") {
    if (itemIds.length === 0 || inboxBusy) return;
    inboxAction = action;
    const datasetId = id;
    const changed: string[] = [];
    try {
      // 忽略会联动同一作品的重复待审项，需撤销的 ID 可能超过一次请求的上限。
      for (let offset = 0; offset < itemIds.length; offset += INBOX_ACTION_LIMIT) {
        const item_ids = itemIds.slice(offset, offset + INBOX_ACTION_LIMIT);
        const res = await decideInboxItems(api, datasetId, { item_ids, action });
        changed.push(...res.item_ids);
        if (action === "restore") {
          const restored = new Set(item_ids);
          lastIgnoredIds = lastIgnoredIds.filter((itemId) => !restored.has(itemId));
        }
      }
      selection.clear();
      collectTracker.reset();
      if (!changed.length) {
        toast.info(m.subs_decision_unchanged());
      } else if (action === "ignore") {
        lastIgnoredIds = changed;
        toast.success(m.subs_decision_ignored({ count: changed.length }), {
          action: {
            label: m.subs_action_undo(),
            onClick: (event) => {
              if (inboxBusy) return event.preventDefault();
              if (id === datasetId) void applyDecision(changed, "restore");
            },
          },
        });
      } else {
        toast.success(m.subs_decision_restored({ count: changed.length }));
      }
    } catch (error) {
      if (changed.length) toast.info(m.subs_decision_restored({ count: changed.length }));
      toast.error(apiErrorMessage(error));
    } finally {
      await invalidateSubscriptions(client, datasetId);
      inboxAction = null;
    }
  }

  async function undoLastIgnore() {
    if (lastIgnoredIds.length === 0) {
      toast.info(m.subs_undo_none());
      return;
    }
    const ids = [...lastIgnoredIds];
    await applyDecision(ids, "restore");
  }

  async function handleCollectSelected() {
    if (status !== "pending" || inboxBusy) return;
    const targetIds = selectionSummary.actionableIds;
    if (targetIds.length === 0) return;
    inboxAction = "collect";
    const { item_ids, key } = collectTracker.attemptFor(targetIds);

    try {
      const res = await collectInboxItems(api, id, { item_ids: [...item_ids] }, key);
      collectTracker.reset();
      selection.clear();
      await invalidateSubscriptions(client, id, true);
      invalidateForDatasetEvent(client, "dataset.updated", { dataset_id: id, reason: "roots" });

      const base =
        res.queued_count > 0 && res.reused_count > 0
          ? m.subs_collect_done_both({ queued: res.queued_count, reused: res.reused_count })
          : res.queued_count > 0
            ? m.subs_collect_done_queued({ queued: res.queued_count })
            : res.reused_count > 0
              ? m.subs_collect_done_reused({ reused: res.reused_count })
              : m.subs_collect_done_none();
      const suffix = res.skipped_count > 0 ? m.subs_collect_done_skipped({ skipped: res.skipped_count }) : "";

      if (res.batch_id) {
        const batchId = res.batch_id;
        toast.success(`${base}${suffix}`, {
          action: {
            label: m.subs_collect_view_batch(),
            onClick: () => void goto(`#/jobs/crawls/${encodeURIComponent(batchId)}`),
          },
        });
      } else {
        toast.success(`${base}${suffix}`);
      }
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      inboxAction = null;
    }
  }

  function handleDecisionKey() {
    const targets = selection.targets(itemOrder, focus);
    if (targets.length === 0) return;
    if (status === "pending") void applyDecision(targets, "ignore");
    else if (status === "ignored") void applyDecision(targets, "restore");
  }

  // ---- 键盘绑定与 Esc 链 ----

  const CONTROLS = "button, a[href], select, summary, [role=button], [role=menuitem], [role=checkbox], [role=tab]";

  const group = m.keys_group_subscriptions;
  useBindings("page", () => [
    {
      id: "subs.check",
      keys: "r",
      label: m.subs_key_check,
      group,
      when: () => subList.length > 0 && !isCheckRunning,
      run: () => {
        if (selectedSubId) void runCheck({ subscriptionIds: [selectedSubId], mode: "incremental" });
        else void runCheck({ mode: "incremental" });
      },
    },
    {
      id: "subs.select-all",
      keys: ["a", "mod+a"],
      label: () => itemOrder.length > INBOX_ACTION_LIMIT ? m.subs_action_select_first({ limit: INBOX_ACTION_LIMIT }) : m.subs_key_select_all(),
      group,
      inInput: false,
      when: () => selectable && !inboxBusy && inboxItems.length > 0,
      run: selectAllCurrent,
    },
    {
      id: "subs.ignore-or-restore",
      keys: ["x", "delete"],
      label: m.subs_key_ignore,
      group,
      when: () => selectable && !inboxBusy && inboxItems.length > 0,
      blockedBy: () => selection.size > 0 || focus >= 0 ? undefined : m.keys_select_item(),
      run: handleDecisionKey,
    },
    {
      id: "subs.undo",
      keys: "z",
      label: m.subs_key_undo,
      group,
      when: () => lastIgnoredIds.length > 0 && !inboxBusy,
      run: () => void undoLastIgnore(),
    },
    {
      id: "subs.collect",
      keys: "enter",
      label: m.subs_key_collect,
      group,
      when: () => status === "pending" && !inboxBusy && inboxItems.length > 0 && (!selection.size || selectionSummary.actionableIds.length > 0),
      blockedBy: () => selection.size ? undefined : m.keys_select_item(),
      run: (event) => {
        const target = event?.target;
        if (target instanceof Element && target.closest(CONTROLS)) return false;
        void handleCollectSelected();
        return true;
      },
    },
  ]);

  useEscape("selection", () => selection.clear());
  useOverlay(() => removingSub !== null, { id: "subs-remove-dialog" });
</script>

<div class="flex min-h-0 flex-1 flex-col bg-bg0" data-testid="subscriptions-page">
  <!-- 顶栏 -->
  <header class="flex flex-wrap items-center justify-between gap-3 border-b border-line bg-bg1 px-5 py-2.5 md:px-7">
    <div class="flex min-w-0 flex-wrap items-center gap-2.5">
      <Button
        variant="ghost"
        size="sm"
        href={collectHref}
        class="-ml-2 text-fg2 hover:text-fg"
        data-testid="subs-back"
      >
        <ArrowLeftIcon class="size-3.5" aria-hidden="true" />
        {m.subs_back_to_collect()}
        <Kbd class="ml-1">Esc</Kbd>
      </Button>

      <Button
        type="button"
        variant="outline"
        size="xs"
        class="md:hidden"
        aria-expanded={railOpen}
        aria-label={m.subs_action_toggle_rail()}
        onclick={() => (railOpen = !railOpen)}
      >
        <PanelLeftIcon class="size-3.5" aria-hidden="true" />
        <span class="tabular-nums">{subList.length}</span>
      </Button>

      <span class="hidden h-3.5 w-px bg-line2 sm:inline-block" aria-hidden="true"></span>
      <h2 class="text-sm font-semibold text-fg">{m.subs_title()}</h2>
      <span class="text-2xs text-fg3 tabular-nums" data-testid="subs-last-checked">
        {#if overdueCount > 0 && !isCheckRunning}
          <span class="text-warn">{m.subs_overdue({ count: overdueCount, days: SUBSCRIPTION_OVERDUE_DAYS })}</span>
        {:else}
          {lastCheckedLabel}
        {/if}
      </span>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      {#if isCheckRunning}
        <div class="flex items-center gap-2 text-2xs text-fg2" role="status" data-testid="subs-top-progress">
          <LoaderCircleIcon class="size-3.5 animate-spin text-info" aria-hidden="true" />
          <span class="tabular-nums">
            {#if activeJob && activeJob.total && activeJob.total > 0}
              {m.subs_check_running({ done: activeJob.current ?? 0, total: activeJob.total })}
            {:else}
              {m.subs_check_running_indeterminate()}
            {/if}
          </span>
          {#if activeProgress !== null}
            <Progress value={activeProgress * 100} max={100} class="w-24" aria-label={m.subs_check_running_indeterminate()} />
          {/if}
          {#if activeJobId}
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={cancellingBusy}
              data-testid="subs-cancel-check"
              onclick={() => void cancelCheck(activeJobId)}
            >
              <SquareIcon class="size-3" aria-hidden="true" />
              {m.subs_action_cancel_check()}
            </Button>
          {/if}
        </div>
      {:else}
        <Button
          type="button"
          variant="default"
          size="sm"
          disabled={summary.enabled === 0}
          data-testid="subs-check-all"
          onclick={() => void runCheck({ mode: "incremental" })}
        >
          <RefreshCwIcon class="size-3.5" aria-hidden="true" />
          {m.subs_action_check_all()}
          <Kbd class="ml-0.5">R</Kbd>
        </Button>
      {/if}

      <Button variant="outline" size="sm" href={addSourceHref} data-testid="subs-add-source">
        <PlusIcon class="size-3.5" aria-hidden="true" />
        {m.subs_action_add_source()}
      </Button>
    </div>
  </header>

  <!-- 双栏工作区 -->
  <div class="flex min-h-0 flex-1 flex-col md:flex-row">
    <div class={cn(railOpen ? "block" : "hidden md:flex", "min-h-0")}>
      <SubscriptionRail
        datasetId={id}
        items={subList}
        selectedSubscriptionId={selectedSubId}
        totalPendingCount={summary.pending_items}
        autoCheck={summary.auto_check}
        savingAutoCheck={savingAutoCheck || !subsQuery.data}
        onautocheck={(enabled) => void saveAutoCheck(enabled)}
        busy={isCheckRunning}
        {now}
        onselect={selectSubscription}
        oncheckone={(sub) => void runCheck({ subscriptionIds: [sub.id], mode: "incremental" })}
        onresume={(sub) => void runCheck({ subscriptionIds: [sub.id], mode: "resume" })}
        onrebaseline={(sub) => void runCheck({ subscriptionIds: [sub.id], mode: "rebaseline" })}
        onedit={(sub) => (editingSub = sub)}
        onruns={(sub) => (runsSub = sub)}
        onremove={(sub) => (removingSub = sub)}
      />
    </div>

    <main class="flex min-h-0 min-w-0 flex-1 flex-col bg-bg0">
      <!-- 过滤与视图工具栏 -->
      <div
        class="flex min-h-10 flex-none flex-wrap items-center gap-2 border-b border-line px-5 py-1.5"
        data-testid="subs-toolbar"
      >
        <Segmented
          options={statusTabs}
          value={status}
          onchange={changeStatus}
          label={m.subs_filter_label()}
          size="sm"
          data-testid="subs-status-tabs"
        />

        {#if selectable && inboxItems.length > 0}
          <div class="flex items-center gap-1.5">
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={inboxBusy}
              data-testid="subs-select-all"
              onclick={selectAllCurrent}
            >
              <CheckSquareIcon class="size-3" aria-hidden="true" />
              {itemOrder.length > INBOX_ACTION_LIMIT
                ? m.subs_action_select_first({ limit: INBOX_ACTION_LIMIT })
                : m.subs_action_select_all()}
              <Kbd>A</Kbd>
            </Button>
            {#if selection.size > 0}
              <Button
                type="button"
                variant="ghost"
                size="xs"
                data-testid="subs-clear-selection"
                onclick={() => selection.clear()}
              >
                {m.subs_action_clear_selection()}
                <Kbd>Esc</Kbd>
              </Button>
            {/if}
          </div>
        {/if}

        <div class="ml-auto flex items-center gap-2">
          <Segmented
            options={sizeOptions}
            value={thumbSize}
            onchange={(next) => (thumbSize = next)}
            label={m.collect_size()}
            data-testid="subs-size"
          />
        </div>
      </div>

      <!-- 主画布 -->
      <div class="min-h-0 flex-1 overflow-y-auto p-4 md:px-5" data-testid="subs-inbox-scroll">
        {#if subsQuery.isError}
          <div class="flex items-center gap-3 py-6 text-sm text-danger" role="alert">
            <span>{apiErrorMessage(subsQuery.error)}</span>
            <Button type="button" variant="outline" size="sm" onclick={() => subsQuery.refetch()}>
              {m.common_retry()}
            </Button>
          </div>
        {:else if subsQuery.isSuccess && subList.length === 0}
          <div
            class="flex h-full min-h-[280px] flex-col items-center justify-center gap-3 text-center"
            data-testid="subs-empty-sources"
          >
            <h3 class="text-sm font-semibold text-fg">{m.subs_empty_sources_title()}</h3>
            <p class="max-w-md text-xs text-fg2">{m.subs_empty_sources_hint()}</p>
            <Button variant="primary" size="sm" href={addSourceHref}>
              <PlusIcon class="size-3.5" aria-hidden="true" />
              {m.subs_action_add_source()}
            </Button>
          </div>
        {:else if inboxQuery.isError}
          <div class="flex items-center gap-3 py-6 text-sm text-danger" role="alert">
            <span>{apiErrorMessage(inboxQuery.error)}</span>
            <Button type="button" variant="outline" size="sm" onclick={() => inboxQuery.refetch()}>
              {m.common_retry()}
            </Button>
          </div>
        {:else if inboxQuery.isPending}
          <div class="flex items-center justify-center gap-2 py-16 text-sm text-fg3" role="status">
            <LoaderCircleIcon class="size-4 animate-spin" aria-hidden="true" />
            {m.subs_loading()}
          </div>
        {:else if inboxItems.length === 0}
          <div
            class="flex h-full min-h-[240px] flex-col items-center justify-center gap-3 text-center"
            data-testid="subs-inbox-empty"
          >
            <p class="max-w-md text-xs text-fg2">
              {#if status === "pending"}
                {m.subs_empty_pending()}
              {:else if status === "queued"}
                {m.subs_empty_queued()}
              {:else if status === "collected"}
                {m.subs_empty_collected()}
              {:else}
                {m.subs_empty_ignored()}
              {/if}
            </p>
            {#if status === "pending" && summary.enabled > 0 && !isCheckRunning}
              <Button
                type="button"
                variant="outline"
                size="sm"
                onclick={() => void runCheck(selectedSubId ? { subscriptionIds: [selectedSubId], mode: "incremental" } : { mode: "incremental" })}
              >
                <RefreshCwIcon class="size-3.5" aria-hidden="true" />
                {m.subs_action_check_now()}
              </Button>
            {/if}
          </div>
        {:else}
          <div class={cn("grid gap-2.5", gridClass)} data-testid="subs-inbox-grid">
            {#each inboxItems as item, idx (item.id)}
              <InboxCard
                datasetId={id}
                {item}
                index={idx}
                previewUrl={collectMediaUrl(api, item.preview_url)}
                {previews}
                selected={selection.has(item.id)}
                focused={focus === idx}
                selectable={selectable && !inboxBusy}
                showSubscriptionLabel={selectedSubId === null}
                onclick={onCardClick}
                onignore={(target) => void applyDecision([target.id], "ignore")}
                onrestore={(target) => void applyDecision([target.id], "restore")}
              />
            {/each}
          </div>

          {#if inboxQuery.hasNextPage}
            <div class="mt-4 flex justify-center">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={inboxQuery.isFetchingNextPage}
                data-testid="subs-load-more"
                onclick={() => void inboxQuery.fetchNextPage()}
              >
                {#if inboxQuery.isFetchingNextPage}
                  <LoaderCircleIcon class="size-3.5 animate-spin" aria-hidden="true" />
                {/if}
                {m.subs_load_more()}
              </Button>
            </div>
          {/if}
        {/if}
      </div>

      <!-- 底部动作栏 -->
      <footer
        class="flex flex-none flex-wrap items-center justify-between gap-3 border-t border-line bg-bg1 px-5 py-2.5"
        data-testid="subs-action-bar"
      >
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2 text-xs">
          {#if status === "pending"}
            {#if selectionSummary.total === 0}
              <span class="text-fg3">{m.subs_footer_empty()}</span>
            {:else}
              <span class="font-medium text-fg tabular-nums" data-testid="subs-selection-summary">
                {#if selectionSummary.downloadableCount > 0 && selectionSummary.reuseCount > 0}
                  {m.subs_footer_selection({
                    total: selectionSummary.total,
                    download: selectionSummary.downloadableCount,
                    reuse: selectionSummary.reuseCount,
                  })}
                {:else if selectionSummary.reuseCount > 0 && selectionSummary.downloadableCount === 0}
                  {m.subs_footer_selection_reuse_only({ total: selectionSummary.total })}
                {:else}
                  {m.subs_footer_selection_download_only({ total: selectionSummary.total })}
                {/if}
              </span>
              {#if selectionSummary.unavailableCount > 0}
                <span class="text-2xs text-warn tabular-nums">
                  {m.subs_footer_selection_unavailable({ count: selectionSummary.unavailableCount })}
                </span>
              {/if}
            {/if}
          {:else if status === "ignored"}
            {#if selection.size > 0}
              <span class="font-medium text-fg tabular-nums" data-testid="subs-selection-summary">
                {m.subs_footer_selection_ignored({ total: selection.size })}
              </span>
            {:else}
              <span class="text-fg3">{m.subs_footer_ignored_hint()}</span>
            {/if}
          {:else if status === "queued"}
            <span class="text-fg3">{m.subs_footer_queued_hint()}</span>
          {:else}
            <span class="text-fg3">{m.subs_footer_collected_hint()}</span>
          {/if}
        </div>

        <div class="flex flex-none items-center gap-2">
          {#if status === "pending"}
            {#if lastIgnoredIds.length > 0 && selection.size === 0}
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={inboxBusy}
                data-testid="subs-undo-btn"
                onclick={() => void undoLastIgnore()}
              >
                <RotateCcwIcon class="size-3.5" aria-hidden="true" />
                {m.subs_action_undo()}
                <Kbd>Z</Kbd>
              </Button>
            {/if}
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={selection.size === 0 || inboxBusy}
              data-testid="subs-ignore-btn"
              onclick={() => void applyDecision(selection.targets(itemOrder, focus), "ignore")}
            >
              <EyeOffIcon class="size-3.5" aria-hidden="true" />
              {m.subs_action_ignore()}
              <Kbd>X</Kbd>
            </Button>
            <Button
              type="button"
              variant="primary"
              size="sm"
              disabled={selectionSummary.actionableIds.length === 0 || inboxBusy}
              data-testid="subs-collect-btn"
              onclick={() => void handleCollectSelected()}
            >
              {#if inboxAction === "collect"}
                <LoaderCircleIcon class="size-3.5 animate-spin" aria-hidden="true" />
                {m.subs_action_collecting()}
              {:else}
                <DownloadIcon class="size-3.5" aria-hidden="true" />
                {m.subs_action_collect()}
                <Kbd>Enter</Kbd>
              {/if}
            </Button>
          {:else if status === "ignored"}
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={selection.size === 0 || inboxBusy}
              data-testid="subs-restore-btn"
              onclick={() => void applyDecision(selection.targets(itemOrder, focus), "restore")}
            >
              <RotateCcwIcon class="size-3.5" aria-hidden="true" />
              {m.subs_action_restore()}
              <Kbd>X</Kbd>
            </Button>
          {/if}
        </div>
      </footer>
    </main>
  </div>
</div>

<SubscriptionEditDialog
  bind:subscription={editingSub}
  saving={savingEdit || isCheckRunning}
  onsave={saveEdit}
/>

<SubscriptionRunsDialog
  datasetId={id}
  bind:subscription={runsSub}
/>

<Dialog.Root
  open={removingSub !== null}
  onOpenChange={(next) => {
    if (!next) removingSub = null;
  }}
>
  <Dialog.Content data-testid="subs-remove-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.subs_remove_title()}</Dialog.Title>
      <Dialog.Description>
        {m.subs_remove_desc({ label: removingSub?.label ?? "" })}
      </Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}
          <Button type="button" variant="ghost" {...props}>{m.common_cancel()}</Button>
        {/snippet}
      </Dialog.Close>
      <Button
        type="button"
        variant="destructive"
        disabled={removingBusy || isCheckRunning}
        data-testid="subs-remove-confirm"
        onclick={() => void confirmRemove()}
      >
        {m.subs_remove_confirm()}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
