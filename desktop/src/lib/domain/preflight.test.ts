import { describe, expect, it } from "vitest";

import {
  aspectBucketFor,
  auditCaptions,
  auditResolution,
  buildPreflightReport,
  estimateClipTokens,
  isLowResolution,
  recommendRepeats,
  type PreflightMember,
} from "./preflight.ts";

describe("aspectBucketFor & isLowResolution", () => {
  it("将常见训练集比例归入对应桶，极端与无效比例归入 extreme / unknown", () => {
    expect(aspectBucketFor(1024, 1024)).toBe("1:1");
    expect(aspectBucketFor(832, 1216)).toBe("2:3");
    expect(aspectBucketFor(1216, 832)).toBe("3:2");
    expect(aspectBucketFor(800, 1000)).toBe("4:5");
    expect(aspectBucketFor(1000, 800)).toBe("5:4");
    expect(aspectBucketFor(1920, 1080)).toBe("16:9");
    expect(aspectBucketFor(1080, 1920)).toBe("9:16");
    expect(aspectBucketFor(512, 1600)).toBe("extreme");
    expect(aspectBucketFor(0, 1024)).toBe("unknown");
    expect(aspectBucketFor(-10, 10)).toBe("unknown");
  });

  it("按短边 < 768 或总像素 < 512*512 识别低分图", () => {
    expect(isLowResolution(832, 1216)).toBe(false);
    expect(isLowResolution(768, 768)).toBe(false);
    expect(isLowResolution(640, 960)).toBe(true);
    expect(isLowResolution(500, 500)).toBe(true);
    expect(isLowResolution(0, 0)).toBe(true);
  });
});

describe("auditResolution", () => {
  it("计算长宽比分布、最小/中位分辨率与低分图列表", () => {
    const members: PreflightMember[] = [
      { asset_id: "a1", name: "a1.png", relative_path: "a1.png", width: 832, height: 1216 },
      { asset_id: "a2", name: "a2.png", relative_path: "a2.png", width: 1024, height: 1024 },
      { asset_id: "a3", name: "a3.png", relative_path: "sub/a3.png", width: 512, height: 768 },
      { asset_id: "a4", name: "a4.png", relative_path: "a4.png", width: 0, height: 0 },
    ];
    const audit = auditResolution(members);
    expect(audit.total).toBe(4);
    expect(audit.validCount).toBe(3);
    expect(audit.minWidth).toBe(512);
    expect(audit.minHeight).toBe(768);
    expect(audit.minShortSide).toBe(512);
    expect(audit.medianWidth).toBe(832);
    expect(audit.medianHeight).toBe(1024);
    expect(audit.medianShortSide).toBe(832);
    expect(audit.lowRes.map((item) => item.asset_id)).toEqual(["a4", "a3"]);
    expect(audit.buckets.map((bucket) => [bucket.key, bucket.count])).toEqual([
      ["1:1", 1],
      ["2:3", 2],
      ["unknown", 1],
    ]);
  });

  it("空集合与偶数项正确计算中位数", () => {
    expect(auditResolution([])).toMatchObject({
      total: 0,
      validCount: 0,
      minShortSide: null,
      medianShortSide: null,
      lowRes: [],
      buckets: [],
    });

    const even = auditResolution([
      { asset_id: "1", name: "1.png", relative_path: "1.png", width: 800, height: 1000 },
      { asset_id: "2", name: "2.png", relative_path: "2.png", width: 1000, height: 1000 },
    ]);
    expect(even.medianShortSide).toBe(900);
  });
});

describe("estimateClipTokens & auditCaptions", () => {
  it("估算 CLIP token 并识别空/过短/超75/缺触发词/脏标签", () => {
    expect(estimateClipTokens([])).toBe(0);
    expect(estimateClipTokens(["   "])).toBe(0);
    expect(estimateClipTokens(["sks", "1girl", "solo"])).toBe(5);

    const longTags = Array.from({ length: 42 }, (_, index) => `descriptive_tag_${index}`);
    expect(estimateClipTokens(longTags)).toBeGreaterThan(75);

    const audit = auditCaptions(
      [
        { asset_id: "1", name: "1.png", state: "blank", tags: [] },
        { asset_id: "2", name: "2.png", state: "normal", tags: ["1girl", "watermark"] },
        { asset_id: "3", name: "3.png", state: "normal", tags: ["sks", ...longTags] },
        { asset_id: "4", name: "4.png", state: "normal", tags: ["watermark", "patreon_username"] },
      ],
      {
        triggerWord: "sks",
        pinTrigger: false,
        blacklist: ["patreon_username"],
      },
    );

    expect(audit.empty.map((item) => item.asset_id)).toEqual(["1"]);
    expect(audit.short.map((item) => item.asset_id)).toEqual(["2", "4"]);
    expect(audit.overTokenLimit.map((item) => item.asset_id)).toEqual(["3"]);
    expect(audit.missingTrigger.map((item) => item.asset_id)).toEqual(["1", "2", "4"]);
    expect(audit.dirtyTags).toEqual([{ tag: "watermark", count: 2 }]);
    expect(audit.maxTokens).toBeGreaterThan(75);
  });

  it("黑名单清空整条 caption 时计为空标注，开启 pinTrigger 时不报缺触发词", () => {
    const audit = auditCaptions(
      [{ asset_id: "1", name: "1.png", state: "normal", tags: ["watermark"] }],
      { triggerWord: "sks", pinTrigger: true, blacklist: "watermark" },
    );
    expect(audit.empty.map((item) => item.asset_id)).toEqual(["1"]);
    expect(audit.missingTrigger).toEqual([]);
    expect(audit.dirtyTags).toEqual([]);
  });
});

describe("recommendRepeats & buildPreflightReport", () => {
  it("依据 kind 和存活图数计算推荐 repeats 与每 epoch 步数并限幅到 [1, 100]", () => {
    expect(recommendRepeats("character", 30, 10)).toMatchObject({
      recommendedRepeats: 10,
      currentStepsPerEpoch: 300,
      recommendedStepsPerEpoch: 300,
      targetRange: [200, 400],
    });
    expect(recommendRepeats("style", 30, 10)).toMatchObject({
      recommendedRepeats: 20,
      recommendedStepsPerEpoch: 600,
      targetRange: [400, 800],
    });
    expect(recommendRepeats("concept", 2, 10).recommendedRepeats).toBe(100);
    expect(recommendRepeats("character", 1000, 10).recommendedRepeats).toBe(1);
    expect(recommendRepeats("character", 0, 0)).toMatchObject({
      recommendedRepeats: 10,
      currentRepeats: 10,
      currentStepsPerEpoch: 0,
    });
  });

  it("综合输出 ready / attention / warning 状态", () => {
    const clean = buildPreflightReport({
      kind: "character",
      members: [{ asset_id: "1", name: "1.png", relative_path: "1.png", width: 1024, height: 1024 }],
      captions: [{ asset_id: "1", name: "1.png", state: "normal", tags: ["sks", "1girl", "solo"] }],
      triggerWord: "sks",
      pinTrigger: true,
    });
    expect(clean.status).toBe("ready");

    const attention = buildPreflightReport({
      kind: "style",
      members: [{ asset_id: "1", name: "1.png", relative_path: "1.png", width: 512, height: 512 }],
      captions: [{ asset_id: "1", name: "1.png", state: "normal", tags: ["1girl", "solo", "smile"] }],
    });
    expect(attention.status).toBe("attention");

    const warning = buildPreflightReport({
      kind: "concept",
      members: [{ asset_id: "1", name: "1.png", relative_path: "1.png", width: 1024, height: 1024 }],
      captions: [{ asset_id: "1", name: "1.png", state: "blank", tags: [] }],
      sampledCap: true,
    });
    expect(warning.status).toBe("warning");
    expect(warning.sampledCap).toBe(true);
  });
});
