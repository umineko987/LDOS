<script lang="ts">
  import BanIcon from "@lucide/svelte/icons/ban";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import XIcon from "@lucide/svelte/icons/x";
  import type { Snippet } from "svelte";

  import type { DatasetKind } from "#lib/api/queries/datasets.ts";
  import { TAG_CATEGORY_LABEL, TAG_TEXT_CLASS } from "#lib/components/captions/tag-colors.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { parseTagInput, type FrequencyTable, type TagCategory, type TagCount } from "#lib/domain/captions.ts";
  import {
    distillFromFrequencyTable,
    type CooccurrenceBand,
    type DistillTag,
    type PruneReason,
  } from "#lib/domain/distill.ts";
  import { queryTagState, type ParsedQuery } from "#lib/domain/tag-query.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import { getDistillContext } from "./distill-context.ts";

  // 左栏：当前结果里的标签频率，按类别分组、用类别颜色；触发词单独钉在最前（金色描边）。
  // 数据集模式下支持切换到「特征提纯」分层视图（按共现率与 dataset.kind 建议清理，支持一键黑名单与批量删除）。
  let {
    table,
    query,
    blacklist,
    ontoggle,
    onblacklist,
    gallery = false,
    datasetKind,
    settings,
  }: {
    table: FrequencyTable;
    query: ParsedQuery;
    blacklist: readonly string[];
    ontoggle: (tag: string, negate: boolean) => void;
    onblacklist: (tag: string) => void;
    gallery?: boolean;
    datasetKind?: DatasetKind;
    settings?: Snippet;
  } = $props();

  const distillCtx = getDistillContext();
  const effectiveKind = $derived(gallery ? undefined : (datasetKind ?? distillCtx?.datasetKind));

  const GROUP_ROWS = 40;
  let mode = $state<"categories" | "distill">("categories");
  let expanded = $state<ReadonlySet<TagCategory>>(new Set());
  let adding = $state("");
  let userChecks = $state<ReadonlyMap<string, boolean>>(new Map());

  const banned = $derived(new Set(blacklist));
  const maxCount = $derived.by(() => {
    let best = table.trigger?.count ?? 0;
    for (const group of table.groups) {
      if (group.rows[0] && group.rows[0].count > best) best = group.rows[0].count;
    }
    return Math.max(1, best);
  });

  const distill = $derived(
    effectiveKind
      ? distillFromFrequencyTable(table, {
          kind: effectiveKind,
          triggerWord: table.trigger?.tag ?? "",
          blacklist,
        })
      : null,
  );

  function isChecked(entry: DistillTag): boolean {
    if (entry.protectedTrigger) return false;
    return userChecks.get(entry.tag) ?? (entry.recommended && !entry.blacklisted);
  }

  const allDistillTags = $derived(
    distill ? [...distill.bands.core, ...distill.bands.variable, ...distill.bands.mid, ...distill.bands.tail] : [],
  );
  const checkedTags = $derived(allDistillTags.filter((entry) => isChecked(entry)).map((entry) => entry.tag));
  const checkedToBlacklist = $derived(checkedTags.filter((tag) => !banned.has(tag)));

  function toggleDistillTag(tag: string, next: boolean) {
    const updated = new Map(userChecks);
    updated.set(tag, next);
    userChecks = updated;
  }

  function resetToRecommended() {
    userChecks = new Map();
  }

  function applyDistillBlacklist() {
    if (!checkedToBlacklist.length) return;
    if (distillCtx?.onaddBlacklist) {
      distillCtx.onaddBlacklist(checkedToBlacklist);
    } else {
      for (const tag of checkedToBlacklist) onblacklist(tag);
    }
    const updated = new Map(userChecks);
    for (const tag of checkedToBlacklist) updated.delete(tag);
    userChecks = updated;
  }

  function applyDistillRemove() {
    if (!checkedTags.length || !distillCtx?.onbatchRemove) return;
    distillCtx.onbatchRemove(checkedTags);
  }

  function expand(category: TagCategory) {
    expanded = new Set([...expanded, category]);
  }

  function addBlacklist(event: SubmitEvent) {
    event.preventDefault();
    for (const tag of parseTagInput(adding)) if (!banned.has(tag)) onblacklist(tag);
    adding = "";
  }

  const modeOptions = $derived([
    { value: "categories" as const, label: m.studio_distill_mode_categories() },
    { value: "distill" as const, label: m.studio_distill_mode_distill() },
  ]);

  const BAND_LABEL: Readonly<Record<CooccurrenceBand, () => string>> = {
    core: m.studio_distill_band_core,
    variable: m.studio_distill_band_variable,
    mid: m.studio_distill_band_mid,
    tail: m.studio_distill_band_tail,
  };

  const REASON_LABEL: Readonly<Record<PruneReason, () => string>> = {
    inherent_character_trait: m.studio_distill_reason_inherent_character_trait,
    style_artist_tag: m.studio_distill_reason_style_artist_tag,
    core_concept_trait: m.studio_distill_reason_core_concept_trait,
    noisy_meta: m.studio_distill_reason_noisy_meta,
    watermark_credit: m.studio_distill_reason_watermark_credit,
  };

  const KIND_HINT: Readonly<Record<DatasetKind, () => string>> = {
    character: m.studio_distill_hint_character,
    style: m.studio_distill_hint_style,
    concept: m.studio_distill_hint_concept,
  };

  const KIND_LABEL: Readonly<Record<DatasetKind, () => string>> = {
    character: m.dataset_kind_character,
    style: m.dataset_kind_style,
    concept: m.dataset_kind_concept,
  };

  const BAND_ORDER: readonly CooccurrenceBand[] = ["core", "variable", "mid", "tail"];
</script>

{#snippet row(entry: TagCount, tone: string, trigger = false)}
  {@const state = queryTagState(query, entry.tag)}
  {@const isBanned = banned.has(entry.tag)}
  <li
    class={cn(
      "group/row relative flex h-6 items-center gap-1 overflow-hidden rounded-sm pr-1 pl-2 text-xs transition-colors hover:bg-bg2/70",
      trigger && "border border-gold/75 bg-gold-12/35",
      state === "include" && "bg-bg3",
      state === "exclude" && "bg-danger-12",
    )}
    data-tag={entry.tag}
    data-count={entry.count}
    data-state={state ?? undefined}
  >
    {#if !state && !trigger}
      <span
        aria-hidden="true"
        class="pointer-events-none absolute inset-y-0.5 left-0 w-full origin-left rounded-[3px] bg-bg2/80"
        style:transform="scaleX({Math.min(1, entry.count / maxCount)})"
      ></span>
    {/if}
    <button
      type="button"
      class={cn("relative min-w-0 flex-1 truncate text-left", tone, isBanned && "text-fg3 line-through")}
      title={m.studio_freq_toggle()}
      onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
    >
      {#if state === "exclude"}−{/if}{entry.tag}
    </button>
    <span class="relative font-mono text-2xs text-fg3 tabular-nums">{entry.count}</span>
    {#if !trigger}
      <button
        type="button"
        class={cn(
          "relative flex size-5 items-center justify-center rounded-sm text-fg3 opacity-0 group-hover/row:opacity-100 hover:text-fg focus-visible:opacity-100",
          isBanned && "text-danger opacity-100",
        )}
        aria-label={isBanned ? m.studio_blacklist_remove({ tag: entry.tag }) : m.studio_blacklist_add({ tag: entry.tag })}
        aria-pressed={isBanned}
        onclick={() => onblacklist(entry.tag)}
      >
        <BanIcon class="size-3" />
      </button>
    {/if}
  </li>
{/snippet}

<div class="flex min-h-0 flex-1 flex-col" data-testid="studio-frequency">
  {#if effectiveKind}
    <div class="flex flex-none items-center justify-between gap-2 border-b border-line px-3 py-2">
      <Segmented
        options={modeOptions}
        value={mode}
        onchange={(next) => (mode = next)}
        label={m.studio_distill_title()}
        size="sm"
        data-testid="studio-freq-mode"
      />
      {#if distill && distill.counts.pendingRecommended > 0}
        <span class="font-mono text-2xs text-warn tabular-nums" data-testid="studio-distill-badge">
          {m.studio_distill_recommend_count({ count: distill.counts.pendingRecommended })}
        </span>
      {/if}
    </div>
  {/if}

  {#if effectiveKind && distill && mode === "distill"}
    <div class="flex min-h-0 flex-1 flex-col gap-2.5 overflow-y-auto px-3 py-3" data-testid="studio-distill-pane">
      <p class="px-1 text-2xs leading-4 text-fg2">{KIND_HINT[effectiveKind]()}</p>

      <div class="flex flex-col gap-1.5 rounded-md border border-line bg-bg1/70 p-2">
        <div class="flex items-center justify-between gap-1">
          <span class="text-2xs font-medium text-fg2">
            {m.studio_distill_summary({
              kind: KIND_LABEL[effectiveKind](),
              core: distill.counts.core,
              variable: distill.counts.variable,
              tail: distill.counts.tail,
            })}
          </span>
          <button
            type="button"
            class="text-2xs text-fg3 hover:text-fg"
            onclick={resetToRecommended}
            data-testid="studio-distill-reset"
          >
            {m.studio_distill_select_recommended()}
          </button>
        </div>

        <div class="flex flex-col gap-1.5">
          <Button
            variant="outline"
            size="xs"
            class="w-full justify-start"
            disabled={!checkedToBlacklist.length}
            onclick={applyDistillBlacklist}
            data-testid="studio-distill-blacklist"
          >
            <BanIcon class="size-3" />
            {m.studio_distill_add_blacklist({ count: checkedToBlacklist.length })}
          </Button>
          {#if distillCtx?.onbatchRemove}
            <Button
              variant="outline"
              size="xs"
              class="w-full justify-start"
              disabled={!checkedTags.length}
              onclick={applyDistillRemove}
              data-testid="studio-distill-remove"
            >
              <Trash2Icon class="size-3" />
              {m.studio_distill_batch_remove({ count: checkedTags.length })}
            </Button>
          {/if}
        </div>
      </div>

      {#if allDistillTags.length === 0}
        <p class="px-1 text-xs text-fg3">{m.studio_distill_empty()}</p>
      {:else}
        {#each BAND_ORDER as band (band)}
          {@const rows = distill.bands[band]}
          {#if rows.length > 0}
            <section class="flex flex-col gap-1" data-distill-band={band}>
              <h3 class="flex items-baseline gap-1.5 px-1 text-2xs font-medium text-fg3">
                <span>{BAND_LABEL[band]()}</span>
                <span class="font-mono tabular-nums">{rows.length}</span>
              </h3>
              <ul class="flex flex-col gap-0.5">
                {#each rows as entry (entry.tag)}
                  {@const checked = isChecked(entry)}
                  {@const pct = Math.round(entry.ratio * 100)}
                  <li
                    class={cn(
                      "flex items-center gap-1.5 rounded-sm px-1.5 py-1 text-xs hover:bg-bg2/70",
                      entry.protectedTrigger && "border border-gold/75 bg-gold-12/35",
                      entry.recommended && !entry.blacklisted && !entry.protectedTrigger && "bg-warn-12/40",
                    )}
                    data-distill-tag={entry.tag}
                    data-recommended={entry.recommended ? "true" : undefined}
                  >
                    <Checkbox
                      {checked}
                      disabled={entry.protectedTrigger}
                      aria-label={entry.tag}
                      onCheckedChange={(next) => toggleDistillTag(entry.tag, next === true)}
                    />
                    <div class="flex min-w-0 flex-1 flex-col">
                      <button
                        type="button"
                        class={cn(
                          "truncate text-left",
                          TAG_TEXT_CLASS[entry.category],
                          entry.blacklisted && "text-fg3 line-through",
                        )}
                        title={m.studio_freq_toggle()}
                        onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
                      >
                        {entry.tag}
                      </button>
                      {#if entry.protectedTrigger}
                        <span class="text-2xs text-gold">{m.studio_distill_protected()}</span>
                      {:else if entry.reason}
                        <span class="text-2xs text-warn">{REASON_LABEL[entry.reason]()}</span>
                      {/if}
                    </div>
                    <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                  </li>
                {/each}
              </ul>
            </section>
          {/if}
        {/each}
      {/if}
    </div>
  {:else}
    <div class="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-3 py-3">
      <p class="px-2 text-2xs text-fg3">{m.studio_freq_total({ count: table.total })}</p>
      {#if effectiveKind && distill && distill.counts.pendingRecommended > 0}
        <button
          type="button"
          class="flex items-center gap-1.5 rounded-md border border-line2 bg-bg1/70 px-2.5 py-1.5 text-left text-2xs text-fg2 transition-colors hover:border-line3 hover:text-fg"
          onclick={() => (mode = "distill")}
          data-testid="studio-distill-open"
        >
          <SparklesIcon class="size-3.5 flex-none text-warn" />
          <span class="min-w-0 flex-1 truncate">
            {m.studio_distill_summary({
              kind: KIND_LABEL[effectiveKind](),
              core: distill.counts.core,
              variable: distill.counts.variable,
              tail: distill.counts.tail,
            })}
          </span>
          <span class="font-mono text-warn tabular-nums">{distill.counts.pendingRecommended}</span>
        </button>
      {/if}
      {#if table.trigger}
        <ul data-testid="studio-trigger">{@render row(table.trigger, "text-tag-character", true)}</ul>
      {/if}
      {#each table.groups as group (group.category)}
        {@const open = expanded.has(group.category)}
        <section class="flex flex-col gap-0.5" data-category={group.category}>
          <h3 class={cn("flex items-baseline gap-2 px-2 text-2xs font-medium", TAG_TEXT_CLASS[group.category])}>
            {TAG_CATEGORY_LABEL[group.category]()}
            <span class="font-normal text-fg3">{group.rows.length}</span>
          </h3>
          <ul class="flex flex-col">
            {#each open ? group.rows : group.rows.slice(0, GROUP_ROWS) as entry (entry.tag)}
              {@render row(entry, TAG_TEXT_CLASS[group.category])}
            {/each}
          </ul>
          {#if !open && group.rows.length > GROUP_ROWS}
            <button type="button" class="self-start px-2 text-2xs text-fg3 hover:text-fg" onclick={() => expand(group.category)}>
              {m.studio_freq_more({ count: group.rows.length - GROUP_ROWS })}
            </button>
          {/if}
        </section>
      {:else}
        <p class="px-2 text-xs text-fg3">{m.studio_freq_empty()}</p>
      {/each}
    </div>
  {/if}

  <section class="flex flex-none flex-col gap-1.5 border-t border-line px-3 py-2.5" data-testid="studio-blacklist">
    <h3 class="px-2 text-2xs font-medium text-fg3">{gallery ? m.studio_gallery_blacklist() : m.studio_blacklist()}</h3>
    {#if !gallery}
      <p class="px-2 text-2xs text-fg3" data-testid="studio-blacklist-sync">{m.studio_blacklist_sync()}</p>
    {/if}
    {#if blacklist.length}
      <ul class="flex flex-wrap gap-1 px-1">
        {#each blacklist as tag (tag)}
          <li class="flex h-5 items-center gap-0.5 rounded-sm border border-line2 pr-0.5 pl-1.5 font-mono text-2xs text-fg2">
            {tag}
            <button
              type="button"
              class="flex size-4 items-center justify-center text-fg3 hover:text-fg"
              aria-label={m.studio_blacklist_remove({ tag })}
              onclick={() => onblacklist(tag)}
            >
              <XIcon class="size-3" />
            </button>
          </li>
        {/each}
      </ul>
    {:else}
      <p class="px-2 text-2xs text-fg3">{m.studio_blacklist_empty()}</p>
    {/if}
    <form class="px-1" onsubmit={addBlacklist}>
      <Input
        bind:value={adding}
        class="h-6 text-xs"
        placeholder={m.studio_blacklist_placeholder()}
        aria-label={m.studio_blacklist_placeholder()}
      />
    </form>
  </section>
  {@render settings?.()}
</div>
