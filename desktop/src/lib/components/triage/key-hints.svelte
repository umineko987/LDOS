<script lang="ts">
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { TOGGLE_KEYS } from "./triage-keys.svelte.ts";

  // 卡组下方的按键提示条。
  let { count, previous, zoom = false }: { count: number; previous: boolean; zoom?: boolean } = $props();
</script>

<p class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg2" data-testid="triage-keyhints">
  <span class="inline-flex items-center gap-1"><Kbd>1</Kbd>{#if count > 1}–<Kbd>{Math.min(TOGGLE_KEYS.length, count)}</Kbd>{/if}{m.triage_hint_toggle()}</span>
  {#if count > 1}
    <span class="inline-flex items-center gap-1"><Kbd>←</Kbd><Kbd>→</Kbd>{m.triage_hint_focus()}</span>
  {/if}
  {#if previous}
    <span class="inline-flex items-center gap-1"><Kbd>Shift</Kbd>+<Kbd>Enter</Kbd>{m.triage_hint_group_prev()}</span>
  {/if}
  <span class="inline-flex items-center gap-1"><Kbd>Space</Kbd>{m.triage_hint_preview()}</span>
  {#if zoom}<span class="inline-flex items-center gap-1">{m.dedup_hint_zoom()}</span>{/if}
</p>
