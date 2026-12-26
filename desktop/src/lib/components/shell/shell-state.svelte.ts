import { createContext } from "svelte";

const SIDEBAR_KEY = "ldos.sidebar";
export const GALLERY_REVIEW_ROUTE = "/library/[sourceId]/review";

// 只收起需要画布的主视图；在线采集、订阅、导出和普通图库仍用全局偏好。
const WORK_ROUTES: Record<string, true> = {
  "/datasets/[id]/collect": true,
  "/datasets/[id]/clean": true,
  "/datasets/[id]/dedup": true,
  "/datasets/[id]/tag": true,
  "/datasets/[id]/atlas": true,
  [GALLERY_REVIEW_ROUTE]: true,
};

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
  #preferredCollapsed = $state(readSidebarCollapsed());
  #workCollapsed = $state<boolean | null>(null);

  constructor(route: string | null) {
    this.enterRoute(route);
  }

  get sidebarCollapsed(): boolean {
    return this.#workCollapsed ?? this.#preferredCollapsed;
  }

  enterRoute(route: string | null): void {
    // 连续切换工作阶段时尊重手动展开；离开工作区才丢弃临时设置。
    if (route && WORK_ROUTES[route]) this.#workCollapsed ??= true;
    else this.#workCollapsed = null;
  }

  toggleSidebar(): void {
    if (this.#workCollapsed !== null) {
      this.#workCollapsed = !this.#workCollapsed;
      return;
    }
    this.#preferredCollapsed = !this.#preferredCollapsed;
    if (typeof localStorage === "undefined") return;
    try {
      localStorage.setItem(SIDEBAR_KEY, this.sidebarCollapsed ? "collapsed" : "expanded");
    } catch {
      // 忽略受限存储写入失败。
    }
  }
}

export const [useShell, setShell] = createContext<ShellState>();
