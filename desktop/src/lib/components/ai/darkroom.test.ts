import { describe, expect, it } from "vitest";
import {
  budget,
  centerCrop,
  dragCrop,
  editTarget,
  moveCrop,
  observerFor,
  placement,
  ratios,
  type Member,
} from "./darkroom.ts";
import type { Provider } from "./model.ts";

describe("crop geometry", () => {
  const size = { width: 1131, height: 1769 };
  it("anchors all eight ratios at integer pixels within the oriented source", () => {
    for (const ratio of ratios) {
      const rects = [
        centerCrop(size, ratio),
        dragCrop({ x: 510, y: 1220 }, { x: -7, y: -5 }, size, ratio),
        dragCrop({ x: 10, y: 90 }, { x: 1129, y: 1290 }, size, ratio, "se"),
      ];
      for (const b of rects) {
        expect(Object.values(b).every(Number.isInteger)).toBe(true);
        expect(
          b.width > 0 &&
            b.height > 0 &&
            b.x >= 0 &&
            b.y >= 0 &&
            b.x + b.width <= size.width &&
            b.y + b.height <= size.height,
        ).toBe(true);
        const [x, y] = ratio.split(":").map(Number);
        if (ratio !== "free") expect(b.width * y!).toBe(b.height * x!);
        expect(moveCrop(b, size, 5000, -4000)).toEqual({ ...b, x: size.width - b.width, y: 0 });
      }
    }
  });
  it("keeps crops at their source origin and never stretches external saves", () => {
    const crop = { x: 78, y: 300, width: 400, height: 500 };
    expect(placement(size, { width: 400, height: 500 }, crop).child).toEqual(crop);
    const bigger = placement(size, { width: 2000, height: 1000 });
    expect(bigger.parent.x).toBe(434);
    expect(bigger.child.y).toBe(384);
  });
});
describe("private repair plans", () => {
  const image = {
    id: "i",
    model: "i",
    unit_price: 0.25,
    capabilities: ["image_edit"],
    defaults: [],
  } as unknown as Provider;
  const vision = {
    id: "v",
    model: "v",
    can_observe: true,
    unit_price: 0.02,
    capabilities: ["text"],
    defaults: ["text"],
  } as unknown as Provider;
  const a = { asset_id: "a", revision: 5, content_version: 8 } as Member;
  const mask = { feather: 3, strokes: [{ kind: "invert" as const }] };
  it("counts one locator per unmarked image and one observer per allowed edit", () => {
    const targets = [
      editTarget(a),
      editTarget({ ...a, asset_id: "b" }, { whole: false, mask }),
      editTarget({ ...a, asset_id: "c" }, { whole: true, mask }),
    ];
    expect(targets[2]?.selection).toBeUndefined();
    expect(budget(targets, 2, image, vision)).toMatchObject({ edits: 6, checks: 7, whole: 1, maxRequests: 13 });
    expect(budget(targets, 999, image)).toMatchObject({ maxRounds: 1, checks: 0, maxRequests: 3 });
    expect(budget(targets, 999, image, vision).maxRounds).toBe(3);
  });
  it("never treats the default text profile as permission to share images", () => {
    const local = { ...image, local: true, revision: 1 };
    const cloud = { ...vision, local: false, revision: 3 };
    const both = { ...local, can_observe: true };
    expect(observerFor([local, cloud], local)).toBeUndefined();
    expect(observerFor([both, cloud], both)).toBe(both);
    expect(observerFor([both, cloud], both, null)).toBeUndefined();
    expect(observerFor([local, cloud], local, cloud)).toBe(cloud);
    expect(observerFor([local, { ...cloud, revision: 4 }], local, cloud)).toBeUndefined();
    expect(observerFor([local, { ...cloud, needs_key: true, has_key: false }], local, cloud)).toBeUndefined();
    expect(observerFor([local, { ...cloud, can_observe: false }], local, cloud)).toBeUndefined();
    expect(observerFor([local, { ...cloud, capabilities: ["image_edit"] }], local, cloud)).toBeUndefined();
  });
});
