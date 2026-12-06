import { describe, expect, it } from "vitest";

import { buildAtlasModel, FLAG_HIDDEN, type AtlasResponse } from "#lib/domain/atlas-model.ts";

import {
  buildColorOverlay,
  CLUSTER_PALETTE,
  CLUSTER_PALETTE_HEX,
  clusterColorIndex,
  colorGroups,
  ERA_PALETTE_HEX,
  hitSprite,
  MAX_PALETTE,
  neededSheets,
  readSceneColors,
  rgbCss,
  sheetRuns,
  SITE_PALETTE_HEX,
  spriteOrder,
  spriteSource,
  STYLE_DISTANCE_PALETTE_HEX,
} from "./scene.ts";

const model = buildAtlasModel({
  dataset_id: "d1",
  status: "ready",
  availability: { available: true, reason: "" },
  cached: false,
  stale: false,
  current_digest: "x",
  delta: { added: 0, changed: 0, removed_asset_ids: [] },
  items: [
    { asset_id: "a", x: 0, y: 0, cluster: 0, outlier: 0, sprite: [1, 0] },
    { asset_id: "b", x: 0, y: 0, cluster: 11, outlier: 0, sprite: null },
    { asset_id: "c", x: 0, y: 0, cluster: 2, outlier: 0, sprite: [0, 3] },
    { asset_id: "d", x: 0, y: 0, cluster: 1, outlier: 0, sprite: [1, 2] },
  ],
  sprites: { format: "webp", sheet_size: 128, cell_size: 64, columns: 2, per_sheet: 4, urls: ["/s/0", "/s/1"] },
} satisfies AtlasResponse);

describe("atlas scene", () => {
  it("调色板不含金色，簇编号循环取色", () => {
    expect(CLUSTER_PALETTE).toHaveLength(CLUSTER_PALETTE_HEX.length);
    expect(CLUSTER_PALETTE.length).toBeLessThanOrEqual(MAX_PALETTE);
    expect(CLUSTER_PALETTE_HEX).not.toContain("#e6bd75");
    expect(clusterColorIndex(11, 10)).toBe(1);
    expect(clusterColorIndex(3, 0)).toBe(0);
    expect(rgbCss([1, 2, 3])).toBe("rgb(1 2 3)");
    expect(rgbCss([1, 2, 3], 0.5)).toBe("rgb(1 2 3 / 0.5)");
  });

  it("从令牌读场景颜色，读不到时用默认值", () => {
    const colors = readSceneColors((name) => (name === "--gold" ? " #ffffff " : ""));
    expect(colors.selected).toEqual([255, 255, 255]);
    expect(colors.drop).toEqual([215, 122, 110]);
    expect(Object.keys(colors).sort()).toEqual(["drop", "outlier", "placeholder", "removed", "selected"]);
  });

  it("格子位置", () => {
    expect(spriteSource(3, { columns: 2, cellSize: 64 })).toEqual([64, 64, 64]);
    expect(spriteSource(0, { columns: 32, cellSize: 64 })).toEqual([0, 0, 64]);
  });

  it("缩略图按雪碧图排序并分段，去掉隐藏的点", () => {
    const flags = new Uint8Array(model.count);
    flags[3] = FLAG_HIDDEN;
    const order = spriteOrder(model, flags, [0, 1, 2, 3, 9]);
    expect([...order]).toEqual([2, 0, 1]);
    expect(neededSheets(model, order)).toEqual([0, 1]);
    expect(sheetRuns(model, order)).toEqual([
      { sheet: 0, start: 0, count: 1 },
      { sheet: 1, start: 1, count: 1 },
      { sheet: -1, start: 2, count: 1 },
    ]);
    expect(sheetRuns(model, new Int32Array(0))).toEqual([]);
    expect(sheetRuns(model, spriteOrder(model, new Uint8Array(model.count), [0, 3]))).toEqual([{ sheet: 1, start: 0, count: 2 }]);
  });

  it("缩略图命中方形角落与顶层可见图，不选被隐藏的图", () => {
    const flags = Uint8Array.of(0, FLAG_HIDDEN, 0, 0);
    const viewport = { width: 100, height: 100 };
    const scene = { model, camera: { x: 0, y: 0, k: 3 }, sprites: spriteOrder(model, flags, [0, 1, 2, 3]), spriteSize: 20 };
    expect(hitSprite(scene, viewport, 50, 50)).toBe(3);
    expect(hitSprite(scene, viewport, 59, 59)).toBe(3);
    expect(hitSprite(scene, viewport, 61, 59)).toBe(-1);
  });

  it("点模式按颜色分组", () => {
    expect(colorGroups(model, 10)).toEqual([[0], [1, 3], [2], [], [], [], [], [], [], []]);
    expect(colorGroups(model, 0)).toEqual([[0, 1, 2, 3]]);
  });

  it("着色叠层（时间轴 / 来源站点 / 风格核心距离）严格避开金色且色板不超过 MAX_PALETTE", () => {
    for (const hexes of [ERA_PALETTE_HEX, SITE_PALETTE_HEX, STYLE_DISTANCE_PALETTE_HEX]) {
      expect(hexes.length).toBeLessThanOrEqual(MAX_PALETTE);
      expect(hexes).not.toContain("#e6bd75");
    }
    const rich = buildAtlasModel({
      dataset_id: "d1",
      status: "ready",
      availability: { available: true, reason: "" },
      cached: false,
      stale: false,
      current_digest: "x",
      delta: { added: 0, changed: 0, removed_asset_ids: [] },
      items: [
        { asset_id: "a", x: 0, y: 0, cluster: 0, outlier: 0, published_at: 1609459200, site: "danbooru", style_centroid_distance: 0.1 },
        { asset_id: "b", x: 1, y: 0, cluster: 1, outlier: 0, published_at: 1735689600, site: "pixiv", style_centroid_distance: 0.8 },
        { asset_id: "c", x: 2, y: 0, cluster: 2, outlier: 0, published_at: null, site: null, style_centroid_distance: null },
      ],
    });
    const era = buildColorOverlay(rich, "era");
    expect(era.colorIndices[0]).toBe(1);
    expect(era.colorIndices[1]).toBe(era.palette.length - 1);
    expect(era.colorIndices[2]).toBe(0);
    expect(era.legend.map((l) => l.key)).toEqual(["early", "mid", "late", "undated"]);

    const site = buildColorOverlay(rich, "site", { provenanceByAsset: { c: { site: "twitter" } } });
    expect([...site.colorIndices]).toEqual([0, 1, 2]);
    expect(site.legend).toHaveLength(3);

    const style = buildColorOverlay(rich, "style_distance");
    expect(style.colorIndices[0]).toBe(1);
    expect(style.colorIndices[1]).toBe(style.palette.length - 1);
    expect(style.colorIndices[2]).toBe(0);
    expect(colorGroups(rich, style.palette.length, style.colorIndices)[0]).toEqual([2]);
  });
});
