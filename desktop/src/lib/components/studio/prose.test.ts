import { describe, expect, it } from "vitest";
import type { CaptionItem } from "#lib/api/queries/captions.ts";
import { canEditProse, leakagePattern, leakageTerms, missingProse, proseEditText } from "./prose.ts";

const item: CaptionItem = { asset_id: "a", name: "a.jpg", text: "", tags: [], version: "v1", state: "missing" };

describe("description editing", () => {
  it("does not mark unreadable sidecars as empty or writable", () => {
    expect(missingProse(item)).toBe(true);
    expect(missingProse({ ...item, state: "blank", text: " \n " })).toBe(true);
    for (const state of ["invalid_encoding", "io_error", "pair_conflict", "unavailable"] as const) {
      expect(missingProse({ ...item, state })).toBe(false);
      expect(canEditProse({ ...item, state })).toBe(false);
    }
  });

  it("preserves punctuation, multiline text, layout JSON and surrounding spaces", () => {
    const text = '  {"line_one": "Hello, there!",\n   "two": 2}  \n';
    expect(proseEditText("", text)).toBe(text);
    expect(proseEditText("a\r\nb", "new\nb\n")).toBe("new\r\nb\r\n");
  });

  it("flags excluded words and local aliases without matching trigger words or substrings", () => {
    const resolved = new Map([["blue eyes", { canonical_tag: "blue_eyes", aliases: ["azure_eyes"], other_names: ["蓝眼睛"] }]]);
    const terms = leakageTerms([item], { kind: "character", triggerWord: "sks", blacklist: ["sks", "blue_eyes", "hat", "a+b"] }, resolved);
    const pattern = leakagePattern(terms)!;
    expect("Azure eyes".match(pattern)).toEqual(["Azure eyes"]);
    expect("Sks, that cat. Blue eyes, BLUE_EYES and a+b. 她有蓝眼睛。".match(pattern)).toEqual(["Blue eyes", "BLUE_EYES", "a+b", "蓝眼睛"]);
    expect(leakagePattern([])).toBeNull();
  });
});
