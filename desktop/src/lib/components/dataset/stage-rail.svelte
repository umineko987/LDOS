<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/alert-triangle";
  import CheckIcon from "@lucide/svelte/icons/check";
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

  // 五段共用采集输入作留存率分母。图谱是独立观察位，不虚构第六段产量。
  let { id, current, stages }: { id: string; current: Stage | null; stages: readonly RailStage[] } = $props();

  const entries = $derived(railEntries(stages));
  const hasInput = $derived((stages[0]?.input ?? 0) > 0);
  const linkClass = "relative flex h-[calc(var(--row)+16px)] font-medium whitespace-nowrap text-fg2 transition-colors hover:bg-bg2 hover:text-fg focus-visible:outline-offset-[-2px] active:bg-bg4 data-active:bg-bg3 data-active:text-fg";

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
    done: { label: m.dataset_status_done, tone: "text-ok", bar: "bg-ok/70" },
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

<nav aria-label={m.nav_stages()} class="relative flex px-2 @min-[900px]:px-4" data-testid="stage-rail">
  {#each entries as entry (entry.kind === "atlas" ? entry.stage : entry.item.stage)}
    {#if entry.kind === "atlas"}
      <a
        href={resolve("/datasets/[id]/atlas", { id })}
        data-active={current === "atlas" || undefined}
        aria-current={current === "atlas" ? "page" : undefined}
        data-stage="atlas"
        title={LABELS.atlas()}
        class="{linkClass} lens shrink-0 items-center justify-center gap-2 px-3 @min-[900px]:px-5"
      >
        <CompassIcon class="size-4 shrink-0" aria-hidden="true" />
        <span>{LABELS.atlas()}</span><span data-dot-anchor></span>
      </a>
    {:else}
      {@const item = entry.item}
      {@const status = STATUS[item.status]}
      {@const statusLabel = item.stage === "tag" && item.status === "done" ? m.dataset_status_scored() : status.label()}
      {@const percent = Math.round(item.ratio * 1000) / 10}
      {@const yieldLabel = hasInput ? m.dataset_yield({ percent }) : ""}
      <a
        href={resolve(`/datasets/[id]/${item.stage}`, { id })}
        data-active={current === item.stage || undefined}
        aria-current={current === item.stage ? "page" : undefined}
        data-stage={item.stage}
        data-status={item.status}
        title={`${LABELS[item.stage]()} · ${statusLabel} · ${item.output}${item.removed ? ` (−${item.removed})` : ""}${yieldLabel ? ` · ${yieldLabel}` : ""}`}
        class="{linkClass} min-w-0 flex-1 flex-col justify-center px-2 @min-[900px]:px-3"
      >
        <span class="flex items-center gap-1 leading-4 @min-[1000px]:gap-2">
          <span>{LABELS[item.stage]()}</span><span data-dot-anchor></span>
          <span class={cn("ml-auto inline-flex items-center gap-1 text-2xs font-normal", status.tone)}>
            {@render statusIcon(item.status)}
            <span class="@max-[1000px]:sr-only">{statusLabel}</span>
            {#if item.status === "stale"}
              <span class="@min-[1000px]:hidden" aria-hidden="true">{m.dataset_status_stale_short()}</span>
            {/if}
          </span>
        </span>
        <span class="flex items-baseline gap-2 leading-5">
          <span data-count class="text-base leading-5 font-semibold text-fg">{item.output}</span>
          {#if item.removed > 0}
            <span data-removed class="truncate text-2xs font-normal text-fg2">−{item.removed}</span>
          {/if}
          {#if hasInput}
            <span data-yield class="ml-auto truncate text-2xs font-normal text-fg3 @max-[840px]:sr-only" title={yieldLabel}>{percent}%</span>
          {/if}
        </span>
        <span aria-hidden="true" class="meter h-0.5 bg-line2">
          <span
            class={cn("block h-full origin-left transition-transform duration-(--t-move) ease-ldos", status.bar)}
            style:transform="scaleX({item.ratio})"
          ></span>
        </span>
      </a>
    {/if}
  {/each}
  <NavDot active={current} />
</nav>

<style>
  [data-dot-anchor] {
    width: 0;
    height: 7px;
    margin-right: 7px;
    flex: none;
  }

  .meter {
    position: absolute;
    inset: auto 4px 0;
  }

  .lens {
    border-inline: 1px solid var(--line);
  }

  @container (width < 880px) {
    .lens {
      flex-direction: column;
      gap: 0;
    }

    .lens [data-dot-anchor] {
      position: absolute;
      top: 8px;
      right: 0;
    }
  }
</style>
