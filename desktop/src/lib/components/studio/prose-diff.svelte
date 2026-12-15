<script lang="ts">
  import type { CaptionDiffSample } from "#lib/api/queries/captions.ts";
  import { m } from "#lib/paraglide/messages.js";

  let { sample }: { sample: CaptionDiffSample } = $props();
</script>

<dl class="grid min-w-0 grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs leading-5">
  <dt class="text-fg3">{m.prose_before()}</dt>
  <dd class="min-w-0 wrap-anywhere whitespace-pre-wrap text-fg2">{sample.before[0] || m.prose_blank()}</dd>
  <dt class="text-ok">{m.prose_after()}</dt>
  <dd class="min-w-0 wrap-anywhere whitespace-pre-wrap">{sample.after[0] || m.prose_blank()}</dd>
</dl>
