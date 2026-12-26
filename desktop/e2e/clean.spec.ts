import type { Page } from "@playwright/test";

import { FakeDatasets } from "./fixtures/datasets";
import { mockInstall, mockModelsBackend, type ModelItem } from "./fixtures/settings";
import { expect, test } from "./fixtures/test";
import { FakeTriage, TRIAGE_MODELS, type FakeTriageInit } from "./fixtures/triage";

// 24 张图里标出 4 张，其中一张同时命中黑白与草稿，仍只需确认一次。
const FLAGS: FakeTriageInit["clean"] = [
  { asset: "a2-002", reasons: ["monochrome"] },
  { asset: "a2-005", reasons: ["rough"] },
  { asset: "a2-009", reasons: ["monochrome", "rough"] },
  { asset: "a2-013", reasons: ["filter_character"] },
];

async function setup(page: Page, init: FakeTriageInit = {}, models?: ModelItem[]) {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "角色 A", members: 24 });
  await datasets.install(page);
  const triage = new FakeTriage(datasets, id, { clean: FLAGS, ...init });
  await triage.install(page);
  if (models) await mockModelsBackend(page, { models: () => models });
  await page.goto(`/#/datasets/${id}/clean`);
  return triage;
}

const removed = (page: Page) => page.getByTestId("stage-rail").locator('[data-stage="clean"] [data-removed]');
const card = (page: Page, index: number) => page.getByTestId("clean-deck").locator(`[data-testid="deck-card"][data-index="${index}"]`);

test("单张清洗印样按画布放大，保留数据集采用版本的修订号", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Revised", members: 1 });
  const member = datasets.datasets.get(id)!.members[0]!;
  member.thumbnail_url = `/api/v1/datasets/${id}/assets/${member.asset_id}/thumbnail?size=256&rev=7`;
  await datasets.install(page);
  await new FakeTriage(datasets, id, {
    ready: ["clean"], clean: [{ asset: member.asset_id, reasons: ["rough"] }],
  }).install(page);
  await page.setViewportSize({ width: 1440, height: 1024 });
  await page.goto(`/#/datasets/${id}/clean`);
  await expect(card(page, 0).locator("img")).toHaveAttribute("src", /\/datasets\/ds1\/assets\/a2-001\/thumbnail\?size=1024&rev=7$/);
});

test("舒适密度下整批八张原亮度完整显示，确认数量跟随选择和末批", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.addInitScript(() => localStorage.setItem("ldos.density", "comfortable"));
  await setup(page, {
    ready: ["clean"],
    clean: Array.from({ length: 10 }, (_, i) => ({
      asset: `a2-${String(i + 1).padStart(3, "0")}`,
      reasons: ["monochrome", "rough"],
    })),
  });

  const deck = page.getByTestId("clean-deck");
  const cards = deck.getByTestId("deck-card");
  const adopt = page.getByTestId("clean-adopt");
  await expect(cards).toHaveCount(8);
  await expect(adopt).toBeInViewport({ ratio: 1 });
  await expect(adopt).toContainText("保留 0 · 排除 8");
  await expect(adopt).toContainText("下一组");
  const sheet = await cards.evaluateAll((buttons) => buttons.map((button) => {
    const image = button.querySelector("img")!;
    const caption = button.querySelector('[data-testid="deck-caption"]')!;
    const style = getComputedStyle(image);
    return {
      row: button.getBoundingClientRect().top,
      fit: style.objectFit,
      opacity: style.opacity,
      outside: image.getBoundingClientRect().bottom <= caption.getBoundingClientRect().top,
    };
  }));
  expect(new Set(sheet.map((item) => item.row)).size).toBe(2);
  for (const proof of sheet) expect(proof).toMatchObject({ fit: "contain", opacity: "1", outside: true });
  await page.keyboard.press("8");
  await expect(cards.last()).toHaveAttribute("data-focused", "true");
  await expect(cards.last()).toBeInViewport({ ratio: 1 });
  await expect(adopt).toContainText("保留 1 · 排除 7");
  await page.keyboard.press("Enter");
  await expect(adopt).toContainText("保留 0 · 排除 2");
  await expect(adopt).toContainText("确认本组");
  await expect(adopt).not.toContainText("下一组");
});

test("英文舒适密度的小窗口同时显示首尾印样和提交栏", async ({ page }) => {
  await page.setViewportSize({ width: 880, height: 680 });
  await page.addInitScript(() => {
    localStorage.setItem("ldos.locale", "en");
    localStorage.setItem("ldos.density", "comfortable");
  });
  await setup(page, {
    ready: ["clean"],
    clean: Array.from({ length: 8 }, (_, i) => ({ asset: `a2-00${i + 1}`, reasons: ["monochrome", "rough"] })),
  });
  await expect(page.getByTestId("clean-adopt")).toContainText("Keep 0 · Exclude 8");
  await page.keyboard.press("8");
  await expect(card(page, 7)).toHaveAttribute("data-focused", "true");
  await expect(card(page, 7)).toHaveAccessibleDescription(/Monochrome.*Rough/);
  await expect(card(page, 0)).toBeInViewport({ ratio: 1 });
  await expect(card(page, 7)).toBeInViewport({ ratio: 1 });
  await expect(page.getByTestId("clean-deckbar")).toBeInViewport({ ratio: 1 });
  await expect(page.getByTestId("clean-adopt")).toContainText("Keep 1 · Exclude 7");
});

test("按默认勾选运行清洗，标记的图逐批确认：留下两张、剔除两张", async ({ page }) => {
  const triage = await setup(page);

  // 直接显示独立的过滤开关，默认勾选黑白和草稿。
  const options = page.getByTestId("clean-options");
  await expect(page.getByRole("heading", { name: "清洗选项" })).toBeVisible();
  await expect(options.getByTestId("clean-preset")).toHaveCount(0);
  await expect(options.getByTestId("clean-filter_monochrome")).toHaveAttribute("aria-checked", "true");
  await expect(options.getByTestId("clean-filter_sketch")).toHaveAttribute("aria-checked", "true");
  await expect(options.getByTestId("clean-filter_character")).toHaveAttribute("aria-checked", "false");
  await expect(options.getByTestId("clean-filter_monochrome")).toHaveAccessibleDescription(/黑白|单色|CPU/);
  await expect(options.getByTestId("clean-filter_sketch")).toHaveAccessibleDescription(/若同时命中黑白和草稿.*只需确认一次/);
  await expect(options.getByTestId("clean-tech-filter_monochrome")).not.toHaveAttribute("open", "");
  await options.getByTestId("clean-tech-filter_monochrome").locator("summary").click();
  await expect(options.getByTestId("clean-tech-filter_monochrome")).toContainText(/mobilenetv3_large_100_dist.*0\.50/);
  await options.getByTestId("clean-tech-filter_sketch").locator("summary").click();
  await expect(options.getByTestId("clean-tech-filter_sketch")).toContainText(/completeness_mobilenetv3_v2\.2_dist\.onnx.*384 × 384/);
  await expect(options.getByText(/CCIP/)).toHaveCount(0);
  await page.getByTestId("triage-run").click();

  expect(triage.runs).toEqual([
    {
      stage: "clean",
      body: {
        options: { filter_monochrome: true, filter_sketch: true, filter_character: false, reference_asset_ids: [] },
      },
    },
  ]);

  // 一批 4 张，都带着原因，默认剔除。
  await expect(page.getByTestId("clean-counter")).toHaveText("第 1 / 1 组");
  await expect(page.getByTestId("clean-progress")).toHaveText("标记 4 张 · 待定 4 张");
  await expect(page.getByTestId("clean-deck").getByTestId("deck-card")).toHaveCount(4);
  await expect(card(page, 0).getByTestId("clean-reason-chip")).toHaveText("黑白");
  await expect(card(page, 1).getByTestId("clean-reason-chip")).toHaveText("草稿");
  await expect(card(page, 2).getByTestId("clean-reason-chip")).toHaveText(["黑白", "草稿"]);
  for (const index of [0, 1, 2, 3]) await expect(card(page, index)).not.toHaveAttribute("data-kept", "true");

  // 3、4 改成保留，Enter 提交：剔除 1、2 两张。
  await page.keyboard.press("3");
  await page.keyboard.press("4");
  await expect(card(page, 2)).toHaveAttribute("data-kept", "true");
  await expect(card(page, 3)).toHaveAttribute("data-kept", "true");
  await page.keyboard.press("Enter");

  await expect(page.getByText("保留 2 张 · 排除 2 张")).toBeVisible();
  expect(triage.applies.at(-1)?.body.groups).toEqual([
    { group_id: "clean:a2-002", keep: [] },
    { group_id: "clean:a2-005", keep: [] },
    { group_id: "clean:a2-009", keep: ["a2-009"] },
    { group_id: "clean:a2-013", keep: ["a2-013"] },
  ]);
  await expect(removed(page)).toHaveText("−2");
  await expect(page.getByTestId("clean-done")).toBeVisible();
  await expect(page.getByTestId("clean-done")).toContainText("保留 22 张，已排除 2 张");
  await expect(page.getByTestId("clean-adopt")).toBeDisabled();
  await expect(page.getByTestId("clean-progress")).toHaveText("标记 4 张 · 待定 0 张");
  await expect(card(page, 0).getByTestId("deck-card-verdict")).toHaveText("已排除");

  // 用 Toast 上的撤销按钮撤回。
  await page.getByRole("button", { name: "撤销" }).last().click();
  await expect(page.getByText("已撤销 4 组")).toBeVisible();
  await expect(removed(page)).toHaveCount(0);
});

test("清洗前直接按图片推荐参考图，两个入口均使用默认推荐数量", async ({ page }) => {
  await setup(page);
  const requests: unknown[] = [];
  await page.route("**/clean/recommend-anchors", async (route) => {
    requests.push(route.request().postDataJSON());
    const ids = ["a2-001", "a2-002"];
    await route.fulfill({ json: {
      asset_ids: ids,
      recommended_asset_ids: ids,
      clusters_covered: [0, 1],
      total_clusters: 2,
      recommendations: ids.map((asset_id, index) => ({
        asset_id, rank: index + 1, score: 0.9, reason: index ? "cluster_coverage" : "core_medoid",
        components: { medoid: 0.85, resolution: 1 },
      })),
    } });
  });
  await page.getByTestId("clean-filter_character").click();
  await page.getByTestId("clean-recommend-anchors").click();
  await expect(page.getByTestId("clean-references")).toHaveText("参考图 2 张");
  await page.getByTestId("clean-references").click();
  await expect(page.getByTestId("clean-recommended-item")).toHaveCount(2);
  await page.getByTestId("clean-references-recommend").click();
  await expect.poll(() => requests).toEqual([{}, {}]);
});
test("按开启的清洗选项安装独立模型", async ({ page }) => {
  const models = TRIAGE_MODELS.map<ModelItem>((item) =>
    item.key === "monochrome" || item.key === "completeness" ? { ...item, status: "missing", installed_bytes: 0 } : item,
  );
  const installs: string[][] = [];
  await mockInstall(page, ({ keys }) => {
    installs.push(keys);
    return { body: { items: models, started: [] } };
  });
  await setup(page, {}, models);

  const gate = page.getByTestId("model-gate");
  await expect(gate.locator("[data-gate-model]")).toHaveText([/^monochrome\b/, /^completeness\b/]);
  await expect(page.getByTestId("triage-run")).toBeDisabled();

  await page.getByTestId("clean-filter_monochrome").click();
  await expect(gate.locator("[data-gate-model]")).toHaveText([/^completeness\b/]);
  await expect(page.getByTestId("clean-filter_sketch")).not.toHaveAccessibleDescription(/若同时命中/);

  await page.getByTestId("clean-filter_monochrome").click();
  await page.getByTestId("clean-filter_sketch").click();
  await expect(gate.locator("[data-gate-model]")).toHaveText([/^monochrome\b/]);
  await gate.getByRole("button", { name: "安装缺失模型" }).click();
  await expect.poll(() => installs).toEqual([["monochrome"]]);
});

test("按原因筛选；重新运行只提交独立勾选的角色筛选和参考图", async ({ page }) => {
  const triage = await setup(page, { ready: ["clean"] });
  await expect(page.getByTestId("clean-deck").getByTestId("deck-card")).toHaveCount(4);

  await page.getByTestId("clean-reason").getByRole("button", { name: "黑白" }).click();
  await expect(page.getByTestId("clean-deck").getByTestId("deck-card")).toHaveCount(2);
  await expect(card(page, 1).getByTestId("clean-reason-chip")).toHaveText(["黑白", "草稿"]);
  await page.getByTestId("clean-reason").getByRole("button", { name: "草稿" }).click();
  await expect(page.getByTestId("clean-deck").getByTestId("deck-card")).toHaveCount(2);
  await expect(card(page, 0).getByTestId("clean-reason-chip")).toHaveText("草稿");
  await expect(card(page, 1).getByTestId("clean-reason-chip")).toHaveText(["黑白", "草稿"]);
  await page.getByTestId("clean-reason").getByRole("button", { name: "不像角色" }).click();
  await expect(page.getByTestId("clean-deck").getByTestId("deck-card")).toHaveCount(1);

  // 两个默认开关都可以关闭；至少要选一个过滤器。
  await page.getByTestId("clean-rerun").click();
  await page.getByTestId("triage-cancel").click();
  await expect(page.getByTestId("clean-toolbar")).toBeVisible();
  expect(triage.runs).toEqual([]);
  await page.getByTestId("clean-rerun").click();
  await page.getByTestId("clean-filter_monochrome").click();
  await page.getByTestId("clean-filter_sketch").click();
  await expect(page.getByTestId("clean-options").getByText(/completeness_mobilenetv3/)).toHaveCount(0);
  await expect(page.getByTestId("clean-run-issue")).toBeVisible();
  await expect(page.getByTestId("triage-run")).toBeDisabled();

  // 角色筛选可以单独开启，但要先选参考图。
  await page.getByTestId("clean-filter_character").click();
  await expect(page.getByTestId("clean-filter_character")).toHaveAccessibleDescription(/参考图|角色一致/);
  await page.getByTestId("clean-tech-filter_character").locator("summary").click();
  await expect(page.getByTestId("clean-tech-filter_character")).toContainText(/CCIP.*384 × 384.*0\.35/);
  await expect(page.getByTestId("clean-run-issue")).toHaveText("角色筛选需要先选参考图。");
  await expect(page.getByTestId("triage-run")).toBeDisabled();

  // 从数据集里挑两张参考图。
  await page.getByTestId("clean-references").click();
  const dialog = page.getByTestId("clean-references-dialog");
  await dialog.getByTestId("clean-reference").nth(0).click();
  await dialog.getByTestId("clean-reference").nth(1).click();
  await dialog.getByTestId("clean-references-done").click();
  await expect(page.getByTestId("clean-references")).toHaveText("参考图 2 张");
  await expect(page.getByTestId("clean-run-issue")).toHaveCount(0);
  await expect(page.getByTestId("triage-run")).toBeEnabled();
  await page.getByTestId("triage-run").click();
  await expect.poll(() => triage.runs).toEqual([
    {
      stage: "clean",
      body: {
        options: { filter_monochrome: false, filter_sketch: false, filter_character: true, reference_asset_ids: ["a2-001", "a2-002"] },
      },
    },
  ]);
});
