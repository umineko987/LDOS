import type { Page, Request } from "@playwright/test";

import { errorEnvelope, mockApi } from "./fixtures/api";
import {
  ATLAS_DATASET,
  clusterIds,
  forceRenderer,
  itemPosition,
  mockAtlasImages,
  mockAtlasRun,
  noAtlas,
  readyAtlas,
  runningAtlas,
  solidPng,
  SPRITE_RGB,
} from "./fixtures/atlas";
import { FakeDatasets } from "./fixtures/datasets";
import { installing, mockInstall, mockModelsBackend, MODELS, type ModelItem } from "./fixtures/settings";
import { expect, test } from "./fixtures/test";

// 语义地图页。除了最后一条，都强制 Canvas2D：像素断言用 getImageData，不受 GPU 和 SwiftShader 影响。

const ATLAS_PATH = "/api/v1/datasets/{dataset_id}/atlas";
const TOTAL = 23;
const DROP_RGB = [228, 108, 92] as const;
let otherDataset: string;

function stage(page: Page) {
  return page.getByTestId("atlas-stage");
}

// 地图页渲染在数据集布局里，布局要先拿到数据集详情和漏斗。
test.beforeEach(async ({ page }) => {
  const datasets = new FakeDatasets();
  datasets.add({ name: "atlas", members: TOTAL });
  otherDataset = datasets.add({ name: "other atlas", members: TOTAL });
  await datasets.install(page);
});

async function openAtlas(page: Page) {
  await page.goto(`/#/datasets/${ATLAS_DATASET}/atlas`);
}

/** 初始视图（k = 1，居中）下世界坐标对应的页面坐标；和 atlas-view.ts 的 worldToScreen 一致。 */
async function toScreen(page: Page, [wx, wy]: readonly [number, number]): Promise<[number, number]> {
  const box = (await stage(page).boundingBox())!;
  const scale = Math.min(box.width, box.height) / 2.5;
  return [box.x + box.width / 2 + wx * scale, box.y + box.height / 2 + wy * scale];
}

/** 画布上满足条件的像素数。只在有变化时重画，所以随时读都是最新一帧。 */
async function countPixels(page: Page, target: "painted" | readonly [number, number, number]): Promise<number> {
  return stage(page)
    .locator("canvas")
    .evaluate((canvas: HTMLCanvasElement, target) => {
      let pixels: Uint8Array | Uint8ClampedArray;
      if (canvas.dataset.renderer === "webgl2") {
        const gl = canvas.getContext("webgl2")!;
        pixels = new Uint8Array(canvas.width * canvas.height * 4);
        gl.readPixels(0, 0, canvas.width, canvas.height, gl.RGBA, gl.UNSIGNED_BYTE, pixels);
      } else {
        pixels = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height).data;
      }
      let count = 0;
      for (let i = 0; i < pixels.length; i += 4) {
        if (target === "painted") {
          if (pixels[i + 3]) count += 1;
        } else if (
          pixels[i + 3] === 255 &&
          Math.abs(pixels[i]! - target[0]) < 8 &&
          Math.abs(pixels[i + 1]! - target[1]) < 8 &&
          Math.abs(pixels[i + 2]! - target[2]) < 8
        ) {
          count += 1;
        }
      }
      return count;
    }, target);
}

/** 页面坐标处画布像素的不透明度（Canvas2D）。 */
async function alphaAt(page: Page, [x, y]: readonly [number, number]): Promise<number> {
  const box = (await stage(page).boundingBox())!;
  return stage(page)
    .locator("canvas")
    .evaluate(
      (canvas: HTMLCanvasElement, [px, py]) => {
        const ratio = canvas.width / canvas.getBoundingClientRect().width;
        return canvas.getContext("2d")!.getImageData(Math.round(px * ratio), Math.round(py * ratio), 1, 1).data[3]!;
      },
      [x - box.x, y - box.y] as const,
    );
}

/** 有状态的后端：移除 / 恢复改的是同一份“已移除”列表，下一次 GET 就能看到。 */
async function mockReadyBackend(page: Page) {
  const removed = new Set<string>();
  const requests: { path: string; ids: string[] }[] = [];
  await mockApi(page, "get", ATLAS_PATH, () => ({ body: readyAtlas({ removed: [...removed] }) }));
  const decide = (kind: "remove" | "restore") => (request: Request) => {
    const ids = (request.postDataJSON() as { asset_ids: string[] }).asset_ids;
    requests.push({ path: kind, ids });
    for (const assetId of ids) {
      if (kind === "remove") removed.add(assetId);
      else removed.delete(assetId);
    }
    return { body: { updated: ids.length, updated_asset_ids: ids, funnel: { dataset_id: ATLAS_DATASET, member_count: TOTAL, stages: [] } } };
  };
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/atlas/remove", decide("remove"));
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/atlas/restore", decide("restore"));
  await mockAtlasImages(page);
  return { removed, requests };
}

test.describe("Canvas2D", () => {
  test.beforeEach(async ({ page }) => {
    await forceRenderer(page, "canvas2d");
  });

  test("就绪的地图：画出点，提示过多的簇和离群图，放大后换成缩略图", async ({ page }) => {
    await mockReadyBackend(page);
    await openAtlas(page);

    await expect(page.getByTestId("atlas-page")).toHaveAttribute("data-state", "ready");
    await expect(page.getByTestId("atlas-renderer")).toHaveAttribute("data-kind", "canvas2d");
    await expect(page.getByTestId("atlas-renderer")).toHaveAttribute("data-reason", "forced");
    await expect(stage(page)).toHaveAttribute("data-visible", String(TOTAL));
    await expect(stage(page)).toHaveAttribute("data-mode", "points");
    await expect.poll(() => countPixels(page, "painted")).toBeGreaterThan(100);

    // 簇 1 占 12/23 ≈ 52%，超过 8% 的阈值；o1 的离群分 0.97 超过 0.9。
    await expect(page.getByTestId("atlas-hint-cluster")).toHaveCount(1);
    await expect(page.getByTestId("atlas-hint-cluster")).toHaveAttribute("data-cluster", "0");
    // 有代表标签的簇用标签当名字，没有的按编号。
    await expect(page.getByTestId("atlas-hint-cluster")).toContainText("red_hair · smile 占 52%");
    await expect(page.getByTestId("atlas-outliers")).toHaveAttribute("data-count", "1");
    await expect(page.getByTestId("atlas-cluster")).toHaveCount(3);
    await expect(page.locator('[data-testid="atlas-cluster"][data-cluster="1"]')).toContainText("簇 2");
    await expect(page.locator('[data-testid="atlas-cluster"][data-cluster="2"]')).toContainText("hat");

    // 指着 a0 滚轮放大：缩放以指针为中心，a0 一直在指针下面。
    const a0 = await toScreen(page, itemPosition("a0"));
    await page.mouse.move(...a0);
    await expect(page.getByTestId("atlas-tooltip")).toHaveAttribute("data-asset", "a0");
    await expect(page.getByTestId("atlas-tooltip-name")).toHaveText("a0.png");
    await expect(page.getByTestId("atlas-tooltip").locator("img")).toHaveAttribute(
      "src",
      /\/api\/v1\/datasets\/ds1\/assets\/a0\/thumbnail\?size=256$/,
    );
    await page.mouse.wheel(0, -400);
    await page.mouse.wheel(0, -400);
    await expect(stage(page)).toHaveAttribute("data-mode", "sprites");
    await expect(page.getByTestId("atlas-zoom")).toContainText("缩略图");
    await expect.poll(() => countPixels(page, SPRITE_RGB)).toBeGreaterThan(1000);

    // 点一下选中指着的图，Esc 清掉选择；0 回到初始视图。
    await page.mouse.click(...a0);
    await expect(page.getByTestId("atlas-selection")).toHaveAttribute("data-count", "1");
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("atlas-selection")).toHaveCount(0);
    await page.keyboard.press("0");
    await expect(stage(page)).toHaveAttribute("data-zoom", "1.00");
    await expect(stage(page)).toHaveAttribute("data-mode", "points");
  });

  test("套索圈住一个簇后移除，这些点从地图上消失，撤销后回来", async ({ page }) => {
    const backend = await mockReadyBackend(page);
    await openAtlas(page);
    await expect(stage(page)).toHaveAttribute("data-visible", String(TOTAL));

    const b0 = await toScreen(page, itemPosition("b0"));
    await expect.poll(() => alphaAt(page, b0)).toBeGreaterThan(0);

    await page.keyboard.press("l");
    await expect(stage(page)).toHaveAttribute("data-tool", "lasso");
    // 簇 2 的中心在 (0.5, -0.3)，点都在 0.06 以内；o1 虽然也属簇 2，但离得很远。
    const corners = await Promise.all(
      [
        [0.36, -0.44],
        [0.64, -0.44],
        [0.64, -0.16],
        [0.36, -0.16],
      ].map((corner) => toScreen(page, corner as [number, number])),
    );
    await page.mouse.move(...corners[0]!);
    await page.mouse.down();
    for (const corner of [...corners.slice(1), corners[0]!]) await page.mouse.move(...corner, { steps: 8 });
    await page.mouse.up();
    await expect(page.getByTestId("atlas-selection")).toHaveAttribute("data-count", "6");

    await page.getByTestId("atlas-remove").click();
    await expect(stage(page)).toHaveAttribute("data-visible", String(TOTAL - 6));
    expect(backend.requests).toEqual([{ path: "remove", ids: expect.arrayContaining(clusterIds(1)) }]);
    expect(backend.requests[0]!.ids).toHaveLength(6);
    await expect(page.getByTestId("atlas-summary")).toContainText(`${TOTAL - 6} 张`);
    await expect.poll(() => alphaAt(page, b0)).toBe(0);

    // 撤销：同一批图恢复，点回到地图上。
    await page.getByRole("button", { name: "撤销" }).click();
    await expect(stage(page)).toHaveAttribute("data-visible", String(TOTAL));
    expect(backend.requests.at(-1)?.path).toBe("restore");
    expect(backend.removed.size).toBe(0);
    await expect.poll(() => alphaAt(page, b0)).toBeGreaterThan(0);
  });

  test("点过多簇的提示选中整簇，预览最多样的 N 张后移除其余的", async ({ page }) => {
    const backend = await mockReadyBackend(page);
    await openAtlas(page);

    await page.getByTestId("atlas-hint-cluster").getByRole("button").click();
    await expect(page.getByTestId("atlas-selection")).toHaveAttribute("data-count", "12");
    const keep = Number(await page.getByTestId("atlas-keep-n").inputValue());
    expect(keep).toBeGreaterThanOrEqual(1);
    expect(keep).toBeLessThan(12);

    await page.getByTestId("atlas-keep-preview").click();
    await expect(page.getByTestId("atlas-keep-hint")).toContainText(`保留 ${keep} 张，移除 ${12 - keep} 张`);
    await page.getByTestId("atlas-keep-apply").click();

    await expect(stage(page)).toHaveAttribute("data-visible", String(TOTAL - (12 - keep)));
    expect(backend.requests).toHaveLength(1);
    expect(backend.requests[0]!.ids).toHaveLength(12 - keep);
    for (const assetId of backend.requests[0]!.ids) expect(clusterIds(0)).toContain(assetId);
  });

  test("重叠时点模式保留最近点规则，缩略图的方形角落命中顶层实际绘制的图", async ({ page }) => {
    const ready = readyAtlas();
    const [a, b] = ready.items!;
    const items = [a!, { ...b!, x: a!.x, y: a!.y, sprite: [1, 0] }];
    await mockReadyBackend(page);
    await mockApi(page, "get", ATLAS_PATH, { ...ready, items });
    await page.route(/\/atlas\/sprites\/1\?/, (route) => route.fulfill({
      contentType: "image/png", body: solidPng(128, [20, 140, 240]),
    }));
    await openAtlas(page);
    await expect(stage(page)).toHaveAttribute("data-mode", "points");
    const [x, y] = await toScreen(page, [a!.x, a!.y]);
    await page.mouse.move(x, y);
    await expect(page.getByTestId("atlas-tooltip")).toHaveAttribute("data-asset", a!.asset_id);
    await page.mouse.wheel(0, -400);
    await page.mouse.wheel(0, -400);
    await expect(stage(page)).toHaveAttribute("data-mode", "sprites");
    await expect.poll(() => countPixels(page, [20, 140, 240])).toBeGreaterThan(500);
    await page.mouse.move(x + 15, y + 15);
    await expect(page.getByTestId("atlas-tooltip")).toHaveAttribute("data-asset", b!.asset_id);
    await page.mouse.click(x + 15, y + 15);
    const request = page.waitForRequest((value) => value.url().endsWith("/atlas/remove"));
    await page.getByTestId("atlas-remove").click();
    expect((await request).postDataJSON()).toEqual({ asset_ids: [b!.asset_id] });
  });

  test("后批失败仍可立即撤销：等待中的 GET 不吞点击，只恢复已确认的实改 ID", async ({ page }) => {
    const base = readyAtlas();
    const template = base.items![0]!;
    const items = Array.from({ length: 5001 }, (_, index) => ({ ...template, asset_id: `a${index}` }));
    const removed = new Set<string>();
    const delayedGet = Promise.withResolvers<void>();
    let gets = 0;
    let attempts = 0;
    let undoIds: string[] = [];
    await mockApi(page, "get", ATLAS_PATH, async () => {
      if (++gets === 2) await delayedGet.promise;
      return { body: { ...base, items, delta: { ...base.delta, removed_asset_ids: [...removed] } } };
    });
    await mockApi(page, "post", `${ATLAS_PATH}/remove`, (request) => {
      const { asset_ids: ids } = request.postDataJSON() as { asset_ids: string[] };
      if (++attempts === 2) return { status: 422, body: errorEnvelope("dataset_asset_not_member", "后批被拒绝") };
      expect(ids).toHaveLength(5000);
      const updated = ids.slice(1);
      for (const id of updated) removed.add(id);
      return { body: { updated: updated.length, updated_asset_ids: updated, funnel: { dataset_id: ATLAS_DATASET, member_count: items.length, stages: [] } } };
    });
    await mockApi(page, "post", `${ATLAS_PATH}/restore`, (request) => {
      undoIds = (request.postDataJSON() as { asset_ids: string[] }).asset_ids;
      const updated = undoIds.filter((id) => removed.delete(id));
      return { body: { updated: updated.length, updated_asset_ids: updated, funnel: { dataset_id: ATLAS_DATASET, member_count: items.length, stages: [] } } };
    });
    await openAtlas(page);
    await expect(stage(page)).toHaveAttribute("data-visible", "5001");
    await page.keyboard.press("ControlOrMeta+a");
    await page.getByTestId("atlas-remove").click();
    try {
      await expect(page.getByText(/已从打标输入移除 4999 张/)).toBeVisible();
      await expect(page.getByText(/跳过 1 张.*后批被拒绝.*1 张未确认结果/)).toBeVisible();
      await expect(stage(page)).toHaveAttribute("data-visible", "2");
      await expect.poll(() => gets).toBe(2);
      await page.getByRole("button", { name: "撤销" }).click();
    } finally {
      delayedGet.resolve();
    }
    await expect(stage(page)).toHaveAttribute("data-visible", "5001");
    await expect.poll(() => undoIds.length).toBe(4999);
    expect(undoIds).not.toContain("a0");
    expect(undoIds).not.toContain("a5000");
    expect(removed.size).toBe(0);
  });

  test("同型页面切换数据集后，撤销仍发给原数据集", async ({ page }) => {
    await mockReadyBackend(page);
    await mockApi(page, "get", ATLAS_PATH, (request) => {
      const dataset = new URL(request.url()).pathname.split("/").at(-2)!;
      return { body: { ...readyAtlas(), dataset_id: dataset } };
    });
    await openAtlas(page);
    await expect(stage(page)).toHaveAttribute("data-mode", "points");
    await page.mouse.click(...await toScreen(page, itemPosition("a0")));
    await page.getByTestId("atlas-remove").click();
    const undo = page.getByRole("button", { name: "撤销" });
    await expect(undo).toBeVisible();
    const nextMap = page.waitForResponse((response) => response.url().endsWith(`/datasets/${otherDataset}/atlas`));
    // 让 SvelteKit 拦截站内链接；直接写 location.hash 在此路径会整页重载并丢失 Toast。
    await page.evaluate((dataset) => {
      const link = document.createElement("a");
      link.href = `#/datasets/${dataset}/atlas`;
      document.body.append(link);
      link.click();
      link.remove();
    }, otherDataset);
    await nextMap;
    await expect(page).toHaveURL(new RegExp(`/datasets/${otherDataset}/atlas$`));
    const [request] = await Promise.all([
      page.waitForRequest((value) => value.url().endsWith("/atlas/restore")),
      undo.click(),
    ]);
    expect(new URL(request.url()).pathname).toBe(`/api/v1/datasets/${ATLAS_DATASET}/atlas/restore`);
    expect(request.postDataJSON()).toEqual({ asset_ids: ["a0"] });
  });

  test("零有效项显示真实跳过原因并提供强制重跑", async ({ page }) => {
    const skipped = [{ asset_id: "a", reason: "unreadable" as const }, { asset_id: "b", reason: "missing" as const }];
    await mockApi(page, "get", ATLAS_PATH, { ...readyAtlas(), items: [], skipped });
    await mockAtlasRun(page, () => runningAtlas());
    await openAtlas(page);
    const result = page.getByTestId("atlas-empty-result");
    await expect(result).toContainText("0 张有效图片");
    await expect(result).toContainText("无法读取或解码图片");
    await expect(result).toContainText("文件不存在");
    const run = page.waitForRequest((request) => new URL(request.url()).pathname.endsWith("/atlas/run"));
    await result.getByTestId("atlas-rerun").click();
    expect((await run).postDataJSON()).toEqual({ force: true, lens: "content" });
  });

  test("混选预览说明导出输入边界，但不改选中项或提交子集", async ({ page }) => {
    const ready = readyAtlas();
    const items = ready.items!.map((item) => ({ ...item, caption_writable: item.asset_id !== "a1" }));
    await mockApi(page, "get", ATLAS_PATH, { ...ready, items });
    await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/captions/ops", () => ({
      status: 422, body: errorEnvelope("caption_asset_not_in_stage", "有图片不在这一阶段的输入里"),
    }));
    await openAtlas(page);
    await page.getByTestId("atlas-hint-cluster").getByRole("button").click();
    await page.getByTestId("atlas-tag").click();
    await expect(page.getByTestId("atlas-tag-excluded")).toContainText("1 张不在导出输入里");
    await expect(page.getByTestId("atlas-tag-excluded")).toContainText("a1.png");
    await page.getByTestId("atlas-tag-input").fill("night");
    const preview = page.waitForRequest((request) => request.url().endsWith("/captions/ops"));
    await page.getByTestId("atlas-tag-preview-run").click();
    expect((await preview).postDataJSON()).toMatchObject({ dry_run: true, asset_ids: clusterIds(0) });
    await expect(page.getByTestId("atlas-tag-apply")).toHaveCount(0);
  });

  test("没有地图时生成，运行中显示阶段和进度，可以取消", async ({ page }) => {
    let state: "none" | "running" = "none";
    const runs: unknown[] = [];
    await mockApi(page, "get", ATLAS_PATH, () => ({ body: state === "running" ? runningAtlas() : noAtlas() }));
    await mockAtlasRun(page, (request) => {
      runs.push(request.postDataJSON());
      state = "running";
      return runningAtlas();
    });
    await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/atlas/cancel", () => {
      state = "none";
      return { body: noAtlas() };
    });
    await openAtlas(page);

    await expect(page.getByTestId("atlas-status")).toHaveAttribute("data-state", "none");
    await page.getByTestId("atlas-run").click();
    expect(runs).toEqual([{ force: false, lens: "content" }]);

    await expect(page.getByTestId("atlas-status")).toHaveAttribute("data-state", "running");
    const progress = page.getByTestId("atlas-progress");
    await expect(progress).toHaveAttribute("data-phase", "embed");
    await expect(progress).toHaveAttribute("data-done", "40");
    await expect(progress).toHaveAttribute("data-total", "160");
    await expect(progress).toContainText("计算嵌入");
    await expect(progress).toContainText("40 / 160");
    await expect(page.getByRole("progressbar")).toBeVisible();

    await page.getByTestId("atlas-cancel").click();
    await expect(page.getByTestId("atlas-status")).toHaveAttribute("data-state", "none");
    await expect(page.getByTestId("atlas-run")).toBeVisible();
  });

  test("DINOv2 模型不可用时就地安装，装好后可以重新生成", async ({ page }) => {
    let table: ModelItem[] = MODELS;
    const bodies: { readonly keys: readonly string[] }[] = [];
    let runs = 0;
    await mockModelsBackend(page, { models: () => table });
    await mockInstall(page, (body) => {
      bodies.push(body);
      table = installing(table, body.keys, "models:dedup");
      return { body: { items: table, started: [{ family: "dedup", keys: body.keys, job_id: "models:dedup", proxy_source: "none" }] } };
    });
    await mockApi(page, "get", ATLAS_PATH, noAtlas());
    await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/atlas/run", () => {
      runs += 1;
      return { status: 422, body: errorEnvelope("atlas_model_unavailable", "DINOv2 模型未安装") };
    });
    await openAtlas(page);

    await page.getByTestId("atlas-run").click();
    await expect(page.getByTestId("atlas-page")).toHaveAttribute("data-state", "gate");
    const gate = page.getByTestId("atlas-gate").getByTestId("model-gate");
    await expect(gate).toContainText("需要 DINOv2 模型");
    await expect(gate.locator('[data-gate-model="dino"]')).toContainText("DINOv2 ViT-S/14");
    await expect(page.getByTestId("atlas-gate-retry")).toHaveCount(0);

    await gate.getByRole("button", { name: "安装缺失模型" }).click();
    await expect.poll(() => bodies.length).toBe(1);
    expect(bodies[0]!.keys).toContain("dino");
    await expect(gate.getByRole("button", { name: "安装中…" })).toBeDisabled();

    // 没有 SSE 时靠兜底轮询拿到装好的表，提示条换成「重新生成」。
    table = table.map((item) => (item.status === "installing" ? { ...item, status: "installed", job_id: null, progress: null } : item));
    const retry = page.getByTestId("atlas-gate-retry");
    await expect(retry).toBeVisible({ timeout: 10_000 });
    await expect(page.getByTestId("atlas-gate")).toContainText("DINOv2 已经装好");
    await retry.click();
    await expect.poll(() => runs).toBe(2);
  });

  test("上次运行因为模型失败时直接显示模型提示", async ({ page }) => {
    await mockModelsBackend(page);
    await mockApi(
      page,
      "get",
      ATLAS_PATH,
      noAtlas({ status: "failed", error: { at: 1_760_000_000, code: "atlas_model_unavailable", message: "DINOv2 模型未安装" } }),
    );
    await openAtlas(page);
    await expect(page.getByTestId("atlas-page")).toHaveAttribute("data-state", "gate");
    await expect(page.getByTestId("atlas-gate").getByTestId("model-gate")).toBeVisible();
    await expect(page.getByTestId("atlas-gate").getByRole("button", { name: "安装缺失模型" })).toBeEnabled();
  });
});

test("强制 WebGL2 时用实例化绘制画出同一张图", async ({ page }) => {
  await forceRenderer(page, "webgl2");
  await mockReadyBackend(page);
  await openAtlas(page);

  await expect(page.getByTestId("atlas-renderer")).toHaveAttribute("data-kind", "webgl2");
  await expect(page.getByTestId("atlas-renderer")).toHaveAttribute("data-reason", "forced");
  await expect.poll(() => countPixels(page, "painted")).toBeGreaterThan(100);

  const a0 = await toScreen(page, itemPosition("a0"));
  await page.mouse.move(...a0);
  await page.mouse.wheel(0, -400);
  await page.mouse.wheel(0, -400);
  await expect(stage(page)).toHaveAttribute("data-mode", "sprites");
  await expect.poll(() => countPixels(page, SPRITE_RGB)).toBeGreaterThan(1000);
});

for (const renderer of ["canvas2d", "webgl2"] as const) {
  test(`${renderer} 的缩略图显示保留预览红圈，即使待移除项仍然选中`, async ({ page }) => {
    await forceRenderer(page, renderer);
    await mockReadyBackend(page);
    await openAtlas(page);
    await expect(page.getByTestId("atlas-renderer")).toHaveAttribute("data-kind", renderer);
    const a0 = await toScreen(page, itemPosition("a0"));
    await page.mouse.move(...a0);
    await page.mouse.wheel(0, -400);
    await page.mouse.wheel(0, -400);
    await expect(stage(page)).toHaveAttribute("data-mode", "sprites");
    await page.getByTestId("atlas-hint-cluster").getByRole("button").click();
    expect(await countPixels(page, DROP_RGB)).toBe(0);
    await page.getByTestId("atlas-keep-preview").click();
    await expect.poll(() => countPixels(page, DROP_RGB)).toBeGreaterThan(10);
  });
}

test("Era Drift 合并稀疏桶时展示完整区间标签与拐点提示且保留时间窗筛选", async ({ page }) => {
  await forceRenderer(page, "canvas2d");
  const base = readyAtlas();
  const ts = (iso: string) => Math.floor(Date.parse(iso) / 1000);
  const items = base.items!.map((item, idx) => ({
    ...item,
    published_at: idx < 12 ? ts("2021-04-01T00:00:00Z") : ts("2022-09-01T00:00:00Z"),
  }));
  const firstIds = items.slice(0, 12).map((item) => item.asset_id);
  const secondIds = items.slice(12).map((item) => item.asset_id);
  const styleAtlas = {
    ...base,
    lens: "style" as const,
    items,
    era_drift: {
      granularity: "half_year" as const,
      dated_items: items.length,
      total_items: items.length,
      coverage: 1,
      earliest_ts: ts("2021-04-01T00:00:00Z"),
      latest_ts: ts("2022-09-01T00:00:00Z"),
      max_step_drift: 0.72,
      cumulative_drift: 0.72,
      inflection_points: ["2022-H1"],
      buckets: [
        {
          key: "2021-H1",
          label: "2021-H1",
          start_ts: ts("2021-01-01T00:00:00Z"),
          end_ts: ts("2022-01-01T00:00:00Z"),
          count: firstIds.length,
          asset_ids: firstIds,
          is_inflection: false,
          drift_vs_prev: null,
        },
        {
          key: "2022-H1",
          label: "2022-H1",
          start_ts: ts("2022-01-01T00:00:00Z"),
          end_ts: ts("2023-01-01T00:00:00Z"),
          count: secondIds.length,
          asset_ids: secondIds,
          is_inflection: true,
          drift_vs_prev: 0.72,
        },
      ],
    },
  };
  await mockApi(page, "get", ATLAS_PATH, (request) => {
    const reqLens = new URL(request.url()).searchParams.get("lens");
    return { body: reqLens === "style" ? styleAtlas : base };
  });
  await mockAtlasImages(page);
  await openAtlas(page);
  await page.getByTestId("atlas-lens-switcher").locator('[data-value="style"]').click();

  const strip = page.getByTestId("atlas-era-strip");
  await expect(strip).toBeVisible();
  await expect(page.getByTestId("atlas-era-inflection")).toContainText("2021-H1–2021-H2 → 2022-H1–2022-H2");

  const buckets = page.getByTestId("atlas-era-bucket");
  await expect(buckets).toHaveCount(2);
  await expect(buckets.nth(0)).toHaveAttribute("title", /2021-H1–2021-H2/);
  await expect(buckets.nth(1)).toHaveAttribute("title", /2022-H1–2022-H2/);
  await expect(strip).toContainText(`2021-H1–2021-H2 (${firstIds.length})`);
  await expect(strip).toContainText(`2022-H1–2022-H2 (${secondIds.length})`);

  await buckets.nth(0).click();
  await expect(page.getByTestId("atlas-era-window-summary")).toContainText(
    `2021-H1–2021-H2 — 2021-H1–2021-H2（${firstIds.length} 张）`,
  );
  await page.getByTestId("atlas-era-select-window").click();
  await expect(page.getByTestId("atlas-selection")).toHaveAttribute("data-count", String(firstIds.length));

  // 点「对照窗内 / 窗外」进入审查工作台分栏对比，而不是直接删除；可救回一张窗外图后再确认移除。
  const removed = new Set<string>();
  const requests: string[][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/atlas/remove", (request) => {
    const ids = (request.postDataJSON() as { asset_ids: string[] }).asset_ids;
    requests.push(ids);
    for (const aid of ids) removed.add(aid);
    return { body: { updated: ids.length, updated_asset_ids: ids, funnel: { dataset_id: ATLAS_DATASET, member_count: items.length, stages: [] } } };
  });

  await page.getByTestId("atlas-era-exclude-outside").click();
  await expect(page.getByTestId("atlas-page")).toHaveAttribute("data-workspace", "review");
  await expect(page.getByTestId("atlas-review-workbench")).toHaveAttribute("data-subview", "split");
  expect(requests).toHaveLength(0);
  await expect(page.getByTestId("atlas-split-keep").getByTestId("atlas-review-card")).toHaveCount(firstIds.length);
  await expect(page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card")).toHaveCount(secondIds.length);

  // 点击待移除栏里的第一张图，改回保留。
  await page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card").first().locator("button").first().click();
  await expect(page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card")).toHaveCount(secondIds.length - 1);

  await page.getByTestId("atlas-review-commit").click();
  await expect.poll(() => requests.length).toBe(1);
  expect(requests[0]).toHaveLength(secondIds.length - 1);
});

test("审查工作台：过占比簇分栏逐张改判、离群图并排对照核心样图与全屏原图标记", async ({ page }) => {
  await forceRenderer(page, "canvas2d");
  const backend = await mockReadyBackend(page);
  await openAtlas(page);

  // 1) 从过占比簇预览进入审查台分栏，改判一张待移除图回到保留，再确认提交。
  await page.getByTestId("atlas-hint-cluster").getByRole("button").click();
  const keep = Number(await page.getByTestId("atlas-keep-n").inputValue());
  await page.getByTestId("atlas-keep-preview").click();
  await page.getByTestId("atlas-keep-review").click();

  await expect(page.getByTestId("atlas-page")).toHaveAttribute("data-workspace", "review");
  await expect(page.getByTestId("atlas-review-workbench")).toHaveAttribute("data-subview", "split");
  const initialDropCount = 12 - keep;
  await expect(page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card")).toHaveCount(initialDropCount);

  // 救回待移除栏首张，验证「已改判」和计数同步。
  const firstDropCard = page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card").first();
  const rescuedAsset = await firstDropCard.getAttribute("data-asset");
  await firstDropCard.locator("button").first().click();
  await expect(page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card")).toHaveCount(initialDropCount - 1);
  await expect(page.locator(`[data-testid="atlas-review-card"][data-asset="${rescuedAsset}"]`)).toContainText("已改判");

  // 确认提交后只移除修改后的子集，并支持撤销。
  await page.getByTestId("atlas-review-commit").click();
  await expect.poll(() => backend.requests.length).toBe(1);
  expect(backend.requests[0]!.ids).toHaveLength(initialDropCount - 1);
  expect(backend.requests[0]!.ids).not.toContain(rescuedAsset);
  await page.getByRole("button", { name: "撤销" }).click();
  await expect.poll(() => backend.removed.size).toBe(0);

  // 2) 切换到左侧「离群图」队列 -> 打开并排对照核心样图 -> 打开全屏原图并在查看器内标记移除。
  await page.locator('[data-testid="atlas-queue-item"][data-queue-id="outliers"]').click();
  await expect(page.getByTestId("atlas-review-card")).toHaveCount(1);
  await page.getByTestId("atlas-card-compare").first().click();

  await expect(page.getByTestId("atlas-compare-deck")).toBeVisible();
  await expect(page.getByTestId("atlas-compare-candidate")).toHaveAttribute("data-asset", "o1");
  await expect(page.getByTestId("atlas-compare-peer").first()).toBeVisible();
  await expect(page.getByTestId("atlas-compare-candidate").locator("img")).toHaveAttribute(
    "src", /\/datasets\/ds1\/assets\/o1\/thumbnail\?size=(512|768|1024)\b/,
  );
  await expect(page.getByTestId("atlas-compare-strip").locator("img").first()).toHaveAttribute(
    "src", /\/datasets\/ds1\/assets\/o1\/thumbnail\?size=256\b/,
  );

  await page.getByTestId("atlas-compare-inspect").first().click();
  await expect(page.getByTestId("viewer")).toBeVisible();
  await expect(page.getByTestId("atlas-viewer-aside")).toContainText("0.970");
  await page.getByTestId("atlas-viewer-drop").click();
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("viewer")).toHaveCount(0);

  await expect(page.getByTestId("atlas-review-commit")).toContainText("确认移除 1 张");
  await page.getByTestId("atlas-review-commit").click();
  await expect.poll(() => backend.removed.has("o1")).toBe(true);
});

test("一键逐项核查：同屏对照镜联动参照高亮、跨关注项保留暂存与双图即判即走", async ({ page }) => {
  await forceRenderer(page, "canvas2d");
  const backend = await mockReadyBackend(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAtlas(page);

  // 图谱总览顶部直接呈现待核查入口，一键进入首个过占比问题并自动展开留/删对照与右侧同屏对照镜。
  await expect(page.getByTestId("atlas-attention-inbox")).toBeVisible();
  await page.getByTestId("atlas-start-guided-review").click();

  await expect(page.getByTestId("atlas-page")).toHaveAttribute("data-workspace", "review");
  await expect(page.getByTestId("atlas-review-workbench")).toHaveAttribute("data-subview", "split");
  await expect(page.getByTestId("atlas-proof-inspector")).toBeVisible();
  await expect(page.getByTestId("atlas-review-keep-n")).toBeVisible();

  const firstDrop = page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card").first();
  await firstDrop.hover();
  await expect(firstDrop).toContainText("相近保留：");
  await expect(page.locator('[data-testid="atlas-review-card"][data-ref-peer="true"]')).toHaveCount(1);

  const overDropCount = await page.getByTestId("atlas-split-drop").getByTestId("atlas-review-card").count();
  expect(overDropCount).toBeGreaterThan(1);

  // 切换到离群图队列：不丢失过占比簇的暂存决定，且离群队列不再渲染无意义的抽稀数字框。
  await page.locator('[data-testid="atlas-queue-item"][data-queue-id="outliers"]').click();
  await expect(page.getByTestId("atlas-review-keep-n")).toHaveCount(0);
  await expect(page.locator('[data-testid="atlas-queue-item"][data-queue-id="over:0"]')).toContainText(`−${overDropCount}`);

  // 在离群队列再标记 o1 待移除，底部确认按钮汇总跨队列全部暂存数并一次性提交。
  await page.getByTestId("atlas-review-card").first().locator("button").first().click();
  await expect(page.getByTestId("atlas-review-commit")).toContainText(`确认移除 ${overDropCount + 1} 张`);

  // 回到过占比簇进入 1v1 逐张大图审片，默认仅展示 1 张最佳参照图，点击「保留」自动推进到下一张。
  await page.locator('[data-testid="atlas-queue-item"][data-queue-id="over:0"]').click();
  await page.getByTestId("atlas-review-subview").locator('[data-value="compare"]').click();
  await expect(page.getByTestId("atlas-compare-deck")).toBeVisible();
  await expect(page.getByTestId("atlas-compare-peer")).toHaveCount(1);
  await expect(page.getByTestId("atlas-compare-counter")).toHaveText("1 / 12");
  await page.getByTestId("atlas-compare-keep").click();
  await expect(page.getByTestId("atlas-compare-counter")).toHaveText("2 / 12");

  await page.getByTestId("atlas-review-commit").click();
  await expect.poll(() => backend.removed.has("o1")).toBe(true);
});
