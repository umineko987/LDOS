import type { Page } from "@playwright/test";

import { FakeCaptions } from "./fixtures/captions";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeExports, fakeDesktopHost, hostCalls } from "./fixtures/exports";
import { expect, test } from "./fixtures/test";

async function setup(page: Page, prepare?: (exports: FakeExports) => void, config?: Record<string, unknown>) {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "角色 A", trigger_word: "alice", members: 6, config });
  await datasets.install(page);
  const exports = new FakeExports(datasets, id);
  prepare?.(exports);
  await exports.install(page);
  return { id, exports };
}

test("kohya 布局：选目录、预览计划、开始导出，完成后在文件管理器中打开", async ({ page }) => {
  await fakeDesktopHost(page, { directory: "/home/me/train" });
  const { id, exports } = await setup(page);
  await page.goto(`/#/datasets/${id}/export`);

  // 默认 kohya、10 次、触发词取数据集的；还没选目录，不能预览。
  await expect(page.getByTestId("export-layout").getByRole("button", { name: "kohya" })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByTestId("export-trigger")).toHaveValue("alice");
  await expect(page.getByTestId("export-issue")).toHaveText("先选导出目录。");
  await expect(page.getByTestId("export-preview")).toBeDisabled();

  await page.getByTestId("export-pick").click();
  await expect(page.getByTestId("export-target")).toHaveValue("/home/me/train");
  await page.getByTestId("export-repeats").fill("12");
  await page.getByTestId("export-rename").getByRole("button", { name: "按序号" }).click();
  await expect(page.getByText("将建在 12_alice")).toBeVisible();

  // 预览不是必需的，也不会写文件；它列出文件树和标注样例。
  await expect(page.getByTestId("export-start")).toBeEnabled();
  await page.getByTestId("export-preview").click();
  const plan = page.getByTestId("export-plan");
  await expect(plan.getByTestId("export-plan-output")).toHaveText("/home/me/train/12_alice");
  await expect(plan.getByTestId("export-plan-stats")).toContainText("6 张图 · 6 个标注");
  await expect(plan.getByTestId("export-plan-caption")).toHaveText("alice, 1girl, solo");
  await expect(plan.getByTestId("export-plan-tree")).toContainText("12_alice/0001.png");
  expect(exports.requests.at(-1)).toMatchObject({
    dry_run: true,
    target_path: "/home/me/train",
    layout: "kohya",
    repeats: 12,
    trigger_word: "alice",
    rename: "sequential",
    include_captions: true,
  });

  // 改了选项计划就过期，但仍然可以直接开始。
  await page.getByTestId("export-repeats").fill("13");
  await expect(plan).toHaveAttribute("data-stale", "true");
  await expect(page.getByTestId("export-start")).toBeEnabled();
  await page.getByTestId("export-repeats").fill("12");
  await expect(plan).not.toHaveAttribute("data-stale", "true");

  await page.getByTestId("export-start").click();
  await expect(page.getByText("已开始导出")).toBeVisible();
  expect(exports.requests.at(-1)).toMatchObject({ dry_run: false, repeats: 12 });

  // 进度：先是 4 / 6，再到完成。
  const current = page.getByTestId("export-current");
  await expect(current.getByTestId("export-progress-count")).toHaveText("4 / 6", { timeout: 10_000 });
  await expect(current).toHaveAttribute("data-status", "succeeded", { timeout: 10_000 });
  await expect(current.getByTestId("export-status")).toHaveText("完成");

  await current.getByTestId("export-reveal").click();
  await expect.poll(() => hostCalls(page)).toContainEqual({ command: "Host.RevealInFileManager", args: ["/home/me/train/12_alice"] });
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

test("黑名单默认取标签工作室存的，手动改过以后照用户的", async ({ page }) => {
  const { id, exports } = await setup(page, undefined, { tag_blacklist: ["watermark", "text"] });
  await page.goto(`/#/datasets/${id}/export`);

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
  // 浏览器里打不开文件管理器，不显示这个按钮。
  await expect(current.getByTestId("export-reveal")).toHaveCount(0);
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
  await expect(preflight.getByTestId("preflight-lowres")).toBeVisible();
  await expect(preflight.getByTestId("preflight-captions-tokens")).toBeVisible();
  await expect(preflight.getByTestId("preflight-dirty-tags")).toContainText("watermark");

  // 取消「触发词放在标注最前」后，第 2 张缺少触发词会被检测出来。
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
