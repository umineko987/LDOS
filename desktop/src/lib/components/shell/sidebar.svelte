<script lang="ts">
  import ActivityIcon from "@lucide/svelte/icons/activity";
  import CommandIcon from "@lucide/svelte/icons/command";
  import ImagesIcon from "@lucide/svelte/icons/images";
  import KeyboardIcon from "@lucide/svelte/icons/keyboard";
  import LayersIcon from "@lucide/svelte/icons/layers";
  import ListChecksIcon from "@lucide/svelte/icons/list-checks";
  import PanelLeftCloseIcon from "@lucide/svelte/icons/panel-left-close";
  import PanelLeftOpenIcon from "@lucide/svelte/icons/panel-left-open";
  import SlidersHorizontalIcon from "@lucide/svelte/icons/sliders-horizontal";
  import InspectionIcon from "@lucide/svelte/icons/stethoscope";

  import { page } from "$app/state";
  import { useWorkspace } from "#lib/components/ai/workspace.svelte.ts";
  import { useJobs } from "#lib/events/jobs.svelte.ts";
  import { useKeymap } from "#lib/keys/context.ts";
  import { formatChord } from "#lib/keys/keymap.ts";
  import { sectionOf } from "#lib/nav/routes.ts";
  import { m } from "#lib/paraglide/messages.js";

  import LocaleSwitch from "./locale-switch.svelte";
  import NavDot from "./nav-dot.svelte";
  import NavItem from "./nav-item.svelte";
  import { primaryNav, systemNav } from "./nav.ts";
  import { useShell } from "./shell-state.svelte.ts";

  const shell = useShell();
  const workspace = useWorkspace();
  const keymap = useKeymap();
  const jobs = useJobs();
  const section = $derived(sectionOf(page.route.id));
  const primary = primaryNav();
  const system = systemNav();
  const running = $derived(jobs.active.length);
  const collapsed = $derived(shell.sidebarCollapsed);

  const toggleLabel = $derived(collapsed ? m.shell_sidebar_expand() : m.shell_sidebar_collapse());

  const connectionTone = $derived(
    jobs.connection === "open" ? "bg-ok" : jobs.connection === "retrying" ? "bg-warn" : "bg-fg3/60",
  );
</script>

{#snippet runningBadge()}
  {#if running}
    <span class="ml-auto shrink-0 text-xs font-semibold text-info" data-testid="running-count">
      <span aria-hidden="true">{running}</span>
      <span class="sr-only">{m.activity_running_badge({ count: running })}</span>
    </span>
  {/if}
{/snippet}

{#snippet shortcut(chord: string)}
  {#if !collapsed}
    <kbd class="ml-auto shrink-0 font-mono text-2xs text-fg3" aria-hidden="true">{formatChord(chord, keymap.isMac).join("+")}</kbd>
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

  <nav aria-label={m.nav_main()} class="relative flex shrink-0 flex-col gap-1 px-2">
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
    {#if collapsed}
      <div class="mx-1 my-2 h-px bg-line2"></div>
    {:else}
      <div class="mt-4 mb-1 px-3 text-2xs font-medium text-fg3">{m.nav_group_system()}</div>
    {/if}
    <button
      type="button"
      data-nav="inspection"
      title={collapsed ? undefined : m.ai_toggle()}
      aria-keyshortcuts="Control+i"
      aria-expanded={workspace.open}
      onclick={() => workspace.toggle()}
      class="shell-link text-xs {collapsed ? 'compact' : ''}"
    >
      <InspectionIcon class="size-4 shrink-0" />
      <span class="shell-label">{m.ai_diagnostics()}</span>
      {@render shortcut("mod+i")}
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

  <div class="mt-auto flex shrink-0 flex-col gap-1 px-2 pt-4">
    <div class="mx-2 mb-2 h-px bg-line"></div>
    <button
      type="button"
      class="shell-link text-xs {collapsed ? 'compact' : ''}"
      aria-expanded={shell.activityOpen}
      aria-keyshortcuts="Control+j"
      onclick={() => (shell.activityOpen = !shell.activityOpen)}
    >
      <span class="relative flex size-4 shrink-0 items-center justify-center">
        <ActivityIcon class="size-4" />
        <span aria-hidden="true" class="absolute -top-0.5 -right-0.5 size-1.5 rounded-full ring-2 ring-bg1 {connectionTone}"></span>
      </span>
      <span class="shell-label">{m.shell_activity()}</span>
      {#if !collapsed}
        {@render runningBadge()}
        {@render shortcut("mod+j")}
      {:else if running}
        <span class="sr-only" data-testid="running-count">{m.activity_running_badge({ count: running })}</span>
      {/if}
    </button>
    <button
      type="button"
      class="shell-link text-xs {collapsed ? 'compact' : ''}"
      aria-expanded={shell.paletteOpen}
      aria-keyshortcuts="Control+k"
      onclick={() => (shell.paletteOpen = true)}
    >
      <CommandIcon class="size-4 shrink-0" />
      <span class="shell-label">{m.shell_commands()}</span>
      {@render shortcut("mod+k")}
    </button>
    <button
      type="button"
      class="shell-link text-xs {collapsed ? 'compact' : ''}"
      aria-expanded={shell.shortcutsOpen}
      aria-keyshortcuts="?"
      onclick={() => (shell.shortcutsOpen = true)}
    >
      <KeyboardIcon class="size-4 shrink-0" />
      <span class="shell-label">{m.shell_shortcuts()}</span>
      {@render shortcut("?")}
    </button>
    <LocaleSwitch class="mt-2 rounded-sm [&_button]:min-h-6 [&_button]:focus-visible:outline-offset-[-2px] {collapsed ? 'flex-col self-center' : 'ml-3 self-start'}" />
  </div>
</aside>

<style>
  @media (max-height: 600px) {
    aside {
      overflow-y: auto;
      overflow-x: hidden;
    }
  }
</style>
