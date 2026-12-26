import type { Page } from "@playwright/test";

import { mockApi } from "./fixtures/api";
import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeExports, fakeDesktopHost, hostCalls } from "./fixtures/exports";
import { FakeGalleryStudio } from "./fixtures/gallery-studio";
import { job, mockJobs, sseBody } from "./fixtures/jobs";
import { FakeLibrary } from "./fixtures/library";
import { expect, test } from "./fixtures/test";

async function setup(page: Page, prepare?: (exports: FakeExports) => void, config?: Record<string, unknown>) {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "角色 A", trigger_word: "alice", members: 6, config });
  await datasets.install(page);
  const exports = new FakeExports(datasets, id);
  prepare?.(exports);
  await exports.install(page);
  return { id, exports, datasets };
}

test.describe("高像素密度下的导出样图", () => {
  test.use({ deviceScaleFactor: 2, viewport: { width: 1920, height: 1080 } });

  test("仅在查看大图时请求完整内容，切换原图时保留版本选择", async ({ page }) => {
    const { id } = await setup(page);
    const originals: string[] = [];
    page.on("request", (request) => {
      const url = new URL(request.url());
      if (url.pathname.endsWith("/content")) originals.push(url.searchParams.get("version") ?? "effective");
    });
    await page.goto(`/#/datasets/${id}/export`);
    const sample = page.getByTestId("export-samples").getByRole("button").first();
    const image = sample.locator("img");
    await expect(image).toHaveAttribute("src", /\/thumbnail\?size=512$/);
    await page.getByTestId("export-original-images").check();
    await expect(image).toHaveAttribute("src", /\/thumbnail\?size=512&version=original$/);
    expect(originals).toEqual([]);
    await sample.click();
    await expect.poll(() => originals).toContain("original");
  });
});

test("kohya 布局：选目录、预览计划、开始导出，完成后在文件管理器中打开", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await fakeDesktopHost(page, { directory: "/home/me/train" });
  const { id, exports } = await setup(page);
  await page.goto(`/#/datasets/${id}/export`);

  // 默认 kohya、10 次、触发词取数据集的；还没选目录，不能预览。
  await expect(page.getByTestId("export-layout").getByRole("button", { name: "kohya" })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByTestId("export-trigger")).toHaveValue("alice");
  await expect(page.getByTestId("export-issue")).toHaveText("先选导出目录。");
  await expect(page.getByTestId("export-preview")).toBeDisabled();
  await expect(page.getByTestId("export-copy-hint")).toContainText("独立副本");
  await expect(page.getByTestId("export-trigger")).toBeInViewport({ ratio: 1 });
  await expect(page.getByTestId("export-draft-count")).toContainText("6 张");
  await expect(page.getByTestId("export-samples").getByRole("button").first()).toBeInViewport({ ratio: 1 });
  await expect(page.getByTestId("export-preflight")).not.toHaveAttribute("open");

  await page.getByTestId("export-pick").click();
  await expect(page.getByTestId("export-target")).toHaveValue("/home/me/train");
  await page.getByTestId("export-file-options").click();
  await page.getByTestId("export-repeats").fill("12");
  await page.getByTestId("export-rename").getByRole("button", { name: "按序号" }).click();
  await expect(page.getByText("将建在 12_alice")).toBeVisible();
  await expect(page.getByTestId("export-destination")).toHaveText("/home/me/train/12_alice");

  // 预览不是必需的，也不会写文件；它列出文件树和标注样例。
  await expect(page.getByTestId("export-start")).toBeEnabled();
  await page.getByTestId("export-history").scrollIntoViewIfNeeded();
  await page.getByTestId("export-preview").click();
  const plan = page.getByTestId("export-plan");
  await expect(plan.getByTestId("export-plan-output")).toHaveText("/home/me/train/12_alice");
  await expect(plan.getByTestId("export-plan-stats")).toContainText("6 张图 · 6 个标注");
  await expect(plan.getByTestId("export-plan-caption")).toHaveText("alice, 1girl, solo");
  for (const section of ["export-plan-tree", "export-samples"]) {
    const filename = plan.getByTestId(section).getByTitle("12_alice/0001.png", { exact: true });
    await expect(filename).toBeVisible();
    await expect(filename).toContainText("0001.png");
  }
  await expect(plan.getByTestId("export-plan-output")).toBeInViewport({ ratio: 1 });
  await expect(plan.getByTestId("export-plan-stats")).toBeInViewport({ ratio: 1 });
  await expect(plan.getByTestId("export-plan-caption")).toBeInViewport({ ratio: 1 });
  await expect(page.getByTestId("export-preflight")).toBeVisible();
  expect(exports.requests.at(-1)).toMatchObject({
    dry_run: true,
    target_path: "/home/me/train",
    layout: "kohya",
    repeats: 12,
    trigger_word: "alice",
    rename: "sequential",
    include_captions: true,
    caption_mode: "separate_files",
    include_metadata_jsonl: false,
  });

  // 改了选项计划就过期，但仍然可以直接开始。
  await page.getByTestId("export-repeats").fill("13");
  await expect(plan).toHaveAttribute("data-stale", "true");
  await expect(page.getByTestId("export-start")).toBeEnabled();
  await page.getByTestId("export-repeats").fill("12");
  await expect(plan).not.toHaveAttribute("data-stale", "true");

  const current = page.getByTestId("export-current");
  const rail = page.getByTestId("stage-rail").locator('[data-stage="export"]');
  await expect(rail).toHaveAttribute("data-status", "idle");
  await page.getByTestId("export-start").click();
  await expect(current).toHaveAttribute("data-status", "running");
  await expect(rail).toHaveAttribute("data-status", "running");
  expect(exports.requests.at(-1)).toMatchObject({ dry_run: false, repeats: 12 });

  // 没有 SSE、漏斗张数不变，轮询结束后轨道也要和回执一致。
  await expect(current.getByTestId("export-progress-count")).toHaveText("4 / 6", { timeout: 10_000 });
  await expect(current.getByTestId("export-progress-count")).toBeInViewport({ ratio: 1 });
  await expect(current).toHaveAttribute("data-status", "succeeded", { timeout: 10_000 });
  await expect(current.getByTestId("export-status")).toHaveText("完成");
  await expect(rail).toHaveAttribute("data-status", "done");
  await expect(rail.locator("[data-count]")).toHaveText("6");
  await expect(current.getByTestId("export-reveal")).toBeInViewport({ ratio: 1 });
  await expect(current.getByTestId("export-result-stats")).toContainText("6 个 .txt 文件");
  await expect(page.getByTestId("export-plan-empty")).toHaveCount(0);
  await page.getByTestId("export-preflight-toggle").press("Enter");
  await expect(page.getByTestId("preflight-surviving")).toBeVisible();
  await expect(page.getByTestId("export")).not.toContainText("待导出");

  await current.getByTestId("export-reveal").click();
  await expect.poll(() => hostCalls(page)).toContainEqual({ command: "Host.RevealInFileManager", args: ["/home/me/train/12_alice"] });
  await current.getByTestId("export-another").click();
  await expect(page.getByTestId("export-target")).toBeFocused();
  await expect(page.getByTestId("export-history").getByTestId("export-output")).toHaveText("/home/me/train/12_alice");
  await page.getByTestId("export-target").fill("/home/me/next");
  await page.getByTestId("export-repeats").fill("14");
  await page.getByTestId("export-preview").click();
  await expect(plan.getByTestId("export-plan-output")).toHaveText("/home/me/next/14_alice");
  await expect(page.getByTestId("export-start")).toBeEnabled();
});

test("窄窗口英文舒适模式：直接补触发词或选平铺，键盘预览不写盘", async ({ page }) => {
  await page.setViewportSize({ width: 880, height: 720 });
  await page.addInitScript(() => {
    localStorage.setItem("ldos.locale", "en");
    localStorage.setItem("ldos.motion", "on");
    localStorage.setItem("ldos.density", "comfortable");
  });
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Pictures", trigger_word: "", members: 2 });
  await datasets.install(page);
  const exports = new FakeExports(datasets, id);
  await exports.install(page);
  await page.goto(`/#/datasets/${id}/export`);
  const trigger = page.getByTestId("export-trigger");
  const preview = page.getByTestId("export-preview");
  const target = `/data/${"export-".repeat(15)}`;
  await page.getByTestId("export-target").fill(target);
  await expect(trigger).toBeInViewport({ ratio: 1 });
  await expect(trigger).toHaveAccessibleDescription(/trigger word.*Flat/);
  await expect(preview).toBeDisabled();
  await expect(page.getByTestId("export-start")).toBeDisabled();
  await trigger.fill("alice");
  await expect(page.getByTestId("export-destination")).toHaveText(`${target}/10_alice`);
  await expect(preview).toBeEnabled();
  await trigger.clear();
  await page.getByTestId("export-layout").getByRole("button", { name: "Flat" }).press("Space");
  await expect(page.getByTestId("export-issue")).toHaveCount(0);
  await expect(preview).toBeInViewport({ ratio: 1 });
  await page.getByTestId("export-target").press("Enter");
  await expect(page.getByTestId("export-plan-output")).toHaveText(`${target}/Pictures`);
  await expect(page.getByTestId("export-plan-output")).toBeInViewport({ ratio: 1 });
  await expect(page.getByTestId("export-start")).toBeInViewport({ ratio: 1 });
  expect(exports.requests).toEqual([expect.objectContaining({ dry_run: true, layout: "flat" })]);
});

test("直接导出遇到同名成品时显示冲突并引到文件夹名，重新预览核实目标", async ({ page }) => {
  const { id, exports } = await setup(page, (fake) => fake.existing.add("10_alice"));
  await page.goto(`/#/datasets/${id}/export`);
  await page.getByTestId("export-target").fill("/output");
  await expect(page.getByTestId("export-preflight")).not.toHaveAttribute("data-status", "loading");
  const start = page.getByTestId("export-start");
  await start.click();
  await expect(page.getByTestId("export-plan-exists")).toContainText("10_alice");
  await expect(start).toBeDisabled();
  await page.getByTestId("export-edit-folder").press("Enter");
  const folder = page.getByTestId("export-folder");
  await expect(folder).toBeFocused();
  await folder.fill("new_name");
  await expect(page.getByTestId("export-plan-stale")).toBeVisible();
  await expect(page.getByTestId("export-destination")).toHaveText("/output/10_new_name");
  await expect(page.getByTestId("export-plan-output")).toHaveText("/output/10_alice");
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-plan-output")).toHaveText("/output/10_new_name");
  await expect(page.getByTestId("export-plan-exists")).toHaveCount(0);
  await expect(start).toBeEnabled();
  expect(exports.requests.map(({ dry_run }) => dry_run)).toEqual([false, true, true]);
  expect(exports.records).toHaveLength(0);
});

test("导出页保存训练目标会更新推荐格式，保留手工选择和已有黑名单", async ({ page }) => {
  const { id } = await setup(page, undefined, { tag_blacklist: ["text"] });
  await page.goto(`/#/datasets/${id}/export`);
  const mode = page.getByTestId("export-caption-mode");
  const changeTarget = async (name: string) => {
    await page.getByTestId("dataset-brief").click();
    await page.getByTestId("brief-annotation-target").getByRole("button", { name, exact: true }).click();
    await page.getByTestId("brief-save").click();
    await expect(page.getByTestId("training-brief-dialog")).toHaveCount(0);
    await expect(page.getByTestId("dataset-brief")).toContainText(name);
  };
  await expect(mode).toHaveValue("separate_files");
  await changeTarget("自然语言");
  await expect(mode).toHaveValue("nl_txt");
  await mode.selectOption("hybrid_txt");
  await changeTarget("Booru 标签");
  await expect(mode).toHaveValue("hybrid_txt");
  await expect(page.getByTestId("export-blacklist")).toHaveValue("text");
});

test("独立文件预览展示实际描述路径、换行与字节数，读取失败和缺失均不可开始", async ({ page }) => {
  const { id, exports } = await setup(page);
  const sample = "A girl, smiling.\nAt sunset.";
  await page.route((url) => url.pathname.endsWith(`/${id}/exports`), async (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    const plan = exports.plan(route.request().postDataJSON());
    plan.items[0]!.prose_output_relative_path = "alice.caption";
    plan.items[0]!.prose_preview = sample;
    plan.prose_count = 1;
    plan.prose_bytes = sample.length;
    plan.metadata_bytes = 768;
    await route.fulfill({ json: { dry_run: true, job: null, plan: {
      ...plan, blockers: [{ code: "prose_unreadable", count: 1, ids: ["b"] }, { code: "missing_prose", count: 2, ids: ["c", "d"] }],
    } } });
  });
  await page.goto(`/#/datasets/${id}/export`);
  await page.getByTestId("export-target").fill("/output");
  await page.getByTestId("export-caption-options").click();
  await page.getByTestId("export-metadata").click();
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-plan-tree")).toContainText("alice.caption");
  await expect(page.getByTestId("export-plan-prose-stats")).toContainText("1 个 .caption");
  await expect(page.getByTestId("export-plan")).toContainText("metadata.jsonl · 768");
  expect(await page.getByTestId("export-plan-prose").textContent()).toBe(sample);
  await expect(page.getByTestId("export-plan-blocker")).toHaveText([/1 张图片的描述无法读取/, /2 张图片缺少描述/]);
  await expect(page.getByTestId("export-start")).toBeDisabled();
});
test("双轨默认分文件，混合细项按需显示，改格式后旧预览过期，仅图片不带清单", async ({ page }) => {
  const { id, exports } = await setup(page);
  await page.goto(`/#/datasets/${id}/export`);
  const mode = page.getByTestId("export-caption-mode");
  await expect(mode).toHaveValue("separate_files");
  await expect(page.getByTestId("export-blacklist")).toBeHidden();
  await expect(page.getByTestId("export-metadata")).toBeHidden();
  await page.getByTestId("export-target").fill("/output");
  await mode.selectOption("hybrid_txt");
  await page.getByTestId("export-caption-options").click();
  await page.getByTestId("export-hybrid-separator").selectOption("period");
  await page.getByTestId("export-hybrid-order").selectOption("nl_first");
  await page.getByTestId("export-hybrid-tags").selectOption("anchors_only");
  await page.getByTestId("export-prose-trigger").selectOption("suffix");
  await page.getByTestId("export-metadata").click();
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-plan-tree")).toContainText("metadata.jsonl");
  expect(exports.requests.at(-1)).toMatchObject({
    dry_run: true, caption_mode: "hybrid_txt", hybrid_separator: "period", hybrid_order: "nl_first",
    hybrid_tags: "anchors_only", include_metadata_jsonl: true, nl_trigger_placement: "suffix",
  });
  await mode.selectOption("tags_txt");
  await expect(page.getByTestId("export-hybrid-order")).toHaveCount(0);
  await expect(page.getByTestId("export-plan")).toHaveAttribute("data-stale", "true");
  await mode.selectOption("images");
  await expect(page.getByTestId("export-caption-options")).toHaveCount(0);
  await page.getByTestId("export-start").click();
  await expect.poll(() => exports.requests.at(-1)).toMatchObject({ dry_run: false, include_captions: false, include_metadata_jsonl: false });
});

test("自然语言目标使用独立长度预算，缺失策略默认阻止导出，可改用标签", async ({ page }) => {
  const { id, exports } = await setup(page, undefined, { brief: { annotationTarget: "prose" } });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/captions", (request) => {
    const isProse = new URL(request.url()).searchParams.get("track") === "prose";
    return { body: {
      dataset_id: id, trigger_word: "alice", etag: isProse ? "prose-1" : "tags-1",
      items: ["a", "b"].map((asset_id, index) => ({
        asset_id, name: asset_id + ".png", state: "normal" as const, version: "1", overlay: false,
        tags: [], text: isProse && !index ? "word ".repeat(257) : "",
      })),
    } };
  });
  await page.goto(`/#/datasets/${id}/export`);
  await expect(page.getByTestId("export-caption-mode")).toHaveValue("nl_txt");
  await page.getByTestId("export-preflight-toggle").click();
  await expect(page.getByTestId("preflight-prose")).toContainText("256");
  await expect(page.getByTestId("preflight-prose-tokens")).toContainText("257");
  await expect(page.getByTestId("preflight-prose-empty")).toContainText("1 张");
  await page.getByTestId("export-target").fill("/output");
  await page.getByTestId("export-caption-options").click();
  const missing = page.getByTestId("export-missing-prose");
  await expect(missing).toHaveValue("block");
  await expect(page.getByTestId("export-blacklist")).toHaveCount(0);
  await missing.selectOption("fallback_tags");
  await expect(page.getByTestId("export-blacklist")).toBeVisible();
  await page.getByTestId("export-prose-trigger").selectOption("prefix");
  await page.getByTestId("export-preview").click();
  await expect.poll(() => exports.requests.at(-1)).toMatchObject({
    dry_run: true, caption_mode: "nl_txt", missing_prose: "fallback_tags", nl_trigger_placement: "prefix",
  });
});

test("缺失描述从阻止项直接定位处理方式，重新预览才能确认阻止项已解除", async ({ page }) => {
  const { id, exports } = await setup(page, undefined, { brief: { annotationTarget: "prose" } });
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/exports", (request) => {
    const plan = exports.plan(request.postDataJSON());
    if (plan.options.missing_prose === "block") plan.blockers = [{ code: "missing_prose", count: 1, ids: ["a"] }];
    return { body: { dry_run: true, plan, job: null } };
  });
  await page.goto(`/#/datasets/${id}/export`);
  await expect(page.getByTestId("export-caption-mode")).toHaveValue("nl_txt");
  await page.getByTestId("export-target").fill("/output");
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-start")).toBeDisabled();
  await page.getByTestId("export-edit-missing").click();
  const policy = page.getByTestId("export-missing-prose");
  await expect(policy).toBeFocused();
  await policy.selectOption("fallback_tags");
  await expect(page.getByTestId("export-plan")).toHaveAttribute("data-stale", "true");
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-plan")).not.toHaveAttribute("data-stale", "true");
  await expect(page.getByTestId("export-plan-blocker")).toHaveCount(0);
  await expect(page.getByTestId("export-start")).toBeEnabled();
});

test("从采集直接去导出，不跑中间阶段也不预览", async ({ page }) => {
  const { id, exports } = await setup(page);
  await page.goto(`/#/datasets/${id}/collect`);
  await page.getByTestId("dataset-export-direct").click();
  await expect(page.getByTestId("stage-rail").locator('[data-stage="clean"]')).toHaveAttribute("data-status", "idle");
  await page.getByTestId("export-target").fill("/home/me/train");
  await page.getByTestId("export-start").click();
  await expect(page.getByTestId("export-current")).toBeVisible();
  expect(exports.requests).toEqual([expect.objectContaining({ dry_run: false, target_path: "/home/me/train" })]);
});

test("直接导出发现自动排除图重新纳入时只打开预览，清单变化后必须再次确认", async ({ page }) => {
  const { id, exports } = await setup(page);
  const [first, second, third] = exports.plan({ target_path: "/out" }).items;
  exports.reintroduced = [
    { ...first!, stages: ["clean"] },
    { ...second!, stages: ["clean", "dedup"] },
  ];
  await page.goto(`/#/datasets/${id}/export`);
  await page.getByTestId("export-target").fill("/out");
  await expect(page.getByTestId("export-preflight")).not.toHaveAttribute("data-status", "loading");
  const start = page.getByTestId("export-start");
  const review = page.getByTestId("export-reintroduced");
  const approve = review.getByRole("checkbox");
  await start.click();
  await expect(review).toContainText("2 张曾被自动排除");
  await expect(review.locator("li")).toHaveCount(2);
  await expect(review).toContainText(first!.name);
  await expect(review).toContainText(second!.source_relative_path);
  await expect(review).toContainText("清洗 · 去重");
  await expect(start).toBeDisabled();
  expect(exports.requests.map(({ dry_run }) => dry_run)).toEqual([false, true]);
  expect(exports.requests[0]?.preview_token).toBeUndefined();
  expect(exports.records).toHaveLength(0);

  await approve.click();
  await expect(start).toBeEnabled();
  // 后端变化未推送，数量不变，但实际重新纳入的图片已经不同。
  exports.reintroduced[0] = { ...third!, stages: ["dedup"] };
  await start.click();
  await expect(review).toContainText(third!.name);
  await expect(review).not.toContainText(first!.name);
  await expect(approve).not.toBeChecked();
  await expect(start).toBeDisabled();
  expect(exports.records).toHaveLength(0);
  expect(exports.requests.map(({ dry_run }) => dry_run)).toEqual([false, true, false, true]);
  expect(exports.requests[2]?.preview_token).toBeTruthy();
  await approve.click();
  await start.click();
  await expect(page.getByTestId("export-current")).toBeVisible();
  expect(exports.requests.at(-1)?.preview_token).not.toBe(exports.requests[2]?.preview_token);
  expect(exports.records).toHaveLength(1);
});

test("预览中的重新纳入确认不跨选项、预览和图片版本复用", async ({ page }) => {
  const { id, exports } = await setup(page);
  exports.reintroduced = [{ ...exports.plan({ target_path: "/out" }).items[0]!, stages: ["clean"] }];
  const changed = Promise.withResolvers<void>();
  await page.route((url) => url.pathname === "/api/v1/events", async (route) => {
    await changed.promise;
    await route.fulfill({ contentType: "text/event-stream", body: sseBody([
      { event: "dataset.updated", id: "e-1", data: { dataset_id: id, reason: "image_adopt" } },
    ]) });
  }, { times: 1 });
  await page.goto(`/#/datasets/${id}/export`);
  await page.getByTestId("export-target").fill("/out");
  await expect(page.getByTestId("export-preflight")).not.toHaveAttribute("data-status", "loading");
  const start = page.getByTestId("export-start");
  const preview = page.getByTestId("export-preview");
  const approve = page.getByTestId("export-approve-reintroduced");
  const original = page.getByTestId("export-original-images");
  await preview.click();
  await expect(approve).not.toBeChecked();
  await expect(start).toBeDisabled();
  await approve.click();
  await expect(start).toBeEnabled();
  await original.click();
  await expect(approve).toBeDisabled();
  await expect(approve).not.toBeChecked();
  await original.click();
  await expect(approve).not.toBeChecked();
  await expect(start).toBeDisabled();
  await approve.click();
  await preview.click();
  await expect(approve).not.toBeChecked();
  await approve.click();
  await expect(start).toBeEnabled();
  changed.resolve();
  await expect(page.getByTestId("export-plan")).toHaveAttribute("data-stale", "true");
  await expect(approve).not.toBeChecked();
  await start.click();
  await expect(approve).toBeEnabled();
  await expect(approve).not.toBeChecked();
  await expect(start).toBeDisabled();
  expect(exports.records).toHaveLength(0);
  expect(exports.requests.map(({ dry_run }) => dry_run)).toEqual([true, true, false, true]);
  expect(exports.requests[2]?.preview_token).toBeUndefined();
});

test("重新纳入清单可核对文件树样例以外的图片", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "多页", trigger_word: "alice", members: 101 });
  await datasets.install(page);
  const exports = new FakeExports(datasets, id);
  exports.reintroduced = datasets.datasets.get(id)!.members.map(({ asset_id, name, relative_path }) => ({
    asset_id, name, source_relative_path: relative_path, stages: ["dedup"],
  }));
  await exports.install(page);
  await page.goto(`/#/datasets/${id}/export`);
  await page.getByTestId("export-target").fill("/out");
  await page.getByTestId("export-preview").click();
  const review = page.getByTestId("export-reintroduced");
  await expect(review).toContainText("101 张曾被自动排除");
  const next = review.getByRole("button", { name: "下一页" });
  await next.click();
  await next.click();
  await expect(review).toContainText("多页-101.png");
  await expect(page.getByTestId("export-plan-tree")).not.toContainText("多页-101.png");
  await expect(next).toBeDisabled();
  await expect(page.getByTestId("export-start")).toBeDisabled();
  exports.reintroduced = exports.reintroduced.slice(0, 1);
  await page.getByTestId("export-preview").click();
  await expect(review.locator("li")).toHaveCount(1);
  await expect(review.locator("li")).toContainText("多页-001.png");
  await expect(next).toHaveCount(0);
});

for (const { title, history, draft } of [
  { title: "无历史时清空", history: [], draft: "" },
  { title: "恢复进入页面时的历史默认值", history: ["old", "previous"], draft: "" },
  { title: "保留导出页手动输入", history: ["old"], draft: "local-only" },
]) {
  test(`撤销首次工作室黑名单后${title}`, async ({ page }) => {
    const { id, exports, datasets } = await setup(page, (fake) => {
      if (history.length) fake.add({ body: { target_path: "/out", tag_blacklist: history }, status: "succeeded" });
    }, { tag_blacklist: ["watermark"] });
    const reset = Promise.withResolvers<void>();
    await page.route((url) => url.pathname === "/api/v1/events", async (route) => {
      await reset.promise;
      await route.fulfill({ contentType: "text/event-stream", body: sseBody([
        { event: "dataset.updated", id: "e-1", data: { dataset_id: id, reason: "updated" } },
      ]) });
    }, { times: 1 });
    await page.goto(`/#/datasets/${id}/export`);
    await page.getByTestId("export-caption-options").click();
    const field = page.getByTestId("export-blacklist");
    await expect(field).toHaveValue("watermark");
    if (!history.length) await page.getByTestId("export-target").fill("/out");
    if (draft) await field.fill(draft);
    const dataset = datasets.datasets.get(id)!;
    delete dataset.config.tag_blacklist;
    dataset.trigger_word = "refreshed";
    reset.resolve();
    await expect(page.getByTestId("dataset-trigger")).toHaveText("refreshed");
    await expect(field).toHaveValue(draft || history.join(", "));
    await page.getByTestId("export-preview").click();
    await expect.poll(() => exports.requests.at(-1)?.tag_blacklist).toEqual(draft ? [draft] : history);
  });
}

test("黑名单默认取标签工作室存的，手动改过以后照用户的", async ({ page }) => {
  const { id, exports } = await setup(page, undefined, { tag_blacklist: ["watermark", "text"] });
  await page.goto(`/#/datasets/${id}/export`);

  await page.getByTestId("export-caption-options").click();
  const blacklist = page.getByTestId("export-blacklist");
  await expect(blacklist).toHaveValue("watermark, text");
  await page.getByTestId("export-target").fill("/home/me/train");
  await page.getByTestId("export-preview").click();
  await expect(page.getByTestId("export-plan")).toBeVisible();
  expect(exports.requests.at(-1)).toMatchObject({ dry_run: true, tag_blacklist: ["watermark", "text"] });

  await blacklist.fill("watermark");
  await page.getByTestId("export-preview").click();
  await expect.poll(() => exports.requests.at(-1)?.tag_blacklist).toEqual(["watermark"]);
});

test("浏览器模式：手填目录，没有选目录和在文件管理器中打开；中断的导出可以续传", async ({ page }) => {
  const { id, exports } = await setup(page, (fake) =>
    fake.add({
      body: { target_path: "/data/out", layout: "flat", include_captions: false },
      status: "interrupted",
      resumable: true,
      error_code: "export_interrupted",
      staged_items: 2,
    }),
  );
  await page.goto(`/#/datasets/${id}/export`);

  // 中断的导出钉在上面，可以续传。
  const current = page.getByTestId("export-current");
  await expect(current).toHaveAttribute("data-status", "interrupted");
  await expect(current.getByTestId("export-error")).toHaveText("后端重启，导出中断了。");
  await expect(current.getByTestId("export-progress-count")).toHaveText("2 / 6");

  // 上次的选项沿用：平铺、不带标注、同一个目录。
  await expect(page.getByTestId("export-layout").getByRole("button", { name: "平铺" })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByTestId("export-target")).toHaveValue("/data/out");
  await expect(page.getByTestId("export-repeats")).toHaveCount(0);
  await expect(page.getByTestId("export-pick")).toHaveCount(0);

  // 相对路径不行。
  await page.getByTestId("export-target").fill("out");
  await expect(page.getByTestId("export-issue")).toHaveText("目录要写完整路径。");
  await expect(page.getByTestId("export-preview")).toBeDisabled();

  await current.getByTestId("export-resume").click();
  await expect(current).toHaveAttribute("data-status", "succeeded", { timeout: 10_000 });
  expect(exports.records[0]?.status).toBe("succeeded");
  await expect(current.getByTestId("export-result-stats")).toContainText("仅图片");
  await expect(current.getByTestId("export-result-stats")).not.toContainText(".txt");
  // 浏览器里打不开文件管理器，不显示这个按钮。
  await expect(current.getByTestId("export-reveal")).toHaveCount(0);
});

test("D02 同路由切换只用 B 的历史默认值，忽略 A 的迟到预览", async ({ page }) => {
  const datasets = new FakeDatasets();
  const a = datasets.add({ name: "角色 A", trigger_word: "alice", members: 2 });
  const b = datasets.add({ name: "角色 B", trigger_word: "bob", members: 2 });
  const first = new FakeExports(datasets, a);
  const second = new FakeExports(datasets, b);
  const last = second.add({ body: { target_path: "/output/b", trigger_word: "b_previous" }, status: "succeeded" });
  await datasets.install(page);
  await mockJobs(page, [job({ id: last.job_id, kind: "dataset.export", title: "B 导出", ref: { dataset_id: b } })]);
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/exports", (request) => ({
    body: { items: new URL(request.url()).pathname.includes(`/${b}/`) ? [last] : [] },
  }));
  const pending = Promise.withResolvers<void>();
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/exports", async (request) => {
    const body = request.postDataJSON();
    if (new URL(request.url()).pathname.includes(`/${a}/`)) {
      first.requests.push(body);
      await pending.promise;
      return { body: { dry_run: true, plan: first.plan(body), job: null } };
    }
    second.requests.push(body);
    return { status: 202, body: { dry_run: false, plan: null, job: second.add({ body, status: "running" }) } };
  });
  await page.goto(`/#/datasets/${a}/export`);
  await expect(page.getByTestId("export-trigger")).toHaveValue("alice");
  await page.getByTestId("export-target").fill("/output/a-draft");
  await page.getByTestId("export-file-options").click();
  await page.getByTestId("export-trigger").fill("a_draft");
  await page.getByTestId("export-preview").click();
  await expect.poll(() => first.requests.length).toBe(1);

  // Open B from the task drawer without unloading the export route.
  await page.keyboard.press("Control+j");
  await page.getByTestId("activity-drawer").getByTestId("job-open").click();
  await expect(page).toHaveURL(new RegExp(`#/datasets/${b}/export$`));
  await expect(page.getByTestId("export-target")).toHaveValue("/output/b");
  await expect(page.getByTestId("export-trigger")).toHaveValue("bob");
  const received = page.waitForResponse((response) => response.request().method() === "POST" && response.url().includes(`/${a}/exports`));
  pending.resolve();
  await (await received).finished();
  await expect(page.getByTestId("export-plan")).toHaveCount(0);
  await page.getByTestId("export-start").click();
  await expect(page.getByTestId("export-current")).toBeVisible();
  expect(second.requests).toEqual([expect.objectContaining({ dry_run: false, target_path: "/output/b", trigger_word: "bob" })]);
});

test("D03 同名成品分别指向自己的目录，历史记录缺少定位时不跳", async ({ page }) => {
  const { id } = await setup(page, (fake) => {
    fake.add({ body: { target_path: "/one" }, status: "succeeded", gallery_location: { source_id: "source-1", directory_id: "root-1" } });
    fake.add({ body: { target_path: "/two" }, status: "succeeded", gallery_location: { source_id: "source-2", directory_id: "root-2" } });
    fake.add({ body: { target_path: "/parent" }, status: "succeeded", gallery_location: { source_id: "parent", directory_id: "actual-child" } });
    fake.add({ body: { target_path: "/legacy" }, status: "succeeded" });
  });
  await page.goto(`/#/datasets/${id}/export`);
  const links = page.getByTestId("export-review-copy");
  await expect(links).toHaveCount(3);
  expect(await links.evaluateAll((items) => items.map((item) => item.getAttribute("href")))).toEqual([
    "#/library/parent/review?directory=actual-child&export=exp3",
    "#/library/source-2/review?directory=root-2&export=exp2",
    "#/library/source-1/review?directory=root-1&export=exp1",
  ]);
});

test("回到进行中的导出：完成后保留输入和检查位置，审查前重新核实副本目录", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const library = new FakeLibrary();
  const source = library.addSource({ name: "训练集", rootPath: "/out", tree: { "10_alice": 6, "old/10_alice": 1, old: 0 } });
  await library.install(page);
  await new FakeGalleryStudio(library).install(page);
  const { id, exports } = await setup(page, (fake) => {
    fake.step = 0;
    for (let i = 0; i < 8; i++) fake.add({ body: { target_path: `/history/${i}` }, status: "succeeded" });
    fake.add({ body: { target_path: "/out" }, status: "running" });
  });
  const record = exports.records[0]!;
  await mockApi(page, "get", "/api/v1/exports/{export_id}", () => ({ body: record }));
  await page.goto(`/#/datasets/${id}/export`);
  const current = page.getByTestId("export-current");
  await expect(current).toHaveAttribute("data-status", "running");
  const last = page.getByTestId("export-record").last();
  await last.scrollIntoViewIfNeeded();
  const target = page.getByTestId("export-target");
  await expect(target).toHaveValue("/out");
  await page.getByTestId("export-caption-mode").selectOption("images");
  await target.fill("/out/next");
  record.gallery_location = { source_id: source.sourceId, directory_id: source.directories["10_alice"]! };
  exports.step = 6;
  await expect(current).toHaveAttribute("data-status", "succeeded", { timeout: 10_000 });
  await expect(current.getByTestId("export-output")).toHaveText("/out/10_alice");
  await expect(current.getByTestId("export-result-stats")).toContainText("6 张图");
  await expect(current.getByTestId("export-result-stats")).toContainText(/\.txt · 144\s*B/);
  await expect(current.getByTestId("export-result-stats")).not.toContainText("6 个 .txt");
  await expect(current.getByTestId("export-result-stats")).not.toContainText("仅图片");
  await expect(current.getByTestId("export-review-copy")).toBeInViewport({ ratio: 1 });
  await expect(last).toBeInViewport();
  await expect(target).toHaveValue("/out/next");
  await expect(target).toBeFocused();

  await current.getByTestId("export-review-copy").click();
  const scope = page.getByTestId("studio-gallery-edit-scope");
  await expect(scope).toHaveText("正在直接编辑导出副本");
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "6");

  // 同一来源同名文件夹，地址中的导出 ID 不能证明它也是副本。
  const verified = page.waitForResponse((res) => res.url().endsWith(`/exports/${record.export_id}`));
  await page.goto(`/#/library/${source.sourceId}/review?directory=${source.directories["old/10_alice"]}&export=${record.export_id}`);
  await (await verified).finished();
  await expect(page.getByTestId("studio-count")).toHaveAttribute("data-count", "1");
  await expect(scope).toHaveText("正在直接编辑当前来源文件");
});

test("D04 看过体检后，采集 X 排除和恢复都实际发送请求", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "成员缓存", trigger_word: "test", members: 2 });
  await datasets.install(page);
  await new FakeExports(datasets, id).install(page);
  await page.goto(`/#/datasets/${id}/export`);
  await expect(page.getByTestId("export-preflight")).toBeVisible();
  await expect(page.getByTestId("export-preflight")).not.toHaveAttribute("data-status", "loading");
  await page.evaluate((value) => { location.hash = `/datasets/${value}/collect`; }, id);
  const image = page.getByTestId("virtual-grid").locator('[data-index="0"]');
  await image.click();
  await page.keyboard.press("x");
  await expect(image.locator("[data-stamp]")).toHaveText("已排除");
  await page.keyboard.press("x");
  await expect.poll(() => datasets.decisions.map(({ decision }) => decision)).toEqual(["exclude", "clear"]);
  await expect(image.locator("[data-stamp]")).toHaveCount(0);
});

test("D05 成员与标注变化后旧预览过期，仍可直接按当前成员导出", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "变化", trigger_word: "test", members: 2 });
  const dataset = datasets.datasets.get(id)!;
  const assetId = dataset.members[0]!.asset_id;
  await datasets.install(page);
  const fake = new FakeExports(datasets, id);
  await fake.install(page);
  const captions = new FakeCaptions(datasets);
  captions.set(assetId, "test, before");
  await captions.install(page);
  const changes = [
    { event: "captions.updated", id: "e-1", data: { dataset_id: id, batch_id: "edit", reason: "edit", changed: 1 } },
    { event: "dataset.updated", id: "e-2", data: { dataset_id: id, reason: "roots" } },
    { event: "dataset.updated", id: "e-3", data: { dataset_id: id, reason: "decisions" } },
  ];
  const gates = changes.map(() => Promise.withResolvers<void>());
  let connections = 0;
  await page.route((url) => url.pathname === "/api/v1/events", async (route) => {
    const connection = connections++;
    const event = changes[connection];
    if (event) await gates[connection]!.promise;
    await route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: sseBody(event ? [event] : []) });
  });
  await page.goto(`/#/datasets/${id}/export`);
  await page.getByTestId("export-target").fill("/output");
  const plan = page.getByTestId("export-plan");
  const preview = page.getByTestId("export-preview");
  await expect(page.getByTestId("export-preflight")).not.toHaveAttribute("data-status", "loading");
  await preview.click();
  await expect(plan.getByTestId("export-plan-stats")).toContainText("2 张图");
  await expect(plan).not.toHaveAttribute("data-stale", "true");
  const captionReload = page.waitForResponse((response) => response.url().endsWith(`/${id}/captions`));
  captions.set(assetId, "test, after");
  gates[0]!.resolve();
  await (await captionReload).finished();
  await expect(plan).toHaveAttribute("data-stale", "true");
  await preview.click();
  await expect(plan).not.toHaveAttribute("data-stale", "true");
  datasets.attachFolder(id, "/input/new", 1);
  gates[1]!.resolve();
  await expect(page.locator('[data-stage="export"] [data-count]')).toHaveText("3");
  await expect(plan).toHaveAttribute("data-stale", "true");
  await preview.click();
  await expect(plan.getByTestId("export-plan-stats")).toContainText("3 张图");
  dataset.members[0]!.decisions.push({ stage: "collect", decision: "exclude", reason: "", origin: "user" });
  gates[2]!.resolve();
  await expect(page.locator('[data-stage="export"] [data-count]')).toHaveText("2");
  await expect(plan).toHaveAttribute("data-stale", "true");
  await page.getByTestId("export-start").click();
  await expect(page.getByTestId("export-current")).toBeVisible();
  expect(fake.requests.map(({ dry_run }) => dry_run)).toEqual([true, true, true, false]);
  expect(fake.records[0]?.total_items).toBe(2);
});

test("单画师补采保留绑定的主角色词与站点，排除作者仍不超过两个标签", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({
    name: "角色 A", kind: "character", trigger_word: "sks", members: 4,
    config: { brief: { targetEntities: [{ kind: "character", canonicalTag: "alice hero", displayName: "Alice" }] } },
  });
  await datasets.install(page);
  await new FakeExports(datasets, id).install(page);
  const captions = new FakeCaptions(datasets);
  const items = datasets.datasets.get(id)!.members.map(({ asset_id }) => {
    captions.set(asset_id, "sks, 1girl, solo");
    return {
      asset_id, author: "artist a", artists: [], characters: [], copyrights: [], meta_tags: [], tags: [],
      published_confidence: "unknown", published_source: "", quality: "", rating: "", site: "danbooru", source_id: asset_id,
    };
  });
  await captions.install(page);
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/provenance", {
    dataset_id: id, items, by_asset: Object.fromEntries(items.map((item) => [item.asset_id, item])),
    summary: {
      authors: { "artist a": 4 }, calibrated_count: 0, coverage_ratio: 1, date_coverage_ratio: 0, dated_members: 0,
      quality_counts: {}, rating_counts: {}, sites: { danbooru: 4 }, top_authors: [], total_members: 4, with_provenance: 4,
    },
  });
  await page.goto(`/#/datasets/${id}/export`);
  await page.getByTestId("export-preflight-toggle").click();
  const link = page.locator('[data-risk-code="character_single_artist_dominance"]').getByRole("link");
  await expect(link).toHaveAttribute("href", /collect\/online\?q=alice_hero\+-artist_a&kind=character&site=danbooru$/);
});
test("导出前体检雷达：分辨率/CLIP 75-Token/脏标签一键加黑名单/推荐 repeats", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "雷达测试", kind: "character", trigger_word: "alice", members: 6 });
  const ds = datasets.datasets.get(id)!;
  ds.members[0] = { ...ds.members[0]!, width: 512, height: 512 };
  await datasets.install(page);
  const exports = new FakeExports(datasets, id);
  await exports.install(page);
  const captions = new FakeCaptions(datasets);
  const longTags = Array.from({ length: 42 }, (_, index) => `detail_tag_${index}`).join(", ");
  captions.set(ds.members[0]!.asset_id, `alice, ${longTags}`);
  captions.set(ds.members[1]!.asset_id, "1girl, watermark, patreon_username");
  for (let index = 2; index < ds.members.length; index += 1) {
    captions.set(ds.members[index]!.asset_id, "alice, 1girl, solo");
  }
  await captions.install(page);

  await page.goto(`/#/datasets/${id}/export`);
  const preflight = page.getByTestId("export-preflight");
  await expect(preflight).toHaveAttribute("data-status", "warning");
  await expect(preflight.getByTestId("preflight-lowres")).toBeHidden();
  await preflight.getByTestId("export-preflight-toggle").click();
  await expect(preflight.getByTestId("preflight-lowres")).toBeVisible();
  await expect(preflight.getByTestId("preflight-captions-tokens")).toBeVisible();
  await expect(preflight.getByTestId("preflight-dirty-tags")).toContainText("watermark");
  await expect(preflight.getByTestId("preflight-backfill-link").first())
    .toHaveAttribute("href", /collect\/online\?q=alice\+full_body&kind=character&site=danbooru$/);

  // 取消「触发词放在标注最前」后，第 2 张缺少触发词会被检测出来。
  await page.getByTestId("export-caption-options").click();
  await page.getByTestId("export-pin-trigger").click();
  await expect(preflight.getByTestId("preflight-captions-missing-trigger")).toBeVisible();

  // 一键把脏标签加进黑名单。
  await preflight.getByTestId("preflight-add-dirty").click();
  await expect(page.getByTestId("export-blacklist")).toHaveValue("patreon_username, watermark");
  await expect(preflight.getByTestId("preflight-dirty-tags")).toHaveCount(0);

  // 一键应用推荐 repeats（character 6 张 → 50）。
  await preflight.getByTestId("preflight-apply-repeats").click();
  await expect(page.getByTestId("export-repeats")).toHaveValue("50");

  // 展开低分图列表并点击，可在图片查看器里打开。
  await preflight.getByTestId("preflight-lowres-toggle").click();
  await preflight.getByTestId("preflight-lowres-item").first().click();
  await expect(page.getByRole("dialog")).toBeVisible();
});
