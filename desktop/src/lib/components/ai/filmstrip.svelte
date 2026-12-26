<script lang="ts">
  import { untrack } from "svelte";
  import { m } from "#lib/paraglide/messages.js";
  import { Button } from "#lib/components/ui/button/index.ts";
  import Layers from "@lucide/svelte/icons/layers";
  import type { Darkroom } from "./darkroom.svelte.ts";
  import { stageLabel } from "./darkroom.ts";
  let { room }: { room: Darkroom } = $props();
  const repairMode = $derived(room.tab === "ai" && !room.review && !room.repair.running);
  let scroller = $state<HTMLElement>();
  $effect(() => {
    const id = room.id;
    void room.scope;
    void room.query;
    return untrack(() => {
      room.page = Math.max(0, Math.floor(room.rows.findIndex((a) => a.asset_id === id) / room.pageSize));
      const frame = requestAnimationFrame(() => {
        const el = scroller?.querySelector<HTMLElement>("[aria-current='true']");
        if (el) el.scrollIntoView({ block: "nearest" });
        else scroller?.scrollTo(0, 0);
      });
      return () => cancelAnimationFrame(frame);
    });
  });
</script>

<aside class="flex min-h-0 flex-col border-r border-line bg-bg1" aria-label={m.dark_film()}>
  <div class="space-y-2 border-b border-line p-3">
    <select aria-label={m.dark_film()} bind:value={room.scope} data-testid="dark-scope">
      {#if room.incoming.length}<option value="incoming">{m.dark_incoming()} · {room.incoming.length}</option>{/if}
      <option value="all">{m.dark_all()} · {room.members.length}</option>
      <option value="selected">{m.dark_selected()} · {room.selected.length}</option>
      {#if room.queue.length}<option value="queue">{m.dark_queue()} · {room.queue.length}</option>{/if}
      <option value="edited">{m.dark_edited()} · {room.edited.length}</option>
      <option value="pending">{m.dark_pending_images()} · {room.reviewing.length}</option>
    </select>
    <input
      type="search"
      placeholder={m.ai_search()}
      aria-label={m.ai_search()}
      bind:value={room.query}
      data-testid="dark-search"
    />
    {#if repairMode}
      <div class="flex flex-wrap items-center justify-between gap-1 text-2xs text-fg2 tabular-nums">
        <span>{m.dark_picked({ n: room.selected.length })}</span>
        <Button
          size="xs"
          variant="ghost"
          disabled={room.locked || (!room.selected.length && !room.visible.length)}
          onclick={() => room.select(room.selected.length ? [] : room.visible.map((a) => a.asset_id))}
          data-testid="dark-select-page"
        >
          {room.selected.length ? m.studio_clear_selection() : m.dark_select_page()}
        </Button>
      </div>
      {#if room.hiddenSelected}
        <button
          class="text-left text-2xs text-warn underline-offset-2 hover:underline"
          data-testid="dark-show-selected"
          onclick={() => {
            room.scope = "selected";
            room.query = "";
            room.page = 0;
          }}
        >
          {m.dark_show_selected()}
        </button>
      {:else if room.followCurrent && room.current}
        <p class="text-2xs text-fg3">{m.dark_follow()}</p>
      {/if}
    {/if}
  </div>
  <div class="min-h-0 flex-1 overflow-auto py-1" bind:this={scroller}>
    {#each room.visible as row (row.asset_id)}
      {@const id = row.asset_id}
      {@const item = room.repair.byAsset.get(id)}
      {@const info =
        item &&
        (room.repair.running ||
          item.state === "failed" ||
          item.state === "stopped" ||
          row.pending)
          ? stageLabel(item)
          : ""}
      <div
        class="flex items-center gap-1.5 border-l-2 border-transparent px-2 hover:bg-bg2 aria-[current=true]:border-gold aria-[current=true]:bg-bg3"
        aria-current={id === room.id ? "true" : "false"}
      >
        {#if repairMode}
          <input
            type="checkbox"
            aria-label={m.ai_select_image({ name: row.name })}
            data-testid="dark-pick"
            disabled={room.locked}
            checked={room.checked.has(id)}
            onchange={() => room.toggle(id)}
          />
        {/if}
        <button
          class="flex min-w-0 flex-1 items-center gap-2 py-2 text-left"
          title={row.name}
          disabled={room.busy || room.external.busy || !!room.external.copy}
          data-testid="dark-image"
          onclick={() => room.choose(id)}
        >
          <img
            class="size-11 shrink-0 rounded-sm bg-bg0 object-contain min-[1280px]:size-14"
            src={room.url(id, true)}
            alt=""
            crossorigin="anonymous"
            loading="lazy"
          />
          <span class="min-w-0 flex-1">
            <span class="block truncate leading-5 text-fg">{row.name}</span>
            <span class="flex flex-wrap items-center gap-x-1.5 text-2xs leading-4 text-fg3">
              {#if row.version_id}<span class="flex items-center gap-1 text-fg2">
                  <Layers class="size-3" />{m.dark_edited()}
                </span>{:else}{m.ai_before()}{/if}
              {#if row.conflict}<span class="text-warn">{m.dark_changed()}</span>
              {:else if info}<span
                  class:text-warn={item?.state === "risk" || item?.state === "failed"}
                  class:text-info={room.repair.running && item?.state !== "risk" && item?.state !== "failed"}
                >
                  {info}
                </span>
              {:else if row.pending}<span class="text-gold">{m.ai_review_queue()} {row.pending}</span>
              {:else if row.width && row.height}<span class="tabular-nums">{row.width} × {row.height}</span>{/if}
              {#if item?.uncertain}<span class="text-warn">{m.dark_uncertain()}</span>{/if}
            </span>
          </span>
        </button>
      </div>
    {:else}{#if !room.loading}
        <p class="px-4 py-6 text-center leading-relaxed text-fg3">{m.ai_no_images()}</p>
      {/if}{/each}
  </div>
  {#if room.pageCount > 1}
    <div class="flex items-center justify-between border-t border-line p-2 text-2xs text-fg2">
      <Button
        size="xs"
        variant="ghost"
        disabled={!room.activePage}
        onclick={() => {
          room.page = room.activePage - 1;
          scroller?.scrollTo(0, 0);
        }}
      >
        {m.dark_back()}
      </Button>
      {room.activePage + 1} / {room.pageCount}
      <Button
        size="xs"
        variant="ghost"
        disabled={room.activePage >= room.pageCount - 1}
        onclick={() => {
          room.page = room.activePage + 1;
          scroller?.scrollTo(0, 0);
        }}
      >
        {m.dark_more()}
      </Button>
    </div>
  {/if}
</aside>
