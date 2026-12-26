<script lang="ts">
  import ArrowUpToLineIcon from "@lucide/svelte/icons/arrow-up-to-line";
  import CircleCheckIcon from "@lucide/svelte/icons/circle-check";
  import MergeIcon from "@lucide/svelte/icons/merge";
  import PencilIcon from "@lucide/svelte/icons/pencil";
  import PlusIcon from "@lucide/svelte/icons/plus";
  import XIcon from "@lucide/svelte/icons/x";

  import { TAG_TEXT_CLASS } from "#lib/components/captions/tag-colors.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { dedupe, parseTagInput, tagCategory, type CategoryLookup, type SelectionSummary, type SelectionTag } from "#lib/domain/captions.ts";
  import type { OpDraft } from "#lib/domain/studio.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";
  import type { StudioItem } from "./caption-studio.svelte";

  let {
    summary, scope, item, categoryOf, approved, locked, addInput = $bindable(null), onop, onedit, onapprove,
  }: {
    summary: SelectionSummary;
    scope: "selection" | "results" | "current";
    item?: StudioItem;
    categoryOf: CategoryLookup | undefined;
    approved: number;
    locked: boolean;
    addInput?: HTMLInputElement | null;
    onop: (draft: Partial<OpDraft>) => void;
    onedit: (tags: string[]) => Promise<boolean>;
    onapprove?: (approve: boolean) => void;
  } = $props();

  const PARTIAL_ROWS = 60;
  let adding = $state("");
  let showAll = $state(false);
  let view = $state<"tags" | "text" | "tools">("tags");
  const views = $derived([
    { value: "tags" as const, label: m.studio_triage_tags() },
    { value: "text" as const, label: m.studio_triage_text() },
    { value: "tools" as const, label: m.studio_distill_mode_distill() },
  ]);
  const placeholder = $derived(item ? m.studio_triage_add() : m.studio_add_placeholder());
  const partial = $derived(showAll ? summary.partial : summary.partial.slice(0, PARTIAL_ROWS));
  const tone = (tag: string) => TAG_TEXT_CLASS[tagCategory(tag, categoryOf)];

  // A draft belongs to one image. Its controls stay in place when the saved version changes.
  const currentId = $derived(item?.asset_id);
  $effect(() => {
    void currentId;
    adding = "";
  });

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (locked) return;
    if (!item) {
      if (!adding.trim()) return;
      onop({ kind: "add", tags: adding });
      adding = "";
      return;
    }
    const tags = parseTagInput(adding);
    if (!tags.length) {
      addInput?.blur();
      return;
    }
    const next = dedupe([...item.tags, ...tags]);
    if (next.length === item.tags.length || await onedit(next)) adding = "";
  }
</script>

{#snippet action(label: string, onclick: () => void, Icon: typeof XIcon, testid: string)}
  <button type="button" class="flex size-6 items-center justify-center rounded-sm text-fg3 hover:bg-bg3 hover:text-fg"
    aria-label={label} title={label} data-action={testid} disabled={locked} {onclick}>
    <Icon class="size-3.5" />
  </button>
{/snippet}

{#snippet tagRow(entry: SelectionTag)}
  <li class="group/row relative flex min-h-control items-center gap-1 border-b border-line text-sm" data-tag={entry.tag} data-count={entry.count} data-all={entry.all}>
    <span class={cn("min-w-0 flex-1 wrap-anywhere", tone(entry.tag))}>{entry.tag}</span>
    {#if summary.total > 1}
      <span class="text-xs text-fg3 tabular-nums">{entry.count}/{summary.total}</span>
    {/if}
    <span class="flex shrink-0 items-center">
      {#if !entry.all}
        {@render action(m.studio_tag_add_all({ tag: entry.tag }), () => onop({ kind: "add", tags: entry.tag }), PlusIcon, "add")}
      {/if}
      {@render action(m.studio_tag_pin({ tag: entry.tag }), () => onop({ kind: "pin", tags: entry.tag }), ArrowUpToLineIcon, "pin")}
      {@render action(m.studio_tag_replace({ tag: entry.tag }), () => onop({ kind: "replace", from: entry.tag }), PencilIcon, "replace")}
      {@render action(m.studio_tag_merge({ tag: entry.tag }), () => onop({ kind: "merge", tags: entry.tag }), MergeIcon, "merge")}
      {@render action(m.studio_tag_remove({ tag: entry.tag }), () => onop({ kind: "remove", tags: entry.tag }), XIcon, "remove")}
    </span>
  </li>
{/snippet}

<div class="flex min-h-0 min-w-0 flex-1 flex-col" data-testid="studio-inspector">
  {#if !item && !summary.total}
    <p class="p-4 text-xs text-fg2" data-testid="studio-inspector-empty">{m.studio_inspector_empty()}</p>
  {:else}
    <div class="flex flex-none flex-col gap-2 border-b border-line px-3 py-3">
      <div class="flex items-center gap-2">
        <h3 class="min-w-0 flex-1 truncate text-sm font-semibold" data-testid="studio-inspector-title" data-scope={scope} data-count={summary.total} title={item?.name}>
          {item ? item.name : scope === "selection" ? m.studio_inspector_selection({ count: summary.total }) : m.studio_inspector_results({ count: summary.total })}
        </h3>
        {#if onapprove && item && approved}
          <span class="flex items-center gap-1 text-xs text-ok" data-testid="studio-triage-approved"><CircleCheckIcon class="size-3.5" />{m.studio_approved()}</span>
        {:else if onapprove && !item}
          <span class="text-xs text-fg2 tabular-nums">{m.studio_inspector_approved({ count: approved, total: summary.total })}</span>
        {/if}
      </div>
      {#if item}
        <div class="flex items-center justify-between gap-1">
          <Segmented label={m.studio_inspector_current()} options={views} value={view} onchange={(next) => (view = next)} size="sm" data-testid="studio-triage-view" />
          <span class="text-xs text-fg2 tabular-nums">{item.tags.length}</span>
        </div>
      {/if}
      <form onsubmit={submit} class="flex items-center gap-2">
        <Input bind:ref={addInput} bind:value={adding} disabled={locked} class="h-control min-w-0 text-sm"
          {placeholder} aria-label={placeholder} data-testid={item ? "studio-triage-add" : "studio-add"}
          onkeydown={(event) => {
            if (event.key === "Escape" && adding) {
              event.stopPropagation();
              adding = "";
            }
          }} />
        <Kbd>T</Kbd>
      </form>
    </div>

    {#if item && view !== "tools"}
      {#key item.asset_id}
        {@const current = item}
        <div class="min-h-0 flex-1 overflow-y-auto p-3">
          {#if view === "text"}
            <p class="text-sm leading-6 wrap-anywhere whitespace-pre-wrap text-fg2" data-testid="studio-triage-text">{current.text || m.studio_triage_no_tags()}</p>
          {:else}
            <ul class="flex flex-wrap gap-1" data-testid="studio-triage-tags" aria-busy={locked}>
              {#each current.tags as tag (tag)}
                <li class={cn("flex min-h-7 max-w-full items-center gap-1 rounded-sm border border-line2 pl-2 text-sm", tone(tag))} data-tag={tag}>
                  <span class="min-w-0 wrap-anywhere">{tag}</span>
                  <button type="button" class="flex size-6 shrink-0 items-center justify-center rounded-sm text-fg3 hover:bg-bg3 hover:text-fg disabled:opacity-40"
                    aria-label={m.studio_tag_remove({ tag })} disabled={locked}
                    onclick={() => void onedit(current.tags.filter((value) => value !== tag))}>
                    <XIcon class="size-3.5" />
                  </button>
                </li>
              {:else}
                <li class="text-xs text-fg3">{m.studio_triage_no_tags()}</li>
              {/each}
            </ul>
          {/if}
        </div>
      {/key}
    {:else}
      <div class="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-3">
        <section class="flex flex-col gap-1" data-testid="studio-tags-all">
          {#if !item}<h4 class="text-xs font-medium text-fg2">{m.studio_inspector_all({ count: summary.all.length })}</h4>{/if}
          <ul>{#each summary.all as entry (entry.tag)}{@render tagRow(entry)}{/each}</ul>
        </section>
        {#if summary.partial.length}
          <section class="flex flex-col gap-1" data-testid="studio-tags-partial">
            <h4 class="text-xs font-medium text-fg2">{m.studio_inspector_partial({ count: summary.partial.length })}</h4>
            <ul>{#each partial as entry (entry.tag)}{@render tagRow(entry)}{/each}</ul>
            {#if summary.partial.length > PARTIAL_ROWS}
              <button type="button" class="self-start text-xs text-fg2 hover:text-fg" onclick={() => (showAll = !showAll)}>
                {showAll ? m.studio_show_less() : m.studio_show_more({ count: summary.partial.length - PARTIAL_ROWS })}
              </button>
            {/if}
          </section>
        {/if}
      </div>
      <div class="flex flex-none flex-wrap gap-2 border-t border-line px-3 py-2" data-testid="studio-inspector-actions">
        <Button variant="outline" size="sm" disabled={locked || !summary.total} onclick={() => onop({ kind: "replace" })}>{m.studio_op_replace()}…</Button>
        <Button variant="outline" size="sm" disabled={locked || !summary.total} onclick={() => onop({ kind: "merge" })}>{m.studio_op_merge()}…</Button>
        {#if onapprove && summary.total}
          {#if approved < summary.total}
            <Button variant="outline" size="sm" disabled={locked} onclick={() => onapprove(true)} data-testid="studio-approve">
              {m.studio_approve()} {#if scope === "selection"}<Kbd>A</Kbd>{/if}
            </Button>
          {:else}
            <Button variant="ghost" size="sm" disabled={locked} onclick={() => onapprove(false)} data-testid="studio-unapprove">
              {m.studio_unapprove()}
            </Button>
          {/if}
        {/if}
      </div>
    {/if}
  {/if}
</div>
