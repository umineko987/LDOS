import { describe, it, expect } from "vitest";
import type { CaptionItem } from "#lib/api/queries/captions.ts";
import { frequencyScope } from "#lib/domain/captions.ts";
import type { Provider } from "../ai/model.ts";
import {
  auditEvidence,
  captionDiff,
  rewriteScope,
  runSequential,
  selectable,
  textProviders,
  type RewriteRow,
} from "./text-tools.ts";
const item = (text: string, id = "a"): CaptionItem => ({
  asset_id: id,
  name: id,
  state: "normal",
  text,
  tags: ["sea", "sea"],
  version: "v1",
});

describe("Studio text review", () => {
  it("uses real per-image matches and reports local and blacklist differences", () => {
    const evidence = auditEvidence(
      frequencyScope([item("sea"), { ...item("sea", "b"), state: "missing" }]).idsByTag,
      [{ tag: "sea", decision: "keep", reason: "control", count: 42 }],
      ["SEA"],
      new Map([["sea", "bind"]]),
    );
    expect(evidence[0]).toMatchObject({ diff: true, blocked: true, conflict: true, ids: ["a"] });
  });
  it("respects inherited nonempty descriptions and actual filtered scope", () => {
    const first = { ...item("A train"), overlay: false };
    const other = { ...item("On a hill", "b"), overlay: true };
    expect(
      rewriteScope(
        [first, other, item("  "), { ...item("bad"), state: "unavailable" as CaptionItem["state"] }],
        [other],
        item(""),
      ),
    ).toEqual({ all: [first, other], current: [], filtered: [other] });
    const row: RewriteRow = { original: first, state: "done", reason: "", checked: true, revised: "A train" };
    expect(selectable(row)).toBe(false);
    expect(selectable({ ...row, revised: "  " })).toBe(false);
    expect(selectable({ ...row, revised: "Railway" })).toBe(true);
  });
  it.each([
    ["A grey sky.", "A blue sky."],
    ["星光落在海面。", "月光落在海面。"],
    ["", "new"],
    ["raw\r\n😀", "raw\n😁"],
    ["long ".repeat(2400), "new ".repeat(2400)],
  ])("reassembles both diff columns without dropping whitespace or codepoints %#", (before, after) => {
    const diff = captionDiff(before, after);
    expect(diff.left.map((s) => s.text).join("")).toBe(before);
    expect(diff.right.map((s) => s.text).join("")).toBe(after);
    expect(diff.right.some((s) => s.changed)).toBe(true);
  });
  it("uses the explicit default and never selects an unavailable or editing-only service", () => {
    const providers = ["chatgpt", "compatible", "openai", "ollama", "lm_studio"].map(
      (template) =>
        ({
          id: template,
          template,
          defaults: template === "ollama" ? ["text"] : [],
          model: "ok",
          capabilities: ["text"],
          needs_key: false,
        }) as Provider,
    );
    expect(
      textProviders([
        ...providers,
        { ...providers[1]!, capabilities: ["image_edit"] },
        { ...providers[0]!, model: "" },
      ]).map((p) => p.id),
    ).toEqual(["ollama", "chatgpt", "compatible", "openai", "lm_studio"]);
  });
  it("does not start another operation after stop, even when the active operation ignores abort", async () => {
    const seen: number[] = [];
    const stop = new AbortController();
    await runSequential([1, 2, 3], stop.signal, async (n) => {
      seen.push(n);
      stop.abort();
      await Promise.resolve();
    });
    await runSequential([4], stop.signal, async (n) => {
      seen.push(n);
    });
    expect(seen).toEqual([1]);
  });
});
