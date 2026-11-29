<script lang="ts">
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { InstallButton, LicenseDialog, MODEL_USE_LABELS, ModelStatus, useModelInstaller } from "#lib/components/model-install/index.ts";
  import PageHeader from "#lib/components/shell/page-header.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { byKey, canInstall, formatBytes, type ModelItem } from "#lib/domain/models.ts";
  import { i18n } from "#lib/i18n/locale.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  import DownloadSettings from "./download-settings.svelte";

  // 设置 › 模型：一张模型表（状态、大小、许可、用途、同包模型）+ 下载设置。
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

  const MODEL_GUIDANCE: Partial<Record<string, () => string>> = {
    sscd: m.models_guide_sscd,
    dino: m.models_guide_dino,
    completeness: m.models_guide_completeness,
    monochrome: m.models_guide_monochrome,
    ccip: m.models_guide_ccip,
    "wd-vit-v3": m.models_guide_wd_vit_v3,
    "wd-convnext-v3": m.models_guide_wd_convnext_v3,
    "wd-swinv2-v3": m.models_guide_wd_swinv2_v3,
    "wd-vit-large-v3": m.models_guide_wd_vit_large_v3,
    "wd-eva02-large-v3": m.models_guide_wd_eva02_large_v3,
    "wd-eva02-2026-canary": m.models_guide_wd_eva02_canary,
    "pixai-tagger-v1": m.models_guide_pixai_v1,
    "cl-tagger-v2": m.models_guide_cl_tagger_v2,
  };

  const MODEL_TECH: Partial<Record<string, string>> = {
    sscd: "TorchScript · sscd_disc_mixup.torchscript.pt · 288 × 288",
    dino: "PyTorch · dinov2_vits14_pretrain.pth · 224 × 224",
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
              {@const guidance = MODEL_GUIDANCE[item.key]?.()}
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

  <DownloadSettings />
</div>

<LicenseDialog {installer} />
