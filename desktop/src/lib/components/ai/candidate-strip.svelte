<script lang="ts">
  import { data } from "#lib/api/client.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useAssistant } from "./state.svelte.ts";
  import { media, type Run, type Version } from "./model.ts";
  import { errorMessage } from "./labels.ts";
  let { run }: { run: Run } = $props();
  const assistant = useAssistant();
  const api = assistant.api;
  let items = $state.raw<Version[]>([]);
  let error = $state("");
  $effect(() => {
    const dataset_id = run.scope.dataset_id;
    if (!dataset_id || assistant.editor) return;
    const controller = new AbortController();
    void data(api.client.GET("/api/v1/datasets/{dataset_id}/image-versions", {
      params: {path: {dataset_id}, query: {run_id:run.id}}, signal:controller.signal,
    })).then(v => { if(!controller.signal.aborted) items = v.items.slice(0,2); })
      .catch(e => {if(!controller.signal.aborted) error = errorMessage(e);});
    return () => controller.abort();
  });
</script>

{#if error}<p class="text-xs text-warn">{error}</p>{/if}
{#each items as item (item.id)}
  <button class="grid w-full grid-cols-2 gap-1 rounded-sm text-2xs text-fg3 hover:text-fg" onclick={() => assistant.editRun(run,true)}>
    <span><img crossorigin="anonymous" class="mb-1 h-24 w-full rounded-sm bg-bg0 object-contain" src={media(api,item.dataset_id,item.asset_id,true,item.parent_id || "original")} alt="" />{m.ai_before()}</span>
    <span class:text-warn={item.state === "risk"}><img crossorigin="anonymous" class="mb-1 h-24 w-full rounded-sm bg-bg0 object-contain" src={media(api,item.dataset_id,item.asset_id,true,item.id)} alt="" />{item.state === "risk" ? m.ai_flag() : m.ai_after()}</span>
  </button>
{/each}
