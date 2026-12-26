import type { Page } from "@playwright/test";

import { errorEnvelope } from "./fixtures/api";
import { FakeGalleryStudio } from "./fixtures/gallery-studio";
import { FakeLibrary, type FakeSourceHandle } from "./fixtures/library";
import { expect, test } from "./fixtures/test";

const TOTAL = 12;
const WITH_HAT = 9;
const WITH_HAT_TEXT = "sks, 1girl, hat, solo";
const WITHOUT_HAT_TEXT = "sks, 1girl, long_hair";

let library: FakeLibrary;
let studio: FakeGalleryStudio;
let source: FakeSourceHandle;
let rootAssets: string[];

const review = () => `/#/library/${source.sourceId}/review`;
const sourceApi = () => `/api/v1/gallery/sources/${source.sourceId}`;
const count = (page: Page) => page.getByTestId("studio-count");
const cell = (page: Page, index: number) => page.getByTestId("virtual-grid").locator(`[data-index="${index}"]`);
const toast = (page: Page, text: string) => page.locator("[data-sonner-toast]").filter({ hasText: text });

async function enterSingle(page: Page) {
  await cell(page, 0).click();
  await page.keyboard.press("Enter");
  return page.getByTestId("studio-triage");
}

function assetIds(directoryId: string) {
  return [...library.assets.values()].filter((asset) => asset.directory_id === directoryId).map((asset) => asset.asset_id);
}

async function install(page: Page) {
  await library.install(page);
  await studio.install(page);
}

test.beforeEach(() => {
  library = new FakeLibrary();
  source = library.addSource({ name: "图库实拍", tree: { "": TOTAL } });
  studio = new FakeGalleryStudio(library);
  rootAssets = assetIds(source.rootId);
  rootAssets.forEach((id, index) => studio.seed(id, index < WITH_HAT ? WITH_HAT_TEXT : WITHOUT_HAT_TEXT));
});

test("来源内查询、全选、预览并写入批量标签，toast 可撤销", async ({ page }) => {
  await install(page);
  await page.goto(review());
  await expect(count(page)).toHaveAttribute("data-count", String(TOTAL));
  await expect(page.getByTestId("studio-gallery-scope")).toContainText("图库实拍");
  await expect(page.getByTestId("studio-gallery-edit-scope")).toHaveText("正在直接编辑当前来源文件");
  await expect(page.getByTestId("studio-gallery-scope")).toContainText("保存标签会写入同名 .txt 文件。移入回收区会移动图片和关联标注。");
  const frequency = page.getByTestId("studio-frequency");
  await expect(frequency.locator('[data-tag="hat"]')).toHaveAttribute("data-count", String(WITH_HAT));

  const query = page.getByTestId("studio-query");
  await query.fill("1girl -hat");
  await expect(count(page)).toHaveAttribute("data-count", String(TOTAL - WITH_HAT));
  await expect(frequency.locator('[data-tag="hat"]')).toHaveCount(0);
  await query.fill("1girl hat");
  await expect(count(page)).toHaveAttribute("data-count", String(WITH_HAT));
  const title = page.getByTestId("studio-inspector-title");
  const toggle = page.getByTestId("studio-inspector-toggle");
  await expect(title).toBeHidden();
  await expect(toggle).toContainText("批量编辑全部结果");
  await toggle.click();
  await expect(title).toHaveAttribute("data-scope", "results");
  await expect(title).toHaveAttribute("data-count", String(WITH_HAT));
  await expect(page.getByTestId("studio-approve")).toBeEnabled();

  await cell(page, 0).click();
  await page.keyboard.press("ControlOrMeta+a");
  await expect(title).toHaveAttribute("data-scope", "selection");
  await expect(title).toHaveAttribute("data-count", String(WITH_HAT));
  const hatRow = page.getByTestId("studio-tags-all").locator('[data-tag="hat"]');
  await expect(hatRow).toContainText(`${WITH_HAT}/${WITH_HAT}`);
  await hatRow.locator('[data-action="remove"]').click();

  const dialog = page.getByTestId("studio-op-dialog");
  await expect(dialog.getByTestId("studio-op-tags")).toHaveValue("hat");
  const target = dialog.getByTestId("studio-write-scope");
  await expect(target).toHaveAttribute("data-kind", "source");
  await expect(target).toContainText("图库实拍");
  await expect(target).toContainText(`/library/${source.sourceId}`);
  await expect(target).toContainText("数据集撤销无效");
  await expect(dialog.getByTestId("studio-op-apply")).toHaveText(`写入原盘 ${WITH_HAT} 个 .txt 文件`);
  await expect(dialog.getByTestId("studio-op-stats")).toHaveAttribute("data-changes", String(WITH_HAT));
  await expect(dialog.getByTestId("studio-op-samples").locator('[data-diff="removed"]').first()).toContainText("hat");
  const asset_ids = rootAssets.slice(0, WITH_HAT);
  const ops = [{ op: "remove", tags: ["hat"] }];
  const expected_versions = Object.fromEntries(asset_ids.map((id) => [id, "v1"]));
  expect(studio.requests).toContainEqual({
    method: "POST", path: `${sourceApi()}/captions/ops`, body: { asset_ids, ops, expected_versions, dry_run: true, sample_limit: 6 },
  });
  expect(studio.files(rootAssets[0]!)?.content).toBe(WITH_HAT_TEXT);

  await dialog.getByTestId("studio-op-apply").click();
  await expect(dialog).toBeHidden();
  expect(studio.requests).toContainEqual({
    method: "POST", path: `${sourceApi()}/captions/ops`, body: { asset_ids, ops, expected_versions, dry_run: false, sample_limit: 0 },
  });
  expect(studio.files(rootAssets[0]!)?.content).toBe("sks, 1girl, solo");
  expect(studio.files(rootAssets.at(-1)!)?.content).toBe(WITHOUT_HAT_TEXT);
  await expect(count(page)).toHaveAttribute("data-count", "0");
  await expect(page.getByTestId("studio-selection")).toBeHidden();
  const batch = page.getByTestId("studio-history").locator('[data-kind="ops"]');
  await expect(batch).toHaveAttribute("data-undone", "false");

  await toast(page, `已改写 ${WITH_HAT} 张标注`).getByRole("button", { name: "撤销" }).click();
  await expect(toast(page, `已撤销，恢复了 ${WITH_HAT} 张`)).toBeVisible();
  await expect(count(page)).toHaveAttribute("data-count", String(WITH_HAT));
  await expect(batch).toHaveAttribute("data-undone", "true");
  expect(studio.files(rootAssets[0]!)?.content).toBe(WITH_HAT_TEXT);

  // Grid Keep applies only to the selection, never to all search results.
  const reviewed = page.getByTestId("studio-reviewed");
  await cell(page, 0).click();
  await page.keyboard.press("a");
  await expect(reviewed).toHaveAttribute("data-count", "1");
  await expect(page.getByTestId("studio-gallery-undo")).toBeEnabled();
  expect([...studio.kept]).toEqual([asset_ids[0]]);
  await page.keyboard.press("a");
  await expect(reviewed).toHaveAttribute("data-count", "0");
  expect(studio.kept.size).toBe(0);
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("studio-selection")).toBeHidden();
  await expect(query).toHaveValue("1girl hat");
  await page.keyboard.press("Escape");
  await expect(query).toHaveValue("");
  await expect(count(page)).toHaveAttribute("data-count", String(TOTAL));
});

test("Z 撤销来源的批量写入；暂时失败的批次可重试", async ({ page }) => {
  await install(page);
  await page.goto(review());
  await expect(count(page)).toHaveAttribute("data-count", String(TOTAL));
  const batches = page.getByTestId("studio-history").locator('[data-kind="ops"]');
  await page.getByTestId("studio-inspector-toggle").click();

  async function removeFromAll(tag: string) {
    await cell(page, 0).click();
    await page.keyboard.press("ControlOrMeta+a");
    await page.getByTestId("studio-tags-partial").locator(`[data-tag="${tag}"] [data-action="remove"]`).click();
    const dialog = page.getByTestId("studio-op-dialog");
    await expect(dialog.getByTestId("studio-op-stats")).toHaveAttribute("data-changes", String(WITH_HAT));
    await dialog.getByTestId("studio-op-apply").click();
    await expect(dialog).toBeHidden();
  }

  await removeFromAll("hat");
  await removeFromAll("solo");
  await expect(batches).toHaveCount(2);
  expect(studio.files(rootAssets[0]!)?.content).toBe("sks, 1girl");
  await page.keyboard.press("z");
  await expect(batches.first()).toHaveAttribute("data-undone", "true");
  expect(studio.files(rootAssets[0]!)?.content).toBe("sks, 1girl, solo");
  await page.keyboard.press("z");
  await expect(batches.nth(1)).toHaveAttribute("data-undone", "true");
  expect(studio.files(rootAssets[0]!)?.content).toBe(WITH_HAT_TEXT);
  expect(studio.requests.filter(({ path }) => path.endsWith("/undo")).map(({ path }) => path)).toEqual([
    "/api/v1/caption-batches/gallery-caption-2/undo", "/api/v1/caption-batches/gallery-caption-1/undo",
  ]);

  await removeFromAll("hat");
  studio.undoOutages = 1;
  await page.keyboard.press("z");
  const incomplete = toast(page, `${WITH_HAT} 张暂时没能恢复`);
  await expect(incomplete).toBeVisible();
  expect(studio.files(rootAssets[0]!)?.content).toBe("sks, 1girl, solo");
  await expect(batches.first()).toHaveAttribute("data-undone", "false");
  await incomplete.getByRole("button", { name: "重试" }).click();
  await expect(batches.first()).toHaveAttribute("data-undone", "true");
  expect(studio.files(rootAssets[0]!)?.content).toBe(WITH_HAT_TEXT);
});

test("频率表查询、来源级触发词与黑名单、不带标签筛选", async ({ page }) => {
  studio.seed(rootAssets.at(-1)!, null);
  await install(page);
  await page.goto(review());
  await expect(count(page)).toHaveAttribute("data-count", String(TOTAL));
  const settings = page.getByTestId("studio-gallery-settings");
  await settings.locator("summary").click();
  await settings.getByLabel("触发词", { exact: true }).fill("sks");
  await settings.getByRole("button", { name: "保存标签设置" }).click();
  await expect(page.getByTestId("studio-trigger")).toContainText("sks");
  await settings.locator("summary").click();

  const frequency = page.getByTestId("studio-frequency");
  const longHair = frequency.locator('[data-tag="long_hair"] button').first();
  const query = page.getByTestId("studio-query");
  await longHair.click();
  await expect(query).toHaveValue("long_hair");
  await expect(count(page)).toHaveAttribute("data-count", String(TOTAL - WITH_HAT - 1));
  await longHair.click({ modifiers: ["Alt"] });
  await expect(query).toHaveValue("-long_hair");
  await expect(count(page)).toHaveAttribute("data-count", String(WITH_HAT + 1));
  const solo = frequency.locator('[data-tag="solo"]');
  await solo.getByRole("button", { name: "把 solo 加进黑名单" }).click();
  await expect(page.getByTestId("studio-blacklist")).toContainText("solo");
  await expect(solo.getByRole("button", { name: "把 solo 移出黑名单" })).toHaveAttribute("aria-pressed", "true");

  await query.fill("");
  await page.getByTestId("studio-gallery-no-tags").click();
  await expect(query).toHaveValue("untagged");
  await expect(count(page)).toHaveAttribute("data-count", "1");
  await expect(cell(page, 0)).toHaveAccessibleName("root-012.png");
  await page.reload();
  await expect(page.getByTestId("studio-trigger")).toContainText("sks");
  await expect(page.getByTestId("studio-blacklist")).toContainText("solo");
  expect(studio.requests).toEqual([]);
});

test("1280 网格选图不移动，逐张显示原比例大图和可导航的胶片条", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const longTag = "portrait_" + "detail_".repeat(40);
  studio.seed(rootAssets[1]!, `${WITH_HAT_TEXT}, ${longTag}`);
  await install(page);
  await page.route("**/gallery/assets/*/content", (route) => route.fulfill({
    contentType: "image/svg+xml", body: '<svg xmlns="http://www.w3.org/2000/svg" width="720" height="960"><rect width="720" height="960" fill="silver"/></svg>',
  }));
  await page.goto(review());
  const grid = page.getByTestId("virtual-grid");
  await expect.poll(async () => Number(await grid.getAttribute("data-columns"))).toBeGreaterThanOrEqual(4);
  const first = cell(page, 0);
  await expect(first).toBeInViewport();
  await expect(first.locator("img")).toHaveAttribute("src", /\/gallery\/assets\/[^/]+\/thumbnail\?size=512\b/);
  const before = await first.boundingBox();
  await first.click();
  await expect(page.getByTestId("studio-selection")).toBeVisible();
  expect(await first.boundingBox()).toEqual(before);
  await expect(page.getByTestId("studio-inspector")).toBeHidden();
  await page.keyboard.press("Enter");
  const canvas = page.getByTestId("studio-canvas");
  const image = canvas.locator("img");
  await expect.poll(() => image.evaluate((el) => (el as HTMLImageElement).naturalWidth)).toBe(720);
  await expect(image).toHaveCSS("object-fit", "contain");
  await expect(image).toHaveCSS("opacity", "1");
  const art = (await image.boundingBox())!;
  const frame = (await canvas.boundingBox())!;
  expect(art.height).toBeGreaterThanOrEqual(500);
  expect(art.width / art.height).toBeCloseTo(0.75, 2);
  expect(Math.abs(art.x + art.width / 2 - frame.x - frame.width / 2)).toBeLessThan(1);
  const inspector = page.getByTestId("studio-inspector");
  const inspectorWidth = (await inspector.boundingBox())!.width;
  expect(inspectorWidth).toBeGreaterThanOrEqual(300);
  expect(inspectorWidth).toBeLessThanOrEqual(320);
  await expect(page.getByTestId("studio-frequency")).toBeHidden();
  await expect(page.getByTestId("studio-triage-text")).toBeHidden();
  await expect(inspector).not.toContainText("1/1");
  await page.keyboard.press("Shift+?");
  await expect(page.getByTestId("shortcut-sheet").locator('[data-shortcut="studio.triage.next"]')).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("shortcut-sheet")).toBeHidden();
  await page.keyboard.press("Control+b");
  await expect(page.getByTestId("sidebar")).toHaveCSS("width", "208px");
  await page.keyboard.press("Control+b");
  await expect(page.getByTestId("sidebar")).toHaveCSS("width", "56px");
  const strip = page.getByTestId("studio-filmstrip");
  const second = strip.locator(`[data-asset="${rootAssets[1]}"]`);
  await expect(second.locator("img")).toHaveAttribute("src", /\/gallery\/assets\/[^/]+\/thumbnail\?size=256\b/);
  await second.click();
  await expect(second).toHaveAttribute("aria-current", "true");
  await expect(page.getByTestId("studio-triage-tags")).toContainText(longTag);
  await expect(page.getByTestId("studio-triage-position")).toHaveText("2 / 12");
  await page.getByTestId("studio-triage-view").locator('[data-value="text"]').click();
  await expect(page.getByTestId("studio-triage-tags")).toBeHidden();
  await expect(page.getByTestId("studio-triage-text")).toHaveText(`${WITH_HAT_TEXT}, ${longTag}`);
  await page.keyboard.press("ArrowLeft");
  await expect(page.getByTestId("studio-triage")).toHaveAttribute("data-asset", rootAssets[0]!);
  await page.getByRole("button", { name: "下一张", exact: true }).click();
  await expect(second).toHaveAttribute("aria-current", "true");
  await page.setViewportSize({ width: 880, height: 600 });
  await expect(page.getByTestId("studio-triage-add")).toBeInViewport({ ratio: 1 });
  await expect(page.getByTestId("studio-triage-approve")).toBeInViewport({ ratio: 1 });
  await expect.poll(() => inspector.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  const frequency = page.getByTestId("studio-frequency-toggle");
  await frequency.click();
  await expect(page.getByTestId("studio-frequency")).toBeVisible();
  await page.keyboard.press("t");
  await expect(page.getByTestId("studio-triage-add")).toBeFocused();
  expect(studio.requests).toEqual([]);
});

test("同一目录切换导出记录：T 预览明确区分副本、原盘目录和整个来源", async ({ page }) => {
  source = library.addSource({ name: "训练素材", rootPath: "/archive/images", tree: { "": 1, "成品": 2 } });
  const folderId = source.directories["成品"]!;
  const ids = assetIds(folderId);
  ids.forEach((id) => studio.seed(id, "hat"));
  await install(page);
  await page.route("**/api/v1/exports/exp-*", (route) => {
    const id = new URL(route.request().url()).pathname.split("/").at(-1);
    return route.fulfill({ json: {
      export_id: id, status: "succeeded",
      gallery_location: { source_id: source.sourceId, directory_id: id === "exp-copy" ? folderId : source.rootId },
    } });
  });
  const base = `${review()}?directory=${folderId}`;
  const dialog = page.getByTestId("studio-op-dialog");
  const target = dialog.getByTestId("studio-write-scope");
  async function preview(total: number) {
    await expect(count(page)).toHaveAttribute("data-count", String(total));
    await page.keyboard.press("t");
    const input = page.getByTestId("studio-add");
    await expect(input).toBeFocused();
    await input.fill("blue");
    await input.press("Enter");
    await expect(dialog.getByTestId("studio-op-stats")).toHaveAttribute("data-changes", String(total));
    await expect(target).toContainText("训练素材");
    await expect(target).toContainText("数据集撤销无效");
  }
  await page.goto(`${base}&export=exp-copy`);
  await preview(2);
  await expect(target).toHaveAttribute("data-kind", "copy");
  await expect(target).toContainText("/archive/images/成品");
  await expect(dialog.getByTestId("studio-op-apply")).toHaveText("修改导出副本的 2 个 .txt 文件");
  await page.goto(`${base}&export=exp-other`);
  await expect(dialog).toBeHidden();
  await preview(2);
  await expect(target).toHaveAttribute("data-kind", "source");
  await expect(target).toContainText("/archive/images/成品");
  await expect(dialog.getByTestId("studio-op-apply")).toHaveText("写入原盘 2 个 .txt 文件");
  await page.keyboard.press("Escape");
  await page.getByTestId("studio-gallery-source-scope").click();
  await preview(3);
  await expect(target).toHaveAttribute("data-kind", "source");
  await expect(target).toContainText("/archive/images");
  await expect(target).not.toContainText("/成品");
  expect(studio.requests.map(({ body }) => body)).toMatchObject([
    { dry_run: true, asset_ids: ids }, { dry_run: true, asset_ids: ids }, { dry_run: true },
  ]);
});

test("逐张编辑使用版本，Z 按顺序撤销每次改动", async ({ page }) => {
  await install(page);
  await page.goto(review());
  await expect(count(page)).toHaveAttribute("data-count", String(TOTAL));
  const triage = await enterSingle(page);
  const current = rootAssets[0]!;
  await expect(triage).toHaveAttribute("data-asset", current);
  const region = page.getByRole("region", { name: "逐张校对" });
  await expect(page.getByTestId("studio-inspector-title")).toHaveAttribute("data-scope", "current");

  await page.keyboard.press("t");
  const add = page.getByTestId("studio-triage-add");
  await expect(add).toBeFocused();
  await add.fill("smile");
  await add.press("Enter");
  const tags = page.getByTestId("studio-triage-tags");
  await expect(tags.locator('[data-tag="smile"]')).toBeVisible();
  expect(studio.requests).toContainEqual({
    method: "PUT", path: `${sourceApi()}/captions/${current}`,
    body: { text: `${WITH_HAT_TEXT}, smile`, expected_version: "v1" },
  });
  await tags.getByRole("button", { name: "删掉 solo" }).click();
  await expect(tags.locator('[data-tag="solo"]')).toHaveCount(0);
  expect(studio.files(current)?.content).toBe("sks, 1girl, hat, smile");
  expect(studio.requests.at(-1)?.body).toMatchObject({ expected_version: "v2" });
  await region.focus();
  await page.keyboard.press("z");
  await expect(tags.locator('[data-tag="solo"]')).toBeVisible();
  await expect(page.getByTestId("studio-gallery-undo")).toBeEnabled();
  await page.keyboard.press("z");
  await expect(tags.locator('[data-tag="smile"]')).toHaveCount(0);
  expect(studio.files(current)?.content).toBe(WITH_HAT_TEXT);
  await expect(page.getByTestId("studio-gallery-undo")).toBeDisabled();
  await page.keyboard.press("ArrowRight");
  await expect(triage).toHaveAttribute("data-asset", rootAssets[1]!);
  await page.keyboard.press("Escape");
  await expect(triage).toBeHidden();
  await expect(cell(page, 1)).toHaveAttribute("data-focused", "true");
});

test("图库子目录仅清理当前描述，预览后仍按原版本写入", async ({ page }) => {
  source = library.addSource({ name: "图库", tree: { here: 1, elsewhere: 1 } });
  const folder = source.directories.here!;
  const id = assetIds(folder)[0]!;
  studio.seed(id, WITH_HAT_TEXT);
  await install(page);
  let text = "This image shows a bird, in flight.";
  let version = "p1";
  const writes: unknown[] = [];
  const directories: (string | null)[] = [];
  await page.route((url) => url.pathname === sourceApi() + "/captions" && url.searchParams.get("track") === "prose", (route) => {
    directories.push(new URL(route.request().url()).searchParams.get("directory_id"));
    const item = { asset_id: id, name: "a.png", state: "normal", tags: [], text, version };
    return route.fulfill({ json: { source_id: source.sourceId, etag: version, trigger_word: "", items: [item] } });
  });
  await page.route("**" + sourceApi() + "/captions/prose-ops", (route) => {
    const body = route.request().postDataJSON();
    writes.push(body);
    const after = "a bird, in flight.";
    const samples = [{ asset_id: id, before: [text], after: [after] }];
    if (!body.dry_run) { text = after; version = "p2"; }
    return route.fulfill({ json: {
      samples, batch_id: null, dry_run: body.dry_run,
      stats: { new: 0, changed: 1, total: 1, written: body.dry_run ? 0 : 1, conflicts: 0, failed: 0, skipped: 0 },
    } });
  });
  await page.goto(review() + "?directory=" + folder);
  await page.getByTestId("studio-track").locator('[data-value="prose"]').click();
  await expect(page.getByTestId("studio-gallery-edit-scope")).toHaveText("正在直接编辑当前来源文件");
  await expect(page.getByTestId("studio-gallery-scope")).not.toContainText("保存标签会写入同名 .txt 文件");
  await expect(page.getByTestId("prose-studio")).toContainText("保存会直接改写此来源的 .caption 文件");
  await expect(page.getByTestId("prose-import")).toHaveCount(0);
  await expect(page.getByTestId("prose-tags")).toHaveText(WITH_HAT_TEXT);
  await page.getByTestId("prose-batch").click();
  await page.getByTestId("prose-dialog").locator('[data-value="cleanup"]').click();
  await page.getByTestId("prose-submit").click();
  await expect(page.getByTestId("prose-samples")).toContainText("a bird, in flight.");
  const target = page.getByTestId("prose-dialog").getByTestId("studio-write-scope");
  await expect(target).toHaveAttribute("data-kind", "source");
  await expect(target).toContainText(`/library/${source.sourceId}/here`);
  await expect(target).toContainText(".caption");
  await expect(target).not.toContainText(".txt");
  await expect(page.getByTestId("prose-submit")).toHaveText("写入原盘 1 个 .caption 文件");
  version = "p2";
  await page.getByTestId("prose-submit").click();
  await expect(page.getByTestId("prose-editor")).toHaveValue("a bird, in flight.");
  expect(new Set(directories)).toEqual(new Set([folder]));
  const body = { action: "cleanup", asset_ids: [id], expected_versions: { [id]: "p1" } };
  expect(writes).toEqual([{ ...body, dry_run: true }, { ...body, dry_run: false }]);
  expect(studio.files(id)?.content).toBe(WITH_HAT_TEXT);
});
test("文件夹审核：保留、回收图和同名 TXT、撤销；失败时不移动当前图", async ({ page }) => {
  const folder = "alpha 精选图";
  const tree = library.addSource({ name: "来源合集", tree: { [folder]: 2, [`${folder}/nested 子目录`]: 1, [`其它/${folder}`]: 1, "其它": 0 } });
  source = tree;
  const folderId = tree.directories[folder]!;
  const [first, second] = assetIds(folderId) as [string, string];
  const descendant = assetIds(tree.directories[`${folder}/nested 子目录`]!)[0]!;
  const outside = assetIds(tree.directories[`其它/${folder}`]!)[0]!;
  studio.seed(first, "keep me");
  studio.seed(second, "trash me");
  studio.seed(descendant, "nested caption");
  studio.seed(outside, "outside, same filename as first");
  const pair = { image: `${folder}/${folder}-002.png`, txt: `${folder}/${folder}-002.txt`, content: "trash me" };
  await install(page);

  // Return one real API error without changing the shared gallery fixture.
  const trashPath = "/api/v1/gallery/file-operations/trash";
  const failedBodies: unknown[] = [];
  await page.route((url) => url.pathname === trashPath, (route) => {
    if (route.request().method() !== "POST" || failedBodies.length) return route.fallback();
    failedBodies.push(route.request().postDataJSON());
    return route.fulfill({ status: 409, json: errorEnvelope("source_offline", "来源离线") });
  });
  // Use the real library-folder entry to verify it uses the folder ID, not its name or a dataset ID.
  const folderUrl = `/#/library/${tree.sourceId}/${folderId}`;
  await page.goto(folderUrl);
  const captionsRequest = page.waitForRequest((request) => new URL(request.url()).pathname === `${sourceApi()}/captions`);
  await page.getByTestId("library-review-link").click();
  await expect(page).toHaveURL(`${review()}?directory=${folderId}`);
  expect(new URL((await captionsRequest).url()).searchParams.get("directory_id")).toBe(folderId);
  await expect(page.getByTestId("studio")).toHaveAttribute("data-directory", folderId);
  await expect(page.getByTestId("studio-gallery-scope")).toContainText(folder);
  await expect(page.getByTestId("studio-gallery-back")).toHaveAttribute("href", folderUrl.slice(1));
  await expect(count(page)).toHaveAttribute("data-count", "3");
  const grid = page.getByTestId("virtual-grid");
  await expect(grid.locator("[data-caption]").filter({ hasText: "nested caption" })).toBeVisible();
  await expect(grid.locator("[data-caption]").filter({ hasText: "outside" })).toHaveCount(0);

  const triage = await enterSingle(page);
  await expect(triage).toHaveAttribute("data-asset", first);
  await page.keyboard.press("Enter");
  await expect(triage).toHaveAttribute("data-asset", second);
  await expect(page.getByTestId("studio-reviewed")).toHaveAttribute("data-count", "1");
  const keepPath = `${sourceApi()}/kept`;
  expect(studio.requests).toContainEqual({ method: "PUT", path: keepPath, body: { asset_ids: [first], kept: true } });
  expect(studio.kept.has(first)).toBe(true);
  expect(studio.kept.has(outside)).toBe(false);
  expect(studio.files(second)).toEqual(pair);

  const trash = page.getByTestId("studio-gallery-trash");
  await trash.click();
  await expect(toast(page, "无法将图片移入回收区")).toBeVisible();
  await expect(triage).toHaveAttribute("data-asset", second);
  await expect(page.getByTestId("studio-triage-position")).toHaveText("2 / 3");
  await expect(page.getByTestId("studio-inspector-title")).toHaveAttribute("data-scope", "current");
  await expect(count(page)).toHaveAttribute("data-count", "3");
  expect(failedBodies).toEqual([{ asset_ids: [second] }]);
  expect(library.trashed()).toHaveLength(0);
  expect(studio.files(second)).toEqual(pair);

  await trash.click();
  await expect(triage).toHaveAttribute("data-asset", descendant);
  await expect(toast(page, "无法将图片移入回收区")).toBeHidden();
  await expect(count(page)).toHaveAttribute("data-count", "2");
  expect(library.writes.at(-1)).toEqual({ method: "POST", path: trashPath, body: { asset_ids: [second] } });
  const operation = library.trashed()[0]!;
  expect(operation).toMatchObject({ asset_ids: [second], txt_paths: [pair.txt] });
  expect(studio.files(second)).toBeNull();
  expect(studio.files(outside)?.content).toBe("outside, same filename as first");

  const undo = page.getByTestId("studio-gallery-undo");
  await undo.click();
  await expect(triage).toHaveAttribute("data-asset", second);
  await expect(count(page)).toHaveAttribute("data-count", "3");
  await page.getByTestId("studio-triage-view").locator('[data-value="text"]').click();
  await expect(page.getByTestId("studio-triage-text")).toHaveText(pair.content);
  expect(library.writes.at(-1)).toEqual({
    method: "POST", path: `/api/v1/gallery/file-operations/${operation.operation_id}/undo`, body: null,
  });
  expect(library.trashed()).toHaveLength(0);
  expect(studio.files(second)).toEqual(pair);

  await undo.click();
  await expect(triage).toHaveAttribute("data-asset", first);
  await expect(page.getByTestId("studio-reviewed")).toHaveAttribute("data-count", "0");
  expect(studio.requests.at(-1)).toEqual({ method: "PUT", path: keepPath, body: { asset_ids: [first], kept: false } });
  await expect(undo).toBeDisabled();
});
