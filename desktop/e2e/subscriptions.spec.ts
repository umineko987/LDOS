import type { components } from "../src/lib/api/schema";
import { mockApi } from "./fixtures/api";
import { FakeDatasets, PIXEL_PNG } from "./fixtures/datasets";
import { expect, test } from "./fixtures/test";

type Schemas = components["schemas"];

function makeSubscription(overrides: Partial<Schemas["SubscriptionView"]> = {}): Schemas["SubscriptionView"] {
  return {
    id: "sub-dan-1",
    dataset_id: "ds1",
    canonical_key: "danbooru:search:frieren",
    site: "danbooru",
    kind: "search",
    label: "frieren",
    badge: "tag",
    source: {
      id: "danbooru:search:frieren",
      site: "danbooru",
      kind: "search",
      label: "frieren",
      query: "frieren",
      unit_kind: "post",
      default_mode: "top_n",
      default_top_n: 50,
    },
    entity_tag: "frieren",
    enabled: true,
    baseline_state: "ready",
    last_check_status: "ok",
    last_checked_at: 1_760_000_000,
    last_success_at: 1_760_000_000,
    last_error_code: "",
    last_error_message: "",
    has_resume_cursor: false,
    check_limit: 200,
    pending_count: 2,
    queued_count: 0,
    collected_count: 0,
    ignored_count: 0,
    created_at: 1_759_990_000,
    updated_at: 1_760_000_000,
    ...overrides,
  };
}

function makeInboxItem(overrides: Partial<Schemas["SubscriptionInboxItem"]> = {}): Schemas["SubscriptionInboxItem"] {
  const id = overrides.id ?? "item-1";
  return {
    id,
    dataset_id: "ds1",
    subscription_id: "sub-dan-1",
    subscription_label: "frieren",
    site: "danbooru",
    kind: "search",
    work_id: "9001",
    canonical_url: "https://danbooru.donmai.us/posts/9001",
    title: "Frieren Winter Portrait",
    author: "artist_a",
    preview_url: `/api/v1/collect/media/fake.${id}`,
    width: 1200,
    height: 1600,
    file_ext: "png",
    file_size: 420_000,
    rating: "g",
    score: 88,
    media_count: 1,
    downloadable: true,
    unavailable_reason: "",
    source_url: "https://danbooru.donmai.us/posts/9001",
    tags: {},
    published_at: 1_760_000_000,
    status: "pending",
    local_state: "none",
    local_asset_id: null,
    crawl_batch_id: null,
    reused_asset_id: null,
    discovered_at: 1_760_000_000,
    decided_at: null,
    updated_at: 1_760_000_000,
    ...overrides,
  };
}

test("采集页订阅条、待审箱多选采入/忽略撤销/编辑/检查记录与移除确认", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "订阅测试集", kind: "character", members: 6 });
  await backend.install(page);

  await page.route("**/api/v1/collect/media/**", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "image/png",
      headers: { "Cross-Origin-Resource-Policy": "cross-origin" },
      body: PIXEL_PNG,
    });
  });

  let subs: Schemas["SubscriptionView"][] = [
    makeSubscription({ id: "sub-dan-1", dataset_id: dsId, label: "frieren", pending_count: 2 }),
    makeSubscription({
      id: "sub-pix-1",
      dataset_id: dsId,
      canonical_key: "pixiv:timeline:42",
      site: "pixiv",
      kind: "timeline",
      label: "画师 42",
      badge: "artist",
      source: {
        id: "pixiv:timeline:42",
        site: "pixiv",
        kind: "timeline",
        label: "画师 42",
        url: "https://www.pixiv.net/users/42/artworks",
        unit_kind: "work",
        default_mode: "top_n",
        default_top_n: 50,
      },
      last_check_status: "partial",
      last_error_message: "上游限流，保留断点",
      has_resume_cursor: true,
      pending_count: 1,
    }),
    makeSubscription({
      id: "sub-x-1",
      dataset_id: dsId,
      canonical_key: "twitter:timeline:artist_x",
      site: "twitter",
      kind: "timeline",
      label: "@artist_x",
      badge: "account",
      source: {
        id: "twitter:timeline:artist_x",
        site: "twitter",
        kind: "timeline",
        label: "@artist_x",
        url: "https://x.com/artist_x/media",
        unit_kind: "work",
        default_mode: "top_n",
        default_top_n: 50,
      },
      last_check_status: "auth_required",
      pending_count: 0,
    }),
  ];

  let inbox: Schemas["SubscriptionInboxItem"][] = [
    makeInboxItem({
      id: "item-1",
      dataset_id: dsId,
      subscription_id: "sub-dan-1",
      work_id: "9001",
      title: "Frieren New #1",
      local_state: "none",
    }),
    makeInboxItem({
      id: "item-2",
      dataset_id: dsId,
      subscription_id: "sub-dan-1",
      work_id: "9002",
      title: "Frieren Library Reuse #2",
      local_state: "in_library",
      local_asset_id: "asset-lib-2",
    }),
    makeInboxItem({
      id: "item-3",
      dataset_id: dsId,
      subscription_id: "sub-pix-1",
      subscription_label: "画师 42",
      site: "exhentai",
      kind: "eh_gallery",
      work_id: "55001",
      canonical_url: "https://exhentai.org/g/55001/abcdef1234/",
      title: "EH Gallery Pack",
      media_count: 24,
      local_state: "none",
    }),
  ];

  let activeJobId: string | null = null;
  let lastCollectKey: string | null = null;
  const checkCalls: Schemas["SubscriptionCheckRequest"][] = [];

  const countsOf = (): Schemas["SubscriptionInboxCounts"] => ({
    pending: inbox.filter((i) => i.status === "pending").length,
    queued: inbox.filter((i) => i.status === "queued").length,
    collected: inbox.filter((i) => i.status === "collected").length,
    ignored: inbox.filter((i) => i.status === "ignored").length,
  });

  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/subscriptions", () => ({
    body: {
      items: subs.map((s) => ({
        ...s,
        pending_count: inbox.filter((i) => i.subscription_id === s.id && i.status === "pending").length,
      })),
      summary: {
        total: subs.length,
        enabled: subs.filter((s) => s.enabled).length,
        pending_items: countsOf().pending,
        queued_items: countsOf().queued,
        active_job_id: activeJobId,
      },
    },
  }));

  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/subscriptions/inbox", (req) => {
    const params = new URL(req.url()).searchParams;
    const st = params.get("status") ?? "pending";
    const subId = params.get("subscription_id");
    const filtered = inbox.filter((item) => item.status === st && (!subId || item.subscription_id === subId));
    return {
      body: {
        items: filtered,
        next_cursor: "",
        total: filtered.length,
        counts: countsOf(),
      },
    };
  });

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/subscriptions/check", (req) => {
    const body = req.postDataJSON() as Schemas["SubscriptionCheckRequest"];
    checkCalls.push(body);
    activeJobId = "subchk:99";
    return { status: 202, body: { job_id: activeJobId, subscription_ids: body.subscription_ids ?? subs.map((s) => s.id) } };
  });

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/subscriptions/check/cancel", () => {
    activeJobId = null;
    return { body: { cancelled: true, job_id: "subchk:99" } };
  });

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/subscriptions/inbox/decision", (req) => {
    const body = req.postDataJSON() as Schemas["SubscriptionInboxDecisionRequest"];
    const nextStatus = body.action === "ignore" ? "ignored" : "pending";
    const changed: string[] = [];
    inbox = inbox.map((item) => {
      if (body.item_ids.includes(item.id)) {
        changed.push(item.id);
        return { ...item, status: nextStatus };
      }
      return item;
    });
    return { body: { changed_count: changed.length, item_ids: changed } };
  });

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/subscriptions/inbox/collect", (req) => {
    lastCollectKey = req.headers()["idempotency-key"] ?? null;
    const body = req.postDataJSON() as Schemas["SubscriptionInboxCollectRequest"];
    let queued = 0;
    let reused = 0;
    inbox = inbox.map((item) => {
      if (!body.item_ids.includes(item.id)) return item;
      if (item.local_state === "in_library") {
        reused += 1;
        return { ...item, status: "collected", reused_asset_id: item.local_asset_id };
      }
      queued += 1;
      return { ...item, status: "queued", crawl_batch_id: "batch-sub-1" };
    });
    return {
      body: {
        batch_id: queued > 0 ? "batch-sub-1" : null,
        queued_count: queued,
        reused_count: reused,
        skipped_count: 0,
        item_ids: body.item_ids,
      },
    };
  });

  await mockApi(page, "patch", "/api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}", (req) => {
    const body = req.postDataJSON() as Schemas["SubscriptionPatchRequest"];
    const subId = new URL(req.url()).pathname.split("/").pop()!;
    let updated!: Schemas["SubscriptionView"];
    subs = subs.map((s) => {
      if (s.id !== subId) return s;
      updated = {
        ...s,
        label: body.label ?? s.label,
        enabled: body.enabled ?? s.enabled,
        check_limit: body.check_limit ?? s.check_limit,
        source: body.source ?? s.source,
        baseline_state: body.source ? "needs_rebaseline" : s.baseline_state,
      };
      return updated;
    });
    return { body: updated };
  });

  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}/runs", () => ({
    body: {
      items: [
        {
          id: "run-1",
          dataset_id: dsId,
          subscription_id: "sub-dan-1",
          trigger: "manual",
          status: "ok" as const,
          scanned_count: 24,
          new_pending_count: 2,
          already_in_dataset: 5,
          already_known_count: 17,
          error_code: "",
          error_message: "",
          started_at: 1_760_000_000,
          finished_at: 1_760_000_008,
        },
      ],
    },
  }));

  await mockApi(page, "delete", "/api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}", (req) => {
    const subId = new URL(req.url()).pathname.split("/").pop()!;
    subs = subs.filter((s) => s.id !== subId);
    return { status: 204 };
  });

  // 1. 采集主页展示紧凑订阅条
  await page.goto(`#/datasets/${dsId}/collect`);
  const strip = page.getByTestId("subscription-strip");
  await expect(strip).toBeVisible();
  await expect(strip.locator('[data-subscription-pill="sub-dan-1"]')).toContainText("frieren");
  await expect(strip.getByTestId("subs-strip-inbox")).toContainText("3");

  // 点击进入待审箱工作区
  await strip.getByTestId("subs-strip-inbox").click();
  await expect(page).toHaveURL(`#/datasets/${dsId}/collect/subscriptions`);
  await expect(page.getByTestId("subscriptions-page")).toBeVisible();

  // 左侧栏应展示 partial 续查按钮与 auth_required 去授权链接
  await expect(page.getByTestId("subs-row-resume-sub-pix-1")).toBeVisible();
  await expect(page.getByTestId("subs-row-auth-sub-x-1")).toHaveAttribute("href", "#/settings/network");

  // 续查触发 resume 模式
  await page.getByTestId("subs-row-resume-sub-pix-1").click();
  expect(checkCalls.at(-1)).toEqual({ subscription_ids: ["sub-pix-1"], mode: "resume" });
  await expect(page.getByTestId("subs-cancel-check")).toBeVisible();
  await page.getByTestId("subs-cancel-check").click();
  await expect(page.getByTestId("subs-check-all")).toBeVisible();

  // 卡片展示图库秒复用标记与 EH 选页链接
  await expect(page.locator('[data-inbox-card="item-2"]').getByTestId("inbox-badge-in-library")).toBeVisible();
  await expect(page.getByTestId("inbox-eh-pick-pages-item-3")).toHaveAttribute(
    "href",
    new RegExp(`#/datasets/${dsId}/collect/online\\?q=https`),
  );

  // 选中 item-1 和 item-2，检查摘要并执行采入（带 Idempotency-Key）
  await page.locator('[data-inbox-card="item-1"] button').first().click();
  await page.locator('[data-inbox-card="item-2"] button').first().click();
  await expect(page.getByTestId("subs-selection-summary")).toContainText("2");
  await page.getByTestId("subs-collect-btn").click();
  expect(lastCollectKey).toBeTruthy();

  // 剩余 item-3：执行忽略，再按 Z 撤销
  await page.locator('[data-inbox-card="item-3"] button').first().click();
  await page.getByTestId("subs-ignore-btn").click();
  await expect(page.getByTestId("subs-inbox-empty")).toBeVisible();
  await page.keyboard.press("z");
  await expect(page.locator('[data-inbox-card="item-3"]')).toBeVisible();

  // 打开编辑弹窗并修改名称
  await page.getByTestId("subs-row-menu-sub-dan-1").click();
  await page.getByRole("menuitem", { name: "编辑订阅" }).click();
  await expect(page.getByTestId("subs-edit-dialog")).toBeVisible();
  await page.getByTestId("subs-edit-label-input").fill("frieren_renamed");
  await page.getByTestId("subs-edit-save").click();
  await expect(page.locator('[data-subscription-row="sub-dan-1"]')).toContainText("frieren_renamed");

  // 查看检查记录
  await page.getByTestId("subs-row-menu-sub-dan-1").click();
  await page.getByRole("menuitem", { name: "检查记录" }).click();
  await expect(page.getByTestId("subs-runs-dialog")).toBeVisible();
  await expect(page.getByTestId("subs-runs-dialog")).toContainText("扫描 24");
  await page.keyboard.press("Escape");

  // 移除订阅确认弹窗（明示不动本地文件）
  await page.getByTestId("subs-row-menu-sub-x-1").click();
  await page.getByRole("menuitem", { name: "移除订阅" }).click();
  await expect(page.getByTestId("subs-remove-dialog")).toContainText("不会被删除");
  await page.getByTestId("subs-remove-confirm").click();
  await expect(page.locator('[data-subscription-row="sub-x-1"]')).toHaveCount(0);

  // Esc 返回采集页
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(`#/datasets/${dsId}/collect`);
});

test("在线采集工作台支持单源订阅、EH 搜索订阅与下单联动静默建基线", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "在线订阅联动", kind: "character" });
  await backend.install(page);

  await page.route("**/api/v1/auth**", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        items: [{ site: "danbooru", label: "Danbooru", method: "anonymous", state: "ready", authorized: true, summary: "OK", cookie_count: 0, updated_at: null, actions: {} }],
        browser_profile: { exists: false, size_bytes: 0, resettable: false },
        authorization_proxy: { configured: false, mode: "direct", summary: "" },
        managed: true,
        secrets_exposed: false,
        response_profile: "vault",
      }),
    });
  });

  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 4 });
  await page.route("**/api/v1/collect/media/**", async (route) => {
    await route.fulfill({ status: 200, contentType: "image/png", body: PIXEL_PNG });
  });

  const createdPayloads: Schemas["SubscriptionBatchCreateRequest"][] = [];
  let subscribedItems: Schemas["SubscriptionView"][] = [];

  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/subscriptions", () => ({
    body: {
      items: subscribedItems,
      summary: { total: subscribedItems.length, enabled: subscribedItems.length, pending_items: 0, queued_items: 0, active_job_id: null },
    },
  }));

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/subscriptions", (req) => {
    const body = req.postDataJSON() as Schemas["SubscriptionBatchCreateRequest"];
    createdPayloads.push(body);
    const created = body.sources.map((src, idx) =>
      makeSubscription({
        id: `sub-new-${subscribedItems.length + idx + 1}`,
        dataset_id: dsId,
        site: src.source.site,
        kind: src.source.kind,
        label: src.label || src.source.label,
        source: src.source,
        pending_count: 0,
      }),
    );
    subscribedItems = [...subscribedItems, ...created];
    return { status: 201, body: { created, skipped_keys: [] } };
  });

  const danSource: Schemas["CollectSourceSpec"] = {
    id: "danbooru:search:frieren",
    site: "danbooru",
    kind: "search",
    label: "frieren",
    query: "frieren",
    unit_kind: "post",
    default_mode: "top_n",
    default_top_n: 50,
    auto_enable: true,
  };
  const singleSource: Schemas["CollectSourceSpec"] = {
    id: "danbooru:single:999",
    site: "danbooru",
    kind: "single_work",
    label: "Post #999",
    reference: "999",
    unit_kind: "post",
    default_mode: "all",
  };

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const body = req.postDataJSON() as Schemas["CollectResolveRequest"];
    if (body.sites?.includes("exhentai")) {
      return {
        body: {
          resolved_mode: "search",
          sources: [],
          site_statuses: [{ site: "exhentai", authorized: true, state: "ready", summary: "OK" }],
          warnings: [],
        },
      };
    }
    return {
      body: {
        resolved_mode: "search",
        sources: [danSource, singleSource],
        site_statuses: [{ site: "danbooru", authorized: true, state: "ready", summary: "OK" }],
        warnings: [],
      },
    };
  });

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", () => ({
    body: {
      source: danSource,
      items: [
        {
          id: "8801",
          title: "Post 8801",
          author: "artist",
          preview_url: "/api/v1/collect/media/fake.8801",
          width: 800,
          height: 1000,
          file_ext: "png",
          media_count: 1,
          url: "https://danbooru.donmai.us/posts/8801",
          downloadable: true,
          local_state: "none",
        },
        {
          id: "8800",
          title: "Post 8800",
          author: "artist",
          preview_url: "/api/v1/collect/media/fake.8800",
          width: 800,
          height: 1000,
          file_ext: "png",
          media_count: 1,
          url: "https://danbooru.donmai.us/posts/8800",
          downloadable: true,
          local_state: "none",
        },
      ],
      next_cursor: "",
      total: 2,
      warnings: [],
    },
  }));

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/count", { total: 2 });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/submit", () => ({
    body: { batch_id: "b-1", queued_sources: 1, queued_count: 1, reused_count: 0, skipped_count: 0 },
  }));

  await page.goto(`#/datasets/${dsId}/collect/online`);
  await page.getByTestId("collect-omnibox").fill("frieren");
  await page.locator('[data-collect-site="exhentai"]').click();
  await page.getByTestId("collect-resolve-btn").click();

  // 可订阅源有订阅按钮；single_work 隐藏订阅按钮
  await expect(page.getByTestId("collect-source-subscribe-danbooru:search:frieren")).toBeVisible();
  await expect(page.getByTestId("collect-source-subscribe-danbooru:single:999")).toHaveCount(0);

  // EH 关键词搜索可直接订阅为 eh_search
  await expect(page.getByTestId("collect-subscribe-eh-search")).toBeVisible();
  await page.getByTestId("collect-subscribe-eh-search").click();
  await expect(page.getByTestId("collect-subscribed-eh-search")).toBeVisible();
  expect(createdPayloads[0]!.sources[0]!.source.kind).toBe("eh_search");

  // 勾选「同时订阅所选图源」后提交，携带已加载的 seed_head_ids 走 from_head 静默建基线
  await page.getByTestId("collect-subscribe-on-submit").click();
  await page.getByTestId("collect-submit-btn").click();

  await expect(page).toHaveURL(`#/datasets/${dsId}/collect`);
  expect(createdPayloads).toHaveLength(2);
  expect(createdPayloads[1]!.sources[0]!.init_baseline).toBe("from_head");
  expect(createdPayloads[1]!.sources[0]!.seed_head_ids).toEqual(["8801", "8800"]);
});
