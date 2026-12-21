import type { Page } from "@playwright/test";

import { errorEnvelope, mockApi } from "./fixtures/api";
import { mockAtlasImages, readyAtlas } from "./fixtures/atlas";
import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { job, mockJobs } from "./fixtures/jobs";
import { FakeTagger, WD_MODEL } from "./fixtures/tagger";
import { expect, test } from "./fixtures/test";

// 打标段：拖阈值 → 频率表和「会改变几张」即时更新 → 预览写入（dry-run）→ 写入 → toast 撤销。

const TOTAL = 12;
// 第 i 张图 hat 的分数：默认阈值 0.35 时 9 张（i ≥ 3）有 hat，调到 0.50 后 6 张（i ≥ 6）。
const HAT = [0.2, 0.25, 0.3, 0.36, 0.4, 0.45, 0.5, 0.55, 0.6, 0.65, 0.7, 0.75];

const assetId = (index: number) => `a2-${String(index + 1).padStart(3, "0")}`;

let tagger: FakeTagger;
let captions: FakeCaptions;

test.beforeEach(async ({ page }) => {
  const datasets = new FakeDatasets();
  datasets.add({ name: "tags", members: TOTAL, trigger_word: "sks" });
  await datasets.install(page);
  tagger = new FakeTagger();
  captions = new FakeCaptions(datasets);
  for (let index = 0; index < TOTAL; index += 1) {
    tagger.score(assetId(index), { "1girl": 0.97, solo: 0.9, hat: HAT[index]!, long_hair: 0.2 });
    captions.set(assetId(index), "sks, 1girl, solo");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
});

function changed(page: Page) {
  return page.getByTestId("tag-changed");
}

function frequencyRow(page: Page, tag: string) {
  return page.getByTestId("tag-frequency").locator(`[data-tag="${tag}"]`);
}

test("拖阈值实时更新频率和改动数，预览后写入，toast 撤销", async ({ page }) => {
  await page.goto("/#/datasets/ds1/tag");
  await expect(page.getByTestId("tag-scores")).toContainText(`已生成 ${TOTAL} 张的打标结果`);

  // 默认阈值 0.35：9 张会加上 hat。
  await expect(changed(page)).toHaveAttribute("data-count", "9");
  await expect(frequencyRow(page, "hat")).toHaveAttribute("data-count", "9");
  await expect(frequencyRow(page, "hat")).toHaveAttribute("data-delta", "9");
  await expect(page.getByTestId("tag-trigger")).toContainText("sks");

  // 键盘把 general 从 0.35 调到 0.50。
  const slider = page.getByTestId(`tag-threshold-${WD_MODEL.key}-general`);
  await slider.getByRole("slider").focus();
  for (let step = 0; step < 15; step += 1) await page.keyboard.press("ArrowRight");
  await expect(slider).toHaveAttribute("data-value", "0.50");
  await expect(changed(page)).toHaveAttribute("data-count", "6");
  await expect(frequencyRow(page, "hat")).toHaveAttribute("data-count", "6");
  await expect(page.getByTestId("tag-samples").locator("li")).toHaveCount(6);

  // 预览写入：后端 dry-run 的统计，阈值只带改过的那个。
  await page.getByTestId("tag-write").click();
  const dialog = page.getByTestId("tag-write-dialog");
  await expect(dialog.getByTestId("tag-write-stats")).toHaveAttribute("data-changes", "6");
  await expect(dialog.getByTestId("tag-write-samples").locator("li")).toHaveCount(6);
  const preview = captions.requests.find((request) => request.path === "from-tagger");
  expect(preview?.body).toMatchObject({
    models: [WD_MODEL.key],
    mode: "merge",
    thresholds: { [WD_MODEL.key]: { general: 0.5 } },
    categories: ["character", "general"],
    dry_run: true,
  });

  await dialog.getByTestId("tag-write-apply").click();
  await expect(dialog).toBeHidden();
  const toast = page.locator("[data-sonner-toast]").filter({ hasText: "已写入 6 张标注" });
  await expect(toast).toBeVisible();
  expect(captions.tags(assetId(11))).toEqual(["sks", "1girl", "solo", "hat"]);
  expect(captions.tags(assetId(5))).toEqual(["sks", "1girl", "solo"]);
  // 写完重新拉 caption：按同样的阈值已经没有要改的了。
  await expect(changed(page)).toHaveAttribute("data-count", "0");
  await expect(page.getByTestId("tag-no-changes")).toBeVisible();
  const next = page.getByRole("link", { name: "进入图谱" });
  await expect(next).toHaveAttribute("href", /#\/datasets\/ds1\/atlas$/);

  await toast.getByRole("button", { name: "撤销" }).click();
  await expect(page.locator("[data-sonner-toast]").filter({ hasText: "已撤销，恢复了 6 张" })).toBeVisible();
  expect(captions.tags(assetId(11))).toEqual(["sks", "1girl", "solo"]);
  await expect(changed(page)).toHaveAttribute("data-count", "6");
  await expect(next).toHaveCount(0);
});

test("确认框说明预览不冻结，反馈以实际写入数为准", async ({ page }) => {
  await page.goto("/#/datasets/ds1/tag");
  await page.getByTestId("tag-write").click();
  const dialog = page.getByTestId("tag-write-dialog");
  await expect(dialog).toContainText("仅写入本数据集的私有标注层");
  await expect(dialog).toContainText("冲突项将自动跳过且不覆盖");
  await expect(dialog.getByTestId("tag-write-stats")).toHaveText("预览时，12 张中预计改动 9 张");
  captions.set(assetId(11), "sks, 1girl, solo, hat");
  await dialog.getByRole("button", { name: "确认写入" }).click();
  await expect(page.locator("[data-sonner-toast]")).toContainText("已写入 8 张标注");
  expect(captions.requests.filter((request) => request.path === "from-tagger").map((request) => request.body)).toMatchObject([
    { dry_run: true },
    { dry_run: false },
  ]);
});

test("阶段停止请求只带本页显示的推理任务 ID", async ({ page }) => {
  const shown = job({ id: "tagger:shown", kind: "tagger.tag", ref: { dataset_id: "ds1" }, current: 2, total: 12 });
  await mockJobs(page, [
    job({ id: "tagger:prepare", kind: "tagger.prepare", ref: { dataset_id: "ds1" }, current: 7, total: 10 }),
    job({ id: "tagger:other", kind: "tagger.tag", ref: { dataset_id: "ds2" }, current: 3, total: 8 }),
    shown,
  ]);
  const stopped: (string | null)[] = [];
  await mockApi(page, "post", "/api/v1/tagger/cancel", (request) => {
    stopped.push(new URL(request.url()).searchParams.get("job_id"));
    return { body: { phase: "failed" } };
  });
  await page.goto("/#/datasets/ds1/tag");
  const scores = page.getByTestId("tag-scores");
  await expect(scores).toContainText("正在打标 2 / 12");
  await scores.getByRole("button", { name: "停止" }).click();
  await expect.poll(() => stopped).toEqual([shown.id]);
});

test("待打标的图先开始打标；写入方式和类别影响预览", async ({ page }) => {
  for (let index = 0; index < 4; index += 1) tagger.unscored.add(assetId(index));
  // 上次运行被应用退出打断（后端启动时标成 failed / interrupted）。
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/stage-runs", {
    items: [
      {
        run_id: "r1",
        dataset_id: "ds1",
        stage: "tag",
        status: "failed",
        error_code: "interrupted",
        ref_id: "",
        input_digest: "",
        stats: {},
        created_at: 1_760_000_000,
        updated_at: 1_760_000_100,
        finished_at: 1_760_000_100,
      },
    ],
  });
  await page.goto("/#/datasets/ds1/tag");
  await expect(page.getByTestId("tag-scores")).toContainText(`${TOTAL} 张里有 4 张待打标`);
  await expect(page.getByTestId("tag-interrupted")).toContainText("上次打标时应用退出了");
  // 没分数的 4 张里有 3 张本来会加 hat：现在只算 i ≥ 4 的 8 张。
  await expect(changed(page)).toHaveAttribute("data-count", "8");

  await page.getByRole("button", { name: "开始打标", exact: true }).click();
  await expect.poll(() => tagger.runs).toEqual([{ models: [WD_MODEL.key] }]);

  // 覆盖：触发词保留，打标结果整体替换。只勾 character 时 general 标签都被换掉。
  await page.getByTestId("tag-mode").getByRole("button", { name: "覆盖" }).click();
  await page.getByTestId("tag-categories").locator('[data-category="general"]').click();
  await expect(changed(page)).toHaveAttribute("data-count", "8");
  await expect(frequencyRow(page, "1girl")).toHaveAttribute("data-delta", "-8");
});

test("展示创作者友好模型说明并支持类型感知提纯一键加入黑名单", async ({ page }) => {
  // 1girl/solo 受构图偏差保护不建议剔除；添加固有特征 blue_eyes 触发角色提纯建议。
  for (let index = 0; index < TOTAL; index += 1) {
    tagger.score(assetId(index), { "1girl": 0.97, solo: 0.9, blue_eyes: 0.96, hat: HAT[index]!, long_hair: 0.2 });
    captions.set(assetId(index), "sks, 1girl, solo, blue eyes");
  }
  await page.goto("/#/datasets/ds1/tag");
  await expect(page.getByTestId("tag-models")).toContainText("WD ViT v3");
  const tech = page.getByTestId("tag-models-tech");
  await expect(tech).toBeVisible();
  await tech.locator("summary").click();
  await expect(tech).toContainText(WD_MODEL.key);

  const distill = page.getByTestId("tag-distill-summary");
  await expect(distill).toBeVisible();
  await expect(distill).toContainText("角色标签整理建议");
  await expect(distill).toContainText("blue eyes");

  await page.getByTestId("tag-distill-blacklist").click();
  await expect(page.locator("[data-sonner-toast]").filter({ hasText: "已将" })).toBeVisible();
  await expect(page.getByTestId("tag-distill-blacklist")).toHaveCount(0);
});

test("双模型漏标按每张图自己的门槛显示，补标只写勾选的图", async ({ page }) => {
  const second = "wd-convnext-v3";
  tagger.models.push({ ...WD_MODEL, key: second });
  const atlas = readyAtlas();
  atlas.items = atlas.items!.slice(0, 5).map((item, i) => ({ ...item, asset_id: assetId(i), cluster: 0 }));
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/atlas", atlas);
  await mockAtlasImages(page);
  for (let i = 0; i < 5; i++) {
    if (i < 3) captions.set(assetId(i), "sks, 1girl, solo, hat");
    tagger.score(assetId(i), { hat: [0.9, 0.85, 0.78, 0.49886, 0.2][i]! });
    tagger.score(assetId(i), { hat: [0.8, 0.7, 0.6, 0.34, 0.31][i]! }, second);
  }
  await page.goto("/#/datasets/ds1/tag");
  await page.getByRole("checkbox", { name: second }).click();
  const slider = page.getByTestId(`tag-threshold-${WD_MODEL.key}-general`);
  await slider.getByRole("slider").focus();
  for (let i = 0; i < 15; i++) await page.keyboard.press("ArrowRight");
  await expect(slider).toHaveAttribute("data-value", "0.50");
  await page.getByTestId("tag-view-mode").getByRole("button", { name: "标签工作室" }).click();
  await page.getByTestId("studio-distill-open").click();
  await page.locator('[data-repair-tag="hat"]').click();
  const list = page.getByTestId("studio-repair-list");
  await expect(list.locator("[data-repair-asset]")).toHaveCount(2);
  await expect(list).toContainText("0.49886 < 0.50");
  await expect(list).toContainText("0.31 < 0.35");
  await list.getByRole("checkbox").first().click();
  await page.getByTestId("studio-repair-confirm").click();
  await expect(page.getByTestId("studio-repair-dialog")).toBeHidden();
  expect(captions.tags(assetId(3))).toContain("hat");
  expect(captions.tags(assetId(4))).not.toContain("hat");
});

async function mockPrivateCaptions(page: Page) {
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/captions", {
    dataset_id: "ds1", trigger_word: "sks", etag: "v1",
    items: Array.from({ length: TOTAL }, (_, i) => ({
      asset_id: assetId(i), name: `${i}.png`, state: "normal" as const,
      text: "sks", tags: ["sks"], version: "v1", overlay: true,
    })),
  });
}

test("写回复核保留跨页选择，预览过期则清空，未勾选的文件不提交", async ({ page }) => {
  await mockPrivateCaptions(page);
  const applied: string[][] = [];
  const pages: string[] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/captions/sync-to-gallery", (request) => {
    const { dry_run, preview_token, review_page = 0, approved_review_ids } = request.postDataJSON();
    if (!dry_run) {
      applied.push(approved_review_ids);
      if (applied.length === 1) return { status: 409, body: errorEnvelope("sync_preview_changed", "changed") };
    } else if (preview_token) {
      pages.push(preview_token);
    }
    const written = dry_run ? 0 : approved_review_ids.length;
    return { body: {
      dataset_id: "ds1", dry_run, preview_token: applied.length ? "v2" : "v1",
      samples: [], skipped: [], conflicts: [], failed: [], target_directories: [],
      stats: { total: TOTAL, overlay: TOTAL, changed: written, new: 0, skipped: 7 - written, unchanged: TOTAL - 7, written, conflicts: 0, failed: 0 },
      review: dry_run ? {
        total: 7, page: review_page, pages: 2,
        items: (review_page ? [6] : [0, 1, 2, 3, 4, 5]).map((i) => ({
          asset_id: assetId(i), target_path: `/pictures/${i}.txt`, before: i === 6 ? null : "hand_edited", after: "dataset, solo",
          reason: i === 6 ? "target_changed" as const : "unknown_base" as const,
        })),
      } : undefined,
    } };
  });
  await page.goto("/#/datasets/ds1/tag");
  await page.getByTestId("tag-sync-gallery").click();
  const dialog = page.getByTestId("tag-sync-gallery-dialog");
  const confirm = dialog.getByTestId("tag-sync-gallery-confirm");
  const first = dialog.getByRole("checkbox", { name: "允许写回 /pictures/0.txt" });
  await expect(confirm).toBeDisabled();
  await first.click();
  await dialog.getByRole("button", { name: "下一页" }).click();
  await expect(dialog).toContainText("文件不存在");
  await dialog.getByRole("checkbox", { name: "允许写回 /pictures/6.txt" }).click();
  await expect(dialog.getByTestId("tag-sync-gallery-stats")).toContainText("覆盖 1 个 .txt 文件，新建 1 个，跳过 5 份");
  await dialog.getByRole("button", { name: "上一页" }).click();
  await expect(first).toBeChecked();
  await confirm.click();
  await expect(dialog.getByRole("alert")).toContainText("本次勾选已清除");
  await dialog.getByRole("button", { name: "重新预览" }).click();
  await expect(first).not.toBeChecked();
  await expect(confirm).toBeDisabled();
  await first.click();
  await confirm.click();
  await expect(dialog).toBeHidden();
  expect(pages).toEqual(["v1", "v1"]);
  expect(applied).toEqual([[assetId(0), assetId(6)], [assetId(0)]]);
});
