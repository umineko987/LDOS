import { expect, it, vi } from "vitest";

import type { CaptionBatchResult } from "#lib/api/queries/captions.ts";
import { m } from "#lib/paraglide/messages.js";

import { useCaptionFeedback } from "./batch-feedback.svelte.ts";

const { toast, silence } = vi.hoisted(() => ({
  toast: Object.assign(vi.fn(), { dismiss: vi.fn() }),
  silence: vi.fn(),
}));
vi.mock("svelte-sonner", () => ({ toast }));
vi.mock("@tanstack/svelte-query", () => ({ useQueryClient: () => ({}) }));
vi.mock("#lib/api/context.ts", () => ({ useApi: () => ({}) }));
vi.mock("#lib/events/jobs.svelte.ts", () => ({ useJobs: () => ({ silence }) }));

it.each([null, "batch-1"])("reports conflicts and failures with batch ID %s, offering undo only for a batch", async (batchId) => {
  const refresh = vi.fn().mockResolvedValue(undefined);
  const result: CaptionBatchResult = {
    batch_id: batchId,
    dataset_id: "d",
    dry_run: false,
    stats: { total: batchId ? 6 : 5, written: batchId ? 1 : 0, conflicts: 2, failed: 3, changed: 1, new: 0, skipped: 0, unchanged: 0 },
    samples: [], skipped: [], conflicts: [], failed: [],
  };

  const message = m.studio_op_done({ count: result.stats.written });
  await useCaptionFeedback(() => "d", { refresh }).written(result, message);

  expect(toast).toHaveBeenLastCalledWith(message, {
    position: "bottom-left",
    description: `${m.captions_conflicts({ count: 2 })} · ${m.captions_write_failed({ count: 3 })}`,
    action: batchId ? { label: m.captions_undo(), onClick: expect.any(Function) } : undefined,
  });
  expect(refresh).toHaveBeenCalledOnce();
});
