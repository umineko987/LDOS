// 侧栏和命令面板共用的导航条目。新增顶层页面时在这里加一项，两边同时出现。

import { dev } from "$app/env";
import { resolve } from "$app/paths";

import { pages } from "#lib/components/ai/guide.ts";
import type { KeyBinding, Text } from "#lib/keys/keymap.ts";
import type { Section } from "#lib/nav/routes.ts";
import { m } from "#lib/paraglide/messages.js";

export interface NavLink {
  readonly id: string;
  readonly label: Text;
  readonly href: string;
  /** 侧栏高亮用；不在侧栏的条目为 undefined。 */
  readonly section?: Section;
  readonly keywords?: readonly string[];
  readonly group?: Text;
}

export function primaryNav(): NavLink[] {
  return [
    { id: "datasets", section: "datasets", label: m.nav_datasets, href: resolve(pages.home), keywords: ["shujuji", "home", "主页", "首页", "数据集流程"] },
    { id: "library", section: "library", label: m.nav_library, href: resolve(pages.library), keywords: ["tuku", "gallery", "sources", "图库来源"] },
    { id: "jobs", section: "jobs", label: m.nav_jobs, href: resolve(pages.jobs), keywords: ["renwu", "job", "task", "排查任务失败"] },
  ];
}

export const SETTINGS_HOME = pages.preferences;

export function systemNav(): NavLink[] {
  return [
    { id: "settings", section: "settings", label: m.nav_settings, href: resolve(SETTINGS_HOME) },
  ];
}

export function settingsNav(): NavLink[] {
  return [
    { id: "settings.preferences", label: m.nav_settings_preferences, href: resolve(SETTINGS_HOME), keywords: ["shezhi", "调整应用偏好", "renderer", "渲染器"] },
    { id: "settings.network", label: m.nav_settings_network, href: resolve(pages.network), keywords: ["proxy", "account", "login", "代理", "账号", "登录", "站点连接"] },
    { id: "settings.models", label: m.nav_settings_models, href: resolve(pages.models), keywords: ["moxing", "本机模型", "weights", "权重"] },
    { id: "settings.ai", label: m.ai_services, href: resolve(pages.ai), keywords: ["chatgpt", "openai", "relay", "gemini", "seedream", "api", "文本", "写作偏好", "图像精修"] },
    { id: "settings.diagnostics", label: m.nav_settings_diagnostics, href: resolve(pages.diagnostics), keywords: ["zhenduan", "诊断信息", "backend", "后端"] },
  ];
}

function devNav(): NavLink[] {
  return dev ? [{ id: "dev.gfx", label: m.nav_gfx, href: resolve("/dev/gfx"), keywords: ["gfx", "webgl"], group: m.keys_group_dev }] : [];
}

/** 设置首页就是偏好页，不再注册一个同目标的「设置」命令。 */
export function navCommands(go: (link: NavLink) => void): KeyBinding[] {
  const links = [
    ...primaryNav(),
    ...settingsNav().map((link) => ({ ...link, group: m.nav_settings })),
    ...devNav(),
  ];
  return links.map((link) => ({
    id: `nav.${link.id}`,
    label: link.label,
    group: link.group ?? m.keys_group_navigation,
    keywords: link.keywords,
    palette: true,
    run: () => go(link),
  }));
}
