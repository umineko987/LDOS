import type { Page } from "@playwright/test";
import type { components } from "../src/lib/api/schema";
import { mockApi } from "./fixtures/api";
import { mockAtlasImages } from "./fixtures/atlas";
import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeLibrary } from "./fixtures/library";
import { sseBody } from "./fixtures/jobs";
import { VAULT } from "./fixtures/settings";
import { FakeTriage } from "./fixtures/triage";
import { FakeTagger } from "./fixtures/tagger";
import { expect, test } from "./fixtures/test";

type App = components["schemas"];
const local: App["AIService"] = {
  id: "local",
  revision: 1,
  name: "Ollama",
  template: "ollama",
  base_url: "http://127.0.0.1:11434",
  model: "small-local",
  capabilities: ["text"],
  defaults: ["text"],
  local: true,
  has_key: false,
  needs_key: false,
  unit_price: null,
  currency: "USD",
  stream: true,
  can_choose_stream: true,
  system_proxy: false,
};
const chat: App["AIService"] = {
  ...local,
  id: "account-1",
  name: "ChatGPT · Test",
  template: "chatgpt",
  has_key: true,
  needs_key: true,
  model: "model-a",
  local: false,
  base_url: "https://api.openai.com",
  defaults: [],
  can_choose_stream: false,
  chatgpt: {
    enabled: true,
    models: [
      { slug: "model-a", display_name: "Model A" },
      { slug: "model-b", display_name: "Model B" },
    ],
  },
};
async function screenshot(page: Page, name: string) {
  if (process.env.LDOS_WORKBENCH_SCREENSHOTS) await page.screenshot({ path: `${process.env.LDOS_WORKBENCH_SCREENSHOTS}/${name}.png` });
}
async function inspection(page: Page) {
  await mockApi(page, "get", "/api/v1/ai/services", { items: [] });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/inspection", {
    member_count: 12,
    output_count: 10,
    sizes_known: 10,
    tags_read: 10,
    atlas_lens: "content",
    atlas_status: "ready",
    score_coverage_known: false,
    stages: [
      { stage: "collect", input: 12, output: 12, excluded: 0, status: "ready", stale: false },
      { stage: "clean", input: 12, output: 11, excluded: 1, status: "ready", stale: false },
      { stage: "dedup", input: 11, output: 10, excluded: 1, status: "ready", stale: true },
    ],
    groups: [
      { kind: "auto", stage: "dedup", count: 1, asset_ids: ["a2-011"] },
      { kind: "user", stage: "clean", count: 1, asset_ids: ["a2-012"] },
      { kind: "untagged", count: 2, asset_ids: ["a2-001", "a2-002"] },
      { kind: "low_resolution", count: 1, asset_ids: ["a2-001"] },
      { kind: "outlier", count: 1, asset_ids: ["a2-004"] },
    ],
  });
}
async function setup(page: Page) {
  const datasets = new FakeDatasets();
  datasets.add({ name: "北方的风 · 角色", members: 12, trigger_word: "sks" });
  await datasets.install(page);
  await mockAtlasImages(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  for (let i = 1; i <= 12; i++) {
    const id = "a2-" + String(i).padStart(3, "0");
    tagger.score(id, { "1girl": 0.9, solo: 0.92, hat: 0.86 });
    if (i > 2) captions.set(id, i <= 5 ? "sks, 1girl, hat, solo" : "sks, 1girl, solo");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
}

async function locateFeature(page: Page, query: string, location: string) {
  await page.keyboard.press("Control+k");
  const palette = page.getByTestId("command-palette");
  await palette.getByRole("combobox").fill(query);
  await expect(palette.getByRole("option")).toHaveCount(1);
  await expect(palette.getByRole("option")).toContainText(location);
  await page.keyboard.press("Enter");
  await expect(palette).toHaveCount(0);
}

test("未打开数据集时没有图片检查，查找功能也不列出数据集控件", async ({ page }) => {
  const datasets = new FakeDatasets();
  datasets.add({ name: "test", members: 1 });
  await datasets.install(page);
  await page.goto("/#/jobs");
  await expect(page.getByTestId("jobs-page")).toBeVisible();
  await expect(page.locator('[data-nav="inspection"]')).toHaveCount(0);
  await page.keyboard.press("Control+i");
  await expect(page.getByTestId("ai-diagnostics")).toHaveCount(0);
  await expect(page.getByTestId("job-ask")).toHaveCount(0);
  await page.keyboard.press("Control+k");
  const palette = page.getByTestId("command-palette");
  await expect(palette.getByRole("status")).toContainText(/网络.*语言/);
  await expect(palette.getByRole("option")).toHaveCount(0);
  for (const query of ["图片检查", "阈值", "写回原盘", "黑名单"]) {
    await palette.getByRole("combobox").fill(query);
    await expect(palette.getByRole("status")).toContainText("没有匹配的功能");
    await expect(palette.getByRole("option")).toHaveCount(0);
  }
  await palette.getByRole("combobox").fill("settings ai");
  await expect(palette.getByRole("option")).toHaveCount(1);
  await expect(palette.getByRole("option")).toContainText("AI 服务");
});
for (const [width, height] of [
  [1440, 900],
  [1024, 700],
]) {
  test(`图片检查 ${width} · 原位筛选与恢复选区`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await setup(page);
    await inspection(page);
    const remote: string[] = [];
    page.on("request", (r) => {
      if (/\/(agent|image-edits|chatgpt|ai\/providers)\b/.test(r.url())) remote.push(r.url());
    });
    await page.goto("/#/datasets/ds1/tag");
    const ui = (id: string) => page.getByTestId(id);
    await expect(ui("tag-ask")).toHaveCount(0);
    await ui("tag-view-mode").getByRole("button", { name: "标签工作室" }).click();
    await ui("studio-query").fill("hat");
    await expect(ui("studio-count")).toHaveAttribute("data-count", "3");
    const selected = ui("virtual-grid").locator('[data-index="1"]');
    await selected.click();
    await expect(selected).toHaveAttribute("aria-selected", "true");
    await page.keyboard.press("Control+i");
    await expect(ui("inspection-summary")).toContainText("10 / 12");
    await expect(ui("inspection-search")).toHaveCount(0);
    await expect(ui("ai-diagnostics")).toContainText("未打标");
    await expect(ui("ai-diagnostics").locator("textarea")).toHaveCount(0);
    await expect(ui("studio-ask")).toHaveCount(0);
    await screenshot(page, "inspection-" + width);
    await ui("inspection-untagged").click();
    await expect(ui("evidence-filter")).toBeVisible();
    await expect(ui("studio-count")).toHaveAttribute("data-count", "2");
    await expect(ui("studio-query")).toHaveValue("");
    await ui("evidence-filter-back").click();
    await expect(ui("studio-count")).toHaveAttribute("data-count", "3");
    await expect(ui("studio-query")).toHaveValue("hat");
    await expect(selected).toHaveAttribute("aria-selected", "true");
    expect(remote).toEqual([]);
  });
}
test("设置通过系统浏览器连接账户，只选已发现的模型，并可退出", async ({ page }) => {
  const links: string[] = [];
  await page.exposeFunction("testOpen", (url: string) => links.push(url));
  await page.addInitScript(() => {
    window.open = (url) => {
      void (window as unknown as { testOpen: (url: string) => void }).testOpen(String(url));
      return null;
    };
  });
  let profile: App["AIService"] | undefined;
  await mockApi(page, "get", "/api/v1/ai/services", () => ({ body: { items: profile ? [profile, local] : [local] } }));
  await mockApi(page, "post", "/api/v1/ai/chatgpt/authorizations", {
    id: "login-1",
    url: "http://127.0.0.1:24567/open/one-time",
    status: "pending",
  });
  await mockApi(page, "get", "/api/v1/ai/chatgpt/authorizations/{authorization_id}", () => {
    profile = { ...chat };
    return { body: { id: "login-1", status: "completed" as const, provider_id: profile.id } };
  });
  await mockApi(page, "post", "/api/v1/ai/services", (req) => {
    profile = { ...chat, model: req.postDataJSON().model, revision: 2 };
    return { body: profile };
  });
  await mockApi(page, "post", "/api/v1/ai/chatgpt/accounts/{provider_id}/sign-out", () => {
    profile = { ...chat, revision: 3, has_key: false };
    return { body: { cleared: true, revoked: false } };
  });
  await page.goto("/#/settings/ai");
  const login = page.getByTestId("ai-chatgpt-login");
  await expect(login).toBeVisible();
  await expect(page.getByTestId("ai-text-card")).toContainText("small-local");
  await expect(page.getByTestId("ai-image-card")).toContainText("文本账号不用于修图");
  await screenshot(page, "connect");
  await login.click();
  await expect.poll(() => links).toEqual(["http://127.0.0.1:24567/open/one-time"]);
  const model = page.getByTestId("ai-chatgpt-model");
  await expect(model.locator("option")).toHaveCount(2);
  await model.selectOption("model-b");
  await page.getByRole("button", { name: "保存模型" }).click();
  await expect.poll(() => profile?.model).toBe("model-b");
  await expect(login).toBeVisible();
  await page.getByRole("button", { name: "退出此账号" }).click();
  await page.getByRole("button", { name: "退出此账号" }).click();
  await expect(page.getByText(/无法确认远程撤销/)).toBeVisible();
  await expect(login).toBeVisible();
});
test("采集页查找功能只列当前操作，输入阈值后定位打标滑块，不运行模型或写入", async ({ page }) => {
  await setup(page);
  const writes: string[] = [];
  page.on("request", (request) => {
    if (request.method() !== "GET" && /\/(captions|stages\/tag\/run)\b/.test(request.url())) writes.push(request.url());
  });
  await page.goto("/#/datasets/ds1/collect");
  await expect(page.locator('[data-nav="inspection"]')).toBeVisible();
  await page.keyboard.press("Control+k");
  const palette = page.getByTestId("command-palette");
  await expect(palette.locator('[data-command-id="collect.folder"]')).toBeVisible();
  const check = palette.getByRole("option", { name: /图片检查/ });
  await expect(check).toContainText("Ctrl");
  await expect(palette.locator('[data-command-id^="nav."], [data-command-id^="guide."], [data-command-id^="settings."]')).toHaveCount(0);
  const input = palette.getByRole("combobox");
  await input.fill("补采");
  await expect(palette.getByRole("option")).toHaveCount(1);
  await expect(palette.locator('[data-command-id="collect.crawl"]')).toContainText("在线采集");
  await input.fill("阈值");
  await expect(palette.getByRole("option")).toHaveCount(1);
  await expect(palette.getByRole("option")).toContainText("打标");
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("tag-thresholds")).toBeFocused();
  await expect(page).toHaveURL(/#\/datasets\/ds1\/tag$/);
  expect(writes).toEqual([]);
});

test("从采集页定位导出黑名单输入框，不生成导出文件", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "画风", members: 12, trigger_word: "sks" });
  await datasets.install(page);
  await new FakeCaptions(datasets).install(page);
  const { FakeExports } = await import("./fixtures/exports");
  const exports = new FakeExports(datasets, id);
  await exports.install(page);
  await page.goto("/#/datasets/ds1/collect");
  await expect(page.locator('[data-nav="inspection"]')).toBeVisible();
  await locateFeature(page, "黑名单", "导出");
  await expect(page.getByTestId("export-blacklist")).toBeFocused();
  await expect(page.getByTestId("export-ask")).toHaveCount(0);
  expect(exports.requests).toHaveLength(0);
});
test("写作偏好只保存显式输入，支持修改和删除", async ({ page }) => {
  await mockApi(page, "get", "/api/v1/ai/services", { items: [local] });
  let items: App["AIPreference"][] = [];
  await mockApi(page, "get", "/api/v1/ai/preferences", () => ({ body: { items } }));
  await mockApi(page, "post", "/api/v1/ai/preferences", (req) => {
    const item = { ...req.postDataJSON(), id: "p1", updated_at: 1 } as App["AIPreference"];
    items = [item];
    return { body: item };
  });
  await mockApi(page, "delete", "/api/v1/ai/preferences/{preference_id}", () => {
    items = [];
    return { body: { deleted: true } };
  });
  await page.goto("/#/settings/ai");
  await page.getByTestId("ai-preferences-toggle").click();
  const include = page.getByTestId("ai-include-preferences");
  await include.uncheck();
  await page.reload();
  await page.getByTestId("ai-preferences-toggle").click();
  await expect(include).not.toBeChecked();
  const input = page.getByTestId("ai-preference-input");
  await input.fill("优先保留手工标签");
  expect(items).toEqual([]);
  await page.getByRole("button", { name: "保存偏好" }).click();
  await page.getByRole("button", { name: "编辑", exact: true }).click();
  await expect(input).toHaveValue("优先保留手工标签");
  await input.fill("优先 kohya");
  await page.getByRole("button", { name: "保存偏好" }).click();
  await expect(page.getByTestId("ai-preferences").locator("li")).toContainText("优先 kohya");
  await page.getByRole("button", { name: "删除", exact: true }).click();
  await page.getByRole("button", { name: "确认删除" }).click();
  await expect(page.getByText("尚未保存偏好。")).toBeVisible();
});

async function setupDirectedBackfill(page: Page, total: number) {
  await setup(page);
  await mockApi(page, "get", "/api/v1/auth", {
    ...VAULT,
    browser_profile: { ...VAULT.browser_profile, present: false, sites: [] },
    items: VAULT.items.map((item) => item.authorized ? {
      ...item,
      state: "required" as const,
      authorized: false,
      summary: "需要登录",
      updated_at: null,
      cookies: item.cookies ? { present: false, valid: false, cookie_count: 0, updated_at: null } : undefined,
    } : item),
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/count", { total });
}

test("定向补采支持五个站点，搜索和采入都需明确操作，返回后恢复草稿", async ({ page }) => {
  await setupDirectedBackfill(page, 2);
  const library = new FakeLibrary();
  const source = library.addSource({ name: "定向采集来源", kind: "crawl_batch" });
  await library.install(page);
  const eventGate = Promise.withResolvers<void>();
  let eventConnections = 0;
  await page.route((url) => url.pathname === "/api/v1/events", async (route) => {
    if (eventConnections++ === 0) {
      await eventGate.promise;
      await route.fulfill({
        status: 200,
        contentType: "text/event-stream",
        body: sseBody([{ id: "backfill-1", event: "dataset.updated", data: { dataset_id: "ds1", reason: "roots" } }]),
      });
    } else {
      await route.fulfill({ status: 200, contentType: "text/event-stream", body: "" });
    }
  });
  const destinations: string[] = [];
  let posted: App["CollectSubmitRequest"] | undefined;
  let submissionCount = 0;
  let batchId: string | null = null;
  let rootId: string | null = null;
  let scanState: App["GalleryScanOperationResponse"]["state"] = "running";
  let scanRequests = 0;
  let captionItems: App["CaptionListResponse"]["items"] = [];
  const addedCaption: App["CaptionItem"] = {
    asset_id: "new",
    name: "new",
    text: "",
    tags: [],
    version: "1",
    state: "missing",
  };
  let snapshots = 0;
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const data = req.postDataJSON();
    destinations.push("resolve " + data.sites.join(","));
    return {
      body: {
        resolved_mode: "keyword" as const,
        sources: [
          {
            id: "danbooru:search:33",
            site: "danbooru",
            kind: "search",
            query: data.input,
            label: data.input,
            default_mode: "explicit" as const,
            unit_kind: "post" as const,
            auto_enable: true,
          },
        ],
        warnings: [],
        site_statuses: [],
      },
    };
  });
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const body = req.postDataJSON();
    destinations.push(body.source.site + " " + body.source.query);
    return {
      body: {
        source: body.source,
        items: ["33", "45"].map((id) => ({
          id,
          title: "new " + id,
          downloadable: true,
          local_state: "new",
          media_count: 1,
          url: "https://danbooru.donmai.us/posts/" + id,
        })),
        next_cursor: "",
        warnings: [],
      },
    };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/submit", (req) => {
    posted = req.postDataJSON();
    const submission = submissionCount++;
    if (submission === 0) {
      batchId = "transfer";
      rootId = "new-root";
      return { body: { batch_id: batchId, queued_count: 1, queued_sources: 1, skipped_count: 0, reused_count: 0 } };
    }
    if (submission === 1) {
      batchId = null;
      rootId = null;
      return { body: { batch_id: null, queued_count: 0, queued_sources: 0, skipped_count: 0, reused_count: 1 } };
    }
    batchId = "empty-batch";
    rootId = null;
    return { body: { batch_id: batchId, queued_count: 1, queued_sources: 1, skipped_count: 0, reused_count: 0 } };
  });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/crawls", () => {
    if (!posted || !batchId) return { body: { items: [] } };
    const crawl: App["DatasetCrawlResponse"] = {
      batch_id: batchId,
      batch_status: "succeeded",
      created_at: 1,
      updated_at: 2,
      dataset_id: "ds1",
      error_code: "",
      state: "attached",
      root_id: rootId,
    };
    return { body: { items: [crawl] } };
  });
  const root: App["DatasetRootResponse"] = {
    root_id: "new-root",
    dataset_id: "ds1",
    source_id: source.sourceId,
    source_kind: "crawl_batch",
    source_display_name: "定向采集来源",
    name: "定向采集来源",
    relative_path: "",
    origin: "crawl",
    recursive_asset_count: 1,
    available: true,
    directory_id: source.rootId,
    created_at: 1,
  };
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/roots", () => ({
    body: { items: rootId ? [root] : [] },
  }));
  await mockApi(page, "get", "/api/v1/gallery/sources/{source_id}/scan", () => {
    scanRequests++;
    const scan: App["GalleryScanOperationResponse"] = {
      source_id: source.sourceId,
      operation_id: "scan-1",
      state: scanState,
      error_code: scanState === "failed" ? "scan_failed" : "",
      started_at: 1,
      finished_at: scanState === "running" ? null : 2,
    };
    return { body: scan };
  });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/captions", () => {
    snapshots++;
    return {
      body: {
        dataset_id: "ds1",
        etag: "v" + snapshots,
        trigger_word: "",
        items: captionItems,
      },
    };
  });
  const ui = (id: string) => page.getByTestId(id);
  async function submitAgain() {
    await page.goto("/#/datasets/ds1/collect/online?q=full_body&kind=tag&site=pixiv");
    await ui("collect-resolve-btn").click();
    await page.locator('[data-collect-card="33"]').click();
    await ui("collect-submit-btn").click();
  }
  await page.goto("/#/datasets/ds1/collect/online");
  await ui("collect-omnibox").fill("保留我的来源和关键词");
  const sites = await ui("collect-site-pills").locator('[aria-pressed="true"]').allTextContents();
  await page.goto("/#/datasets/ds1/collect/online?q=full_body&kind=tag&site=pixiv");
  await expect(ui("collect-omnibox")).toHaveValue("full_body");
  await expect(page.locator("[data-collect-site]")).toHaveCount(5);
  await ui("collect-omnibox").fill("full_body solo");
  await page.locator('[data-collect-site="danbooru"]').click();
  await page.locator('[data-collect-site="pixiv"]').click();
  expect(destinations).toEqual([]);
  await ui("collect-resolve-btn").click();
  await page.locator('[data-collect-card="33"]').click();
  await ui("collect-omnibox").fill("full_body solo sky");
  await expect(page.locator('[data-collect-card="33"]')).toHaveCount(0);
  await ui("collect-resolve-btn").click();
  await page.locator('[data-collect-card="33"]').click();
  expect(posted).toBeUndefined();
  await ui("collect-submit-btn").click();
  await expect(ui("backfill-tracking")).toContainText("采集已加入数据集");
  await expect.poll(() => scanRequests).toBeGreaterThan(0);
  await expect(ui("backfill-tracking")).not.toContainText("新增 1 张");
  scanState = "succeeded";
  captionItems = [addedCaption];
  eventGate.resolve();
  await expect(ui("backfill-tracking")).toContainText("新增 1 张");
  await expect(ui("backfill-tracking")).toContainText("1 张还没有保存标签");
  expect(destinations).toEqual([
    "resolve danbooru",
    "danbooru full_body solo",
    "resolve danbooru",
    "danbooru full_body solo sky",
  ]);
  expect(posted?.sources[0]?.range.items?.map((x) => x.id)).toEqual(["33"]);
  await ui("backfill-return").click();
  await expect(ui("collect-omnibox")).toHaveValue("保留我的来源和关键词");
  expect(await ui("collect-site-pills").locator('[aria-pressed="true"]').allTextContents()).toEqual(sites);

  const scansBeforeReuse = scanRequests;
  await submitAgain();
  await expect(ui("backfill-tracking")).toContainText("新增 0 张");
  expect(scanRequests).toBe(scansBeforeReuse);
  await ui("backfill-return").click();
  await submitAgain();
  await expect(ui("backfill-tracking")).toContainText("新增 0 张");
  expect(scanRequests).toBe(scansBeforeReuse);
});

test("定向补采接受已索引的空闲扫描，并将失败扫描标记为未核实", async ({ page }) => {
  await setupDirectedBackfill(page, 1);
  const library = new FakeLibrary();
  const source = library.addSource({ name: "已索引来源", kind: "crawl_batch" });
  await library.install(page);
  let submissionCount = 0;
  let batchId = "";
  let submitted = false;
  let scanState: App["GalleryScanOperationResponse"]["state"] = "idle";
  let scanRequests = 0;
  let captionItems: App["CaptionListResponse"]["items"] = [];
  const addedCaption: App["CaptionItem"] = {
    asset_id: "idle-new",
    name: "idle-new",
    text: "",
    tags: ["tag"],
    version: "1",
    state: "normal",
  };
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/resolve", (req) => {
    const input = req.postDataJSON().input;
    return {
      body: {
        resolved_mode: "keyword",
        sources: [{
          id: "danbooru:search:33",
          site: "danbooru",
          kind: "search",
          query: input,
          label: input,
          default_mode: "explicit",
          unit_kind: "post",
          auto_enable: true,
        }],
        warnings: [],
        site_statuses: [],
      },
    };
  });
  await mockApi(page, "get", "/api/v1/collect/preview-capacity/{site}", { limit: 0 });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/browse", (req) => {
    const request = req.postDataJSON();
    return {
      body: {
        source: request.source,
        items: [{
          id: "33",
          title: "new 33",
          downloadable: true,
          local_state: "new",
          media_count: 1,
          url: "https://danbooru.donmai.us/posts/33",
        }],
        next_cursor: "",
        warnings: [],
      },
    };
  });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/collect/submit", () => {
    const submission = submissionCount++;
    submitted = true;
    if (submission === 0) {
      batchId = "idle-batch";
      scanState = "idle";
      captionItems = [addedCaption];
    } else {
      batchId = "failed-batch";
      scanState = "failed";
      captionItems = [];
    }
    return { body: { batch_id: batchId, queued_count: 1, queued_sources: 1, skipped_count: 0, reused_count: 0 } };
  });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/crawls", () => {
    if (!submitted) return { body: { items: [] } };
    const crawl: App["DatasetCrawlResponse"] = {
      batch_id: batchId,
      batch_status: "succeeded",
      created_at: 1,
      updated_at: 2,
      dataset_id: "ds1",
      error_code: "",
      state: "attached",
      root_id: "root",
    };
    return { body: { items: [crawl] } };
  });
  const root: App["DatasetRootResponse"] = {
    root_id: "root",
    dataset_id: "ds1",
    source_id: source.sourceId,
    source_kind: "crawl_batch",
    source_display_name: "已索引来源",
    name: "已索引来源",
    relative_path: "",
    origin: "crawl",
    recursive_asset_count: 1,
    available: true,
    directory_id: source.rootId,
    created_at: 1,
  };
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/roots", { items: [root] });
  await mockApi(page, "get", "/api/v1/gallery/sources/{source_id}/scan", () => {
    scanRequests++;
    const scan: App["GalleryScanOperationResponse"] = {
      source_id: source.sourceId,
      operation_id: scanState === "idle" ? null : `scan-${submissionCount}`,
      state: scanState,
      error_code: scanState === "failed" ? "scan_failed" : "",
      started_at: scanState === "idle" ? null : 1,
      finished_at: scanState === "idle" ? null : 2,
    };
    return { body: scan };
  });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/captions", () => ({
    body: {
      dataset_id: "ds1",
      etag: "v1",
      trigger_word: "",
      items: captionItems,
    },
  }));
  const ui = (id: string) => page.getByTestId(id);
  async function submitDirected() {
    await page.goto("/#/datasets/ds1/collect/online?q=full_body&kind=tag&site=pixiv");
    await ui("collect-resolve-btn").click();
    await page.locator('[data-collect-card="33"]').click();
    await ui("collect-submit-btn").click();
  }

  await page.clock.install();
  await submitDirected();
  await expect(ui("backfill-tracking")).toContainText("新增 1 张");
  await ui("backfill-return").click();
  submitted = false;
  batchId = "";
  captionItems = [addedCaption];
  await submitDirected();
  await expect(ui("backfill-tracking")).toContainText("暂时无法核对新增图片");
  expect(scanRequests).toBe(2);
  await page.clock.runFor(3_001);
  expect(scanRequests).toBe(2);
});

test("查找写回原盘只定位按钮，保留用户所在标注轨道", async ({ page }) => {
  await setup(page);
  const writes: string[] = [];
  page.on("request", (req) => {
    if (req.method() !== "GET" && req.url().includes("/captions")) writes.push(req.url());
  });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/captions", {
    dataset_id: "ds1",
    trigger_word: "sks",
    etag: "v1",
    items: [
      { asset_id: "a2-001", name: "1.png", state: "normal", text: "sks", tags: ["sks"], version: "v1", overlay: true },
    ],
  });
  const ui = (id: string) => page.getByTestId(id);
  await page.goto("/#/datasets/ds1/collect");
  await expect(page.locator('[data-nav="inspection"]')).toBeVisible();
  await locateFeature(page, "写回原盘", "打标");
  await expect(ui("tag-sync-gallery")).toBeFocused();
  await expect(ui("tag-sync-gallery-dialog")).toHaveCount(0);
  await ui("tag-view-mode").getByRole("button", { name: "自然语言" }).click();
  await expect(ui("tag-sync-gallery")).toContainText(".caption");
  await locateFeature(page, "write back", "打标");
  await expect(ui("tag-sync-gallery")).toBeFocused();
  await expect(ui("tag-sync-gallery")).toContainText(".caption");
  await expect(ui("tag-sync-gallery-dialog")).toHaveCount(0);
  expect(writes).toEqual([]);
});

async function inspectExcluded(page: Page, datasets: FakeDatasets, id: string, group: App["InspectionGroup"]) {
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/inspection", () => {
    const { member_count, stages } = datasets.funnel(id);
    const output = stages.at(-1)!.output;
    return { body: {
      member_count, output_count: output, sizes_known: output, tags_read: output,
      atlas_lens: "content" as const, atlas_status: "unavailable" as const, score_coverage_known: false,
      stages, groups: [group],
    } };
  });
  await page.goto(`/#/datasets/${id}/collect`);
  await page.getByTestId("virtual-grid").locator('[data-index="0"]').click();
  await page.keyboard.press("Control+i");
  await page.getByTestId(`inspection-${group.kind}`).click();
  return page.getByTestId("inspection-exclusions");
}

test("打标排除线索无需模型：跨页只显示本次检查中仍属该段和来源的成员，逐张恢复后保留原视图", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "复核", members: 205 });
  const members = datasets.datasets.get(id)!.members;
  for (const member of members) {
    member.decisions.push({ stage: "tag", decision: "exclude", origin: "user", reason: "antipattern" });
  }
  members[0]!.decisions[0]!.origin = "auto";
  members[1]!.decisions.push({ stage: "collect", decision: "exclude", origin: "user", reason: "" });
  delete members[2]!.decisions[0]!.origin;
  const modelRequests: string[] = [];
  page.on("request", (request) => {
    if (/\/tagger\/|\/stages\/tag\/run|\/captions\/from-tagger/.test(request.url())) modelRequests.push(request.url());
  });
  await datasets.install(page);
  const review = await inspectExcluded(page, datasets, id, {
    kind: "user", stage: "tag", count: 205, asset_ids: ["a2-001", "a2-002", "a2-003", "a2-204", "a2-205"],
  });
  await expect(review).toContainText("手动排除 · 打标");
  await expect(review.locator("li")).toHaveCount(2);
  await expect(review.locator("img")).toHaveCount(2);
  await expect(review).toContainText("复核-204.png");
  await expect(review).toContainText("复核-205.png");
  expect(datasets.decisions).toHaveLength(0);
  await review.getByRole("button", { name: "恢复 复核-204.png" }).click();
  await expect(review).toContainText("已在本阶段恢复 复核-204.png");
  await expect(review.locator("li")).toHaveCount(1);
  await expect(review.locator("li")).toContainText("复核-205.png");
  expect(datasets.decisions).toEqual([{ stage: "tag", decision: "clear", reason: "", asset_ids: ["a2-204"] }]);
  await review.getByRole("button", { name: "返回图片检查" }).click();
  await expect(page.getByTestId("inspection-user")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("ai-diagnostics")).toBeHidden();
  await expect(page).toHaveURL(new RegExp(`#/datasets/${id}/collect$`));
  await expect(page.getByTestId("virtual-grid").locator('[data-index="0"]')).toHaveAttribute("aria-selected", "true");
  await expect(page.getByTestId("stage-rail").locator('[data-stage="tag"] [data-count]')).toHaveText("1");
  expect(modelRequests).toEqual([]);
});

test("采集排除复核可重试，来源不可用或决定已变时不清除，恢复仅作用于原阶段", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "采集复核", members: 4 });
  const members = datasets.datasets.get(id)!.members;
  for (const member of members.slice(0, 3)) {
    member.decisions.push({ stage: "collect", decision: "exclude", origin: "user", reason: "" });
  }
  members[0]!.lifecycle_state = "trashed";
  members[2]!.decisions.push({ stage: "tag", decision: "exclude", origin: "user", reason: "antipattern" });
  // Override the first review read without intercepting the underlying collection grid.
  const matches = (url: URL) => url.pathname.endsWith("/members") && url.searchParams.get("decision") === "excluded";
  await datasets.install(page);
  await page.route(matches, (route) => route.fulfill({
    status: 503, json: { error: { code: "source_offline", message: "来源离线" } },
  }), { times: 1 });
  const review = await inspectExcluded(page, datasets, id, {
    kind: "user", stage: "collect", count: 3, asset_ids: members.slice(0, 3).map(({ asset_id }) => asset_id),
  });
  await expect(review.getByRole("alert")).toBeVisible();
  await review.getByRole("button", { name: "重试" }).click();
  await expect(review.locator("li")).toHaveCount(3);
  await expect(review.getByRole("button", { name: "恢复 采集复核-001.png" })).toBeDisabled();
  await expect(review).toContainText("原图不可用");
  members[1]!.decisions[0]!.origin = "auto";
  await review.getByRole("button", { name: "恢复 采集复核-002.png" }).click();
  await expect(review.getByRole("alert")).toContainText("这条记录已变更");
  await expect(review.locator('[data-asset="a2-002"]')).toHaveCount(0);
  expect(datasets.decisions).toHaveLength(0);
  await review.getByRole("button", { name: "恢复 采集复核-003.png" }).click();
  await expect(review.locator("li")).toHaveCount(1);
  expect(datasets.decisions).toEqual([{ stage: "collect", decision: "clear", reason: "", asset_ids: ["a2-003"] }]);
  expect(members[2]!.decisions).toEqual([{ stage: "tag", decision: "exclude", origin: "user", reason: "antipattern" }]);
});

test("导出排除复核翻页，失败不移除条目，自动排除显式保留后回到最后一页", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "导出复核", members: 25 });
  const members = datasets.datasets.get(id)!.members;
  for (const member of members) {
    member.decisions.push({ stage: "export", decision: "exclude", origin: "auto", reason: "review" });
  }
  await datasets.install(page);
  const review = await inspectExcluded(page, datasets, id, {
    kind: "auto", stage: "export", count: 25, asset_ids: members.map(({ asset_id }) => asset_id),
  });
  await expect(review).toContainText("自动排除 · 导出");
  await review.getByRole("button", { name: "下一页" }).click();
  const restore = review.getByRole("button", { name: "恢复 导出复核-025.png" });
  await expect(restore).toBeVisible();
  expect(datasets.decisions).toHaveLength(0);
  await page.route(`**/datasets/${id}/decisions`, (route) => route.fulfill({
    status: 503, json: { error: { code: "request_failed", message: "请求失败" } },
  }), { times: 1 });
  await restore.click();
  await expect(review.getByRole("alert")).toBeVisible();
  await expect(restore).toBeEnabled();
  await restore.click();
  await expect(review.locator("li").first()).toContainText("导出复核-001.png");
  await expect(review.getByRole("button", { name: "下一页" })).toHaveCount(0);
  expect(datasets.decisions).toEqual([{ stage: "export", decision: "approve", reason: "", asset_ids: ["a2-025"] }]);
});

test("排除线索定位自动去重和手动清洗，不提交决定或启动模型", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "原位核查", members: 12 });
  await datasets.install(page);
  const triage = new FakeTriage(datasets, id, {
    ready: ["clean", "dedup"],
    clean: [
      { asset: "a2-002", reasons: ["monochrome"] },
      { asset: "a2-012", reasons: ["rough"] },
    ],
    dedup: [
      { id: "g1", members: ["a2-001", "a2-002"], keep: ["a2-001"] },
      { id: "auto1", kind: "auto_exact", members: ["a2-011"], winner: "a2-006" },
    ],
  });
  await triage.install(page);
  await mockAtlasImages(page);
  await inspection(page);
  const ui = (name: string) => page.getByTestId(name);
  await page.goto("/#/datasets/" + id + "/collect");
  await page.locator('[data-nav="inspection"]').click();
  await ui("inspection-auto").click();
  await expect(ui("dedup-auto-group")).toBeVisible();
  await expect(ui("dedup-auto-group")).toHaveAttribute("data-group", "auto1");
  await page.keyboard.press("Control+i");
  await ui("inspection-user").click();
  await expect(ui("clean-deck").locator('[data-testid="deck-card"][data-index="1"]')).toHaveAttribute(
    "data-focused",
    "true",
  );
  expect(triage.applies).toHaveLength(0);
  expect(triage.runs).toHaveLength(0);
});

test("English compact settings keep login visible through default changes, edits and deletion", async ({ page }) => {
  await page.setViewportSize({ width: 880, height: 600 });
  await page.addInitScript(() => localStorage.setItem("ldos.locale", "en"));
  let list: App["AIService"][] = [
    local,
    {
      ...local,
      id: "api",
      name: "Relay",
      model: "relay-alias",
      defaults: [],
      template: "compatible",
      base_url: "https://relay.example",
      local: false,
      needs_key: true,
      has_key: true,
    },
  ];
  await mockApi(page, "get", "/api/v1/ai/services", () => ({ body: { items: list } }));
  await mockApi(page, "post", "/api/v1/ai/services/{provider_id}/default", (req) => {
    expect(req.postDataJSON()).toEqual({ capability: "text", revision: 1 });
    list = [
      { ...list[0], defaults: [] },
      { ...list[1], defaults: ["text"] },
    ];
    return { body: list[1] };
  });
  await mockApi(page, "post", "/api/v1/ai/services", (req) => {
    const body = req.postDataJSON();
    expect(body.key).toBeUndefined();
    expect(body.id).toBe("api");
    list[1] = { ...list[1], model: body.model, revision: 2 };
    return { body: list[1] };
  });
  await mockApi(page, "delete", "/api/v1/ai/services/{provider_id}", (req) => {
    expect(req.url()).toMatch(/\/api\?revision=2$/);
    list = [list[0]];
    return { body: { deleted: true } };
  });
  const ui = (name: string) => page.getByTestId(name);
  await page.goto("/#/settings/ai");
  await expect(ui("ai-chatgpt-login")).toBeInViewport();
  const row = ui("ai-service-row").filter({ hasText: "Relay" });
  await row.getByTestId("service-default").click();
  await expect(row.getByTestId("service-default")).toHaveCount(0);
  await row.getByTestId("service-edit").click();
  await expect(ui("service-key")).toHaveValue("");
  await expect(ui("service-editor")).not.toContainText(/JSON|polling|protocol|mask mode/i);
  await ui("service-address").fill("https://other.example");
  await expect(ui("service-discover")).toBeDisabled();
  await ui("service-address").fill("https://relay.example");
  await ui("service-model").fill("changed-alias");
  await screenshot(page, "compact-en");
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(880);
  await ui("service-save").click();
  await expect(row).toContainText("changed-alias");
  await row.getByTestId("service-delete").click();
  await row.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(row).toHaveCount(0);
  await expect(ui("ai-chatgpt-login")).toBeVisible();
  await expect(ui("ai-text-card")).toContainText("small-local");
});
