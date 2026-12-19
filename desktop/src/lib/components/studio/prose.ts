import type { CaptionItem } from "#lib/api/queries/captions.ts";
import type { KnowledgeResolvedTag } from "#lib/api/queries/knowledge-studio.ts";
import { frequencyTable, normalizeTag } from "#lib/domain/captions.ts";
import { distillSemanticTags, type DistillOptions } from "#lib/domain/distill.ts";

export function canEditProse(item: CaptionItem) {
  return item.state === "normal" || item.state === "missing" || item.state === "blank";
}

export function missingProse(item: CaptionItem) {
  return canEditProse(item) && !item.text.trim();
}

// A textarea exposes LF even for CRLF input. Preserve existing line endings on unchanged lines.
export function proseEditText(previous: string, next: string): string {
  if (!previous.includes("\r")) return next;
  const endings = previous.match(/\r\n?|\n/g) ?? [];
  let index = 0;
  return next.replace(/\n/g, () => endings[index++] ?? endings[0] ?? "\n");
}

type LeakageContext = Omit<DistillOptions, "entries" | "total" | "captions">;

/** Use the same local absorption rules as the tag pane, even after tags were removed. */
export function leakageTerms(
  items: readonly CaptionItem[],
  context: LeakageContext,
  resolved: ReadonlyMap<string, Pick<KnowledgeResolvedTag, "canonical_tag" | "aliases" | "other_names">>,
): string[] {
  const { brief, characterPrior, triggerWord = "", blacklist = [] } = context;
  const table = frequencyTable(items.map((item) => item.tags), {
    triggerWord,
    categoryOf: (tag) => context.categoryOf?.(tag) ?? context.knowledge?.getTag(tag)?.danbooruCategory,
  });
  const result = distillSemanticTags({
    ...context,
    total: table.total,
    entries: table.groups.flatMap(({ category, rows }) => rows.map((row) => ({ ...row, category }))),
  });
  const terms = new Set<string>(blacklist);
  for (const row of result.quadrants.absorb) if (row.autoChecked) terms.add(row.tag);
  for (const entity of brief?.targetEntities ?? []) {
    terms.add(entity.canonicalTag);
    terms.add(entity.displayName);
  }
  if (context.kind === "character" && characterPrior) {
    for (const look of characterPrior.looks) terms.add(look);
    if (brief?.characterMode === "lock_signature_outfit") for (const tag of characterPrior.outfit) terms.add(tag);
  }
  if (context.kind === "concept") for (const term of brief?.conceptCoreTags ?? []) terms.add(term);
  const names = new Set<string>();
  for (const tag of terms) {
    const info = resolved.get(normalizeTag(tag));
    for (const alias of [tag, info?.canonical_tag ?? "", ...(info?.aliases ?? []), ...(info?.other_names ?? [])]) {
      const name = normalizeTag(alias).replace(/ +\([^()]+\)$/, "");
      if (name.length > 1 && name !== normalizeTag(triggerWord)) names.add(name);
    }
  }
  return [...names];
}

// Match literal words with flexible tag separators. Do not send prose to tag resolution.
export function leakagePattern(terms: readonly string[]): RegExp | null {
  const phrases = terms.map((term) => term.trim()).filter(Boolean).sort((a, b) => b.length - a.length).map((term) => {
    const phrase = term.replace(/[.*+?^$()|[\]{}\\]/g, "\\$&").replace(/[_\s-]+/g, "[_\\s-]+");
    return /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}]/u.test(term)
      ? phrase : "(?<![\\p{L}\\p{N}])" + phrase + "(?![\\p{L}\\p{N}])";
  });
  return phrases.length ? new RegExp(phrases.join("|"), "giu") : null;
}
