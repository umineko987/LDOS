import { describe, expect, it } from "vitest";
import { createApi } from "#lib/api/client.ts";
import { media, usable, type Provider, type Version } from "./model.ts";
import { controls, featureIndex, findFeatures, guideRoute, isDestination } from "./guide.ts";
import { m } from "#lib/paraglide/messages.js";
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
    expect(guideRoute("language")).toBe("#/settings/preferences");
  });
  it("keeps dataset controls out of global results and combines terms across languages and locations", () => {
    const opened: string[] = [];
    const global = featureIndex([{
      id: "nav.settings.ai", scope: "global", label: m.ai_services, group: m.nav_settings,
      run: () => { opened.push("ai"); },
    }], false, (to) => opened.push(to));
    expect(findFeatures(global, "  ")).toEqual([]);
    expect(findFeatures(global, "阈值")).toEqual([]);
    expect(findFeatures(global, "write back")).toEqual([]);
    findFeatures(global, "settings ai")[0]!.command.run();
    findFeatures(global, "偏好 English")[0]!.command.run();
    const dataset = featureIndex([], true, (to) => opened.push(to));
    for (const query of ["黑名单", "  WRITE   back ", "打标 threshold"]) {
      findFeatures(dataset, query)[0]!.command.run();
    }
    expect(opened).toEqual(["ai", "language", "blacklist", "writeback", "thresholds"]);
  });
  it("merges aliases into the active action without losing its keyboard shortcut", () => {
    const opened: string[] = [];
    const index = featureIndex([{
      id: "home.create", scope: "page", keys: "n", label: m.home_key_create, group: m.keys_group_dataset,
      run: () => { opened.push("dialog"); },
    }], false, (to) => opened.push(to));
    const create = findFeatures(index, "创建");
    expect(create).toHaveLength(1);
    expect(create[0]!.command.keys).toBe("n");
    create[0]!.command.run();
    expect(opened).toEqual(["dialog"]);
  });
  it("prefers the exact page name in either language to starting an export", () => {
    const opened: string[] = [];
    const index = featureIndex([{
      id: "export.start", scope: "page", label: m.export_start, group: m.stage_export,
      run: () => { opened.push("started"); },
    }], true, (to) => opened.push(to));
    findFeatures(index, "导出")[0]!.command.run();
    findFeatures(index, "Export")[0]!.command.run();
    expect(opened).toEqual(["export", "export"]);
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
