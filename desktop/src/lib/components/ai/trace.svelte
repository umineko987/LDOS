<script lang="ts">
  import { useApi } from "#lib/api/context.ts";
  import { data } from "#lib/api/client.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { errorMessage, note, statusLabel } from "./labels.ts";
  import type { Run, Schema } from "./model.ts";
  let { run }: { run: Run } = $props();
  const api = useApi();
  let open = $state(false);
  let trace = $state.raw<Schema["AITrace"]>();
  let error = $state("");
  $effect(() => {
    if (!open) return;
    const controller = new AbortController();
    const revision = run.revision;
    error = "";
    void data(api.client.GET("/api/v1/agent/runs/{run_id}", {params: {path: {run_id: run.id}}, signal: controller.signal}))
      .then(result => { if (!controller.signal.aborted && result.run.revision >= revision) trace = result; })
      .catch(e => { if (!controller.signal.aborted) error = errorMessage(e); });
    return () => controller.abort();
  });
</script>

<details class="ai-disclosure" bind:open data-testid="ai-trace">
  <summary>{m.ai_trace()} · {m.ai_request_usage({used: run.used, max: run.budget.max_requests})}</summary>
  {#if error}<p class="text-danger">{error}</p>{/if}
  {#if open && trace}
    <div class="grid gap-2 border-l border-line2 pl-3 text-xs text-fg2">
      <span class="break-all">{run.id} · v{run.revision} · {Math.floor(run.active_seconds)} / {run.budget.seconds}s</span>
      <h4>{m.ai_approval_log()} · {trace.approvals.length}</h4>
      {#each trace.approvals as approval}
        <details class="ai-disclosure"><summary>v{approval.revision} · {new Date(approval.created_at * 1000).toLocaleString()}</summary>
          <pre class="ai-code">{JSON.stringify(approval.scope, null, 2)}</pre>
        </details>
      {/each}
      <h4>{m.ai_request_log()} · {trace.attempts.length}</h4>
      {#each trace.attempts as item (item.id)}
        <details class="ai-disclosure">
          <summary>{new Date(item.created_at * 1000).toLocaleTimeString()} · {statusLabel(item.status)} · {Math.round(1000*(item.updated_at-item.created_at))} ms</summary>
          {#if item.error_code}<p class="text-warn">{note(item.error_code)}</p>{/if}
          {#if item.remote_id}<p>{m.ai_poll_id()} · {item.remote_id}</p>{/if}
          {#each [[m.ai_requested(), item.requested],[m.ai_sent(),item.sent],[m.ai_received(),item.received]] as [name, params]}
            <p class="my-1">{name}</p><pre class="ai-code">{JSON.stringify(params, null, 2)}</pre>
          {/each}
        </details>
      {/each}
    </div>
  {/if}
</details>
