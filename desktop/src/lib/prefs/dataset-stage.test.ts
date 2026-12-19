import { describe, expect, it } from "vitest";

import { STAGE_ORDER } from "#lib/domain/funnel.ts";
import {
  DATASET_STAGE_STORAGE_KEY,
  MAX_DATASET_STAGE_ENTRIES,
  parseDatasetStageMap,
  readDatasetStage,
  writeDatasetStage,
} from "./dataset-stage.ts";
import type { PreferenceStorage } from "./prefs.ts";

function memoryStorage(initial: Record<string, string> = {}) {
  const values = new Map(Object.entries(initial));
  const storage: PreferenceStorage = {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => {
      values.set(key, value);
    },
  };
  return { storage, values };
}

const broken: PreferenceStorage = {
  getItem: () => {
    throw new Error("denied");
  },
  setItem: () => {
    throw new Error("quota");
  },
};

describe("dataset stage persistence", () => {
  it("parses valid maps and drops corrupt or unknown entries", () => {
    expect(parseDatasetStageMap(null)).toEqual({});
    expect(parseDatasetStageMap("not-json")).toEqual({});
    expect(parseDatasetStageMap('["collect"]')).toEqual({});
    expect(
      parseDatasetStageMap(
        JSON.stringify({
          "": "collect",
          ds1: "atlas",
          ds2: "review",
          ds3: "tag",
          ds4: 123,
        }),
      ),
    ).toEqual({ ds1: "atlas", ds3: "tag" });
  });

  it("writes and reads remembered stages per dataset", () => {
    const { storage, values } = memoryStorage();
    expect(readDatasetStage("ds1", storage)).toBeNull();
    expect(readDatasetStage("", storage)).toBeNull();

    writeDatasetStage("ds1", "atlas", storage);
    writeDatasetStage("ds2", "export", storage);
    writeDatasetStage("", "collect", storage);
    writeDatasetStage("ds3", "invalid" as never, storage);

    expect(readDatasetStage("ds1", storage)).toBe("atlas");
    expect(readDatasetStage("ds2", storage)).toBe("export");
    expect(readDatasetStage("ds3", storage)).toBeNull();
    expect(JSON.parse(values.get(DATASET_STAGE_STORAGE_KEY)!)).toEqual({ ds1: "atlas", ds2: "export" });
    expect(STAGE_ORDER).toEqual(["collect", "clean", "dedup", "tag", "atlas", "export"]);
    for (const stage of STAGE_ORDER) {
      writeDatasetStage("ds-order", stage, storage);
      expect(readDatasetStage("ds-order", storage)).toBe(stage);
    }
  });

  it("bounds stored entries and refreshes LRU order on revisit", () => {
    const { storage, values } = memoryStorage();
    for (let index = 0; index < MAX_DATASET_STAGE_ENTRIES + 5; index += 1) {
      writeDatasetStage(`ds-${index}`, "clean", storage);
    }
    const stored = JSON.parse(values.get(DATASET_STAGE_STORAGE_KEY)!);
    expect(Object.keys(stored)).toHaveLength(MAX_DATASET_STAGE_ENTRIES);
    expect(readDatasetStage("ds-0", storage)).toBeNull();
    expect(readDatasetStage(`ds-${MAX_DATASET_STAGE_ENTRIES + 4}`, storage)).toBe("clean");

    // Re-visiting ds-5 moves it to the end so a subsequent insert evicts ds-6 instead.
    writeDatasetStage("ds-5", "tag", storage);
    writeDatasetStage("ds-new", "export", storage);
    expect(readDatasetStage("ds-5", storage)).toBe("tag");
    expect(readDatasetStage("ds-6", storage)).toBeNull();
    expect(readDatasetStage("ds-new", storage)).toBe("export");
  });

  it("handles missing or throwing localStorage safely", () => {
    expect(readDatasetStage("ds1", null)).toBeNull();
    expect(readDatasetStage("ds1", broken)).toBeNull();
    expect(() => writeDatasetStage("ds1", "dedup", null)).not.toThrow();
    expect(() => writeDatasetStage("ds1", "dedup", broken)).not.toThrow();
  });
});
