import { createIdempotencyKey } from "#lib/api/ids.ts";

export const SUBSCRIPTION_SITE_ORDER = ["danbooru", "pixiv", "twitter", "pawchive", "exhentai"] as const;

export interface SubscribableSourceLike {
  readonly site: string;
  readonly kind: string;
  readonly query?: string | null;
  readonly url?: string | null;
  readonly reference?: string | null;
  readonly total?: number | null;
}

export interface SubscriptionSourceLike {
  readonly id: string;
  readonly canonical_key?: string;
  readonly site: string;
  readonly kind: string;
  readonly source: SubscribableSourceLike;
}

export interface SubscriptionStatusLike {
  readonly enabled: boolean;
  readonly baseline_state: string;
  readonly last_check_status: string;
  readonly has_resume_cursor: boolean;
}

export type SubscriptionStatusKind =
  | "disabled"
  | "auth_required"
  | "rate_limited"
  | "partial"
  | "error"
  | "needs_rebaseline"
  | "uninitialized"
  | "ok"
  | "never";

export type SubscriptionStatusTone = "ok" | "warn" | "danger" | "muted";

export interface InboxItemSelectionLike {
  readonly id: string;
  readonly downloadable: boolean;
  readonly local_state: string;
}

export interface InboxSelectionSummary {
  readonly total: number;
  readonly downloadableCount: number;
  readonly reuseCount: number;
  readonly unavailableCount: number;
  readonly actionableIds: readonly string[];
}

export interface SubscriptionSeedSpec {
  readonly init_baseline: "from_head" | "fetch_now";
  readonly seed_head_ids?: readonly string[];
  readonly seed_member_ids?: readonly string[];
}

const CLOSED_DANBOORU_ID_RE = /^id:(?:\d+(?:,\d+)*|\d+\.\.\d+)$/i;
const DANBOORU_ORDER = /^order:/i;

/** 判断 Danbooru 查询是否限定为固定帖子 ID 清单/封闭区间（不会产生新更新）。 */
export function isClosedDanbooruIdQuery(query: string): boolean {
  const tokens = query.trim().split(/\s+/).filter(Boolean);
  if (tokens.length === 0) return false;
  return tokens.some((tok) => CLOSED_DANBOORU_ID_RE.test(tok));
}

/** 判断在线采集来源是否支持持久订阅（排除单作品、单画廊、固定 ID 清单）。 */
export function isSubscribableSource(source: SubscribableSourceLike): boolean {
  if (!source.site || !source.kind) return false;
  if (source.kind === "single_work" || source.kind === "eh_gallery") return false;

  const query = source.query?.trim() ?? "";
  const url = source.url?.trim() ?? "";
  const ref = source.reference?.trim() ?? "";

  switch (source.site) {
    case "danbooru":
      if (source.kind === "search") return query.length > 0 && !isClosedDanbooruIdQuery(query);
      if (source.kind === "pool" || source.kind === "favorite_group" || source.kind === "favorites") {
        return ref.length > 0 || query.length > 0 || url.length > 0;
      }
      return false;
    case "pixiv":
      if (source.kind === "timeline") return url.length > 0 || ref.length > 0;
      if (source.kind === "search") return query.length > 0 || url.length > 0;
      return false;
    case "twitter":
      return source.kind === "timeline" && (url.length > 0 || ref.length > 0);
    case "pawchive":
      return (source.kind === "timeline" || source.kind === "search") && (url.length > 0 || query.length > 0 || ref.length > 0);
    case "exhentai":
      return source.kind === "eh_search" && (query.length > 0 || url.length > 0);
    default:
      return false;
  }
}

function normalizeDanbooruSearch(raw: string): string {
  const tokens = raw
    .trim()
    .split(/\s+/)
    .map((t) => t.toLowerCase())
    .filter((t) => t.length > 0 && !DANBOORU_ORDER.test(t));
  return [...new Set(tokens)].sort().join(" ");
}

function normalizeUrlValue(raw: string): string {
  try {
    const parsed = new URL(raw);
    const host = parsed.hostname.toLowerCase().replace(/^www\./, "");
    const path = parsed.pathname.replace(/\/+$/, "");
    return `${host}${path}${parsed.search}`.toLowerCase();
  } catch {
    return raw.trim().toLowerCase().replace(/\/+$/, "");
  }
}

/** 构造前端侧来源匹配签名，用于在在线采集工作台识别「此来源已在当前数据集订阅」。 */
export function normalizeSourceSignature(source: SubscribableSourceLike): string {
  const site = source.site.trim().toLowerCase();
  const kind = source.kind.trim().toLowerCase();
  const query = source.query?.trim() ?? "";
  const url = source.url?.trim() ?? "";
  const ref = source.reference?.trim() ?? "";

  if (site === "danbooru") {
    if (kind === "search") return `danbooru:search:${normalizeDanbooruSearch(query)}`;
    if (kind === "pool" || kind === "favorite_group") {
      const id = ref || /\/(\d+)/.exec(url)?.[1] || query;
      return `danbooru:${kind}:${id.trim().toLowerCase()}`;
    }
    if (kind === "favorites") {
      const user = (ref || query.replace(/^ordfav:/i, "")).trim().toLowerCase();
      return `danbooru:favorites:${user}`;
    }
  }

  if (site === "pixiv") {
    if (kind === "timeline") {
      const uid = ref || /\/users\/(\d+)/.exec(url)?.[1] || normalizeUrlValue(url);
      return `pixiv:timeline:${uid.trim().toLowerCase()}`;
    }
    if (kind === "search") {
      const q = query || decodeURIComponent(/\/tags\/([^/?#]+)/.exec(url)?.[1] ?? "");
      return `pixiv:search:${q.trim().toLowerCase()}`;
    }
  }

  if (site === "twitter" && kind === "timeline") {
    let handle = ref.replace(/^@/, "");
    if (!handle && url) {
      const match = /(?:x\.com|twitter\.com)\/([A-Za-z0-9_]+)/i.exec(url);
      if (match) handle = match[1]!;
    }
    return `twitter:timeline:${(handle || normalizeUrlValue(url)).trim().toLowerCase()}`;
  }

  if (site === "exhentai" && kind === "eh_search") {
    let q = query;
    if (!q && url) {
      try {
        q = new URL(url).searchParams.get("f_search")?.trim() ?? "";
      } catch {
        q = "";
      }
    }
    return `exhentai:eh_search:${(q || normalizeUrlValue(url)).trim().toLowerCase()}`;
  }

  if (site === "pawchive") {
    if (kind === "search") {
      let q = query;
      if (!q && url) {
        try {
          q = new URL(url).searchParams.get("q")?.trim() ?? "";
        } catch {
          q = "";
        }
      }
      return `pawchive:search:${(q || normalizeUrlValue(url)).trim().toLowerCase()}`;
    }
    return `pawchive:${kind}:${(url ? normalizeUrlValue(url) : ref || query).trim().toLowerCase()}`;
  }

  return `${site}:${kind}:${(ref || query || normalizeUrlValue(url)).trim().toLowerCase()}`;
}

/** 在当前数据集的订阅列表中查找与某个在线采集源匹配的订阅。 */
export function findMatchingSubscription<T extends SubscriptionSourceLike>(
  source: SubscribableSourceLike,
  subscriptions: readonly T[],
): T | undefined {
  const sig = normalizeSourceSignature(source);
  return subscriptions.find((sub) => normalizeSourceSignature(sub.source) === sig);
}

/** 为 ExHentai / E-Hentai 关键词搜索构造可订阅的 `eh_search` 来源规格。 */
export function buildEhSearchSource(query: string, useExhentai = true) {
  const trimmed = query.trim();
  const origin = useExhentai ? "https://exhentai.org" : "https://e-hentai.org";
  return {
    id: `exhentai:eh_search:${trimmed.toLowerCase()}`,
    site: "exhentai" as const,
    kind: "eh_search" as const,
    label: trimmed,
    badge: "search",
    query: trimmed,
    url: `${origin}/?f_search=${encodeURIComponent(trimmed)}`,
    unit_kind: "work" as const,
    default_mode: "top_n" as const,
    default_top_n: 50,
  };
}

/**
 * 依据在线工作台已加载的预览页推导建基线参数：
 * - Danbooru 检查会剥离全部 order: 条件，显式排序的预览不能作为时间线头部；
 * - 时间线可以复用顶部 20 条 ID；
 * - 图池/收藏分组除非已完整加载全量成员，否则交给后端 `fetch_now` 取完整成员表与 `updated_at`。
 */
export function buildSubscriptionSeeds(
  source: SubscribableSourceLike,
  loadedItems: readonly { readonly id: string }[] = [],
  maxHeads = 20,
): SubscriptionSeedSpec {
  if (source.site === "danbooru" && source.kind === "search") {
    const query = source.query?.trim();
    if (!query || query.split(/\s+/).some((term) => DANBOORU_ORDER.test(term))) {
      return { init_baseline: "fetch_now" };
    }
  }
  const ids = loadedItems
    .map((item) => item.id.trim())
    .filter(Boolean);

  if (source.kind === "pool" || source.kind === "favorite_group") {
    if (source.total != null && source.total > 0 && ids.length >= source.total) {
      return {
        init_baseline: "from_head",
        seed_member_ids: ids,
      };
    }
    return { init_baseline: "fetch_now" };
  }

  if (ids.length > 0) {
    return {
      init_baseline: "from_head",
      seed_head_ids: ids.slice(0, maxHeads),
    };
  }
  return { init_baseline: "fetch_now" };
}

/** 推导订阅源的统一展示状态。 */
export function subscriptionStatusKind(sub: SubscriptionStatusLike): SubscriptionStatusKind {
  if (!sub.enabled) return "disabled";
  if (sub.last_check_status === "auth_required") return "auth_required";
  if (sub.last_check_status === "rate_limited") return "rate_limited";
  if (sub.last_check_status === "partial" || sub.has_resume_cursor) return "partial";
  if (sub.last_check_status === "error") return "error";
  if (sub.baseline_state === "needs_rebaseline") return "needs_rebaseline";
  if (sub.baseline_state === "uninitialized") return "uninitialized";
  if (sub.last_check_status === "ok") return "ok";
  return "never";
}

export function subscriptionStatusTone(kind: SubscriptionStatusKind): SubscriptionStatusTone {
  switch (kind) {
    case "ok":
      return "ok";
    case "partial":
    case "rate_limited":
    case "needs_rebaseline":
      return "warn";
    case "auth_required":
    case "error":
      return "danger";
    case "disabled":
    case "uninitialized":
    case "never":
      return "muted";
  }
}

export interface SubscriptionSiteGroup<T> {
  readonly site: string;
  readonly items: readonly T[];
}

/** 按固定站点顺序把订阅源分组，保持侧栏稳定顺序。 */
export function groupSubscriptionsBySite<T extends { readonly site: string }>(
  items: readonly T[],
): SubscriptionSiteGroup<T>[] {
  const map = new Map<string, T[]>();
  for (const item of items) {
    const list = map.get(item.site);
    if (list) list.push(item);
    else map.set(item.site, [item]);
  }
  const ordered: SubscriptionSiteGroup<T>[] = [];
  for (const site of SUBSCRIPTION_SITE_ORDER) {
    const group = map.get(site);
    if (group && group.length > 0) {
      ordered.push({ site, items: group });
      map.delete(site);
    }
  }
  for (const site of [...map.keys()].sort()) {
    ordered.push({ site, items: map.get(site)! });
  }
  return ordered;
}

/** 取一组订阅中最近一次检查时间戳（秒）。 */
export function latestCheckedAt(items: readonly { readonly last_checked_at?: number | null }[]): number | null {
  let latest: number | null = null;
  for (const item of items) {
    const ts = item.last_checked_at;
    if (typeof ts === "number" && Number.isFinite(ts) && ts > 0) {
      if (latest === null || ts > latest) latest = ts;
    }
  }
  return latest;
}

/** 统计待审箱选区中需下载 / 图库秒复用 / 不可采数量与实际可采入 ID 列表。 */
export function summarizeInboxSelection(
  selectedIds: ReadonlySet<string>,
  items: readonly InboxItemSelectionLike[],
): InboxSelectionSummary {
  let total = 0;
  let downloadableCount = 0;
  let reuseCount = 0;
  let unavailableCount = 0;
  const actionableIds: string[] = [];

  for (const item of items) {
    if (!selectedIds.has(item.id)) continue;
    total += 1;
    if (item.local_state === "in_library") {
      reuseCount += 1;
      actionableIds.push(item.id);
    } else if (item.local_state === "in_dataset" || !item.downloadable) {
      unavailableCount += 1;
    } else {
      downloadableCount += 1;
      actionableIds.push(item.id);
    }
  }

  return { total, downloadableCount, reuseCount, unavailableCount, actionableIds };
}

export interface InboxCollectAttempt {
  readonly item_ids: readonly string[];
  readonly key: string;
}

/** 为同一组待审选中项保持稳定的 Idempotency-Key，避免重试产生重复批次。 */
export function createInboxCollectTracker(
  mint: () => string = () => createIdempotencyKey("sub-collect"),
) {
  let lastSignature: string | null = null;
  let attempt: InboxCollectAttempt | null = null;

  return {
    attemptFor(itemIds: readonly string[]): InboxCollectAttempt {
      const unique = [...new Set(itemIds)];
      const signature = [...unique].sort().join("\0");
      if (signature !== lastSignature || !attempt) {
        lastSignature = signature;
        attempt = { item_ids: unique, key: mint() };
      }
      return attempt;
    },
    reset(): void {
      lastSignature = null;
      attempt = null;
    },
  };
}

/** 构造 EH 画廊「选页采集」跳转链接（回到在线采集工作台并预填画廊 URL）。 */
export function ehPickPagesHref(datasetId: string, canonicalUrl: string): string {
  const params = new URLSearchParams({ q: canonicalUrl, site: "exhentai" });
  return `#/datasets/${encodeURIComponent(datasetId)}/collect/online?${params.toString()}`;
}
