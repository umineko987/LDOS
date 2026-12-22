<script lang="ts">
  import { m } from "#lib/paraglide/messages.js";
  import type { Budget } from "./model.ts";
  let { value = $bindable() }: { value: Budget } = $props();
</script>

<div class="ai-form grid grid-cols-3 gap-2">
  <label class="ai-field">{m.ai_count_limit()}<input required type="number" min="1" max="20000" bind:value={value.max_requests} /></label>
  <label class="ai-field">{m.ai_cost_limit()}<input type="number" min="0" max="1000000" step="any" placeholder={m.ai_optional()} bind:value={value.max_cost} /></label>
  <label class="ai-field">{m.ai_time_limit()}<input required type="number" min="5" max="86400" bind:value={value.seconds} /></label>
</div>
