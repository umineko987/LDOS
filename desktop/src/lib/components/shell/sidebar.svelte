<script lang="ts">
  import AlertTriangleIcon from "@lucide/svelte/icons/alert-triangle";
  import ImagesIcon from "@lucide/svelte/icons/images";
  import LayersIcon from "@lucide/svelte/icons/layers";
  import ListChecksIcon from "@lucide/svelte/icons/list-checks";
  import PanelLeftCloseIcon from "@lucide/svelte/icons/panel-left-close";
  import PanelLeftOpenIcon from "@lucide/svelte/icons/panel-left-open";
  import SearchIcon from "@lucide/svelte/icons/search";
  import SlidersHorizontalIcon from "@lucide/svelte/icons/sliders-horizontal";

  import { page } from "$app/state";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { sectionOf } from "#lib/nav/routes.ts";
  import { m } from "#lib/paraglide/messages.js";

  import JobPreview from "./job-preview.svelte";
  import NavDot from "./nav-dot.svelte";
  import NavItem from "./nav-item.svelte";
  import { primaryNav, systemNav } from "./nav.ts";
  import { useShell } from "./shell-state.svelte.ts";

  const shell = useShell();
  const keymap = useKeymap();
  const jobs = useJobs();
  const section = $derived(sectionOf(page.route.id));
  const primary = primaryNav();
  const system = systemNav();
  const running = $derived(jobs.active.length);
  const collapsed = $derived(shell.sidebarCollapsed);

  const toggleLabel = $derived(collapsed ? m.shell_sidebar_expand() : m.shell_sidebar_collapse());

  const connectionWarning = $derived(
    jobs.connection === "retrying" ? m.activity_connection_retrying() :
    jobs.connection === "closed" ? m.activity_connection_closed() : "",
  );
</script>

{#snippet runningBadge()}
  {#if running || connectionWarning}
    <span class="flex items-center gap-1.5 text-2xs tabular-nums {collapsed ? 'absolute bottom-0 left-0 w-full justify-center leading-3' : 'ml-auto'}">
      {#if connectionWarning}
        <span role="status" class="text-warn" title={connectionWarning}>
          <AlertTriangleIcon class="size-3" aria-hidden="true" />
          <span class="sr-only">{connectionWarning}</span>
        </span>
      {/if}
      {#if running}
        <span class="font-medium text-info" data-testid="running-count">
          <span aria-hidden="true">{running}</span>
          <span class="sr-only">{m.activity_running_badge({ count: running })}</span>
        </span>
      {/if}
    </span>
  {/if}
{/snippet}

{#snippet navIcon(id: string)}
  {#if id === "datasets"}
    <LayersIcon class="size-4" />
  {:else if id === "library"}
    <ImagesIcon class="size-4" />
  {:else if id === "jobs"}
    <ListChecksIcon class="size-4" />
  {:else}
    <SlidersHorizontalIcon class="size-4" />
  {/if}
{/snippet}

<aside
  class="flex min-h-0 flex-col border-r border-line bg-bg1 py-3"
  data-testid="sidebar"
  data-collapsed={collapsed || undefined}
>
  <div class="flex shrink-0 items-center {collapsed ? 'flex-col gap-2 pb-3' : 'gap-2 pr-2.5 pb-5 pl-4'}">
    <svg viewBox="0 0 64 64" class="size-7 shrink-0" role="img" aria-label={m.app_name()}>
      <use href="/ldos.svg#mark" />
    </svg>
    {#if !collapsed}
      <div class="flex min-w-0 flex-col gap-1">
        <svg viewBox="84 13 148 38" class="h-4 w-[62px]" aria-hidden="true">
          <use href="/ldos.svg#wordmark" />
        </svg>
        <span class="whitespace-nowrap text-2xs leading-4 text-fg2">{m.app_tagline()}</span>
      </div>
    {/if}
    <button
      type="button"
      class="shell-link size-control justify-center p-0 {collapsed ? 'compact' : 'ml-auto'}"
      aria-label={toggleLabel}
      aria-expanded={!collapsed}
      aria-keyshortcuts="Control+b"
      title={collapsed ? undefined : `${toggleLabel} · ${formatChord("mod+b", keymap.isMac).join("+")}`}
      data-testid="sidebar-toggle"
      onclick={() => shell.toggleSidebar()}
    >
      {#if collapsed}
        <PanelLeftOpenIcon class="size-4" />
        <span class="shell-label">{toggleLabel} · {formatChord("mod+b", keymap.isMac).join("+")}</span>
      {:else}
        <PanelLeftCloseIcon class="size-4" />
      {/if}
    </button>
  </div>

  <nav aria-label={m.nav_main()} class="relative flex flex-1 flex-col gap-1 px-2">
    {#each primary as link (link.id)}
      {#snippet icon()}
        {@render navIcon(link.id)}
      {/snippet}
      <NavItem
        href={link.href}
        active={section === link.section}
        {collapsed}
        data-nav={link.id}
        {icon}
        trailing={link.id === "jobs" ? runningBadge : undefined}
      >
        {link.label()}
      </NavItem>
    {/each}
    {#if page.route.id !== "/jobs"}
      <JobPreview {collapsed} {connectionWarning} />
    {/if}
    <div class="mx-2 mt-auto mb-2 border-b border-line pt-3"></div>
    <button
      type="button"
      class="shell-link {collapsed ? 'compact' : ''}"
      aria-expanded={shell.paletteOpen}
      aria-keyshortcuts="Control+k"
      onclick={() => (shell.paletteOpen = true)}
    >
      <SearchIcon class="size-4 shrink-0" />
      <span class="shell-label">{m.palette_title()}</span>
      {#if !collapsed}
        <kbd class="ml-auto font-mono text-2xs text-fg3" aria-hidden="true">{formatChord("mod+k", keymap.isMac).join("+")}</kbd>
      {/if}
    </button>
    {#each system as link (link.id)}
      {#snippet icon()}
        {@render navIcon(link.id)}
      {/snippet}
      <NavItem href={link.href} active={section === link.section} {collapsed} data-nav={link.id} {icon}>
        {link.label()}
      </NavItem>
    {/each}
    <NavDot active={`${section}:${collapsed}`} />
  </nav>
</aside>

<style>
  /* 图标轨的提示伸到侧栏外。只在实际有溢出风险时启用滚动容器。 */
  @media (max-height: 460px) {
    aside:not([data-collapsed]) {
      overflow-y: auto;
    }
  }
  @media (max-height: 360px) {
    aside[data-collapsed] {
      overflow-y: auto;
    }
  }
</style>
