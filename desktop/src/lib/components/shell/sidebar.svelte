<script lang="ts">
  import MessageIcon from "@lucide/svelte/icons/message-square-text";
  import { useAssistant } from "#lib/components/ai/state.svelte.ts";
  import ActivityIcon from "@lucide/svelte/icons/activity";
  import CommandIcon from "@lucide/svelte/icons/command";
  import ImagesIcon from "@lucide/svelte/icons/images";
  import LayersIcon from "@lucide/svelte/icons/layers";
  import ListChecksIcon from "@lucide/svelte/icons/list-checks";
  import PanelLeftCloseIcon from "@lucide/svelte/icons/panel-left-close";
  import PanelLeftOpenIcon from "@lucide/svelte/icons/panel-left-open";
  import SlidersHorizontalIcon from "@lucide/svelte/icons/sliders-horizontal";

  import { page } from "$app/state";
  import { Kbd, KbdGroup } from "#lib/components/ui/kbd/index.ts";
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
  const assistant = useAssistant();
  const keymap = useKeymap();
  const jobs = useJobs();
  const section = $derived(sectionOf(page.route.id));
  const primary = primaryNav();
  const system = systemNav();
  const running = $derived(jobs.active.length);
  const collapsed = $derived(shell.sidebarCollapsed);

  const connectionTone = $derived(
    jobs.connection === "open" ? "bg-ok" : jobs.connection === "retrying" ? "bg-warn" : "bg-fg3/60",
  );
</script>

<!-- 进行中任务数：中性角标（金色只给导航点、焦点环和主操作）。 -->
{#snippet runningBadge()}
  {#if running}
    <span
      class="ml-auto flex-none rounded-full border border-info/30 bg-info-12 px-1.5 text-2xs font-medium text-info tabular-nums"
      data-testid="running-count"
    >
      <span aria-hidden="true">{running}</span>
      <span class="sr-only">{m.activity_running_badge({ count: running })}</span>
    </span>
  {/if}
{/snippet}

{#snippet navIcon(id: string)}
  {#if id === "datasets"}
    <LayersIcon class="size-3.5" />
  {:else if id === "library"}
    <ImagesIcon class="size-3.5" />
  {:else if id === "jobs"}
    <ListChecksIcon class="size-3.5" />
  {:else}
    <SlidersHorizontalIcon class="size-3.5" />
  {/if}
{/snippet}

<aside
  class="flex min-h-0 flex-col border-r border-line bg-bg1 pt-3 pb-2.5"
  data-testid="sidebar"
  data-collapsed={collapsed || undefined}
>
  <div class="flex items-center {collapsed ? 'flex-col gap-2 px-1.5 pb-3' : 'gap-1.5 px-2.5 pb-3.5'}">
    <div class="flex min-w-0 items-center gap-2">
      <svg viewBox="0 0 64 64" class="size-7 shrink-0" role="img" aria-label={m.app_name()}>
        <use href="/ldos.svg#mark" />
      </svg>
      {#if !collapsed}
        <div class="flex min-w-0 flex-col gap-0.5">
          <svg viewBox="84 13 148 38" class="h-3.5 w-[55px]" aria-hidden="true">
            <use href="/ldos.svg#wordmark" />
          </svg>
          <span class="truncate text-2xs leading-3.5 text-fg3">{m.app_tagline()}</span>
        </div>
      {/if}
    </div>
    <button
      type="button"
      class="{collapsed ? '' : 'ml-auto'} flex size-6 shrink-0 items-center justify-center rounded-md text-fg3 transition-colors duration-(--t-color) hover:bg-bg2 hover:text-fg"
      aria-label={collapsed ? m.shell_sidebar_expand() : m.shell_sidebar_collapse()}
      title={collapsed ? m.shell_sidebar_expand() : m.shell_sidebar_collapse()}
      data-testid="sidebar-toggle"
      onclick={() => shell.toggleSidebar()}
    >
      {#if collapsed}
        <PanelLeftOpenIcon class="size-3.5" />
      {:else}
        <PanelLeftCloseIcon class="size-3.5" />
      {/if}
    </button>
  </div>

  <nav aria-label={m.nav_main()} class="relative flex flex-col gap-0.5 {collapsed ? 'px-1.5' : 'px-2'}">
    {#each primary as link (link.id)}
      {#snippet icon()}
        {@render navIcon(link.id)}
      {/snippet}
      <NavItem
        href={link.href}
        active={section === link.section}
        {collapsed}
        title={collapsed ? link.label() : undefined}
        data-nav={link.id}
        {icon}
        trailing={link.id === "jobs" ? runningBadge : undefined}
      >
        {link.label()}
      </NavItem>
    {/each}
    <button type="button" data-nav="assistant" title={m.ai_toggle()} aria-expanded={assistant.open}
      onclick={() => assistant.toggle()}
      class="relative flex shrink-0 items-center gap-2.5 rounded-md border border-transparent text-fg2 transition-colors hover:bg-bg2 hover:text-fg aria-expanded:border-line2 aria-expanded:bg-bg2 aria-expanded:text-fg {collapsed ? 'mx-auto size-9 justify-center' : 'h-8 px-2.5'}">
      <span class="relative flex size-4 items-center justify-center"><MessageIcon class="size-3.5" />
        {#if assistant.notify}<span class="absolute -top-1 -right-1 size-1.5 rounded-full bg-warn"></span>{/if}
      </span>
      <span class={collapsed ? "sr-only" : "shrink-0 whitespace-nowrap"}>{m.ai_title()}</span>
      {#if !collapsed}<KbdGroup class="ml-auto"><Kbd class="px-1 text-[10px]">{formatChord("mod+shift+a", keymap.isMac).join("+")}</Kbd></KbdGroup>{/if}
    </button>
    {#if collapsed}
      <div class="mx-2 my-2 h-px bg-line"></div>
    {:else}
      <div class="mt-3.5 mb-0.5 px-2.5 text-2xs font-medium tracking-[0.06em] text-fg3 uppercase">
        {m.nav_group_system()}
      </div>
    {/if}
    {#each system as link (link.id)}
      {#snippet icon()}
        {@render navIcon(link.id)}
      {/snippet}
      <NavItem
        href={link.href}
        active={link.section !== undefined && section === link.section}
        {collapsed}
        title={collapsed ? link.label() : undefined}
        data-nav={link.id}
        {icon}
      >
        {link.label()}
      </NavItem>
    {/each}
    <NavDot active={`${section}:${collapsed}`} />
  </nav>

  <div class="mt-auto flex flex-col gap-1 border-t border-line/80 pt-2.5 {collapsed ? 'px-1.5' : 'px-2'}">
    <button
      type="button"
      class={collapsed
        ? "relative mx-auto flex size-9 items-center justify-center rounded-md text-fg2 transition-colors duration-(--t-color) hover:bg-bg2 hover:text-fg"
        : "flex h-[30px] items-center gap-2 rounded-md px-2.5 text-fg2 transition-colors duration-(--t-color) hover:bg-bg2/70 hover:text-fg"}
      aria-expanded={shell.activityOpen}
      title={collapsed ? m.shell_activity() : undefined}
      onclick={() => (shell.activityOpen = !shell.activityOpen)}
    >
      <span class="relative flex size-4 shrink-0 items-center justify-center">
        <ActivityIcon class="size-3.5" />
        <span aria-hidden="true" class="absolute -top-0.5 -right-0.5 size-1.5 rounded-full {connectionTone}"></span>
      </span>
      <span class={collapsed ? "sr-only" : ""}>{m.shell_activity()}</span>
      {#if !collapsed}
        {@render runningBadge()}
        <KbdGroup class={running ? "" : "ml-auto"}>{#each formatChord("mod+j", keymap.isMac) as part}<Kbd>{part}</Kbd>{/each}</KbdGroup>
      {:else if running}
        <span class="sr-only" data-testid="running-count">{m.activity_running_badge({ count: running })}</span>
      {/if}
    </button>
    <button
      type="button"
      class={collapsed
        ? "mx-auto flex size-9 items-center justify-center rounded-md text-fg2 transition-colors duration-(--t-color) hover:bg-bg2 hover:text-fg"
        : "flex h-[30px] items-center gap-2 rounded-md px-2.5 text-fg2 transition-colors duration-(--t-color) hover:bg-bg2/70 hover:text-fg"}
      aria-expanded={shell.paletteOpen}
      title={collapsed ? m.shell_commands() : undefined}
      onclick={() => (shell.paletteOpen = true)}
    >
      <span class="flex size-4 shrink-0 items-center justify-center">
        <CommandIcon class="size-3.5" />
      </span>
      <span class={collapsed ? "sr-only" : ""}>{m.shell_commands()}</span>
      {#if !collapsed}
        <KbdGroup class="ml-auto">{#each formatChord("mod+k", keymap.isMac) as part}<Kbd>{part}</Kbd>{/each}</KbdGroup>
      {/if}
    </button>
    {#if !collapsed}
      <div class="px-2.5 pt-1.5">
        <LocaleSwitch />
      </div>
    {/if}
  </div>
</aside>
