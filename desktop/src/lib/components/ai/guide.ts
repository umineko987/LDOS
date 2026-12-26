import type { CommandBinding, KeyBinding, Text } from "#lib/keys/keymap.ts";
import { m } from "#lib/paraglide/messages.js";
import { getLocale, type Locale } from "#lib/paraglide/runtime.js";

// 顶层页面由 navCommands 注册一次；控件定位复用相同的路由。
export const pages = {
  home: "/",
  library: "/library",
  jobs: "/jobs",
  preferences: "/settings/preferences",
  network: "/settings/network",
  models: "/settings/models",
  ai: "/settings/ai",
  diagnostics: "/settings/diagnostics",
} as const;

interface Guide {
  path: string;
  label: Text;
  group: Text;
  keywords: string;
  /** 当前页面已有相同入口时，沿用其操作和按键。 */
  command?: string;
}

const dataset = m.keys_group_dataset;
export const guides = {
  new_dataset: {
    path: pages.home, label: m.home_key_create, group: m.nav_datasets,
    keywords: "create new dataset 新建 创建", command: "home.create",
  },
  trash: {
    path: "/library/trash", label: m.library_trash, group: m.nav_library,
    keywords: "trash restore recycle bin 回收站 恢复", command: "library.trash",
  },
  language: {
    path: pages.preferences, label: m.prefs_language,
    group: () => `${m.nav_settings()} › ${m.nav_settings_preferences()}`,
    keywords: "语言 英语 英文 中文 简体中文 language english chinese yuyan zhongwen 设置 偏好 settings preferences",
  },
  overview: { path: "collect", label: m.guide_overview, group: dataset, keywords: "funnel pipeline counts 数量 漏斗 排除" },
  brief: { path: "collect", label: m.guide_brief, group: dataset, keywords: "brief goal 训练配置 训练简报" },
  collect: { path: "collect", label: m.stage_collect, group: dataset, keywords: "import local images 导入本地图片 添加" },
  online: {
    path: "collect/online", label: m.collect_v2_title, group: m.stage_collect,
    keywords: "online search crawl 搜索 补采 补图", command: "collect.crawl",
  },
  subscriptions: { path: "collect/subscriptions", label: m.subs_title, group: m.stage_collect, keywords: "subscription inbox 订阅 待审" },
  clean: { path: "clean", label: m.stage_clean, group: dataset, keywords: "filter exclude 清洗 排除" },
  references: { path: "clean", label: m.guide_references, group: m.stage_clean, keywords: "reference character 角色过滤 参考图" },
  dedup: { path: "dedup", label: m.stage_dedup, group: dataset, keywords: "duplicate similar 去重 重复 相似" },
  tag: { path: "tag", label: m.stage_tag, group: dataset, keywords: "tagger score 标注 打标与保存" },
  thresholds: { path: "tag", label: m.guide_thresholds, group: m.stage_tag, keywords: "threshold slider 阈值 滑块" },
  studio: { path: "tag", label: m.tag_view_studio, group: m.stage_tag, keywords: "tag studio 整理标签 词频 工作室" },
  prose: { path: "tag", label: m.guide_prose, group: m.stage_tag, keywords: "description caption prose 描述 自然语言" },
  audit: { path: "tag", label: m.audit_open, group: m.stage_tag, keywords: "ai tag audit 解耦分析 语义审计" },
  rewrite: { path: "tag", label: m.rewrite_open, group: m.stage_tag, keywords: "ai rewrite 批量改写" },
  writeback: {
    path: "tag", label: m.guide_writeback, group: m.stage_tag,
    keywords: "writeback write back original disk sync gallery 写回原盘标注 回写 同步 原图",
  },
  atlas: { path: "atlas", label: m.stage_atlas, group: dataset, keywords: "atlas map coverage 图谱 分布 异常" },
  export: { path: "export", label: m.stage_export, group: dataset, keywords: "preflight 导出前检查 预检" },
  blacklist: { path: "export", label: m.guide_blacklist, group: m.stage_export, keywords: "blacklist block list filter tags 黑名单 过滤词 去掉的标签" },
  trigger: { path: "export", label: m.export_trigger, group: m.stage_export, keywords: "trigger word 触发词" },
  target: { path: "export", label: m.export_target, group: m.stage_export, keywords: "target output directory 输出目录" },
  history: { path: "export", label: m.export_history, group: m.stage_export, keywords: "history resume 导出记录 续传" },
} satisfies Record<string, Guide>;

export type GuideDestination = keyof typeof guides;
export type Destination = GuideDestination | keyof typeof pages;
const destinations = Object.keys(guides) as GuideDestination[];

export function isDestination(v: unknown): v is Destination {
  return typeof v === "string" && (Object.hasOwn(guides, v) || Object.hasOwn(pages, v));
}

export const controls: Partial<Record<Destination, string>> = {
  new_dataset: "dataset-create",
  language: "prefs-language",
  brief: "dataset-brief",
  overview: "dataset-header",
  references: "clean-options",
  thresholds: "tag-thresholds",
  writeback: "tag-sync-gallery",
  history: "export-history",
  blacklist: "export-blacklist",
  trigger: "export-trigger",
  target: "export-target",
};

export function guideRoute(to: Destination, id?: string) {
  const path = Object.hasOwn(pages, to) ? pages[to as keyof typeof pages] : guides[to as GuideDestination].path;
  if (path.startsWith("/")) return "#" + path;
  return id ? `#/datasets/${encodeURIComponent(id)}/${path}` : "#/";
}

export function needsDataset(to: GuideDestination) {
  return !guides[to].path.startsWith("/");
}

interface Feature {
  command: KeyBinding;
  page: boolean;
  label: string;
  location: string;
  names: readonly [string, string];
  keywords: string;
}

// Paraglide 消息可直接读取另一种语言；动态动作的别名由注册方补充。
type Message = (inputs: Record<string, never>, options: { locale: Locale }) => string;

export function featureIndex(commands: readonly CommandBinding[], hasDataset: boolean, navigate: (to: GuideDestination) => void) {
  const entries = new Map<string, Feature>();
  const other: Locale = getLocale() === "en" ? "zh-CN" : "en";
  const translated = (message: Message) => message({}, { locale: other });
  function add(command: KeyBinding, page: boolean) {
    const label = command.label();
    const location = command.group();
    entries.set(command.id, {
      command, page, label, location,
      names: [label.toLowerCase(), translated(command.label).toLowerCase()],
      keywords: `${location} ${translated(command.group)} ${command.keywords?.join(" ") ?? ""}`.toLowerCase(),
    });
  }
  for (const command of commands) add(command, command.scope === "page");
  for (const to of destinations) {
    if (!hasDataset && needsDataset(to)) continue;
    const guide: Guide = guides[to];
    const id = guide.command ?? `guide.${to}`;
    const existing = entries.get(id);
    if (existing) {
      existing.keywords += " " + guide.keywords;
    } else {
      add({ id, label: guide.label, group: guide.group, keywords: [guide.keywords], run: () => navigate(to) }, false);
    }
  }
  return Array.from(entries.values());
}

export function findFeatures(index: readonly Feature[], query: string) {
  const search = query.trim().toLowerCase();
  if (!search) return index.filter((entry) => entry.page);
  const terms = search.split(/\s+/);
  const matches = index.filter(({ names, keywords }) =>
    terms.every((term) => names[0].includes(term) || names[1].includes(term) || keywords.includes(term)),
  );
  // 中英文的同名页面都排在前面，避免输入「导出」时优先选中「开始导出」。
  const rank = ({ names }: Feature) => names.includes(search) ? 0 : names.some((name) => name.includes(search)) ? 1 : 2;
  return matches.sort((a, b) => rank(a) - rank(b));
}
