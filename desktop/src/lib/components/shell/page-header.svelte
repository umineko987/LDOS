<script lang="ts">
  import type { Snippet } from "svelte";

  import { cn } from "#lib/utils.ts";

  // 页面标题栏。`actions` 放在右侧（主操作用 Button variant="primary"，每页至多一个）。
  let {
    title,
    subtitle,
    actions,
    children,
    class: className,
  }: { title: string; subtitle?: string; actions?: Snippet; children?: Snippet; class?: string } = $props();
</script>

<header class={cn("flex shrink-0 flex-col border-b border-line bg-bg1 px-4 py-3 lg:px-7", className)}>
  <div class="flex min-h-control items-center gap-3">
    <h1 class="min-w-0 truncate text-lg font-semibold tracking-[-0.01em] text-fg" {title}>{title}</h1>
    {#if subtitle}
      <span class="min-w-0 truncate text-xs text-fg2" title={subtitle}>{subtitle}</span>
    {/if}
    {#if actions}<div class="ml-auto flex min-w-0 flex-wrap items-center justify-end gap-2">{@render actions()}</div>{/if}
  </div>
  {@render children?.()}
</header>
