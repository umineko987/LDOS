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

const DANBOORU_ORDER = /^order:/i;
const EH_FILTERS = ["f_cats", "advsearch", "f_srdd", "f_spf", "f_spt", "f_sh", "f_sto", "f_sfl", "f_sfu", "f_sft"];

/** Fixed posts or sorting without a search condition cannot produce a live feed. */
export function isClosedDanbooruIdQuery(query: string): boolean {
  const tokens = query.trim().split(/\s+/).filter(Boolean);
  return tokens.length > 0 && (tokens.every((t) => DANBOORU_ORDER.test(t)) || tokens.some((t) =>
    /^md5:/i.test(t) || /^id:\d+\.\.\d+$/i.test(t) || (/^id:/i.test(t) && !/^id:[<>]/i.test(t) && !t.includes("..")),
  ));
}

export function isSubscribableSource(source: SubscribableSourceLike): boolean {
  return normalizeSourceSignature(source) !== "";
}

function parseUrl(raw: string): URL | undefined {
  try {
    return new URL(raw);
  } catch {
    return undefined;
  }
}

// Match url.Values.Encode followed by strings.ToLower in NormalizeSource.
function encodedKey(params: URLSearchParams): string {
  params.sort();
  return params.toString().replaceAll("*", "%2A").replaceAll("%7E", "~").toLowerCase();
}

/** Mirror the server's canonical_key for collected sources. Empty denotes an unsupported feed. */
export function normalizeSourceSignature(source: SubscribableSourceLike): string {
  const site = source.site.trim().toLowerCase();
  const kind = source.kind.trim().toLowerCase();
  const query = source.query?.trim() ?? "";
  const raw = source.url?.trim() ?? "";
  const ref = source.reference?.trim() ?? "";
  const url = raw ? parseUrl(raw) : undefined;
  const params = url?.searchParams;

  if (site === "danbooru") {
    if (kind === "search") {
      const tags = query || params?.get("tags")?.trim();
      if (!tags || isClosedDanbooruIdQuery(tags)) return "";
      const terms = tags.toLowerCase().split(/\s+/).filter((t) => !DANBOORU_ORDER.test(t));
      return `danbooru:search:${[...new Set(terms)].sort().join(" ")}`;
    }
    if (kind === "pool" || kind === "favorite_group") {
      const id = /(?:^|\/)([1-9]\d{0,19})\/?$/.exec(parseUrl(ref)?.pathname || ref || url?.pathname || "")?.[1];
      return id ? `danbooru:${kind}:${id}` : "";
    }
    if (kind === "favorites") {
      const target = parseUrl(ref) ?? url;
      const uid = target?.searchParams.get("user_id") || /\/users\/(\d+)\/favorites/.exec(target?.pathname ?? "")?.[1];
      if (uid) return `danbooru:favorites:uid:${uid}`;
      const name = (ref && !parseUrl(ref) ? ref : target?.searchParams.get("tags") || query).replace(/^ordfav:/i, "");
      return `danbooru:favorites:${name.toLowerCase() || "self"}`;
    }
  }

  if (site === "pixiv") {
    if (kind === "timeline") {
      const uid = /\/users\/(\d+)/.exec(url?.pathname ?? "")?.[1];
      return uid ? `pixiv:timeline:${uid}` : "";
    }
    if (kind === "search") {
      const tag = /\/tags\/([^/]+)/.exec(url?.pathname ?? "")?.[1];
      const q = params?.get("word")?.trim() || query || (tag && new URLSearchParams("word=" + tag).get("word"));
      return q ? `pixiv:search:${q.toLowerCase()}` : "";
    }
  }

  if ((site === "twitter" || site === "x") && kind === "timeline") {
    const handle = /^@([A-Za-z0-9_]{1,15})$/.exec(raw)?.[1] || /^\/([A-Za-z0-9_]{1,15})(?:\/media)?\/?$/.exec(url?.pathname ?? "")?.[1];
    return handle ? `twitter:timeline:${handle.toLowerCase()}` : "";
  }

  if (site === "exhentai" && kind === "eh_search") {
    const host = url?.hostname === "g.e-hentai.org" || !raw ? "e-hentai.org" : url?.hostname;
    if ((host !== "e-hentai.org" && host !== "exhentai.org") || (url && url.pathname !== "/")) return "";
    const q = params?.get("f_search")?.trim() || query;
    if (!q) return "";
    const clean = new URLSearchParams({ f_search: q });
    for (const key of EH_FILTERS) {
      const value = params?.get(key)?.trim();
      if (value && new TextEncoder().encode(value).length <= 64 && !/\p{Cc}/u.test(value)) clean.set(key, value);
    }
    return `exhentai:eh_search:${host}:${encodedKey(clean)}`;
  }

  if (site === "pawchive") {
    if (kind === "search") {
      const q = raw ? params?.get("q")?.trim() : query;
      const tag = params?.get("tag")?.trim();
      if (!q && !tag) return "";
      const clean = new URLSearchParams();
      if (q) clean.set("q", q);
      if (tag) clean.set("tag", tag);
      return `pawchive:search:${encodedKey(clean)}`;
    }
    if (kind === "timeline") {
      const match = /^\/([\w-]+)\/user\/([^/]+)\/?$/.exec(url?.pathname ?? "");
      if (!match) return "";
      try {
        return `pawchive:timeline:${match[1]!.toLowerCase()}:${decodeURIComponent(match[2]!)}`;
      } catch {
        return "";
      }
    }
  }
  return "";
}

/** 在当前数据集的订阅列表中查找与某个在线采集源匹配的订阅。 */
export function findMatchingSubscription<T extends SubscriptionSourceLike>(
  source: SubscribableSourceLike,
  subscriptions: readonly T[],
): T | undefined {
  const sig = normalizeSourceSignature(source);
  if (!sig) return undefined;
  return subscriptions.find((sub) => (sub.canonical_key ?? normalizeSourceSignature(sub.source)) === sig);
}

/** 为 ExHentai / E-Hentai 关键词搜索构造可订阅的 `eh_search` 来源规格。 */
export function buildEhSearchSource(query: string, useExhentai = false) {
  const trimmed = query.trim();
  const origin = useExhentai ? "https://exhentai.org" : "https://e-hentai.org";
  const url = `${origin}/?f_search=${encodeURIComponent(trimmed)}`;
  return {
    id: normalizeSourceSignature({ site: "exhentai", kind: "eh_search", url }),
    site: "exhentai" as const,
    kind: "eh_search" as const,
    label: trimmed,
    badge: "search",
    query: trimmed,
    url,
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

export const SUBSCRIPTION_OVERDUE_DAYS = 7;

export function overdueSubscriptionCount(
  items: readonly { enabled: boolean; baseline_state: string; last_checked_at: number | null }[],
  now: number,
): number {
  const cutoff = now - SUBSCRIPTION_OVERDUE_DAYS * 86400;
  return items.filter((sub) => sub.enabled && sub.baseline_state === "ready" && sub.last_checked_at != null && sub.last_checked_at <= cutoff).length;
}

/** 推导订阅源的统一展示状态。 */
export function subscriptionStatusKind(sub: SubscriptionStatusLike): SubscriptionStatusKind {
  if (!sub.enabled) return "disabled";
  if (sub.last_check_status === "auth_required") return "auth_required";
  if (sub.last_check_status === "rate_limited") return "rate_limited";
  if (sub.last_check_status === "error") return "error";
  if (sub.last_check_status === "partial" || sub.has_resume_cursor) return "partial";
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
