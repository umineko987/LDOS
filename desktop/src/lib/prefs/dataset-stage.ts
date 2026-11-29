// 每个数据集最近访问的阶段：只存在本机 localStorage，用于首页卡片和 `/datasets/[id]` 智能落点。

import { isOrderedStage, type OrderedStage } from "#lib/domain/funnel.ts";

import { browserStorage, type PreferenceStorage } from "./prefs.ts";

export const DATASET_STAGE_STORAGE_KEY = "ldos.dataset.stage";
export const MAX_DATASET_STAGE_ENTRIES = 200;

function readRaw(storage: PreferenceStorage | null): string | null {
  try {
    return storage?.getItem(DATASET_STAGE_STORAGE_KEY) ?? null;
  } catch {
    return null;
  }
}

function writeRaw(storage: PreferenceStorage | null, value: string): void {
  try {
    storage?.setItem(DATASET_STAGE_STORAGE_KEY, value);
  } catch {
    // 存储不可用（配额、受限隐私模式）时静默跳过。
  }
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** 解析并清洗已存储的 `{ datasetId: stage }` 映射，丢弃非法条目并限制最大条数。 */
export function parseDatasetStageMap(raw: string | null): Record<string, OrderedStage> {
  if (!raw) return {};
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return {};
  }
  if (!isPlainRecord(parsed)) return {};
  const valid: [string, OrderedStage][] = [];
  for (const [id, stage] of Object.entries(parsed)) {
    if (id.length > 0 && isOrderedStage(stage)) {
      valid.push([id, stage]);
    }
  }
  const bounded = valid.length > MAX_DATASET_STAGE_ENTRIES ? valid.slice(-MAX_DATASET_STAGE_ENTRIES) : valid;
  return Object.fromEntries(bounded);
}

export function readDatasetStage(
  datasetId: string,
  storage: PreferenceStorage | null = browserStorage(),
): OrderedStage | null {
  if (!datasetId) return null;
  const map = parseDatasetStageMap(readRaw(storage));
  return map[datasetId] ?? null;
}

export function writeDatasetStage(
  datasetId: string,
  stage: OrderedStage,
  storage: PreferenceStorage | null = browserStorage(),
): void {
  if (!datasetId || !isOrderedStage(stage)) return;
  const map = parseDatasetStageMap(readRaw(storage));
  delete map[datasetId];
  map[datasetId] = stage;
  const entries = Object.entries(map);
  const bounded = entries.length > MAX_DATASET_STAGE_ENTRIES ? entries.slice(-MAX_DATASET_STAGE_ENTRIES) : entries;
  writeRaw(storage, JSON.stringify(Object.fromEntries(bounded)));
}
