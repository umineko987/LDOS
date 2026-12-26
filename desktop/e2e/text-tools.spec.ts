import type { Page } from "@playwright/test";
import type { components } from "../src/lib/api/schema";
import { mockApi, errorEnvelope } from "./fixtures/api";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeCaptions } from "./fixtures/captions";
import { FakeTagger } from "./fixtures/tagger";
import { mockAtlasImages } from "./fixtures/atlas";
import { expect, test } from "./fixtures/test";

type Schema = components["schemas"];
const service: Schema["AIService"] = {
  id: "text",
  capabilities: ["text"],
  defaults: ["text"],
  revision: 4,
  name: "Studio",
  base_url: "http://127.0.0.1:11434",
  model: "studio-test",
  template: "ollama",
  has_key: false,
  needs_key: false,
  local: true,
  stream: true,
  can_choose_stream: true,
  system_proxy: false,
  unit_price: 0.02,
  currency: "USD",
};
async function setup(page: Page, available = true) {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Studio", members: 8, trigger_word: "sks", config: { tag_blacklist: ["rain"] } });
  await datasets.install(page);
  await mockAtlasImages(page);
  const captions = new FakeCaptions(datasets);
  const tagger = new FakeTagger();
  const records = Array.from({ length: 8 }, (_, i) => ({
    asset_id: "a2-00" + (i + 1),
    name: "Photo " + (i + 1),
    tags: [],
    state: i === 7 ? "blank" : "normal",
    version: "v1",
    text: i === 7 ? "" : i < 3 ? "The rain falls." : "Sunny day.",
  }));
  for (const r of records) {
    captions.set(r.asset_id, "sks, sky, hat");
    tagger.score(r.asset_id, { hat: 0.8 });
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await mockApi(page, "get", "/api/v1/ai/services", { items: available ? [service] : [] });
  await page.route(
    (url) => url.pathname.endsWith("/captions") && url.searchParams.get("track") === "prose",
    (route) => route.fulfill({ json: { items: records, dataset_id: id, etag: "prose", trigger_word: "sks" } }),
  );
  await page.route(
    (url) => url.pathname.endsWith("/caption-batches") && url.searchParams.get("track") === "prose",
    (route) => route.fulfill({ json: { items: [] } }),
  );
  await page.goto("/#/datasets/" + id + "/tag");
  await page.getByTestId("tag-view-mode").waitFor();
  return (testId: string) => page.getByTestId(testId);
}

test("无模型时两件工具都只显示配置引导，不干扰本机标签整理", async ({ page }) => {
  const ui = await setup(page, false);
  await ui("tag-view-mode").locator('[data-value="studio"]').click();
  await expect(ui("studio-frequency")).toContainText("hat");
  await ui("audit-open").click();
  await expect(ui("text-setup")).toContainText("不发送图片");
  await expect(ui("text-setup").getByRole("link")).toHaveAttribute("href", /settings\/ai/);
  await page.keyboard.press("Escape");
  await ui("tag-view-mode").locator('[data-value="prose"]').click();
  await ui("rewrite-open").click();
  await expect(ui("text-setup")).toBeVisible();
  await expect(ui("rewrite-run")).toHaveCount(0);
});

test("改写范围排除空描述，停止后不再发请求，恢复只处理等待项，失败单独重试", async ({ page }) => {
  const ui = await setup(page);
  const calls: Schema["AIRewriteRequest"][] = [];
  let release!: () => void;
  const blocked = new Promise<void>((done) => (release = done));
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/ai/rewrite", async (request) => {
    const body = request.postDataJSON();
    calls.push(body);
    if (calls.length === 2) await blocked;
    if (calls.length === 4)
      return { status: 409, body: errorEnvelope("refused", "refused", { code: "refused", stop_batch: false }) };
    return { body: { text: body.asset_id === "a2-005" ? "Sunny day." : "Revised caption." } };
  });
  await ui("tag-view-mode").locator('[data-value="prose"]').click();
  await ui("prose-review").click();
  await ui("rewrite-open").click();
  await expect(ui("rewrite-count")).toHaveText("3");
  await ui("rewrite-scope").selectOption("current");
  await expect(ui("rewrite-count")).toHaveText("1");
  await ui("rewrite-scope").selectOption("all");
  await expect(ui("rewrite-count")).toHaveText("7");
  await ui("rewrite-preset").selectOption("custom");
  await ui("rewrite-instruction").fill("Use 60 words.");
  await ui("text-preferences").uncheck();
  await expect(ui("rewrite-dialog")).toContainText("0.14");
  await ui("rewrite-run").click();
  await expect(ui("rewrite-progress")).toContainText("1 / 7");
  await expect.poll(() => calls.length).toBe(2);
  await ui("rewrite-stop").click();
  release();
  await expect(ui("rewrite-notice")).toContainText("已停止");
  await expect(ui("rewrite-row").first().locator("ins").first()).toContainText("Revised");
  await page.keyboard.press("Escape");
  await ui("rewrite-open").click();
  await expect(ui("rewrite-run")).toContainText("剩余 6 条");
  expect(calls).toHaveLength(2);
  await ui("rewrite-run").click();
  await expect(ui("rewrite-summary")).toContainText("改动 5 · 无变化 1 · 失败 1");
  expect(calls).toHaveLength(8);
  await ui("rewrite-retry").click();
  await expect(ui("rewrite-summary")).toContainText("改动 6 · 无变化 1 · 失败 0");
  expect(calls).toHaveLength(9);
  expect(calls.at(-1)?.asset_id).toBe(calls[3]?.asset_id);
  for (const call of calls) {
    expect(call).toMatchObject({
      instruction: "Use 60 words.",
      provider_id: "text",
      provider_revision: 4,
      include_preferences: false,
    });
    expect(call.asset_id).not.toBe("a2-008");
  }
});

test("改写按服务端策略停批，计费不明或连接中断时也不继续发送", async ({ page }) => {
  const ui = await setup(page);
  const calls: string[] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/ai/rewrite", (request) => {
    calls.push(request.postDataJSON().asset_id);
    switch (calls.length) {
      case 1:
        return { body: { text: "First revision." } };
      case 2:
        return { status: 409, body: errorEnvelope("plan_disabled", "", { code: "plan_disabled", stop_batch: true }) };
      case 3:
        return { status: 409, body: errorEnvelope("refused", "", { code: "refused", stop_batch: false, uncertain: true }) };
      default:
        return { status: 503, body: errorEnvelope("network_error", "") };
    }
  });
  await ui("tag-view-mode").locator('[data-value="prose"]').click();
  await ui("rewrite-open").click();
  await ui("rewrite-scope").selectOption("all");
  await ui("rewrite-run").click();
  await expect(ui("rewrite-notice")).toContainText("已停止改写");
  await expect(ui("rewrite-run")).toContainText("剩余 5 条");
  expect(calls).toHaveLength(2);
  await ui("rewrite-run").click();
  await expect(ui("rewrite-notice")).toContainText("可能已送达并计费");
  await expect(ui("rewrite-run")).toContainText("剩余 4 条");
  expect(calls).toHaveLength(3);
  await ui("rewrite-run").click();
  await expect(ui("rewrite-notice")).toContainText("连接已中断");
  await expect(ui("rewrite-notice")).toContainText("可能已送达并计费");
  await expect(ui("rewrite-run")).toContainText("剩余 3 条");
  expect(new Set(calls).size).toBe(4);
  await expect(ui("rewrite-summary")).toContainText("改动 1 · 无变化 0 · 失败 3");
});

test("窄窗口从查找功能打开改写工具，泄漏词仅随命中项发出", async ({ page }) => {
  await page.setViewportSize({ width: 1024, height: 700 });
  const ui = await setup(page);
  const calls: Schema["AIRewriteRequest"][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/ai/rewrite", (request) => {
    calls.push(request.postDataJSON());
    return { body: { text: "Kept scene." } };
  });
  await page.keyboard.press("Control+k");
  await ui("command-palette").getByRole("combobox").fill("rewrite");
  await ui("command-palette").getByRole("option", { name: /批量改写/ }).click();
  await expect(ui("rewrite-dialog")).toBeVisible();
  expect(calls).toEqual([]);
  await ui("rewrite-preset").selectOption("leakage");
  await ui("rewrite-run").click();
  await expect(ui("rewrite-summary")).toContainText("改动 7");
  expect(calls[0]?.leakage_terms).toEqual(["rain"]);
  expect(calls.at(-1)?.leakage_terms).toBeUndefined();
  expect(await ui("rewrite-dialog").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test("整集审计保留全角逗号，预览、写入和撤销只处理完整标签", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Audit", members: 2, trigger_word: "sks" });
  await datasets.install(page);
  await mockAtlasImages(page);
  const captions = new FakeCaptions(datasets);
  const tagger = new FakeTagger();
  captions.set("a2-001", "sks, 海，岸, 海, 岸");
  captions.set("a2-002", "sks, 海, 岸, hat");
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await mockApi(page, "get", "/api/v1/ai/services", { items: [service] });
  const preview: Schema["AITagAuditPreview"] = {
    images: 2, total_tags: 4, analyzed_tags: 4, unreadable: 0, snapshot: "current",
    goal: { kind: "character", trigger_word: "sks" },
  };
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/ai/tag-audit", preview);
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/ai/tag-audit", {
    preview, items: [{ tag: "海，岸", decision: "remove", reason: "重复", count: 1 }],
  });

  const ui = (name: string) => page.getByTestId(name);
  await page.goto(`/#/datasets/${id}/tag`);
  await ui("tag-view-mode").locator('[data-value="studio"]').click();
  await ui("studio-query").fill("hat");
  await expect(ui("studio-count")).toHaveAttribute("data-count", "1");
  await ui("virtual-grid").locator('[data-index="0"]').click();
  await ui("audit-open").click();
  await expect(ui("tag-audit")).toContainText("不受当前筛选或选区限制");
  await ui("audit-start").click();
  const row = ui("audit-results").locator('[data-tag="海，岸"]');
  await row.locator("input").check();
  await row.locator('[data-action="focus"]').click();
  await expect(ui("evidence-filter")).toBeVisible();
  await ui("studio-inspector-toggle").click();
  await expect(ui("studio-tags-all").locator('[data-tag="海，岸"]')).toBeVisible();
  await ui("evidence-filter-back").click();
  await expect(ui("studio-query")).toHaveValue("hat");
  await expect(ui("virtual-grid").locator('[data-index="0"]')).toHaveAttribute("aria-selected", "true");
  await ui("audit-open").click();
  await expect(row.locator("input")).toBeChecked();
  await ui("audit-delete").click();
  await expect(ui("studio-op-tags").locator("li")).toHaveText(["海，岸"]);
  await expect(ui("studio-op-stats")).toHaveAttribute("data-changes", "1");
  await expect(ui("studio-op-dialog").getByTestId("studio-write-scope")).toContainText("Audit");
  await expect(ui("studio-op-apply")).toHaveText("仅更新本集 1 张标注");
  await ui("studio-op-apply").click();
  await expect(ui("studio-op-dialog")).toBeHidden();
  const exact = {
    asset_ids: ["a2-001"], expected_versions: { "a2-001": "v1" },
    ops: [{ op: "remove", tags: ["海，岸"] }],
  };
  expect(captions.requests.map(({ body }) => body)).toMatchObject([
    { ...exact, dry_run: true }, { ...exact, dry_run: false },
  ]);
  expect(captions.tags("a2-001")).toEqual(["sks", "海", "岸"]);
  expect(captions.tags("a2-002")).toEqual(["sks", "海", "岸", "hat"]);
  await ui("studio-undo").click();
  await expect.poll(() => captions.tags("a2-001")).toEqual(["sks", "海，岸", "海", "岸"]);
});

test("取消重新分析时保留上一轮建议，已选标签和未发送的指令均可继续使用", async ({ page }) => {
  const ui = await setup(page);
  const preview: Schema["AITagAuditPreview"] = {
    images: 8,
    total_tags: 2,
    analyzed_tags: 2,
    unreadable: 0,
    snapshot: "current",
    goal: { kind: "character", trigger_word: "sks" },
  };
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/ai/tag-audit", preview);
  let release!: () => void;
  const delayed = new Promise<void>((done) => (release = done));
  let count = 0;
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/ai/tag-audit", async () => {
    if (++count === 2) await delayed;
    return { body: { preview, items: [{ tag: "hat", decision: "keep" as const, reason: "换装控制", count: 888 }] } };
  });
  await ui("tag-view-mode").locator('[data-value="studio"]').click();
  await ui("audit-open").click();
  await ui("audit-start").click();
  const row = ui("audit-results").locator('[data-tag="hat"]');
  await expect(row).toContainText("8 张图");
  await row.locator("input").check();
  await ui("audit-adjust").click();
  await ui("audit-instruction").fill("保留帽子");
  await ui("audit-start").click();
  await expect.poll(() => count).toBe(2);
  await ui("audit-stop").click();
  release();
  await expect(ui("audit-start")).toBeEnabled();
  await expect(ui("audit-instruction")).toHaveValue("保留帽子");
  await page.keyboard.press("Escape");
  await ui("audit-open").click();
  await expect(row.locator("input")).toBeChecked();
  expect(count).toBe(2);
});
