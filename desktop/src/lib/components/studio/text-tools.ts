import type { CaptionItem } from "#lib/api/queries/captions.ts";
import { normalizeTag } from "#lib/domain/captions.ts";
import type { SemanticDistillSummary } from "#lib/domain/distill.ts";
import type { Provider, Schema } from "../ai/model.ts";
import { money, usable } from "../ai/model.ts";
import { m } from "#lib/paraglide/messages.js";
import { canEditProse } from "./prose.ts";

export type Suggestion = Schema["AITagSuggestion"];
export type RewriteScope = "current" | "filtered" | "all";
export type RewritePreset = "decouple" | "cleanup" | "leakage" | "custom";
export type RewriteRow = {
  original: CaptionItem;
  state: "waiting" | "working" | "failed" | "done" | "saved" | "skipped";
  revised: string;
  reason: string;
  checked: boolean;
};
export function selectable(row: RewriteRow) {
  return row.state === "done" && !!row.revised.trim() && row.revised !== row.original.text;
}
export function rewriteScope(items: readonly CaptionItem[], filtered: readonly CaptionItem[], current?: CaptionItem) {
  const valid = (item: CaptionItem) => canEditProse(item) && !!item.text.trim();
  return {
    current: current && valid(current) ? [current] : [],
    filtered: filtered.filter(valid),
    all: items.filter(valid),
  };
}
export function textProviders(items: Provider[]) {
  return items
    .filter((p) => p.capabilities.includes("text") && usable(p))
    .sort((a, b) => Number(b.defaults.includes("text")) - Number(a.defaults.includes("text")));
}
export function estimate(p: Provider, count: number) {
  const price =
    p.unit_price == null ? "" : " · " + m.text_ai_price({ price: money(p.unit_price * count, p.currency || "USD") });
  return m.text_ai_estimate({ model: p.model, count }) + price;
}
export function describeGoal(g: Schema["AITrainingGoal"]) {
  const type = { character: m.dataset_kind_character, style: m.dataset_kind_style, concept: m.dataset_kind_concept }[
    g.kind
  ]();
  const concept: Record<string, () => string> = {
    pose_action: m.brief_concept_mode_pose_action,
    outfit_item: m.brief_concept_mode_outfit_item,
    composition: m.brief_concept_mode_composition,
    effect_other: m.brief_concept_mode_effect_other,
  };
  const mode =
    g.kind === "character"
      ? g.characterMode === "lock_signature_outfit"
        ? m.brief_character_mode_lock_outfit()
        : m.brief_character_mode_body_only()
      : g.kind === "style"
        ? g.styleMode === "keep_medium"
          ? m.brief_style_mode_keep_medium()
          : m.brief_style_mode_absorb_medium()
        : concept[g.conceptMode ?? "pose_action"]?.();
  return [
    type,
    g.trigger_word,
    mode,
    ...(g.targetEntities?.map((x) => x.canonicalTag) ?? []),
    ...(g.conceptCoreTags ?? []),
  ]
    .filter(Boolean)
    .join(" · ");
}
export function localDecisions(result: SemanticDistillSummary | null) {
  const map = new Map<string, Suggestion["decision"]>();
  if (result) {
    const { bindToTrigger, keepForPrompt, interference } = result.creatorGroups;
    for (const t of bindToTrigger) map.set(t.tag, "bind");
    for (const { item } of keepForPrompt) map.set(item.tag, "keep");
    for (const { item, kind } of interference) map.set(item.tag, kind === "antipattern" ? "inspect" : "remove");
    for (const item of result.tagHygiene)
      if (item.actionKind === "remove_tag" || item.actionKind === "trim_implication") map.set(item.tag, "remove");
  }
  return map;
}
export function auditEvidence(
  idsByTag: ReadonlyMap<string, string[]>,
  suggestions: readonly Suggestion[],
  blacklist: readonly string[],
  rules: ReadonlyMap<string, Suggestion["decision"]>,
) {
  const banned = new Set(blacklist.map(normalizeTag));
  return suggestions.map((s) => {
    const local = rules.get(s.tag);
    const blocked = banned.has(normalizeTag(s.tag));
    const conflict = blocked && s.decision === "keep";
    return { ...s, ids: idsByTag.get(s.tag) ?? [], blocked, conflict, local, diff: !local || local !== s.decision };
  });
}

// Exactly one outstanding operation. Check before dispatch *and* after await
// so a provider that ignores cancellation cannot advance the queue.
export async function runSequential<T>(items: readonly T[], signal: AbortSignal, one: (item: T) => Promise<void>) {
  for (const item of items) {
    if (signal.aborted) break;
    await one(item);
    if (signal.aborted) break;
  }
}

type Span = { text: string; changed: boolean };
const tokens = (value: string) =>
  value.match(/[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}]|[\p{Script=Latin}\p{M}\p{N}_]+|\s+|[^]/gu) ?? [];
// Word-level LCS with a strict cell budget. Very long inputs retain common
// prefix/suffix context and highlight the entire differing region instead.
export function captionDiff(before: string, after: string) {
  const a = tokens(before),
    b = tokens(after);
  const left: Span[] = [],
    right: Span[] = [];
  function append(out: Span[], text: string, changed: boolean) {
    if (!text) return;
    const last = out.at(-1);
    if (last && last.changed === changed) last.text += text;
    else out.push({ text, changed });
  }
  let start = 0,
    endA = a.length,
    endB = b.length;
  while (start < endA && start < endB && a[start] === b[start]) start++;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  const prefix = a.slice(0, start).join("");
  const suffix = a.slice(endA).join("");
  append(left, prefix, false);
  append(right, prefix, false);
  const width = endB - start + 1,
    height = endA - start + 1;
  if (width * height <= 250000) {
    const dp = new Uint32Array(width * height);
    const pos = (i: number, j: number) => (i - start) * width + (j - start);
    for (let i = endA - 1; i >= start; i--)
      for (let j = endB - 1; j >= start; j--) {
        const k = pos(i, j);
        dp[k] = a[i] === b[j] ? 1 + dp[k + width + 1]! : Math.max(dp[k + width]!, dp[k + 1]!);
      }
    let i = start,
      j = start;
    while (i < endA || j < endB) {
      if (i < endA && j < endB && a[i] === b[j]) {
        append(left, a[i++]!, false);
        append(right, b[j++]!, false);
      } else if (j >= endB || (i < endA && dp[pos(i + 1, j)]! >= dp[pos(i, j + 1)]!)) append(left, a[i++]!, true);
      else append(right, b[j++]!, true);
    }
  } else {
    append(left, a.slice(start, endA).join(""), true);
    append(right, b.slice(start, endB).join(""), true);
  }
  append(left, suffix, false);
  append(right, suffix, false);
  return { left, right };
}
