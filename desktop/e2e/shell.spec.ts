import type { Locator } from "@playwright/test";

import { FakeDatasets } from "./fixtures/datasets";
import { FakeGalleryStudio } from "./fixtures/gallery-studio";
import { FakeLibrary } from "./fixtures/library";
import { expect, test } from "./fixtures/test";
import { FakeTriage } from "./fixtures/triage";

/** 圆点中心和当前项锚点中心的纵向距离。 */
async function dotOffset(dot: Locator, anchor: Locator): Promise<number> {
  const [dotBox, anchorBox] = await Promise.all([dot.boundingBox(), anchor.boundingBox()]);
  if (!dotBox || !anchorBox) return Number.POSITIVE_INFINITY;
  return Math.abs(dotBox.y + dotBox.height / 2 - (anchorBox.y + anchorBox.height / 2));
}

test("侧栏导航切换页面，金色圆点跟到当前项", async ({ page }) => {
  await page.goto("/");
  const sidebar = page.getByTestId("sidebar");
  const nav = sidebar.getByRole("navigation", { name: "主导航" });
  const dot = nav.getByTestId("nav-dot");

  await expect(nav.getByRole("link", { name: "数据集" })).toHaveAttribute("aria-current", "page");
  await expect(dot).toHaveAttribute("data-visible", "true");
  await expect.poll(() => dotOffset(dot, nav.locator('[data-nav="datasets"] [data-dot-anchor]'))).toBeLessThan(1);

  for (const [name, id, hash] of [
    ["图库", "library", "#/library"],
    ["任务", "jobs", "#/jobs"],
    ["设置", "settings", "#/settings/preferences"],
  ] as const) {
    await nav.getByRole("link", { name }).click();
    await expect(page).toHaveURL(new RegExp(`${hash}$`));
    await expect(nav.getByRole("link", { name })).toHaveAttribute("aria-current", "page");
    await expect(nav.locator("[aria-current=page]")).toHaveCount(1);
    await expect.poll(() => dotOffset(dot, nav.locator(`[data-nav="${id}"] [data-dot-anchor]`))).toBeLessThan(1);
  }

  // 圆点只有一个，颜色是金色。
  await expect(nav.getByTestId("nav-dot")).toHaveCount(1);
  expect(await dot.evaluate((element) => getComputedStyle(element).backgroundColor)).toBe("rgb(230, 189, 117)");
});

test("数据集阶段和设置分区各有自己的圆点", async ({ page }) => {
  const backend = new FakeDatasets();
  const id = backend.add({ name: "圆点数据集" });
  await backend.install(page);
  await page.goto(`/#/datasets/${id}/tag`);
  const rail = page.getByTestId("stage-rail");
  await expect(page.getByRole("heading", { name: "圆点数据集" })).toBeVisible();
  await expect(rail.locator('[data-stage="tag"]')).toHaveAttribute("aria-current", "page");
  await rail.getByRole("link", { name: /^导出/ }).click();
  await expect(page).toHaveURL(new RegExp(`#/datasets/${id}/export$`));
  await expect
    .poll(() => dotOffset(rail.getByTestId("nav-dot"), rail.locator('[data-stage="export"] [data-dot-anchor]')))
    .toBeLessThan(1);
  // 侧栏里数据集仍是当前项。
  await expect(page.getByTestId("sidebar").getByRole("link", { name: "数据集" })).toHaveAttribute("aria-current", "page");

  await page.goto("/#/settings");
  await expect(page).toHaveURL(/#\/settings\/preferences$/);
  const settings = page.getByRole("navigation", { name: "设置分区" });
  await expect(settings.getByRole("link").first()).toHaveAccessibleName("偏好");
  await expect(settings.getByRole("link", { name: "偏好" })).toHaveAttribute("aria-current", "page");
  await settings.getByRole("link", { name: "诊断" }).click();
  await expect(settings.getByRole("link", { name: "诊断" })).toHaveAttribute("aria-current", "page");
});

test("审核阶段临时收起侧栏，跨阶段保留手动展开，导出恢复全局设置", async ({ page }) => {
  const backend = new FakeDatasets();
  const id = backend.add({ name: "侧栏工作区" });
  await backend.install(page);
  await page.goto(`/#/datasets/${id}/collect`);
  const sidebar = page.getByTestId("sidebar");
  const rail = page.getByTestId("stage-rail");
  await expect(sidebar).toHaveCSS("width", "56px");
  await expect(rail.locator('[data-stage="collect"]')).toHaveAttribute("aria-current", "page");
  await page.keyboard.press("Control+b");
  await expect(sidebar).toHaveCSS("width", "208px");
  await rail.locator('[data-stage="tag"]').click();
  await expect(rail.locator('[data-stage="tag"]')).toHaveAttribute("aria-current", "page");
  await expect(sidebar).toHaveCSS("width", "208px");
  await page.getByTestId("sidebar-toggle").click();
  await expect(sidebar).toHaveCSS("width", "56px");
  await rail.locator('[data-stage="export"]').click();
  await expect(sidebar).toHaveCSS("width", "208px");
  expect(await page.evaluate(() => localStorage.getItem("ldos.sidebar"))).toBeNull();

  await page.keyboard.press("Control+b");
  await expect(sidebar).toHaveCSS("width", "56px");
  await rail.locator('[data-stage="collect"]').click();
  await expect(rail.locator('[data-stage="collect"]')).toHaveAttribute("aria-current", "page");
  await page.getByTestId("sidebar-toggle").click();
  await expect(sidebar).toHaveCSS("width", "208px");
  await sidebar.getByRole("link", { name: "数据集" }).click();
  await expect(sidebar.getByRole("button", { name: "查找功能" })).toBeVisible();
  await expect(page).toHaveURL(/#\/$/);
  await expect(sidebar).toHaveCSS("width", "56px");
  expect(await page.evaluate(() => localStorage.getItem("ldos.sidebar"))).toBe("collapsed");
});

test("图库审查直接进入图标轨，键盘可以识别并返回图库", async ({ page }) => {
  const library = new FakeLibrary();
  const source = library.addSource({ name: "原片", tree: { "": 2 } });
  await library.install(page);
  await new FakeGalleryStudio(library).install(page);
  await page.goto(`/#/library/${source.sourceId}/review`);
  const sidebar = page.getByTestId("sidebar");
  await expect(page.getByTestId("studio")).toBeVisible();
  await page.setViewportSize({ width: 880, height: 600 });
  await expect(sidebar).toHaveCSS("width", "56px");
  await page.getByTestId("sidebar-toggle").focus();
  await page.keyboard.press("Tab");
  await page.keyboard.press("Tab");
  const libraryLink = sidebar.getByRole("link", { name: "图库" });
  await expect(libraryLink).toBeFocused();
  await expect(libraryLink).toHaveAttribute("aria-current", "page");
  await expect(libraryLink.getByText("图库")).toBeInViewport();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/#\/library$/);
  await expect(sidebar).toHaveCSS("width", "208px");
});

test("查找功能默认只列当前操作，输入后可以跨页面定位", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("[data-shell]")).toBeVisible();

  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog");
  await expect(palette.getByPlaceholder("搜索页面、设置或操作…")).toBeFocused();
  await expect(palette.locator('[data-command-id="home.create"]')).toBeVisible();
  await expect(palette.locator('[data-command-id="nav.settings.diagnostics"]')).toHaveCount(0);

  await page.keyboard.type("任务");
  await expect(palette.locator("[data-command-id]")).toHaveCount(1);
  await page.keyboard.press("Enter");
  await expect(palette).toHaveCount(0);
  await expect(page).toHaveURL(/#\/jobs$/);

  // 英文别名也能搜到；Esc 关闭后焦点回到页面。
  await page.keyboard.press("Control+k");
  await page.keyboard.type("diagnostics");
  await expect(palette.locator("[data-command-id]")).toHaveCount(1);
  await expect(palette.locator('[data-command-id="nav.settings.diagnostics"]')).toContainText("诊断");
  await expect(palette.locator('[data-command-id="nav.settings.diagnostics"]')).toContainText("设置");
  await page.keyboard.press("Escape");
  await expect(palette).toHaveCount(0);
  await expect(page).toHaveURL(/#\/jobs$/);

  await page.getByTestId("sidebar").getByRole("button", { name: /查找功能/ }).click();
  await expect(palette).toBeVisible();
  await page.keyboard.press("Control+k");
  await expect(palette).toHaveCount(0);

  await page.keyboard.press("Control+k");
  await page.keyboard.type("快捷键");
  await palette.locator('[data-command-id="shell.shortcuts"]').click();
  await expect(page.getByTestId("shortcut-sheet")).toBeVisible();
  await expect(palette).toHaveCount(1);
});

test("? 打开快捷键表，内容来自按键注册表", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("[data-shell]")).toBeVisible();
  await page.keyboard.press("Shift+?");
  const sheet = page.getByTestId("shortcut-sheet");
  await expect(sheet.getByRole("heading", { name: "快捷键" })).toBeVisible();
  await expect(sheet.locator('[data-shortcut="home.create"]')).toBeVisible();
  await expect(sheet.locator('[data-shortcut="shell.palette"]')).toBeHidden();
  await sheet.locator("summary").press("Enter");
  await expect(sheet.locator('[data-shortcut="shell.palette"]')).toBeVisible();
  await expect(sheet.locator('[data-shortcut="shell.palette"]')).toContainText("Ctrl");
  await expect(sheet.locator('[data-shortcut="shell.activity"]')).toContainText("J");
  await expect(sheet.locator('[data-shortcut="shell.escape"]')).toContainText("Esc");
  // 速查打开时全局按键暂停，Ctrl+K 不再叠一层搜索。
  await page.keyboard.press("Control+k");
  await expect(page.getByRole("dialog")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
});

test("英文舒适密度的快捷键表按当前上下文排列，长键组不横溢，可键盘翻页", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("ldos.locale", "en");
    localStorage.setItem("ldos.density", "comfortable");
  });
  const backend = new FakeDatasets();
  const id = backend.add({ name: "Keyboard review", members: 8 });
  await backend.install(page);
  await new FakeTriage(backend, id, {
    ready: ["clean"],
    clean: backend.datasets.get(id)!.members.map(({ asset_id }) => ({ asset: asset_id, reasons: ["rough"] })),
  }).install(page);
  await page.goto(`/#/datasets/${id}/clean`);
  await expect(page.getByTestId("clean-deck").getByTestId("deck-card")).toHaveCount(8);
  await page.keyboard.press("Shift+?");
  const sheet = page.getByTestId("shortcut-sheet");
  const list = sheet.getByRole("region", { name: "Keyboard shortcuts" });
  await expect(list).toBeFocused();
  await expect(list.locator("summary")).toContainText("General");
  await expect(list.locator('[data-shortcut="clean.toggle"]')).toContainText("1–8");
  await list.locator("summary").press("Enter");
  await list.focus();
  for (const [width, height] of [[1440, 900], [1280, 800], [880, 400]] as const) {
    await page.setViewportSize({ width, height });
    await expect(sheet).toBeInViewport({ ratio: 1 });
    expect(await list.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
    expect(await list.locator("[data-shortcut]").evaluateAll((rows) => rows.every((row) => row.scrollWidth <= row.clientWidth))).toBe(true);
  }
  const escape = list.locator('[data-shortcut="shell.escape"]');
  await page.keyboard.press("Home");
  await expect(escape).not.toBeInViewport();
  await page.keyboard.press("End");
  await expect(escape).toBeInViewport({ ratio: 1 });
  await expect(sheet.getByRole("heading", { name: "Keyboard shortcuts" })).toBeInViewport();
  await page.keyboard.press("Home");
  await expect(list.locator('[data-shortcut="clean.toggle"]')).toBeInViewport({ ratio: 1 });
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`#/datasets/${id}/clean$`));
});

test("Ctrl+J 打开任务速览，Esc 依次关闭浮层、回到上一级", async ({ page }) => {
  await page.goto("/#/jobs/crawls/batch-7");
  await expect(page.getByRole("heading", { name: "采集批次 batch-7" })).toBeVisible();

  await page.keyboard.press("Control+j");
  const preview = page.getByTestId("job-preview");
  await expect(preview.getByText("暂无进行中的任务")).toBeVisible();
  await page.keyboard.press("Control+j");
  await expect(preview).toHaveCount(0);
  await page.keyboard.press("Control+j");
  await expect(preview).toBeVisible();

  await page.keyboard.press("Escape");
  await expect(preview).toHaveCount(0);
  await expect(page).toHaveURL(/#\/jobs\/crawls\/batch-7$/);

  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/#\/jobs$/);
  // 顶层页面没有上一级，Esc 不再跳转。
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/#\/jobs$/);
});

test("未知路由显示 404 页面", async ({ page }) => {
  await page.goto("/#/no/such/page");
  await expect(page.getByRole("heading", { name: "页面不存在" })).toBeVisible();
  await expect(page.getByRole("button", { name: "重试" })).toHaveCount(0);
  await page.getByRole("link", { name: "回到数据集" }).click();
  await expect(page.getByTestId("sidebar").getByRole("link", { name: "数据集" })).toHaveAttribute("aria-current", "page");
});

test.describe("路由模块加载故障", () => {
  // 主动断开模块请求会产生预期的浏览器和 SvelteKit console.error。
  test.use({ allowConsoleErrors: true });

  test("显示 500 而非页面不存在，重试留在原路由", async ({ page }) => {
    const routeModule = (url: URL) => url.pathname.endsWith("/routes/jobs/+page.svelte");
    await page.route(routeModule, (route) => route.abort(), { times: 1 });
    await page.goto("/#/library");
    await page.getByTestId("sidebar").getByRole("link", { name: "任务" }).click();
    await expect(page.getByRole("heading", { name: "页面加载失败" })).toBeVisible();
    await expect(page.getByText("500", { exact: true })).toBeVisible();
    await expect(page.getByTestId("not-found")).toHaveCount(0);
    await page.getByTestId("page-load-failed").getByRole("button", { name: "重试" }).click();
    await expect(page).toHaveURL(/#\/jobs$/);
    await expect(page.getByTestId("jobs-tabs")).toBeVisible();
  });
});
