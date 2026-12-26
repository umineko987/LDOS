import { mockApi } from "./fixtures/api";
import { FakeDatasets } from "./fixtures/datasets";
import { expect, test } from "./fixtures/test";

test("首次练习只操作样图；选择、阈值和导出预览联动，可回退、完成并重看", async ({ page }) => {
  const backend = new FakeDatasets();
  await backend.install(page);
  const writes: string[] = [];
  page.on("request", (request) => {
    if (request.url().includes("/api/") && request.method() !== "GET") writes.push(request.url());
  });
  await page.goto("/");
  const tour = page.getByTestId("dataset-tutorial");
  await expect(tour).toBeVisible();
  const cards = tour.getByTestId("deck-card");
  await expect(cards).toHaveCount(2);
  await expect.poll(() => cards.locator("img").evaluateAll((images) => images.every((img) => img instanceof HTMLImageElement && img.naturalWidth > 0))).toBe(true);
  await page.keyboard.press("n");
  await page.keyboard.press("Control+k");
  await expect(page.getByRole("dialog")).toHaveCount(1);
  await expect(page.getByTestId("dataset-dialog")).toHaveCount(0);

  const tag = tour.getByRole("button", { name: "给保留的图打标" });
  await expect(tag).toBeDisabled();
  await page.keyboard.press("1");
  await expect(cards.first()).toHaveAttribute("aria-pressed", "false");
  await cards.last().click();
  await expect(tour).toContainText("每组至少保留一张");
  await cards.first().click();
  await expect(tag).toBeDisabled();
  await cards.first().click();
  await tag.click();

  const slider = tour.getByRole("slider");
  const preview = tour.getByRole("button", { name: "写入样例并预览导出" });
  await expect(slider).toBeFocused();
  await expect(preview).toBeDisabled();
  await slider.press("End");
  await expect(tour).toContainText("没有标签达到阈值");
  await expect(preview).toBeDisabled();
  await tour.getByTitle("恢复默认值 0.35").click();
  for (let i = 0; i < 7; i++) await slider.press("ArrowRight");
  await expect(slider).toHaveAttribute("aria-valuenow", "0.42");
  await expect(preview).toBeDisabled();
  await slider.press("ArrowRight");
  await expect(preview).toBeEnabled();
  await preview.click();
  await expect(tour).toContainText("moonrise.txt");
  await expect(tour.getByTestId("tutorial-caption")).toHaveText("sailboat, moon, mountain");
  await tour.getByRole("button", { name: "上一步" }).click();
  await expect(preview).toBeEnabled();
  await preview.click();
  await tour.getByRole("button", { name: "完成教程" }).click();
  await expect(tour).toHaveCount(0);
  expect(writes).toEqual([]);
  expect(backend.datasets.size).toBe(0);

  await page.reload();
  await expect(page.getByTestId("dataset-empty")).toBeVisible();
  await expect(tour).toHaveCount(0);
  await page.getByTestId("tutorial-open").click();
  await expect(tag).toBeDisabled();
  await expect(cards.first()).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("Escape");
  await expect(tour).toHaveCount(0);
  await expect(page.getByTestId("tutorial-open")).toBeFocused();
});

test("英文最小窗口可以跳过，重启后不弹出，手动重看后可衔接真实建集", async ({ page }) => {
  await page.setViewportSize({ width: 880, height: 600 });
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.addInitScript(() => localStorage.setItem("ldos.locale", "en"));
  await new FakeDatasets().install(page);
  await page.goto("/");
  const tour = page.getByTestId("dataset-tutorial");
  await expect(tour.getByRole("button", { name: "Skip tutorial" })).toBeInViewport({ ratio: 1 });
  await tour.getByRole("button", { name: "Skip tutorial" }).click();
  await expect(tour).toHaveCount(0);
  await page.reload();
  await expect(page.getByTestId("dataset-empty")).toBeVisible();
  await expect(tour).toHaveCount(0);
  await page.getByTestId("tutorial-open").click();
  await tour.getByTestId("deck-card").last().click();
  await tour.getByRole("button", { name: "Tag the image" }).click();
  const thumb = await tour.getByRole("slider").boundingBox();
  if (!thumb) throw new Error("Slider not visible");
  await page.mouse.move(thumb.x + thumb.width / 2, thumb.y + thumb.height / 2);
  await page.mouse.down();
  await page.mouse.move(thumb.x + 54, thumb.y + thumb.height / 2, { steps: 5 });
  await page.mouse.up();
  await tour.getByRole("button", { name: "Apply to sample and preview export" }).click();
  await expect(tour).toContainText("sunset.txt");
  const create = tour.getByRole("button", { name: "New dataset" });
  await expect(create).toBeInViewport({ ratio: 1 });
  await create.click();
  await expect(tour).toHaveCount(0);
  await expect(page.getByTestId("dataset-dialog").getByLabel("Name", { exact: true })).toBeFocused();
});

test("列表还在加载时手动打开并跳过，空列表返回后不再自动弹出", async ({ page }) => {
  let release!: () => void;
  const ready = new Promise<void>((resolve) => { release = resolve; });
  await mockApi(page, "get", "/api/v1/datasets", async () => {
    await ready;
    return { body: { items: [] } };
  });
  await page.goto("/");
  const tour = page.getByTestId("dataset-tutorial");
  await page.getByTestId("tutorial-open").click();
  await tour.getByRole("button", { name: "跳过教程" }).click();
  await expect(tour).toHaveCount(0);
  release();
  await expect(page.getByTestId("dataset-empty")).toBeVisible();
  await page.getByTestId("dataset-create").click();
  await expect(page.getByTestId("dataset-dialog")).toBeVisible();
  await expect(tour).toHaveCount(0);
});

test("已有数据集不打断，键盘从卡片移到教程入口可重看", async ({ page }) => {
  const backend = new FakeDatasets();
  backend.add({ name: "已有数据集", members: 4 });
  await backend.install(page);
  await page.goto("/");
  await expect(page.getByText("已有数据集")).toBeVisible();
  const tour = page.getByTestId("dataset-tutorial");
  await expect(tour).toHaveCount(0);
  await page.keyboard.press("j");
  await page.getByTestId("tutorial-open").press("Enter");
  await expect(tour).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(tour).toHaveCount(0);
  await expect(page.getByText("已有数据集")).toBeVisible();
});
