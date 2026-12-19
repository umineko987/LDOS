<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/triangle-alert";
  import ChevronDownIcon from "@lucide/svelte/icons/chevron-down";
  import EllipsisVerticalIcon from "@lucide/svelte/icons/ellipsis-vertical";
  import HistoryIcon from "@lucide/svelte/icons/history";
  import KeyRoundIcon from "@lucide/svelte/icons/key-round";
  import PencilIcon from "@lucide/svelte/icons/pencil";
  import PlayIcon from "@lucide/svelte/icons/play";
  import PlusIcon from "@lucide/svelte/icons/plus";
  import RefreshCwIcon from "@lucide/svelte/icons/refresh-cw";
  import RotateCcwIcon from "@lucide/svelte/icons/rotate-ccw";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";

  import type { SubscriptionView } from "#lib/api/queries/subscriptions.ts";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as DropdownMenu from "#lib/components/ui/dropdown-menu/index.ts";
  import { formatAgo } from "#lib/domain/elapsed.ts";
  import {
    groupSubscriptionsBySite,
    SUBSCRIPTION_OVERDUE_DAYS,
    subscriptionStatusKind,
    subscriptionStatusTone,
  } from "#lib/domain/subscriptions.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import {
    checkMessage,
    siteLabel,
    sourceKindLabel,
    STATUS_DOT_CLASS,
    STATUS_TEXT_CLASS,
    subscriptionStatusLabel,
  } from "./labels.ts";

  let {
    datasetId,
    items,
    selectedSubscriptionId,
    totalPendingCount,
    autoCheck,
    savingAutoCheck,
    onautocheck,
    busy = false,
    now,
    onselect,
    oncheckone,
    onresume,
    onrebaseline,
    onedit,
    onruns,
    onremove,
  }: {
    datasetId: string;
    items: readonly SubscriptionView[];
    selectedSubscriptionId: string | null;
    totalPendingCount: number;
    autoCheck: boolean;
    savingAutoCheck: boolean;
    onautocheck: (enabled: boolean) => void;
    busy?: boolean;
    now: number;
    onselect: (subscriptionId: string | null) => void;
    oncheckone: (sub: SubscriptionView) => void;
    onresume: (sub: SubscriptionView) => void;
    onrebaseline: (sub: SubscriptionView) => void;
    onedit: (sub: SubscriptionView) => void;
    onruns: (sub: SubscriptionView) => void;
    onremove: (sub: SubscriptionView) => void;
  } = $props();

  const uid = $props.id();
  let collapsedSites = $state<string[]>([]);
  const groups = $derived(groupSubscriptionsBySite(items));
  const addHref = $derived(`#/datasets/${encodeURIComponent(datasetId)}/collect/online`);

  function toggleSite(site: string) {
    collapsedSites = collapsedSites.includes(site)
      ? collapsedSites.filter((s) => s !== site)
      : [...collapsedSites, site];
  }

  function checkedAgo(sub: SubscriptionView): string {
    if (!sub.last_checked_at) return m.subs_last_checked_never();
    return formatAgo(now - sub.last_checked_at, i18n.current, m.jobs_just_now());
  }
</script>

<aside
  class="flex h-full min-h-0 w-full flex-col border-b border-line bg-bg1 md:w-[264px] md:shrink-0 md:border-r md:border-b-0"
  aria-label={m.subs_rail_heading({ count: items.length })}
  data-testid="subscription-rail"
>
  <div class="flex h-10 flex-none items-center justify-between border-b border-line px-3">
    <span class="text-xs font-medium text-fg2 tabular-nums">
      {m.subs_rail_heading({ count: items.length })}
    </span>
    <Button variant="ghost" size="xs" href={addHref} data-testid="subs-rail-add">
      <PlusIcon class="size-3.5" aria-hidden="true" />
      {m.subs_action_add_source()}
    </Button>
  </div>

  <div class="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto p-2">
    <button
      type="button"
      class={cn(
        "flex h-8 w-full items-center justify-between gap-2 rounded-md border px-2.5 text-left text-xs font-medium transition-colors outline-none focus-visible:ring-2 focus-visible:ring-gold",
        selectedSubscriptionId === null
          ? "border-line2 bg-bg2 text-fg"
          : "border-transparent text-fg2 hover:bg-bg2/60 hover:text-fg",
      )}
      aria-pressed={selectedSubscriptionId === null}
      data-testid="subs-filter-all"
      onclick={() => onselect(null)}
    >
      <span class="truncate">{m.subs_all_sources()}</span>
      {#if totalPendingCount > 0}
        <Badge variant="secondary" class="bg-info-12 px-1.5 py-0 text-2xs text-info tabular-nums">
          +{totalPendingCount}
        </Badge>
      {/if}
    </button>

    {#if items.length === 0}
      <div class="flex flex-col items-center gap-2 px-3 py-8 text-center" data-testid="subs-rail-empty">
        <p class="text-xs font-medium text-fg2">{m.subs_empty_sources_title()}</p>
        <p class="text-2xs leading-relaxed text-fg3">{m.subs_empty_sources_hint()}</p>
      </div>
    {:else}
      {#each groups as group (group.site)}
        {@const collapsed = collapsedSites.includes(group.site)}
        {@const groupId = `${uid}-site-${group.site}`}
        <section class="mt-1 flex flex-col gap-1" data-subscription-site={group.site}>
          <h3>
            <button
              type="button"
              class="flex h-7 w-full items-center justify-between gap-2 rounded px-2 text-left text-2xs font-medium text-fg3 transition-colors outline-none hover:bg-bg2/50 hover:text-fg2 focus-visible:ring-2 focus-visible:ring-gold"
              aria-expanded={!collapsed}
              aria-controls={groupId}
              onclick={() => toggleSite(group.site)}
            >
              <span class="flex min-w-0 items-center gap-1.5">
                <ChevronDownIcon class={cn("size-3 shrink-0 transition-transform", collapsed && "-rotate-90")} aria-hidden="true" />
                <span class="truncate">{siteLabel(group.site)}</span>
              </span>
              <span class="font-mono text-2xs tabular-nums">{group.items.length}</span>
            </button>
          </h3>

          <div id={groupId} hidden={collapsed} class="flex flex-col gap-1">
            {#each group.items as sub (sub.id)}
              {@const active = selectedSubscriptionId === sub.id}
              {@const statusKind = subscriptionStatusKind(sub)}
              {@const tone = subscriptionStatusTone(statusKind)}
              {@const statusText = subscriptionStatusLabel(statusKind)}
              <div
                class={cn(
                  "group relative flex flex-col gap-1 rounded-md border p-2 transition-colors",
                  active ? "border-line2 bg-bg2" : "border-transparent hover:bg-bg2/60",
                  !sub.enabled && "opacity-65",
                )}
                data-subscription-row={sub.id}
                data-subscription-status={statusKind}
                data-active={active ? "true" : "false"}
              >
                <div class="flex items-start gap-1.5">
                  <button
                    type="button"
                    class="flex min-w-0 flex-1 flex-col gap-0.5 text-left outline-none focus-visible:ring-2 focus-visible:ring-gold"
                    onclick={() => onselect(sub.id)}
                  >
                    <div class="flex items-center gap-1.5">
                      <span
                        class={cn("size-1.5 shrink-0 rounded-full", STATUS_DOT_CLASS[tone])}
                        title={statusText}
                        aria-hidden="true"
                      ></span>
                      <span class="min-w-0 flex-1 truncate text-xs font-medium text-fg" title={sub.label}>
                        {sub.label}
                      </span>
                      {#if sub.pending_count > 0}
                        <span
                          class="shrink-0 rounded-full bg-info-12 px-1.5 py-px font-mono text-2xs font-medium text-info tabular-nums"
                          data-testid="subs-row-pending"
                        >
                          +{sub.pending_count}
                        </span>
                      {/if}
                    </div>
                    <div class="flex flex-wrap items-center gap-1.5 pl-3 text-2xs text-fg3">
                      <span class="rounded bg-bg0/70 px-1 py-px text-fg2">
                        {sourceKindLabel(sub.kind, sub.badge, sub.site)}
                      </span>
                      <span class={cn("truncate", tone !== "muted" && tone !== "ok" && STATUS_TEXT_CLASS[tone])}>
                        {#if statusKind === "ok" || statusKind === "never"}
                          {checkedAgo(sub)}
                        {:else}
                          {statusText}
                        {/if}
                      </span>
                    </div>
                  </button>

                  <DropdownMenu.Root>
                    <DropdownMenu.Trigger>
                      {#snippet child({ props })}
                        <Button
                          {...props}
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          class="shrink-0 text-fg3 opacity-80 hover:text-fg group-hover:opacity-100"
                          aria-label={m.subs_action_menu()}
                          data-testid={`subs-row-menu-${sub.id}`}
                        >
                          <EllipsisVerticalIcon class="size-3.5" aria-hidden="true" />
                        </Button>
                      {/snippet}
                    </DropdownMenu.Trigger>
                    <DropdownMenu.Content align="end" class="w-44">
                      <DropdownMenu.Item disabled={busy} onclick={() => oncheckone(sub)}>
                        <RefreshCwIcon class="size-3.5" />
                        {m.subs_action_check_one()}
                      </DropdownMenu.Item>
                      {#if sub.has_resume_cursor}
                        <DropdownMenu.Item disabled={busy} onclick={() => onresume(sub)}>
                          <PlayIcon class="size-3.5" />
                          {m.subs_action_resume()}
                        </DropdownMenu.Item>
                      {/if}
                      <DropdownMenu.Item disabled={busy} onclick={() => onedit(sub)}>
                        <PencilIcon class="size-3.5" />
                        {m.subs_action_edit()}
                      </DropdownMenu.Item>
                      <DropdownMenu.Item onclick={() => onruns(sub)}>
                        <HistoryIcon class="size-3.5" />
                        {m.subs_action_runs()}
                      </DropdownMenu.Item>
                      <DropdownMenu.Item disabled={busy} onclick={() => onrebaseline(sub)}>
                        <RotateCcwIcon class="size-3.5" />
                        {m.subs_action_rebaseline()}
                      </DropdownMenu.Item>
                      <DropdownMenu.Separator />
                      <DropdownMenu.Item disabled={busy} class="text-danger focus:text-danger" onclick={() => onremove(sub)}>
                        <Trash2Icon class="size-3.5" />
                        {m.subs_action_remove()}
                      </DropdownMenu.Item>
                    </DropdownMenu.Content>
                  </DropdownMenu.Root>
                </div>

                {#if statusKind === "partial"}
                  {@const detail = checkMessage(sub.last_error_code, sub.last_error_message)}
                  <div class="flex items-center justify-between gap-2 pl-3 pt-0.5">
                    <span class="truncate text-2xs text-warn" title={detail || undefined}>
                      {detail}
                    </span>
                    {#if sub.has_resume_cursor}
                      <Button
                        type="button"
                        variant="outline"
                        size="xs"
                        disabled={busy}
                        data-testid={`subs-row-resume-${sub.id}`}
                        onclick={() => onresume(sub)}
                      >
                        <PlayIcon class="size-3" aria-hidden="true" />
                        {m.subs_action_resume()}
                      </Button>
                    {/if}
                  </div>
                {:else if statusKind === "auth_required"}
                  <div class="flex items-center justify-between gap-2 pl-3 pt-0.5">
                    <span class="flex min-w-0 items-center gap-1 truncate text-2xs text-danger" title={sub.last_error_message || undefined}>
                      <AlertTriangleIcon class="size-3 shrink-0" aria-hidden="true" />
                      <span class="truncate">{m.subs_status_auth_required()}</span>
                    </span>
                    <Button
                      variant="outline"
                      size="xs"
                      href="#/settings/network"
                      data-testid={`subs-row-auth-${sub.id}`}
                    >
                      <KeyRoundIcon class="size-3" aria-hidden="true" />
                      {m.subs_auth_fix()}
                    </Button>
                  </div>
                {:else if statusKind === "needs_rebaseline"}
                  <div class="flex items-center justify-between gap-2 pl-3 pt-0.5">
                    <span class="truncate text-2xs text-warn">{m.subs_baseline_needs_rebaseline()}</span>
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={busy}
                      onclick={() => onrebaseline(sub)}
                    >
                      <RotateCcwIcon class="size-3" aria-hidden="true" />
                      {m.subs_action_rebaseline()}
                    </Button>
                  </div>
                {:else if statusKind === "error" || statusKind === "rate_limited"}
                  {#if sub.last_error_message}
                    <p class="truncate pl-3 text-2xs text-fg3" title={sub.last_error_message}>
                      {sub.last_error_message}
                    </p>
                  {/if}
                {/if}
              </div>
            {/each}
          </div>
        </section>
      {/each}
    {/if}
  </div>

  <label class="flex shrink-0 items-start gap-2 border-t border-line px-3 py-2.5 text-xs leading-relaxed text-fg2">
    <Checkbox
      class="mt-0.5"
      data-testid="subs-auto-check"
      checked={autoCheck}
      disabled={savingAutoCheck}
      onCheckedChange={(value) => onautocheck(value === true)}
    />
    {m.subs_auto_check({ days: SUBSCRIPTION_OVERDUE_DAYS })}
  </label>
</aside>
