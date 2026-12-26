<script lang="ts">
  import Arrow from "@lucide/svelte/icons/arrow-up-right";
  import { m } from "#lib/paraglide/messages.js";
  import { useWorkspace } from "./workspace.svelte.ts";
  import { guides, needsDataset, type Destination } from "./guide.ts";
  import { openGuide, type ExportFocus } from "./open-guide.ts";

  let {
    to,
    dataset,
    label,
    primary = false,
    explain = false,
    ids,
    field,
  }: {
    field?: ExportFocus;
    to: Destination;
    dataset?: string;
    label?: string;
    primary?: boolean;
    explain?: boolean;
    ids?: string[];
  } = $props();
  const a = useWorkspace();
  const missing = $derived(!dataset && needsDataset(to));
</script>

{#if explain}
  <div class="space-y-1.5">
    <h4 class="text-[13px] font-medium text-fg">{guides[to][0]()}</h4>
    <p class="text-[13px] leading-relaxed text-pretty text-fg2">{guides[to][1]()}</p>
    {#if missing}<p class="text-xs text-fg3">{m.ai_need_dataset()}</p>{/if}
  </div>
{/if}
<button
  class={[
    "inline-flex min-h-7 max-w-full items-center gap-1 rounded-sm py-1 text-left text-xs font-medium",
    primary
      ? "justify-between border border-line2 bg-bg2 px-2 text-fg hover:border-gold"
      : "text-fg underline decoration-line2 underline-offset-4 hover:decoration-gold",
  ]}
  data-testid={"ai-open-" + to}
  onclick={() => openGuide(a, to, dataset, ids, field)}
>
  {missing ? m.ai_go_home() : (label ?? (explain ? m.ai_open_at() : guides[to][0]()))}<Arrow
    class="size-3.5 shrink-0 text-gold"
  />
</button>
