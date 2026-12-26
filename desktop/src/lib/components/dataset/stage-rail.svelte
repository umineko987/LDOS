<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/alert-triangle";
  import CheckIcon from "@lucide/svelte/icons/check";
  import ChevronRightIcon from "@lucide/svelte/icons/chevron-right";
  import CompassIcon from "@lucide/svelte/icons/compass";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import MinusIcon from "@lucide/svelte/icons/minus";
  import XIcon from "@lucide/svelte/icons/x";

  import { resolve } from "$app/paths";
  import NavDot from "#lib/components/shell/nav-dot.svelte";
  import { railEntries, type RailStage, type RailStatus } from "#lib/domain/funnel.ts";
  import type { Stage } from "#lib/nav/routes.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  // 阶段轨道：采集 → 清洗 → 去重 → 图谱 → 打标 → 导出。五段漏斗显示输出、去掉的张数和状态；
  // 图谱是插在去重与打标之间的空间透镜（写去重排除、供打标使用，不计作漏斗丢弃条）。
  // 金色圆点在当前段之间平移（NavDot：只动 transform，180ms）。
  let { id, current, stages }: { id: string; current: Stage | null; stages: readonly RailStage[] } = $props();

  const entries = $derived(railEntries(stages));

  const LABELS: Record<Stage, () => string> = {
    collect: m.stage_collect,
    clean: m.stage_clean,
    dedup: m.stage_dedup,
    tag: m.stage_tag,
    export: m.stage_export,
    atlas: m.stage_atlas,
  };

  const STATUS: Record<RailStatus, { label: () => string; tone: string; bar: string }> = {
    idle: { label: m.dataset_status_idle, tone: "text-fg3", bar: "bg-line3" },
    running: { label: m.dataset_status_running, tone: "text-info", bar: "bg-info" },
    done: { label: m.dataset_status_done, tone: "text-ok", bar: "bg-ok/75" },
    stale: { label: m.dataset_status_stale, tone: "text-warn", bar: "bg-warn/80" },
    failed: { label: m.dataset_status_failed, tone: "text-danger", bar: "bg-danger/80" },
  };
</script>

{#snippet statusIcon(kind: RailStatus)}
  {#if kind === "done"}
    <CheckIcon class="size-3 shrink-0" aria-hidden="true" />
  {:else if kind === "running"}
    <LoaderCircleIcon class="size-3 shrink-0 animate-spin" aria-hidden="true" />
  {:else if kind === "stale"}
    <AlertTriangleIcon class="size-3 shrink-0" aria-hidden="true" />
  {:else if kind === "failed"}
    <XIcon class="size-3 shrink-0" aria-hidden="true" />
  {:else}
    <MinusIcon class="size-3 shrink-0" aria-hidden="true" />
  {/if}
{/snippet}

<nav aria-label={m.nav_stages()} class="relative mt-2.5 flex items-stretch gap-1" data-testid="stage-rail">
  {#each entries as entry, index (entry.kind === "atlas" ? entry.stage : entry.item.stage)}
    {#if entry.kind === "atlas"}
      <a
        href={resolve("/datasets/[id]/atlas", { id })}
        data-active={current === "atlas" || undefined}
        aria-current={current === "atlas" ? "page" : undefined}
        data-stage="atlas"
        title={LABELS.atlas()}
        class="my-auto flex h-9 shrink-0 items-center gap-1 rounded-md border border-line2/80 bg-bg2/60 px-2 text-xs font-medium whitespace-nowrap text-fg2 transition-[color,background-color,border-color] duration-(--t-color) hover:border-line3 hover:bg-bg3 hover:text-fg data-active:border-line3 data-active:bg-bg3 data-active:text-fg xl:gap-1.5 xl:px-3"
      >
        {#if index > 0}<ChevronRightIcon class="-ml-0.5 size-3 shrink-0 text-fg3" aria-hidden="true" />{/if}
        <CompassIcon class="size-3.5 shrink-0 text-fg3" aria-hidden="true" />
        <span>{LABELS.atlas()}</span><span data-dot-anchor class="ml-[5px] inline-block h-[7px] w-0 shrink-0"></span>
      </a>
    {:else}
      {@const item = entry.item}
      {@const status = STATUS[item.status]}
      {@const statusLabel = item.stage === "tag" && item.status === "done" ? m.dataset_status_scored() : status.label()}
      <a
        href={resolve(`/datasets/[id]/${item.stage}`, { id })}
        data-active={current === item.stage || undefined}
        aria-current={current === item.stage ? "page" : undefined}
        data-stage={item.stage}
        data-status={item.status}
        class="group flex min-w-0 flex-1 flex-col gap-1 rounded-md border border-transparent px-2 pt-1.5 pb-2 text-fg2 transition-[color,background-color,border-color] duration-(--t-color) hover:bg-bg2/50 hover:text-fg data-active:border-line2/80 data-active:bg-bg2/80 data-active:text-fg xl:max-w-[184px] xl:px-3"
      >
        <span class="flex h-4 items-center whitespace-nowrap text-xs font-medium">
          {#if index > 0}<ChevronRightIcon class="mr-0.5 -ml-1 size-3 shrink-0 text-fg3 xl:mr-1" aria-hidden="true" />{/if}
          <span class="truncate">{LABELS[item.stage]()}</span><span data-dot-anchor class="ml-[5px] inline-block h-[7px] w-0 shrink-0"></span>
          <span class={cn("ml-auto inline-flex shrink-0 items-center gap-0.5 pl-1.5 text-2xs font-normal xl:pl-3", status.tone)} title={statusLabel}>
            {@render statusIcon(item.status)}
            <span class="hidden xl:inline">{statusLabel}</span>
          </span>
        </span>
        <span class="flex items-baseline gap-1.5">
          <span data-count class="font-mono text-[15px] leading-5 font-semibold text-fg tabular-nums">{item.output}</span>
          {#if item.removed > 0}
            <span data-removed class="font-mono text-2xs text-danger/90 tabular-nums">−{item.removed}</span>
          {/if}
        </span>
        <span aria-hidden="true" class="mt-0.5 block h-[2px] w-full overflow-hidden rounded-full bg-line">
          <span
            class={cn("block h-full w-full origin-left transition-transform duration-(--t-move) ease-ldos", status.bar)}
            style:transform="scaleX({item.ratio})"
          ></span>
        </span>
      </a>
    {/if}
  {/each}
  <NavDot active={current} />
</nav>
