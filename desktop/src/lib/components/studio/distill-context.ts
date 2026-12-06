import { getContext, setContext } from "svelte";

import type { DatasetKind } from "#lib/api/queries/datasets.ts";
import type { KnowledgeResolvedTag } from "#lib/api/queries/knowledge-studio.ts";
import type { CandidateScoreRow, SubThresholdRepairItem } from "#lib/domain/distill.ts";
import type { CharacterPriorProfile, KnowledgeLookup, LoraSlot } from "#lib/domain/knowledge-types.ts";
import type { TrainingBrief } from "#lib/domain/training-brief.ts";

export interface DistillContext {
  readonly datasetId: string;
  readonly datasetKind: DatasetKind | undefined;
  readonly brief: TrainingBrief | null;
  readonly knowledge: KnowledgeLookup | null;
  readonly resolvedByTag: ReadonlyMap<string, KnowledgeResolvedTag>;
  readonly characterPrior: CharacterPriorProfile | null;
  readonly clusterOf: ReadonlyMap<string, number | string> | null;
  readonly candidateScores: readonly CandidateScoreRow[] | null;
  readonly activeThreshold: number | ((tag: string) => number);
  readonly overTokenBudget: boolean;
  readonly saving: boolean;
  readonly onaddBlacklist?: (tags: readonly string[]) => void;
  readonly onbatchRemove?: (tags: readonly string[]) => void;
  readonly onreplaceAlias?: (from: string, to: string) => void;
  readonly onmergeSynonym?: (tag: string, target: string) => void;
  readonly onopenRepair?: (repair: SubThresholdRepairItem) => void;
  readonly onfilterTag?: (tag: string) => void;
  readonly onexcludeAntiPattern?: (tag: string) => void;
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
