<script lang="ts">
  import DatabaseIcon from "@lucide/svelte/icons/database";
  import DownloadIcon from "@lucide/svelte/icons/download";
  import FolderInputIcon from "@lucide/svelte/icons/folder-input";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "svelte-sonner";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    clearAllPersonalOverrides,
    installKnowledgePack,
    invalidateKnowledge,
    invalidateKnowledgePersonal,
    knowledgeStatusQuery,
    removeKnowledgePack,
    type KnowledgeInstallPackRequest,
  } from "#lib/api/queries/knowledge.ts";
  import { InstallButton, LicenseDialog, MODEL_USE_LABELS, ModelStatus, useModelInstaller } from "#lib/components/model-install/index.ts";
  import { MODEL_GUIDANCE_LABELS } from "#lib/components/model-install/labels.ts";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Input } from "#lib/components/ui/input/index.ts";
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

  // ---- 领域知识包（官方包 / 本地导入 / 签名镜像 + 已记住标签偏好清空） ----

  const knowledgeQ = createQuery(() => knowledgeStatusQuery(api));
  const kStatus = $derived(knowledgeQ.data);

  let localPath = $state("");
  let localSha = $state("");
  let remoteUrl = $state("");
  let remoteSha = $state("");
  let packBusy = $state(false);
  let packError = $state<string | null>(null);
  let clearingOverrides = $state(false);

  const packSizeLabel = $derived(kStatus?.installed ? formatBytes(kStatus.pack_size_bytes, i18n.current) : null);
  const packLocked = $derived(packBusy || Boolean(kStatus?.installing));
  const officialConfigured = $derived(Boolean(kStatus?.official_pack_configured));

  async function runInstallPack(body: KnowledgeInstallPackRequest) {
    if (packLocked) return;
    packBusy = true;
    packError = null;
    try {
      await installKnowledgePack(api, body);
      await invalidateKnowledge(client);
      toast.success(m.knowledge_install_started());
    } catch (error) {
      packError = apiErrorMessage(error);
    } finally {
      packBusy = false;
    }
  }

  async function handleInstallOfficial() {
    if (!officialConfigured) return;
    await runInstallPack({ mode: "official" });
  }

  async function handleInstallLocal(event: SubmitEvent) {
    event.preventDefault();
    const path = localPath.trim();
    if (!path) return;
    await runInstallPack({
      mode: "local_file",
      local_path: path,
      ...(localSha.trim() ? { expected_sha256: localSha.trim() } : {}),
    });
  }

  async function handleInstallRemote(event: SubmitEvent) {
    event.preventDefault();
    const url = remoteUrl.trim();
    if (!url) return;
    await runInstallPack({
      mode: "remote",
      url,
      ...(remoteSha.trim() ? { expected_sha256: remoteSha.trim() } : {}),
    });
  }

  async function handleRemovePack() {
    if (packLocked) return;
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

  async function handleClearOverrides() {
    if (clearingOverrides || !kStatus?.personal_overrides) return;
    clearingOverrides = true;
    try {
      await clearAllPersonalOverrides(api);
      await invalidateKnowledgePersonal(client);
      toast.success(m.knowledge_clear_overrides_done());
    } catch (error) {
      toast.error(m.knowledge_action_failed({ reason: apiErrorMessage(error) }));
    } finally {
      clearingOverrides = false;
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
            {kStatus.personal_overrides.toLocaleString()}
          </span>
        </div>
      </div>

      <!-- 安装 / 更新面板：官方知识包为主，本地文件导入为辅，签名镜像 URL 折叠 -->
      <div class="flex flex-col gap-3 border-t border-line pt-3">
        <div class="flex flex-wrap items-center gap-3">
          <Button
            variant={officialConfigured ? (kStatus.installed ? "outline" : "primary") : "outline"}
            size="sm"
            disabled={!officialConfigured || packLocked}
            onclick={() => void handleInstallOfficial()}
            data-testid="knowledge-pack-install"
          >
            {#if packLocked}
              <LoaderCircleIcon class="size-3.5 animate-spin" data-icon="inline-start" />
              {m.knowledge_status_installing()}
            {:else}
              <DownloadIcon class="size-3.5" data-icon="inline-start" />
              {kStatus.installed ? m.knowledge_update_action() : m.knowledge_install_official_action()}
            {/if}
          </Button>
          {#if officialConfigured && kStatus.official_pack_version}
            <span class="font-mono text-2xs text-fg3">
              {m.knowledge_version({ version: kStatus.official_pack_version })}
            </span>
          {:else if !officialConfigured}
            <span class="text-2xs text-fg3" role="status" data-testid="knowledge-official-unconfigured">
              {m.knowledge_install_official_unconfigured()}
            </span>
          {/if}
        </div>

        <form
          class="flex flex-col gap-2 rounded-md border bg-bg2/40 p-3 {officialConfigured ? 'border-line' : 'border-line2'}"
          onsubmit={handleInstallLocal}
          data-testid="knowledge-local-form"
        >
          <div class="flex items-center gap-1.5 text-xs font-medium text-fg2">
            <FolderInputIcon class="size-3.5 text-fg3" aria-hidden="true" />
            <span>{m.knowledge_install_local_title()}</span>
          </div>
          <div class="grid max-w-[760px] gap-2 sm:grid-cols-[minmax(0,1fr)_200px_auto]">
            <Input
              autocomplete="off"
              spellcheck={false}
              class="h-8 font-mono text-xs"
              placeholder={m.knowledge_install_local_path_placeholder()}
              bind:value={localPath}
              data-testid="knowledge-pack-local-path"
            />
            <Input
              autocomplete="off"
              spellcheck={false}
              class="h-8 font-mono text-xs"
              placeholder={m.knowledge_install_sha_placeholder()}
              bind:value={localSha}
              data-testid="knowledge-pack-local-sha"
            />
            <Button
              type="submit"
              variant={officialConfigured ? "outline" : "primary"}
              size="sm"
              disabled={!localPath.trim() || packLocked}
              data-testid="knowledge-pack-install-local"
            >
              {m.knowledge_install_local_action()}
            </Button>
          </div>
          <p class="text-2xs text-fg3">{m.knowledge_install_local_hint()}</p>
        </form>

        <details class="rounded-md border border-line bg-bg0/40 px-3 py-2" data-testid="knowledge-remote-details">
          <summary class="cursor-pointer text-xs font-medium text-fg2 select-none hover:text-fg">
            {m.knowledge_install_remote_title()}
          </summary>
          <form class="mt-2.5 flex flex-col gap-2" onsubmit={handleInstallRemote}>
            <div class="grid max-w-[760px] gap-2 sm:grid-cols-[minmax(0,1fr)_200px_auto]">
              <Input
                type="url"
                autocomplete="off"
                spellcheck={false}
                class="h-8 text-xs"
                placeholder={m.knowledge_install_url_placeholder()}
                bind:value={remoteUrl}
                data-testid="knowledge-pack-url"
              />
              <Input
                autocomplete="off"
                spellcheck={false}
                class="h-8 font-mono text-xs"
                placeholder={m.knowledge_install_sha_placeholder()}
                bind:value={remoteSha}
                data-testid="knowledge-pack-sha"
              />
              <Button
                type="submit"
                variant="outline"
                size="sm"
                disabled={!remoteUrl.trim() || packLocked}
                data-testid="knowledge-pack-install-remote"
              >
                {m.knowledge_install_remote_action()}
              </Button>
            </div>
            <p class="text-2xs text-fg3">{m.knowledge_install_remote_hint()}</p>
          </form>
        </details>

        {#if kStatus.installing && kStatus.install_message}
          <p class="text-xs text-fg2" role="status">{kStatus.install_message}</p>
        {/if}
        {#if packError || kStatus.last_error}
          <p class="text-xs text-danger" role="alert">
            {m.knowledge_action_failed({ reason: packError ?? kStatus.last_error ?? "" })}
          </p>
        {/if}
      </div>

      <!-- 已记住的标签偏好栏 -->
      <div
        class="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-3 text-xs"
        data-testid="knowledge-personal-bar"
      >
        <span class="text-fg2 tabular-nums">
          {m.knowledge_personal_preferences_count({ count: kStatus.personal_overrides })}
        </span>
        <Button
          type="button"
          variant="outline"
          size="xs"
          class="text-fg2 hover:text-danger"
          disabled={clearingOverrides || kStatus.personal_overrides === 0}
          onclick={() => void handleClearOverrides()}
          data-testid="knowledge-clear-overrides"
        >
          {#if clearingOverrides}
            <LoaderCircleIcon class="size-3 animate-spin" data-icon="inline-start" />
          {:else}
            <Trash2Icon class="size-3" data-icon="inline-start" />
          {/if}
          {m.knowledge_clear_overrides()}
        </Button>
      </div>
    {/if}
  </section>

  <DownloadSettings />
</div>

<LicenseDialog {installer} />
