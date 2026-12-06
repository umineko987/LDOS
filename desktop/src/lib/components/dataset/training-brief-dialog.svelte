<script lang="ts">
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import PlusIcon from "@lucide/svelte/icons/plus";
  import RefreshCwIcon from "@lucide/svelte/icons/refresh-cw";
  import SearchIcon from "@lucide/svelte/icons/search";
  import TriangleAlertIcon from "@lucide/svelte/icons/triangle-alert";
  import XIcon from "@lucide/svelte/icons/x";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { untrack } from "svelte";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { isAbortError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { datasetKeys, updateDataset, type DatasetDetail } from "#lib/api/queries/datasets.ts";
  import {
    knowledgeStatusQuery,
    refreshKnowledgeEntity,
    searchKnowledgeEntities,
    type KnowledgeEntityKind,
    type KnowledgeEntitySearchResult,
    type KnowledgeSearchKind,
  } from "#lib/api/queries/knowledge.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { normalizeTag } from "#lib/domain/captions.ts";
  import type { BasePriorTier } from "#lib/domain/knowledge-types.ts";
  import {
    readTrainingBrief,
    withTrainingBrief,
    type BasePrior,
    type CharacterMode,
    type ConceptMode,
    type StyleMode,
    type TargetEntity,
    type TargetEntityKind,
    type TrainingBrief,
  } from "#lib/domain/training-brief.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  import type { DatasetContext } from "./context.ts";

  // 训练目标与配方编辑器：绑定 0..N 目标角色/画师/概念或标记为 OC，选择底模先验与解耦模式；
  // 保存时通过 withTrainingBrief(dataset.detail.config, brief) 完整保留 tag_blacklist 等既有配置。
  let {
    open = $bindable(false),
    dataset,
  }: {
    open?: boolean;
    dataset: DatasetContext;
  } = $props();

  const api = useApi();
  const client = useQueryClient();
  const uid = $props.id();

  const knowledgeQ = createQuery(() => ({
    ...knowledgeStatusQuery(api),
    enabled: open,
  }));

  let basePrior = $state<BasePrior>("illustrious_noob");
  let targetEntities = $state.raw<TargetEntity[]>([]);
  let unlistedOc = $state(false);
  let characterMode = $state<CharacterMode>("body_only");
  let styleMode = $state<StyleMode>("absorb_medium");
  let conceptMode = $state<ConceptMode>("pose_action");
  let conceptCoreTagsText = $state("");
  let formTriggers = $state.raw<Readonly<Record<string, string>> | undefined>(undefined);

  let searchInput = $state("");
  let searchKind = $state<KnowledgeSearchKind>("");
  let searching = $state(false);
  let searchResults = $state.raw<KnowledgeEntitySearchResult[]>([]);
  let searchError = $state<string | null>(null);
  let refreshingTag = $state<string | null>(null);

  let saving = $state(false);
  let saveError = $state<string | null>(null);

  const isStyle = $derived(dataset.kind === "style");
  const isConcept = $derived(dataset.kind === "concept");
  const packInstalled = $derived(knowledgeQ.data?.installed ?? true);
  const conceptCoreTagsList = $derived(
    conceptCoreTagsText
      .split(/[,，\n]/)
      .map((item) => item.trim())
      .filter(Boolean),
  );

  function reset() {
    const current = readTrainingBrief(dataset.detail?.config);
    basePrior = current.basePrior;
    targetEntities = [...current.targetEntities];
    unlistedOc = current.unlistedOc;
    characterMode = current.characterMode;
    styleMode = current.styleMode;
    conceptMode = current.conceptMode;
    conceptCoreTagsText = current.conceptCoreTags.join(", ");
    formTriggers = current.formTriggers;
    searchInput = "";
    searchKind = dataset.kind === "style" ? "artist" : dataset.kind === "character" ? "character" : "";
    searchResults = [];
    searchError = null;
    saveError = null;
    saving = false;
  }

  $effect.pre(() => {
    if (open) untrack(reset);
  });

  $effect(() => {
    if (!open) return;
    const q = searchInput.trim();
    const kind = searchKind;
    if (!q) {
      searchResults = [];
      searchError = null;
      searching = false;
      return;
    }
    const controller = new AbortController();
    const timer = setTimeout(async () => {
      searching = true;
      searchError = null;
      try {
        const res = await searchKnowledgeEntities(api, { q, kind, limit: 10 }, controller.signal);
        if (!controller.signal.aborted) searchResults = res.items;
      } catch (error) {
        if (!isAbortError(error) && !controller.signal.aborted) {
          searchError = apiErrorMessage(error);
          searchResults = [];
        }
      } finally {
        if (!controller.signal.aborted) searching = false;
      }
    }, 220);

    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  });

  const PRIOR_LABELS: Record<BasePriorTier, () => string> = {
    strong: m.knowledge_prior_strong,
    moderate: m.knowledge_prior_moderate,
    sparse: m.knowledge_prior_sparse,
    unlisted: m.knowledge_prior_unlisted,
  };

  const PRIOR_TONE: Record<BasePriorTier, string> = {
    strong: "border-ok/35 bg-ok-12 text-ok",
    moderate: "border-info/35 bg-info-12 text-info",
    sparse: "border-warn/35 bg-warn-12 text-warn",
    unlisted: "border-line2 bg-bg2 text-fg2",
  };

  const searchKindOptions = $derived<{ value: KnowledgeSearchKind; label: string }[]>([
    { value: "", label: m.brief_search_kind_all() },
    { value: "character", label: m.brief_search_kind_character() },
    { value: "artist", label: m.brief_search_kind_artist() },
  ]);

  const basePriorOptions = $derived<{ value: BasePrior; label: string }[]>([
    { value: "illustrious_noob", label: m.brief_base_prior_noob() },
    { value: "sdxl_animagine", label: m.brief_base_prior_animagine() },
    { value: "generic", label: m.brief_base_prior_generic() },
  ]);

  const characterModeOptions = $derived<{ value: CharacterMode; label: string }[]>([
    { value: "body_only", label: m.brief_character_mode_body_only() },
    { value: "lock_signature_outfit", label: m.brief_character_mode_lock_outfit() },
    { value: "multi_form", label: m.brief_character_mode_multi_form() },
  ]);

  const styleModeOptions = $derived<{ value: StyleMode; label: string }[]>([
    { value: "absorb_medium", label: m.brief_style_mode_absorb_medium() },
    { value: "keep_medium", label: m.brief_style_mode_keep_medium() },
    { value: "era_scoped", label: m.brief_style_mode_era_scoped() },
  ]);

  const conceptModeOptions = $derived<{ value: ConceptMode; label: string }[]>([
    { value: "pose_action", label: m.brief_concept_mode_pose_action() },
    { value: "outfit_item", label: m.brief_concept_mode_outfit_item() },
    { value: "composition", label: m.brief_concept_mode_composition() },
    { value: "effect_other", label: m.brief_concept_mode_effect_other() },
  ]);

  function entityKey(kind: TargetEntityKind, canonicalTag: string): string {
    return `${kind}:${normalizeTag(canonicalTag)}`;
  }

  function isBound(kind: TargetEntityKind, canonicalTag: string): boolean {
    const key = entityKey(kind, canonicalTag);
    return targetEntities.some((item) => entityKey(item.kind, item.canonicalTag) === key);
  }

  function addEntity(entity: TargetEntity) {
    const key = entityKey(entity.kind, entity.canonicalTag);
    const existing = targetEntities.findIndex((item) => entityKey(item.kind, item.canonicalTag) === key);
    if (existing >= 0) {
      targetEntities = targetEntities.map((item, idx) => (idx === existing ? entity : item));
    } else {
      targetEntities = [...targetEntities, entity];
    }
    if (unlistedOc) unlistedOc = false;
  }

  function removeEntity(kind: TargetEntityKind, canonicalTag: string) {
    const key = entityKey(kind, canonicalTag);
    targetEntities = targetEntities.filter((item) => entityKey(item.kind, item.canonicalTag) !== key);
  }

  function bindFromResult(item: KnowledgeEntitySearchResult) {
    addEntity({
      kind: item.kind,
      canonicalTag: item.canonical_tag,
      displayName: item.display_name || item.other_names[0] || item.canonical_tag,
      ...(item.base_character ? { baseCharacter: item.base_character } : {}),
      priorTier: item.base_prior_tier,
      danbooruCount: item.danbooru_count,
      soloCount: item.solo_count,
      isBanned: item.is_banned,
    });
  }

  function inferManualKind(): TargetEntityKind {
    if (searchKind === "artist") return "artist";
    if (searchKind === "character") return "character";
    if (isStyle) return "artist";
    if (isConcept) return "concept";
    return "character";
  }

  function entityKindLabel(kind: TargetEntityKind): string {
    if (kind === "artist") return m.brief_search_kind_artist();
    if (kind === "concept") return m.brief_search_kind_concept();
    return m.brief_search_kind_character();
  }

  function addManualTag() {
    const raw = searchInput.trim();
    if (!raw) return;
    const canonical = raw.replace(/\s+/g, "_");
    addEntity({
      kind: inferManualKind(),
      canonicalTag: canonical,
      displayName: raw,
      priorTier: "unlisted",
    });
    searchInput = "";
  }

  async function refreshEntity(kind: KnowledgeEntityKind, rawTag: string) {
    const tag = rawTag.trim().replace(/\s+/g, "_");
    if (!tag || refreshingTag) return;
    refreshingTag = `${kind}:${tag}`;
    try {
      const profile = await refreshKnowledgeEntity(api, kind, tag);
      addEntity({
        kind: profile.kind,
        canonicalTag: profile.canonical_tag || tag,
        displayName: profile.other_names[0] || profile.canonical_tag || tag,
        ...(profile.base_character ? { baseCharacter: profile.base_character } : {}),
        priorTier: profile.base_prior_tier,
        danbooruCount: profile.danbooru_count,
        soloCount: profile.solo_count,
        isBanned: profile.is_banned,
      });
      toast.success(m.brief_entity_refreshed({ tag: profile.canonical_tag || tag }));
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      refreshingTag = null;
    }
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (saving) return;
    saving = true;
    saveError = null;
    try {
      const nextBrief: TrainingBrief = {
        basePrior,
        targetEntities,
        unlistedOc: isConcept ? false : unlistedOc,
        characterMode,
        styleMode,
        conceptMode,
        conceptCoreTags: conceptCoreTagsList,
        ...(formTriggers ? { formTriggers } : {}),
      };

      const nextConfig = withTrainingBrief(dataset.detail?.config, nextBrief);
      const updated = await updateDataset(api, dataset.id, { config: nextConfig });
      client.setQueryData<DatasetDetail>(datasetKeys.detail(dataset.id), updated);
      void client.invalidateQueries({ queryKey: datasetKeys.list() });
      toast.success(m.brief_saved_toast());
      open = false;
    } catch (error) {
      saveError = apiErrorMessage(error);
    } finally {
      saving = false;
    }
  }

  useOverlay(() => open, { id: "dataset-brief" });
</script>

<Dialog.Root bind:open>
  <Dialog.Content class="max-h-[88vh] w-[min(640px,94vw)] overflow-y-auto" data-testid="training-brief-dialog">
    <Dialog.Header>
      <Dialog.Title>{m.brief_dialog_title()}</Dialog.Title>
      <Dialog.Description>{m.brief_dialog_hint()}</Dialog.Description>
    </Dialog.Header>

    <form class="flex flex-col gap-4" onsubmit={submit} id="brief-form-{uid}">
      {#if !packInstalled}
        <div
          class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line2 bg-bg2/70 px-3 py-2 text-2xs text-fg2"
          role="status"
          data-testid="brief-pack-notice"
        >
          <span>{m.knowledge_uninstalled_notice()}</span>
          <a
            href="#/settings/models"
            class="shrink-0 font-medium text-fg underline underline-offset-4 hover:text-gold"
            onclick={() => (open = false)}
          >
            {m.knowledge_open_settings()}
          </a>
        </div>
      {/if}

      {#if !isConcept}
        <!-- OC / 未收录画师一等公民开关 -->
        <div class="flex flex-col gap-1 rounded-md border border-line bg-bg2/45 px-3 py-2.5">
          <label class="flex items-center gap-2 text-xs font-medium text-fg">
            <Checkbox
              checked={unlistedOc}
              onCheckedChange={(value) => (unlistedOc = value === true)}
              data-testid="brief-oc-toggle"
            />
            {m.brief_oc_toggle()}
          </label>
          <p class="ps-6 text-2xs text-fg3">{m.brief_oc_hint()}</p>
        </div>
      {/if}

      <!-- 知识库实体搜索与绑定（支持 0..N，含联网刷新） -->
      <div class="flex flex-col gap-2">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-xs font-medium text-fg2">{m.brief_entities_label()}</span>
          <Segmented
            size="sm"
            label={m.brief_entities_label()}
            value={searchKind}
            options={searchKindOptions}
            onchange={(next) => (searchKind = next)}
          />
        </div>

        <div class="flex items-center gap-1.5">
          <div class="relative flex-1">
            <SearchIcon class="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-fg3" />
            <Input
              type="search"
              class="h-8 pl-8 text-xs"
              placeholder={m.brief_search_placeholder()}
              bind:value={searchInput}
              data-testid="brief-entity-search"
            />
          </div>
          {#if searchInput.trim()}
            <Button
              type="button"
              variant="outline"
              size="sm"
              onclick={addManualTag}
              data-testid="brief-entity-manual-add"
            >
              <PlusIcon class="size-3.5" data-icon="inline-start" />
              {m.brief_entity_manual_add()}
            </Button>
            {#if inferManualKind() !== "concept"}
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={refreshingTag !== null}
                onclick={() => void refreshEntity(inferManualKind() as KnowledgeEntityKind, searchInput)}
                data-testid="brief-entity-live-refresh"
              >
                {#if refreshingTag !== null}
                  <LoaderCircleIcon class="size-3.5 animate-spin" data-icon="inline-start" />
                  {m.brief_entity_refreshing()}
                {:else}
                  <RefreshCwIcon class="size-3.5" data-icon="inline-start" />
                  {m.brief_entity_refresh()}
                {/if}
              </Button>
            {/if}
          {/if}
        </div>

        {#if searchError}
          <p class="text-xs text-danger" role="alert">{searchError}</p>
        {:else if searching}
          <p class="text-2xs text-fg3" role="status">{m.brief_search_loading()}</p>
        {:else if searchInput.trim() && searchResults.length === 0}
          <p class="text-2xs text-fg3">{m.brief_search_empty()}</p>
        {:else if searchResults.length > 0}
          <ul
            class="flex max-h-44 flex-col divide-y divide-line overflow-y-auto rounded-md border border-line bg-bg0/75"
            data-testid="brief-search-results"
          >
            {#each searchResults as item (`${item.kind}:${item.canonical_tag}`)}
              {@const bound = isBound(item.kind, item.canonical_tag)}
              <li class="flex items-center gap-2 px-3 py-1.5 text-xs hover:bg-bg2/60">
                <Badge variant="outline" class="shrink-0 text-2xs">
                  {item.kind === "artist" ? m.brief_search_kind_artist() : m.brief_search_kind_character()}
                </Badge>
                <div class="flex min-w-0 flex-1 flex-col">
                  <div class="flex items-center gap-1.5">
                    <span class="truncate font-mono text-fg">{item.canonical_tag}</span>
                    <span class="shrink-0 rounded-sm border px-1 py-0 text-2xs {PRIOR_TONE[item.base_prior_tier]}">
                      {PRIOR_LABELS[item.base_prior_tier]()}
                    </span>
                    {#if item.is_banned}
                      <span class="shrink-0 text-2xs text-warn" title={m.brief_entity_banned()}>
                        <TriangleAlertIcon class="inline size-3" />
                      </span>
                    {/if}
                  </div>
                  {#if item.other_names.length || item.copyright}
                    <span class="truncate text-2xs text-fg3">
                      {item.other_names.slice(0, 3).join(" / ")}{#if item.copyright} · {item.copyright}{/if}
                    </span>
                  {/if}
                </div>
                <span class="shrink-0 font-mono text-2xs text-fg3 tabular-nums">
                  {item.kind === "character"
                    ? m.brief_entity_stats({ posts: item.danbooru_count.toLocaleString(), solo: item.solo_count.toLocaleString() })
                    : m.brief_entity_artist_stats({ posts: item.danbooru_count.toLocaleString() })}
                </span>
                <Button
                  type="button"
                  size="xs"
                  variant={bound ? "secondary" : "outline"}
                  onclick={() => (bound ? removeEntity(item.kind, item.canonical_tag) : bindFromResult(item))}
                >
                  {bound ? m.brief_entity_bound() : m.brief_entity_add()}
                </Button>
              </li>
            {/each}
          </ul>
        {/if}

        {#if targetEntities.length > 0}
          <div class="flex flex-wrap gap-1.5 pt-0.5" data-testid="brief-bound-entities">
            {#each targetEntities as entity (`${entity.kind}:${entity.canonicalTag}`)}
              {@const tier = entity.priorTier ?? "unlisted"}
              {@const isRefreshing = refreshingTag === `${entity.kind}:${entity.canonicalTag}`}
              <div class="flex items-center gap-1.5 rounded-md border border-line2 bg-bg2 px-2 py-1 text-xs">
                <Badge variant="outline" class="px-1 py-0 text-2xs">
                  {entityKindLabel(entity.kind)}
                </Badge>
                <span class="font-mono text-fg">{entity.canonicalTag}</span>
                <span class="rounded-sm border px-1 py-0 text-2xs {PRIOR_TONE[tier]}">
                  {PRIOR_LABELS[tier]()}
                </span>
                {#if entity.danbooruCount !== undefined}
                  <span class="font-mono text-2xs text-fg3 tabular-nums">{entity.danbooruCount.toLocaleString()}</span>
                {/if}
                {#if entity.kind !== "concept"}
                  <button
                    type="button"
                    class="rounded p-0.5 text-fg3 transition-colors hover:bg-bg3 hover:text-fg"
                    title={m.brief_entity_refresh()}
                    disabled={refreshingTag !== null}
                    onclick={() => void refreshEntity(entity.kind as KnowledgeEntityKind, entity.canonicalTag)}
                  >
                    <RefreshCwIcon class="size-3 {isRefreshing ? 'animate-spin' : ''}" />
                  </button>
                {/if}
                <button
                  type="button"
                  class="rounded p-0.5 text-fg3 transition-colors hover:bg-bg3 hover:text-danger"
                  aria-label={m.brief_entity_remove()}
                  onclick={() => removeEntity(entity.kind, entity.canonicalTag)}
                >
                  <XIcon class="size-3" />
                </button>
              </div>
            {/each}
          </div>
        {/if}
      </div>

      <!-- 目标底模先验 -->
      <div class="flex flex-col gap-1.5">
        <span class="text-xs font-medium text-fg2">{m.brief_base_prior_label()}</span>
        <Segmented
          size="sm"
          label={m.brief_base_prior_label()}
          value={basePrior}
          options={basePriorOptions}
          onchange={(next) => (basePrior = next)}
          class="self-start"
          data-testid="brief-base-prior"
        />
      </div>

      <!-- 角色 / 画风 / 概念解耦模式 -->
      {#if isStyle}
        <div class="flex flex-col gap-1.5">
          <span class="text-xs font-medium text-fg2">{m.brief_style_mode_label()}</span>
          <Segmented
            size="sm"
            label={m.brief_style_mode_label()}
            value={styleMode}
            options={styleModeOptions}
            onchange={(next) => (styleMode = next)}
            class="self-start"
            data-testid="brief-style-mode"
          />
          <p class="text-2xs text-fg3">
            {#if styleMode === "absorb_medium"}
              {m.brief_style_mode_absorb_medium_hint()}
            {:else if styleMode === "keep_medium"}
              {m.brief_style_mode_keep_medium_hint()}
            {:else}
              {m.brief_style_mode_era_scoped_hint()}
            {/if}
          </p>
        </div>
      {:else if isConcept}
        <div class="flex flex-col gap-3">
          <div class="flex flex-col gap-1.5">
            <span class="text-xs font-medium text-fg2">{m.brief_concept_mode_label()}</span>
            <Segmented
              size="sm"
              label={m.brief_concept_mode_label()}
              value={conceptMode}
              options={conceptModeOptions}
              onchange={(next) => (conceptMode = next)}
              class="self-start"
              data-testid="brief-concept-mode"
            />
            <p class="text-2xs text-fg3">
              {#if conceptMode === "pose_action"}
                {m.brief_concept_mode_pose_action_hint()}
              {:else if conceptMode === "outfit_item"}
                {m.brief_concept_mode_outfit_item_hint()}
              {:else if conceptMode === "composition"}
                {m.brief_concept_mode_composition_hint()}
              {:else}
                {m.brief_concept_mode_effect_other_hint()}
              {/if}
            </p>
          </div>

          <div class="flex flex-col gap-1.5">
            <label for="brief-concept-core-tags-{uid}" class="text-xs font-medium text-fg2">
              {m.brief_concept_core_tags_label()}
            </label>
            <Input
              id="brief-concept-core-tags-{uid}"
              class="h-8 font-mono text-xs"
              placeholder={m.brief_concept_core_tags_placeholder()}
              bind:value={conceptCoreTagsText}
              data-testid="brief-concept-core-tags"
            />
            <p class="text-2xs text-fg3">{m.brief_concept_core_tags_hint()}</p>
            {#if conceptCoreTagsList.length > 0}
              <div class="flex flex-wrap gap-1 pt-0.5" data-testid="brief-concept-core-chips">
                {#each conceptCoreTagsList as tag (tag)}
                  <Badge variant="secondary" class="font-mono text-2xs">{tag}</Badge>
                {/each}
              </div>
            {/if}
          </div>
        </div>
      {:else}
        <div class="flex flex-col gap-1.5">
          <span class="text-xs font-medium text-fg2">{m.brief_character_mode_label()}</span>
          <Segmented
            size="sm"
            label={m.brief_character_mode_label()}
            value={characterMode}
            options={characterModeOptions}
            onchange={(next) => (characterMode = next)}
            class="self-start"
            data-testid="brief-character-mode"
          />
          <p class="text-2xs text-fg3">
            {#if characterMode === "body_only"}
              {m.brief_character_mode_body_only_hint()}
            {:else if characterMode === "lock_signature_outfit"}
              {m.brief_character_mode_lock_outfit_hint()}
            {:else}
              {m.brief_character_mode_multi_form_hint()}
            {/if}
          </p>
        </div>
      {/if}

      {#if saveError}
        <p class="text-xs text-danger" role="alert">{saveError}</p>
      {/if}
    </form>

    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}<Button variant="ghost" {...props}>{m.common_cancel()}</Button>{/snippet}
      </Dialog.Close>
      <Button variant="primary" type="submit" form="brief-form-{uid}" disabled={saving} data-testid="brief-save">
        {m.common_save()}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
