<script lang="ts">
  import { m } from "#lib/paraglide/messages.js";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { captionDiff, selectable, type RewriteRow } from "./text-tools.ts";
  import { proseEditText } from "./prose.ts";
  import Pencil from "@lucide/svelte/icons/pencil";
  let {
    row,
    thumbnail,
    locked,
    onchange,
  }: { onchange: (value: Partial<RewriteRow>) => void; row: RewriteRow; thumbnail: string; locked: boolean } = $props();
  let editing = $state(false);
  const diff = $derived(captionDiff(row.original.text, row.revised));
  const done = $derived(["done", "skipped", "saved"].includes(row.state));
  function adjust(value: string) {
    const revised = proseEditText(row.original.text, value);
    onchange({ revised, checked: selectable({ ...row, revised }) });
  }
</script>

<article
  class="grid min-w-0 grid-cols-[4rem_minmax(0,1fr)] gap-3 border-b border-line py-4"
  data-testid="rewrite-row"
  data-state={row.state}
  data-asset={row.original.asset_id}
>
  <img
    crossorigin="anonymous"
    src={thumbnail}
    alt={row.original.name}
    loading="lazy"
    class="max-h-24 w-full rounded-sm object-contain"
  />
  <div class="min-w-0 space-y-2">
    <div class="flex min-w-0 items-center gap-2 text-xs">
      <label class="min-w-0 flex-1">
        <input
          aria-label={m.rewrite_select({ name: row.original.name })}
          type="checkbox"
          disabled={locked || !selectable(row)}
          checked={row.checked}
          onchange={(e) => onchange({ checked: e.currentTarget.checked })}
        /><span class="truncate font-medium" title={row.original.name}>{row.original.name}</span>
      </label>
      {#if row.state === "done"}
        {#if !row.revised.trim()}<span class="text-warn">{m.rewrite_warning()}</span>
        {:else if !selectable(row)}<span class="text-fg3">{m.rewrite_unchanged()}</span>{/if}
        <Button variant="ghost" size="sm" data-action="edit" disabled={locked} onclick={() => (editing = !editing)}>
          <Pencil />{editing ? m.rewrite_done() : m.rewrite_edit()}
        </Button>
      {:else if row.state === "working"}<span class="text-info">{m.rewrite_busy()}</span>
      {:else if row.state === "waiting"}<span class="text-fg3">{m.rewrite_waiting()}</span>
      {:else if row.state === "saved"}<span class="text-ok">{m.rewrite_saved()}</span>
      {:else if row.state === "skipped"}<span class="text-warn">{m.rewrite_skipped()}</span>{/if}
    </div>
    {#if done}
      <div class="grid grid-cols-2 gap-4 text-[13px] leading-5 max-[1080px]:grid-cols-1 max-[1080px]:gap-1.5">
        <div class="min-w-0">
          <div class="mb-1 text-2xs text-fg3">{m.prose_before()}</div>
          <p class="wrap-anywhere whitespace-pre-wrap text-fg2">
            {#each diff.left as span}{#if span.changed}<del
                  class="rounded-xs bg-danger-12 text-danger decoration-danger/60"
                >
                  {span.text}
                </del>{:else}{span.text}{/if}{/each}
          </p>
        </div>
        <div class="min-w-0">
          <div class="mb-1 text-2xs text-fg3">{m.prose_after()}</div>
          {#if editing && row.state === "done"}<textarea
              aria-label={m.rewrite_edit()}
              rows="4"
              value={row.revised}
              disabled={locked}
              oninput={(e) => adjust(e.currentTarget.value)}></textarea>
          {:else}<p class="wrap-anywhere whitespace-pre-wrap">
              {#each diff.right as span}{#if span.changed}<ins class="rounded-xs bg-ok-12 text-ok no-underline">
                    {span.text}
                  </ins>{:else}{span.text}{/if}{/each}
            </p>{/if}
        </div>
      </div>
    {:else}
      <p class="text-[13px] leading-5 wrap-anywhere whitespace-pre-wrap text-fg2">{row.original.text}</p>
    {/if}
    {#if row.reason}<p class="text-xs leading-5 text-warn">{row.reason}</p>{/if}
  </div>
</article>
