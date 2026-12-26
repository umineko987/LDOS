<script lang="ts">
  import { tick } from "svelte";
  import { toast } from "svelte-sonner";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import CrawlBatches from "#lib/components/jobs/crawl-batches.svelte";
  import DownloadTasks from "#lib/components/jobs/download-tasks.svelte";
  import JobRow from "#lib/components/jobs/job-row.svelte";
  import { useNow } from "#lib/components/jobs/now.svelte.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 任务页：实时任务（外壳的任务表）、采集批次历史、下载任务历史。
  type Tab = "live" | "crawls" | "tasks";

  const jobs = useJobs();
  const now = useNow();
  let tab = $state<Tab>("live");

  const workspace = useWorkspace();
  $effect(() => {
    const req = workspace.request;
    if (req?.to !== "jobs" || !req.ids?.length) return;
    tab = "live";
    workspace.request = null;
    const id = req.ids[0];
    void tick().then(() => {
      // A job ID is only ever a data value, never a selector.
      const row = [...document.querySelectorAll<HTMLElement>('[data-testid="jobs-live"] [data-job]')]
        .find(el => el.dataset.job === id);
      if (!row) { toast.info(m.ai_target_unavailable()); return; }
      row.tabIndex = -1;
      row.focus({ preventScroll:true });
      row.scrollIntoView({block:"center"});
    });
  });

  const TABS: readonly { value: Tab; label: string }[] = [
    { value: "live", label: m.jobs_tab_live() },
    { value: "crawls", label: m.jobs_tab_crawls() },
    { value: "tasks", label: m.jobs_tab_tasks() },
  ];
</script>

<PageHeader title={m.nav_jobs()} subtitle={jobs.active.length ? m.activity_running({ count: jobs.active.length }) : undefined}>
  <Segmented label={m.jobs_tabs()} value={tab} options={TABS} onchange={(next) => (tab = next)} size="sm" class="mt-3 self-start" data-testid="jobs-tabs" />
</PageHeader>

<div class="flex min-h-0 flex-1 flex-col px-7 py-5" data-testid="jobs-page" data-tab={tab}>
  {#if tab === "live"}
    {#if jobs.items.length === 0}
      <div class="flex max-w-[520px] flex-col gap-1.5 rounded-lg border border-dashed border-line2 bg-bg1/50 p-5">
        <p class="text-sm font-medium text-fg">{m.activity_empty()}</p>
        <p class="text-xs leading-5 text-fg3">{m.jobs_live_hint()}</p>
      </div>
    {:else}
      <ul
        class="flex min-h-0 max-w-[960px] flex-col overflow-y-auto rounded-lg border border-line bg-bg1/70 px-4"
        data-testid="jobs-live"
      >
        {#each jobs.items as job (job.id)}
          <JobRow {job} now={now.seconds} class="last:border-b-0" />
        {/each}
      </ul>
    {/if}
  {:else if tab === "crawls"}
    <CrawlBatches now={now.seconds} />
  {:else}
    <DownloadTasks now={now.seconds} />
  {/if}
</div>
