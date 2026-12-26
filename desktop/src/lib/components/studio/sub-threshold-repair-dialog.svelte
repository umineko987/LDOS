<script lang="ts">
  import ChevronLeftIcon from "@lucide/svelte/icons/chevron-left";
  import ChevronRightIcon from "@lucide/svelte/icons/chevron-right";
  import EyeIcon from "@lucide/svelte/icons/eye";
  import SparklesIcon from "@lucide/svelte/icons/sparkles";
  import XIcon from "@lucide/svelte/icons/x";

  import AdaptiveThumbnail from "#lib/components/adaptive-thumbnail.svelte";
  import { useDatasetMedia } from "#lib/components/ai/dataset-media.svelte.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import type { SubThresholdRepairItem } from "#lib/domain/distill.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";
  import WriteScope from "./write-scope.svelte";

  export interface RepairCandidateAsset {
    readonly assetId: string;
    readonly name: string;
    readonly score: number;
    readonly rawScore?: number;
    readonly lift?: number;
    readonly captionPreview: string;
  }

  let {
    datasetId,
    datasetName,
    open = $bindable(false),
    repair,
    otherName = null,
    assets,
    onconfirm,
  }: {
    datasetId: string;
    datasetName: string;
    open: boolean;
    repair: SubThresholdRepairItem | null;
    otherName?: string | null;
    assets: readonly RepairCandidateAsset[];
    onconfirm: (tag: string, assetIds: readonly string[]) => Promise<void>;
  } = $props();

  const image = useDatasetMedia(() => datasetId);

  let selectedIds = $state<ReadonlySet<string>>(new Set());
  let previewAssetId = $state<string | null>(null);
  let previewFullRes = $state(false);
  let applying = $state(false);
  let error = $state<string | null>(null);

  useOverlay(() => open, { id: "studio-subthreshold-repair" });

  function formatThreshold(value: number): string {
    const rounded = value.toFixed(2);
    return Number(rounded) === value ? rounded : String(value);
  }

  function scoreLabel(item: RepairCandidateAsset, currentRepair: SubThresholdRepairItem): string {
    const threshold = currentRepair.thresholds[item.assetId]!;
    // 临界分数不能四舍五入成已达标；模型默认阈值也可能有四位小数。
    let score = item.score.toFixed(2);
    if (Number(score) >= threshold) score = item.score.toFixed(5);
    return `${Number(score) < threshold ? score : item.score} < ${formatThreshold(threshold)}`;
  }

  function isHighConfidence(item: RepairCandidateAsset, currentRepair: SubThresholdRepairItem): boolean {
    const score = item.rawScore ?? item.score;
    if (typeof item.lift === "number") {
      return score >= 0.4 && item.lift >= 1.8;
    }
    const floor = Math.max(0.25, currentRepair.thresholds[item.assetId]! * 0.78);
    return score >= floor && currentRepair.presentRatio >= 0.75;
  }

  const highConfidenceIds = $derived(
    repair ? assets.filter((item) => isHighConfidence(item, repair)).map((item) => item.assetId) : [],
  );
  const highConfidenceSet = $derived(new Set(highConfidenceIds));

  $effect(() => {
    if (!open || !repair) return;
    selectedIds = new Set(assets.filter((item) => isHighConfidence(item, repair)).map((item) => item.assetId));
    previewAssetId = null;
    previewFullRes = false;
    error = null;
  });

  const confirmedIds = $derived(assets.filter((item) => selectedIds.has(item.assetId)).map((item) => item.assetId));
  const allSelected = $derived(assets.length > 0 && confirmedIds.length === assets.length);
  const previewIndex = $derived(
    previewAssetId ? assets.findIndex((item) => item.assetId === previewAssetId) : -1,
  );
  const previewAsset = $derived(previewIndex >= 0 ? assets[previewIndex]! : null);

  function toggleAsset(assetId: string, checked: boolean) {
    const next = new Set(selectedIds);
    if (checked) next.add(assetId);
    else next.delete(assetId);
    selectedIds = next;
  }

  function toggleAll() {
    selectedIds = allSelected ? new Set() : new Set(assets.map((item) => item.assetId));
  }

  function selectHighConfidenceOnly() {
    selectedIds = new Set(highConfidenceIds);
  }

  function openPreview(assetId: string) {
    previewAssetId = previewAssetId === assetId ? null : assetId;
    previewFullRes = false;
  }

  function stepPreview(delta: number) {
    if (!assets.length || previewIndex < 0) return;
    const nextIdx = (previewIndex + delta + assets.length) % assets.length;
    previewAssetId = assets[nextIdx]!.assetId;
    previewFullRes = false;
  }

  async function submit() {
    if (!repair || !confirmedIds.length || applying) return;
    applying = true;
    error = null;
    try {
      await onconfirm(repair.tag, confirmedIds);
      open = false;
    } catch (failure) {
      error = apiErrorMessage(failure);
    } finally {
      applying = false;
    }
  }
</script>

<Dialog.Root
  bind:open
  onOpenChange={(next) => {
    if (!next && applying) open = true;
  }}
>
  <Dialog.Content
    class={cn("top-[6vh] max-h-[88vh] grid-cols-1 overflow-y-auto transition-[max-width] duration-(--t-move)", previewAsset ? "sm:max-w-[820px]" : "sm:max-w-[600px]")}
    data-testid="studio-repair-dialog"
    showCloseButton={!applying}
    escapeKeydownBehavior={applying ? "ignore" : "close"}
    interactOutsideBehavior={applying ? "ignore" : "close"}
  >
    {#if repair}
      {@const presentPct = Math.round(repair.presentRatio * 100)}
      <Dialog.Header>
        <Dialog.Title class="flex items-center gap-2">
          <SparklesIcon class="size-4 flex-none text-info" />
          <span class="truncate">{m.studio_repair_dialog_title({ tag: repair.tag })}</span>
          {#if otherName}
            <span class="truncate text-xs font-normal text-fg3">{otherName}</span>
          {/if}
        </Dialog.Title>
        <Dialog.Description>
          {m.studio_repair_dialog_desc({
            present: repair.presentCount,
            size: repair.clusterSize,
            pct: presentPct,
            threshold: [...new Set(Object.values(repair.thresholds))].map(formatThreshold).join(" / "),
          })}
        </Dialog.Description>
      </Dialog.Header>
      <WriteScope target={{ kind: "dataset", name: datasetName }} extension=".txt" />

      <div class="flex flex-col gap-2">
        <div class="flex flex-wrap items-center justify-between gap-2 text-2xs text-fg2">
          <span class="tabular-nums">
            {m.studio_repair_selected_summary({ selected: confirmedIds.length, total: assets.length })}
          </span>
          <div class="flex items-center gap-2.5">
            {#if highConfidenceIds.length > 0}
              <button
                type="button"
                class="text-2xs text-info hover:underline"
                disabled={applying}
                onclick={selectHighConfidenceOnly}
                data-testid="studio-repair-select-high"
              >
                {m.studio_repair_select_high({ count: highConfidenceIds.length })}
              </button>
            {/if}
            <button
              type="button"
              class="text-2xs text-fg3 hover:text-fg"
              disabled={applying}
              onclick={toggleAll}
              data-testid="studio-repair-toggle-all"
            >
              {allSelected ? m.studio_repair_unselect_all() : m.studio_repair_select_all()}
            </button>
          </div>
        </div>

        <div class={cn("grid gap-3", previewAsset && "sm:grid-cols-[minmax(0,1fr)_280px]")}>
          <ul
            class="flex max-h-[340px] flex-col divide-y divide-line overflow-y-auto rounded-md border border-line bg-bg0/50"
            data-testid="studio-repair-list"
          >
            {#each assets as item (item.assetId)}
              {@const checked = selectedIds.has(item.assetId)}
              {@const highConf = highConfidenceSet.has(item.assetId)}
              {@const previewing = previewAssetId === item.assetId}
              <li
                class={cn(
                  "flex items-center gap-2.5 px-2.5 py-2 hover:bg-bg2/60",
                  previewing && "bg-bg2/80",
                )}
                data-repair-asset={item.assetId}
                data-high-confidence={highConf ? "true" : undefined}
              >
                <Checkbox
                  {checked}
                  disabled={applying}
                  aria-label={item.name}
                  onCheckedChange={(next) => toggleAsset(item.assetId, next === true)}
                />
                <button
                  type="button"
                  class="group/thumb relative size-11 flex-none overflow-hidden rounded-sm border border-line2/70 bg-bg2 focus-visible:ring-2 focus-visible:ring-gold"
                  title={m.studio_repair_preview_open()}
                  aria-label={m.studio_repair_preview_open()}
                  onclick={() => openPreview(item.assetId)}
                  data-testid="studio-repair-preview-trigger"
                >
                  <img
                    crossorigin="anonymous"
                    src={image(item.assetId,256)}
                    alt={item.name}
                    class="size-full object-cover"
                    loading="lazy"
                  />
                  <span
                    class="pointer-events-none absolute inset-0 flex items-center justify-center bg-bg0/55 text-fg opacity-0 transition-opacity group-hover/thumb:opacity-100"
                  >
                    <EyeIcon class="size-3.5" />
                  </span>
                </button>
                <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                  <div class="flex items-center justify-between gap-1.5">
                    <button
                      type="button"
                      class="truncate text-left font-mono text-xs text-fg hover:underline"
                      onclick={() => openPreview(item.assetId)}
                    >
                      {item.name}
                    </button>
                    <div class="flex flex-none items-center gap-1">
                      {#if highConf}
                        <span class="rounded-sm border border-ok/35 bg-ok-12 px-1 py-0.5 text-[10px] leading-3 text-ok">
                          {m.studio_repair_high_confidence()}
                        </span>
                      {/if}
                      <span
                        class="rounded-sm border border-info/35 bg-info-12 px-1.5 py-0.5 font-mono text-2xs font-medium text-info tabular-nums"
                        data-repair-score={item.score.toFixed(2)}
                      >
                        {m.studio_repair_score({ score: scoreLabel(item, repair) })}
                      </span>
                    </div>
                  </div>
                  <p class="truncate text-2xs text-fg3">
                    {item.captionPreview || m.studio_no_caption()}
                  </p>
                </div>
              </li>
            {/each}
          </ul>

          {#if previewAsset}
            {@const previewChecked = selectedIds.has(previewAsset.assetId)}
            <div
              class="flex flex-col gap-2 rounded-md border border-line2 bg-bg1/80 p-2.5"
              data-testid="studio-repair-preview-panel"
            >
              <div class="flex items-center justify-between gap-1.5">
                <span class="truncate font-mono text-2xs text-fg">{previewAsset.name}</span>
                <div class="flex flex-none items-center gap-0.5">
                  {#if assets.length > 1}
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      aria-label={m.viewer_prev()}
                      onclick={() => stepPreview(-1)}
                    >
                      <ChevronLeftIcon class="size-3.5" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      aria-label={m.viewer_next()}
                      onclick={() => stepPreview(1)}
                    >
                      <ChevronRightIcon class="size-3.5" />
                    </Button>
                  {/if}
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    aria-label={m.studio_repair_preview_close()}
                    onclick={() => (previewAssetId = null)}
                  >
                    <XIcon class="size-3.5" />
                  </Button>
                </div>
              </div>

              <div class="relative flex aspect-square items-center justify-center overflow-hidden rounded-sm border border-line bg-bg0">
                <AdaptiveThumbnail
                  src={image(previewAsset.assetId, previewFullRes ? undefined : 256)}
                  alt={previewAsset.name}
                  class="size-full"
                />
              </div>

              <div class="flex items-center justify-between gap-2 text-2xs">
                <label class="flex cursor-pointer items-center gap-1.5 text-fg">
                  <Checkbox
                    checked={previewChecked}
                    disabled={applying}
                    onCheckedChange={(next) => toggleAsset(previewAsset.assetId, next === true)}
                  />
                  <span>{m.studio_repair_score({ score: scoreLabel(previewAsset, repair) })}</span>
                </label>
                <button
                  type="button"
                  class="text-2xs text-info hover:underline"
                  onclick={() => (previewFullRes = !previewFullRes)}
                  data-testid="studio-repair-preview-res-toggle"
                >
                  {previewFullRes ? m.studio_repair_preview_back() : m.studio_repair_preview_full()}
                </button>
              </div>

              {#if previewAsset.captionPreview}
                <p class="line-clamp-3 text-2xs leading-4 text-fg3">{previewAsset.captionPreview}</p>
              {/if}
            </div>
          {/if}
        </div>

        {#if !previewAsset}
          <p class="text-2xs text-fg3">{m.studio_repair_preview_hint()}</p>
        {/if}

        {#if error}
          <p class="text-xs text-danger" role="alert">{error}</p>
        {/if}
      </div>

      <Dialog.Footer>
        <Button variant="ghost" disabled={applying} onclick={() => (open = false)}>
          {m.common_cancel()}
        </Button>
        <Button
          variant="primary"
          class="h-auto min-h-control max-w-full wrap-anywhere whitespace-normal"
          disabled={applying || confirmedIds.length === 0}
          onclick={() => void submit()}
          data-testid="studio-repair-confirm"
        >
          {m.studio_repair_confirm({ count: confirmedIds.length, tag: repair.tag })}
        </Button>
      </Dialog.Footer>
    {/if}
  </Dialog.Content>
</Dialog.Root>
