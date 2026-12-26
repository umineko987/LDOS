import type { Page } from "@playwright/test";

import { DIAGNOSTICS_CONFIG, mockApi } from "./fixtures/api";
import { FakeDatasets } from "./fixtures/datasets";
import { mockModelsBackend } from "./fixtures/settings";
import { expect, test } from "./fixtures/test";
import { FakeTriage, TRIAGE_MODELS, type FakeTriageInit } from "./fixtures/triage";

// 24 张图：两组近似重复要手动比对，另有一组完全相同的已被自动回收一张。
const GROUPS: FakeTriageInit["dedup"] = [
  { id: "g1", members: ["a2-001", "a2-002", "a2-003"], keep: ["a2-001"] },
  { id: "g2", members: ["a2-004", "a2-005"], keep: ["a2-004"] },
  { id: "auto1", kind: "auto_exact", members: ["a2-007"], winner: "a2-006" },
];

async function setup(page: Page, init: FakeTriageInit = {}, missingModel?: "sscd" | "dino") {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "角色 A", members: 24 });
  await datasets.install(page);
  const triage = new FakeTriage(datasets, id, { dedup: GROUPS, ...init });
  await triage.install(page);
  await mockApi(page, "get", "/api/v1/config", {
    ...DIAGNOSTICS_CONFIG,
    dedup: { ...DIAGNOSTICS_CONFIG.dedup, dino_enabled: true },
  });
  if (missingModel) {
    await mockModelsBackend(page, { models: () => TRIAGE_MODELS.map((item) =>
      item.key === missingModel ? { ...item, installed_bytes: 0, status: "missing" } : item,
    ) });
  }
  await page.goto(`/#/datasets/${id}/dedup`);
  return triage;
}

const removed = (page: Page) => page.getByTestId("stage-rail").locator('[data-stage="dedup"] [data-removed]');
const card = (page: Page, index: number) => page.getByTestId("compare-deck").locator(`[data-testid="deck-card"][data-index="${index}"]`);

test("八图比对不裁切、不同选择同亮度，同步放大时末行和确认操作仍在视窗内", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await setup(page, {
    ready: ["dedup"],
    dedup: [{
      id: "eight",
      members: Array.from({ length: 8 }, (_, i) => `a2-00${i + 1}`),
      keep: ["a2-001"],
    }],
  });
  const deck = page.getByTestId("compare-deck");
  const images = deck.locator("img");
  const adopt = page.getByTestId("dedup-adopt");
  await expect(images).toHaveCount(8);
  await expect(images.first()).toHaveAttribute("src", /\/gallery\/assets\/a2-001\/thumbnail\?size=512\b/);
  const layout = await deck.evaluate((element) => {
    const proofs = [...element.querySelectorAll("img")].map((image) => image.getBoundingClientRect());
    return {
      rows: new Set(proofs.map((rect) => rect.top)).size,
      columns: new Set(proofs.map((rect) => rect.left)).size,
      height: Math.min(...proofs.map((rect) => rect.height)),
      scroll: element.scrollHeight - element.clientHeight,
    };
  });
  expect(layout).toMatchObject({ rows: 2, columns: 4, scroll: 0 });
  expect(layout.height).toBeGreaterThan(200);
  await expect(card(page, 7)).toBeInViewport({ ratio: 1 });
  await expect(adopt).toBeInViewport({ ratio: 1 });
  await expect(adopt).toContainText("保留 1 · 排除 7");
  await expect(images.last()).toHaveCSS("object-fit", "contain");
  await expect(images.last()).toHaveCSS("opacity", "1");
  await images.first().hover();
  await page.mouse.wheel(0, -240);
  await expect(deck).toHaveAttribute("data-zoomed", "true");
  const zoom = await images.first().evaluate((image) => getComputedStyle(image).transform);
  expect(zoom).not.toBe("none");
  await expect(images.last()).toHaveCSS("transform", zoom);
  await expect(images.last()).toHaveCSS("opacity", "1");
  await page.mouse.wheel(0, -400);
  await expect(images.first()).toHaveAttribute("src", /\/thumbnail\?size=1024\b/);
  await expect(images.last()).toHaveAttribute("src", /\/thumbnail\?size=1024\b/);
  await page.keyboard.press("8");
  await expect(adopt).toContainText("保留 2 · 排除 6");
  await expect(images.last()).toHaveCSS("opacity", "1");
  await page.keyboard.press("0");
  await expect(images.last()).toHaveCSS("transform", "none");
});

test("运行去重，键盘比对一组并采用，漏斗减少，撤销后恢复", async ({ page }) => {
  const triage = await setup(page);

  const status = page.getByTestId("triage-status");
  await expect(status).toHaveAttribute("data-phase", "idle");
  await expect(status.getByRole("heading")).toHaveText("去重：同一张图只留一张");
  // 三档独立开关：精确去重、压缩同源（SSCD）、视觉相似（DINOv2）。
  await expect(status).toContainText("精确去重");
  await expect(status).toContainText("压缩同源自动去重");
  await expect(status).toContainText("视觉相似分组");
  await page.getByTestId("triage-run").click();

  // 卡组：第一组三张，推荐保留的那张预先选上。
  await expect(page.getByTestId("dedup-counter")).toHaveText("第 1 / 2 组");
  expect(triage.runs).toEqual([
    { stage: "dedup", body: { options: { exact_dedup: true, compression_dedup: true, similarity_groups: true } } },
  ]);
  await expect(page.getByTestId("dedup-progress")).toHaveText("已决定 0 / 2 组");
  await expect(card(page, 0)).toHaveAttribute("data-kept", "true");
  await expect(card(page, 0)).toContainText("推荐");
  await expect(card(page, 1)).not.toHaveAttribute("data-kept", "true");
  await expect(card(page, 2)).not.toHaveAttribute("data-kept", "true");
  // 自动回收的一张已经算在漏斗里。
  await expect(removed(page)).toHaveText("−1");

  // 2 把第二张也留下，Enter 采用并进下一组。
  await page.keyboard.press("2");
  await expect(card(page, 1)).toHaveAttribute("data-kept", "true");
  await expect(card(page, 1).getByTestId("deck-card-verdict")).toHaveText("保留");
  await page.keyboard.press("Enter");

  await expect(page.getByTestId("dedup-counter")).toHaveText("第 2 / 2 组");
  await expect(page.getByText("保留 2 张 · 排除 1 张")).toBeVisible();
  expect(triage.applies).toEqual([
    { stage: "dedup", body: { run_id: expect.any(String), groups: [{ group_id: "g1", keep: ["a2-001", "a2-002"] }] } },
  ]);
  await expect(removed(page)).toHaveText("−2");
  await expect(page.getByTestId("dedup-progress")).toHaveText("已决定 1 / 2 组");
  await expect(page.getByTestId("dedup-view")).toContainText("待对比 1");

  // Z 撤销刚才那批：后端恢复，漏斗回到 −1。
  await page.keyboard.press("z");
  await expect(page.getByText("已撤销 1 组")).toBeVisible();
  expect(triage.undos).toEqual([{ stage: "dedup", body: { batch_id: expect.any(String) } }]);
  await expect(removed(page)).toHaveText("−1");
  await expect(page.getByTestId("dedup-progress")).toHaveText("已决定 0 / 2 组");
});

test("重新去重先调整选项，取消或操作隐藏的卡组不会提交", async ({ page }) => {
  const triage = await setup(page, { ready: ["dedup"] });
  await page.getByTestId("dedup-rerun").click();
  await expect(page.getByTestId("triage-status").getByRole("heading")).toHaveText("重新去重");
  await page.keyboard.press("2");
  await page.keyboard.press("Enter");
  await page.getByTestId("triage-cancel").click();
  await expect(page.getByTestId("dedup-toolbar")).toBeVisible();
  expect(triage.runs).toEqual([]);
  expect(triage.applies).toEqual([]);
  await page.getByTestId("dedup-rerun").click();
  await page.getByTestId("dedup-opt-exact").click();
  await page.getByTestId("triage-run").click();
  await expect(page.getByTestId("dedup-toolbar")).toBeVisible();
  expect(triage.runs).toEqual([
    { stage: "dedup", body: { options: { exact_dedup: false, compression_dedup: true, similarity_groups: true } } },
  ]);
});
test("每组至少留一张；空格在查看器里看原图", async ({ page }) => {
  const originals: string[] = [];
  page.on("request", (request) => {
    const { pathname } = new URL(request.url());
    if (pathname.includes("/images/") || pathname.endsWith("/content")) originals.push(pathname);
  });
  await setup(page, { ready: ["dedup"] });
  await expect(page.getByTestId("dedup-counter")).toHaveText("第 1 / 2 组");

  // 1 会取消唯一保留的那张：不允许。
  await page.keyboard.press("1");
  await expect(page.getByText("每组至少保留一张。")).toBeVisible();
  await expect(card(page, 0)).toHaveAttribute("data-kept", "true");

  // 焦点移到第三张，空格打开查看器看它的原图，再按空格关上。
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("ArrowRight");
  await expect(card(page, 2)).toHaveAttribute("data-focused", "true");
  await expect(card(page, 2).locator("img")).toHaveAttribute("src", /\/a2-003\/thumbnail\?size=(512|768|1024)\b/);
  expect(originals).toEqual([]);
  await page.keyboard.press(" ");
  const viewer = page.getByTestId("viewer");
  await expect(viewer).toBeVisible();
  await expect(viewer).toHaveAttribute("data-index", "2");
  await expect(viewer).toContainText("角色 A-003.png");
  await expect.poll(() => originals.some((path) => path.endsWith("/images/a2-003"))).toBe(true);
  await page.keyboard.press(" ");
  await expect(viewer).toBeHidden();
});

test("自动处理的组可以恢复被回收的图", async ({ page }) => {
  const triage = await setup(page, { ready: ["dedup"] });
  await expect(removed(page)).toHaveText("−1");

  await page.getByTestId("dedup-view").getByRole("button", { name: "自动处理 1" }).click();
  const group = page.getByTestId("dedup-auto-group");
  await expect(group).toHaveCount(1);
  await expect(group).toContainText("完全相同");
  await group.getByTestId("dedup-auto-restore").click();

  await expect(group).toContainText("已恢复");
  expect(triage.applies.at(-1)?.body.groups).toEqual([{ group_id: "auto1", keep: ["a2-007"] }]);
  await expect(removed(page)).toHaveCount(0);
});

test("同组连续恢复两张，不撤掉先恢复的图", async ({ page }) => {
  const triage = await setup(page, {
    ready: ["dedup"],
    dedup: [{ id: "auto", kind: "auto_exact", members: ["a2-007", "a2-008"], winner: "a2-006" }],
  });
  const first = Promise.withResolvers<void>();
  let requests = 0;
  await page.route("**/api/v1/datasets/*/stages/dedup/apply", async (route) => {
    if (route.request().method() === "POST" && ++requests === 1) await first.promise;
    await route.fallback();
  });
  await page.getByTestId("dedup-view").getByRole("button", { name: "自动处理 2" }).click();
  const group = page.getByTestId("dedup-auto-group");
  const restore = group.getByTestId("dedup-auto-restore");
  try {
    await restore.nth(0).click();
    await expect.poll(() => requests).toBe(1);
    await restore.nth(1).click();
  } finally {
    first.resolve();
  }
  await expect(group.getByText("已恢复")).toHaveCount(2);
  expect(triage.applies.map(({ body }) => body.groups)).toEqual([
    [{ group_id: "auto", keep: ["a2-007"] }],
    [{ group_id: "auto", keep: ["a2-007", "a2-008"] }],
  ]);
  expect(triage.removed("dedup").size).toBe(0);
});

test("禁用 SSCD 时只提示可安装的相似模型，无权重也能仅检查相同像素", async ({ page }) => {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "角色 A", members: 24 });
  await datasets.install(page);
  const triage = new FakeTriage(datasets, id, { dedup: [] });
  await triage.install(page);
  await mockApi(page, "get", "/api/v1/config", {
    ...DIAGNOSTICS_CONFIG,
    dedup: { ...DIAGNOSTICS_CONFIG.dedup, sscd_enabled: false, dino_enabled: true },
  });
  await mockModelsBackend(page, { models: () => TRIAGE_MODELS.map((item) => ({ ...item, installed_bytes: 0, status: "missing" })) });
  await page.goto(`/#/datasets/${id}/dedup`);
  await expect(page.locator("[data-gate-model]")).toHaveCount(1);
  await expect(page.locator("[data-gate-model]")).toHaveAttribute("data-gate-model", "dino");
  await expect(page.getByTestId("dedup-checks")).toHaveText("本次检查：相同像素");
  await page.getByTestId("dedup-opt-exact").click();
  await expect(page.getByTestId("triage-run")).toBeDisabled();
  await page.getByTestId("dedup-opt-exact").click();
  await page.getByTestId("triage-run").click();
  await expect(page.getByTestId("dedup-none")).toBeVisible();
  expect(triage.runs).toEqual([
    { stage: "dedup", body: { options: { exact_dedup: true, compression_dedup: false, similarity_groups: false } } },
  ]);
});

for (const [model, warning] of [
  ["sscd", "SSCD 未就绪，跳过压缩和转格式检测"],
  ["dino", "DINOv2 未就绪，本次不请求相似分组"],
] as const) {
  test(`开始去重前说明缺少 ${model} 的影响`, async ({ page }) => {
    const triage = await setup(page, {}, model);
    const capability = page.getByTestId("dedup-model-capabilities");
    await expect(capability).toContainText(warning);
    if (model === "dino") await expect(capability).not.toContainText("SSCD 未就绪");
    await page.getByTestId("triage-run").click();
    await expect.poll(() => triage.runs).toEqual([
      {
        stage: "dedup",
        body: {
          options: {
            exact_dedup: true,
            compression_dedup: model !== "sscd",
            similarity_groups: model !== "dino",
          },
        },
      },
    ]);
  });
}
