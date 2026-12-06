// 语义地图的场景：两种渲染器画同一份数据。
//
// 渲染器按对象身份判断哪些要重新上传：model 变了重传位置和颜色，flags 变了重传状态位，
// sprites（缩略图模式下要画的点）变了重建实例数据。页面只在这些东西真的变了时换新对象，
// 并且只在有变化时才请求重画，没有每帧循环。

import { FLAG_HIDDEN, type AtlasColorMode, type AtlasModel, type SpriteSheets } from "#lib/domain/atlas-model.ts";
import { pixelsPerUnit, screenToWorld, type Camera, type LodMode, type Viewport } from "#lib/domain/atlas-view.ts";

import { parseHexColor, type Rgb } from "../bench/sprites.ts";

export type { Rgb };

export interface SceneColors {
  readonly selected: Rgb;
  readonly drop: Rgb;
  readonly removed: Rgb;
  readonly outlier: Rgb;
  readonly placeholder: Rgb;
}

export interface AtlasScene {
  readonly model: AtlasModel;
  readonly flags: Uint8Array;
  readonly camera: Camera;
  readonly mode: LodMode;
  /** 可选逐点色板索引（用于时间轴/来源站点/风格核心距离着色）；省略时按 model.clusters 着色。 */
  readonly colorIndices?: Uint16Array;
  /** 缩略图模式下要画的点：已去掉隐藏的，按雪碧图编号排好，没有缩略图的排最后。点模式下为空。 */
  readonly sprites: Int32Array;
  /** 缩略图在屏幕上的边长（CSS 像素）。 */
  readonly spriteSize: number;
  /** 已加载的雪碧图；还没加载好时为 null，画占位方块。 */
  sheet(index: number): ImageBitmap | null;
  /** 有新的雪碧图加载完成时递增。 */
  readonly sheetsVersion: number;
  readonly palette: readonly Rgb[];
  readonly colors: SceneColors;
}

/** 簇的颜色：低饱和，避开金色（金色只给选中态）。簇编号超过调色板长度时循环使用。 */
export const CLUSTER_PALETTE_HEX = [
  "#8ea0c8",
  "#a6b3a0",
  "#c49a8a",
  "#a993c9",
  "#86b4c8",
  "#c98a7f",
  "#9cbfa8",
  "#b48fb0",
  "#c0b4a4",
  "#7fa3a8",
] as const;

/** 时间轴着色色阶：0 为未知时间，1..7 由早（冷蓝灰）到晚（暖陶土），严格避开金色。 */
export const ERA_PALETTE_HEX = [
  "#505663",
  "#647ca8",
  "#5f93a8",
  "#68a89d",
  "#8cb08b",
  "#b4a57b",
  "#c68f6f",
  "#c87368",
] as const;

/** 来源站点着色色板：danbooru / pixiv / twitter / exhentai / pawchive / other。 */
export const SITE_PALETTE_HEX = [
  "#7c98c9",
  "#6ab3a8",
  "#8aa7d8",
  "#b38fb8",
  "#99b38a",
  "#666d7a",
] as const;

/** 风格核心距离着色色阶：0 为未知，1..7 由画风核心（冷蓝）到偏离边缘（暗红），避开金色。 */
export const STYLE_DISTANCE_PALETTE_HEX = [
  "#505663",
  "#5e9cc2",
  "#6cada9",
  "#89b092",
  "#aba982",
  "#c29671",
  "#c97e68",
  "#c7675f",
] as const;

export const MAX_PALETTE = 12;

export const CLUSTER_PALETTE: readonly Rgb[] = CLUSTER_PALETTE_HEX.map((hex) => parseHexColor(hex)!);
export const ERA_PALETTE: readonly Rgb[] = ERA_PALETTE_HEX.map((hex) => parseHexColor(hex)!);
export const SITE_PALETTE: readonly Rgb[] = SITE_PALETTE_HEX.map((hex) => parseHexColor(hex)!);
export const STYLE_DISTANCE_PALETTE: readonly Rgb[] = STYLE_DISTANCE_PALETTE_HEX.map((hex) => parseHexColor(hex)!);

export interface AtlasColorLegendItem {
  readonly key: string;
  readonly label: string;
  readonly color: Rgb;
  readonly count?: number;
}

export interface AtlasColorOverlay {
  readonly mode: AtlasColorMode;
  readonly colorIndices: Uint16Array;
  readonly palette: readonly Rgb[];
  readonly legend: readonly AtlasColorLegendItem[];
}

export interface ColorOverlayProvenance {
  readonly published_at?: number | null;
  readonly site?: string | null;
}

const SITE_ORDER = ["danbooru", "pixiv", "twitter", "exhentai", "pawchive", "other"] as const;

function normalizeSiteBucket(raw: string | null | undefined): number {
  const site = (raw ?? "").trim().toLowerCase();
  if (!site) return 5;
  if (site === "danbooru") return 0;
  if (site === "pixiv") return 1;
  if (site === "twitter" || site === "x") return 2;
  if (site === "exhentai" || site === "e-hentai" || site === "ehentai") return 3;
  if (site === "pawchive") return 4;
  return 5;
}

/** 根据着色模式计算每个点的色板索引、对应调色板与图例，供 Canvas2D 与 WebGL2 共享。 */
export function buildColorOverlay(
  model: AtlasModel,
  mode: AtlasColorMode,
  options: {
    readonly provenanceByAsset?: Readonly<Record<string, ColorOverlayProvenance>>;
    readonly labels?: {
      readonly undated?: string;
      readonly otherSite?: string;
      readonly styleCore?: string;
      readonly styleFar?: string;
    };
  } = {},
): AtlasColorOverlay {
  if (mode === "cluster") {
    return { mode, colorIndices: model.clusters, palette: CLUSTER_PALETTE, legend: [] };
  }

  const prov = options.provenanceByAsset;
  const indices = new Uint16Array(model.count);

  if (mode === "era") {
    const times = new Float64Array(model.count);
    let minTs = Number.POSITIVE_INFINITY;
    let maxTs = Number.NEGATIVE_INFINITY;
    let datedCount = 0;
    for (let i = 0; i < model.count; i += 1) {
      let ts = model.publishedAt[i]!;
      if (!Number.isFinite(ts)) {
        const raw = prov?.[model.ids[i]!]?.published_at;
        if (typeof raw === "number" && Number.isFinite(raw) && raw > 0) {
          ts = raw > 1e11 ? Math.floor(raw / 1000) : Math.floor(raw);
        }
      }
      times[i] = ts;
      if (Number.isFinite(ts)) {
        datedCount += 1;
        if (ts < minTs) minTs = ts;
        if (ts > maxTs) maxTs = ts;
      }
    }
    const bins = ERA_PALETTE.length - 1;
    const span = maxTs - minTs;
    for (let i = 0; i < model.count; i += 1) {
      const ts = times[i]!;
      if (!Number.isFinite(ts)) {
        indices[i] = 0;
      } else if (span <= 0) {
        indices[i] = Math.ceil(bins / 2);
      } else {
        const ratio = (ts - minTs) / span;
        indices[i] = 1 + Math.min(bins - 1, Math.max(0, Math.floor(ratio * bins)));
      }
    }
    const legend: AtlasColorLegendItem[] = [];
    if (datedCount > 0) {
      const startYear = new Date(minTs * 1000).getUTCFullYear();
      const endYear = new Date(maxTs * 1000).getUTCFullYear();
      legend.push({ key: "early", label: String(startYear), color: ERA_PALETTE[1]! });
      if (endYear > startYear) {
        legend.push({ key: "mid", label: String(Math.round((startYear + endYear) / 2)), color: ERA_PALETTE[4]! });
      }
      legend.push({ key: "late", label: String(endYear), color: ERA_PALETTE[bins]! });
    }
    if (datedCount < model.count) {
      legend.push({
        key: "undated",
        label: options.labels?.undated ?? "Undated",
        color: ERA_PALETTE[0]!,
        count: model.count - datedCount,
      });
    }
    return { mode, colorIndices: indices, palette: ERA_PALETTE, legend };
  }

  if (mode === "site") {
    const counts = new Array<number>(SITE_ORDER.length).fill(0);
    for (let i = 0; i < model.count; i += 1) {
      const rawSite = model.sites[i] ?? prov?.[model.ids[i]!]?.site ?? null;
      const bucket = normalizeSiteBucket(rawSite);
      indices[i] = bucket;
      counts[bucket]! += 1;
    }
    const siteNames: Record<(typeof SITE_ORDER)[number], string> = {
      danbooru: "Danbooru",
      pixiv: "Pixiv",
      twitter: "X",
      exhentai: "ExHentai",
      pawchive: "Pawchive",
      other: options.labels?.otherSite ?? "Other",
    };
    const legend: AtlasColorLegendItem[] = [];
    SITE_ORDER.forEach((site, idx) => {
      if (counts[idx]! > 0) {
        legend.push({ key: site, label: siteNames[site], color: SITE_PALETTE[idx]!, count: counts[idx]! });
      }
    });
    return { mode, colorIndices: indices, palette: SITE_PALETTE, legend };
  }

  // mode === "style_distance"
  let minDist = Number.POSITIVE_INFINITY;
  let maxDist = Number.NEGATIVE_INFINITY;
  let validCount = 0;
  for (let i = 0; i < model.count; i += 1) {
    const d = model.styleDistance[i]!;
    if (Number.isFinite(d)) {
      validCount += 1;
      if (d < minDist) minDist = d;
      if (d > maxDist) maxDist = d;
    }
  }
  const bins = STYLE_DISTANCE_PALETTE.length - 1;
  const span = maxDist - minDist;
  for (let i = 0; i < model.count; i += 1) {
    const d = model.styleDistance[i]!;
    if (!Number.isFinite(d)) {
      indices[i] = 0;
    } else if (span <= 0) {
      indices[i] = 1;
    } else {
      const ratio = (d - minDist) / span;
      indices[i] = 1 + Math.min(bins - 1, Math.max(0, Math.floor(ratio * bins)));
    }
  }
  const legend: AtlasColorLegendItem[] = validCount
    ? [
        { key: "core", label: options.labels?.styleCore ?? "Core", color: STYLE_DISTANCE_PALETTE[1]! },
        { key: "far", label: options.labels?.styleFar ?? "Distant", color: STYLE_DISTANCE_PALETTE[bins]! },
      ]
    : [];
  return { mode, colorIndices: indices, palette: STYLE_DISTANCE_PALETTE, legend };
}

export function clusterColorIndex(cluster: number, paletteLength: number): number {
  return paletteLength > 0 ? cluster % paletteLength : 0;
}

export function rgbCss([r, g, b]: Rgb, alpha = 1): string {
  return alpha === 1 ? `rgb(${r} ${g} ${b})` : `rgb(${r} ${g} ${b} / ${alpha})`;
}

const COLOR_VARS: Readonly<Record<keyof SceneColors, readonly [string, string]>> = {
  selected: ["--gold", "#e6bd75"],
  drop: ["--danger", "#d77a6e"],
  removed: ["--line3", "#444a55"],
  outlier: ["--fg2", "#a19f99"],
  placeholder: ["--bg3", "#1e2127"],
};

/** 从设计令牌读颜色；读不到（测试、令牌缺失）时用默认值。 */
export function readSceneColors(read: (name: string) => string): SceneColors {
  const entries = Object.entries(COLOR_VARS).map(([key, [name, fallback]]) => [
    key,
    parseHexColor(read(name)) ?? parseHexColor(fallback)!,
  ]);
  return Object.fromEntries(entries) as unknown as SceneColors;
}

/** 雪碧图里第 `cell` 格的左上角和边长（像素）。 */
export function spriteSource(cell: number, sheets: Pick<SpriteSheets, "columns" | "cellSize">): [number, number, number] {
  return [(cell % sheets.columns) * sheets.cellSize, Math.floor(cell / sheets.columns) * sheets.cellSize, sheets.cellSize];
}

/** 缩略图模式的绘制顺序：去掉隐藏的点，按雪碧图编号稳定排序，没有缩略图的放最后。 */
export function spriteOrder(model: AtlasModel, flags: Uint8Array, indices: readonly number[]): Int32Array {
  const kept = indices.filter((index) => index >= 0 && index < model.count && !(flags[index]! & FLAG_HIDDEN));
  const sheetOf = (index: number) => {
    const sheet = model.sprites[index * 2]!;
    return sheet < 0 ? Number.MAX_SAFE_INTEGER : sheet;
  };
  kept.sort((a, b) => sheetOf(a) - sheetOf(b) || a - b);
  return Int32Array.from(kept);
}

/** 命中已绘制的方形图块（含占位图），从顶层往下找。 */
export function hitSprite(scene: Pick<AtlasScene, "model" | "camera" | "sprites" | "spriteSize">, viewport: Viewport, x: number, y: number): number {
  const { model, camera, sprites, spriteSize } = scene;
  const [wx, wy] = screenToWorld(camera, viewport, x, y);
  const half = spriteSize / (2 * pixelsPerUnit(camera, viewport));
  for (let i = sprites.length - 1; i >= 0; i -= 1) {
    const index = sprites[i]!;
    if (Math.abs(wx - model.positions[index * 2]!) <= half && Math.abs(wy - model.positions[index * 2 + 1]!) <= half) {
      return index;
    }
  }
  return -1;
}

/** `sprites` 里用到的雪碧图编号，升序。 */
export function neededSheets(model: AtlasModel, sprites: Int32Array): number[] {
  const sheets = new Set<number>();
  for (const index of sprites) {
    const sheet = model.sprites[index * 2]!;
    if (sheet >= 0) sheets.add(sheet);
  }
  return [...sheets].sort((a, b) => a - b);
}

export interface SheetRun {
  readonly sheet: number;
  readonly start: number;
  readonly count: number;
}

/** 按雪碧图分段：同一张图的点连续，一段一次绘制调用。sheet = -1 是没有缩略图的那段。 */
export function sheetRuns(model: AtlasModel, sprites: Int32Array): SheetRun[] {
  const runs: SheetRun[] = [];
  let start = 0;
  for (let position = 1; position <= sprites.length; position += 1) {
    const sheet = model.sprites[sprites[start]! * 2]!;
    if (position === sprites.length || model.sprites[sprites[position]! * 2]! !== sheet) {
      runs.push({ sheet, start, count: position - start });
      start = position;
    }
  }
  return runs;
}

/** 点模式下按颜色分组的下标，Canvas2D 每种颜色只 fill 一次。 */
export function colorGroups(
  model: AtlasModel,
  paletteLength: number,
  colorIndices?: Uint16Array,
): number[][] {
  const source = colorIndices ?? model.clusters;
  const groups: number[][] = Array.from({ length: Math.max(1, paletteLength) }, () => []);
  for (let index = 0; index < model.count; index += 1) {
    groups[clusterColorIndex(source[index] ?? 0, paletteLength)]!.push(index);
  }
  return groups;
}
