<script lang="ts">
  import ArrowUpRight from "@lucide/svelte/icons/arrow-up-right";
  import ArrowRightIcon from "@lucide/svelte/icons/arrow-right";
  import BanIcon from "@lucide/svelte/icons/ban";
  import BookmarkIcon from "@lucide/svelte/icons/bookmark";
  import CheckIcon from "@lucide/svelte/icons/check";
  import ChevronDownIcon from "@lucide/svelte/icons/chevron-down";
  import ExternalLinkIcon from "@lucide/svelte/icons/external-link";
  import FilterIcon from "@lucide/svelte/icons/filter";
  import ImageOffIcon from "@lucide/svelte/icons/image-off";
  import InfoIcon from "@lucide/svelte/icons/info";
  import LockIcon from "@lucide/svelte/icons/lock";
  import ShieldAlertIcon from "@lucide/svelte/icons/shield-alert";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import WrenchIcon from "@lucide/svelte/icons/wrench";
  import XIcon from "@lucide/svelte/icons/x";
  import { getContext, type Snippet } from "svelte";

  import type { DatasetKind } from "#lib/api/queries/datasets.ts";
  import { TAG_CATEGORY_LABEL, TAG_TEXT_CLASS } from "#lib/components/captions/tag-colors.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as DropdownMenu from "#lib/components/ui/dropdown-menu/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import {
    frequencyTable,
    matchingIds,
    normalizeTag,
    parseTagInput,
    type CategoryLookup,
    type TagCategory,
    type TagCount,
  } from "#lib/domain/captions.ts";
  import {
    type AbsorbReason,
    type BiasGuardReason,
    type HygieneReason,
    type KeepForPromptBucket,
    type SemanticDistillTag,
    type SubThresholdRepairItem,
  } from "#lib/domain/distill.ts";
  import { classifyTagSlot, type LoraSlot } from "#lib/domain/knowledge-types.ts";
  import { queryTagState, type ParsedQuery } from "#lib/domain/tag-query.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  import type { StudioItem } from "./caption-studio.svelte";
  import { getDistillContext } from "./distill-context.ts";
  import {
    biasGuardBackfillQuery,
    collectOnlineHref,
    otherNamesTooltip,
    primaryOtherName,
  } from "./semantic-helpers.ts";

  interface StudioDistillExtras {
    readonly targetEntityTag: string | null;
    readonly onrememberPreference: (
      tag: string,
      preference: "bind_to_trigger" | "keep_for_prompt" | "antipattern" | "clear_antipattern",
      options?: { readonly scope?: "entity" | "global"; readonly currentSlot?: LoraSlot | null },
    ) => Promise<void>;
    readonly onrememberPreferences: (
      tags: readonly string[],
      preference: "bind_to_trigger" | "keep_for_prompt",
    ) => Promise<void>;
  }

  const STUDIO_DISTILL_EXTRAS_KEY = Symbol.for("ldos:studio-distill-extras");

  // 左栏：当前结果里的标签频率，按类别分组、用类别颜色；触发词单独钉在最前。
  // 数据集模式下支持切换到创作者视角的「特征提纯」三分组解耦视图：
  // ① 交给触发词记住（建议剥离）
  // ② 留给提示词控制（常规保留：服装配饰 / 动作表情 / 镜头背景 / 其它 + 同簇漏标修复 + 偏置锁定保护）
  // ③ 疑似干扰项（清晰区分「移出本阶段训练集（反模式整图）」与「仅删标签 / 词表规范与单图噪音」）
  let {
    results,
    triggerWord,
    categoryOf,
    query,
    blacklist,
    ontoggle,
    oninspect,
    onblacklist,
    gallery = false,
    settings,
  }: {
    results: readonly StudioItem[];
    triggerWord: string;
    categoryOf: CategoryLookup | undefined;
    query: ParsedQuery;
    blacklist: readonly string[];
    ontoggle: (tag: string, negate: boolean) => void;
    onblacklist: (tag: string) => void;
    oninspect: (ids: readonly string[]) => void;
    gallery?: boolean;
    settings?: Snippet;
  } = $props();

  const distillCtx = getDistillContext();
  const distillExtras = getContext<StudioDistillExtras | undefined>(STUDIO_DISTILL_EXTRAS_KEY);
  const effectiveKind = $derived(distillCtx?.datasetKind);
  const scope = $derived(distillCtx?.scopeFor(results));
  const table = $derived(scope?.table ?? frequencyTable(results.map((item) => item.tags), { triggerWord, categoryOf }));
  const semantic = $derived(scope && distillCtx ? distillCtx.semanticFor(scope) : null);
  const preferenceScopeLabel = $derived(distillExtras?.targetEntityTag
    ? m.studio_preference_scope_entity({ entity: distillExtras.targetEntityTag })
    : m.studio_override_scope_global());

  const GROUP_ROWS = 40;
  const BUCKET_PREVIEW_ROWS = 12;
  const SINGLETON_PREVIEW_ROWS = 12;
  const KEEP_BUCKET_ORDER: readonly KeepForPromptBucket[] = [
    "outfit_accessory",
    "pose_expression",
    "framing_bg",
    "other",
  ];

  let mode = $state<"categories" | "distill">("categories");
  let expanded = $state<ReadonlySet<TagCategory>>(new Set());
  let expandedBuckets = $state<ReadonlySet<KeepForPromptBucket>>(new Set());
  let showAllSingletons = $state(false);
  let adding = $state("");
  let paneHeight = $state(0);
  let blacklistPreference = $state<boolean | null>(null);
  const blacklistOpen = $derived(blacklistPreference ?? paneHeight >= 448);
  let userChecks = $state<ReadonlyMap<string, boolean>>(new Map());
  let rememberOnApply = $state(false);
  let preferenceScope = $state<"entity" | "global">("entity");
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

  const singletonNoiseItems = $derived(
    semantic
      ? semantic.creatorGroups.interference
          .filter((entry) => entry.kind === "singleton_noise")
          .map((entry) => entry.item)
      : [],
  );
  const singletonNoiseTagSet = $derived(new Set(singletonNoiseItems.map((entry) => entry.tag)));

  const antipatternItems = $derived(
    semantic
      ? semantic.creatorGroups.interference
          .filter((entry) => entry.kind === "antipattern")
          .map((entry) => entry.item)
      : [],
  );

  const interferenceTotal = $derived(
    semantic ? semantic.creatorGroups.counts.interference + semantic.tagHygiene.length : 0,
  );

  // 允许参与「仅删标签 / 黑名单」勾选的项：
  // 1) 交给触发词记住 (bindToTrigger)
  // 2) 词表卫生中的 remove_tag / trim_implication
  // 3) 干扰项里的单图噪音（默认不勾选，允许用户手动勾选清理标签）
  // 偏差保护、受保护触发词与反模式整图排除绝对不自动勾选且不可参与删词。
  function canCheckForTagRemoval(entry: SemanticDistillTag): boolean {
    if (entry.protectedTrigger) return false;
    if (entry.quadrant === "bias_guard") return false;
    if (entry.actionKind === "exclude_images") return false;
    return (
      entry.quadrant === "absorb" ||
      entry.actionKind === "remove_tag" ||
      entry.actionKind === "trim_implication" ||
      singletonNoiseTagSet.has(entry.tag)
    );
  }

  function isChecked(entry: SemanticDistillTag): boolean {
    if (!canCheckForTagRemoval(entry)) return false;
    return userChecks.get(entry.tag) ?? (entry.autoChecked && !entry.blacklisted);
  }

  const removableEntries = $derived(
    semantic
      ? [
          ...semantic.creatorGroups.bindToTrigger,
          ...semantic.tagHygiene.filter(
            (item) => item.actionKind === "remove_tag" || item.actionKind === "trim_implication",
          ),
          ...singletonNoiseItems,
        ]
      : [],
  );

  const bindToTriggerTagSet = $derived(
    new Set((semantic?.creatorGroups.bindToTrigger ?? []).map((entry) => entry.tag)),
  );

  const pendingActionableCount = $derived(
    semantic && !semantic.naturalLanguageMode
      ? removableEntries.filter((entry) => entry.autoChecked && !entry.blacklisted).length +
          semantic.counts.imageExclusions +
          semantic.counts.subThresholdRepairs
      : (semantic?.counts.imageExclusions ?? 0),
  );

  const checkedTags = $derived(removableEntries.filter((entry) => isChecked(entry)).map((entry) => entry.tag));
  const checkedToBlacklist = $derived(checkedTags.filter((tag) => !isTagBlacklisted(tag)));
  const checkedToRemove = $derived(checkedTags.filter((tag) => scope?.idsByTag.has(tag)));

  function toggleDistillTag(tag: string, next: boolean) {
    const updated = new Map(userChecks);
    updated.set(tag, next);
    userChecks = updated;
  }

  function resetToRecommended() {
    userChecks = new Map();
  }

  function preferencesFor(tags: readonly string[]) {
    return rememberOnApply ? tags.filter((tag) => bindToTriggerTagSet.has(tag)) : [];
  }

  async function applyDistillBlacklist() {
    if (!checkedToBlacklist.length || !distillCtx) return;
    const batch = checkedToBlacklist;
    const remember = preferencesFor(batch);
    if (!await distillCtx.onaddBlacklist(batch)) return;
    if (remember.length) await distillExtras?.onrememberPreferences(remember, "bind_to_trigger");
    const updated = new Map(userChecks);
    for (const tag of batch) updated.delete(tag);
    userChecks = updated;
  }

  function applyDistillRemove() {
    if (!checkedToRemove.length || !distillCtx || !scope) return;
    const ids = matchingIds(scope.idsByTag, checkedToRemove);
    distillCtx.onbatchRemove(checkedToRemove, ids, preferencesFor(checkedToRemove));
  }

  function expand(category: TagCategory) {
    expanded = new Set([...expanded, category]);
  }

  function expandBucket(bucket: KeepForPromptBucket) {
    expandedBuckets = new Set([...expandedBuckets, bucket]);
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

  async function saveTagPreference(
    tag: string,
    preference: "bind_to_trigger" | "keep_for_prompt" | "antipattern" | "clear_antipattern",
    category?: TagCategory,
  ) {
    if (overridingTag) return;
    const currentSlot = slotFor(tag, category);
    overridingTag = tag;
    try {
      if (distillExtras?.onrememberPreference) {
        await distillExtras.onrememberPreference(tag, preference, {
          scope: preferenceScope,
          currentSlot,
        });
      } else if (distillCtx?.onoverrideSlot) {
        const slot: LoraSlot =
          preference === "bind_to_trigger"
            ? effectiveKind === "style"
              ? "style_medium"
              : "identity_permanent"
            : preference === "keep_for_prompt"
              ? currentSlot === "expression_pose"
                ? "expression_pose"
                : "identity_mutable"
              : (currentSlot ?? "style_medium");
        const hint: "" | "exclude_image" = preference === "antipattern" ? "exclude_image" : "";
        await distillCtx.onoverrideSlot(tag, slot, preferenceScope === "global" ? "global" : "dataset", hint);
      }
    } finally {
      overridingTag = null;
    }
  }

  function backfillLinkFor(entry: SemanticDistillTag): string | null {
    if (!distillCtx?.datasetId || !effectiveKind) return null;
    const q = biasGuardBackfillQuery(entry.tag, entry.gapHint, effectiveKind, distillCtx.brief, table.trigger?.tag);
    const kindParam = effectiveKind === "style" ? "artist" : effectiveKind === "character" ? "character" : "tag";
    return collectOnlineHref(distillCtx.datasetId, q, kindParam, distillCtx.brief?.unlistedOc ? "pixiv" : "danbooru");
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

  const KEEP_BUCKET_LABEL: Readonly<Record<KeepForPromptBucket, () => string>> = {
    outfit_accessory: m.studio_bucket_outfit_accessory,
    pose_expression: m.studio_bucket_pose_expression,
    framing_bg: m.studio_bucket_framing_bg,
    other: m.studio_bucket_other,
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

  function largestRepair(repairs: readonly SubThresholdRepairItem[]) {
    return repairs.reduce((best, item) => item.missedAssetIds.length > best.missedAssetIds.length ? item : best);
  }
</script>

{#snippet preferenceControl(tag: string, category?: TagCategory)}
  {#if distillExtras?.onrememberPreference || distillCtx?.onoverrideSlot}
    {@const resolved = resolvedFor(tag)}
    {@const currentSlot = slotFor(tag, category)}
    {@const isAntiPattern = resolved?.image_action_hint === "exclude_image"}
    {@const isBoundToTrigger =
      !isAntiPattern &&
      (effectiveKind === "style" ? currentSlot === "style_medium" : currentSlot === "identity_permanent")}
    {@const isKeptForPrompt =
      !isAntiPattern && (currentSlot === "identity_mutable" || currentSlot === "expression_pose")}
    {@const entityLabel = distillExtras?.targetEntityTag}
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
            aria-label={m.studio_preference_button({ tag })}
            title={m.studio_preference_menu_title()}
            disabled={overridingTag === tag}
            data-testid="studio-slot-override-trigger"
            data-preference-control="true"
          >
            <BookmarkIcon class="size-3" />
          </button>
        {/snippet}
      </DropdownMenu.Trigger>
      <DropdownMenu.Content align="end" class="w-60">
        <DropdownMenu.Label class="flex flex-col gap-0.5 px-2 py-1.5">
          <span class="truncate font-mono text-2xs text-fg">{tag}</span>
          <span class="text-2xs font-normal text-fg3">{m.studio_preference_menu_title()}</span>
          {#if !entityLabel}<span class="text-2xs text-fg2">{m.studio_override_scope_global()}</span>{/if}
        </DropdownMenu.Label>
        {#if entityLabel}
          <div class="flex items-center gap-1 px-2 pb-1.5">
            <button
              type="button"
              class={cn(
                "flex-1 truncate rounded-sm border px-1.5 py-0.5 text-2xs transition-colors",
                preferenceScope === "entity"
                  ? "border-line3 bg-bg3 text-fg"
                  : "border-line bg-bg1 text-fg3 hover:text-fg2",
              )}
              onclick={() => (preferenceScope = "entity")}
            >
              {m.studio_preference_scope_entity({ entity: entityLabel })}
            </button>
            <button
              type="button"
              class={cn(
                "flex-1 rounded-sm border px-1.5 py-0.5 text-2xs transition-colors",
                preferenceScope === "global"
                  ? "border-line3 bg-bg3 text-fg"
                  : "border-line bg-bg1 text-fg3 hover:text-fg2",
              )}
              onclick={() => (preferenceScope = "global")}
            >
              {m.studio_override_scope_global()}
            </button>
          </div>
        {/if}
        <DropdownMenu.Separator />
        <DropdownMenu.Item
          class="flex items-center justify-between gap-2 text-xs"
          onclick={() => void saveTagPreference(tag, "bind_to_trigger", category)}
          data-testid="studio-preference-bind-trigger"
        >
          <span>{m.studio_preference_always_trigger()}</span>
          {#if resolved?.override_applied && isBoundToTrigger}
            <CheckIcon class="size-3 text-ok" />
          {/if}
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="flex items-center justify-between gap-2 text-xs"
          onclick={() => void saveTagPreference(tag, "keep_for_prompt", category)}
          data-testid="studio-preference-keep-prompt"
        >
          <span>{m.studio_preference_always_prompt()}</span>
          {#if resolved?.override_applied && isKeptForPrompt}
            <CheckIcon class="size-3 text-info" />
          {/if}
        </DropdownMenu.Item>
        <DropdownMenu.Separator />
        <DropdownMenu.Item
          class="flex items-center justify-between gap-2 text-xs text-danger"
          onclick={() =>
            void saveTagPreference(tag, isAntiPattern ? "clear_antipattern" : "antipattern", category)}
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
  <li
    class={cn(
      "group/row relative flex h-control items-center gap-1 overflow-hidden rounded-sm pr-1 pl-2 text-sm transition-colors hover:bg-bg2",
      trigger && "bg-bg2 font-medium",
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
      title={otherNamesTooltip(entry.tag, resolved)}
      onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
    >
      <span class="truncate">{#if state === "exclude"}−{/if}{entry.tag}</span>
      {#if otherName}
        <span class="max-w-[44%] flex-none truncate text-2xs text-fg3" data-other-name>{otherName}</span>
      {/if}
    </button>
    <span class="relative font-mono text-2xs text-fg3 tabular-nums">{entry.count}</span>
    {#if !trigger}
      {@render preferenceControl(entry.tag, category)}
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

{#snippet exclusions()}
  {#if antipatternItems.length && scope && distillCtx}
    <div
      class="flex flex-col gap-1.5 rounded-md border border-danger/40 bg-danger-12/30 p-2"
      data-testid="studio-hygiene-image-exclusions"
    >
      <div class="flex items-center gap-1.5 text-2xs font-semibold text-danger">
        <ImageOffIcon class="size-3 flex-none" />
        <span>{m.studio_interference_exclude_images_title({ count: antipatternItems.length })}</span>
      </div>
      <p class="text-2xs leading-4 text-fg2">{m.studio_interference_exclude_images_hint()}</p>
      <ul class="flex flex-col gap-1.5">
        {#each antipatternItems as entry (entry.tag)}
          {@const ids = scope.idsByTag.get(entry.tag)!}
          {@const otherName = primaryOtherName(resolvedFor(entry.tag), entry.tag)}
          <li
            class="group/row flex flex-col gap-1.5 rounded-sm border border-danger/25 bg-bg1/80 px-2 py-1.5 text-xs"
            data-distill-tag={entry.tag}
            data-action-kind="exclude_images"
          >
            <div class="flex items-center justify-between gap-1.5">
              <div class="flex min-w-0 flex-1 items-baseline gap-1.5">
                <span class="truncate font-medium text-danger">{entry.tag}</span>
                {#if otherName}<span class="truncate text-2xs text-fg3">{otherName}</span>{/if}
              </div>
              <div class="flex flex-none items-center gap-0.5">
                {@render preferenceControl(entry.tag, entry.category)}
                <span class="font-mono text-2xs text-fg3 tabular-nums">{m.studio_hygiene_image_count({ count: ids.length })}</span>
              </div>
            </div>
            <div class="flex flex-wrap items-center gap-1.5">
              <Button variant="ghost" size="xs" class="h-6 px-2 text-2xs" disabled={distillCtx.saving}
                onclick={() => oninspect(ids)} data-testid="studio-antipattern-filter">
                <FilterIcon class="size-3" />
                {m.studio_hygiene_filter_images()}
              </Button>
              <Button
                variant="outline"
                size="xs"
                class="h-6 flex-1 justify-center border-danger/45 bg-danger-12 px-2 text-2xs text-danger hover:bg-danger-12/80"
                disabled={distillCtx.saving}
                onclick={() => distillCtx.onexcludeAntiPattern(entry.tag, ids)}
                data-testid="studio-antipattern-exclude"
                data-exclude-tag={entry.tag}
              >
                <ImageOffIcon class="size-3" />
                {m.studio_hygiene_exclude_action({ count: ids.length })}
              </Button>
            </div>
          </li>
        {/each}
      </ul>
    </div>
  {/if}
{/snippet}

<div bind:clientHeight={paneHeight} class="flex min-h-0 flex-1 flex-col" data-testid="studio-frequency">
  {#if effectiveKind}
    <div class="flex flex-none flex-wrap items-center justify-between gap-1 border-b border-line px-3 py-2">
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

  {#if !gallery && distillCtx?.onaudit}
    <div class="flex shrink-0 px-3 pt-2">
      <Button size="sm" variant="ghost" class="h-control w-full justify-between text-sm" data-testid="audit-open" disabled={distillCtx.saving} onclick={distillCtx.onaudit}>
        {m.audit_open()} {#if distillCtx.auditCount}<span class="text-info tabular-nums">{distillCtx.auditCount}</span>{:else}<ArrowUpRight class="size-3.5 text-fg3"/>{/if}
      </Button>
    </div>
  {/if}
  {#if effectiveKind && semantic && scope && distillCtx && mode === "distill"}
    <div class="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-3 py-3" data-testid="studio-distill-pane">
      <p class="px-1 text-xs leading-5 text-fg2 tabular-nums">{m.studio_distill_scope({ count: table.total })}</p>
      {#if semantic.naturalLanguageMode}
        <div
          class="flex items-start gap-2 rounded-md border border-info/35 bg-info-12/30 p-2.5 text-2xs leading-4 text-fg2"
          data-testid="studio-nl-mode-banner"
        >
          <InfoIcon class="mt-0.5 size-3.5 flex-none text-info" />
          <p>{m.studio_nl_mode_banner()}</p>
        </div>

        {@render exclusions()}
      {:else}
        <p class="px-1 text-xs leading-5 text-fg2">{KIND_HINT[effectiveKind]()}</p>

        <div class="flex flex-col gap-2 border-y border-line py-2">
          <div class="flex items-center justify-between gap-1">
            <span class="text-2xs font-medium text-fg2">
              {m.studio_creator_groups_summary({
                kind: KIND_LABEL[effectiveKind](),
                bind: semantic.creatorGroups.counts.bindToTrigger,
                keep: semantic.creatorGroups.counts.keepForPrompt,
                interference: interferenceTotal,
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
            <Button
              variant="outline"
              size="xs"
              class="w-full justify-start"
              disabled={!checkedToRemove.length || distillCtx.saving}
              onclick={applyDistillRemove}
              data-testid="studio-distill-remove"
            >
              <Trash2Icon class="size-3" />
              {m.studio_distill_batch_remove({ count: checkedToRemove.length })}
            </Button>
            {#if distillExtras?.onrememberPreferences}
              <label class="flex cursor-pointer items-center gap-1.5 px-0.5 pt-0.5 text-2xs text-fg3 hover:text-fg2">
                <Checkbox
                  checked={rememberOnApply}
                  onCheckedChange={(next) => (rememberOnApply = next === true)}
                  data-testid="studio-remember-on-apply"
                />
                <span class="min-w-0 wrap-anywhere">{m.studio_remember_preference_on_apply({ scope: preferenceScopeLabel })}</span>
              </label>
            {/if}
          </div>
        </div>

        {#if semantic.protectedTriggerTags.length > 0}
          <ul class="flex flex-col gap-0.5">
            {#each semantic.protectedTriggerTags as entry (entry.tag)}
              <li
                class="flex items-center gap-2 bg-bg2 px-2 py-1 text-xs"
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

        {#if scope.entries.length === 0}
          <p class="px-1 text-xs text-fg3">{m.studio_distill_empty()}</p>
        {:else}
          <!-- Group ① 交给触发词记住（建议剥离） -->
          <section
            class="flex flex-col gap-1.5"
            data-distill-quadrant="absorb"
            data-creator-group="bind_to_trigger"
            data-testid="studio-quadrant-absorb"
          >
            <header class="flex items-center justify-between gap-1.5 px-1">
              <h3 class="flex items-center gap-1.5 text-2xs font-semibold text-ok">
                <span>{m.studio_group_bind_to_trigger_title()}</span>
                <span class="font-mono tabular-nums text-fg3">{semantic.creatorGroups.counts.bindToTrigger}</span>
              </h3>
            </header>
            {#if semantic.creatorGroups.bindToTrigger.length > 0}
              <ul class="flex flex-col gap-1">
                {#each semantic.creatorGroups.bindToTrigger as entry (entry.tag)}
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
                          title={otherNamesTooltip(entry.tag, resolved)}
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
                      {@render preferenceControl(entry.tag, entry.category)}
                      <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                    </div>
                  </li>
                {/each}
              </ul>
            {:else}
              <p class="px-1 text-2xs text-fg3">{m.studio_quadrant_absorb_empty()}</p>
            {/if}
          </section>

          <!-- Group ② 留给提示词控制（常规保留） -->
          <section
            class="flex flex-col gap-2"
            data-distill-quadrant="variable_repair"
            data-creator-group="keep_for_prompt"
            data-testid="studio-quadrant-variable-repair"
          >
            <header class="flex items-center justify-between gap-1.5 px-1">
              <h3 class="flex items-center gap-1.5 text-2xs font-semibold text-info">
                <WrenchIcon class="size-3 flex-none" />
                <span>{m.studio_group_keep_for_prompt_title()}</span>
                <span class="font-mono tabular-nums text-fg3">{semantic.creatorGroups.counts.keepForPrompt}</span>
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

            {#each KEEP_BUCKET_ORDER as bucketKey (bucketKey)}
              {@const bucketItems = semantic.creatorGroups.keepForPromptByBucket[bucketKey]}
              {#if bucketItems.length > 0}
                {@const isExpanded = expandedBuckets.has(bucketKey)}
                {@const visibleItems = isExpanded ? bucketItems : bucketItems.slice(0, BUCKET_PREVIEW_ROWS)}
                <div class="flex flex-col gap-1" data-keep-bucket={bucketKey}>
                  <div class="flex items-center justify-between px-1 text-2xs text-fg3">
                    <span class="font-medium text-fg2">{KEEP_BUCKET_LABEL[bucketKey]()}</span>
                    <span class="font-mono tabular-nums">{bucketItems.length}</span>
                  </div>
                  <ul class="flex flex-col gap-0.5">
                    {#each visibleItems as entry (entry.tag)}
                      {@const pct = Math.round(entry.ratio * 100)}
                      {@const resolved = resolvedFor(entry.tag)}
                      {@const otherName = primaryOtherName(resolved, entry.tag)}
                      {#if entry.quadrant === "bias_guard"}
                        {@const backfillHref = backfillLinkFor(entry)}
                        <li
                          class="group/row flex flex-col gap-1 rounded-sm border border-warn/35 bg-warn-12/20 px-1.5 py-1.5 text-xs"
                          data-distill-tag={entry.tag}
                          data-bias-guard="true"
                        >
                          <div class="flex items-start gap-1.5">
                            <LockIcon class="mt-0.5 size-3 flex-none text-warn" aria-hidden="true" />
                            <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                              <div class="flex items-baseline gap-1.5">
                                <button
                                  type="button"
                                  class={cn("truncate text-left", TAG_TEXT_CLASS[entry.category])}
                                  title={otherNamesTooltip(entry.tag, resolved)}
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
                              {@render preferenceControl(entry.tag, entry.category)}
                              <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                            </div>
                          </div>
                          <div class="flex flex-wrap items-center justify-between gap-1 pl-4">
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
                      {:else}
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
                            title={otherNamesTooltip(entry.tag, resolved)}
                            onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
                          >
                            <span class="truncate">{entry.tag}</span>
                            {#if otherName}
                              <span class="max-w-[40%] flex-none truncate text-2xs text-fg3">{otherName}</span>
                            {/if}
                          </button>
                          {#if entry.repairs?.length}
                            {@const repair = largestRepair(entry.repairs)}
                            <button
                              type="button"
                              class="flex-none rounded-sm border border-info/35 bg-info-12 px-1 py-0.5 text-2xs text-info"
                              disabled={distillCtx.saving}
                              onclick={() => distillCtx.onopenRepair(repair)}
                            >
                              {m.studio_repair_pill({ count: repair.missedAssetIds.length })}
                            </button>
                          {/if}
                          {@render preferenceControl(entry.tag, entry.category)}
                          <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                        </li>
                      {/if}
                    {/each}
                  </ul>
                  {#if !isExpanded && bucketItems.length > BUCKET_PREVIEW_ROWS}
                    <button
                      type="button"
                      class="self-start px-1.5 text-2xs text-fg3 hover:text-fg"
                      onclick={() => expandBucket(bucketKey)}
                    >
                      {m.studio_freq_more({ count: bucketItems.length - BUCKET_PREVIEW_ROWS })}
                    </button>
                  {/if}
                </div>
              {/if}
            {/each}
          </section>

          <!-- Group ③ 疑似干扰项（反模式整图 vs 仅删标签/单图噪音） -->
          {#if interferenceTotal > 0}
            <section
              class="flex flex-col gap-2"
              data-distill-quadrant="hygiene"
              data-creator-group="interference"
              data-testid="studio-quadrant-hygiene"
            >
              <header class="flex items-center justify-between gap-1.5 px-1">
                <h3 class="flex items-center gap-1.5 text-2xs font-semibold text-fg2">
                  <ShieldAlertIcon class="size-3 flex-none text-danger" />
                  <span>{m.studio_group_interference_title()}</span>
                  <span class="font-mono tabular-nums text-fg3">{interferenceTotal}</span>
                </h3>
              </header>

              <!-- 3A: 移出本阶段训练集（反模式整图，绝不推荐仅删标签） -->
              {@render exclusions()}

              <!-- 3B: 仅删标签 / 词表规范（废弃别名、近义词合并、水印与平台元噪声） -->
              {#if semantic.tagHygiene.length > 0}
                <div class="flex flex-col gap-1" data-testid="studio-hygiene-tag-fixes">
                  <span class="px-1 text-2xs font-medium text-fg3">
                    {m.studio_interference_tag_only_title({ count: semantic.tagHygiene.length })}
                  </span>
                  <ul class="flex flex-col gap-1">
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
                                title={otherNamesTooltip(entry.tag, resolved)}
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
                            {@render preferenceControl(entry.tag, entry.category)}
                            <span class="font-mono text-2xs text-fg3 tabular-nums">{pct}%</span>
                          </div>
                        </div>

                        {#if entry.actionKind === "replace_alias" && entry.targetTag}
                          {@const ids = scope.idsByTag.get(entry.tag)!}
                          <Button
                            variant="outline"
                            size="xs"
                            class="h-auto min-h-6 max-w-full self-start px-2 text-2xs wrap-anywhere whitespace-normal"
                            disabled={distillCtx.saving}
                            onclick={() => distillCtx.onreplaceAlias(entry.tag, entry.targetTag!, ids)}
                            data-testid="studio-hygiene-replace-alias"
                          >
                            {m.studio_hygiene_replace_alias_action({ target: entry.targetTag, count: ids.length })}
                          </Button>
                        {:else if entry.actionKind === "merge_synonyms" && entry.targetTag}
                          {@const ids = scope.idsByTag.get(entry.tag)!}
                          <Button
                            variant="outline"
                            size="xs"
                            class="h-auto min-h-6 max-w-full self-start px-2 text-2xs wrap-anywhere whitespace-normal"
                            disabled={distillCtx.saving}
                            onclick={() => distillCtx.onmergeSynonym(entry.tag, entry.targetTag!, ids)}
                            data-testid="studio-hygiene-merge-synonym"
                          >
                            {m.studio_hygiene_merge_synonym_action({ target: entry.targetTag, count: ids.length })}
                          </Button>
                        {/if}
                      </li>
                    {/each}
                  </ul>
                </div>
              {/if}

              <!-- 3C: 仅删标签（单图稀有噪音，默认不勾选，可按需删词） -->
              {#if singletonNoiseItems.length > 0}
                <div class="flex flex-col gap-1" data-testid="studio-interference-singletons">
                  <span class="px-1 text-2xs font-medium text-fg3">
                    {m.studio_interference_singletons_title({ count: singletonNoiseItems.length })}
                  </span>
                  <ul class="flex flex-col gap-0.5">
                    {#each showAllSingletons ? singletonNoiseItems : singletonNoiseItems.slice(0, SINGLETON_PREVIEW_ROWS) as entry (entry.tag)}
                      {@const checked = isChecked(entry)}
                      {@const resolved = resolvedFor(entry.tag)}
                      {@const otherName = primaryOtherName(resolved, entry.tag)}
                      <li
                        class="group/row flex items-center gap-1.5 rounded-sm px-1.5 py-0.5 text-xs hover:bg-bg2/70"
                        data-distill-tag={entry.tag}
                      >
                        <Checkbox
                          {checked}
                          aria-label={entry.tag}
                          onCheckedChange={(next) => toggleDistillTag(entry.tag, next === true)}
                        />
                        <button
                          type="button"
                          class={cn(
                            "flex min-w-0 flex-1 items-baseline gap-1.5 text-left",
                            TAG_TEXT_CLASS[entry.category],
                            entry.blacklisted && "text-fg3 line-through",
                          )}
                          title={otherNamesTooltip(entry.tag, resolved)}
                          onclick={(event) => ontoggle(entry.tag, event.altKey || event.shiftKey)}
                        >
                          <span class="truncate">{entry.tag}</span>
                          {#if otherName}
                            <span class="max-w-[40%] flex-none truncate text-2xs text-fg3">{otherName}</span>
                          {/if}
                        </button>
                        {@render preferenceControl(entry.tag, entry.category)}
                        <span class="font-mono text-2xs text-fg3 tabular-nums">{entry.count}</span>
                      </li>
                    {/each}
                  </ul>
                  {#if !showAllSingletons && singletonNoiseItems.length > SINGLETON_PREVIEW_ROWS}
                    <button
                      type="button"
                      class="self-start px-1.5 text-2xs text-fg3 hover:text-fg"
                      onclick={() => (showAllSingletons = true)}
                    >
                      {m.studio_freq_more({ count: singletonNoiseItems.length - SINGLETON_PREVIEW_ROWS })}
                    </button>
                  {/if}
                </div>
              {/if}
            </section>
          {/if}
        {/if}
      {/if}
    </div>
  {:else}
    <div class="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-3 py-3">
      <p class="px-2 text-xs text-fg2">{m.studio_freq_total({ count: table.total })}</p>
      {#if effectiveKind && semantic && !semantic.naturalLanguageMode && pendingActionableCount > 0}
        <button
          type="button"
          class="flex items-center gap-2 border-b border-line px-2 pb-2 text-left text-xs text-fg2 transition-colors hover:text-fg"
          onclick={() => (mode = "distill")}
          data-testid="studio-distill-open"
        >
          <SparklesIcon class="size-3.5 flex-none text-warn" />
          <span class="min-w-0 flex-1 truncate">
            {m.studio_creator_groups_summary({
              kind: KIND_LABEL[effectiveKind](),
              bind: semantic.creatorGroups.counts.bindToTrigger,
              keep: semantic.creatorGroups.counts.keepForPrompt,
              interference: interferenceTotal,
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
          <h3 class={cn("flex items-baseline gap-2 px-2 text-xs font-medium", TAG_TEXT_CLASS[group.category])}>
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

  <section class="flex-none border-t border-line px-3" data-testid="studio-blacklist">
    <h3>
      <button type="button" class="flex min-h-row w-full items-center gap-2 text-left text-xs font-medium text-fg2 hover:text-fg"
        aria-expanded={blacklistOpen} onclick={() => (blacklistPreference = !blacklistOpen)} data-testid="studio-blacklist-toggle">
        <span class="flex-1">{gallery ? m.studio_gallery_blacklist() : m.studio_blacklist()}</span>
        <span class="tabular-nums">{blacklist.length}</span>
        <ChevronDownIcon class={cn("size-3.5 transition-transform duration-(--t-color)", !blacklistOpen && "-rotate-90")} />
      </button>
    </h3>
    <div class={cn("flex-col gap-1 pb-2", blacklistOpen ? "flex" : "hidden")}>
      {#if !gallery}
        <p class="text-xs text-fg3" data-testid="studio-blacklist-sync">{m.studio_blacklist_sync()}</p>
      {/if}
      {#if blacklist.length}
        <ul class="flex max-h-20 flex-wrap gap-1 overflow-y-auto">
          {#each blacklist as tag (tag)}
            <li class="flex min-h-6 max-w-full items-center gap-1 rounded-sm border border-line2 px-1 text-xs text-fg2">
              <span class="min-w-0 wrap-anywhere">{tag}</span>
              <button type="button" class="flex size-5 shrink-0 items-center justify-center text-fg3 hover:text-fg"
                aria-label={m.studio_blacklist_remove({ tag })} onclick={() => onblacklist(tag)}>
                <XIcon class="size-3" />
              </button>
            </li>
          {/each}
        </ul>
      {:else}
        <p class="text-xs text-fg3">{m.studio_blacklist_empty()}</p>
      {/if}
      <form onsubmit={addBlacklist}>
        <Input bind:value={adding} class="h-control text-xs" placeholder={m.studio_blacklist_placeholder()}
          aria-label={m.studio_blacklist_placeholder()} />
      </form>
    </div>
  </section>
  {@render settings?.()}
</div>
