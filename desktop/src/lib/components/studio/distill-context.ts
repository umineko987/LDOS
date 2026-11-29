import { getContext, setContext } from "svelte";

import type { DatasetKind } from "#lib/api/queries/datasets.ts";

export interface DistillContext {
  readonly datasetKind: DatasetKind | undefined;
  readonly onaddBlacklist?: (tags: readonly string[]) => void;
  readonly onbatchRemove?: (tags: readonly string[]) => void;
}

const DISTILL_CONTEXT_KEY = Symbol("ldos-studio-distill");

export function setDistillContext(ctx: DistillContext): void {
  setContext(DISTILL_CONTEXT_KEY, ctx);
}

export function getDistillContext(): DistillContext | undefined {
  return getContext<DistillContext | undefined>(DISTILL_CONTEXT_KEY);
}
