<script lang="ts">
  import XIcon from "@lucide/svelte/icons/x";
  import { Popover } from "bits-ui";

  import { afterNavigate } from "$app/navigation";
  import { resolve } from "$app/paths";
  import JobRow from "#lib/components/jobs/job-row.svelte";
  import { statusLabel } from "#lib/components/jobs/labels.ts";
  import { useNow } from "#lib/components/jobs/now.svelte.ts";
  import { Progress } from "#lib/components/ui/progress/index.ts";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { jobProgress } from "#lib/events/jobs.ts";
  import { useBindings, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { collapsed, connectionWarning }: { collapsed: boolean; connectionWarning: string } = $props();

  const jobs = useJobs();
  const keymap = useKeymap();
  let open = $state(false);
  let trigger = $state<HTMLButtonElement | null>(null);
  const now = useNow(() => open);
  const failures = $derived(jobs.items.filter((job) => job.status === "failed").slice(0, 3));
  function close() { open = false; }
  const toggle = {
    id: "shell.activity", keys: "mod+j", label: m.keys_activity, group: m.keys_group_general,
    run: () => { open = !open; },
  };
  useBindings("global", () => [toggle]);
  useOverlay(() => open, { id: "job-preview", bindings: [toggle], onEscape: close });
  afterNavigate(close);
</script>

<Popover.Root bind:open>
  {#if !collapsed && jobs.active.length}
    <Popover.Trigger
      bind:ref={trigger}
      class="mx-1 flex min-w-0 shrink-0 flex-col gap-3 rounded-sm px-2 py-2 text-xs text-fg2 transition-colors hover:bg-bg2 hover:text-fg"
      aria-label={m.keys_activity()}
      title={`${m.keys_activity()} · ${formatChord("mod+j", keymap.isMac).join("+")}`}
      aria-keyshortcuts="Control+j"
      data-testid="jobs-progress"
    >
      {#each jobs.active.slice(0, 2) as job (job.id)}
        {@const progress = jobProgress(job)}
        <span class="flex w-full min-w-0 flex-col gap-1">
          <span class="flex items-center gap-2">
            <span class="min-w-0 flex-1 truncate text-left">{job.title}</span>
            <span class="shrink-0 text-2xs text-fg3 tabular-nums">
              {progress === null ? statusLabel(job.status) : `${job.current ?? 0}/${job.total}`}
            </span>
          </span>
          {#if progress !== null}
            <Progress class="h-0.5" aria-label={job.title} value={progress * 100} />
          {/if}
        </span>
      {/each}
    </Popover.Trigger>
  {/if}
  <Popover.Portal>
    <Popover.Content
      customAnchor={'[data-nav="jobs"]'} side="right" align="start" sideOffset={12} collisionPadding={12}
      class="z-40 flex max-h-[min(70vh,520px)] w-[min(360px,90vw)] flex-col rounded-lg bg-bg1 shadow-over"
      trapFocus={false} role="dialog" aria-label={m.keys_activity()} data-testid="job-preview"
      onFocusOutside={(event) => { if (event.target !== trigger) close(); }}
    >
      <div class="flex shrink-0 items-center justify-between gap-2 border-b border-line py-2 pr-2 pl-4">
        <h2 class="text-sm font-medium">{m.keys_activity()}</h2>
        <Popover.Close aria-label={m.common_close()} class="shell-link size-control justify-center p-0"><XIcon class="size-4" /></Popover.Close>
      </div>
      <div class="min-h-0 overflow-y-auto overscroll-contain px-4 py-3">
        {#if connectionWarning}
          <p role="status" class="mb-2 text-xs text-warn">{connectionWarning}</p>
        {/if}
        {#if jobs.active.length}
          <section aria-label={m.activity_running({ count: jobs.active.length })} data-testid="jobs-running">
            <h3 class="text-xs text-fg3">{m.activity_running({ count: jobs.active.length })}</h3>
            <ul>
              {#each jobs.active as job (job.id)}
                <JobRow {job} now={now.seconds} onnavigate={close} class="last:border-b-0 last:pb-0" />
              {/each}
            </ul>
          </section>
        {:else if jobs.loaded}
          <p class="text-xs text-fg2">{m.activity_empty()}</p>
        {:else if !connectionWarning}
          <p class="text-xs text-fg2">{m.activity_connection_connecting()}</p>
        {/if}
        {#if failures.length}
          <section class="mt-3 border-t border-line pt-3" aria-label={m.activity_recent()} data-testid="jobs-failed">
            <h3 class="text-xs text-fg3">{m.activity_recent()}</h3>
            <ul>
              {#each failures as job (job.id)}
                <JobRow {job} now={now.seconds} onnavigate={close} class="last:border-b-0 last:pb-0" />
              {/each}
            </ul>
          </section>
        {/if}
      </div>
      <a class="shrink-0 border-t border-line px-4 py-2.5 text-xs text-fg2 hover:text-fg" href={resolve("/jobs")} onclick={close}>{m.activity_history()}</a>
    </Popover.Content>
  </Popover.Portal>
</Popover.Root>
