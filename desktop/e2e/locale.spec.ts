import { FakeDatasets } from "./fixtures/datasets";
import { expect, test } from "./fixtures/test";

test("默认中文，切到英文后不刷新页面，重启后保持", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("html")).toHaveAttribute("lang", "zh-CN");
  await expect(page.getByText("数据集工作台")).toBeVisible();

  await page.locator('[data-nav="settings"]').click();
  const switcher = page.getByTestId("prefs-language");
  await expect(switcher.getByRole("button", { name: "中文" })).toHaveAttribute("aria-pressed", "true");

  const navigations: string[] = [];
  page.on("framenavigated", (frame) => {
    if (frame === page.mainFrame()) navigations.push(frame.url());
  });
  await switcher.getByRole("button", { name: "English" }).click();

  await expect(page.locator("html")).toHaveAttribute("lang", "en");
  await expect(page.locator('[data-nav="library"]')).toHaveAccessibleName("Library");
  await expect(switcher.getByRole("button", { name: "English" })).toHaveAttribute("aria-pressed", "true");
  expect(navigations, "切换语言不应重新加载文档").toEqual([]);
  expect(await page.evaluate(() => localStorage.getItem("ldos.locale"))).toBe("en");

  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("lang", "en");
  await expect(page.getByRole("heading", { name: "Preferences" })).toBeVisible();
});

test("紧凑视口切到英文后，长名称不挤掉阶段、操作或数量", async ({ page }) => {
  const backend = new FakeDatasets();
  const id = backend.add({ name: "Long dataset name ".repeat(6), trigger_word: "sample_word_".repeat(8), members: 8 });
  await backend.install(page);
  await page.setViewportSize({ width: 880, height: 800 });
  await page.goto("/#/settings/preferences");
  await page.getByTestId("prefs-language").getByRole("button", { name: "English" }).click();
  await expect(page.locator("html")).toHaveAttribute("lang", "en");
  await page.goto(`/#/datasets/${id}/collect`);
  const header = page.getByTestId("dataset-header");
  const rail = page.getByTestId("stage-rail");
  const sidebar = page.getByTestId("sidebar");
  await expect(sidebar).toHaveCSS("width", "56px");
  await expect(header.getByTestId("dataset-export-direct")).toHaveAccessibleName("Go to export");
  await expect(rail.locator('[data-stage="collect"] [data-count]')).toHaveText("8");
  await expect(rail.locator('[data-stage="collect"] [data-yield]')).toHaveText("100%");
  await page.keyboard.press("Control+b");
  await expect(sidebar).toHaveCSS("width", "208px");
  await expect(header.getByTestId("dataset-editor")).toBeInViewport({ ratio: 1 });
  await expect(header.locator('[data-nav="inspection"]')).toBeInViewport({ ratio: 1 });
  await expect(rail.locator('[data-stage="export"]')).toBeInViewport({ ratio: 1 });
  expect(await header.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
  expect(await rail.locator("a").evaluateAll((links) => links.every((link) => link.scrollWidth <= link.clientWidth))).toBe(true);
});
