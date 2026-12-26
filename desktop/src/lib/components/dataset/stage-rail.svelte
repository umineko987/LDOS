<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/alert-triangle";
  import CheckIcon from "@lucide/svelte/icons/check";
  import CompassIcon from "@lucide/svelte/icons/compass";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import MinusIcon from "@lucide/svelte/icons/minus";
  import XIcon from "@lucide/svelte/icons/x";

  import { resolve } from "$app/paths";
  import NavDot from "#lib/components/shell/nav-dot.svelte";
  import { railEntries, type PipelineStage, type RailStage, type RailStatus } from "#lib/domain/funnel.ts";
  import type { Stage } from "#lib/nav/routes.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  // 五段共用采集输入作留存率分母。图谱是独立观察位，不虚构第六段产量。
  let { id, current, stages, oninspect }: {
    id: string;
    current: Stage | null;
    stages: readonly RailStage[];
    oninspect: (stage: PipelineStage) => void;
  } = $props();

  const entries = $derived(railEntries(stages));
  const hasInput = $derived((stages[0]?.input ?? 0) > 0);
  const linkClass = "relative h-[calc(var(--row)+16px)] font-medium whitespace-nowrap text-fg2 transition-colors hover:bg-bg2 hover:text-fg focus-visible:outline-offset-[-2px] active:bg-bg4 data-active:bg-bg3 data-active:text-fg";

  // Enter / Space belong to the focused control, not to the review deck below it.
  function nativeActivation(event: KeyboardEvent) {
    if (event.key === "Enter" || event.key === " ") event.stopPropagation();
  }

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
        onkeydown={nativeActivation}
        class="{linkClass} lens flex shrink-0 items-center justify-center gap-2 px-3 @min-[900px]:px-5"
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
      <div class="stage grid min-w-0 flex-1">
        <a
          href={resolve(`/datasets/[id]/${item.stage}`, { id })}
          data-active={current === item.stage || undefined}
          aria-current={current === item.stage ? "page" : undefined}
          data-stage={item.stage}
          data-status={item.status}
          title={`${LABELS[item.stage]()} · ${statusLabel} · ${item.output}${yieldLabel ? ` · ${yieldLabel}` : ""}`}
          onkeydown={nativeActivation}
          class="{linkClass} col-span-full row-start-1 grid min-w-0 grid-cols-subgrid content-center px-2 @min-[900px]:px-3"
        >
          <span class="col-span-full flex min-w-0 items-center gap-1 leading-4 @min-[1000px]:gap-2">
            <span class="truncate">{LABELS[item.stage]()}</span><span data-dot-anchor></span>
            <span class={cn("ml-auto inline-flex shrink-0 items-center gap-1 text-2xs font-normal", status.tone)}>
              {@render statusIcon(item.status)}
              <span class="@max-[1000px]:sr-only">{statusLabel}</span>
              {#if item.status === "stale"}
                <span class="@min-[1000px]:hidden @max-[680px]:hidden" aria-hidden="true">{m.dataset_status_stale_short()}</span>
              {/if}
            </span>
          </span>
          <span data-count class="col-start-1 row-start-2 truncate text-base leading-5 font-semibold text-fg">{item.output}</span>
          {#if hasInput}
            <span data-yield class="col-start-3 row-start-2 truncate text-right text-2xs leading-5 font-normal text-fg3 @max-[840px]:sr-only" title={yieldLabel}>{percent}%</span>
          {/if}
          <span aria-hidden="true" class="meter h-0.5 bg-line2">
            <span
              class={cn("block h-full origin-left transition-transform duration-(--t-move) ease-ldos", status.bar)}
              style:transform="scaleX({item.ratio})"
            ></span>
          </span>
        </a>
        {#if item.removed > 0}
          {@const review = m.dataset_review_excluded({ stage: LABELS[item.stage](), count: item.removed })}
          <button
            type="button"
            data-removed={item.stage}
            aria-label={review}
            aria-haspopup="dialog"
            title={review}
            class="relative col-start-2 row-start-1 mt-4 ml-1 h-6 min-w-6 self-center truncate rounded-sm px-1 text-2xs text-fg2 underline decoration-line3 underline-offset-2 transition-colors hover:bg-bg4 hover:text-fg hover:decoration-current focus-visible:outline-offset-[-2px] active:bg-bg3"
            onkeydown={nativeActivation}
            onclick={() => oninspect(item.stage)}
          >−{item.removed}</button>
        {/if}
      </div>
    {/if}
  {/each}
  <NavDot active={current} />
</nav>

<style>
  /* The link spans the whole stage. Its counts share tracks with the separate review button. */
  .stage {
    grid-template-columns: minmax(0, max-content) minmax(0, max-content) minmax(0, 1fr);
  }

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
