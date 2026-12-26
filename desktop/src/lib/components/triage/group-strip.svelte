<script lang="ts">
  import { groupStatus, type TriageState } from "#lib/keys/triage.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  // 组进度条：每组一小段，当前组最亮，已定夺的次之。组很多时只画当前组附近的一段（DOM 预算）。
  let { state: triage, total, ongoto }: { state: TriageState; total: number; ongoto: (group: number) => void } = $props();
  let width = $state(0);
  const capacity = $derived(Math.max(1, Math.min(60, Math.floor(width / 20))));

  const range = $derived.by(() => {
    const start = Math.max(0, Math.min(triage.group - Math.floor(capacity / 2), triage.groups.length - capacity));
    return { start, end: start + capacity };
  });
  const visible = $derived(triage.groups.slice(range.start, range.end));
</script>

<div class="flex min-w-12 flex-1 items-center" bind:clientWidth={width} role="group" aria-label={m.triage_strip()} data-testid="triage-strip">
  {#each visible as group, offset (group.id)}
    {@const index = range.start + offset}
    {@const status = groupStatus(triage, group.id)}
    {@const current = index === triage.group}
    {@const label = `${m.triage_group_counter({ n: index + 1, total })} · ${status === "pending" ? m.triage_group_pending() : status === "changed" ? m.triage_group_changed() : m.triage_group_decided()}`}
    <button
      type="button"
      class="group flex h-control w-5 items-center justify-center"
      title={label}
      aria-label={label}
      aria-current={current || undefined}
      onclick={() => ongoto(index)}
    >
      <span class={cn(
        "w-4 transition-colors group-hover:bg-fg",
        current ? "h-2 bg-gold" : "h-1",
        !current && (status === "pending" ? "bg-line3" : status === "changed" ? "bg-warn" : "bg-ok"),
      )}></span>
    </button>
  {/each}
</div>
