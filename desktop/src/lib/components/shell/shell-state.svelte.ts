import { createContext } from "svelte";

const SIDEBAR_KEY = "ldos.sidebar";

function readSidebarCollapsed(): boolean {
  if (typeof localStorage === "undefined") return false;
  try {
    return localStorage.getItem(SIDEBAR_KEY) === "collapsed";
  } catch {
    return false;
  }
}

/** 外壳浮层的开关与侧栏折叠状态。侧栏按钮、按键绑定和页面都通过 `useShell()` 访问它们。 */
export class ShellState {
  paletteOpen = $state(false);
  shortcutsOpen = $state(false);
  activityOpen = $state(false);
  sidebarCollapsed = $state(readSidebarCollapsed());

  toggleSidebar(): void {
    this.sidebarCollapsed = !this.sidebarCollapsed;
    if (typeof localStorage === "undefined") return;
    try {
      localStorage.setItem(SIDEBAR_KEY, this.sidebarCollapsed ? "collapsed" : "expanded");
    } catch {
      // 忽略受限存储写入失败。
    }
  }
}

export const [useShell, setShell] = createContext<ShellState>();
