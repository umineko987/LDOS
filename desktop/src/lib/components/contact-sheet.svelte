<script lang="ts">
  import ImageOffIcon from "@lucide/svelte/icons/image-off";
  import type { Snippet } from "svelte";

  import { useApi } from "#lib/api/context.ts";
  import ThumbCell from "#lib/components/grid/thumb-cell.svelte";
  import { cn } from "#lib/utils.ts";

  let {
    paths,
    fallback,
    class: className,
  }: {
    paths: readonly string[] | undefined;
    fallback?: Snippet;
    class?: string;
  } = $props();

  const api = useApi();
</script>

<div class={cn("grid min-w-0 grid-flow-col auto-cols-fr gap-1 overflow-hidden rounded-sm", className)} aria-hidden="true" data-testid="contact-sheet">
  {#each paths ?? [] as path (path)}
    <ThumbCell
      src={api.resourceUrl(path)}
      alt=""
      fit={paths?.length === 1 ? "contain" : "cover"}
      class="min-h-0 min-w-0 overflow-hidden bg-bg1 [&_img]:object-[center_35%] only:[&_img]:object-center"
    />
  {:else}
    <div class="flex items-center justify-center gap-2 bg-bg1 text-xs text-fg3">
      {#if fallback}
        {@render fallback()}
      {:else}
        <ImageOffIcon class="size-5" />
      {/if}
    </div>
  {/each}
</div>
