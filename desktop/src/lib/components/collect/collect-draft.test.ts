import { describe, expect, it } from "vitest";

import {
  clearCollectDraft,
  readCollectDraft,
  readCollectMemoryPages,
  writeCollectDraft,
  writeCollectMemoryPages,
  type CollectDraft,
  type DraftStorage,
} from "./collect-draft.ts";

function memoryStorage(): DraftStorage {
  const store = new Map<string, string>();
  return {
    getItem: (key) => store.get(key) ?? null,
    setItem: (key, value) => {
      store.set(key, value);
    },
    removeItem: (key) => {
      store.delete(key);
    },
  };
}

const sampleDraft: CollectDraft = {
  datasetId: "ds-1",
  input: "fkey",
  sites: ["danbooru", "pixiv"],
  chosenArtistId: 52796,
  lookups: [
    { sites: ["danbooru"], error: undefined, response: undefined },
    {
      sites: ["pixiv"],
      response: {
        resolved_mode: "keyword",
        artist: { id: 52796, name: "fkey" },
        sources: [
          {
            id: "pixiv:timeline:123",
            site: "pixiv",
            kind: "timeline",
            label: "Pixiv #123",
            unit_kind: "work",
            default_mode: "top_n",
          },
        ],
        site_statuses: [{ site: "pixiv", authorized: false, state: "required", summary: "" }],
        warnings: [],
      },
    },
  ],
  sources: [
    {
      id: "pixiv:timeline:123",
      site: "pixiv",
      kind: "timeline",
      label: "Pixiv #123",
      unit_kind: "work",
      default_mode: "top_n",
    },
  ],
  selections: {
    "pixiv:timeline:123": {
      enabled: true,
      mode: "top_n",
      topN: 50,
      pageStart: 1,
      pageEnd: 50,
      includedItems: {},
      excludedIds: [],
      anchorId: null,
    },
  },
  activeSourceId: "pixiv:timeline:123",
};

describe("collect draft persistence", () => {
  it("persists non-secret draft per dataset and filters unsettled lookups", () => {
    const storage = memoryStorage();
    writeCollectDraft(sampleDraft, storage);

    const restored = readCollectDraft("ds-1", storage);
    expect(restored).not.toBeNull();
    expect(restored?.input).toBe("fkey");
    expect(restored?.sites).toEqual(["danbooru", "pixiv"]);
    expect(restored?.chosenArtistId).toBe(52796);
    expect(restored?.lookups).toHaveLength(1);
    expect(restored?.lookups[0]?.sites).toEqual(["pixiv"]);
    expect(restored?.activeSourceId).toBe("pixiv:timeline:123");
    expect(readCollectDraft("ds-other", storage)).toBeNull();
  });

  it("drops empty drafts instead of overriding site prefs", () => {
    const storage = memoryStorage();
    writeCollectDraft(sampleDraft, storage);
    writeCollectDraft(
      {
        datasetId: "ds-1",
        input: "   ",
        sites: ["twitter"],
        lookups: [],
        sources: [],
        selections: {},
        activeSourceId: null,
      },
      storage,
    );
    expect(readCollectDraft("ds-1", storage)).toBeNull();
  });

  it("clears draft and resets in-flight loading state in memory cache", () => {
    const storage = memoryStorage();
    writeCollectDraft(sampleDraft, storage);
    writeCollectMemoryPages("ds-1", {
      "pixiv:timeline:123": { items: [], nextCursor: "", total: 10, loading: true, error: null },
    });

    expect(readCollectMemoryPages("ds-1")["pixiv:timeline:123"]?.loading).toBe(false);

    clearCollectDraft("ds-1", storage);
    expect(readCollectDraft("ds-1", storage)).toBeNull();
    expect(readCollectMemoryPages("ds-1")).toEqual({});
  });

  it("tolerates broken storage without throwing", () => {
    const broken: DraftStorage = {
      getItem() {
        throw new Error("denied");
      },
      setItem() {
        throw new Error("quota");
      },
      removeItem() {
        throw new Error("denied");
      },
    };
    expect(() => writeCollectDraft(sampleDraft, broken)).not.toThrow();
    expect(readCollectDraft("ds-1", broken)).toBeNull();
    expect(() => clearCollectDraft("ds-1", broken)).not.toThrow();
  });
});
