import type { CollectResolveResponse } from "#lib/api/queries/collect.ts";
import type { CollectBrowseItem, CollectSourceSpec, SourceSelectionState } from "#lib/domain/collect-range.ts";
import { normalizeCollectSites, type CollectSite } from "#lib/prefs/prefs.ts";

export interface CollectDraftLookup {
  readonly sites: CollectSite[];
  readonly response?: CollectResolveResponse;
  readonly error?: string;
}

export interface CollectSourcePageCache {
  readonly items: readonly CollectBrowseItem[];
  readonly nextCursor: string;
  readonly total: number | null;
  readonly loading: boolean;
  readonly error: string | null;
}

export interface CollectDraft {
  readonly datasetId: string;
  readonly input: string;
  readonly sites: readonly CollectSite[];
  readonly chosenArtistId?: number;
  readonly lookups: readonly CollectDraftLookup[];
  readonly sources: readonly CollectSourceSpec[];
  readonly selections: Readonly<Record<string, SourceSelectionState>>;
  readonly activeSourceId: string | null;
}

export type DraftStorage = Pick<Storage, "getItem" | "setItem" | "removeItem">;

export const COLLECT_DRAFT_STORAGE_KEY = "ldos.collect.drafts.v1";
const MAX_STORED_DATASETS = 6;
const MAX_MEMORY_PAGE_CACHES = 3;

const memoryPagesByDataset = new Map<string, Readonly<Record<string, CollectSourcePageCache>>>();

function defaultStorage(): DraftStorage | null {
  try {
    return globalThis.sessionStorage ?? null;
  } catch {
    return null;
  }
}

function readAllDrafts(storage: DraftStorage | null): Record<string, CollectDraft> {
  if (!storage) return {};
  try {
    const raw = storage.getItem(COLLECT_DRAFT_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    return parsed as Record<string, CollectDraft>;
  } catch {
    return {};
  }
}

function writeAllDrafts(storage: DraftStorage | null, drafts: Record<string, CollectDraft>): void {
  if (!storage) return;
  try {
    const entries = Object.entries(drafts);
    if (entries.length === 0) {
      storage.removeItem(COLLECT_DRAFT_STORAGE_KEY);
      return;
    }
    const trimmed = entries.slice(-MAX_STORED_DATASETS);
    storage.setItem(COLLECT_DRAFT_STORAGE_KEY, JSON.stringify(Object.fromEntries(trimmed)));
  } catch {
    // Ignore storage quota / privacy mode failures.
  }
}

function settledLookups(lookups: readonly CollectDraftLookup[]): CollectDraftLookup[] {
  return lookups
    .filter((group) => group.response !== undefined || group.error !== undefined)
    .map((group) => ({
      sites: [...group.sites],
      ...(group.response !== undefined ? { response: group.response } : {}),
      ...(group.error !== undefined ? { error: group.error } : {}),
    }));
}

function isEmptyDraft(draft: Pick<CollectDraft, "input" | "lookups" | "sources">): boolean {
  return draft.input.trim() === "" && draft.sources.length === 0 && draft.lookups.length === 0;
}

/** Read non-secret online collection draft for a dataset, returning null if absent or invalid. */
export function readCollectDraft(
  datasetId: string,
  storage: DraftStorage | null = defaultStorage(),
): CollectDraft | null {
  if (!datasetId) return null;
  const all = readAllDrafts(storage);
  const raw = all[datasetId];
  if (!raw || raw.datasetId !== datasetId) return null;
  const lookups = Array.isArray(raw.lookups) ? settledLookups(raw.lookups) : [];
  const sources = Array.isArray(raw.sources) ? raw.sources : [];
  const input = typeof raw.input === "string" ? raw.input : "";
  if (isEmptyDraft({ input, lookups, sources })) return null;
  const selections = raw.selections && typeof raw.selections === "object" ? raw.selections : {};
  const activeSourceId =
    typeof raw.activeSourceId === "string" && sources.some((s) => s.id === raw.activeSourceId)
      ? raw.activeSourceId
      : null;
  return {
    datasetId,
    input,
    sites: normalizeCollectSites(raw.sites),
    ...(typeof raw.chosenArtistId === "number" ? { chosenArtistId: raw.chosenArtistId } : {}),
    lookups,
    sources,
    selections,
    activeSourceId,
  };
}

/** Persist lightweight non-secret draft context for a dataset. */
export function writeCollectDraft(
  draft: CollectDraft,
  storage: DraftStorage | null = defaultStorage(),
): void {
  if (!draft.datasetId) return;
  const all = readAllDrafts(storage);
  const settled = settledLookups(draft.lookups);
  if (isEmptyDraft({ input: draft.input, lookups: settled, sources: draft.sources })) {
    if (Object.hasOwn(all, draft.datasetId)) {
      delete all[draft.datasetId];
      writeAllDrafts(storage, all);
    }
    return;
  }
  // Re-insert so the most recently edited dataset stays last for LRU trimming.
  delete all[draft.datasetId];
  all[draft.datasetId] = {
    datasetId: draft.datasetId,
    input: draft.input,
    sites: normalizeCollectSites(draft.sites),
    ...(typeof draft.chosenArtistId === "number" ? { chosenArtistId: draft.chosenArtistId } : {}),
    lookups: settled,
    sources: [...draft.sources],
    selections: { ...draft.selections },
    activeSourceId: draft.activeSourceId,
  };
  writeAllDrafts(storage, all);
}

/** Remove draft and cached browse pages for a dataset (e.g. after successful submit). */
export function clearCollectDraft(
  datasetId: string,
  storage: DraftStorage | null = defaultStorage(),
): void {
  memoryPagesByDataset.delete(datasetId);
  if (!datasetId) return;
  const all = readAllDrafts(storage);
  if (Object.hasOwn(all, datasetId)) {
    delete all[datasetId];
    writeAllDrafts(storage, all);
  }
}

/** Read in-memory browse page cache for SPA back-navigation within the same tab. */
export function readCollectMemoryPages(
  datasetId: string,
): Record<string, CollectSourcePageCache> {
  const cached = memoryPagesByDataset.get(datasetId);
  if (!cached) return {};
  const result: Record<string, CollectSourcePageCache> = {};
  for (const [sourceId, page] of Object.entries(cached)) {
    // Never restore an in-flight loading flag across mount boundaries.
    result[sourceId] = page.loading ? { ...page, loading: false } : page;
  }
  return result;
}

/** Save in-memory browse page cache for SPA back-navigation. */
export function writeCollectMemoryPages(
  datasetId: string,
  pages: Readonly<Record<string, CollectSourcePageCache>>,
): void {
  if (!datasetId) return;
  if (Object.keys(pages).length === 0) {
    memoryPagesByDataset.delete(datasetId);
    return;
  }
  memoryPagesByDataset.delete(datasetId);
  memoryPagesByDataset.set(datasetId, pages);
  while (memoryPagesByDataset.size > MAX_MEMORY_PAGE_CACHES) {
    const oldest = memoryPagesByDataset.keys().next().value;
    if (oldest === undefined) break;
    memoryPagesByDataset.delete(oldest);
  }
}
