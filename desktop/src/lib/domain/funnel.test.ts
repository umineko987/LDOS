import { describe, expect, it } from "vitest";

import type { FunnelStage } from "#lib/api/queries/datasets.ts";

import {
  adjacentStage,
  attentionStages,
  DATASET_STAGES,
  isOrderedStage,
  landingStage,
  nextStage,
  outputBars,
  railEntries,
  railStages,
  STAGE_ORDER,
} from "./funnel.ts";

function stage(partial: Partial<FunnelStage> & Pick<FunnelStage, "stage">): FunnelStage {
  return {
    input: 0,
    output: 0,
    excluded: 0,
    approved: 0,
    input_digest: "",
    status: "idle",
    stale: false,
    last_run: null,
    ...partial,
  };
}

const FUNNEL: FunnelStage[] = [
  stage({ stage: "collect", input: 24, output: 22, excluded: 2 }),
  stage({ stage: "clean", input: 22, output: 20, excluded: 2, status: "succeeded" }),
  stage({ stage: "dedup", input: 20, output: 20, status: "succeeded", stale: true }),
  stage({ stage: "tag", input: 20, output: 20, status: "running" }),
  // 旧后端可能仍返回 review；不能再显示，也不能拦住进入导出。
  { ...stage({ stage: "tag", input: 20, output: 20, status: "failed" }), stage: "review" } as unknown as FunnelStage,
  stage({ stage: "export", input: 20, output: 20, status: "cancelled" }),
];

describe("railStages", () => {
  it("按固定顺序给出计数、去掉的张数和状态", () => {
    const stages = railStages(FUNNEL);
    expect(stages.map((item) => item.stage)).toEqual(["collect", "clean", "dedup", "tag", "export"]);
    expect(stages.map((item) => [item.output, item.removed, item.status])).toEqual([
      [22, 2, "done"],
      [20, 2, "done"],
      [20, 0, "stale"],
      [20, 0, "running"],
      [20, 0, "failed"],
    ]);
    expect(stages[0]!.ratio).toBeCloseTo(22 / 24);
  });

  it("后端缺段或没有数据时补空的 idle 段", () => {
    const stages = railStages([stage({ stage: "dedup", input: 3, output: 3 })]);
    expect(stages).toHaveLength(5);
    expect(stages[0]).toEqual({ stage: "collect", input: 0, output: 0, removed: 0, status: "idle", ratio: 0 });
    expect(stages[2]).toMatchObject({ output: 3, status: "idle", ratio: 1 });
    expect(railStages(undefined).every((item) => item.status === "idle" && item.ratio === 0)).toBe(true);
  });

  it("采集段在运行（扫描）时显示运行中", () => {
    expect(railStages([stage({ stage: "collect", input: 5, output: 5, status: "running" })])[0]!.status).toBe("running");
  });
});

describe("nextStage / attentionStages", () => {
  it("点进第一段没完成的", () => {
    expect(nextStage(railStages(FUNNEL))).toBe("dedup");
    expect(nextStage(railStages([]))).toBe("collect");
    const done = railStages(DATASET_STAGES.map((name) => stage({ stage: name, input: 1, output: 1, status: "succeeded" })));
    expect(nextStage(done)).toBe("export");
    expect(nextStage(done.map((item) => item.stage === "export" ? { ...item, status: "idle" } : item))).toBe("atlas");
    expect(nextStage(done.map((item) => item.stage === "export" ? { ...item, status: "running" } : item))).toBe("export");
  });

  it("列出运行中、需重跑和失败的段", () => {
    expect(attentionStages(railStages(FUNNEL)).map((item) => item.stage)).toEqual(["dedup", "tag", "export"]);
  });
});

describe("adjacentStage", () => {
  const order = ["a", "b", "c"] as const;
  it("前后循环", () => {
    expect(adjacentStage(order, "a", 1)).toBe("b");
    expect(adjacentStage(order, "c", 1)).toBe("a");
    expect(adjacentStage(order, "a", -1)).toBe("c");
  });
  it("不在列表里时从头或从尾开始", () => {
    expect(adjacentStage(order, null, 1)).toBe("a");
    expect(adjacentStage(order, null, -1)).toBe("c");
  });
  it("按 STAGE_ORDER 在六段（图谱在打标与导出之间）之间循环", () => {
    expect(STAGE_ORDER).toEqual(["collect", "clean", "dedup", "tag", "atlas", "export"]);
    expect(adjacentStage(STAGE_ORDER, "dedup", 1)).toBe("tag");
    expect(adjacentStage(STAGE_ORDER, "tag", 1)).toBe("atlas");
    expect(adjacentStage(STAGE_ORDER, "atlas", 1)).toBe("export");
    expect(adjacentStage(STAGE_ORDER, "atlas", -1)).toBe("tag");
    expect(adjacentStage(STAGE_ORDER, "export", 1)).toBe("collect");
    expect(adjacentStage(STAGE_ORDER, "collect", -1)).toBe("export");
  });
});

describe("railEntries", () => {
  it("把图谱插在打标和导出之间，且保持五段漏斗计数", () => {
    const entries = railEntries(railStages(FUNNEL));
    expect(entries.map((entry) => (entry.kind === "atlas" ? entry.stage : entry.item.stage))).toEqual([
      "collect",
      "clean",
      "dedup",
      "tag",
      "atlas",
      "export",
    ]);
    expect(entries[4]).toEqual({ kind: "atlas", stage: "atlas" });
  });
});

describe("landingStage", () => {
  it("优先回到合法的最近访问阶段", () => {
    expect(
      landingStage({
        remembered: "atlas",
        funnel: FUNNEL,
        memberCount: 24,
      }),
    ).toBe("atlas");
    expect(
      landingStage({
        remembered: "tag",
        memberCount: 0,
      }),
    ).toBe("tag");
    expect(isOrderedStage("atlas")).toBe(true);
    expect(isOrderedStage("review")).toBe(false);
  });

  it("忽略非法记忆值，空数据集或未加载漏斗回退到 collect", () => {
    expect(landingStage({ remembered: "review", memberCount: 10 })).toBe("collect");
    expect(landingStage({ remembered: null, funnel: FUNNEL, memberCount: 0 })).toBe("collect");
    expect(
      landingStage({
        funnel: [stage({ stage: "collect", input: 0, output: 0 }), stage({ stage: "dedup", status: "failed" })],
      }),
    ).toBe("collect");
    expect(landingStage({})).toBe("collect");
  });

  it("没有记忆阶段时根据漏斗关注项或下一段进入", () => {
    expect(landingStage({ funnel: FUNNEL })).toBe("dedup");
    expect(
      landingStage({
        funnel: [
          stage({ stage: "collect", input: 10, output: 10 }),
          stage({ stage: "clean", input: 10, output: 10, status: "idle" }),
          stage({ stage: "tag", input: 10, output: 10, status: "running" }),
        ],
      }),
    ).toBe("tag");
    expect(
      landingStage({
        funnel: [
          stage({ stage: "collect", input: 10, output: 10 }),
          stage({ stage: "clean", input: 10, output: 10, status: "succeeded" }),
        ],
      }),
    ).toBe("dedup");
    expect(
      landingStage({
        funnel: DATASET_STAGES.map((name) => stage({ stage: name, input: 4, output: 4, status: "succeeded" })),
      }),
    ).toBe("export");
  });

  it("未加载完整漏斗时可利用 stageOutputs 里的过期提示，否则回到 collect", () => {
    expect(
      landingStage({
        memberCount: 8,
        stageOutputs: [
          { stage: "collect", output: 8, stale: false },
          { stage: "clean", output: 6, stale: true },
        ],
      }),
    ).toBe("clean");
    expect(
      landingStage({
        memberCount: 8,
        stageOutputs: [{ stage: "collect", output: 8, stale: false }],
      }),
    ).toBe("collect");
  });
});

describe("outputBars", () => {
  it("按固定顺序补齐五段，比例相对成员总数", () => {
    const bars = outputBars(24, [
      { stage: "dedup", output: 18, stale: true },
      { stage: "collect", output: 22, stale: false },
    ]);
    expect(bars.map((bar) => bar.stage)).toEqual([...DATASET_STAGES]);
    expect(bars[0]).toEqual({ stage: "collect", output: 22, stale: false, ratio: 22 / 24 });
    expect(bars[2]).toEqual({ stage: "dedup", output: 18, stale: true, ratio: 18 / 24 });
    expect(bars[4]).toEqual({ stage: "export", output: 0, stale: false, ratio: 0 });
  });

  it("空数据集和异常计数不越界", () => {
    expect(outputBars(0, []).every((bar) => bar.ratio === 0)).toBe(true);
    expect(outputBars(2, [{ stage: "collect", output: 5, stale: false }])[0]!.ratio).toBe(1);
    expect(outputBars(2, [{ stage: "collect", output: -1, stale: false }])[0]!.output).toBe(0);
  });
});
