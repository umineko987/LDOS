import { m } from "#lib/paraglide/messages.js";

export const guides = {
  home: [m.guide_home, m.guide_home_body, "home 主页 首页"],
  new_dataset: [m.guide_new_dataset, m.guide_new_dataset_body, "new dataset 新建 创建"],
  overview: [m.guide_overview, m.guide_overview_body, "funnel pipeline 漏斗 排除"],
  brief: [m.guide_brief, m.guide_brief_body, "brief goal 目标 简报"],
  collect: [m.guide_collect, m.guide_collect_body, "collect import 导入 添加"],
  online: [m.guide_online, m.guide_online_body, "online search 搜索 补采 补图"],
  subscriptions: [m.guide_subscriptions, m.guide_subscriptions_body, "subscription 订阅"],
  clean: [m.guide_clean, m.guide_clean_body, "clean filter 清洗"],
  references: [m.guide_references, m.guide_references_body, "reference 参考图"],
  dedup: [m.guide_dedup, m.guide_dedup_body, "duplicate similar 去重 重复"],
  tag: [m.guide_tag, m.guide_tag_body, "tag 标注 打标"],
  thresholds: [m.guide_thresholds, m.guide_thresholds_body, "threshold slider 阈值 滑块"],
  audit: [m.audit_open, m.audit_intro, "AI tag audit 解耦分析 语义审计"],
  rewrite: [m.rewrite_open, m.rewrite_intro, "AI rewrite 批量改写"],
  studio: [m.guide_studio, m.guide_studio_body, "tag studio 标签 工作室"],
  prose: [m.guide_prose, m.guide_prose_body, "description caption prose 描述 自然语言"],
  atlas: [m.guide_atlas, m.guide_atlas_body, "atlas map 图谱"],
  export: [m.guide_export, m.guide_export_body, "export preflight 导出 预检"],
  blacklist: [m.guide_blacklist, m.guide_blacklist_body, "blacklist block list 黑名单 过滤词"],
  history: [m.guide_history, m.guide_history_body, "history 导出记录 续传"],
  jobs: [m.guide_jobs, m.guide_jobs_body, "job task 任务"],
  library: [m.guide_library, m.guide_library_body, "library 图库"],
  trash: [m.guide_trash, m.guide_trash_body, "trash 回收站"],
  models: [m.guide_models, m.guide_models_body, "settings models 设置 模型"],
  network: [m.guide_network, m.guide_network_body, "settings network proxy 设置 网络 代理"],
  diagnostics: [m.guide_diagnostics, m.guide_diagnostics_body, "settings diagnostics 设置 诊断"],
  preferences: [m.guide_preferences, m.guide_preferences_body, "settings preferences 设置 偏好"],
  ai: [m.ai_services, m.ai_workbench_settings_intro, "settings ai chatgpt api 设置 文本 图像精修"],
  writeback: [m.guide_writeback, m.guide_writeback_body, "write back original 写回 原盘 原图"],
} as const;
export type Destination = keyof typeof guides;
export function isDestination(v: unknown): v is Destination {
  return typeof v === "string" && Object.hasOwn(guides, v);
}

export function searchGuides(query: string, dataset: boolean): Destination[] {
  const terms = query.trim().toLowerCase().split(/\s+/);
  if (!terms[0])
    return dataset
      ? ["studio", "prose", "thresholds", "blacklist", "writeback", "online"]
      : ["new_dataset", "library", "jobs", "models", "preferences", "network"];
  return (Object.keys(guides) as Destination[]).filter((key) => {
    if (!dataset && needsDataset(key)) return false;
    const [label, , keywords] = guides[key];
    const haystack = (label() + " " + keywords).toLowerCase();
    return terms.every((term) => haystack.includes(term));
  });
}

const global: Partial<Record<Destination, string>> = {
  home: "/",
  new_dataset: "/",
  jobs: "/jobs",
  library: "/library",
  trash: "/library/trash",
  models: "/settings/models",
  network: "/settings/network",
  diagnostics: "/settings/diagnostics",
  preferences: "/settings/preferences",
  ai: "/settings/ai",
};
const sections: Partial<Record<Destination, string>> = {
  brief: "collect",
  overview: "collect",
  online: "collect/online",
  subscriptions: "collect/subscriptions",
  references: "clean",
  thresholds: "tag",
  writeback: "tag",
  studio: "tag",
  audit: "tag",
  rewrite: "tag",
  prose: "tag",
  history: "export",
  blacklist: "export",
};
export const controls: Partial<Record<Destination, string>> = {
  new_dataset: "dataset-create",
  brief: "dataset-brief",
  overview: "dataset-header",
  references: "clean-options",
  thresholds: "tag-thresholds",
  writeback: "tag-sync-gallery",
  history: "export-history",
  blacklist: "export-blacklist",
};
export function guideRoute(to: Destination, d?: string) {
  const fixed = global[to];
  if (fixed) return "#" + fixed;
  if (!d) return "#/";
  return "#/datasets/" + encodeURIComponent(d) + "/" + (sections[to] ?? to);
}
export function needsDataset(to: Destination) {
  return !global[to];
}
