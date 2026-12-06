<script lang="ts">
  import DatabaseIcon from "@lucide/svelte/icons/database";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import PlusIcon from "@lucide/svelte/icons/plus";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    createKnowledgePersonalCard,
    deleteKnowledgeOverride,
    deleteKnowledgePersonalCard,
    installKnowledgePack,
    invalidateKnowledge,
    invalidateKnowledgePersonal,
    knowledgeOverridesQuery,
    knowledgePersonalCardsQuery,
    knowledgeStatusQuery,
    removeKnowledgePack,
    upsertKnowledgeOverride,
    type KnowledgeInstallPackRequest,
    type KnowledgePersonalCard,
  } from "#lib/api/queries/knowledge.ts";
  import { InstallButton, LicenseDialog, MODEL_USE_LABELS, ModelStatus, useModelInstaller } from "#lib/components/model-install/index.ts";
  import { MODEL_GUIDANCE_LABELS } from "#lib/components/model-install/labels.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
  import { LORA_SLOTS, type LoraSlot } from "#lib/domain/knowledge-types.ts";
  import { byKey, canInstall, formatBytes, type ModelItem } from "#lib/domain/models.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  import DownloadSettings from "./download-settings.svelte";

  // 设置 › 模型：模型表（含 Kaloscope 2.0）+ 领域知识包按需管理与个人知识层 + 下载设置。
  const api = useApi();
  const client = useQueryClient();
  const installer = useModelInstaller();

  const FAMILIES: { id: ModelItem["family"]; label: () => string }[] = [
    { id: "dedup", label: m.models_family_dedup },
    { id: "tagger", label: m.models_family_tagger },
  ];

  const groups = $derived(
    FAMILIES.map((family) => ({ ...family, items: installer.items.filter((item) => item.family === family.id) })).filter(
      (group) => group.items.length,
    ),
  );
  // 安装中的也算进来，标题栏按钮才会显示「安装中…」。
  const installable = $derived(installer.items.filter((item) => canInstall(item) || item.status === "installing").map((item) => item.key));

  function companions(item: ModelItem): string | null {
    if (!item.installs_with.length) return null;
    const index = byKey(installer.items);
    const names = item.installs_with.map((key) => index.get(key)?.display_name ?? key);
    return m.models_installs_with({ names: new Intl.ListFormat(i18n.current, { type: "conjunction" }).format(names) });
  }

  const MODEL_TECH: Partial<Record<string, string>> = {
    sscd: "TorchScript · sscd_disc_mixup.torchscript.pt · 288 × 288",
    dino: "PyTorch · dinov2_vits14_pretrain.pth · 224 × 224",
    "kaloscope-style": "ONNX · kaloscope_2-0.onnx + class_mapping.csv · 448 × 448",
    completeness: "ONNX · completeness_mobilenetv3_v2.2_dist.onnx · 384 × 384",
    monochrome: "ONNX · monochrome_mobilenetv3_large_100_dist.onnx · 384 × 384",
    ccip: "ONNX · ccip_feat.onnx + ccip_metric.onnx · 384 × 384",
    "wd-vit-v3": "ONNX · model.onnx + selected_tags.csv · 448 × 448",
    "wd-convnext-v3": "ONNX · model.onnx + selected_tags.csv · 448 × 448",
    "wd-swinv2-v3": "ONNX · model.onnx + selected_tags.csv · 448 × 448",
    "wd-vit-large-v3": "ONNX · model.onnx + selected_tags.csv · 448 × 448",
    "wd-eva02-large-v3": "ONNX · model.onnx + selected_tags.csv · 448 × 448",
    "wd-eva02-2026-canary": "PyTorch (timm) · model.safetensors + selected_tags.csv · 448 × 448",
    "pixai-tagger-v1": "PyTorch (HF) · model.safetensors + tagger_pipeline.py · 448 × 448",
    "cl-tagger-v2": "ONNX · v2_00/model.onnx + model_vocabulary.json · 448 × 448",
  };

  // ---- 领域知识包（Tier 1 离线词库 + Tier 3 个人覆盖/实体卡） ----

  const knowledgeQ = createQuery(() => knowledgeStatusQuery(api));
  const overridesQ = createQuery(() => knowledgeOverridesQuery(api));
  const cardsQ = createQuery(() => knowledgePersonalCardsQuery(api));

  const kStatus = $derived(knowledgeQ.data);
  const overrides = $derived(overridesQ.data ?? []);
  const cards = $derived(cardsQ.data ?? []);

  type PackMode = "fetch_hf" | "remote" | "seed_minimal";
  let packMode = $state<PackMode>("fetch_hf");
  let remoteUrl = $state("");
  let remoteSha = $state("");
  let packBusy = $state(false);
  let packError = $state<string | null>(null);

  type PersonalTab = "overrides" | "cards";
  let personalTab = $state<PersonalTab>("overrides");

  let ovScope = $state("global");
  let ovTag = $state("");
  let ovSlot = $state<LoraSlot>("identity_permanent");
  let ovExcludeImage = $state(false);
  let ovBusy = $state(false);

  let cardKind = $state<KnowledgePersonalCard["kind"]>("character");
  let cardName = $state("");
  let cardTag = $state("");
  let cardIsOc = $state(true);
  let cardTagsText = $state("");
  let cardNotes = $state("");
  let cardBusy = $state(false);

  const SLOT_LABELS: Record<LoraSlot, () => string> = {
    identity_permanent: m.knowledge_slot_identity_permanent,
    identity_mutable: m.knowledge_slot_identity_mutable,
    ambiguous_accessory: m.knowledge_slot_ambiguous_accessory,
    scene_composition: m.knowledge_slot_scene_composition,
    expression_pose: m.knowledge_slot_expression_pose,
    environment_lighting: m.knowledge_slot_environment_lighting,
    style_medium: m.knowledge_slot_style_medium,
    quality_noise_meta: m.knowledge_slot_quality_noise_meta,
  };

  const packModeOptions = $derived<{ value: PackMode; label: string }[]>([
    { value: "fetch_hf", label: m.knowledge_install_mode_hf() },
    { value: "remote", label: m.knowledge_install_mode_remote() },
    { value: "seed_minimal", label: m.knowledge_install_mode_seed() },
  ]);

  const personalTabOptions = $derived<{ value: PersonalTab; label: string }[]>([
    { value: "overrides", label: m.knowledge_tab_overrides({ count: overrides.length }) },
    { value: "cards", label: m.knowledge_tab_cards({ count: cards.length }) },
  ]);

  const cardKindOptions = $derived<{ value: KnowledgePersonalCard["kind"]; label: string }[]>([
    { value: "character", label: m.knowledge_card_kind_character() },
    { value: "style", label: m.knowledge_card_kind_style() },
  ]);

  const packSizeLabel = $derived(kStatus?.installed ? formatBytes(kStatus.pack_size_bytes, i18n.current) : null);
  const canInstallPack = $derived(
    !packBusy &&
      !kStatus?.installing &&
      (packMode !== "remote" || remoteUrl.trim().length > 0),
  );

  async function handleInstallPack() {
    if (!canInstallPack) return;
    packBusy = true;
    packError = null;
    try {
      const body: KnowledgeInstallPackRequest =
        packMode === "remote"
          ? {
              mode: "remote",
              url: remoteUrl.trim(),
              ...(remoteSha.trim() ? { expected_sha256: remoteSha.trim() } : {}),
            }
          : { mode: packMode };
      await installKnowledgePack(api, body);
      await invalidateKnowledge(client);
      toast.success(m.knowledge_install_started());
    } catch (error) {
      packError = apiErrorMessage(error);
    } finally {
      packBusy = false;
    }
  }

  async function handleRemovePack() {
    if (packBusy || kStatus?.installing) return;
    packBusy = true;
    packError = null;
    try {
      await removeKnowledgePack(api);
      await invalidateKnowledge(client);
      toast.success(m.knowledge_removed_toast());
    } catch (error) {
      packError = apiErrorMessage(error);
    } finally {
      packBusy = false;
    }
  }

  async function handleSaveOverride(event: SubmitEvent) {
    event.preventDefault();
    const tag = ovTag.trim();
    const scope = ovScope.trim() || "global";
    if (!tag || ovBusy) return;
    ovBusy = true;
    try {
      await upsertKnowledgeOverride(api, {
        scope,
        tag,
        lora_slot: ovSlot,
        image_action_hint: ovExcludeImage ? "exclude_image" : "",
      });
      await invalidateKnowledgePersonal(client);
      toast.success(m.knowledge_override_saved({ tag }));
      ovTag = "";
      ovExcludeImage = false;
    } catch (error) {
      toast.error(m.knowledge_action_failed({ reason: apiErrorMessage(error) }));
    } finally {
      ovBusy = false;
    }
  }

  async function handleDeleteOverride(scope: string, tag: string) {
    try {
      await deleteKnowledgeOverride(api, scope, tag);
      await invalidateKnowledgePersonal(client);
      toast.success(m.knowledge_override_deleted({ tag }));
    } catch (error) {
      toast.error(m.knowledge_action_failed({ reason: apiErrorMessage(error) }));
    }
  }

  async function handleAddCard(event: SubmitEvent) {
    event.preventDefault();
    const name = cardName.trim();
    if (!name || cardBusy) return;
    const tagList = cardTagsText
      .split(/[,，\n]/)
      .map((item) => item.trim())
      .filter(Boolean);
    cardBusy = true;
    try {
      await createKnowledgePersonalCard(api, {
        kind: cardKind,
        name,
        canonical_tag: cardTag.trim() || undefined,
        is_oc: cardIsOc,
        looks: cardKind === "character" ? tagList : [],
        style_medium_tags: cardKind === "style" ? tagList : [],
        notes: cardNotes.trim() || undefined,
      });
      await invalidateKnowledgePersonal(client);
      toast.success(m.knowledge_card_saved({ name }));
      cardName = "";
      cardTag = "";
      cardTagsText = "";
      cardNotes = "";
    } catch (error) {
      toast.error(m.knowledge_action_failed({ reason: apiErrorMessage(error) }));
    } finally {
      cardBusy = false;
    }
  }

  async function handleDeleteCard(cardId: string) {
    try {
      await deleteKnowledgePersonalCard(api, cardId);
      await invalidateKnowledgePersonal(client);
      toast.success(m.knowledge_card_deleted());
    } catch (error) {
      toast.error(m.knowledge_action_failed({ reason: apiErrorMessage(error) }));
    }
  }
</script>

<PageHeader title={m.nav_settings_models()} subtitle={m.models_subtitle()}>
  {#snippet actions()}
    <InstallButton {installer} keys={installable} label={m.models_install_all()} variant="primary" />
  {/snippet}
</PageHeader>

<div class="flex max-w-[1120px] flex-col gap-6 px-7 py-5" data-testid="models">
  {#if installer.error}
    <p class="rounded-lg border border-danger/30 bg-danger-12/45 px-4 py-3 text-sm text-danger" role="alert" data-testid="models-error">
      {m.models_load_failed({ reason: apiErrorMessage(installer.error) })}
    </p>
  {:else if installer.loaded && !groups.length}
    <p class="text-sm text-fg3">{m.models_empty()}</p>
  {/if}

  {#each groups as group (group.id)}
    <section aria-labelledby="models-{group.id}" class="flex flex-col gap-2.5">
      <h2 id="models-{group.id}" class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{group.label()}</h2>
      <div class="overflow-hidden rounded-lg border border-line bg-bg1/70">
        <div class="overflow-x-auto">
          <table class="w-full min-w-[800px] table-fixed border-collapse text-left">
            <colgroup>
              <col class="min-w-[220px]" />
              <col class="w-[136px]" />
              <col class="w-[80px]" />
              <col class="w-[152px]" />
              <col class="w-[108px]" />
              <col class="w-[92px]" />
            </colgroup>
            <thead>
              <tr class="border-b border-line bg-bg2/45 text-2xs text-fg3">
                <th scope="col" class="py-2 pl-4 font-medium">{m.models_column_model()}</th>
                <th scope="col" class="py-2 font-medium">{m.models_column_status()}</th>
                <th scope="col" class="py-2 text-right font-medium">{m.models_column_size()}</th>
                <th scope="col" class="py-2 pl-4 font-medium">{m.models_column_license()}</th>
                <th scope="col" class="py-2 font-medium">{m.models_column_used_by()}</th>
                <th scope="col" class="py-2 pr-4"><span class="sr-only">{m.models_install()}</span></th>
              </tr>
            </thead>
            <tbody>
              {#each group.items as item (item.key)}
                {@const size = formatBytes(item.size_bytes, i18n.current)}
                {@const together = companions(item)}
                {@const guidance = MODEL_GUIDANCE_LABELS[item.key]?.()}
                {@const tech = MODEL_TECH[item.key]}
                <tr class="h-row border-b border-line align-middle transition-colors last:border-b-0 hover:bg-bg2/45" data-model={item.key} data-status={item.status}>
                  <td class="py-2 pr-3 pl-4">
                    <div class="flex min-w-0 flex-col gap-0.5">
                      <span class="truncate text-sm font-medium text-fg">{item.display_name}</span>
                      {#if guidance || together}
                        <span class="text-2xs leading-4 text-fg2">
                          {#if guidance}{guidance}{/if}{#if guidance && together}<span class="text-fg3"> · </span>{/if}{#if together}<span class="text-fg3">{together}</span>{/if}
                        </span>
                      {/if}
                      <details class="text-2xs text-fg3" data-testid="model-tech-details">
                        <summary class="w-fit cursor-pointer select-none hover:text-fg2">{m.models_tech_summary()}</summary>
                        <span class="mt-0.5 block font-mono text-fg3">
                          {item.key}{#if tech} · {tech}{/if}
                        </span>
                      </details>
                    </div>
                  </td>
                  <td class="py-2 pr-3"><ModelStatus {item} /></td>
                  <td class="py-2 text-right font-mono text-xs text-fg2 tabular-nums">{size ?? "—"}</td>
                  <td class="py-2 pl-4">
                    <div class="flex min-w-0 items-center gap-1.5">
                      <a
                        href={item.source_url}
                        target="_blank"
                        rel="noreferrer"
                        class="truncate text-xs text-fg2 underline-offset-4 hover:text-fg hover:underline"
                        title={item.source_url}
                      >
                        {item.license ?? m.models_license_unknown()}
                      </a>
                      {#if item.gated}<Badge variant="outline">{m.models_license_gated()}</Badge>{/if}
                    </div>
                  </td>
                  <td class="py-2">
                    <div class="flex flex-wrap gap-1">
                      {#each item.used_by as use (use)}<Badge variant="secondary">{MODEL_USE_LABELS[use]()}</Badge>{/each}
                    </div>
                  </td>
                  <td class="py-2 pr-4 text-right">
                    {#if canInstall(item)}
                      <InstallButton {installer} keys={[item.key]} label={item.status === "failed" ? m.models_retry() : undefined} variant="outline" size="xs" />
                    {/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    </section>
  {/each}

  <!-- 领域知识包（Tier 1 离线 SQLite+FTS5 + Tier 3 个人覆盖/实体卡） -->
  <section
    aria-labelledby="knowledge-pack-title"
    class="flex flex-col gap-4 rounded-lg border border-line bg-bg1/70 p-5"
    data-testid="knowledge-pack-section"
  >
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div class="flex min-w-0 flex-1 flex-col gap-0.5">
        <div class="flex flex-wrap items-center gap-2">
          <DatabaseIcon class="size-4 text-fg2" aria-hidden="true" />
          <h2 id="knowledge-pack-title" class="text-sm font-semibold text-fg">{m.knowledge_section_title()}</h2>
          {#if kStatus}
            <span
              class="rounded-full border px-2 py-px text-2xs font-medium {kStatus.installing
                ? 'border-warn/35 bg-warn-12 text-warn'
                : kStatus.installed
                  ? 'border-ok/35 bg-ok-12 text-ok'
                  : 'border-line2 bg-bg2 text-fg2'}"
              data-testid="knowledge-pack-status"
              data-installed={kStatus.installed ? "true" : "false"}
            >
              {kStatus.installing
                ? m.knowledge_status_installing()
                : kStatus.installed
                  ? m.knowledge_status_installed()
                  : m.knowledge_status_uninstalled()}
            </span>
          {/if}
        </div>
        <p class="text-xs text-fg3">{m.knowledge_section_subtitle()}</p>
        {#if kStatus?.meta}
          <p class="font-mono text-2xs text-fg3 tabular-nums">
            {m.knowledge_version({ version: kStatus.meta.pack_version })}
            {#if packSizeLabel} · {packSizeLabel}{/if}
            {#if kStatus.meta.built_at} · {m.knowledge_built_at({ time: kStatus.meta.built_at.slice(0, 10) })}{/if}
          </p>
        {/if}
      </div>

      {#if kStatus?.installed}
        <Button
          variant="outline"
          size="sm"
          class="text-danger hover:text-danger"
          disabled={packBusy || kStatus.installing}
          onclick={() => void handleRemovePack()}
          data-testid="knowledge-pack-remove"
        >
          <Trash2Icon class="size-3.5" data-icon="inline-start" />
          {m.knowledge_remove_action()}
        </Button>
      {/if}
    </div>

    {#if knowledgeQ.isError}
      <p class="text-xs text-danger" role="alert">
        {m.knowledge_load_failed({ reason: apiErrorMessage(knowledgeQ.error) })}
      </p>
    {:else if kStatus}
      <div class="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-6" data-testid="knowledge-pack-counts">
        <div class="flex flex-col rounded-md border border-line bg-bg2/45 px-3 py-2">
          <span class="text-2xs text-fg3">{m.knowledge_stat_tags()}</span>
          <span class="font-mono text-sm font-medium text-fg tabular-nums">{kStatus.counts.tags.toLocaleString()}</span>
        </div>
        <div class="flex flex-col rounded-md border border-line bg-bg2/45 px-3 py-2">
          <span class="text-2xs text-fg3">{m.knowledge_stat_characters()}</span>
          <span class="font-mono text-sm font-medium text-fg tabular-nums">{kStatus.counts.characters.toLocaleString()}</span>
        </div>
        <div class="flex flex-col rounded-md border border-line bg-bg2/45 px-3 py-2">
          <span class="text-2xs text-fg3">{m.knowledge_stat_artists()}</span>
          <span class="font-mono text-sm font-medium text-fg tabular-nums">{kStatus.counts.artists.toLocaleString()}</span>
        </div>
        <div class="flex flex-col rounded-md border border-line bg-bg2/45 px-3 py-2">
          <span class="text-2xs text-fg3">{m.knowledge_stat_relations()}</span>
          <span class="font-mono text-sm font-medium text-fg tabular-nums">
            {(kStatus.counts.tag_aliases + kStatus.counts.tag_implications).toLocaleString()}
          </span>
        </div>
        <div class="flex flex-col rounded-md border border-line bg-bg2/45 px-3 py-2">
          <span class="text-2xs text-fg3">{m.knowledge_stat_cache()}</span>
          <span class="font-mono text-sm font-medium text-fg tabular-nums">{kStatus.cache_entries.toLocaleString()}</span>
        </div>
        <div class="flex flex-col rounded-md border border-line bg-bg2/45 px-3 py-2">
          <span class="text-2xs text-fg3">{m.knowledge_stat_personal()}</span>
          <span class="font-mono text-sm font-medium text-fg tabular-nums">
            {kStatus.personal_overrides} / {kStatus.personal_cards}
          </span>
        </div>
      </div>

      <!-- 安装 / 更新面板 -->
      <div class="flex flex-col gap-2.5 border-t border-line pt-3">
        <div class="flex flex-wrap items-center gap-3">
          <span class="text-xs text-fg2">{m.knowledge_install_mode_label()}</span>
          <Segmented
            size="sm"
            label={m.knowledge_install_mode_label()}
            value={packMode}
            options={packModeOptions}
            onchange={(next) => {
              packMode = next;
              packError = null;
            }}
            data-testid="knowledge-pack-mode"
          />
          <Button
            variant={kStatus.installed ? "outline" : "primary"}
            size="sm"
            disabled={!canInstallPack}
            onclick={() => void handleInstallPack()}
            data-testid="knowledge-pack-install"
          >
            {#if packBusy || kStatus.installing}
              <LoaderCircleIcon class="size-3.5 animate-spin" data-icon="inline-start" />
              {m.knowledge_status_installing()}
            {:else}
              {kStatus.installed ? m.knowledge_update_action() : m.knowledge_install_action()}
            {/if}
          </Button>
        </div>

        <p class="text-2xs text-fg3">
          {#if packMode === "fetch_hf"}
            {m.knowledge_install_hf_hint()}
          {:else if packMode === "remote"}
            {m.knowledge_install_remote_hint()}
          {:else}
            {m.knowledge_install_seed_hint()}
          {/if}
        </p>

        {#if packMode === "remote"}
          <div class="grid max-w-[680px] gap-2 sm:grid-cols-[minmax(0,1fr)_220px]">
            <Input
              type="url"
              autocomplete="off"
              spellcheck={false}
              placeholder={m.knowledge_install_url_placeholder()}
              bind:value={remoteUrl}
              data-testid="knowledge-pack-url"
            />
            <Input
              autocomplete="off"
              spellcheck={false}
              class="font-mono text-xs"
              placeholder={m.knowledge_install_sha_placeholder()}
              bind:value={remoteSha}
              data-testid="knowledge-pack-sha"
            />
          </div>
        {/if}

        {#if kStatus.installing && kStatus.install_message}
          <p class="text-xs text-fg2" role="status">{kStatus.install_message}</p>
        {/if}
        {#if packError || kStatus.last_error}
          <p class="text-xs text-danger" role="alert">
            {m.knowledge_action_failed({ reason: packError ?? kStatus.last_error ?? "" })}
          </p>
        {/if}
      </div>

      <!-- 个人知识层：标签槽位覆盖与本地实体卡片 -->
      <details class="flex flex-col gap-3 border-t border-line pt-3" data-testid="knowledge-personal-panel">
        <summary class="flex cursor-pointer list-none items-center justify-between gap-2 text-xs font-medium text-fg2 select-none hover:text-fg">
          <span>{m.knowledge_personal_title()}</span>
          <span class="font-mono text-2xs text-fg3 tabular-nums">
            {overrides.length} · {cards.length}
          </span>
        </summary>

        <div class="mt-3 flex flex-col gap-3">
          <Segmented
            size="sm"
            label={m.knowledge_personal_title()}
            value={personalTab}
            options={personalTabOptions}
            onchange={(next) => (personalTab = next)}
            class="self-start"
            data-testid="knowledge-personal-tabs"
          />

          {#if personalTab === "overrides"}
            <form class="flex flex-wrap items-center gap-2" onsubmit={handleSaveOverride} data-testid="knowledge-override-form">
              <Input
                class="h-7 w-[150px] font-mono text-xs"
                placeholder={m.knowledge_override_scope_placeholder()}
                bind:value={ovScope}
              />
              <Input
                class="h-7 w-[170px] font-mono text-xs"
                placeholder={m.knowledge_override_tag_placeholder()}
                bind:value={ovTag}
              />
              <select
                aria-label={m.knowledge_override_slot_label()}
                bind:value={ovSlot}
                class="h-7 rounded-md border border-input bg-bg0 px-2 text-xs text-fg outline-none focus-visible:border-gold"
              >
                {#each LORA_SLOTS as slot (slot)}
                  <option value={slot}>{SLOT_LABELS[slot]()}</option>
                {/each}
              </select>
              <label class="flex items-center gap-1.5 text-2xs text-fg2">
                <Checkbox
                  checked={ovExcludeImage}
                  onCheckedChange={(value) => (ovExcludeImage = value === true)}
                />
                {m.knowledge_override_exclude_image()}
              </label>
              <Button type="submit" size="xs" variant="outline" disabled={!ovTag.trim() || ovBusy}>
                <PlusIcon class="size-3" data-icon="inline-start" />
                {m.knowledge_override_add()}
              </Button>
            </form>

            {#if overrides.length === 0}
              <p class="text-xs text-fg3">{m.knowledge_override_empty()}</p>
            {:else}
              <ul class="flex flex-col divide-y divide-line rounded-md border border-line bg-bg0/60">
                {#each overrides as item (`${item.scope}:${item.tag}`)}
                  <li class="flex flex-wrap items-center gap-2 px-3 py-1.5 text-xs">
                    <Badge variant="outline" class="font-mono text-2xs">
                      {item.scope === "global" ? m.knowledge_override_scope_global() : item.scope}
                    </Badge>
                    <span class="font-mono text-fg">{item.tag}</span>
                    {#if item.lora_slot}
                      <Badge variant="secondary" class="text-2xs">
                        {SLOT_LABELS[item.lora_slot as LoraSlot]?.() ?? item.lora_slot}
                      </Badge>
                    {/if}
                    {#if item.image_action_hint === "exclude_image"}
                      <span class="rounded-sm border border-warn/35 bg-warn-12 px-1.5 py-px text-2xs text-warn">
                        exclude_image
                      </span>
                    {/if}
                    <span class="grow"></span>
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      class="text-fg3 hover:text-danger"
                      onclick={() => void handleDeleteOverride(item.scope, item.tag)}
                    >
                      {m.knowledge_delete()}
                    </Button>
                  </li>
                {/each}
              </ul>
            {/if}
          {:else}
            <form class="flex flex-col gap-2 rounded-md border border-line bg-bg0/60 p-3" onsubmit={handleAddCard} data-testid="knowledge-card-form">
              <div class="flex flex-wrap items-center gap-2">
                <Segmented
                  size="sm"
                  label={m.knowledge_card_kind_character()}
                  value={cardKind}
                  options={cardKindOptions}
                  onchange={(next) => (cardKind = next)}
                />
                <Input
                  class="h-7 min-w-[180px] flex-1 text-xs"
                  placeholder={m.knowledge_card_name_placeholder()}
                  bind:value={cardName}
                />
                <Input
                  class="h-7 w-[190px] font-mono text-xs"
                  placeholder={m.knowledge_card_tag_placeholder()}
                  bind:value={cardTag}
                />
                <label class="flex items-center gap-1.5 text-2xs text-fg2">
                  <Checkbox checked={cardIsOc} onCheckedChange={(value) => (cardIsOc = value === true)} />
                  {m.knowledge_card_is_oc()}
                </label>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <Input
                  class="h-7 min-w-[220px] flex-1 font-mono text-xs"
                  placeholder={m.knowledge_card_tags_placeholder()}
                  bind:value={cardTagsText}
                />
                <Input
                  class="h-7 w-[200px] text-xs"
                  placeholder={m.knowledge_card_notes_placeholder()}
                  bind:value={cardNotes}
                />
                <Button type="submit" size="xs" variant="outline" disabled={!cardName.trim() || cardBusy}>
                  <PlusIcon class="size-3" data-icon="inline-start" />
                  {m.knowledge_card_add()}
                </Button>
              </div>
            </form>

            {#if cards.length === 0}
              <p class="text-xs text-fg3">{m.knowledge_card_empty()}</p>
            {:else}
              <ul class="flex flex-col divide-y divide-line rounded-md border border-line bg-bg0/60">
                {#each cards as card (card.id ?? card.name)}
                  <li class="flex flex-wrap items-center gap-2 px-3 py-2 text-xs">
                    <Badge variant="outline" class="text-2xs">
                      {card.kind === "style" ? m.knowledge_card_kind_style() : m.knowledge_card_kind_character()}
                    </Badge>
                    <span class="font-medium text-fg">{card.name}</span>
                    {#if card.canonical_tag}
                      <span class="font-mono text-2xs text-fg2">{card.canonical_tag}</span>
                    {/if}
                    {#if card.is_oc}
                      <Badge variant="secondary" class="text-2xs">OC</Badge>
                    {/if}
                    {#if card.looks?.length || card.style_medium_tags?.length}
                      <span class="truncate font-mono text-2xs text-fg3">
                        {(card.kind === "style" ? card.style_medium_tags : card.looks)?.slice(0, 4).join(", ")}
                      </span>
                    {/if}
                    {#if card.notes}
                      <span class="truncate text-2xs text-fg3">· {card.notes}</span>
                    {/if}
                    <span class="grow"></span>
                    {#if card.id}
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        class="text-fg3 hover:text-danger"
                        onclick={() => void handleDeleteCard(card.id!)}
                      >
                        {m.knowledge_delete()}
                      </Button>
                    {/if}
                  </li>
                {/each}
              </ul>
            {/if}
          {/if}
        </div>
      </details>
    {/if}
  </section>

  <DownloadSettings />
</div>

<LicenseDialog {installer} />
