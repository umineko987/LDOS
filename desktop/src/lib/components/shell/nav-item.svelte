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
  class={cn("shell-link whitespace-nowrap", collapsed && "compact", className)}
  {...rest}
>
  {#if icon}
    <span class="flex size-4 shrink-0 items-center justify-center" aria-hidden="true">
      {@render icon()}
    </span>
  {/if}
  <span class="shell-label">{@render children()}</span>
  {#if collapsed}
    <span data-dot-anchor class="absolute top-1 right-2 h-[7px] w-0"></span>
  {:else}
    <span data-dot-anchor class="mr-1 h-[7px] w-0 flex-none"></span>
    {@render trailing?.()}
  {/if}
</a>
