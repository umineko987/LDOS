<script lang="ts">
  import RotateCcw from "@lucide/svelte/icons/rotate-ccw";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { method } from "./darkroom.ts";
  import type { Darkroom } from "./darkroom.svelte.ts";
  import type { Version } from "./model.ts";
  let { room }: { room: Darkroom } = $props();
  const history = $derived(room.versions.filter((v) => v.state === "accepted"));
  const discarded = $derived(room.versions.filter((v) => v.state === "rejected"));
  const stamp = (n: number) =>
    new Date(n * 1000).toLocaleString(undefined, {
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    });
</script>

{#snippet row(v: Version)}
  <button
    class="flex w-full items-center gap-2 rounded-sm p-1.5 text-left hover:bg-bg2 aria-pressed:bg-bg3"
    disabled={room.busy || room.external.busy}
    aria-pressed={room.reviewID === v.id}
    data-testid="dark-version"
    onclick={() => room.show(v.id)}
  >
    <img
      class="size-10 rounded-sm bg-bg0 object-contain"
      src={room.url(room.id, true, v.id)}
      crossorigin="anonymous"
      loading="lazy"
      alt=""
    />
    <span class="min-w-0 flex-1">
      <span class="flex flex-wrap items-center justify-between gap-1 text-fg2">
        {method(v)}
        {#if v.current}<span class="text-2xs text-ok">{m.ai_current()}</span>
        {:else if v.state === "risk"}<span class="text-2xs text-warn">{m.dark_risk()}</span>{/if}
      </span>
      <span class="block truncate text-2xs text-fg3 tabular-nums">{v.width} × {v.height} · {stamp(v.created_at)}</span>
    </span>
  </button>
{/snippet}
{#if !room.external.copy && room.current}
  {#if room.pending.length}
    <div class="space-y-1 border-t border-line pt-3">
      <h3 class="font-medium text-fg">{m.ai_review_queue()} · {room.pending.length}</h3>
      {#each room.pending as v (v.id)}{@render row(v)}{/each}
    </div>
  {/if}
  <section class="space-y-2 border-t border-line pt-3" data-testid="dark-history">
    <h3 class="font-medium text-fg">{m.dark_history()}</h3>
    {#if room.history.length || room.current.version_id}
      <div class="flex flex-wrap gap-1">
        {#if room.history.length}<Button
            size="sm"
            variant="outline"
            disabled={room.locked}
            onclick={() => room.decide("undo")}
            data-testid="review-undo"
          >
            <RotateCcw />{m.ai_undo()}
          </Button>{/if}
        {#if room.current.version_id}<Button
            size="sm"
            variant="ghost"
            disabled={room.locked}
            onclick={() => room.decide("restore")}
            data-testid="review-original"
          >
            {m.ai_restore_source()}
          </Button>{/if}
      </div>
    {/if}
    {#if !room.current.version_id}<p class="text-2xs text-fg3">{m.dark_original()}</p>{/if}
    {#each history as v (v.id)}{@render row(v)}{/each}
    {#if discarded.length}
      <details class="ai-disclosure">
        <summary>{m.ai_rejected()} · {discarded.length}</summary>
        {#each discarded as v (v.id)}{@render row(v)}{/each}
      </details>
    {/if}
  </section>
{/if}
