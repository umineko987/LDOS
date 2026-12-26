import { mockApi } from "./fixtures/api";
import { mockAtlasImages } from "./fixtures/atlas";
import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeTagger } from "./fixtures/tagger";
import { expect, test } from "./fixtures/test";

test("图片检查只显示一张低分辨率图时，排除和撤销都不触及同标签的另一张图", async ({ page }) => {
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
  const checks = ui("dataset-header").locator('[data-nav="inspection"]');
  await expect(checks).toHaveAccessibleName("图片检查");
  await expect(checks).toHaveAttribute("aria-keyshortcuts", "Control+i");
  await expect(checks).toContainText("Ctrl+I");
  await checks.click();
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

test("阶段减少量只打开本阶段的排除明细，恢复不影响其他阶段或来源", async ({ page }) => {
  await page.setViewportSize({ width: 880, height: 420 });
  const datasets = new FakeDatasets();
  const name = "长名称".repeat(30);
  const id = datasets.add({ name, members: 4, trigger_word: "long_trigger_".repeat(8) });
  const members = datasets.datasets.get(id)!.members;
  const exclusions = [
    { stage: "collect", origin: "user" },
    { stage: "tag", origin: "auto" },
    { stage: "tag", origin: "user" },
  ] as const;
  for (const [index, decision] of exclusions.entries()) {
    members[index]!.decisions.push({ ...decision, decision: "exclude", reason: "" });
  }
  await datasets.install(page);
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/inspection", () => {
    const { member_count, stages } = datasets.funnel(id);
    const output_count = stages.at(-1)!.output;
    return { body: {
      member_count, stages, output_count, sizes_known: 0, tags_read: output_count,
      atlas_lens: "content" as const, atlas_status: "unavailable" as const, score_coverage_known: false,
      groups: exclusions.flatMap(({ stage, origin }, index) => {
        const member = members[index]!;
        return member.decisions.length ? [{ stage, kind: origin, count: 1, asset_ids: [member.asset_id] }] : [];
      }),
    } };
  });
  const ui = (key: string) => page.getByTestId(key);
  const services: string[] = [];
  page.on("request", (request) => {
    if (new URL(request.url()).pathname === "/api/v1/ai/services") services.push(request.url());
  });
  await page.goto(`/#/datasets/${id}/collect`);
  const rail = ui("stage-rail");
  const removed = rail.getByRole("button", { name: "查看打标阶段排除的 2 张图片" });
  await expect(removed).toHaveText("−2");
  await page.keyboard.press("Control+b");
  await expect(ui("sidebar")).toHaveCSS("width", "208px");
  await expect(removed).toBeInViewport({ ratio: 1 });
  await expect(rail.locator('[data-stage="export"]')).toBeInViewport({ ratio: 1 });
  await expect(ui("dataset-header").locator('[data-nav="inspection"]')).toBeInViewport({ ratio: 1 });
  await removed.press("Space");

  const groups = ui("inspection-exclusion-groups");
  await expect(groups.getByRole("heading", { name: "打标 · 排除明细" })).toBeVisible();
  await expect(groups.getByRole("button")).toHaveCount(2);
  await expect(ui("inspection-auto")).toHaveAttribute("data-stage", "tag");
  await expect(ui("inspection-user")).toHaveAttribute("data-stage", "tag");
  await expect(ui("inspection-issues")).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`#/datasets/${id}/collect$`));
  await ui("inspection-user").press("Enter");
  const review = ui("inspection-exclusions");
  await expect(review.locator("li")).toHaveCount(1);
  await expect(review.locator("li")).toHaveAttribute("data-asset", "a2-003");
  const restore = review.getByRole("button", { name: `恢复 ${name}-003.png` });
  await expect(restore).toBeInViewport({ ratio: 1 });
  await restore.click();
  await expect(rail.locator('[data-removed="tag"]')).toHaveText("−1");
  await review.getByRole("button", { name: "返回图片检查" }).click();
  await expect(ui("inspection-summary")).toContainText("2 / 4 张");
  await expect(ui("inspection-user")).toHaveAttribute("data-stage", "collect");
  await expect(ui("inspection-auto")).toHaveAttribute("data-stage", "tag");
  await expect(ui("inspection-evidence")).toContainText("已读取尺寸 0 / 2 张，标签 2 / 2 张");
  await expect(ui("inspection-evidence")).toContainText("暂时没有可读的评分缓存");
  await expect(ui("inspection-evidence")).toContainText("暂时无法读取已保存的图谱");
  await expect(ui("ai-diagnostics")).not.toContainText("未发现图片或标注问题");
  await page.keyboard.press("Escape");

  await rail.locator('[data-removed="collect"]').click();
  await expect(groups.getByRole("button")).toHaveCount(1);
  await expect(ui("inspection-user")).toHaveAttribute("data-stage", "collect");
  await ui("ai-diagnostics").getByRole("button", { name: "返回图片检查" }).click();
  await expect(ui("inspection-user")).toBeFocused();
  await expect(groups.getByRole("button")).toHaveCount(2);
  await page.keyboard.press("Control+i");
  await expect(ui("ai-diagnostics")).toBeHidden();
  expect(datasets.decisions).toEqual([{ stage: "tag", decision: "clear", reason: "", asset_ids: ["a2-003"] }]);
  expect(services).toEqual([]);
});

test("连续查看图片检查结果后，网格位置、选择和逐张校对游标都可恢复", async ({ page }) => {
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
