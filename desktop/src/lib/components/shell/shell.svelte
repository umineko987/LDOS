<script lang="ts">
  import { useQueryClient } from "@tanstack/svelte-query";
  import { onMount, type Snippet } from "svelte";

  import { goto } from "$app/navigation";
  import { page } from "$app/state";
  import type { Api } from "#lib/api/client.ts";
  import { setApi } from "#lib/api/context.ts";
  import { setAssistant, AssistantState } from "#lib/components/ai/state.svelte.ts";
  import Editor from "#lib/components/ai/editor.svelte";
  import Assistant from "#lib/components/ai/assistant.svelte";
  import * as Sheet from "#lib/components/ui/sheet/index.ts";
  import { Toaster } from "#lib/components/ui/sonner/index.ts";
  import { createEventBus } from "#lib/events/bus.ts";
  import { setEvents } from "#lib/events/context.svelte.ts";
  import { LiveJobs, setJobs } from "#lib/events/jobs.svelte.ts";
  import { snapshotLoader, startRealtime } from "#lib/events/sse.ts";
  import { useBindings, useEscape, useOverlay } from "#lib/keys/bindings.svelte.ts";
  import { parentPath } from "#lib/nav/routes.ts";
  import { m } from "#lib/paraglide/messages.js";

  import ActivityDrawer from "./activity-drawer.svelte";
  import CommandPalette from "./command-palette.svelte";
  import { createJobToasts } from "./job-toasts.ts";
  import { navCommands, type NavLink } from "./nav.ts";
  import ShortcutSheet from "./shortcut-sheet.svelte";
  import { setShell, ShellState } from "./shell-state.svelte.ts";
  import Sidebar from "./sidebar.svelte";

  // 外壳：侧栏 + 页面 + 浮层。启动门就绪后才挂载，所以这里的 Api 一定可用。
  let { api, children }: { api: Api; children: Snippet } = $props();

  // 启动门每次重连都会给出新的 Api，根布局用 {#key} 重建外壳，这里只需在初始化时取一次。
  // svelte-ignore state_referenced_locally
  setApi(api);
  // svelte-ignore state_referenced_locally
  const assistant = setAssistant(new AssistantState(api));
  let viewport = $state(1280);
  const dockable = $derived(viewport >= 1480);
  const docked = $derived(assistant.pinned && dockable);
  const maximum = $derived(docked ? Math.min(740, viewport-1030) : Math.min(760, Math.round(viewport*.94)));
  const panelWidth = $derived(Math.min(assistant.width, maximum));
  const bus = setEvents(createEventBus());
  const jobs = setJobs(new LiveJobs());
  const shell = setShell(new ShellState());
  const queryClient = useQueryClient();

  // 实时连接：快照 + SSE 填任务表；任务结束弹 toast；补发断档时所有查询重拉。
  onMount(() => {
    const toasts = createJobToasts({
      isSilenced: (jobId) => jobs.isSilenced(jobId),
      openActivity: () => (shell.activityOpen = true),
    });
    const offJob = bus.subscribe("job.updated", ({ job }) => {
      const transition = jobs.apply(job);
      if (transition) toasts.notify(transition.job);
    });
    const offAgent = bus.subscribe("agent_run_updated", event => assistant.event(event.session_id, event.status));
    const reload = () => { if (assistant.open) void assistant.load(); };
    window.addEventListener("ldos-ai-providers", reload);
    const offResync = bus.subscribe("resync", () => { reload(); void queryClient.invalidateQueries(); });
    const realtime = startRealtime({
      origin: api.origin,
      bus,
      loadSnapshot: snapshotLoader(api),
      onSnapshot: (items) => jobs.replace(items),
      onState: (state) => (jobs.connection = state),
    });
    return () => {
      realtime.stop();
      offResync();
      offJob();
      offAgent();
      assistant.dispose();
      window.removeEventListener("ldos-ai-providers", reload);
      toasts.dispose();
    };
  });

  function go(link: NavLink) {
    void goto(link.href);
  }

  const general = m.keys_group_general;
  const toggleAssistant = {
    id: "shell.assistant", keys: "mod+shift+a", label: m.ai_toggle, group: general,
    palette: true, keywords: ["assistant", "agent", "ai"], run: () => assistant.toggle(),
  };
  useOverlay(() => assistant.open && !docked, { id: "assistant", bindings: [toggleAssistant] });
  useEscape("selection", () => {
    if (!assistant.open || !docked || !document.activeElement?.closest('[data-testid="ai-assistant"]')) return false;
    assistant.close();
    return true;
  });
  useBindings("global", () => [
    toggleAssistant,
    {
      id: "shell.palette",
      keys: "mod+k",
      label: m.keys_palette,
      group: general,
      run: () => {
        shell.paletteOpen = true;
      },
    },
    {
      id: "shell.activity",
      keys: "mod+j",
      label: m.keys_activity,
      group: general,
      run: () => {
        shell.activityOpen = !shell.activityOpen;
      },
    },
    {
      id: "shell.sidebar",
      keys: "mod+b",
      label: m.keys_sidebar,
      group: general,
      run: () => {
        shell.toggleSidebar();
      },
    },
    {
      id: "shell.shortcuts",
      keys: "?",
      label: m.keys_sheet,
      group: general,
      run: () => {
        shell.shortcutsOpen = true;
      },
    },
    // Esc 走固定的链（见 keymap.ts），这一条只为在快捷键表里列出来。
    { id: "shell.escape", keys: "escape", label: m.keys_escape, group: general, run: () => false },
    ...navCommands(go),
  ]);

  useEscape("up", () => {
    const parent = parentPath(page.route.id, page.params);
    if (parent === null) return false;
    void goto(`#${parent}`);
    return true;
  });

  // 浮层打开时页面和全局按键暂停；Esc 由 bits-ui 关闭浮层，注册表只负责不让它漏到页面。
  useOverlay(() => shell.paletteOpen, {
    id: "palette",
    bindings: [
      {
        id: "palette.toggle",
        keys: "mod+k",
        label: m.keys_palette,
        group: general,
        run: () => {
          shell.paletteOpen = false;
        },
      },
    ],
  });
  useOverlay(() => shell.shortcutsOpen, { id: "shortcuts" });
  useOverlay(() => shell.activityOpen, {
    id: "activity",
    bindings: [
      {
        id: "activity.toggle",
        keys: "mod+j",
        label: m.keys_activity,
        group: general,
        run: () => {
          shell.activityOpen = false;
        },
      },
    ],
  });
</script>

<svelte:window bind:innerWidth={viewport} />
<div
  class="grid h-screen {shell.sidebarCollapsed ? 'grid-cols-[56px_minmax(0,1fr)]' : 'grid-cols-[208px_minmax(0,1fr)]'}"
  data-shell
  data-sidebar={shell.sidebarCollapsed ? "collapsed" : "expanded"}
>
  <Sidebar />
  <div class="flex min-h-0 min-w-0">
    <main class="flex min-h-0 min-w-0 flex-1 flex-col bg-bg0">
      {@render children()}
    </main>
    {#if assistant.open && docked}
      <div class="shrink-0 border-l border-line2" style:width={panelWidth + "px"}><Assistant {dockable} {maximum} /></div>
    {/if}
  </div>
</div>
{#if !docked}
  <Sheet.Root open={assistant.open && !assistant.editor} onOpenChange={open => { if (!open) assistant.close(); }}>
    <Sheet.Content side="right" style={"width:" + panelWidth + "px"} data-testid="ai-drawer" showCloseButton={false}>
      <Sheet.Title class="sr-only">{m.ai_title()}</Sheet.Title>
      <Assistant {dockable} {maximum} />
    </Sheet.Content>
  </Sheet.Root>
{/if}

<CommandPalette bind:open={shell.paletteOpen} />
<ShortcutSheet bind:open={shell.shortcutsOpen} />
<ActivityDrawer bind:open={shell.activityOpen} />
{#if assistant.editor}<Editor context={assistant.editor} />{/if}
<Toaster />
