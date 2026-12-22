<script lang="ts">
  import { onMount, untrack } from "svelte";
  import Brush from "@lucide/svelte/icons/brush";
  import X from "@lucide/svelte/icons/x";
  import { data } from "#lib/api/client.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { useEvent } from "#lib/events/context.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { errorMessage, statusLabel } from "./labels.ts";
  import { useAssistant, type EditorContext } from "./state.svelte.ts";
  import type { Run, Version } from "./model.ts";
  import Manual from "./manual.svelte";
  import Review from "./review.svelte";
  import "./controls.css";

  let { context }: { context: EditorContext } = $props();
  const assistant = useAssistant();
  const api = assistant.api;
  const dataset_id = $derived(context.scope.dataset_id);
  let tab = $state<"manual" | "review" | "jobs">(untrack(() => context.review ? "review" : "manual"));
  let jobs = $state.raw<Run[]>([]);
  let error = $state("");
  let selectedVersion = $state.raw<Version>();
  let manualContext = $state.raw<EditorContext>(untrack(() => context));
  let timer: ReturnType<typeof setTimeout> | undefined;
  async function refresh() {
    try {
      jobs = (await data(api.client.GET("/api/v1/datasets/{dataset_id}/image-edits",{params:{path:{dataset_id}}}))).items;
      error = "";
    } catch (e) { error = errorMessage(e); }
  }
  function reedit(v: Version) {
    manualContext = {scope:{dataset_id,asset_ids:[v.asset_id],stage:"images"}};
    selectedVersion = v;
    tab = "manual";
  }
  useEvent("agent_run_updated", () => {
    if (tab !== "jobs" || timer) return;
    timer = setTimeout(() => { timer = undefined; void refresh(); },300);
  });
  onMount(() => () => clearTimeout(timer));
  useOverlay(() => true, {id:"image-editor"});
  function close() { assistant.editor = null; }
</script>

<Dialog.Root open={true} onOpenChange={value => {if(!value) close();}}>
  <Dialog.Content showCloseButton={false} class="top-0 left-0 flex h-dvh w-screen max-w-none translate-x-0 flex-col gap-0 overflow-hidden rounded-none bg-bg0 p-0" data-testid="ai-editor" onInteractOutside={e => e.preventDefault()}>
    <header class="flex h-12 shrink-0 items-center gap-4 border-b border-line bg-bg1 px-4">
      <Dialog.Title class="flex items-center gap-2 text-sm font-medium"><Brush class="size-4" />{m.ai_studio()}</Dialog.Title>
      <Dialog.Description class="max-w-[25vw] truncate text-xs text-fg3">{assistant.route.dataset_id === dataset_id ? assistant.route.name : dataset_id}</Dialog.Description>
      <nav class="ml-auto flex h-full items-stretch gap-1" aria-label={m.ai_studio()}>
        {#each ["manual","review","jobs"] as key}
          <button class="border-b-2 border-transparent px-3 text-xs text-fg2 hover:text-fg aria-pressed:border-gold aria-pressed:text-fg" aria-pressed={tab === key}
            data-testid={"ai-tab-"+key} onclick={() => { tab = key as typeof tab; if(tab === "jobs") void refresh(); }}>
            {key === "manual" ? m.ai_manual() : key === "review" ? m.ai_review() : m.ai_queue()}
          </button>
        {/each}
      </nav>
      <Button variant="ghost" size="icon" aria-label={m.common_close()} onclick={close} data-testid="editor-close"><X /></Button>
    </header>
    {#if tab === "manual" || !context.review || selectedVersion}
      <div class="min-h-0 flex-1 flex-col" class:hidden={tab !== "manual"} class:flex={tab === "manual"}>
        {#key manualContext}<Manual context={manualContext} version={selectedVersion} active={tab === "manual"} />{/key}
      </div>
    {/if}
    {#if tab === "review"}
      <Review {context} onedit={reedit} />
    {:else if tab === "jobs"}
      <div class="mx-auto w-full max-w-[980px] flex-1 overflow-y-auto p-5">
        {#if error}<p role="alert" class="text-danger">{error}</p>{/if}
        {#each jobs as job (job.id)}
          {@const step = job.steps[job.index]}
          <div class="flex items-center gap-3 border-b border-line py-4 text-xs">
            <div class="min-w-0 flex-1"><p class="truncate text-sm text-fg" title={job.prompt}>{job.prompt || m.ai_tool_image_locate()}</p>
              <p class="mt-1 text-fg3">{new Date(job.created_at*1000).toLocaleString()} · {step?.target?.model ?? job.planner?.model ?? m.ai_manual()}</p></div>
            <span class="tabular-nums text-fg2">{step?.assets?.length ? step.cursor + " / " + step.assets.length : ""}</span>
            <span class:text-warn={job.error}>{statusLabel(job.status)}</span>
            <Button onclick={() => assistant.present(job)}>{m.ai_open_run()}</Button>
          </div>
        {:else}{#if !error}<p class="p-12 text-center text-fg3">{m.ai_no_runs()}</p>{/if}{/each}
      </div>
    {/if}
  </Dialog.Content>
</Dialog.Root>
