// 黄金路径：真实后端上 建数据集 → 导入 → 清洗 → 去重 → 打标 → 导出，最后检查磁盘上的导出结果。
// 后端、素材和替身见 setup.ts 与 fakes/；这里只模拟 MyGo 宿主（Host.RuntimeMetadata 指向真实后端，选目录按队列返回）。

import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Page } from "@playwright/test";

import { expect, test } from "../fixtures/test";
import { goldenEnv } from "./setup";

declare global {
  interface Window {
    /** 下一次「选目录」返回的路径，按顺序取。 */
    __goldenPicks?: string[];
  }
}

// 不用默认的健康后端模拟：所有请求都发给真实后端。
test.use({ healthyBackend: false });

/** 和桌面宿主一样：后端已就绪，运行时 origin 是真实后端的回环地址。 */
async function desktopHost(page: Page, apiOrigin: string): Promise<void> {
  await page.addInitScript((origin) => {
    window.__goldenPicks = [];
    Object.assign(window, {
      mygo: {
        call: async (method: string) => {
          if (method === "Host.BackendStatus") return { state: "ready" };
          if (method === "Host.RuntimeMetadata") return { apiOrigin: origin, backendVersion: null };
          if (method === "Host.SelectDirectory") return window.__goldenPicks?.shift() ?? null;
          if (method === "Host.RevealInFileManager") return null;
          throw new Error(`unexpected method ${method}`);
        },
      },
    });
  }, apiOrigin);
}

async function pickNext(page: Page, path: string): Promise<void> {
  await page.evaluate((next) => window.__goldenPicks?.push(next), path);
}

const rail = (page: Page) => page.getByTestId("stage-rail");
const removed = (page: Page, stage: string) => rail(page).locator(`[data-stage="${stage}"] [data-removed]`);
const output = (page: Page, stage: string) => rail(page).locator(`[data-stage="${stage}"] [data-count]`);

/** 区域里解码成功的图片数。跨源的后端图片少了 crossorigin 会被 local_origin_guard 403，这里会是 0。 */
const loadedImages = (scope: ReturnType<Page["locator"]>) =>
  scope.locator("img").evaluateAll((images) =>
    images.filter((image) => image instanceof HTMLImageElement && image.complete && image.naturalWidth > 0).length);

test("建数据集、导入、清洗、去重、打标、导出，导出目录里是留下的图和写好的 caption", async ({ page }) => {
  const { apiOrigin, source, exportTarget } = goldenEnv();
  await desktopHost(page, apiOrigin);
  await page.goto("/");
  await expect(page.getByTestId("dataset-empty")).toBeVisible();

  // 首次启动先用样图练习，最后进入真正的新建表单。
  const tutorial = page.getByTestId("dataset-tutorial");
  await tutorial.getByTestId("deck-card").nth(1).click();
  await tutorial.getByRole("button", { name: "给保留的图打标" }).click();
  await tutorial.getByRole("slider").press("End");
  await tutorial.getByRole("slider").press("ArrowLeft");
  await tutorial.getByRole("slider").press("ArrowLeft");
  await tutorial.getByRole("button", { name: "写入样例并预览导出" }).click();
  await expect(tutorial.getByTestId("tutorial-caption")).toHaveText("sailboat");
  await tutorial.getByRole("button", { name: "新建数据集" }).click();
  const dialog = page.getByTestId("dataset-dialog");
  await expect(dialog.getByLabel("名称")).toBeFocused();
  await page.keyboard.type("黄金路径");
  await dialog.getByLabel("触发词").fill("golden_hero");
  await dialog.getByRole("button", { name: "创建" }).click();
  await expect(page).toHaveURL(/#\/datasets\/[^/]+\/collect$/);
  await expect(page.getByTestId("collect-empty")).toBeVisible();

  // 导入素材文件夹：后端建来源、扫描、哈希，8 张都进网格。
  await pickNext(page, source);
  await page.getByTestId("collect-add-folder").click();
  await expect(page.getByTestId("collect-roots")).toContainText("golden_set");
  await expect(page.getByTestId("virtual-grid").getByRole("option")).toHaveCount(8);
  await expect(output(page, "collect")).toHaveText("8");
  await expect.poll(() => loadedImages(page.getByTestId("virtual-grid"))).toBe(8);

  // 清洗：默认选项下假完成度模型标出黑白和草稿各一张；标记默认剔除，直接 Enter 提交。
  await rail(page).locator('[data-stage="clean"]').click();
  await page.getByTestId("triage-run").click();
  const cleanDeck = page.getByTestId("clean-deck");
  await expect(page.getByTestId("clean-progress")).toContainText("标记 2 张");
  await expect(cleanDeck.getByTestId("deck-card")).toHaveCount(2);
  await expect(cleanDeck).toContainText("黑白");
  await expect(cleanDeck).toContainText("草稿");
  await expect(cleanDeck.locator('[data-testid="deck-card"][aria-pressed="false"]')).toHaveCount(2);
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("clean-done")).toBeVisible();
  await expect(removed(page, "clean")).toHaveText("−2");
  await expect(output(page, "clean")).toHaveText("6");

  // 去重：a / a_copy 像素相同，自动留文件大的 a；b / b_small 是一组相似图，Enter 采用推荐（留大图 b）。
  await rail(page).locator('[data-stage="dedup"]').click();
  await page.getByTestId("triage-run").click();
  await expect(page.getByTestId("dedup-counter")).toHaveText("第 1 / 1 组");
  await expect(removed(page, "dedup")).toHaveText("−1");
  const deck = page.getByTestId("compare-deck");
  await expect(deck.getByTestId("deck-card")).toHaveCount(2);
  await expect.poll(() => loadedImages(deck)).toBe(2);
  const kept = deck.locator('[data-testid="deck-card"][data-kept="true"]');
  await expect(kept).toHaveCount(1);
  await expect(kept).toContainText("b.png");
  await expect(kept).toContainText("推荐");
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("dedup-done")).toBeVisible();
  await expect(removed(page, "dedup")).toHaveText("−2");
  await expect(output(page, "dedup")).toHaveText("4");

  // 打标：还没有分数，先跑一遍（假模型按底色给 *_theme），再把结果写成 caption。
  await rail(page).locator('[data-stage="tag"]').click();
  await expect(page.getByTestId("tag-scores")).toContainText("4 张里有 4 张待打标");
  await page.getByTestId("tag-run").click();
  await expect(page.getByTestId("tag-scores")).toContainText("已生成 4 张的打标结果");
  await expect(page.getByTestId("tag-changed")).toHaveAttribute("data-count", "4");
  // 提高 general 阈值：保留 0.8 的颜色主题，不写入 0.6 的 simple background。
  const general = page.getByTestId("tag-threshold-wd-vit-v3-general");
  await general.getByRole("slider").press("End");
  for (let step = 0; step < 20; step += 1) await page.keyboard.press("ArrowLeft");
  await expect(general).toHaveAttribute("data-value", "0.79");
  await page.getByTestId("tag-write").click();
  const write = page.getByTestId("tag-write-dialog");
  await expect(write.getByTestId("tag-write-stats")).toHaveAttribute("data-changes", "4");
  await write.getByTestId("tag-write-apply").click();
  await expect(write).toBeHidden();
  await expect(page.locator("[data-sonner-toast]").filter({ hasText: "已写入 4 张标注" })).toBeVisible();

  // 按阶段导航经过图谱，无需先生成地图即可继续导出。
  await page.getByRole("link", { name: "进入图谱" }).click();
  await page.getByRole("link", { name: "进入导出" }).click();
  await expect(page.getByTestId("export-trigger")).toHaveValue("golden_hero");
  await pickNext(page, exportTarget);
  await page.getByTestId("export-pick").click();
  await expect(page.getByTestId("export-target")).toHaveValue(exportTarget);
  await page.getByTestId("export-preview").click();
  const plan = page.getByTestId("export-plan");
  await expect(plan.getByTestId("export-plan-output")).toHaveText(join(exportTarget, "10_golden_hero"));
  await expect(plan.getByTestId("export-plan-stats")).toContainText("4 张图 · 4 个标注");
  await page.getByTestId("export-start").click();
  const current = page.getByTestId("export-current");
  await expect(current).toHaveAttribute("data-status", "succeeded");
  await expect(current.getByTestId("export-status")).toHaveText("完成");

  // 磁盘：留下的 4 张原样复制，caption 触发词在前、打标结果按底色、低于阈值的标签不在。
  const folder = join(exportTarget, "10_golden_hero");
  expect(readdirSync(folder).sort()).toEqual(["a.png", "a.txt", "b.png", "b.txt", "e.png", "e.txt", "f.png", "f.txt"]);
  for (const name of ["a", "b", "e", "f"]) {
    expect(readFileSync(join(folder, `${name}.png`)).equals(readFileSync(join(source, `${name}.png`)))).toBe(true);
  }
  const caption = (name: string) => readFileSync(join(folder, `${name}.txt`), "utf8").trim();
  expect(caption("a")).toBe("golden_hero, 1girl, solo, red theme");
  expect(caption("b")).toBe("golden_hero, 1girl, solo, blue theme");
  expect(caption("e")).toBe("golden_hero, 1girl, solo, green theme");
  expect(caption("f")).toBe("golden_hero, 1girl, solo, red theme");

  // 在隔离的原图库里模拟预览之后手工新增的标签。重新预览不应自动授权覆盖。
  await rail(page).locator('[data-stage="tag"]').click();
  const sync = page.getByTestId("tag-sync-gallery");
  const syncDialog = page.getByTestId("tag-sync-gallery-dialog");
  const confirm = syncDialog.getByTestId("tag-sync-gallery-confirm");
  await sync.click();
  await expect(syncDialog.getByTestId("tag-sync-gallery-stats")).toContainText("新建 4 个");
  const original = join(source, "a.txt");
  writeFileSync(original, "hand_edited", { flag: "wx" });
  await confirm.click();
  await syncDialog.getByRole("button", { name: "重新预览" }).click();
  const review = syncDialog.getByTestId("sync-review");
  await expect(review).toContainText(original);
  await expect(review).toContainText("hand_edited");
  await expect(review).toContainText("red theme");
  await expect(review.getByRole("checkbox")).not.toBeChecked();
  await expect(syncDialog.getByTestId("tag-sync-gallery-stats")).toContainText("新建 3 个，跳过 1 份");
  await confirm.click();
  await expect(syncDialog).toBeHidden();
  expect(readFileSync(original, "utf8")).toBe("hand_edited");
  expect(readFileSync(join(source, "b.txt"), "utf8")).toContain("blue theme");
  await sync.click();
  await expect(confirm).toBeDisabled();
  await review.getByRole("checkbox").click();
  await confirm.click();
  await expect(syncDialog).toBeHidden();
  expect(readFileSync(original, "utf8")).toContain("red theme");
});
