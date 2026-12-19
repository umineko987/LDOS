<script lang="ts">
  import BellRingIcon from "@lucide/svelte/icons/bell-ring";
  import InboxIcon from "@lucide/svelte/icons/inbox";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import RefreshCwIcon from "@lucide/svelte/icons/refresh-cw";
  import SquareIcon from "@lucide/svelte/icons/square";
  import { onMount } from "svelte";

  import type { SubscriptionSummary, SubscriptionView } from "#lib/api/queries/subscriptions.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Progress } from "#lib/components/ui/progress/index.ts";
  import { overdueSubscriptionCount, SUBSCRIPTION_OVERDUE_DAYS, subscriptionStatusKind, subscriptionStatusTone } from "#lib/domain/subscriptions.ts";
  import { jobProgress } from "#lib/events/jobs.ts";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import { siteLabel, STATUS_DOT_CLASS, subscriptionStatusLabel } from "./labels.ts";

  let {
    datasetId,
    items,
    summary,
    checking = false,
    cancelling = false,
    oncheck,
    oncancel,
  }: {
    datasetId: string;
    items: readonly SubscriptionView[];
    summary: SubscriptionSummary;
    checking?: boolean;
    cancelling?: boolean;
    oncheck: () => void;
    oncancel: (jobId: string) => void;
  } = $props();

  const jobs = useJobs();
  const MAX_PILLS = 5;

  const visibleItems = $derived(items.slice(0, MAX_PILLS));
  const overflowCount = $derived(Math.max(0, items.length - MAX_PILLS));
  const activeJobId = $derived(summary.active_job_id || null);
  const activeJob = $derived(activeJobId ? jobs.get(activeJobId) : undefined);
  const progress = $derived(activeJob ? jobProgress(activeJob) : null);
  const isRunning = $derived(Boolean(activeJobId) || checking);
  const inboxHref = $derived(`#/datasets/${encodeURIComponent(datasetId)}/collect/subscriptions`);
  const pendingCount = $derived(summary.pending_items);
  let now = $state(Date.now() / 1000);
  const overdueCount = $derived(overdueSubscriptionCount(items, now));
  onMount(() => {
    const timer = setInterval(() => { now = Date.now() / 1000; }, 60_000);
    return () => clearInterval(timer);
  });
</script>

<div
  class="flex min-h-9 flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-line bg-bg1/35 px-7 py-1.5"
  role="region"
  aria-label={m.subs_strip_label()}
  data-testid="subscription-strip"
>
  <div class="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
    <span class="flex items-center gap-1.5 text-2xs font-medium text-fg3">
      <BellRingIcon class="size-3.5 text-fg3" aria-hidden="true" />
      {m.subs_strip_title()}
    </span>

    <ul class="flex flex-wrap items-center gap-1.5" aria-label={m.subs_strip_label()}>
      {#each visibleItems as sub (sub.id)}
        {@const statusKind = subscriptionStatusKind(sub)}
        {@const tone = subscriptionStatusTone(statusKind)}
        <li>
          <a
            href={`${inboxHref}?sub=${encodeURIComponent(sub.id)}`}
            class={cn(
              "inline-flex h-6 max-w-[200px] items-center gap-1.5 rounded-full border border-line2 bg-bg2/70 px-2 text-2xs text-fg2 transition-colors hover:border-line3 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-gold",
              !sub.enabled && "opacity-60",
            )}
            title={`${siteLabel(sub.site)} · ${sub.label} · ${subscriptionStatusLabel(statusKind)}`}
            data-subscription-pill={sub.id}
            data-status={statusKind}
          >
            <span class={cn("size-1.5 shrink-0 rounded-full", STATUS_DOT_CLASS[tone])} aria-hidden="true"></span>
            <span class="truncate text-fg">{sub.label}</span>
            {#if sub.pending_count > 0}
              <span class="font-mono text-2xs font-medium text-info tabular-nums">+{sub.pending_count}</span>
            {/if}
          </a>
        </li>
      {/each}
      {#if overflowCount > 0}
        <li>
          <a
            href={inboxHref}
            class="inline-flex h-6 items-center rounded-full border border-line bg-bg2/50 px-2 text-2xs font-medium text-fg3 tabular-nums transition-colors hover:border-line2 hover:text-fg"
          >
            {m.subs_strip_more({ count: overflowCount })}
          </a>
        </li>
      {/if}
    </ul>
    {#if overdueCount > 0 && !isRunning}
      <span class="text-2xs text-warn tabular-nums" data-testid="subs-overdue">
        {m.subs_overdue({ count: overdueCount, days: SUBSCRIPTION_OVERDUE_DAYS })}
      </span>
    {/if}
  </div>

  <div class="flex flex-none items-center gap-2">
    {#if isRunning}
      <div class="flex items-center gap-2 text-2xs text-fg2" role="status" data-testid="subs-strip-progress">
        <LoaderCircleIcon class="size-3.5 animate-spin text-info" aria-hidden="true" />
        <span class="tabular-nums">
          {#if activeJob && activeJob.total && activeJob.total > 0}
            {m.subs_check_running({ done: activeJob.current ?? 0, total: activeJob.total })}
          {:else}
            {m.subs_check_running_indeterminate()}
          {/if}
        </span>
        {#if progress !== null}
          <Progress value={progress * 100} max={100} class="w-20" aria-label={m.subs_check_running_indeterminate()} />
        {/if}
        {#if activeJobId}
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={cancelling}
            data-testid="subs-strip-cancel"
            onclick={() => oncancel(activeJobId)}
          >
            <SquareIcon class="size-3" aria-hidden="true" />
            {m.subs_action_cancel_check()}
          </Button>
        {/if}
      </div>
    {:else}
      <Button
        type="button"
        variant="outline"
        size="xs"
        disabled={summary.enabled === 0}
        data-testid="subs-strip-check"
        onclick={oncheck}
      >
        <RefreshCwIcon class="size-3" aria-hidden="true" />
        {m.subs_action_check_now()}
      </Button>
    {/if}

    <Button
      variant={pendingCount > 0 ? "default" : "ghost"}
      size="xs"
      href={inboxHref}
      class={cn(pendingCount > 0 && "border-info/40 bg-info-12/60 text-fg hover:border-info/60 hover:bg-info-12")}
      data-testid="subs-strip-inbox"
    >
      <InboxIcon class="size-3" aria-hidden="true" />
      <span class="tabular-nums">
        {pendingCount > 0 ? m.subs_action_open_inbox({ count: pendingCount }) : m.subs_action_open_inbox_zero()}
      </span>
    </Button>
  </div>
</div>
