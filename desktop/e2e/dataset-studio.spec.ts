import type { Page } from "@playwright/test";

import { errorEnvelope, mockApi } from "./fixtures/api";
import { mockAtlasImages, readyAtlas } from "./fixtures/atlas";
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
  await page.setViewportSize({ width: 1280, height: 800 });
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "studio-ds", members: TOTAL, trigger_word: "sks" });
  await datasets.install(page);
  await page.route("**/datasets/*/assets/*/content", (route) => route.fulfill({
    contentType: "image/svg+xml", body: '<svg xmlns="http://www.w3.org/2000/svg" width="720" height="960"><rect width="720" height="960" fill="silver"/></svg>',
  }));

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
  const grid = page.getByTestId("virtual-grid");
  await expect.poll(async () => Number(await grid.getAttribute("data-columns"))).toBeGreaterThanOrEqual(4);
  await expect(page.getByTestId("studio-inspector")).toBeHidden();
  const before = await cell(page, 0).boundingBox();
  await cell(page, 0).click();
  await page.keyboard.press("ControlOrMeta+a");
  await expect(page.getByTestId("studio-selection")).toContainText("已选 6 张");
  expect(await cell(page, 0).boundingBox()).toEqual(before);
  await page.getByTestId("studio-inspector-toggle").click();
  await expect(page.getByTestId("studio-inspector-title")).toHaveAttribute("data-count", String(TOTAL));
  await expect(page.getByTestId("studio-approve")).toHaveCount(0);
  await page.getByTestId("studio-tags-partial").locator('[data-tag="hat"] [data-action="remove"]').click();
  const opDialog = page.getByTestId("studio-op-dialog");
  await expect(opDialog.getByTestId("studio-op-stats")).toHaveAttribute("data-changes", "4");
  const scope = opDialog.getByTestId("studio-write-scope");
  await expect(scope).toHaveAttribute("data-kind", "dataset");
  await expect(scope).toContainText("studio-ds");
  await expect(scope).toContainText("原盘和已导出的副本不变");
  await expect(opDialog.getByTestId("studio-op-apply")).toHaveText("仅更新本集 4 张标注");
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
  const image = page.getByTestId("studio-canvas").locator("img");
  await expect.poll(() => image.evaluate((el) => (el as HTMLImageElement).naturalHeight)).toBe(960);
  await expect(image).toHaveCSS("object-fit", "contain");
  await expect(image).toHaveCSS("opacity", "1");
  const art = (await image.boundingBox())!;
  expect(art.height).toBeGreaterThanOrEqual(500);
  expect(art.width / art.height).toBeCloseTo(0.75, 2);
  await expect(page.getByTestId("studio-frequency")).toBeHidden();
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

test("自然语言逐图对照，冲突时保留原稿，按新版本保存并筛选空缺", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "prose", members: 2, config: { brief: { annotationTarget: "prose" }, tag_blacklist: ["blue_eyes"] } });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  captions.set(assetId(0), "sks, 1girl");
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  let item = { asset_id: assetId(0), name: "a.png", state: "normal", tags: [], text: "Original", version: "v1", overlay: false };
  const missing = { ...item, asset_id: assetId(1), name: "b.png", state: "missing", text: "" };
  const writes: unknown[] = [];
  const sync: boolean[] = [];
  await page.route((url) => url.pathname.startsWith(`/api/v1/datasets/${id}/caption`) && url.searchParams.get("track") === "prose", (route) => {
    const request = route.request();
    if (request.url().includes("sync-to-gallery")) {
      const dry = request.postDataJSON().dry_run;
      sync.push(dry);
      if (!dry) expect(request.postDataJSON().preview_token).toBe("preview-1");
      return route.fulfill({ json: {
        preview_token: "preview-1",
        stats: { overlay: 1, new: 0, changed: 1, skipped: 0, conflicts: 0, failed: 0, written: dry ? 0 : 1 },
        samples: [{ asset_id: item.asset_id, before: ["Elsewhere"], after: [item.text] }],
      } });
    }
    if (request.method() === "PUT") {
      writes.push(request.postDataJSON());
      if (writes.length === 1) {
        item = { ...item, text: "Elsewhere", version: "v2" };
        return route.fulfill({ status: 409, json: errorEnvelope("caption_version_conflict", "conflict") });
      }
      item = { ...item, version: "v3", text: request.postDataJSON().text, overlay: true };
      return route.fulfill({ json: { caption: item, batch_id: "p" } });
    }
    if (request.url().includes("caption-batches")) return route.fulfill({ json: { items: [] } });
    return route.fulfill({ json: { dataset_id: id, etag: item.version, trigger_word: "", items: [item, missing] } });
  });
  await page.goto(`/#/datasets/${id}/tag`);
  const editor = page.getByTestId("prose-editor");
  const save = page.getByTestId("prose-save");
  await expect(editor).toHaveValue("Original");
  await expect(page.getByTestId("prose-tags")).toHaveText("sks, 1girl");
  const text = "  Blue eyes, brown hair.\nSecond_line!  ";
  await editor.fill(text);
  await expect(page.getByTestId("prose-warning")).toContainText("Blue eyes");
  await save.click();
  await expect(page.getByTestId("prose-latest")).toHaveText("Elsewhere");
  await expect(editor).toHaveValue(text);
  await expect(save).toBeDisabled();
  await page.getByRole("button", { name: "保留草稿，核对后再保存" }).click();
  await save.click();
  await expect(page.getByTestId("tag-sync-gallery")).toContainText(".caption");
  expect(writes).toEqual([{ text, expected_version: "v1" }, { text, expected_version: "v2" }]);
  await page.getByTestId("tag-sync-gallery").click();
  await expect(page.getByTestId("tag-sync-gallery-samples")).toContainText(text);
  await expect(page.getByTestId("tag-sync-gallery-confirm")).toContainText(".caption");
  await page.getByTestId("tag-sync-gallery-confirm").click();
  await expect(page.getByTestId("tag-sync-gallery-dialog")).toBeHidden();
  expect(sync).toEqual([true, false]);
  await page.getByTestId("prose-missing").click();
  await expect(editor).toHaveValue("");
  await page.getByTestId("prose-missing").click();
  await expect(editor).toHaveValue(text);
  expect(captions.requests).toEqual([]);
});
test("导入 LabelFlow 时展示跳过的记录，确认沿用预览令牌且可以撤销", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "import", members: 1 });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  captions.set(assetId(0), "sks, 1girl");
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  const imported = "A red rose, in water.\nBehind it, a tree.";
  let text = "";
  const requests: unknown[] = [];
  const base = `/api/v1/datasets/${id}`;
  await page.route((url) => url.pathname.startsWith(base) && url.searchParams.get("track") === "prose", (route) => {
    if (route.request().url().includes("caption-batches")) return route.fulfill({ json: { items: [] } });
    const item = { asset_id: assetId(0), name: "a.png", state: text ? "normal" : "missing", text, tags: [], version: text ? "p2" : "p1" };
    return route.fulfill({ json: { dataset_id: id, etag: item.version, trigger_word: "", items: [item] } });
  });
  await page.route(`**${base}/captions/import-prose`, (route) => {
    const body = route.request().postDataJSON();
    requests.push(body);
    if (!body.dry_run) text = imported;
    return route.fulfill({ json: {
      batch_id: body.dry_run ? null : "import-1", dry_run: body.dry_run, preview_token: "preview-1",
      stats: { new: 1, changed: 0, total: 1, written: body.dry_run ? 0 : 1, conflicts: 0, failed: 0, skipped: 0 },
      ambiguous_count: 2, unmatched_count: 3, layout_skipped: 4, tags_skipped: 5,
      samples: [{ asset_id: assetId(0), before: [""], after: [imported] }],
    } });
  });
  await page.route("**/api/v1/caption-batches/import-1/undo", (route) => {
    text = "";
    return route.fulfill({ json: { undone: true, stats: { restored: 1, conflicts: 0, failed: 0 } } });
  });
  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").locator('[data-value="prose"]').click();
  await page.getByTestId("prose-import").click();
  const dialog = page.getByTestId("prose-dialog");
  await dialog.locator('[data-value="jsonl"]').click();
  await page.getByTestId("prose-path").fill("/data/out.jsonl");
  await page.getByTestId("prose-submit").click();
  await expect(page.getByTestId("prose-stats")).toContainText("未匹配 3 条 · 重名歧义 2 条 · 跳过布局记录 4 条 · 跳过标签记录 5 条");
  await expect(page.getByTestId("prose-samples")).toContainText(imported);
  await expect(page.getByTestId("prose-path")).toBeDisabled();
  await expect(dialog.getByTestId("studio-write-scope")).toContainText("import");
  await expect(dialog.getByTestId("studio-write-scope")).toContainText(".caption");
  await expect(page.getByTestId("prose-submit")).toHaveText("仅更新本集 1 条描述");
  expect(text).toBe("");
  await page.getByTestId("prose-submit").click();
  await expect(page.getByTestId("prose-editor")).toHaveValue(imported);
  const body = { path: "/data/out.jsonl", format: "jsonl", include_layout: false };
  expect(requests).toEqual([{ ...body, dry_run: true }, { ...body, dry_run: false, preview_token: "preview-1" }]);
  await toast(page, "已更新 1 条描述").getByRole("button", { name: "撤销" }).click();
  await expect(page.getByTestId("prose-editor")).toHaveValue("");
  expect(captions.requests).toEqual([]);
});
test("导入自然语言描述时修剪路径前后空格", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "import-trim", members: 1 });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  captions.set(assetId(0), "sks, 1girl");
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  const requests: unknown[] = [];
  const base = `/api/v1/datasets/${id}`;
  await page.route((url) => url.pathname.startsWith(base) && url.searchParams.get("track") === "prose", (route) => {
    if (route.request().url().includes("caption-batches")) return route.fulfill({ json: { items: [] } });
    const item = { asset_id: assetId(0), name: "a.png", state: "missing", text: "", tags: [], version: "p1" };
    return route.fulfill({ json: { dataset_id: id, etag: "p1", trigger_word: "", items: [item] } });
  });
  await page.route(`**${base}/captions/import-prose`, (route) => {
    const body = route.request().postDataJSON();
    requests.push(body);
    return route.fulfill({ json: {
      batch_id: body.dry_run ? null : "import-trim-1", dry_run: body.dry_run, preview_token: "preview-trim",
      stats: { new: 1, changed: 0, total: 1, written: body.dry_run ? 0 : 1, conflicts: 0, failed: 0, skipped: 0 },
      ambiguous_count: 0, unmatched_count: 0, layout_skipped: 0, tags_skipped: 0,
      samples: [{ asset_id: assetId(0), before: [""], after: ["Trimmed prose."] }],
    } });
  });
  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").locator('[data-value="prose"]').click();
  await page.getByTestId("prose-import").click();
  await page.getByTestId("prose-path").fill("  /data/prose-dir  ");
  await page.getByTestId("prose-submit").click();
  await expect(page.getByTestId("prose-stats")).toBeVisible();
  await page.getByTestId("prose-submit").click();
  await expect(page.getByTestId("prose-dialog")).toHaveCount(0);
  const expected = { path: "/data/prose-dir", format: "caption", include_layout: false };
  expect(requests).toEqual([{ ...expected, dry_run: true }, { ...expected, dry_run: false, preview_token: "preview-trim" }]);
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

test("矮窗口下优先显示词频，展开黑名单时可完整操作输入框并保留草稿", async ({ page }) => {
  await page.setViewportSize({ width: 880, height: 680 });
  await page.addInitScript(() => {
    localStorage.setItem("ldos.locale", "en");
    localStorage.setItem("ldos.density", "comfortable");
  });
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Evening", members: 3, trigger_word: "evening" });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  for (let i = 0; i < 3; i++) captions.set(assetId(i), "evening, lake, sky, sail, sunset, water, clouds, trees, mountains");
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").locator('[data-value="studio"]').click();
  const toggle = page.getByTestId("studio-blacklist-toggle");
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(page.getByTestId("studio-frequency").locator('[data-category="general"] [data-tag]').nth(2)).toBeInViewport({ ratio: 1 });
  await cell(page, 0).click();
  await toggle.click();
  const input = page.getByTestId("studio-blacklist").getByRole("textbox");
  await expect(input).toBeInViewport({ ratio: 1 });
  await input.fill("unsaved");
  await toggle.press("Enter");
  await expect(input).toBeHidden();
  await toggle.press("Enter");
  await expect(input).toHaveValue("unsaved");
  await expect(input).toBeInViewport({ ratio: 1 });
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
  await expect.poll(() => patchBodies.at(-1)).toEqual({ config: { tag_blacklist: ["watermark"] }, expected_config: {} });

  // 跳到导出页：黑名单自动同步自 dataset.config.tag_blacklist。
  await page.getByTestId("tag-studio-atlas").click();
  await expect(page.getByTestId("atlas-page")).toBeVisible();
  await page.getByTestId("atlas-next-stage").click();
  await page.getByTestId("export-caption-options").click();
  await expect(page.getByTestId("export-blacklist")).toHaveValue("watermark");
  await expect(page.getByTestId("export-blacklist-hint")).toBeVisible();
  await page.getByTestId("export-target").fill("/home/me/train");
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-plan")).toBeVisible();
  expect(exports.requests.at(-1)).toMatchObject({ dry_run: true, tag_blacklist: ["watermark"] });
});

test("筛选后的别名替换只写入频次行原文命中的图片", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Alias", members: 3 });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  captions.set(assetId(0), "solo, gray hair");
  captions.set(assetId(1), "solo, gray_hair");
  captions.set(assetId(2), "hat, gray hair");
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").locator('[data-value="studio"]').click();
  await page.getByTestId("studio-query").fill("solo");
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "2");
  await page.getByTestId("studio-freq-mode").locator('[data-value="distill"]').click();
  const replace = page.locator('[data-distill-tag="gray hair"]').getByTestId("studio-hygiene-replace-alias");
  await expect(replace).toContainText("1 张");
  await replace.click();
  await expect.poll(() => captions.tags(assetId(0))).toContain("grey_hair");
  expect(captions.requests[0]?.body).toMatchObject({
    asset_ids: [assetId(0)], expected_versions: { [assetId(0)]: "v1" },
    ops: [{ op: "replace", from: "gray hair", to: "grey_hair" }],
  });
  expect(captions.tags(assetId(1))).toContain("gray_hair");
  expect(captions.tags(assetId(2))).toContain("gray hair");
});

test("同簇补标只列出当前筛选中的漏标图", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Repair", members: 5 });
  await datasets.install(page);
  const atlas = readyAtlas();
  atlas.items = atlas.items!.slice(0, 5).map((item, i) => ({ ...item, asset_id: assetId(i), cluster: 0 }));
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/atlas", atlas);
  await mockAtlasImages(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  for (let i = 0; i < 5; i++) {
    captions.set(assetId(i), i < 3 ? "solo, hat" : i === 3 ? "solo" : "smile");
    tagger.score(assetId(i), { hat: i < 3 ? 0.9 : 0.31 });
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").locator('[data-value="studio"]').click();
  await page.getByTestId("studio-query").fill("solo");
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "4");
  await page.getByTestId("studio-distill-open").click();
  await page.locator('[data-repair-tag="hat"]').click();
  const candidates = page.getByTestId("studio-repair-list").locator("[data-repair-asset]");
  await expect(candidates).toHaveCount(1);
  await expect(candidates).toHaveAttribute("data-repair-asset", assetId(3));
  const trigger = candidates.getByTestId("studio-repair-preview-trigger");
  await expect(trigger.locator("img")).toHaveAttribute("src", /\/a2-004\/thumbnail\?size=256\b/);
  await trigger.click();
  const preview = page.getByTestId("studio-repair-preview-panel").locator("img");
  const resolution = page.getByTestId("studio-repair-preview-res-toggle");
  await expect(preview).toHaveAttribute("src", /\/a2-004\/thumbnail\?size=(512|768|1024)\b/);
  await resolution.click();
  await expect(preview).toHaveAttribute("src", /\/a2-004\/content\b/);
  await resolution.click();
  await expect(preview).toHaveAttribute("src", /\/a2-004\/thumbnail\?size=(512|768|1024)\b/);
  await page.getByTestId("studio-repair-confirm").click();
  await expect(page.getByTestId("studio-repair-dialog")).toBeHidden();
  expect(captions.tags(assetId(3))).toContain("hat");
  expect(captions.tags(assetId(4))).not.toContain("hat");
});

test("特征提纯视图：保护触发词、支持一键黑名单与批量从标注移除", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "distill-ds", kind: "character", members: 4, trigger_word: "sks" });
  await datasets.install(page);
  const tagger = new FakeTagger();
  const captions = new FakeCaptions(datasets);
  for (let index = 0; index < 4; index += 1) {
    tagger.score(assetId(index), { "1girl": 0.95, blue_eyes: 0.94, smile: index < 2 ? 0.8 : 0.1 });
    captions.set(assetId(index), index < 2 ? "sks, 1girl, blue eyes, custom emblem, smile, watermark" : "sks, 1girl, blue eyes, custom emblem, watermark");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);

  await page.goto(`/#/datasets/${id}/tag`);
  await page.getByTestId("tag-view-mode").getByRole("button", { name: "标签工作室" }).click();
  await page.getByTestId("studio-query").fill("smile");
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "2");
  await page.getByTestId("studio-distill-open").click();

  const pane = page.getByTestId("studio-distill-pane");
  await expect(pane).toBeVisible();
  await expect(pane.locator('[data-distill-tag="sks"] [role="checkbox"]')).toBeDisabled();
  // 1girl 属于主体人数构图保护项，不自动建议剔除；固有特征 blue eyes 与干扰项 watermark 会被建议清理。
  await expect(pane.locator('[data-distill-tag="1girl"]')).toHaveAttribute("data-bias-guard", "true");
  await expect(pane.locator('[data-distill-tag="blue eyes"]')).toHaveAttribute("data-recommended", "true");
  await expect(pane.locator('[data-distill-tag="1girl"]').getByTestId("studio-bias-backfill-link"))
    .toHaveAttribute("href", /collect\/online\?q=sks\+full_body&kind=character&site=danbooru$/);
  await expect(pane.locator('[data-distill-tag="watermark"]')).toHaveAttribute("data-recommended", "true");

  // 取消勾选 blue eyes，只保留 watermark 批量从标注移除。
  await pane.locator('[data-distill-tag="blue eyes"] [role="checkbox"]').click();
  await page.getByTestId("studio-distill-remove").click();
  const opDialog = page.getByTestId("studio-op-dialog");
  await expect(opDialog).toBeVisible();
  await expect(opDialog.getByTestId("studio-op-tags")).toHaveText("watermark");
  await expect(opDialog.getByTestId("studio-write-scope")).toContainText("distill-ds");
  await expect(opDialog.getByTestId("studio-op-stats")).toHaveAttribute("data-changes", "2");
  await opDialog.getByTestId("studio-op-apply").click();
  await expect(opDialog).toBeHidden();
  expect(captions.tags(assetId(0))).not.toContain("watermark");
  expect(captions.tags(assetId(0))).toContain("custom emblem");
  expect(captions.tags(assetId(2))).toContain("watermark");
  for (const request of captions.requests) {
    expect(request.body).toMatchObject({ asset_ids: [assetId(0), assetId(1)] });
  }

  // 仅选建议后，一键将剩余建议标签加入黑名单。
  await page.getByTestId("studio-distill-reset").click();
  await page.getByTestId("studio-distill-blacklist").click();
  await expect(page.getByTestId("studio-blacklist")).toContainText("blue eyes");
});
