import { describe, expect, it } from "vitest";

import { parentPath, sectionOf, stageOf, STAGES } from "./routes.ts";

describe("nav routes", () => {
  it("阶段顺序把图谱放在打标与导出之间", () => {
    expect(STAGES).toEqual(["collect", "clean", "dedup", "tag", "atlas", "export"]);
  });
  it("把路由归到侧栏分区", () => {
    expect(sectionOf("/")).toBe("datasets");
    expect(sectionOf("/datasets/[id]/tag")).toBe("datasets");
    expect(sectionOf("/library")).toBe("library");
    expect(sectionOf("/library/[sourceId]/[[directoryId]]")).toBe("library");
    expect(sectionOf("/library/trash")).toBe("library");
    expect(sectionOf("/jobs/crawls/[batchId]")).toBe("jobs");
    expect(sectionOf("/settings/diagnostics")).toBe("settings");
    expect(sectionOf("/dev/gfx")).toBe("dev");
    expect(sectionOf("/libraryx")).toBeNull();
    expect(sectionOf(null)).toBeNull();
  });

  it("识别数据集阶段", () => {
    expect(stageOf("/datasets/[id]/atlas")).toBe("atlas");
    expect(stageOf("/datasets/[id]/collect/online")).toBe("collect");
    expect(stageOf("/datasets/[id]/collect/subscriptions")).toBe("collect");
    expect(stageOf("/datasets/[id]/review")).toBeNull();
    expect(stageOf("/datasets/[id]/unknown")).toBeNull();
    expect(stageOf("/jobs")).toBeNull();
    expect(stageOf(null)).toBeNull();
  });

  it("算出上一级", () => {
    expect(parentPath("/datasets/[id]/export", { id: "d1" })).toBe("/");
    expect(parentPath("/datasets/[id]/collect/online", { id: "d 1" })).toBe("/datasets/d%201/collect");
    expect(parentPath("/datasets/[id]/collect/subscriptions", { id: "d 1" })).toBe("/datasets/d%201/collect");
    expect(parentPath("/library/[sourceId]/[[directoryId]]", { sourceId: "s 1", directoryId: "7" })).toBe(
      "/library/s%201",
    );
    expect(parentPath("/library/[sourceId]/[[directoryId]]", { sourceId: "s1" })).toBe("/library");
    expect(parentPath("/library/trash", {})).toBe("/library");
    expect(parentPath("/jobs/crawls/[batchId]", { batchId: "b1" })).toBe("/jobs");
    expect(parentPath(null, {})).toBe("/");
    for (const top of ["/", "/library", "/jobs", "/settings/network", "/dev/gfx"]) {
      expect(parentPath(top, {})).toBeNull();
    }
  });
});
