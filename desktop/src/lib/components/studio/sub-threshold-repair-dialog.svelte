<script lang="ts">
  import SparklesIcon from "@lucide/svelte/icons/sparkles";

  import { useApi } from "#lib/api/context.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import { assetThumbnailPath } from "#lib/api/queries/captions.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import * as Dialog from "#lib/components/ui/dialog/index.ts";
  import type { SubThresholdRepairItem } from "#lib/domain/distill.ts";
  import { useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";

  export interface RepairCandidateAsset {
    readonly assetId: string;
    readonly name: string;
    readonly score: number;
    readonly captionPreview: string;
  }

  let {
    open = $bindable(false),
    repair,
    otherName = null,
    assets,
    onconfirm,
  }: {
    open: boolean;
    repair: SubThresholdRepairItem | null;
    otherName?: string | null;
    assets: readonly RepairCandidateAsset[];
    onconfirm: (tag: string, assetIds: readonly string[]) => Promise<void>;
  } = $props();

  const api = useApi();

  let selectedIds = $state<ReadonlySet<string>>(new Set());
  let applying = $state(false);
  let error = $state<string | null>(null);

  useOverlay(() => open, { id: "studio-subthreshold-repair" });

  $effect(() => {
    if (!open || !repair) return;
    selectedIds = new Set(assets.map((item) => item.assetId));
    error = null;
  });

  const confirmedIds = $derived(assets.filter((item) => selectedIds.has(item.assetId)).map((item) => item.assetId));
  const allSelected = $derived(assets.length > 0 && confirmedIds.length === assets.length);

  function toggleAsset(assetId: string, checked: boolean) {
    const next = new Set(selectedIds);
    if (checked) next.add(assetId);
    else next.delete(assetId);
    selectedIds = next;
  }

  function toggleAll() {
    selectedIds = allSelected ? new Set() : new Set(assets.map((item) => item.assetId));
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
    class="sm:max-w-[580px]"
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
            threshold: repair.threshold.toFixed(2),
          })}
        </Dialog.Description>
      </Dialog.Header>

      <div class="flex flex-col gap-2">
        <div class="flex items-center justify-between gap-2 text-2xs text-fg2">
          <span class="tabular-nums">
            {m.studio_repair_selected_summary({ selected: confirmedIds.length, total: assets.length })}
          </span>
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

        <ul
          class="flex max-h-[320px] flex-col divide-y divide-line overflow-y-auto rounded-md border border-line bg-bg0/50"
          data-testid="studio-repair-list"
        >
          {#each assets as item (item.assetId)}
            {@const checked = selectedIds.has(item.assetId)}
            <li class="flex items-center gap-2.5 px-2.5 py-2 hover:bg-bg2/60" data-repair-asset={item.assetId}>
              <Checkbox
                {checked}
                disabled={applying}
                aria-label={item.name}
                onCheckedChange={(next) => toggleAsset(item.assetId, next === true)}
              />
              <img
                crossorigin="anonymous"
                src={api.resourceUrl(assetThumbnailPath(item.assetId, 128))}
                alt={item.name}
                class="size-10 flex-none rounded-sm border border-line2/60 bg-bg2 object-cover"
                loading="lazy"
              />
              <div class="flex min-w-0 flex-1 flex-col gap-0.5">
                <div class="flex items-center justify-between gap-2">
                  <span class="truncate font-mono text-xs text-fg">{item.name}</span>
                  <span
                    class="flex-none rounded-sm border border-info/35 bg-info-12 px-1.5 py-0.5 font-mono text-2xs font-medium text-info tabular-nums"
                    data-repair-score={item.score.toFixed(2)}
                  >
                    {m.studio_repair_score({ score: item.score.toFixed(2) })}
                  </span>
                </div>
                <p class="truncate text-2xs text-fg3">
                  {item.captionPreview || m.studio_no_caption()}
                </p>
              </div>
            </li>
          {/each}
        </ul>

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
