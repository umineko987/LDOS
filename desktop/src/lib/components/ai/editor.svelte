<script lang="ts">
  import { untrack } from "svelte";
  import Brush from "@lucide/svelte/icons/brush";
  import X from "@lucide/svelte/icons/x";
  import Square from "@lucide/svelte/icons/square";
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import { Button } from "#lib/components/ui/button/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { useWorkspace, type EditorContext } from "./workspace.svelte.ts";
  import { Darkroom } from "./darkroom.svelte.ts";
  import { stageLabel } from "./darkroom.ts";
  import Filmstrip from "./filmstrip.svelte";
  import DarkroomCanvas from "./darkroom-canvas.svelte";
  import CropControls from "./crop-controls.svelte";
  import ExternalControls from "./external-controls.svelte";
  import RepairControls from "./repair-controls.svelte";
  import Review from "./review.svelte";
  import Versions from "./versions.svelte";

  let { context }: { context: EditorContext } = $props();
  const workspace = useWorkspace();
  const room = new Darkroom(untrack(() => context));
  const repair = room.repair;
  const tabs = [
    ["crop", m.dark_crop],
    ["external", m.dark_external],
    ["ai", m.dark_ai],
  ] as const;
  const status = $derived(repair.status);
  const failed = $derived(status?.items.filter((r) => r.state === "failed").length ?? 0);
  const uncertain = $derived(status?.items.filter((r) => r.uncertain).length ?? 0);
  const canClose = $derived(!room.busy && !repair.running && !room.external.busy);
  const warning = $derived(
    room.error || repair.error || (room.current?.conflict ? m.ai_note_image_original_changed() : ""),
  );
  useOverlay(() => true, { id: "image-editor" });
  function close() {
    if (canClose) workspace.editor = null;
  }
  function openPending() {
    const next = room.reviewing.find((a) => a.asset_id === room.id) ?? room.reviewing[0];
    if (!next) return;
    room.query = "";
    room.scope = "pending";
    room.choose(next.asset_id);
  }
</script>

<svelte:window
  onfocus={() => {
    if (room.external.copy) void room.external.read();
  }}
/>
<Dialog.Root
  open={true}
  onOpenChange={(v) => {
    if (!v) close();
  }}
>
  <Dialog.Content
    showCloseButton={false}
    class="top-0 left-0 flex h-dvh w-screen max-w-none translate-x-0 flex-col gap-0 overflow-hidden rounded-none bg-bg0 p-0"
    data-testid="ai-editor"
    onEscapeKeydown={(e) => {
      if (!canClose) e.preventDefault();
    }}
    onInteractOutside={(e) => e.preventDefault()}
  >
    <header class="flex h-12 shrink-0 items-center gap-3 border-b border-line bg-bg1 px-4">
      <Dialog.Title class="flex shrink-0 items-center gap-2 text-sm font-medium">
        <Brush class="size-4" />{m.ai_studio()}
      </Dialog.Title>
      <Dialog.Description class="min-w-0 truncate text-xs text-fg3" title={m.ai_private_hint()}>
        {room.current ? m.dark_current({ name: room.current.name }) : context.name ?? m.ai_private()}
      </Dialog.Description>
      <div class="ml-auto flex shrink-0 items-center gap-2 text-xs text-fg2">
        {#if repair.running}
          <span role="status" data-testid="edit-progress" class="tabular-nums">
            {repair.current ? stageLabel(repair.current) : m.dark_waiting()} · {repair.done}/{status?.items.length ??
              room.queue.length}
          </span>
          {#if status}<span class="text-fg3 tabular-nums">
              {m.dark_requests({ count: status.requests, max: status.max_requests })}
            </span>{/if}
          <Button
            variant="outline"
            size="sm"
            data-testid="edit-stop"
            disabled={repair.stopping || status?.state === "stopping"}
            onclick={() => repair.stop()}
          >
            <Square />{m.ai_stop()}
          </Button>
        {:else}
          {#if status?.request_id && room.queue.length}
            <span class="text-2xs text-fg2 tabular-nums" data-testid="edit-summary" role="status">
              {status.state === "stopped" ? m.dark_stopped() : m.dark_done()} · {m.dark_requests({
                count: status.requests,
                max: status.max_requests,
              })}{#if failed}
                · <span class="text-warn">{m.dark_fail_count({ count: failed })}</span>{/if}
              {#if uncertain} · <span class="text-warn">{m.dark_uncertain_count({ n: uncertain })}</span>{/if}
            </span>
          {/if}
          {#if room.marked.length}<Button
              variant="outline"
              size="sm"
              disabled={room.locked}
              onclick={() => room.decide("adopt", undefined, true)}
              data-testid="review-bulk"
            >
              {m.ai_bulk({ count: room.marked.length })}
            </Button>{/if}
          {#if room.pendingCount}<Button
              variant="outline"
              size="sm"
              disabled={room.locked}
              onclick={openPending}
              data-testid="dark-pending"
            >
              {m.dark_pending_versions({ n: room.pendingCount })}
            </Button>{/if}
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={m.ai_refresh()}
            title={m.ai_refresh()}
            disabled={room.locked}
            onclick={() => {
              room.error = repair.error = "";
              void room.refresh();
              void repair.loadServices();
            }}
          >
            <RefreshCw />
          </Button>
        {/if}
        <Button
          variant="ghost"
          size="icon"
          disabled={!canClose}
          aria-label={m.common_close()}
          onclick={close}
          data-testid="editor-close"
        >
          <X />
        </Button>
      </div>
    </header>
    <div
      class="ai-form grid min-h-0 flex-1 grid-cols-[clamp(170px,17vw,256px)_minmax(0,1fr)_clamp(273px,23vw,354px)] text-xs"
    >
      <Filmstrip {room} />
      <DarkroomCanvas {room} />
      <aside class="flex min-h-0 min-w-0 flex-col border-l border-line bg-bg1" aria-label={m.ai_private()}>
        <nav class="flex min-h-11 shrink-0 items-stretch gap-1 border-b border-line px-2" aria-label={m.ai_studio()}>
          {#each tabs as [key, label]}
            <button
              class="flex-1 border-b-2 border-transparent px-1 py-1 text-xs text-fg2 hover:text-fg aria-pressed:border-gold aria-pressed:text-fg disabled:opacity-50"
              aria-pressed={!room.review && room.tab === key}
              data-testid={"ai-tab-" + key}
              disabled={room.locked}
              onclick={() => room.edit(key)}
            >
              {label()}
            </button>
          {/each}
        </nav>
        {#if warning}
          <p class="border-b border-line px-4 py-2 leading-relaxed text-warn" role="alert" data-testid="dark-warning">
            {warning}
          </p>
        {:else if room.notice}
          <p class="border-b border-line px-4 py-2 leading-relaxed text-ok" role="status" data-testid="dark-notice">
            {room.notice}
          </p>
        {/if}
        {#key room.id + room.reviewID + room.tab}
          <div class="min-h-0 flex-1 space-y-5 overflow-y-auto p-4 leading-relaxed text-fg2 [@media(max-height:700px)]:p-2.5 [@media(max-height:700px)]:leading-normal">
            {#if room.review}<Review {room} version={room.review} />
            {:else if room.tab === "ai"}<RepairControls {room} />
            {:else if room.tab === "external"}<ExternalControls {room} />
            {:else}<CropControls {room} />{/if}
            <Versions {room} />
          </div>
        {/key}
        <p class="shrink-0 border-t border-line px-4 py-2.5 text-2xs leading-relaxed text-fg3 [@media(max-height:700px)]:p-2 [@media(max-height:700px)]:leading-snug">{m.ai_private_hint()}</p>
      </aside>
    </div>
  </Dialog.Content>
</Dialog.Root>
