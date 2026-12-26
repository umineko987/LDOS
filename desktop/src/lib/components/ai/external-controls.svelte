<script lang="ts">
  import ExternalLink from "@lucide/svelte/icons/external-link";
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { m } from "#lib/paraglide/messages.js";
  import type { Darkroom } from "./darkroom.svelte.ts";
  let { room }: { room: Darkroom } = $props();
  const ext = $derived(room.external);
  const rejected = $derived(
    ext.copy?.state === "ready" && room.versions.some((v) => v.id === ext.copy?.version_id && v.state === "rejected"),
  );
  const messages = {
    waiting: m.dark_copy_waiting,
    ready: m.dark_copy_ready,
    saving: m.dark_copy_saving,
    invalid: m.dark_copy_invalid,
    closed: m.dark_copy_closed,
  };
</script>

<div class="space-y-3" data-testid="dark-external">
  {#if ext.supported}
    {#if ext.copy}
      <div class="space-y-1.5">
        <p
          class="font-medium text-fg"
          class:text-warn={ext.copy.state === "invalid"}
          role="status"
          data-testid="copy-status"
        >
          {rejected ? m.dark_copy_rejected() : messages[ext.copy.state]()}
        </p>
        {#if !room.review && !rejected}<p class="text-fg2">{m.dark_copy_return()}</p>{/if}
        <div class="flex flex-wrap items-center gap-1">
          <Button size="sm" disabled={room.busy || ext.reading} data-testid="copy-read" onclick={() => ext.read(true)}>
            <RefreshCw />{m.dark_reread()}
          </Button>
          <Button size="sm" variant="ghost" disabled={room.busy} data-testid="copy-cancel" onclick={() => ext.close()}>
            {m.dark_copy_cancel()}
          </Button>
        </div>
      </div>
    {:else}
      <div class="space-y-1.5">
        <h3 class="text-fg2">{m.dark_software()}</h3>
        <p class="truncate font-medium text-fg" title={ext.editor} data-testid="copy-software">
          {ext.editor || m.dark_system()}
        </p>
        <div class="flex flex-wrap gap-1">
          <Button size="sm" disabled={room.locked} data-testid="copy-choose" onclick={() => ext.choose("choose")}>
            {m.dark_choose()}
          </Button>
          {#if ext.editor}<Button
              size="sm"
              variant="ghost"
              disabled={room.locked}
              onclick={() => ext.choose("default")}
            >
              {m.dark_system()}
            </Button>{/if}
        </div>
      </div>
      <p class="text-fg2">{m.dark_external_hint()}</p>
      <Button
        class="w-full"
        variant="primary"
        disabled={!room.canEdit}
        data-testid="copy-open"
        onclick={() => room.current && ext.open(room.current)}
      >
        <ExternalLink />{m.dark_open()}
      </Button>
    {/if}
    {#if ext.error}<p class="text-warn" role="alert">{ext.error}</p>{/if}
    {#if !room.review}<p class="text-2xs text-fg3">{m.dark_cleanup()}</p>{/if}
  {:else}
    <p class="text-fg2" data-testid="external-desktop-only">{m.dark_desktop()}</p>
  {/if}
</div>
