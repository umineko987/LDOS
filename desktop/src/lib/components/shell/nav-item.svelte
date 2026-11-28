<script lang="ts">
  import type { Snippet } from "svelte";
  import type { HTMLAnchorAttributes } from "svelte/elements";

  import { cn } from "#lib/utils.ts";

  let {
    active = false,
    collapsed = false,
    class: className,
    icon,
    children,
    trailing,
    ...rest
  }: HTMLAnchorAttributes & {
    active?: boolean;
    collapsed?: boolean;
    icon?: Snippet;
    children: Snippet;
    trailing?: Snippet;
  } = $props();
</script>

<!-- data-dot-anchor 是 NavDot 的落点：展开时紧跟在文字后面，收起时停在图标右上角。 -->
<a
  data-active={active || undefined}
  aria-current={active ? "page" : undefined}
  class={cn(
    collapsed
      ? "relative mx-auto flex size-9 items-center justify-center rounded-md border border-transparent text-fg2 transition-[color,background-color,border-color] duration-(--t-color) hover:bg-bg2/75 hover:text-fg data-active:border-line2/70 data-active:bg-bg2 data-active:text-fg"
      : "flex h-[32px] items-center gap-2.5 rounded-md border border-transparent px-2.5 whitespace-nowrap text-fg2 transition-[color,background-color,border-color] duration-(--t-color) hover:bg-bg2/70 hover:text-fg data-active:border-line2/70 data-active:bg-bg2 data-active:font-medium data-active:text-fg",
    className,
  )}
  {...rest}
>
  {#if icon}
    <span class="flex size-4 shrink-0 items-center justify-center text-fg3 transition-colors group-hover:text-fg2 [a[data-active]_&]:text-fg">
      {@render icon()}
    </span>
  {/if}
  {#if collapsed}
    <span class="sr-only">{@render children()}</span>
    <span data-dot-anchor class="absolute top-1.5 right-1.5 inline-block h-[7px] w-0 flex-none"></span>
  {:else}
    <span class="truncate">{@render children()}</span>
    <span data-dot-anchor class="ml-2 inline-block h-[7px] w-0 flex-none"></span>
    {@render trailing?.()}
  {/if}
</a>
