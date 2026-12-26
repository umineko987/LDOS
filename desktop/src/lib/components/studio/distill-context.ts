import { getContext, setContext } from "svelte";

import type { DatasetKind } from "#lib/api/queries/datasets.ts";
import type { KnowledgeResolvedTag } from "#lib/api/queries/knowledge-studio.ts";
import type { FrequencyTable } from "#lib/domain/captions.ts";
import type { CandidateScoreRow, DistillInputTag, SemanticDistillSummary, SubThresholdRepairItem } from "#lib/domain/distill.ts";
import type { KnowledgeLookup, LoraSlot } from "#lib/domain/knowledge-types.ts";
import type { TrainingBrief } from "#lib/domain/training-brief.ts";
import type { StudioItem } from "./caption-studio.svelte";

export interface DistillScope {
  readonly table: FrequencyTable;
  readonly idsByTag: ReadonlyMap<string, string[]>;
  readonly entries: readonly DistillInputTag[];
  readonly captions: readonly string[];
  readonly candidateScores: readonly CandidateScoreRow[] | null;
  readonly overTokenBudget: boolean;
}

export interface DistillContext {
  readonly datasetId: string;
  readonly datasetKind: DatasetKind | undefined;
  readonly brief: TrainingBrief | null;
  readonly knowledge: KnowledgeLookup | null;
  readonly resolvedByTag: ReadonlyMap<string, KnowledgeResolvedTag>;
  readonly scopeFor: (results: readonly StudioItem[]) => DistillScope;
  readonly semanticFor: (scope: DistillScope) => SemanticDistillSummary | null;
  readonly saving: boolean;
  readonly onaudit?: () => void;
  readonly auditCount?: number;
  readonly onaddBlacklist: (tags: readonly string[]) => Promise<boolean>;
  readonly onbatchRemove: (tags: readonly string[], ids: readonly string[], remember: readonly string[]) => void;
  readonly onreplaceAlias: (from: string, to: string, ids: readonly string[]) => void;
  readonly onmergeSynonym: (tag: string, target: string, ids: readonly string[]) => void;
  readonly onopenRepair: (repair: SubThresholdRepairItem) => void;
  readonly onexcludeAntiPattern: (tag: string, ids: readonly string[]) => void;
  readonly onoverrideSlot?: (
    tag: string,
    slot: LoraSlot | "",
    scope: "dataset" | "global",
    imageActionHint?: "" | "exclude_image",
  ) => Promise<void>;
}

const DISTILL_CONTEXT_KEY = Symbol("ldos-studio-distill");

export function setDistillContext(ctx: DistillContext): void {
  setContext(DISTILL_CONTEXT_KEY, ctx);
}

export function getDistillContext(): DistillContext | undefined {
  return getContext<DistillContext | undefined>(DISTILL_CONTEXT_KEY);
}
