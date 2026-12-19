<script lang="ts">
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import { createQuery } from "@tanstack/svelte-query";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { subscriptionRunsQuery, type SubscriptionView } from "#lib/api/queries/subscriptions.ts";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { formatElapsed, formatTimestamp } from "#lib/domain/elapsed.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import { checkMessage, runStatusLabel, runStatusTone, runTriggerLabel, STATUS_TEXT_CLASS } from "./labels.ts";

  let {
    datasetId,
    subscription = $bindable<SubscriptionView | null>(null),
  }: {
    datasetId: string;
    subscription: SubscriptionView | null;
  } = $props();

  const api = useApi();
  const open = $derived(subscription !== null);

  const runs = createQuery(() => ({
    ...subscriptionRunsQuery(api, datasetId, subscription?.id ?? ""),
    enabled: Boolean(subscription),
  }));

  useOverlay(() => open, { id: "subs-runs-dialog" });
</script>

<Dialog.Root
  {open}
  onOpenChange={(next) => {
    if (!next) subscription = null;
  }}
>
  <Dialog.Content class="max-w-xl" data-testid="subs-runs-dialog">
    <Dialog.Header>
      <Dialog.Title>
        {m.subs_runs_title({ label: subscription?.label ?? "" })}
      </Dialog.Title>
    </Dialog.Header>

    <div class="max-h-[420px] overflow-y-auto pr-1">
      {#if runs.isPending}
        <div class="flex items-center justify-center gap-2 py-10 text-xs text-fg3">
          <LoaderCircleIcon class="size-4 animate-spin" aria-hidden="true" />
          {m.subs_loading()}
        </div>
      {:else if runs.isError}
        <div class="flex items-center justify-between gap-2 py-6 text-xs text-danger" role="alert">
          <span>{apiErrorMessage(runs.error)}</span>
          <Button type="button" variant="outline" size="xs" onclick={() => runs.refetch()}>
            {m.common_retry()}
          </Button>
        </div>
      {:else if (runs.data ?? []).length === 0}
        <p class="py-10 text-center text-xs text-fg3">{m.subs_runs_empty()}</p>
      {:else}
        <ul class="flex flex-col divide-y divide-line">
          {#each runs.data ?? [] as run (run.id)}
            {@const tone = runStatusTone(run.status)}
            {@const duration = run.finished_at && run.finished_at >= run.started_at ? formatElapsed(run.finished_at - run.started_at) : null}
            <li class="flex flex-col gap-1.5 py-2.5 text-xs" data-run-id={run.id}>
              <div class="flex flex-wrap items-center gap-2">
                <span class={cn("font-medium", STATUS_TEXT_CLASS[tone])}>{runStatusLabel(run.status)}</span>
                <Badge variant="outline" class="px-1.5 py-0 text-2xs">{runTriggerLabel(run.trigger)}</Badge>
                <span class="ml-auto font-mono text-2xs text-fg3 tabular-nums">
                  {formatTimestamp(run.started_at, i18n.current)}
                  {#if duration}
                    · {duration}
                  {/if}
                </span>
              </div>
              <div class="flex flex-wrap items-center gap-3 text-2xs text-fg2 tabular-nums">
                <span>{m.subs_runs_scanned({ count: run.scanned_count })}</span>
                <span class={cn(run.new_pending_count > 0 && "font-medium text-info")}>
                  {m.subs_runs_new_pending({ count: run.new_pending_count })}
                </span>
                <span>{m.subs_runs_already_dataset({ count: run.already_in_dataset })}</span>
                <span>{m.subs_runs_already_known({ count: run.already_known_count })}</span>
              </div>
              {#if run.error_code || run.error_message}
                <p class={cn("rounded bg-bg0/70 px-2 py-1 text-2xs", STATUS_TEXT_CLASS[tone])}>
                  {checkMessage(run.error_code, run.error_message)}
                </p>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </div>

    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}
          <Button type="button" variant="outline" size="sm" {...props}>{m.common_close()}</Button>
        {/snippet}
      </Dialog.Close>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
