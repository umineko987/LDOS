import { mockApi } from "./fixtures/api";
import { mockAtlasImages } from "./fixtures/atlas";
import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeTagger } from "./fixtures/tagger";
import { expect, test } from "./fixtures/test";

test("体检只显示一张低分辨率图时，排除和撤销都不触及同标签的另一张图", async ({ page }) => {
  const datasets = new FakeDatasets();
  const dataset = datasets.add({ name: "Scope", members: 2 });
  const [low, normal] = ["a2-001", "a2-002"] as const;
  const members = datasets.datasets.get(dataset)!.members;
  members[0] = { ...members[0]!, width: 320, height: 240 };
  await datasets.install(page);
  await mockAtlasImages(page);
  const captions = new FakeCaptions(datasets);
  captions.set(low, "sketch, solo");
  captions.set(normal, "sketch, hat");
  const tagger = new FakeTagger();
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await mockApi(page, "get", "/api/v1/ai/services", { items: [] });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/inspection", {
    member_count: 2, output_count: 2, sizes_known: 2, tags_read: 2,
    atlas_status: "unavailable", atlas_lens: "style", score_coverage_known: false,
    stages: [{ stage: "collect", input: 2, output: 2, excluded: 0, stale: false, status: "ready" }],
    groups: [{ kind: "low_resolution", count: 1, asset_ids: [low] }],
  });
  const ui = (id: string) => page.getByTestId(id);
  await page.goto(`/#/datasets/${dataset}/tag`);
  await ui("tag-view-mode").locator('[data-value="studio"]').click();
  await ui("studio-query").fill("hat");
  await expect(ui("studio-count")).toHaveAttribute("data-count", "1");
  const selected = ui("virtual-grid").locator('[data-index="0"]');
  await selected.click();
  await expect(selected).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Control+i");
  await ui("inspection-low_resolution").click();
  await expect(ui("evidence-filter")).toBeVisible();
  await expect(ui("studio-frequency").locator('[data-tag="sketch"]')).toHaveAttribute("data-count", "1");
  await ui("studio-distill-open").click();
  const exclude = ui("studio-antipattern-exclude");
  await expect(exclude).toContainText("1 张");
  await exclude.click();
  await expect(ui("studio-count")).toHaveAttribute("data-count", "0");
  expect(datasets.decisions).toEqual([{ stage: "tag", decision: "exclude", reason: "antipattern", asset_ids: [low] }]);
  await ui("studio-undo").click();
  await expect(ui("studio-count")).toHaveAttribute("data-count", "1");
  expect(datasets.decisions).toHaveLength(2);
  expect(datasets.decisions[1]).toMatchObject({ stage: "tag", decision: "clear", asset_ids: [low] });
  await ui("evidence-filter-back").click();
  await expect(ui("studio-query")).toHaveValue("hat");
  await expect(selected).toHaveAttribute("aria-selected", "true");
  await ui("studio-inspector-toggle").click();
  await expect(ui("studio-tags-all").locator('[data-tag="hat"]')).toBeVisible();
});

test("连续查看体检线索后，网格位置、选择和逐张校对游标都可恢复", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const datasets = new FakeDatasets();
  const count = 120;
  const dataset = datasets.add({ name: "Focus", members: count });
  await datasets.install(page);
  await mockAtlasImages(page);
  const captions = new FakeCaptions(datasets);
  const tagger = new FakeTagger();
  for (let i = 3; i <= count; i++) {
    captions.set("a2-" + String(i).padStart(3, "0"), "solo, hat");
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await mockApi(page, "get", "/api/v1/ai/services", { items: [] });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/inspection", {
    member_count: count,
    output_count: count,
    sizes_known: count,
    tags_read: count,
    atlas_status: "ready",
    atlas_lens: "style",
    score_coverage_known: true,
    stages: [{ stage: "collect", input: count, output: count, excluded: 0, stale: false, status: "ready" }],
    groups: [
      { kind: "untagged", count: 2, asset_ids: ["a2-001", "a2-002"] },
      { kind: "outlier", stage: "atlas", count: 1, asset_ids: ["a2-100"] },
    ],
  });
  const ui = (id: string) => page.getByTestId(id);
  const grid = ui("virtual-grid");
  const cell = grid.locator('[data-index="117"]');
  async function inspect(kind: string, matches: number) {
    await page.keyboard.press("Control+i");
    await ui("inspection-" + kind).click();
    await expect(ui("evidence-filter")).toBeVisible();
    await expect(ui("studio-count")).toHaveAttribute("data-count", String(matches));
    await expect(grid.locator('[aria-selected="true"]')).toHaveCount(matches);
  }
  await page.goto("/#/datasets/" + dataset + "/tag");
  await ui("tag-view-mode").getByRole("button", { name: "标签工作室" }).click();
  await ui("studio-query").fill("hat");
  await expect(ui("studio-count")).toHaveAttribute("data-count", "118");
  await grid.evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  await cell.click();
  await expect(cell).toHaveAttribute("aria-selected", "true");
  const scroll = await grid.evaluate((el) => el.scrollTop);
  expect(scroll).toBeGreaterThan(0);
  await inspect("untagged", 2);
  await inspect("outlier", 1);
  await ui("evidence-filter-back").click();
  await expect(ui("studio-query")).toHaveValue("hat");
  await expect(cell).toHaveAttribute("aria-selected", "true");
  await expect.poll(() => grid.evaluate((el) => el.scrollTop)).toBe(scroll);
  await expect(grid).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(ui("studio-triage")).toHaveAttribute("data-asset", "a2-120");
  await inspect("untagged", 2);
  await ui("evidence-filter-back").click();
  await expect(ui("studio-triage")).toHaveAttribute("data-asset", "a2-120");
  await expect(ui("studio-triage-position")).toHaveText("118 / 118");
  await expect(ui("studio-query")).toHaveValue("hat");
  const strip = ui("studio-filmstrip");
  await expect(strip.locator('[aria-current="true"]')).toHaveAttribute("data-asset", "a2-120");
  expect(await strip.locator("button").count()).toBeLessThanOrEqual(15);
  await strip.locator('[data-asset="a2-119"]').click();
  await expect(ui("studio-triage-position")).toHaveText("117 / 118");
  await page.keyboard.press("Escape");
  await expect(grid).toBeFocused();
  await expect(grid.locator('[data-index="116"]')).toHaveAttribute("data-focused", "true");
  await expect.poll(() => grid.evaluate((el) => el.scrollTop)).toBe(scroll);
  await expect(cell).toHaveAttribute("aria-selected", "true");
  expect(captions.requests).toHaveLength(0);
});
