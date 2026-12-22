<script lang="ts">
  import ActivityIcon from "@lucide/svelte/icons/activity";
  import CableIcon from "@lucide/svelte/icons/cable";
  import CpuIcon from "@lucide/svelte/icons/cpu";
  import GlobeIcon from "@lucide/svelte/icons/globe";
  import SlidersHorizontalIcon from "@lucide/svelte/icons/sliders-horizontal";

  import { page } from "$app/state";
  import NavDot from "#lib/components/shell/nav-dot.svelte";
  import NavItem from "#lib/components/shell/nav-item.svelte";
  import { settingsNav } from "#lib/components/shell/nav.ts";
  import { m } from "#lib/paraglide/messages.js";

  // 设置：顶部横向分区导航 + 下方内容区，避免和外壳左侧栏形成双重侧栏挤压。
  let { children } = $props();

  const links = settingsNav();
  const current = $derived(page.route.id?.replace(/^\/settings\//, "settings.") ?? null);
</script>

{#snippet tabIcon(id: string)}
  {#if id === "settings.network"}
    <GlobeIcon class="size-3.5" />
  {:else if id === "settings.models"}
    <CpuIcon class="size-3.5" />
  {:else if id === "settings.ai"}
    <CableIcon class="size-3.5" />
  {:else if id === "settings.preferences"}
    <SlidersHorizontalIcon class="size-3.5" />
  {:else}
    <ActivityIcon class="size-3.5" />
  {/if}
{/snippet}

<div class="flex h-full min-h-0 flex-col">
  <div class="flex flex-none items-center gap-4 overflow-x-auto border-b border-line bg-bg1/80 px-7 py-2">
    <span class="text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">{m.nav_settings()}</span>
    <nav aria-label={m.nav_settings_section()} class="relative flex items-center gap-1">
      {#each links as link (link.id)}
        {#snippet icon()}
          {@render tabIcon(link.id)}
        {/snippet}
        <NavItem href={link.href} active={current === link.id} data-nav={link.id} {icon} class="h-8 pr-5 pl-2.5">
          {link.label()}
        </NavItem>
      {/each}
      <NavDot active={current} />
    </nav>
  </div>
  <div class="flex min-h-0 flex-1 flex-col overflow-auto">
    {@render children()}
  </div>
</div>
