<script lang="ts">
  import { useQueryClient } from "@tanstack/svelte-query";
  import { onMount, type Snippet } from "svelte";

  import { afterNavigate, goto } from "$app/navigation";
  import { guideRoute } from "#lib/components/ai/guide.ts";
  import { page } from "$app/state";
  import type { Api } from "#lib/api/client.ts";
  import { setApi } from "#lib/api/context.ts";
  import { setWorkspace, WorkspaceState } from "#lib/components/ai/workspace.svelte.ts";
  import Editor from "#lib/components/ai/editor.svelte";
  import Diagnostic from "#lib/components/ai/diagnostic.svelte";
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
  import { GALLERY_REVIEW_ROUTE, setShell, ShellState } from "./shell-state.svelte.ts";
  import Sidebar from "./sidebar.svelte";

  // 外壳：侧栏 + 页面 + 浮层。启动门就绪后才挂载，所以这里的 Api 一定可用。
  let { api, children }: { api: Api; children: Snippet } = $props();

  // 启动门每次重连都会给出新的 Api，根布局用 {#key} 重建外壳，这里只需在初始化时取一次。
  // svelte-ignore state_referenced_locally
  setApi(api);
  const workspace = setWorkspace(new WorkspaceState());
  const shell = setShell(new ShellState(page.route.id));
  const sidebarWidth = $derived(shell.sidebarCollapsed ? 56 : 208);
  const reviewingGallery = $derived(page.route.id === GALLERY_REVIEW_ROUTE);
  // 图库审查的右下角是保留和回收操作，底部是胶片条。通知与可撤销提示共用画布左下方。
  const toastOffset = $derived(reviewingGallery && !workspace.open ? { left: sidebarWidth + 16, bottom: 80 } : undefined);

  afterNavigate(() => {
    shell.enterRoute(page.route.id);
    const pending = workspace.request;
    if (pending && location.hash.split("?")[0] !== guideRoute(pending.to, pending.dataset)) {
      workspace.request = null;
    }
  });
  const bus = setEvents(createEventBus());
  const jobs = setJobs(new LiveJobs());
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
    const offResync = bus.subscribe("resync", () => { void queryClient.invalidateQueries(); });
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
      toasts.dispose();
    };
  });

  function go(link: NavLink) {
    void goto(link.href);
  }

  const general = m.keys_group_general;
  const toggleInspection = {
    id: "shell.inspection", keys: "mod+i", label: m.ai_toggle, group: general,
    palette: true, keywords: ["inspection", "体检", "直达"], run: () => workspace.toggle(),
  };
  useOverlay(() => workspace.open, { id: "inspection", bindings: [toggleInspection] });
  useBindings("global", () => [
    toggleInspection,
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

<div
  class="grid h-screen grid-rows-[minmax(0,1fr)]"
  style:grid-template-columns="{sidebarWidth}px minmax(0,1fr)"
  data-shell
  data-sidebar={shell.sidebarCollapsed ? "collapsed" : "expanded"}
>
  <Sidebar />
  <main class="flex min-h-0 min-w-0 flex-col bg-bg0">
    {@render children()}
  </main>
</div>
<Sheet.Root open={workspace.open} onOpenChange={open => workspace.open = open}>
  <Sheet.Content side="right" class="w-[min(420px,96vw)] gap-0 p-0 sm:max-w-[420px]" data-testid="inspection-drawer" showCloseButton={false}>
    <Sheet.Title class="sr-only">{m.ai_diagnostics()}</Sheet.Title>
    <Diagnostic />
  </Sheet.Content>
</Sheet.Root>

<CommandPalette bind:open={shell.paletteOpen} />
<ShortcutSheet bind:open={shell.shortcutsOpen} />
<ActivityDrawer bind:open={shell.activityOpen} />
{#if workspace.editor}<Editor context={workspace.editor} />{/if}
<Toaster
  position={workspace.open || reviewingGallery ? "bottom-left" : "bottom-right"}
  offset={toastOffset}
  containerAriaLabel={m.shell_notifications()}
/>
