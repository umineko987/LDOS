import { describe, expect, it } from "vitest";

import signatures from "../../../../backend/internal/subscriptions/testdata/signatures.json";

import {
  buildEhSearchSource,
  buildSubscriptionSeeds,
  createInboxCollectTracker,
  ehPickPagesHref,
  findMatchingSubscription,
  groupSubscriptionsBySite,
  isClosedDanbooruIdQuery,
  isSubscribableSource,
  latestCheckedAt,
  normalizeSourceSignature,
  overdueSubscriptionCount,
  subscriptionStatusKind,
  subscriptionStatusTone,
  summarizeInboxSelection,
} from "./subscriptions.ts";

describe("isSubscribableSource", () => {
  it("允许五站可更新来源并拒绝单作品、单画廊与封闭 ID 查询", () => {
    expect(isSubscribableSource({ site: "danbooru", kind: "search", query: "frieren solo" })).toBe(true);
    expect(isSubscribableSource({ site: "danbooru", kind: "pool", reference: "123" })).toBe(true);
    expect(isSubscribableSource({ site: "danbooru", kind: "favorite_group", reference: "456" })).toBe(true);
    expect(isSubscribableSource({ site: "danbooru", kind: "favorites", reference: "alice" })).toBe(true);
    expect(isSubscribableSource({ site: "pixiv", kind: "timeline", url: "https://www.pixiv.net/users/42/artworks" })).toBe(true);
    expect(isSubscribableSource({ site: "pixiv", kind: "search", query: "フリーレン" })).toBe(true);
    expect(isSubscribableSource({ site: "twitter", kind: "timeline", url: "https://x.com/artist_x/media" })).toBe(true);
    expect(isSubscribableSource({ site: "pawchive", kind: "timeline", url: "https://pawchive.pw/patreon/user/1" })).toBe(true);
    expect(isSubscribableSource({ site: "pawchive", kind: "search", query: "frieren" })).toBe(true);
    expect(isSubscribableSource({ site: "exhentai", kind: "eh_search", query: "artist:foo" })).toBe(true);

    // 不可订阅
    expect(isSubscribableSource({ site: "danbooru", kind: "single_work", reference: "99" })).toBe(false);
    expect(isSubscribableSource({ site: "pixiv", kind: "single_work", url: "https://www.pixiv.net/artworks/99" })).toBe(false);
    expect(isSubscribableSource({ site: "exhentai", kind: "eh_gallery", url: "https://exhentai.org/g/1/abc/" })).toBe(false);
    expect(isSubscribableSource({ site: "danbooru", kind: "search", query: "id:100,200,300" })).toBe(false);
    expect(isSubscribableSource({ site: "danbooru", kind: "search", query: "id:100..200" })).toBe(false);
    expect(isSubscribableSource({ site: "danbooru", kind: "search", query: "   " })).toBe(false);
    expect(isSubscribableSource({ site: "danbooru", kind: "unknown", query: "x" })).toBe(false);
    expect(isSubscribableSource({ site: "pixiv", kind: "unknown", query: "x" })).toBe(false);
    expect(isSubscribableSource({ site: "", kind: "search", query: "x" })).toBe(false);
    expect(isSubscribableSource({ site: "unknown", kind: "timeline", url: "https://example.com" })).toBe(false);
  });

  it("识别封闭 Danbooru ID 查询", () => {
    expect(isClosedDanbooruIdQuery("id:12345")).toBe(true);
    expect(isClosedDanbooruIdQuery("id:1,2,3")).toBe(true);
    expect(isClosedDanbooruIdQuery("id:10..20 rating:g")).toBe(true);
    expect(isClosedDanbooruIdQuery("frieren solo")).toBe(false);
    expect(isClosedDanbooruIdQuery("")).toBe(false);
  });
});

describe("normalizeSourceSignature & findMatchingSubscription", () => {
  it.each(signatures)("与后端使用同一订阅签名 $key", ({ source, key }) => {
    expect(isSubscribableSource(source)).toBe(Boolean(key));
    expect(normalizeSourceSignature(source)).toBe(key);
  });
  it("忽略 Danbooru 排序词与空格差异以准确匹配已订阅源", () => {
    const sig1 = normalizeSourceSignature({ site: "danbooru", kind: "search", query: "frieren order:score solo" });
    const sig2 = normalizeSourceSignature({ site: "danbooru", kind: "search", query: "solo   FRIEREN" });
    expect(sig1).toBe(sig2);

    expect(
      normalizeSourceSignature({ site: "twitter", kind: "timeline", url: "https://x.com/Artist_X/media?filter=photo" }),
    ).toBe(
      normalizeSourceSignature({ site: "twitter", kind: "timeline", url: "https://twitter.com/artist_x" }),
    );

    expect(
      normalizeSourceSignature({ site: "pixiv", kind: "timeline", url: "https://www.pixiv.net/users/42/artworks" }),
    ).toBe("pixiv:timeline:42");

    const eh = buildEhSearchSource("artist:miku");
    expect(eh.url).toMatch(/^https:\/\/e-hentai\.org\//);
    expect(normalizeSourceSignature(eh)).toBe("exhentai:eh_search:e-hentai.org:f_search=artist%3amiku");
    expect(normalizeSourceSignature(buildEhSearchSource("artist:miku", true))).toBe(
      "exhentai:eh_search:exhentai.org:f_search=artist%3amiku",
    );
    expect(normalizeSourceSignature({ site: "danbooru", kind: "pool", url: "https://danbooru.donmai.us/pools/77" })).toBe(
      "danbooru:pool:77",
    );
    expect(normalizeSourceSignature({ site: "danbooru", kind: "favorites", query: "ordfav:Alice" })).toBe(
      "danbooru:favorites:alice",
    );
    expect(normalizeSourceSignature({ site: "pixiv", kind: "search", url: "https://www.pixiv.net/tags/frieren/artworks" })).toBe(
      "pixiv:search:frieren",
    );
    expect(normalizeSourceSignature({ site: "pawchive", kind: "search", url: "https://pawchive.pw/posts?q=Miku" })).toBe(
      "pawchive:search:q=miku",
    );
    expect(normalizeSourceSignature({ site: "pawchive", kind: "timeline", url: "https://www.pawchive.pw/patreon/user/1/" })).toBe(
      "pawchive:timeline:patreon:1",
    );
    expect(normalizeSourceSignature({ site: "custom", kind: "feed", reference: "abc" })).toBe("");

    const matched = findMatchingSubscription(
      { site: "danbooru", kind: "search", query: "solo frieren order:favcount" },
      [
        {
          id: "sub-1",
          site: "danbooru",
          kind: "search",
          source: { site: "danbooru", kind: "search", query: "frieren solo" },
        },
      ],
    );
    expect(matched?.id).toBe("sub-1");
  });
});

describe("buildSubscriptionSeeds", () => {
  it("已加载时间线作品时走 from_head 并截断前 20 条", () => {
    const loaded = Array.from({ length: 30 }, (_, i) => ({ id: String(1000 - i) }));
    const seeds = buildSubscriptionSeeds({ site: "danbooru", kind: "search", query: "frieren" }, loaded);
    expect(seeds.init_baseline).toBe("from_head");
    expect(seeds.seed_head_ids).toHaveLength(20);
    expect(seeds.seed_head_ids?.[0]).toBe("1000");
  });

  it.each(["order:score", "order:favcount", "ORDER:rank", "order:id_asc"])(
    "显式排序 %s 不改变订阅身份，也不能用作按最新作品检查的基线",
    (order) => {
      const source = { site: "danbooru", kind: "search", query: "frieren rating:g" };
      const ranked = { ...source, query: "frieren  " + order + "\trating:g" };
      expect(normalizeSourceSignature(ranked)).toBe(normalizeSourceSignature(source));
      expect(buildSubscriptionSeeds(ranked, [{ id: "100" }])).toEqual({ init_baseline: "fetch_now" });
    },
  );

  it("未加载列表或图池未全量加载时走 fetch_now", () => {
    expect(buildSubscriptionSeeds({ site: "pixiv", kind: "timeline", url: "https://www.pixiv.net/users/1" }, [])).toEqual({
      init_baseline: "fetch_now",
    });
    expect(
      buildSubscriptionSeeds(
        { site: "danbooru", kind: "pool", reference: "10", total: 100 },
        [{ id: "1" }, { id: "2" }],
      ),
    ).toEqual({ init_baseline: "fetch_now" });
    expect(
      buildSubscriptionSeeds(
        { site: "danbooru", kind: "pool", reference: "10", total: 2 },
        [{ id: "1" }, { id: "2" }],
      ),
    ).toEqual({ init_baseline: "from_head", seed_member_ids: ["1", "2"] });
  });
});

describe("subscriptionStatusKind & grouping", () => {
  it("逐源计算满 7 天未检查的订阅，排除停用和未初始化的来源", () => {
    const now = 1_800_000_000;
    const due = { enabled: true, baseline_state: "ready", last_checked_at: now - 7 * 86400 };
    expect(overdueSubscriptionCount([
      due,
      { ...due, last_checked_at: due.last_checked_at + 1 },
      { ...due, last_checked_at: null },
      { ...due, enabled: false },
      { ...due, baseline_state: "needs_rebaseline" },
    ], now)).toBe(1);
  });
  it("按优先级推导状态和色阶", () => {
    const base = { enabled: true, baseline_state: "ready", last_check_status: "ok", has_resume_cursor: false };
    expect(subscriptionStatusKind(base)).toBe("ok");
    expect(subscriptionStatusTone("ok")).toBe("ok");
    expect(subscriptionStatusKind({ ...base, enabled: false })).toBe("disabled");
    expect(subscriptionStatusKind({ ...base, last_check_status: "auth_required" })).toBe("auth_required");
    expect(subscriptionStatusTone("auth_required")).toBe("danger");
    expect(subscriptionStatusKind({ ...base, has_resume_cursor: true })).toBe("partial");
    expect(subscriptionStatusKind({ ...base, last_check_status: "error", has_resume_cursor: true })).toBe("error");
    expect(subscriptionStatusTone("partial")).toBe("warn");
    expect(subscriptionStatusKind({ ...base, baseline_state: "needs_rebaseline", last_check_status: "never" })).toBe("needs_rebaseline");
    expect(subscriptionStatusKind({ ...base, baseline_state: "uninitialized", last_check_status: "never" })).toBe("uninitialized");
    expect(subscriptionStatusKind({ ...base, last_check_status: "rate_limited" })).toBe("rate_limited");
    expect(subscriptionStatusKind({ ...base, last_check_status: "error" })).toBe("error");
    expect(subscriptionStatusKind({ ...base, last_check_status: "never" })).toBe("never");
    expect(subscriptionStatusTone("disabled")).toBe("muted");
    expect(subscriptionStatusTone("error")).toBe("danger");
    expect(subscriptionStatusTone("rate_limited")).toBe("warn");
  });

  it("按标准站点顺序分组并取最近检查时间", () => {
    const groups = groupSubscriptionsBySite([
      { site: "zzz", id: "z1" },
      { site: "exhentai", id: "e1" },
      { site: "danbooru", id: "d1" },
      { site: "pixiv", id: "p1" },
      { site: "danbooru", id: "d2" },
    ]);
    expect(groups.map((g) => [g.site, g.items.length])).toEqual([
      ["danbooru", 2],
      ["pixiv", 1],
      ["exhentai", 1],
      ["zzz", 1],
    ]);
    expect(latestCheckedAt([{ last_checked_at: null }, { last_checked_at: 100 }, { last_checked_at: 250 }])).toBe(250);
    expect(latestCheckedAt([{ last_checked_at: null }])).toBeNull();
  });
});

describe("summarizeInboxSelection & createInboxCollectTracker", () => {
  it("准确区分下载项、图库秒复用项与不可采项", () => {
    const items = [
      { id: "1", downloadable: true, local_state: "none" },
      { id: "2", downloadable: true, local_state: "in_library" },
      { id: "3", downloadable: false, local_state: "none" },
      { id: "4", downloadable: true, local_state: "in_dataset" },
    ];
    const summary = summarizeInboxSelection(new Set(["1", "2", "3", "4"]), items);
    expect(summary).toEqual({
      total: 4,
      downloadableCount: 1,
      reuseCount: 1,
      unavailableCount: 2,
      actionableIds: ["1", "2"],
    });
  });

  it("相同选区复用同一 Idempotency-Key，选区变化后重签", () => {
    let seq = 0;
    const tracker = createInboxCollectTracker(() => `key-${++seq}`);
    const first = tracker.attemptFor(["b", "a"]);
    const second = tracker.attemptFor(["a", "b"]);
    expect(second.key).toBe(first.key);
    const third = tracker.attemptFor(["a", "b", "c"]);
    expect(third.key).not.toBe(first.key);
    tracker.reset();
    expect(tracker.attemptFor(["a", "b", "c"]).key).not.toBe(third.key);
  });

  it("构造 EH 画廊选页采集跳转路径", () => {
    expect(ehPickPagesHref("ds 1", "https://exhentai.org/g/123/abc/")).toBe(
      "#/datasets/ds%201/collect/online?q=https%3A%2F%2Fexhentai.org%2Fg%2F123%2Fabc%2F&site=exhentai",
    );
  });
});
