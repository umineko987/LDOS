import type { Page } from "@playwright/test";

import { errorEnvelope, mockApi } from "./fixtures/api";
import { mockAtlasImages, readyAtlas } from "./fixtures/atlas";
import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { job, mockJobs, sseBody } from "./fixtures/jobs";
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

test("首次打标先生成候选，再预览，不自动写入标注", async ({ page }) => {
  for (let index = 0; index < TOTAL; index += 1) tagger.unscored.add(assetId(index));
  await page.goto("/#/datasets/ds1/tag");
  const run = page.getByTestId("tag-run");
  const preview = page.getByTestId("tag-write");
  await expect(run).toHaveClass(/\bbg-gold\b/);
  await expect(preview).toHaveCount(0);
  await expect(page.getByTestId("tag-no-changes")).toHaveCount(0);
  await run.click();
  await expect.poll(() => tagger.runs.length).toBe(1);

  // FakeTagger 没有完成事件。重新进入时，页面也应依据当前候选，而非本次任务或写入历史。
  await page.reload();
  await expect(page.getByTestId("tag-run-hint")).toContainText("只生成候选标签，不会自动写入标注");
  await expect(page.getByTestId("tag-preview-status")).toContainText("预计改动 9 张");
  await expect(preview).toHaveClass(/\bbg-gold\b/);
  await expect(preview).toBeEnabled();
  expect(captions.requests).toEqual([]);
});

test("合并估算为零仍允许用快捷键核对实际改动", async ({ page }) => {
  for (let index = 0; index < TOTAL; index += 1) {
    captions.set(assetId(index), "sks, 1girl, solo, hat");
    captions.previous.set(assetId(index), ["1girl", "solo", "hat"]);
  }
  await page.goto("/#/datasets/ds1/tag");
  await expect(page.getByTestId("tag-preview-status")).toContainText("预计改动 0 张");
  await expect(page.getByTestId("tag-write")).toBeEnabled();
  await page.keyboard.press("ControlOrMeta+Enter");
  // 只有后端知道 hat 是之前的模型写入的，低于阈值的 3 张会移除它。
  await expect(page.getByTestId("tag-write-stats")).toHaveAttribute("data-changes", "3");
  await expect(page.getByTestId("tag-write-apply")).toBeEnabled();
});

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
  await expect(page.getByTestId("tag-preview-status")).toContainText("预计改动 0 张");
  const next = page.getByRole("link", { name: "进入图谱" });
  await expect(next).toHaveAttribute("href", /#\/datasets\/ds1\/atlas$/);

  await toast.getByRole("button", { name: "撤销" }).click();
  await expect(page.locator("[data-sonner-toast]").filter({ hasText: "已撤销，恢复了 6 张" })).toBeVisible();
  expect(captions.tags(assetId(11))).toEqual(["sks", "1girl", "solo"]);
  await expect(changed(page)).toHaveAttribute("data-count", "6");
  await expect(next).toHaveCount(0);
});

test("预览后样例以外的标注版本改变，整批停止并重新预览，确认后才写入", async ({ page }) => {
  await page.goto("/#/datasets/ds1/tag");
  await page.getByTestId("tag-write").click();
  const dialog = page.getByTestId("tag-write-dialog");
  const confirm = dialog.getByTestId("tag-write-apply");
  await expect(dialog).toContainText("仅写入本数据集的私有标注层");
  await expect(dialog.getByTestId("tag-write-stats")).toHaveText("预览时，12 张中预计改动 9 张");
  captions.set(assetId(11), "sks, 1girl, solo, hat");
  await confirm.click();
  await expect(dialog).toContainText("尚未写入");
  await expect(dialog.getByTestId("tag-write-stats")).toHaveAttribute("data-changes", "8");
  expect(captions.batches).toHaveLength(0);
  expect(captions.tags(assetId(3))).not.toContain("hat");
  expect(captions.requests.map(({ body }) => body)).toMatchObject([
    { dry_run: true, expected_versions: { [assetId(11)]: "v1" } },
    { dry_run: false, preview_token: expect.any(String) },
    { dry_run: true, expected_versions: { [assetId(11)]: "v2" } },
  ]);
  await confirm.click();
  await expect(page.locator("[data-sonner-toast]")).toContainText("已写入 8 张标注");
  expect(captions.tags(assetId(3))).toContain("hat");
  expect(captions.requests.at(-1)?.body).toMatchObject({ dry_run: false, expected_versions: { [assetId(11)]: "v2" } });
});

test("部分打标预览打开时推理完成，旧确认失效，重新核对新增图片", async ({ page }) => {
  const last = assetId(11);
  tagger.unscored.add(last);
  const active = job({ id: "tagger:partial", kind: "tagger.tag", ref: { dataset_id: "ds1" }, current: 11, total: TOTAL });
  await mockJobs(page, [active]);
  const done = Promise.withResolvers<void>();
  await page.route((url) => url.pathname === "/api/v1/events", async (route) => {
    await done.promise;
    const finished = { ...active, current: TOTAL, status: "succeeded", updated_at: active.updated_at + 1, finished_at: active.updated_at + 1 };
    await route.fulfill({ contentType: "text/event-stream", body: sseBody([{ event: "job.updated", id: "e-1", data: { job: finished } }]) });
  }, { times: 1 });
  await page.goto("/#/datasets/ds1/tag");
  await page.getByTestId("tag-write").click();
  const dialog = page.getByTestId("tag-write-dialog");
  await expect(dialog.getByTestId("tag-write-stats")).toHaveAttribute("data-changes", "8");
  await expect(dialog).toContainText("跳过 1 张");
  tagger.unscored.delete(last);
  tagger.score(last, { hat: 0.99 });
  done.resolve();
  await expect(dialog.getByRole("alert")).toContainText("请重新预览");
  await expect(dialog.getByTestId("tag-write-apply")).toHaveCount(0);
  await dialog.getByRole("button", { name: "重新预览" }).click();
  await expect(dialog.getByTestId("tag-write-stats")).toHaveAttribute("data-changes", "9");
  expect(captions.requests.map(({ body }) => body)).toMatchObject([{ dry_run: true }, { dry_run: true }]);
  await dialog.getByTestId("tag-write-apply").click();
  await expect(dialog).toBeHidden();
  expect(captions.tags(last)).toContain("hat");
});

test("没有推送时分数变化也不能套用旧确认，即使改动张数相同", async ({ page }) => {
  await page.goto("/#/datasets/ds1/tag");
  await page.getByTestId("tag-write").click();
  const dialog = page.getByTestId("tag-write-dialog");
  const samples = dialog.getByTestId("tag-write-samples");
  await expect(samples).toContainText("hat");
  tagger.score(assetId(3), { smile: 0.95 });
  await dialog.getByTestId("tag-write-apply").click();
  await expect(samples).toContainText("smile");
  await expect(dialog.getByTestId("tag-write-stats")).toHaveAttribute("data-changes", "9");
  expect(captions.batches).toHaveLength(0);
  expect(captions.requests.map(({ body }) => body)).toMatchObject([{ dry_run: true }, { dry_run: false }, { dry_run: true }]);
  await dialog.getByTestId("tag-write-apply").click();
  await expect(dialog).toBeHidden();
  expect(captions.tags(assetId(3))).toContain("smile");
  expect(captions.tags(assetId(3))).not.toContain("hat");
});

test("预览缺少令牌时不能写入，重新预览后可恢复", async ({ page }) => {
  await page.route("**/captions/from-tagger", (route) => route.fulfill({ json: {
    dataset_id: "ds1", dry_run: true, batch_id: null, samples: [], conflicts: [], skipped: [], failed: [],
    stats: { total: 12, changed: 9, new: 0, unchanged: 3, skipped: 0, conflicts: 0, written: 0, failed: 0 },
  } }), { times: 1 });
  await page.goto("/#/datasets/ds1/tag");
  await page.getByTestId("tag-write").click();
  const dialog = page.getByTestId("tag-write-dialog");
  await expect(dialog.getByRole("alert")).toContainText("无法确认本次写入范围");
  await expect(dialog.getByTestId("tag-write-apply")).toHaveCount(0);
  await dialog.getByRole("button", { name: "重新预览" }).click();
  await expect(dialog.getByTestId("tag-write-apply")).toBeEnabled();
  expect(captions.requests.map(({ body }) => body)).toMatchObject([{ dry_run: true }]);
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
  await expect(page.getByTestId("tag-run")).toHaveClass(/\bbg-gold\b/);
  await expect(page.getByTestId("tag-write")).toBeEnabled();
  await expect(page.getByTestId("tag-write")).not.toHaveClass(/\bbg-gold\b/);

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

test("工作室区分私有编辑与两轨原盘写回，跳过不等于一致，反馈按实际结果", async ({ page }) => {
  await mockPrivateCaptions(page);
  const applied: unknown[] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/captions/sync-to-gallery", (request) => {
    const track = new URL(request.url()).searchParams.get("track") ?? "tags";
    const { dry_run, preview_token } = request.postDataJSON();
    if (!dry_run) applied.push({ track, preview_token });
    const changed = track === "prose" ? 2 : 0;
    const created = track === "prose" ? 1 : 0;
    return { body: {
      dataset_id: "ds1", dry_run, preview_token: `preview-${track}`, samples: [],
      target_directories: dry_run && track === "prose" ? ["/pictures/A", "/pictures/B"] : [],
      stats: {
        total: TOTAL, overlay: TOTAL, changed, new: created, skipped: 1, unchanged: TOTAL - changed - created - 1,
        written: dry_run ? 0 : 1, conflicts: dry_run ? 0 : 1, failed: dry_run ? 0 : 1,
      },
      skipped: [{ asset_id: assetId(0), reason: "pair_conflict" }],
      conflicts: dry_run ? [] : [{ asset_id: assetId(1), reason: "version_conflict" }],
      failed: dry_run ? [] : [{ asset_id: assetId(2), reason: "io_error" }],
    } };
  });
  await page.goto("/#/datasets/ds1/tag");
  const views = page.getByTestId("tag-view-mode");
  const sync = page.getByTestId("tag-sync-gallery");
  const dialog = page.getByTestId("tag-sync-gallery-dialog");
  const confirm = dialog.getByTestId("tag-sync-gallery-confirm");
  await views.getByRole("button", { name: "标签工作室" }).click();
  await expect(page.getByTestId("tag-edit-scope")).toContainText("只保存到本数据集，不改原盘");
  await sync.click();
  await expect(dialog).toContainText("同名 .txt 文件，不改 .caption 描述");
  await expect(dialog.getByTestId("tag-sync-gallery-stats")).toContainText("跳过 1 份");
  await expect(confirm).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();

  await views.getByRole("button", { name: "自然语言" }).click();
  await expect(page.getByTestId("tag-edit-scope")).toBeVisible();
  await sync.click();
  await expect(dialog).toContainText("同名 .caption 文件，不改 .txt 标签");
  await expect(dialog).toContainText("预计覆盖 2 个 .caption 文件，新建 1 个");
  await expect(dialog.getByTestId("tag-sync-directories").locator("li")).toHaveText(["/pictures/A", "/pictures/B"]);
  await expect(dialog).toContainText("冲突的文件会跳过");
  await confirm.click();
  await expect(page.locator("[data-sonner-toast]")).toContainText("原盘 .caption 文件：已写回 1 个，跳过 1 个，冲突 1 个，失败 1 个");
  expect(applied).toEqual([{ track: "prose", preview_token: "preview-prose" }]);
});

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
