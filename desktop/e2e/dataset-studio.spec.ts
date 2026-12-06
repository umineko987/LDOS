import type { Page } from "@playwright/test";

import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeExports } from "./fixtures/exports";
import { FakeTagger, WD_MODEL } from "./fixtures/tagger";
import { expect, test } from "./fixtures/test";

const TOTAL = 6;
const assetId = (index: number) => `a2-${String(index + 1).padStart(3, "0")}`;
const cell = (page: Page, index: number) => page.getByTestId("virtual-grid").locator(`[data-index="${index}"]`);
const toast = (page: Page, text: string) => page.locator("[data-sonner-toast]").filter({ hasText: text });

test("打标写入后直达标签工作室，自动继承 6 色词表、安全批量/逐张编辑与撤销", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "studio-ds", members: TOTAL, trigger_word: "sks" });
  await datasets.install(page);

  const tagger = new FakeTagger();
  tagger.models[0] = {
    ...WD_MODEL,
    categories: ["rating", "character", "copyright", "artist", "general", "meta"],
    default_thresholds: { rating: 0, character: 0.5, copyright: 0.5, artist: 0.5, general: 0.35, meta: 0.5 },
    tags: [
      ["general", "rating"],
      ["sensitive", "rating"],
      ["hatsune_miku", "character"],
      ["vocaloid", "copyright"],
      ["ask_(askzy)", "artist"],
      ["1girl", "general"],
      ["hat", "general"],
      ["highres", "meta"],
    ],
  };

  const captions = new FakeCaptions(datasets);
  for (let index = 0; index < TOTAL; index += 1) {
    tagger.score(assetId(index), {
      "1girl": 0.95,
      hat: index < 4 ? 0.8 : 0.1,
      hatsune_miku: index < 2 ? 0.9 : 0.1,
      vocaloid: 0.9,
      highres: 0.9,
    });
    captions.set(assetId(index), "sks, 1girl, ask_(askzy)");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);

  const forbiddenCalls: string[] = [];
  await page.route((url) => /\/api\/v1\/gallery\/(sources\/|file-operations\/trash)/.test(url.pathname), (route) => {
    forbiddenCalls.push(route.request().url());
    return route.abort();
  });

  await page.goto(`/#/datasets/${id}/tag`);
  await expect(page.getByTestId("tag-scores")).toContainText(`已生成 ${TOTAL} 张的打标结果`);

  // 写入 tagger caption 后出现「去标签工作室精修」按钮。
  await page.getByTestId("tag-write").click();
  await page.getByTestId("tag-write-dialog").getByTestId("tag-write-apply").click();
  await expect(page.getByTestId("tag-open-studio")).toBeVisible();
  await page.getByTestId("tag-open-studio").click();

  await expect(page.getByTestId("studio")).toHaveAttribute("data-dataset", id);
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", String(TOTAL));
  await expect(page.getByTestId("studio-gallery-status")).toHaveCount(0);
  await expect(page.getByTestId("studio-reviewed")).toHaveCount(0);

  // 自动继承 6 色词表：character / copyright / artist / general 无需手工映射即按类别着色与分组。
  const frequency = page.getByTestId("studio-frequency");
  await expect(frequency.locator('[data-category="character"] [data-tag="hatsune miku"]')).toBeVisible();
  await expect(frequency.locator('[data-category="copyright"] [data-tag="vocaloid"]')).toBeVisible();
  await expect(frequency.locator('[data-category="artist"] [data-tag="ask_(askzy)"]')).toBeVisible();
  await expect(frequency.locator('[data-category="general"] [data-tag="hat"]')).toHaveAttribute("data-count", "4");

  // cat:character 类别筛选可用。
  const query = page.getByTestId("studio-query");
  await query.fill("cat:character");
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "2");
  await query.fill("");
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", String(TOTAL));

  // 全选并批量删除 hat（走数据集 /captions/ops，不含图库保留按钮）。
  await cell(page, 0).click();
  await page.keyboard.press("ControlOrMeta+a");
  await expect(page.getByTestId("studio-approve")).toHaveCount(0);
  await page.getByTestId("studio-tags-partial").locator('[data-tag="hat"] [data-action="remove"]').click();
  const opDialog = page.getByTestId("studio-op-dialog");
  await expect(opDialog.getByTestId("studio-op-stats")).toHaveAttribute("data-changes", "4");
  await opDialog.getByTestId("studio-op-apply").click();
  await expect(opDialog).toBeHidden();
  expect(captions.tags(assetId(0))).not.toContain("hat");

  // 撤销批量操作。
  await page.getByTestId("studio-undo").click();
  await expect(toast(page, "已撤销，恢复了 4 张")).toBeVisible();
  expect(captions.tags(assetId(0))).toContain("hat");

  // 逐张校对视图：不显示图库保留/回收按钮，支持单张加标签并用 Z 撤销。
  await cell(page, 0).click();
  await page.keyboard.press("Enter");
  const triage = page.getByTestId("studio-triage");
  await expect(triage).toBeVisible();
  await expect(page.getByTestId("studio-triage-approve")).toHaveCount(0);
  await expect(page.getByTestId("studio-gallery-trash")).toHaveCount(0);
  await page.keyboard.press("t");
  const add = page.getByTestId("studio-triage-add");
  await add.fill("smile");
  await add.press("Enter");
  await expect(page.getByTestId("studio-triage-tags").locator('[data-tag="smile"]')).toBeVisible();
  await page.locator('[aria-label="逐张校对"]').focus();
  await page.keyboard.press("z");
  await expect(page.getByTestId("studio-triage-tags").locator('[data-tag="smile"]')).toHaveCount(0);

  expect(forbiddenCalls).toEqual([]);
});

test("尚未运行打标时直接切到标签工作室：优雅降级且不崩溃", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "no-tagger", members: 3, trigger_word: "sks" });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  for (let index = 0; index < 3; index += 1) {
    tagger.unscored.add(assetId(index));
    captions.set(assetId(index), "sks, 1girl, watermark");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);

  // 模拟真实后端尚未运行打标时的空词表响应。
  await page.route(`**/api/v1/datasets/${id}/tagger/candidates**`, (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        dataset_id: id,
        floor: 0.01,
        models: [{ ...WD_MODEL, tags: [] }],
        items: {},
        stats: { total: 3, ok: 0, missing_scores: 3, decode_error: 0, unreadable: 0, unavailable: 0 },
      }),
    }),
  );

  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").getByRole("button", { name: "标签工作室" }).click();

  await expect(page.getByTestId("studio")).toBeVisible();
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "3");
  await expect(page.getByTestId("studio-frequency").locator('[data-category="general"] [data-tag="watermark"]')).toBeVisible();

  await page.getByTestId("studio-query").fill("cat:character");
  await expect(page.getByTestId("studio-query-errors")).toContainText("暂无打标词表");
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "3");
});

test("数据集标签工作室黑名单持久化到 config 并与导出页同步", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "blacklist-sync", members: 3, trigger_word: "alice" });
  await datasets.install(page);
  const exports = new FakeExports(datasets, id);
  await exports.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  for (let index = 0; index < 3; index += 1) {
    tagger.score(assetId(index), { "1girl": 0.9, hat: 0.8 });
    captions.set(assetId(index), "alice, 1girl, watermark");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);

  const patchBodies: unknown[] = [];
  await page.route(`**/api/v1/datasets/${id}`, async (route) => {
    if (route.request().method() === "PATCH") patchBodies.push(route.request().postDataJSON());
    await route.fallback();
  });

  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").getByRole("button", { name: "标签工作室" }).click();
  await expect(page.getByTestId("studio-blacklist-sync")).toBeVisible();

  const watermarkRow = page.getByTestId("studio-frequency").locator('[data-tag="watermark"]');
  await watermarkRow.getByRole("button", { name: "把 watermark 加进黑名单" }).click();
  await expect(page.getByTestId("studio-blacklist")).toContainText("watermark");
  await expect.poll(() => patchBodies.at(-1)).toEqual({ config: { tag_blacklist: ["watermark"] } });

  // 跳到导出页：黑名单自动同步自 dataset.config.tag_blacklist。
  await page.getByTestId("tag-studio-export").click();
  await expect(page.getByTestId("export-blacklist")).toHaveValue("watermark");
  await expect(page.getByTestId("export-blacklist-hint")).toBeVisible();
  await page.getByTestId("export-target").fill("/home/me/train");
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-plan")).toBeVisible();
  expect(exports.requests.at(-1)).toMatchObject({ dry_run: true, tag_blacklist: ["watermark"] });
});

test("特征提纯视图：保护触发词、支持一键黑名单与批量从标注移除", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "distill-ds", kind: "character", members: 4, trigger_word: "sks" });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  for (let index = 0; index < 4; index += 1) {
    tagger.score(assetId(index), { "1girl": 0.95, blue_eyes: 0.94, smile: index < 2 ? 0.8 : 0.1 });
    captions.set(assetId(index), index < 2 ? "sks, 1girl, blue eyes, smile, watermark" : "sks, 1girl, blue eyes, watermark");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);

  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").getByRole("button", { name: "标签工作室" }).click();
  await expect(page.getByTestId("studio-distill-open")).toBeVisible();
  await page.getByTestId("studio-distill-open").click();

  const pane = page.getByTestId("studio-distill-pane");
  await expect(pane).toBeVisible();
  await expect(pane.locator('[data-distill-tag="sks"] [role="checkbox"]')).toBeDisabled();
  // 1girl 属于主体人数构图保护项，不自动建议剔除；固有特征 blue eyes 与干扰项 watermark 会被建议清理。
  await expect(pane.locator('[data-distill-tag="1girl"]')).toHaveAttribute("data-bias-guard", "true");
  await expect(pane.locator('[data-distill-tag="blue eyes"]')).toHaveAttribute("data-recommended", "true");
  await expect(pane.locator('[data-distill-tag="watermark"]')).toHaveAttribute("data-recommended", "true");

  // 取消勾选 blue eyes，只保留 watermark 批量从标注移除。
  await pane.locator('[data-distill-tag="blue eyes"] [role="checkbox"]').click();
  await page.getByTestId("studio-distill-remove").click();
  const opDialog = page.getByTestId("studio-op-dialog");
  await expect(opDialog).toBeVisible();
  await expect(opDialog.getByTestId("studio-op-tags")).toHaveValue("watermark");
  await expect(opDialog.getByTestId("studio-op-stats")).toHaveAttribute("data-changes", "4");
  await opDialog.getByTestId("studio-op-apply").click();
  await expect(opDialog).toBeHidden();
  expect(captions.tags(assetId(0))).not.toContain("watermark");

  // 仅选建议后，一键将剩余建议标签加入黑名单。
  await page.getByTestId("studio-distill-reset").click();
  await page.getByTestId("studio-distill-blacklist").click();
  await expect(page.getByTestId("studio-blacklist")).toContainText("blue eyes");
});
