<script lang="ts">
  import Arrow from "@lucide/svelte/icons/arrow-up-right";
  import { m } from "#lib/paraglide/messages.js";
  import { useWorkspace } from "./workspace.svelte.ts";
  import { guides, needsDataset, type GuideDestination } from "./guide.ts";
  import { openGuide } from "./open-guide.ts";

  let {
    to,
    dataset,
    label,
    ids,
  }: {
    to: GuideDestination;
    dataset?: string;
    label?: string;
    ids?: string[];
  } = $props();
  const a = useWorkspace();
  const missing = $derived(!dataset && needsDataset(to));
</script>

<button
  type="button"
  class="inline-flex min-h-7 max-w-full items-center gap-1 rounded-sm py-1 text-left text-xs font-medium text-fg underline decoration-line2 underline-offset-4 hover:decoration-gold"
  data-testid={"ai-open-" + to}
  onclick={() => openGuide(a, to, dataset, ids)}
>
  {missing ? m.ai_go_home() : (label ?? (to === "tag" ? m.guide_tag() : guides[to].label()))}
  <Arrow class="size-3.5 shrink-0 text-gold" />
</button>
