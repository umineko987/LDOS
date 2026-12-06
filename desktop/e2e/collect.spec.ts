import type { components } from "../src/lib/api/schema";
import { mockApi } from "./fixtures/api";
import { FakeDatasets, PIXEL_PNG } from "./fixtures/datasets";
import { CRAWL_BATCH, CRAWL_TASKS, TASK_EVENTS, TASK_LOGS } from "./fixtures/jobs";
import { VAULT } from "./fixtures/settings";
import { expect, test } from "./fixtures/test";

type Schemas = components["schemas"];

function makeItem(site: string, index: number, overrides: Partial<Schemas["CollectBrowseItem"]> = {}): Schemas["CollectBrowseItem"] {
  const id = `${site}-${index + 1}`;
  return {
    id,
    title: `${site.toUpperCase()} Work ${index + 1}`,
    author: "Artist",
    preview_url: `/api/v1/collect/media/fake.${id}`,
    width: 800,
    height: 1000,
    file_ext: "png",
    media_count: 1,
    url: `https://example.test/${site}/${id}`,
    downloadable: true,
    local_state: "none",
    ...overrides,
  };
}

test("直接链接跨源独立设范围、合并提交且保留状态", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "在线采集角色", kind: "character" });
  await backend.install(page);

  await page.route("**/api/v1/auth**", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        items: [
          { site: "danbooru", label: "Danbooru", method: "anonymous", state: "ready", authorized: true, summary: "OK", cookie_count: 0, updated_at: null, actions: {} },
          { site: "pixiv", label: "Pixiv", method: "oauth", state: "authorized", authorized: true, summary: "OK", cookie_count: 1, updated_at: null, actions: {} },
          { site: "exhentai", label: "ExHentai", method: "managed_browser", state: "authorized", authorized: true, summary: "OK", cookie_count: 2, updated_at: null, actions: {} },
        ],
        browser_profile: { exists: false, size_bytes: 0, resettable: false },
        authorization_proxy: { configured: false, mode: "direct", summary: "" },
        managed: true,
        secrets_exposed: false,
        response_profile: "vault",
      }),
    });
  });


  let previewLimit = 0;
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", () => ({ body: { limit: previewLimit } }));
  await page.route("**/api/v1/collect/media/**", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "image/png",
      headers: { "Cross-Origin-Resource-Policy": "cross-origin" },
      body: PIXEL_PNG,
    });
  });

  const danSource: Schemas["CollectSourceSpec"] = {
    id: "danbooru:pool:11",
    site: "danbooru",
    kind: "pool",
    label: "Pool #11",
    reference: "11",
    unit_kind: "post",
    default_mode: "top_n",
    default_top_n: 50,
  };
  const pixSource: Schemas["CollectSourceSpec"] = {
    id: "pixiv:timeline:42",
    site: "pixiv",
    kind: "timeline",
    label: "画师 42",
    url: "https://www.pixiv.net/users/42/artworks",
    unit_kind: "work",
    default_mode: "top_n",
    default_top_n: 50,
  };
  const ehSource: Schemas["CollectSourceSpec"] = {
    id: "exhentai:gallery:9",
    site: "exhentai",
    kind: "eh_gallery",
    label: "EH 画廊 #9",
    url: "https://exhentai.org/g/9/0123456789/",
    total: 45,
    unit_kind: "page",
    default_mode: "all",
  };

  let browseCalls = 0;
  let releaseFirstBrowse!: () => void;
  const firstBrowse = new Promise<void>((resolve) => (releaseFirstBrowse = resolve));
  let capturedSubmit: Schemas["CollectSubmitRequest"] | null = null;

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", async (req) => {
    const body = req.postDataJSON() as Schemas["CollectResolveRequest"];
    if (body.input.includes("@alice_x")) {
      return {
        body: {
          resolved_mode: "url",
          sources: [
            {
              id: "twitter:timeline:alice_x",
              site: "twitter",
              kind: "timeline",
              label: "@alice_x",
              url: "https://x.com/alice_x/media",
              unit_kind: "work",
              default_mode: "top_n",
              default_top_n: 50,
              auto_enable: true,
            },
          ],
          site_statuses: [{ site: "twitter", authorized: true, state: "ready", summary: "OK" }],
          warnings: [],
        },
      };
    }
    return {
      body: {
        resolved_mode: "url",
        sources: [danSource, pixSource, ehSource],
        site_statuses: ["danbooru", "pixiv", "exhentai"].map((site) => ({
          site,
          authorized: true,
          state: "ready",
          summary: "OK",
        })),
        warnings: [],
      },
    };
  });

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", async (req) => {
    browseCalls += 1;
    if (browseCalls === 1) await firstBrowse;
    const body = req.postDataJSON() as Schemas["CollectBrowseRequest"];
    if (body.source.site === "danbooru") {
      return {
        body: {
          source: body.source,
          items: Array.from({ length: 5 }, (_, i) => makeItem("dan", i)),
          next_cursor: "",
          total: 5,
          warnings: [],
        },
      };
    }
    if (body.source.site === "pixiv") {
      return {
        body: {
          source: body.source,
          items: Array.from({ length: 4 }, (_, i) => makeItem("pix", i)),
          next_cursor: "",
          warnings: [],
        },
      };
    }
    if (body.source.site === "exhentai") {
      return {
        body: {
          source: body.source,
          items: Array.from({ length: 3 }, (_, i) =>
            makeItem("eh", i, { id: String(i + 1), page: i + 1 }),
          ),
          next_cursor: "3",
          total: 45,
          warnings: [],
        },
      };
    }
    return {
      body: {
        source: body.source,
        items: [makeItem(body.source.site, 0)],
        next_cursor: "",
        warnings: [],
      },
    };
  });

  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/submit", async (req) => {
    capturedSubmit = req.postDataJSON() as Schemas["CollectSubmitRequest"];
    return {
      body: {
        batch_id: "batch-7",
        queued_sources: capturedSubmit.sources.length,
        queued_count: 140,
        reused_count: 0,
        skipped_count: 0,
      },
    };
  });

  await mockApi(page, "get", "/api/v1/crawls/{batch_id}", CRAWL_BATCH);
  await mockApi(page, "get", "/api/v1/crawls/{batch_id}/tasks", CRAWL_TASKS);
  await mockApi(page, "get", "/api/v1/tasks/{task_id}/logs", TASK_LOGS);
  await mockApi(page, "get", "/api/v1/tasks/{task_id}/events", TASK_EVENTS);

  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();

  const dialog = page.getByTestId("collect-workbench");
  await expect(dialog).toBeVisible();

  await dialog.getByTestId("collect-omnibox").fill([
    "https://danbooru.donmai.us/pools/11", "https://www.pixiv.net/users/42", "https://exhentai.org/g/9/0123456789/",
  ].join("\n"));
  await dialog.getByTestId("collect-resolve-btn").click();

  const rail = dialog.getByTestId("collect-source-rail");
  await expect(rail.locator('[data-source-id="danbooru:pool:11"]')).toBeVisible();
  await expect(rail.locator('[data-source-id="pixiv:timeline:42"]')).toBeVisible();
  await expect(rail.locator('[data-source-id="exhentai:gallery:9"]')).toBeVisible();

  // 在首屏未返回时切源，再切回来应重新加载，而不是永久显示加载中。
  await expect.poll(() => browseCalls).toBe(1);
  await rail.locator('[data-source-id="pixiv:timeline:42"]').getByRole("button").click();
  await expect(dialog.locator('[data-collect-card="pix-1"]')).toBeVisible();
  const pixImage = dialog.locator('[data-collect-card="pix-1"] img');
  await expect(dialog.getByRole("status").filter({ hasText: "正在等待可用节点" })).toBeVisible();
  await expect(pixImage).not.toHaveAttribute("src");
  previewLimit = 2;
  await expect(pixImage).toHaveAttribute("src", /\/collect\/media\//, { timeout: 7000 });
  releaseFirstBrowse();
  await rail.locator('[data-source-id="danbooru:pool:11"]').getByRole("button").click();
  await expect(dialog.locator('[data-collect-card="dan-1"]')).toBeVisible();
  // URL 默认启用；先取消整源，再用 Shift 点选范围。
  await rail.locator('[data-source-id="danbooru:pool:11"]').getByRole("checkbox").click();
  await dialog.locator('[data-collect-card="dan-1"]').click();
  await dialog.locator('[data-collect-card="dan-3"]').click({ modifiers: ["Shift"] });
  await expect(dialog.locator('[data-collect-card="dan-1"]')).toHaveAttribute("data-selected", "true");
  await expect(dialog.locator('[data-collect-card="dan-2"]')).toHaveAttribute("data-selected", "true");
  await expect(dialog.locator('[data-collect-card="dan-3"]')).toHaveAttribute("data-selected", "true");

  // Pixiv 默认选前 50，排除第 2 项。
  const pixRow = rail.locator('[data-source-id="pixiv:timeline:42"]');
  await pixRow.getByRole("button").click();
  await expect(dialog.locator('[data-collect-card="pix-1"]')).toHaveAttribute("data-selected", "true");
  await dialog.locator('[data-collect-card="pix-2"]').click();
  await expect(dialog.locator('[data-collect-card="pix-2"]')).toHaveAttribute("data-excluded", "true");

  // 切到 EH，开启页码范围 5–42（无需翻完 45 页缩略图），并记下 browse 次数未多出额外页
  const ehRow = rail.locator('[data-source-id="exhentai:gallery:9"]');
  await ehRow.getByRole("button").click();
  const browseBeforeRange = browseCalls;
  await dialog.getByTestId("collect-range-bar").getByRole("button", { name: "页码范围" }).click();
  await dialog.getByTestId("collect-page-start").fill("5");
  await dialog.getByTestId("collect-page-start").dispatchEvent("change");
  await dialog.getByTestId("collect-page-end").fill("42");
  await dialog.getByTestId("collect-page-end").dispatchEvent("change");
  await expect(ehRow).toContainText("P5–42");
  expect(browseCalls).toBe(browseBeforeRange);

  // 切回 Danbooru，之前的 3 张选中状态仍然保留
  await rail.locator('[data-source-id="danbooru:pool:11"]').getByRole("button").click();
  await expect(dialog.locator('[data-collect-card="dan-1"]')).toHaveAttribute("data-selected", "true");
  await expect(dialog.locator('[data-collect-card="dan-3"]')).toHaveAttribute("data-selected", "true");

  // 明确的 @handle 追加到已有采集清单。
  await dialog.getByTestId("collect-omnibox").fill("@alice_x");
  await expect(dialog.getByTestId("collect-site-pills")).toHaveCount(0);
  await dialog.getByTestId("collect-resolve-btn").click();
  await expect(rail.locator('[data-source-id="twitter:timeline:alice_x"]')).toBeVisible();

  // 4. 单次提交合并 4 个来源，Toast 点击跳转
  await dialog.getByTestId("collect-submit-btn").click();
  await expect(dialog).toHaveCount(0);
  expect(capturedSubmit).not.toBeNull();
  expect(capturedSubmit!.sources).toHaveLength(4);
  expect(capturedSubmit!.sources.find((s) => s.source.id === "danbooru:pool:11")?.range).toMatchObject({
    mode: "explicit",
  });
  expect(capturedSubmit!.sources.find((s) => s.source.id === "pixiv:timeline:42")?.range).toEqual({
    mode: "top_n",
    top_n: 50,
    excluded_ids: ["pix-2"],
  });
  expect(capturedSubmit!.sources.find((s) => s.source.id === "exhentai:gallery:9")?.range).toEqual({
    mode: "pages",
    page_start: 5,
    page_end: 42,
  });
  expect(capturedSubmit!.sources.find((s) => s.source.id === "twitter:timeline:alice_x")?.range).toEqual({
    mode: "top_n",
    top_n: 50,
  });

  await page.getByRole("button", { name: "查看" }).click();
  await expect(page).toHaveURL("#/jobs/crawls/batch-7");
});

test("画师目录先消歧再加载登记账号，不回退到关键词搜索", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "画师登记账号", kind: "character" });
  await backend.install(page);
  await mockApi(page, "get", "/api/v1/auth", VAULT);
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });
  const artists = [
    { id: 12, name: "alice_one", other_names: ["Alice"] },
    { id: 42, name: "alice_two", other_names: ["Alice"] },
  ];
  const pix: Schemas["CollectSourceSpec"] = {
    id: "pixiv:timeline:123", label: "Pixiv #123", url: "https://www.pixiv.net/users/123/artworks",
    site: "pixiv", kind: "timeline", unit_kind: "work", default_mode: "top_n",
  };
  const requests: Schemas["CollectResolveRequest"][] = [];
  const browsed: string[] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const body = req.postDataJSON() as Schemas["CollectResolveRequest"];
    requests.push(body);
    const result: Schemas["CollectResolveResponse"] = { resolved_mode: "keyword", sources: [], warnings: [], site_statuses: [] };
    if (body.input === "Alice" && body.artist_id === undefined) result.artist_candidates = artists;
    if (body.input === "Alice" && body.artist_id === 42) Object.assign(result, { artist: artists[1], sources: [pix] });
    if (body.input === "solo") result.artist = { id: 77, name: "solo" };
    if (body.input === "offline") return { status: 502, body: { error: { code: "discovery_failed", message: "目录暂不可用" } } };
    return { body: result };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const { source } = req.postDataJSON() as Schemas["CollectBrowseRequest"];
    browsed.push(source.id);
    return { body: { source, items: [makeItem(source.site, 0)], next_cursor: "", warnings: [] } };
  });
  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();
  const dialog = page.getByTestId("collect-workbench");
  const input = dialog.getByTestId("collect-omnibox");
  const resolve = dialog.getByTestId("collect-resolve-btn");
  const choices = dialog.getByTestId("collect-artist-choices");
  const channels = dialog.getByTestId("collect-site-pills");
  const danbooru = channels.getByRole("button", { name: "Danbooru", exact: true });
  const pixiv = channels.getByRole("button", { name: "Pixiv", exact: true });
  await expect(channels.getByRole("button")).toHaveCount(5);
  await expect(danbooru).toHaveAttribute("aria-pressed", "true");
  await pixiv.click();
  await danbooru.click();
  await page.reload();
  await expect(page).toHaveURL(`#/datasets/${dsId}/collect/online`);
  await expect(danbooru).toHaveAttribute("aria-pressed", "false");
  await expect(pixiv).toHaveAttribute("aria-pressed", "true");
  await input.fill("Alice");
  await resolve.click();
  await expect(choices.getByRole("button")).toHaveCount(2);
  expect(requests).toEqual([{ input: "Alice", sites: ["pixiv"], dataset_kind: "character", entity_kind: "auto" }]);
  expect(browsed).toEqual([]);
  await choices.getByRole("button", { name: /alice_two/ }).focus();
  await page.keyboard.press("Enter");
  await expect(dialog.locator('[data-collect-card="pixiv-1"]')).toBeVisible();
  expect(requests[1]).toEqual({ input: "Alice", sites: ["pixiv"], artist_id: 42, dataset_kind: "character", entity_kind: "auto" });
  expect(browsed).toEqual([pix.id]);

  await input.fill("solo");
  await resolve.click();
  await expect(dialog.getByText("未找到已登记账号", { exact: false })).toBeVisible();
  await expect(dialog.locator('[data-source-id]')).toHaveCount(0);
  await input.fill("Alice");
  await resolve.click();
  await expect(choices).toBeVisible();
  await input.fill("unknown");
  await expect(choices).toHaveCount(0);
  await resolve.click();
  await expect(dialog.getByText("未找到匹配的画师", { exact: false })).toBeVisible();
  await input.fill("offline");
  await resolve.click();
  await expect(dialog.getByText("未找到匹配的画师", { exact: false })).toHaveCount(0);
  await expect(dialog.getByText("目录暂不可用", { exact: false })).toBeVisible();
  expect(browsed).toEqual([pix.id]);
  expect(requests).toEqual([
    { input: "Alice", sites: ["pixiv"], dataset_kind: "character", entity_kind: "auto" },
    { input: "Alice", sites: ["pixiv"], artist_id: 42, dataset_kind: "character", entity_kind: "auto" },
    { input: "solo", sites: ["pixiv"], dataset_kind: "character", entity_kind: "auto" },
    { input: "Alice", sites: ["pixiv"], dataset_kind: "character", entity_kind: "auto" },
    { input: "unknown", sites: ["pixiv"], dataset_kind: "character", entity_kind: "auto" },
    { input: "offline", sites: ["pixiv"], dataset_kind: "character", entity_kind: "auto" },
  ]);
});

test("Danbooru 可单选，也可与登记账号一起浏览", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "画师渠道", kind: "style" });
  await backend.install(page);
  await mockApi(page, "get", "/api/v1/auth", VAULT);
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });
  const dan: Schemas["CollectSourceSpec"] = {
    id: "danbooru:artist:52796", site: "danbooru", kind: "search", query: "fkey", label: "fkey", unit_kind: "post", default_mode: "top_n",
  };
  const x: Schemas["CollectSourceSpec"] = {
    id: "twitter:timeline:fkey123", site: "twitter", kind: "timeline", label: "@fkey123", unit_kind: "work", default_mode: "top_n",
  };
  const requests: Schemas["CollectResolveRequest"][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const body = req.postDataJSON() as Schemas["CollectResolveRequest"];
    requests.push(body);
    return { body: { resolved_mode: "keyword", artist: { id: 52796, name: "fkey" },
      sources: [dan, x].filter((source) => body.sites?.includes(source.site)), warnings: [], site_statuses: [] } };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const { source } = req.postDataJSON() as Schemas["CollectBrowseRequest"];
    return { body: { source, items: [makeItem(source.site, 0)], next_cursor: "", warnings: [] } };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/count", { total: 1 });
  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();
  const dialog = page.getByTestId("collect-workbench");
  const channels = dialog.getByTestId("collect-site-pills");
  const resolve = dialog.getByTestId("collect-resolve-btn");
  await dialog.getByTestId("collect-omnibox").fill("菲奇");
  await resolve.click();
  await expect(dialog.locator('[data-collect-card="danbooru-1"]')).toBeVisible();
  await expect(dialog.locator("[data-source-id]")).toHaveCount(1);
  await channels.getByRole("button", { name: "X", exact: true }).click();
  await resolve.click();
  await expect(dialog.locator("[data-source-id]")).toHaveCount(2);
  await channels.getByRole("button", { name: "Danbooru", exact: true }).click();
  await resolve.click();
  await expect(dialog.locator('[data-collect-card="twitter-1"]')).toBeVisible();
  await expect(dialog.locator('[data-source-id="danbooru:artist:52796"]')).toHaveCount(0);
  expect(requests).toEqual([
    { input: "菲奇", sites: ["danbooru"], dataset_kind: "style", entity_kind: "auto" },
    { input: "菲奇", sites: ["danbooru", "twitter"], dataset_kind: "style", entity_kind: "auto" },
    { input: "菲奇", sites: ["twitter"], dataset_kind: "style", entity_kind: "auto" },
  ]);
});

test("Pawchive 和 EH 共享画师选择，迟到的 EH 不抢走当前来源", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "独立渠道", kind: "style" });
  await backend.install(page);
  await mockApi(page, "get", "/api/v1/auth", VAULT);
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });
  let releaseEH!: () => void;
  const waitEH = new Promise<void>((resolve) => { releaseEH = resolve; });
  const requests: Schemas["CollectResolveRequest"][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", async (req) => {
    const data = req.postDataJSON() as Schemas["CollectResolveRequest"];
    requests.push(data);
    const sites = data.sites ?? [];
    const body: Schemas["CollectResolveResponse"] = { resolved_mode: "keyword", sources: [], site_statuses: [], warnings: [] };
    const choices = [{ id: 21, name: "alias_one" }, { id: 22, name: "alias_two" }];
    if (sites.includes("pawchive")) {
      body.artist = choices[1];
      body.sources.push({ id: "paw", site: "pawchive", kind: "timeline", label: "Local creator", unit_kind: "work", default_mode: "top_n" });
    } else if (sites.includes("exhentai")) {
      await waitEH;
      body.artist = choices[1];
      body.sources.push({ id: "eh", site: "exhentai", kind: "eh_gallery", label: "Gallery", unit_kind: "page", default_mode: "all" });
    } else if (data.artist_id === undefined) {
      body.artist_candidates = choices;
    } else {
      body.artist = { id: 22, name: "alias_two" };
    }
    return { body };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const { source } = req.postDataJSON() as Schemas["CollectBrowseRequest"];
    return { body: { source, items: [makeItem(source.site, 0)], next_cursor: "", warnings: [] } };
  });
  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();
  const dialog = page.getByTestId("collect-workbench");
  const pills = dialog.getByTestId("collect-site-pills");
  for (const site of ["Pixiv", "EH", "Pawchive", "Danbooru"]) await pills.getByRole("button", { name: site, exact: true }).click();
  await dialog.getByTestId("collect-omnibox").fill("Alias");
  await dialog.getByTestId("collect-resolve-btn").click();
  const paw = dialog.locator('[data-source-id="paw"]');
  const choices = dialog.getByTestId("collect-artist-choices");
  await expect(choices.getByRole("button")).toHaveCount(2);
  await expect(paw).toHaveCount(0);
  expect(requests).toEqual([{ input: "Alias", sites: ["danbooru"], dataset_kind: "style", entity_kind: "auto" }]);
  await choices.getByRole("button", { name: "alias_two" }).click();
  await expect(paw).toHaveAttribute("data-source-active", "true");
  await paw.getByRole("checkbox").click();
  await expect(dialog.getByText(/alias_two · Pixiv：未找到已登记账号/)).toBeVisible();
  releaseEH();
  await expect(dialog.locator('[data-source-id="eh"]')).toBeVisible();
  await expect(paw).toHaveAttribute("data-source-active", "true");
  await expect(paw.getByRole("checkbox")).toBeChecked();
  expect(requests.map((r) => r.sites?.join(",")).sort()).toEqual(["danbooru", "exhentai", "pawchive", "pixiv"]);
  expect(requests.filter((r) => r.artist_id).map((r) => [r.sites?.[0], r.input, r.artist_id]).sort()).toEqual([
    ["exhentai", "Alias", 22], ["pawchive", "Alias", 22], ["pixiv", "Alias", 22],
  ]);
});


test("来源轨道按站点分组并可折叠展开", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "来源分类", kind: "character" });
  await backend.install(page);
  await mockApi(page, "get", "/api/v1/auth", VAULT);
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });

  const sources: Schemas["CollectSourceSpec"][] = [
    { id: "danbooru:pool:101", site: "danbooru", kind: "pool", label: "Pool #101", unit_kind: "post", default_mode: "all" },
    { id: "danbooru:pool:102", site: "danbooru", kind: "pool", label: "Pool #102", unit_kind: "post", default_mode: "all" },
    { id: "pixiv:timeline:42", site: "pixiv", kind: "timeline", label: "Pixiv #42", unit_kind: "work", default_mode: "top_n" },
  ];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", {
    resolved_mode: "url", sources, site_statuses: [], warnings: [],
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const { source } = req.postDataJSON() as Schemas["CollectBrowseRequest"];
    return { body: { source, items: [makeItem(source.site, 0)], next_cursor: "", warnings: [] } };
  });

  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();
  const dialog = page.getByTestId("collect-workbench");
  await dialog.getByTestId("collect-omnibox").fill([
    "https://danbooru.donmai.us/pools/101",
    "https://danbooru.donmai.us/pools/102",
    "https://www.pixiv.net/users/42",
  ].join("\n"));
  await dialog.getByTestId("collect-resolve-btn").click();

  const rail = dialog.getByTestId("collect-source-rail");
  const danbooruGroup = rail.locator('[data-source-group="danbooru"]');
  await expect(danbooruGroup.locator("[data-source-id]")).toHaveCount(2);
  await expect(danbooruGroup.locator('[data-source-id="danbooru:pool:101"]')).toBeVisible();
  const toggle = danbooruGroup.getByTestId("collect-source-group-toggle");
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(danbooruGroup.locator('[data-source-id="danbooru:pool:101"]')).toBeHidden();
  await expect(rail.locator('[data-source-group="pixiv"] [data-source-id="pixiv:timeline:42"]')).toBeVisible();
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(danbooruGroup.locator('[data-source-id="danbooru:pool:102"]')).toBeVisible();
});

test("只勾 Pawchive 时也先选 Danbooru 候选，不把等待显示为无结果", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "画师选择", kind: "style" });
  await backend.install(page);
  await mockApi(page, "get", "/api/v1/auth", VAULT);
  const artists = [{ id: 1, name: "other" }, { id: 2, name: "betanonbeet" }];
  const requests: Schemas["CollectResolveRequest"][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const request = req.postDataJSON() as Schemas["CollectResolveRequest"];
    requests.push(request);
    const body: Schemas["CollectResolveResponse"] = { resolved_mode: "keyword", sources: [], site_statuses: [], warnings: [] };
    if (request.artist_id === undefined) body.artist_candidates = artists;
    else {
      body.artist = artists[1];
      body.sources.push({ id: "patreon", label: "Anon（betanon）· Patreon", site: "pawchive", kind: "timeline", unit_kind: "work", default_mode: "top_n", alias_keyword: "anon" });
    }
    return { body };
  });
  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();
  const dialog = page.getByTestId("collect-workbench");
  const pills = dialog.getByTestId("collect-site-pills");
  for (const name of ["Pawchive", "Danbooru"]) await pills.getByRole("button", { name, exact: true }).click();
  await dialog.getByTestId("collect-omnibox").fill("anon");
  await dialog.getByTestId("collect-resolve-btn").click();
  const choices = dialog.getByTestId("collect-artist-choices");
  await expect(choices.getByRole("button")).toHaveCount(2);
  await expect(dialog.getByTestId("collect-site-status")).toHaveCount(0);
  await expect(dialog.locator("[data-source-id]")).toHaveCount(0);
  await choices.getByRole("button", { name: "betanonbeet" }).click();
  const group = dialog.locator('[data-source-group="pawchive"]');
  await expect(group.locator("summary")).toHaveText("别名「anon」的结果（1）");
  await group.locator("summary").click();
  await expect(group.getByText("Anon（betanon）· Patreon")).toBeVisible();
  expect(requests).toEqual([
    { input: "anon", sites: ["pawchive"], dataset_kind: "style", entity_kind: "auto" },
    { input: "anon", sites: ["pawchive"], artist_id: 2, dataset_kind: "style", entity_kind: "auto" },
  ]);
});

test("Pawchive 和 EH 将仅别名命中的结果分别收起，展开不改变选择", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "别名结果", kind: "style" });
  await backend.install(page);
  await mockApi(page, "get", "/api/v1/auth", VAULT);
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });
  const beforeChoice: string[] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const { sites, input, artist_id } = req.postDataJSON() as Schemas["CollectResolveRequest"];
    const site = sites![0];
    if (input === "anon" && artist_id === undefined) {
      beforeChoice.push(site);
      if (beforeChoice.length === 1) return { status: 502, body: { error: { code: "discovery_failed", message: "画师目录暂不可用" } } };
    }
    if (site === "danbooru") {
      const artist = { id: 1, name: "betanon" };
      const identity = input === "anon" ? { artist_candidates: [artist, { id: 2, name: "another_artist" }] } : { artist };
      return { body: { resolved_mode: "keyword", ...identity, sources: [], site_statuses: [], warnings: [] } };
    }
    expect(artist_id).toBe(1);
    const source: Schemas["CollectSourceSpec"] = site === "pawchive"
      ? { id: "patreon", label: "Anon（betanon）· Patreon", site, kind: "timeline", unit_kind: "work", default_mode: "top_n" }
      : { id: "gallery", label: "Gallery A", site, kind: "eh_gallery", unit_kind: "page", default_mode: "all" };
    const extra = { ...source, id: `old-${site}`, label: `Old ${site}` };
    return { body: { resolved_mode: "keyword", artist: { id: 1, name: "betanon" }, site_statuses: [], warnings: [],
      sources: input === "anon" ? [source, { ...extra, alias_keyword: "anon" }] : [extra] } };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const { source } = req.postDataJSON() as Schemas["CollectBrowseRequest"];
    return { body: { source, items: [makeItem(source.site, 0)], next_cursor: "", warnings: [] } };
  });
  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();
  const dialog = page.getByTestId("collect-workbench");
  const pills = dialog.getByTestId("collect-site-pills");
  for (const name of ["Pawchive", "EH", "Danbooru"]) await pills.getByRole("button", { name, exact: true }).click();
  const input = dialog.getByTestId("collect-omnibox");
  await input.fill("betanon");
  await dialog.getByTestId("collect-resolve-btn").click();
  await expect(dialog.locator('[data-source-id="old-exhentai"]')).toBeVisible();
  await expect(dialog.locator('[data-source-id="old-pawchive"]')).toBeVisible();
  await input.fill("anon");
  await dialog.getByTestId("collect-resolve-btn").click();
  await expect(dialog.getByRole("alert")).toContainText("画师目录暂不可用");
  await expect(dialog.locator("[data-source-id]")).toHaveCount(0);
  expect(beforeChoice).toEqual(["danbooru"]);
  await input.press("Enter");
  const paw = dialog.locator('[data-source-group="pawchive"]');
  const eh = dialog.locator('[data-source-group="exhentai"]');
  const choices = dialog.getByTestId("collect-artist-choices");
  await expect(choices).toHaveCount(1);
  expect(beforeChoice).toEqual(["danbooru", "danbooru"]);
  await expect(dialog.locator("[data-source-id]")).toHaveCount(0);
  await choices.getByRole("button", { name: "betanon" }).click();
  const oldPaw = paw.locator('[data-source-id="old-pawchive"]');
  await expect(paw.getByText("Anon（betanon）· Patreon", { exact: true })).toBeVisible();
  await expect(eh.getByText("Gallery A", { exact: true })).toBeVisible();
  await expect(oldPaw).toBeHidden();
  const disclosure = paw.locator("summary");
  await expect(disclosure).toHaveText("别名「anon」的结果（1）");
  await disclosure.focus();
  await disclosure.press("Enter");
  await expect(oldPaw).toBeVisible();
  await oldPaw.getByRole("checkbox").click();
  await expect(eh.getByText("Old exhentai", { exact: true })).toBeHidden();
  await disclosure.click();
  await expect(oldPaw).toBeHidden();
  await eh.locator("summary").click();
  await expect(eh.getByText("Old exhentai", { exact: true })).toBeVisible();

  // The same ID can be a primary hit in a later search. Preserve its selection, not its old grouping.
  await input.fill("betanon");
  await dialog.getByTestId("collect-resolve-btn").click();
  await expect(oldPaw).toBeVisible();
  await expect(oldPaw.getByRole("checkbox")).toBeChecked();
  await expect(paw.locator("summary")).toHaveCount(0);
});

test("独立在线采集工作区保留跨页草稿、支持 Esc 返回且提供未收录兜底引导", async ({ page }) => {
  const backend = new FakeDatasets();
  const dsId = backend.add({ name: "独立工作区", kind: "character" });
  await backend.install(page);
  await mockApi(page, "get", "/api/v1/auth", VAULT);
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });

  const requests: Schemas["CollectResolveRequest"][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const body = req.postDataJSON() as Schemas["CollectResolveRequest"];
    requests.push(body);
    if (body.sites?.includes("pawchive")) {
      return {
        body: {
          resolved_mode: "keyword",
          sources: [{
            id: "pawchive:creator:1",
            site: "pawchive",
            kind: "timeline",
            label: "Creator #1",
            unit_kind: "work",
            default_mode: "top_n",
          }],
          site_statuses: [{ site: "pawchive", authorized: true, state: "ready", summary: "OK" }],
          warnings: [],
        },
      };
    }
    return {
      body: { resolved_mode: "keyword", sources: [], site_statuses: [], warnings: [] },
    };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const { source } = req.postDataJSON() as Schemas["CollectBrowseRequest"];
    return { body: { source, items: [makeItem(source.site, 0)], next_cursor: "", warnings: [] } };
  });

  await page.goto(`/#/datasets/${dsId}/collect`);
  await page.getByTestId("collect-add-crawl").click();
  await expect(page).toHaveURL(`#/datasets/${dsId}/collect/online`);

  const workbench = page.getByTestId("collect-workbench");
  await expect(workbench.getByTestId("collect-rail-idle")).toBeVisible();
  await expect(workbench.getByTestId("collect-entry-guide")).toBeVisible();

  const omnibox = workbench.getByTestId("collect-omnibox");
  await omnibox.fill("obscure_artist");
  await workbench.getByTestId("collect-resolve-btn").click();

  const fallback = workbench.getByTestId("collect-fallback-guide");
  await expect(fallback).toBeVisible();
  await expect(fallback.getByTestId("collect-fallback-paste")).toBeVisible();
  await fallback.getByTestId("collect-fallback-site-search").click();

  await expect(workbench.locator('[data-source-id="pawchive:creator:1"]')).toBeVisible();
  await expect(workbench.locator('[data-collect-card="pawchive-1"]')).toBeVisible();

  // 跳到网络设置后再返回，搜索词、渠道与已解析来源应完整保留。
  await workbench.getByTestId("collect-network-settings").click();
  await expect(page).toHaveURL("#/settings/network");
  await page.goBack();
  await expect(page).toHaveURL(`#/datasets/${dsId}/collect/online`);
  await expect(workbench.getByTestId("collect-omnibox")).toHaveValue("obscure_artist");
  await expect(workbench.locator('[data-source-id="pawchive:creator:1"]')).toBeVisible();
  await expect(workbench.locator('[data-collect-card="pawchive-1"]')).toBeVisible();

  // 按 Esc 回到 /collect 主页。
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(`#/datasets/${dsId}/collect`);
  expect(requests.map((r) => r.sites)).toEqual([["danbooru"], ["danbooru"], ["exhentai"], ["pawchive"]]);
});
