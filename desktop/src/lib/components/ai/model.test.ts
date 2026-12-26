import { describe, expect, it } from "vitest";
import { createApi } from "#lib/api/client.ts";
import { media, usable, type Provider, type Version } from "./model.ts";
import { controls, guideRoute, isDestination, searchGuides } from "./guide.ts";
import { bulkSelection, eligible, point } from "./mask.ts";

describe("Local inspection and tool navigation", () => {
  it("only targets local pages and explicit controls", () => {
    expect(guideRoute("studio", "a/b")).toBe("#/datasets/a%2Fb/tag");
    expect(guideRoute("writeback", "d")).toBe("#/datasets/d/tag");
    expect(controls.writeback).toBe("tag-sync-gallery");
    expect(guideRoute("blacklist", "d")).toBe("#/datasets/d/export");
    expect(guideRoute("thresholds")).toBe("#/");
    expect(guideRoute("ai")).toBe("#/settings/ai");
    expect(isDestination("__proto__")).toBe(false);
    expect(isDestination("https://example.com")).toBe(false);
    expect(searchGuides("黑名单", true)).toContain("blacklist");
    expect(searchGuides("阈值", false)).toEqual([]);
    expect(searchGuides("write back", true)).toContain("writeback");
    expect(searchGuides("settings ai", false)).toContain("ai");
  });
  it("requires a usable model and authorization regardless of vendor", () => {
    const local = { model: "small", needs_key: false, has_key: false } as Provider;
    expect(usable(local)).toBe(true);
    expect(usable({ ...local, needs_key: true })).toBe(false);
    expect(usable({ ...local, needs_key: true, has_key: true })).toBe(true);
    expect(usable({ ...local, model: "" })).toBe(false);
    expect(usable({ ...local, chatgpt: { enabled: false } as Provider["chatgpt"] })).toBe(false);
  });
});

describe("Private image review", () => {
  const v = {
    id: "v",
    asset_id: "a",
    state: "candidate",
    base_revision: 1,
    revision: 1,
    current_id: "p",
    parent_id: "p",
    detail: {},
  } as Version;
  it("rejects stale, duplicate and unverified masked candidates", () => {
    const masked = { ...v, detail: { selection: { feather: 2, strokes: [{ kind: "invert" as const }] } } };
    expect(eligible(masked)).toBe(false);
    expect(
      eligible({ ...masked, detail: { ...masked.detail, quality: { warnings: [], outside_verified: true } } }),
    ).toBe(true);
    expect(eligible({ ...v, revision: 2 })).toBe(false);
    expect(eligible({ ...v, parent_id: "old" })).toBe(false);
    expect(bulkSelection([v, { ...v, id: "b" }], ["v", "b"])).toEqual([]);
    expect(bulkSelection([v, { ...v, id: "r", state: "risk" }], ["v", "r"])).toEqual([v]);
  });
  it("keeps media scoped to a dataset and normalizes brush coordinates", () => {
    const api = createApi("http://127.0.0.1:8787");
    expect(media(api, "one", "a/b", true, "id&bad", 3)).toBe(
      "http://127.0.0.1:8787/api/v1/datasets/one/assets/a%2Fb/thumbnail?version=id%26bad&rev=3",
    );
    expect(point(50, 999, { left: 10, top: 0, width: 80, height: 80 })).toEqual({ x: 0.5, y: 1 });
  });
});
