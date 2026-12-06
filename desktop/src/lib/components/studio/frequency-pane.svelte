<script lang="ts">
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import BanIcon from "@lucide/svelte/icons/ban";
  import CheckIcon from "@lucide/svelte/icons/check";
  import ExternalLinkIcon from "@lucide/svelte/icons/external-link";
  import FilterIcon from "@lucide/svelte/icons/filter";
  import ImageOffIcon from "@lucide/svelte/icons/image-off";
  import LockIcon from "@lucide/svelte/icons/lock";
  import ShieldAlertIcon from "@lucide/svelte/icons/shield-alert";
  import SlidersHorizontalIcon from "@lucide/svelte/icons/sliders-horizontal";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import WrenchIcon from "@lucide/svelte/icons/wrench";
  import XIcon from "@lucide/svelte/icons/x";
  import type { Snippet } from "svelte";

  import type { DatasetKind } from "#lib/api/queries/datasets.ts";
  import { TAG_CATEGORY_LABEL, TAG_TEXT_CLASS } from "#lib/components/captions/tag-colors.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as DropdownMenu from "#lib/components/ui/dropdown-menu/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import {
    normalizeTag,
    parseTagInput,
    type FrequencyTable,
    type TagCategory,
    type TagCount,
  } from "#lib/domain/captions.ts";
  import {
    distillSemanticTags,
    type AbsorbReason,
    type BiasGuardReason,
    type DistillInputTag,
    type HygieneReason,
    type SemanticDistillTag,
    type SubThresholdRepairItem,
  } from "#lib/domain/distill.ts";
  import {
    classifyTagSlot,
    LORA_SLOTS,
    type LoraSlot,
  } from "#lib/domain/knowledge-types.ts";
  import { queryTagState, type ParsedQuery } from "#lib/domain/tag-query.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import { getDistillContext } from "./distill-context.ts";
  import {
    biasGuardBackfillQuery,
    collectOnlineHref,
    otherNamesTooltip,
    primaryOtherName,
  } from "./semantic-helpers.ts";

  // 左栏：当前结果里的标签频率，按类别分组、用类别颜色；触发词单独钉在最前（金色描边）。
  // 数据集模式下支持切换到「特征提纯」四象限语义解耦视图：
  // 1) 应吸收进触发词（含三角互证漏检提示）
  // 2) 高频偏差保护（锁定，不可误删，支持去定向补采）
  // 3) 可变形态与同簇低置信漏标召回（弹窗审阅精确补标）
  // 4) 词表卫生与反模式整图排异严格分流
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
  const VARIABLE_PREVIEW_ROWS = 24;
  let mode = $state<"categories" | "distill">("categories");
  let expanded = $state<ReadonlySet<TagCategory>>(new Set());
  let showAllVariable = $state(false);
  let adding = $state("");
  let userChecks = $state<ReadonlyMap<string, boolean>>(new Map());
  let overrideScope = $state<"dataset" | "global">("dataset");
  let overridingTag = $state<string | null>(null);

  const banned = $derived(new Set(blacklist));
  const bannedNormalized = $derived(new Set(blacklist.map((item) => normalizeTag(item)).filter(Boolean)));
  const isTagBlacklisted = (tag: string) => banned.has(tag) || bannedNormalized.has(normalizeTag(tag));

  const maxCount = $derived.by(() => {
    let best = table.trigger?.count ?? 0;
    for (const group of table.groups) {
      if (group.rows[0] && group.rows[0].count > best) best = group.rows[0].count;
    }
    return Math.max(1, best);
  });

  const distillEntries = $derived.by((): DistillInputTag[] => {
    const rows: DistillInputTag[] = [];
    if (table.trigger) {
      rows.push({ tag: table.trigger.tag, count: table.trigger.count, category: "character" });
    }
    for (const group of table.groups) {
      for (const item of group.rows) {
        rows.push({ tag: item.tag, count: item.count, category: group.category });
      }
    }
    return rows;
  });

  const semantic = $derived(
    effectiveKind
      ? distillSemanticTags({
          kind: effectiveKind,
          total: table.total,
          entries: distillEntries,
          triggerWord: table.trigger?.tag ?? "",
          blacklist,
          brief: distillCtx?.brief ?? null,
          knowledge: distillCtx?.knowledge ?? null,
          characterPrior: distillCtx?.characterPrior ?? null,
          clusterOf: distillCtx?.clusterOf ?? null,
          candidateScores: distillCtx?.candidateScores ?? null,
          activeThreshold: distillCtx?.activeThreshold ?? 0.35,
          overTokenBudget: distillCtx?.overTokenBudget ?? false,
        })
      : null,
  );

  // 仅允许 Quadrant 1 (absorb) 与 Quadrant 4 标签级 remove_tag / trim_implication 参与批量黑名单/删词勾选。
  // Bias Guard、Protected Trigger、Anti-Pattern (exclude_images) 绝对不自动勾选且不可参与删词。
  function canCheckForTagRemoval(entry: SemanticDistillTag): boolean {
    if (entry.protectedTrigger) return false;
    if (entry.quadrant === "bias_guard") return false;
    if (entry.actionKind === "exclude_images") return false;
    return (
      entry.quadrant === "absorb" ||
      entry.actionKind === "remove_tag" ||
      entry.actionKind === "trim_implication"
    );
  }

  function isChecked(entry: SemanticDistillTag): boolean {
    if (!canCheckForTagRemoval(entry)) return false;
    return userChecks.get(entry.tag) ?? (entry.autoChecked && !entry.blacklisted);
  }

  const removableEntries = $derived(
    semantic
      ? [
          ...semantic.quadrants.absorb,
          ...semantic.tagHygiene.filter(
            (item) => item.actionKind === "remove_tag" || item.actionKind === "trim_implication",
          ),
        ]
      : [],
  );

  const pendingActionableCount = $derived(
    semantic
      ? removableEntries.filter((entry) => entry.autoChecked && !entry.blacklisted).length +
          semantic.counts.imageExclusions +
          semantic.counts.subThresholdRepairs
      : 0,
  );

  const checkedTags = $derived(removableEntries.filter((entry) => isChecked(entry)).map((entry) => entry.tag));
  const checkedToBlacklist = $derived(checkedTags.filter((tag) => !isTagBlacklisted(tag)));

  const variableTagsWithoutRepairs = $derived(
    semantic ? semantic.quadrants.variable_repair.filter((entry) => !entry.repairs?.length) : [],
  );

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

  function resolvedFor(tag: string) {
    return distillCtx?.resolvedByTag.get(normalizeTag(tag));
  }

  function slotFor(tag: string, category?: TagCategory): LoraSlot | null {
    return classifyTagSlot(tag, category, distillCtx?.knowledge ?? null);
  }

  async function applySlotOverride(
    tag: string,
    slot: LoraSlot | "",
    imageActionHint?: "" | "exclude_image",
  ) {
    if (!distillCtx?.onoverrideSlot || overridingTag) return;
    overridingTag = tag;
    try {
      await distillCtx.onoverrideSlot(tag, slot, overrideScope, imageActionHint);
    } finally {
      overridingTag = null;
    }
  }

  function backfillLinkFor(entry: SemanticDistillTag): string | null {
    if (!distillCtx?.datasetId || !effectiveKind) return null;
    const q = biasGuardBackfillQuery(entry.tag, entry.gapHint, effectiveKind, distillCtx.brief);
    const kindParam = effectiveKind === "style" ? "artist" : effectiveKind === "character" ? "character" : "tag";
    return collectOnlineHref(distillCtx.datasetId, q, kindParam);
  }

  const modeOptions = $derived([
    { value: "categories" as const, label: m.studio_distill_mode_categories() },
    { value: "distill" as const, label: m.studio_distill_mode_distill() },
  ]);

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

  const SLOT_LABEL: Readonly<Record<LoraSlot, () => string>> = {
    identity_permanent: m.studio_slot_identity_permanent,
    identity_mutable: m.studio_slot_identity_mutable,
    ambiguous_accessory: m.studio_slot_ambiguous_accessory,
    scene_composition: m.studio_slot_scene_composition,
    expression_pose: m.studio_slot_expression_pose,
    environment_lighting: m.studio_slot_environment_lighting,
    style_medium: m.studio_slot_style_medium,
    quality_noise_meta: m.studio_slot_quality_noise_meta,
  };

  const ABSORB_REASON_LABEL: Readonly<Record<AbsorbReason, () => string>> = {
    identity_permanent_core: m.studio_absorb_identity_permanent_core,
    character_prior_looks: m.studio_absorb_character_prior_looks,
    triangulated_prior_miss: m.studio_absorb_triangulated_prior_miss,
    locked_signature_outfit: m.studio_absorb_locked_signature_outfit,
    character_name_tag: m.studio_absorb_character_name_tag,
    style_artist_tag: m.studio_absorb_style_artist_tag,
    style_medium_core: m.studio_absorb_style_medium_core,
    core_concept_trait: m.studio_absorb_core_concept_trait,
  };

  const GUARD_REASON_LABEL: Readonly<Record<BiasGuardReason, () => string>> = {
    composition_bias: m.studio_guard_composition_bias,
    background_bias: m.studio_guard_background_bias,
    pose_bias: m.studio_guard_pose_bias,
    style_content_entanglement: m.studio_guard_style_content_entanglement,
  };

  const HYGIENE_REASON_LABEL: Readonly<Record<HygieneReason, () => string>> = {
    deprecated_alias: m.studio_hygiene_deprecated_alias,
    near_synonym_split: m.studio_hygiene_near_synonym_split,
    redundant_implication: m.studio_hygiene_redundant_implication,
    watermark_credit: m.studio_distill_reason_watermark_credit,
    noisy_meta: m.studio_distill_reason_noisy_meta,
    anti_pattern_image: m.studio_hygiene_anti_pattern_image,
  };

  function repairPillSummary(repairs: readonly SubThresholdRepairItem[]): { totalMissed: number; best: SubThresholdRepairItem } {
    let totalMissed = 0;
    let best = repairs[0]!;
    for (const item of repairs) {
      totalMissed += item.missedAssetIds.length;
      if (item.missedAssetIds.length > best.missedAssetIds.length) best = item;
    }
    return { totalMissed, best };
  }
</script>

{#snippet slotOverrideControl(tag: string, category?: TagCategory)}
  {#if distillCtx?.onoverrideSlot}
    {@const resolved = resolvedFor(tag)}
    {@const currentSlot = slotFor(tag, category)}
    {@const isAntiPattern = resolved?.image_action_hint === "exclude_image"}
    <DropdownMenu.Root>
      <DropdownMenu.Trigger>
        {#snippet child({ props })}
          <button
            {...props}
            type="button"
            class={cn(
              "relative flex size-5 flex-none items-center justify-center rounded-sm text-fg3 opacity-0 group-hover/row:opacity-100 hover:text-fg focus-visible:opacity-100",
              resolved?.override_applied && "text-info opacity-100",
            )}
            aria-label={m.studio_override_slot_button({ tag })}
            title={m.studio_override_slot_title()}
            disabled={overridingTag === tag}
            data-testid="studio-slot-override-trigger"
          >
            <SlidersHorizontalIcon class="size-3" />
          </button>
        {/snippet}
      </DropdownMenu.Trigger>
      <DropdownMenu.Content align="end" class="w-56">
        <DropdownMenu.Label class="flex flex-col gap-0.5 px-2 py-1.5">
          <span class="truncate font-mono text-2xs text-fg">{tag}</span>
          <span class="text-2xs font-normal text-fg3">{m.studio_override_slot_title()}</span>
        </DropdownMenu.Label>
        <div class="flex items-center gap-1 px-2 pb-1.5">
          <button
            type="button"
            class={cn(
              "flex-1 rounded-sm border px-1.5 py-0.5 text-2xs transition-colors",
              overrideScope === "dataset"
                ? "border-line3 bg-bg3 text-fg"
                : "border-line bg-bg1 text-fg3 hover:text-fg2",
            )}
            onclick={() => (overrideScope = "dataset")}
          >
            {m.studio_override_scope_dataset()}
          </button>
          <button
            type="button"
            class={cn(
              "flex-1 rounded-sm border px-1.5 py-0.5 text-2xs transition-colors",
              overrideScope === "global"
                ? "border-line3 bg-bg3 text-fg"
                : "border-line bg-bg1 text-fg3 hover:text-fg2",
            )}
            onclick={() => (overrideScope = "global")}
          >
            {m.studio_override_scope_global()}
          </button>
        </div>
        <DropdownMenu.Separator />
        {#each LORA_SLOTS as slot (slot)}
          <DropdownMenu.Item
            class="flex items-center justify-between gap-2 text-xs"
            onclick={() => void applySlotOverride(tag, slot, isAntiPattern ? "" : undefined)}
          >
            <span>{SLOT_LABEL[slot]()}</span>
            {#if currentSlot === slot}
              <CheckIcon class="size-3 text-gold" />
            {/if}
          </DropdownMenu.Item>
        {/each}
        <DropdownMenu.Separator />
        <DropdownMenu.Item
          class="flex items-center justify-between gap-2 text-xs text-danger"
          onclick={() =>
            void applySlotOverride(
              tag,
              currentSlot ?? "style_medium",
              isAntiPattern ? "" : "exclude_image",
            )}
        >
          <span>
            {isAntiPattern ? m.studio_override_clear_antipattern() : m.studio_override_mark_antipattern()}
          </span>
          {#if isAntiPattern}
            <CheckIcon class="size-3 text-danger" />
          {/if}
        </DropdownMenu.Item>
      </DropdownMenu.Content>
    </DropdownMenu.Root>
  {/if}
{/snippet}

{#snippet row(entry: TagCount, tone: string, category?: TagCategory, trigger = false)}
  {@const state = queryTagState(query, entry.tag)}
  {@const isBanned = isTagBlacklisted(entry.tag)}
  {@const resolved = resolvedFor(entry.tag)}
  {@const otherName = trigger ? null : primaryOtherName(resolved, entry.tag)}
  {@const slot = trigger ? null : slotFor(entry.tag, category)}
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
      class={cn("relative flex min-w-0 flex-1 items-baseline gap-1.5 text-left", tone, isBanned && "text-fg3 line-through")}
      title={otherNamesTooltip(entry.tag, resolved, slot ? SLOT_LABEL[slot]() : undefined)}
      onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
    >
      <span class="truncate">{#if state === "exclude"}−{/if}{entry.tag}</span>
      {#if otherName}
        <span class="max-w-[44%] flex-none truncate text-2xs text-fg3" data-other-name>{otherName}</span>
      {/if}
    </button>
    <span class="relative font-mono text-2xs text-fg3 tabular-nums">{entry.count}</span>
    {#if !trigger}
      {@render slotOverrideControl(entry.tag, category)}
      <button
        type="button"
        class={cn(
          "relative flex size-5 flex-none items-center justify-center rounded-sm text-fg3 opacity-0 group-hover/row:opacity-100 hover:text-fg focus-visible:opacity-100",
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
      {#if semantic && pendingActionableCount > 0}
        <span class="font-mono text-2xs text-warn tabular-nums" data-testid="studio-distill-badge">
          {m.studio_distill_recommend_count({ count: pendingActionableCount })}
        </span>
      {/if}
    </div>
  {/if}

  {#if effectiveKind && semantic && mode === "distill"}
    <div class="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-3 py-3" data-testid="studio-distill-pane">
      <p class="px-1 text-2xs leading-4 text-fg2">{KIND_HINT[effectiveKind]()}</p>

      <div class="flex flex-col gap-1.5 rounded-md border border-line bg-bg1/70 p-2">
        <div class="flex items-center justify-between gap-1">
          <span class="text-2xs font-medium text-fg2">
            {m.studio_quadrant_summary({
              kind: KIND_LABEL[effectiveKind](),
              absorb: semantic.counts.absorb,
              guard: semantic.counts.bias_guard,
              repair: semantic.counts.subThresholdRepairs,
              hygiene: semantic.counts.hygiene,
            })}
          </span>
          <button
            type="button"
            class="flex-none text-2xs text-fg3 hover:text-fg"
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
              disabled={!checkedTags.length || distillCtx.saving}
              onclick={applyDistillRemove}
              data-testid="studio-distill-remove"
            >
              <Trash2Icon class="size-3" />
              {m.studio_distill_batch_remove({ count: checkedTags.length })}
            </Button>
          {/if}
        </div>
      </div>

      {#if semantic.protectedTriggerTags.length > 0}
        <ul class="flex flex-col gap-0.5">
          {#each semantic.protectedTriggerTags as entry (entry.tag)}
            <li
              class="flex items-center gap-1.5 rounded-sm border border-gold/75 bg-gold-12/35 px-1.5 py-1 text-xs"
              data-distill-tag={entry.tag}
            >
              <Checkbox checked={false} disabled={true} aria-label={entry.tag} />
              <div class="flex min-w-0 flex-1 flex-col">
                <span class="truncate font-mono text-tag-character">{entry.tag}</span>
                <span class="text-2xs text-gold">{m.studio_distill_protected()}</span>
              </div>
              <span class="font-mono text-2xs text-fg3 tabular-nums">{Math.round(entry.ratio * 100)}%</span>
            </li>
          {/each}
        </ul>
      {/if}

      {#if distillEntries.length === 0}
        <p class="px-1 text-xs text-fg3">{m.studio_distill_empty()}</p>
      {:else}
        <!-- Quadrant 1: 应吸收进触发词 (absorb) -->
        <section class="flex flex-col gap-1.5" data-distill-quadrant="absorb" data-testid="studio-quadrant-absorb">
          <header class="flex items-center justify-between gap-1.5 px-1">
            <h3 class="flex items-center gap-1.5 text-2xs font-semibold text-ok">
              <span>{m.studio_quadrant_absorb_title()}</span>
              <span class="font-mono tabular-nums text-fg3">{semantic.counts.absorb}</span>
            </h3>
          </header>
          {#if semantic.quadrants.absorb.length > 0}
            <ul class="flex flex-col gap-1">
              {#each semantic.quadrants.absorb as entry (entry.tag)}
                {@const checked = isChecked(entry)}
                {@const pct = Math.round(entry.ratio * 100)}
                {@const resolved = resolvedFor(entry.tag)}
                {@const otherName = primaryOtherName(resolved, entry.tag)}
                <li
                  class={cn(
                    "group/row flex items-start gap-1.5 rounded-sm border border-transparent px-1.5 py-1 text-xs hover:bg-bg2/70",
                    entry.autoChecked && !entry.blacklisted && "border-ok/25 bg-ok-12/25",
                    entry.triangulatedRecall && "border-info/35 bg-info-12/25",
                  )}
                  data-distill-tag={entry.tag}
                  data-recommended={entry.autoChecked ? "true" : undefined}
                >
                  <Checkbox
                    class="mt-0.5"
                    {checked}
                    aria-label={entry.tag}
                    onCheckedChange={(next) => toggleDistillTag(entry.tag, next === true)}
                  />
                  <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                    <div class="flex items-baseline gap-1.5">
                      <button
                        type="button"
                        class={cn(
                          "truncate text-left",
                          TAG_TEXT_CLASS[entry.category],
                          entry.blacklisted && "text-fg3 line-through",
                        )}
                        title={otherNamesTooltip(entry.tag, resolved, entry.slot ? SLOT_LABEL[entry.slot]() : undefined)}
                        onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
                      >
                        {entry.tag}
                      </button>
                      {#if otherName}
                        <span class="truncate text-2xs text-fg3">{otherName}</span>
                      {/if}
                    </div>
                    {#if entry.absorbReason}
                      <span class="text-2xs text-fg2">{ABSORB_REASON_LABEL[entry.absorbReason]()}</span>
                    {/if}
                    {#if entry.triangulatedRecall}
                      <span
                        class="inline-flex items-center gap-1 self-start rounded-sm border border-info/35 bg-info-12 px-1.5 py-0.5 text-2xs text-info tabular-nums"
                        data-testid="studio-triangulated-miss"
                      >
                        {m.studio_absorb_triangulated_hint({
                          count: entry.triangulatedRecall.subThresholdCount,
                          score: entry.triangulatedRecall.meanScore.toFixed(2),
                        })}
                      </span>
                    {/if}
                  </div>
                  <div class="flex flex-none items-center gap-0.5">
                    {@render slotOverrideControl(entry.tag, entry.category)}
                    <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                  </div>
                </li>
              {/each}
            </ul>
          {:else}
            <p class="px-1 text-2xs text-fg3">{m.studio_quadrant_absorb_empty()}</p>
          {/if}
        </section>

        <!-- Quadrant 2: 高频偏差保护 (bias_guard) — 锁定，绝不自动勾选删除 -->
        {#if semantic.quadrants.bias_guard.length > 0}
          <section
            class="flex flex-col gap-1.5 rounded-md border border-warn/35 bg-warn-12/25 p-2"
            data-distill-quadrant="bias_guard"
            data-testid="studio-quadrant-bias-guard"
          >
            <header class="flex items-center justify-between gap-1.5">
              <h3 class="flex items-center gap-1.5 text-2xs font-semibold text-warn">
                <LockIcon class="size-3 flex-none" />
                <span>{m.studio_quadrant_bias_guard_title()}</span>
                <span class="font-mono tabular-nums">{semantic.counts.bias_guard}</span>
              </h3>
            </header>
            <p class="text-2xs leading-4 text-fg2">{m.studio_quadrant_bias_guard_hint()}</p>
            <ul class="flex flex-col gap-1">
              {#each semantic.quadrants.bias_guard as entry (entry.tag)}
                {@const pct = Math.round(entry.ratio * 100)}
                {@const resolved = resolvedFor(entry.tag)}
                {@const otherName = primaryOtherName(resolved, entry.tag)}
                {@const backfillHref = backfillLinkFor(entry)}
                <li
                  class="group/row flex flex-col gap-1 rounded-sm border border-line/80 bg-bg1/75 px-1.5 py-1.5 text-xs"
                  data-distill-tag={entry.tag}
                  data-bias-guard="true"
                >
                  <div class="flex items-start gap-1.5">
                    <Checkbox
                      class="mt-0.5"
                      checked={false}
                      disabled={true}
                      aria-label={entry.tag}
                    />
                    <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                      <div class="flex items-baseline gap-1.5">
                        <button
                          type="button"
                          class={cn("truncate text-left", TAG_TEXT_CLASS[entry.category])}
                          title={otherNamesTooltip(entry.tag, resolved, entry.slot ? SLOT_LABEL[entry.slot]() : undefined)}
                          onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
                        >
                          {entry.tag}
                        </button>
                        {#if otherName}
                          <span class="truncate text-2xs text-fg3">{otherName}</span>
                        {/if}
                      </div>
                      {#if entry.guardReason}
                        <span class="text-2xs text-warn">{GUARD_REASON_LABEL[entry.guardReason]()}</span>
                      {/if}
                    </div>
                    <div class="flex flex-none items-center gap-0.5">
                      {@render slotOverrideControl(entry.tag, entry.category)}
                      <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                    </div>
                  </div>
                  <div class="flex flex-wrap items-center justify-between gap-1 pl-5">
                    {#if entry.blacklisted}
                      <button
                        type="button"
                        class="inline-flex items-center gap-1 rounded-sm border border-danger/40 bg-danger-12 px-1.5 py-0.5 text-2xs text-danger hover:bg-danger-12/80"
                        onclick={() => onblacklist(entry.tag)}
                        data-testid="studio-bias-unblacklist"
                      >
                        <BanIcon class="size-2.5" />
                        {m.studio_guard_remove_from_blacklist()}
                      </button>
                    {:else}
                      <span class="text-2xs text-fg3">{m.studio_guard_locked_badge()}</span>
                    {/if}
                    {#if backfillHref}
                      <a
                        href={backfillHref}
                        class="inline-flex items-center gap-1 text-2xs text-info hover:underline"
                        data-testid="studio-bias-backfill-link"
                      >
                        {m.studio_guard_backfill_link()}
                        <ExternalLinkIcon class="size-2.5" />
                      </a>
                    {/if}
                  </div>
                </li>
              {/each}
            </ul>
          </section>
        {/if}

        <!-- Quadrant 3: 可变形态与同簇低置信漏标召回 (variable_repair) -->
        <section
          class="flex flex-col gap-1.5"
          data-distill-quadrant="variable_repair"
          data-testid="studio-quadrant-variable-repair"
        >
          <header class="flex items-center justify-between gap-1.5 px-1">
            <h3 class="flex items-center gap-1.5 text-2xs font-semibold text-info">
              <WrenchIcon class="size-3 flex-none" />
              <span>{m.studio_quadrant_variable_title()}</span>
              <span class="font-mono tabular-nums text-fg3">{semantic.counts.variable_repair}</span>
            </h3>
          </header>

          {#if semantic.subThresholdRepairs.length > 0}
            <div
              class="flex flex-col gap-1.5 rounded-md border border-info/35 bg-info-12/25 p-2"
              data-testid="studio-subthreshold-repairs"
            >
              <p class="text-2xs leading-4 text-fg2">{m.studio_repair_section_hint()}</p>
              <ul class="flex flex-col gap-1">
                {#each semantic.subThresholdRepairs as repair (`${repair.clusterId}:${repair.tag}`)}
                  {@const resolved = resolvedFor(repair.tag)}
                  {@const otherName = primaryOtherName(resolved, repair.tag)}
                  <li class="flex items-center justify-between gap-1.5 rounded-sm bg-bg1/80 px-2 py-1 text-xs">
                    <div class="flex min-w-0 flex-1 flex-col">
                      <div class="flex items-baseline gap-1.5">
                        <span class="truncate font-medium text-fg">{repair.tag}</span>
                        {#if otherName}
                          <span class="truncate text-2xs text-fg3">{otherName}</span>
                        {/if}
                      </div>
                      <span class="font-mono text-2xs text-fg3 tabular-nums">
                        {m.studio_repair_cluster_meta({
                          pct: Math.round(repair.presentRatio * 100),
                          score: repair.meanMissedScore.toFixed(2),
                        })}
                      </span>
                    </div>
                    <Button
                      variant="outline"
                      size="xs"
                      class="h-6 flex-none border-info/40 bg-info-12 px-2 text-2xs text-info hover:bg-info-12/80"
                      disabled={distillCtx?.saving}
                      onclick={() => distillCtx?.onopenRepair?.(repair)}
                      data-testid="studio-repair-pill"
                      data-repair-tag={repair.tag}
                    >
                      {m.studio_repair_pill({ count: repair.missedAssetIds.length })}
                    </Button>
                  </li>
                {/each}
              </ul>
            </div>
          {/if}

          {#if variableTagsWithoutRepairs.length > 0}
            <ul class="flex flex-col gap-0.5">
              {#each showAllVariable ? variableTagsWithoutRepairs : variableTagsWithoutRepairs.slice(0, VARIABLE_PREVIEW_ROWS) as entry (entry.tag)}
                {@const pct = Math.round(entry.ratio * 100)}
                {@const resolved = resolvedFor(entry.tag)}
                {@const otherName = primaryOtherName(resolved, entry.tag)}
                <li
                  class="group/row flex items-center gap-1.5 rounded-sm px-1.5 py-0.5 text-xs hover:bg-bg2/70"
                  data-distill-tag={entry.tag}
                >
                  <button
                    type="button"
                    class={cn(
                      "flex min-w-0 flex-1 items-baseline gap-1.5 text-left",
                      TAG_TEXT_CLASS[entry.category],
                      entry.blacklisted && "text-fg3 line-through",
                    )}
                    title={otherNamesTooltip(entry.tag, resolved, entry.slot ? SLOT_LABEL[entry.slot]() : undefined)}
                    onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
                  >
                    <span class="truncate">{entry.tag}</span>
                    {#if otherName}
                      <span class="max-w-[40%] flex-none truncate text-2xs text-fg3">{otherName}</span>
                    {/if}
                  </button>
                  {#if entry.repairs?.length}
                    {@const summary = repairPillSummary(entry.repairs)}
                    <button
                      type="button"
                      class="flex-none rounded-sm border border-info/35 bg-info-12 px-1 py-0.5 text-2xs text-info"
                      onclick={() => distillCtx?.onopenRepair?.(summary.best)}
                    >
                      {m.studio_repair_pill({ count: summary.totalMissed })}
                    </button>
                  {/if}
                  {@render slotOverrideControl(entry.tag, entry.category)}
                  <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                </li>
              {/each}
            </ul>
            {#if !showAllVariable && variableTagsWithoutRepairs.length > VARIABLE_PREVIEW_ROWS}
              <button
                type="button"
                class="self-start px-1.5 text-2xs text-fg3 hover:text-fg"
                onclick={() => (showAllVariable = true)}
              >
                {m.studio_freq_more({ count: variableTagsWithoutRepairs.length - VARIABLE_PREVIEW_ROWS })}
              </button>
            {/if}
          {/if}
        </section>

        <!-- Quadrant 4: 词表卫生与严格「删词 vs 排异删图」分流 (hygiene) -->
        {#if semantic.counts.hygiene > 0}
          <section
            class="flex flex-col gap-2"
            data-distill-quadrant="hygiene"
            data-testid="studio-quadrant-hygiene"
          >
            <header class="flex items-center justify-between gap-1.5 px-1">
              <h3 class="flex items-center gap-1.5 text-2xs font-semibold text-fg2">
                <ShieldAlertIcon class="size-3 flex-none text-danger" />
                <span>{m.studio_quadrant_hygiene_title()}</span>
                <span class="font-mono tabular-nums text-fg3">{semantic.counts.hygiene}</span>
              </h3>
            </header>

            <!-- 4A: 严格独立的反模式整图排异（绝不推荐删词！） -->
            {#if semantic.imageExclusions.length > 0}
              <div
                class="flex flex-col gap-1.5 rounded-md border border-danger/40 bg-danger-12/30 p-2"
                data-testid="studio-hygiene-image-exclusions"
              >
                <div class="flex items-center gap-1.5 text-2xs font-semibold text-danger">
                  <ImageOffIcon class="size-3 flex-none" />
                  <span>{m.studio_hygiene_exclude_section_title({ count: semantic.imageExclusions.length })}</span>
                </div>
                <p class="text-2xs leading-4 text-fg2">{m.studio_hygiene_exclude_section_hint()}</p>
                <ul class="flex flex-col gap-1.5">
                  {#each semantic.imageExclusions as entry (entry.tag)}
                    {@const resolved = resolvedFor(entry.tag)}
                    {@const otherName = primaryOtherName(resolved, entry.tag)}
                    <li
                      class="group/row flex flex-col gap-1.5 rounded-sm border border-danger/25 bg-bg1/80 px-2 py-1.5 text-xs"
                      data-distill-tag={entry.tag}
                      data-action-kind="exclude_images"
                    >
                      <div class="flex items-center justify-between gap-1.5">
                        <div class="flex min-w-0 flex-1 items-baseline gap-1.5">
                          <span class="truncate font-medium text-danger">{entry.tag}</span>
                          {#if otherName}
                            <span class="truncate text-2xs text-fg3">{otherName}</span>
                          {/if}
                        </div>
                        <div class="flex flex-none items-center gap-0.5">
                          {@render slotOverrideControl(entry.tag, entry.category)}
                          <span class="font-mono text-2xs text-fg3 tabular-nums">
                            {m.studio_hygiene_image_count({ count: entry.count })}
                          </span>
                        </div>
                      </div>
                      <div class="flex flex-wrap items-center gap-1.5">
                        <Button
                          variant="ghost"
                          size="xs"
                          class="h-6 px-2 text-2xs"
                          onclick={() => {
                            if (distillCtx?.onfilterTag) distillCtx.onfilterTag(entry.tag);
                            else ontoggle(entry.tag, false);
                          }}
                          data-testid="studio-antipattern-filter"
                        >
                          <FilterIcon class="size-3" />
                          {m.studio_hygiene_filter_images()}
                        </Button>
                        {#if distillCtx?.onexcludeAntiPattern}
                          <Button
                            variant="outline"
                            size="xs"
                            class="h-6 flex-1 justify-center border-danger/45 bg-danger-12 px-2 text-2xs text-danger hover:bg-danger-12/80"
                            disabled={distillCtx.saving}
                            onclick={() => distillCtx.onexcludeAntiPattern?.(entry.tag)}
                            data-testid="studio-antipattern-exclude"
                            data-exclude-tag={entry.tag}
                          >
                            <ImageOffIcon class="size-3" />
                            {m.studio_hygiene_exclude_action({ count: entry.count })}
                          </Button>
                        {/if}
                      </div>
                    </li>
                  {/each}
                </ul>
              </div>
            {/if}

            <!-- 4B: 标签级词表卫生（废弃别名替换 / 近义词合并 / 冗余蕴含 / 水印元噪声） -->
            {#if semantic.tagHygiene.length > 0}
              <ul class="flex flex-col gap-1" data-testid="studio-hygiene-tag-fixes">
                {#each semantic.tagHygiene as entry (entry.tag)}
                  {@const checked = isChecked(entry)}
                  {@const pct = Math.round(entry.ratio * 100)}
                  {@const resolved = resolvedFor(entry.tag)}
                  {@const otherName = primaryOtherName(resolved, entry.tag)}
                  <li
                    class={cn(
                      "group/row flex flex-col gap-1 rounded-sm border border-line/70 bg-bg1/65 px-1.5 py-1.5 text-xs",
                      entry.autoChecked && !entry.blacklisted && "border-warn/30 bg-warn-12/25",
                    )}
                    data-distill-tag={entry.tag}
                    data-action-kind={entry.actionKind}
                    data-recommended={entry.autoChecked ? "true" : undefined}
                  >
                    <div class="flex items-start gap-1.5">
                      {#if canCheckForTagRemoval(entry)}
                        <Checkbox
                          class="mt-0.5"
                          {checked}
                          aria-label={entry.tag}
                          onCheckedChange={(next) => toggleDistillTag(entry.tag, next === true)}
                        />
                      {/if}
                      <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                        <div class="flex items-baseline gap-1.5">
                          <button
                            type="button"
                            class={cn(
                              "truncate text-left",
                              TAG_TEXT_CLASS[entry.category],
                              entry.blacklisted && "text-fg3 line-through",
                            )}
                            title={otherNamesTooltip(entry.tag, resolved, entry.slot ? SLOT_LABEL[entry.slot]() : undefined)}
                            onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
                          >
                            {entry.tag}
                          </button>
                          {#if entry.targetTag}
                            <ArrowRightIcon class="size-2.5 flex-none text-fg3" />
                            <span class="truncate font-mono text-2xs text-ok">{entry.targetTag}</span>
                          {:else if otherName}
                            <span class="truncate text-2xs text-fg3">{otherName}</span>
                          {/if}
                        </div>
                        {#if entry.hygieneReason}
                          <span class="text-2xs text-warn">{HYGIENE_REASON_LABEL[entry.hygieneReason]()}</span>
                        {/if}
                        {#if entry.hygieneReason === "redundant_implication" && entry.relatedTags?.length}
                          <span class="truncate text-2xs text-fg3">
                            {m.studio_hygiene_implied_by({ tags: entry.relatedTags.slice(0, 3).join(", ") })}
                          </span>
                        {/if}
                      </div>
                      <div class="flex flex-none items-center gap-0.5">
                        {@render slotOverrideControl(entry.tag, entry.category)}
                        <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                      </div>
                    </div>

                    {#if entry.actionKind === "replace_alias" && entry.targetTag && distillCtx?.onreplaceAlias}
                      <Button
                        variant="outline"
                        size="xs"
                        class="h-6 self-start px-2 text-2xs"
                        disabled={distillCtx.saving}
                        onclick={() => distillCtx.onreplaceAlias?.(entry.tag, entry.targetTag!)}
                        data-testid="studio-hygiene-replace-alias"
                      >
                        {m.studio_hygiene_replace_alias_action({ target: entry.targetTag })}
                      </Button>
                    {:else if entry.actionKind === "merge_synonyms" && entry.targetTag && distillCtx?.onmergeSynonym}
                      <Button
                        variant="outline"
                        size="xs"
                        class="h-6 self-start px-2 text-2xs"
                        disabled={distillCtx.saving}
                        onclick={() => distillCtx.onmergeSynonym?.(entry.tag, entry.targetTag!)}
                        data-testid="studio-hygiene-merge-synonym"
                      >
                        {m.studio_hygiene_merge_synonym_action({ target: entry.targetTag })}
                      </Button>
                    {/if}
                  </li>
                {/each}
              </ul>
            {/if}
          </section>
        {/if}
      {/if}
    </div>
  {:else}
    <div class="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-3 py-3">
      <p class="px-2 text-2xs text-fg3">{m.studio_freq_total({ count: table.total })}</p>
      {#if effectiveKind && semantic && pendingActionableCount > 0}
        <button
          type="button"
          class="flex items-center gap-1.5 rounded-md border border-line2 bg-bg1/70 px-2.5 py-1.5 text-left text-2xs text-fg2 transition-colors hover:border-line3 hover:text-fg"
          onclick={() => (mode = "distill")}
          data-testid="studio-distill-open"
        >
          <SparklesIcon class="size-3.5 flex-none text-warn" />
          <span class="min-w-0 flex-1 truncate">
            {m.studio_quadrant_summary({
              kind: KIND_LABEL[effectiveKind](),
              absorb: semantic.counts.absorb,
              guard: semantic.counts.bias_guard,
              repair: semantic.counts.subThresholdRepairs,
              hygiene: semantic.counts.hygiene,
            })}
          </span>
          <span class="font-mono text-warn tabular-nums">{pendingActionableCount}</span>
        </button>
      {/if}
      {#if table.trigger}
        <ul data-testid="studio-trigger">{@render row(table.trigger, "text-tag-character", "character", true)}</ul>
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
              {@render row(entry, TAG_TEXT_CLASS[group.category], group.category)}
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
