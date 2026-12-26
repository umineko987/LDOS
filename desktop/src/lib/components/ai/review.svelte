<script lang="ts">
  import Check from "@lucide/svelte/icons/check";
  import X from "@lucide/svelte/icons/x";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { note } from "./labels.ts";
  import { method, pending } from "./darkroom.ts";
  import { eligible } from "./mask.ts";
  import type { Version } from "./model.ts";
  import type { Darkroom } from "./darkroom.svelte.ts";
  import ExternalControls from "./external-controls.svelte";
  let { room, version: v }: { room: Darkroom; version: Version } = $props();
  const labels = { candidate: m.ai_review_queue, risk: m.dark_risk, accepted: m.ai_accepted, rejected: m.ai_rejected };
  const info = $derived(v.detail);
  const quality = $derived(info.quality);
  const progress = $derived(room.progress?.version_id === v.id ? room.progress : undefined);
  const unsafe = $derived(v.state === "risk");
  const stale = $derived(v.base_revision !== v.revision || v.parent_id !== v.current_id);
  const blocked = $derived(!!info.adoption_blocked || (!!info.selection?.strokes.length && !quality?.outside_verified));
  const waiting = $derived(
    room.busy ||
      room.repair.running ||
      room.external.reading ||
      (!!room.external.copy &&
        (room.external.copy.state !== "ready" || room.external.copy.version_id !== v.id || !!room.external.error)),
  );
</script>

<div class="space-y-3.5" data-testid="dark-review">
  <div class="space-y-1">
    <div class="flex flex-wrap items-center justify-between gap-1 font-medium text-fg">
      <h3>{method(v)}</h3>
      <span class:text-warn={unsafe || blocked} class:text-ok={v.current}>
        {v.current ? m.ai_current() : labels[v.state]()}
      </span>
    </div>
    <p class="text-fg3 tabular-nums">
      {v.width} × {v.height} px{#if info.rounds}
        · {m.dark_used({ n: info.rounds, count: info.requests ?? 0 })}{/if}
    </p>
    {#if info.provider}<p class="break-words">
        {[info.provider.name, info.provider.model].filter(Boolean).join(" · ")}
      </p>{/if}
    {#if info.prompt}<p class="max-h-24 overflow-auto break-words whitespace-pre-wrap text-fg2">{info.prompt}</p>{/if}
  </div>
  {#if room.external.copy}<ExternalControls {room} />{/if}
  {#if progress?.issue || progress?.uncertain}
    <div class="space-y-1 text-warn" role="alert" data-testid="review-issue">
      {#if progress.issue}<p>{note(progress.issue)}</p>{/if}
      {#if progress.uncertain}<p>{m.ai_result_uncertain()}</p>{/if}
    </div>
  {/if}
  {#if quality || blocked}
    <div class="space-y-1.5">
      <h3 class="font-medium text-fg">{m.ai_qa()}</h3>
      {#if blocked}
        <p class="text-danger" data-testid="review-blocked">
          {info.adoption_blocked === "incomplete_review" ? m.ai_direct_incomplete() : m.ai_direct_outside()}
        </p>
      {:else if quality?.outside_verified && info.selection?.strokes.length}
        <p class="flex items-center gap-1.5 text-ok" data-testid="review-verified">
          <Check class="size-3.5 shrink-0" />{m.ai_verify()}
        </p>
      {/if}
      {#if info.observed}<p class="text-fg2">{info.auto_located ? m.dark_auto_checked() : m.dark_checked()}</p>{/if}
      {#each quality?.warnings ?? [] as code}<p class="text-warn" data-testid="review-warning">{note(code)}</p>{/each}
    </div>
  {/if}
  {#if pending(v)}
    <div class="space-y-2.5">
      {#if stale}<p class="text-warn">{m.ai_risk_stale()}</p>{/if}
      {#if unsafe && eligible(v)}
        <label class="text-warn">
          <input type="checkbox" disabled={!room.ready} bind:checked={room.ack} data-testid="review-ack" />{m.ai_ack()}
        </label>
      {/if}
      <div class="flex flex-wrap gap-1.5">
        <Button
          variant="primary"
          class="flex-1"
          disabled={waiting || !room.ready || !eligible(v) || (unsafe && !room.ack)}
          data-testid="review-adopt"
          onclick={() => room.decide("adopt", v)}
        >
          <Check />{m.ai_adopt()}
        </Button>
        <Button
          variant="outline"
          disabled={room.busy || room.repair.running || room.external.reading}
          data-testid="review-reject"
          onclick={() => room.decide("reject", v)}
        >
          <X />{m.ai_reject()}
        </Button>
      </div>
      {#if room.pendingCount > 1 && !room.external.copy}
        <div class="flex flex-wrap items-center justify-between gap-1">
          {#if !unsafe && eligible(v)}
            <label class="text-2xs" title={m.ai_bulk_hint()}>
              <input
                type="checkbox"
                disabled={!room.ready || room.locked}
                checked={room.marked.some((o) => o.id === v.id)}
                onchange={() => room.mark(v)}
                data-testid="review-mark"
              />{m.dark_mark()}
            </label>
          {/if}
          <Button
            variant="ghost"
            size="sm"
            disabled={room.busy}
            data-testid="review-skip"
            onclick={() => room.nextPending()}
          >
            {m.dark_skip()}
          </Button>
        </div>
      {/if}
    </div>
  {:else if !v.current && v.state === "accepted"}
    <Button
      class="w-full"
      disabled={room.locked || blocked || !room.ready}
      onclick={() => room.decide("restore", v)}
      data-testid="review-restore"
    >
      {m.ai_restore()}
    </Button>
  {/if}
  {#if !room.external.copy}
    <div class="flex flex-wrap gap-1">
      {#if !info.method || info.method === "ai"}<Button
          size="sm"
          variant="outline"
          disabled={room.locked}
          onclick={() => room.reedit(v)}
          data-testid="review-reedit"
        >
          {m.ai_reedit()}
        </Button>{/if}
      {#if unsafe}<Button size="sm" variant="outline" disabled={room.locked} onclick={() => room.edit("external")}>
          {m.dark_try_external()}
        </Button>{/if}
      <Button size="sm" variant="ghost" disabled={room.locked} onclick={() => room.show()} data-testid="review-back">
        {m.dark_back_current()}
      </Button>
    </div>
  {/if}
  <p class="text-2xs text-fg3">{m.ai_adoption_note()}</p>
</div>
