import { render } from "svelte/server";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { DatasetSummary, FunnelStage } from "#lib/api/queries/datasets.ts";
import { m } from "#lib/paraglide/messages.js";
import { DATASET_STAGE_STORAGE_KEY } from "#lib/prefs/dataset-stage.ts";

vi.mock("#lib/api/context.ts", () => ({
  useApi: () => ({ resourceUrl: (path: string) => path }),
}));

import DatasetCard from "./dataset-card.svelte";

const BASE_DATASET: DatasetSummary = {
  dataset_id: "ds-1",
  name: "Character Alpha",
  kind: "character",
  trigger_word: "alpha_girl",
  config: {},
  created_at: 1_760_000_000,
  updated_at: 1_760_000_000,
  member_count: 8,
  root_count: 1,
  output_count: 4,
  stage_outputs: [
    { stage: "collect", output: 8, stale: false },
    { stage: "clean", output: 6, stale: false },
    { stage: "dedup", output: 4, stale: false },
    { stage: "tag", output: 4, stale: false },
    { stage: "export", output: 4, stale: false },
  ],
  cover_asset_id: null,
  cover_thumbnail_url: null,
};

function funnelStage(stage: FunnelStage["stage"], status: FunnelStage["status"], stale = false): FunnelStage {
  return {
    stage,
    input: 8,
    output: 4,
    excluded: 0,
    approved: 0,
    input_digest: "d",
    status,
    stale,
    last_run: null,
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("dataset-card", () => {
  it("renders bottom-right output count on a single nowrap line", async () => {
    const { body } = await render(DatasetCard, { props: { dataset: BASE_DATASET } });
    expect(body).toContain("whitespace-nowrap");
    expect(body).toContain("shrink-0");
    expect(body).toContain('data-testid="dataset-output"');
    expect(body).toContain(m.home_card_output({ total: 8 }));
    expect(body).not.toContain("flex-col items-end");
  });

  it("links to remembered stage when present in localStorage", async () => {
    const values = new Map([[DATASET_STAGE_STORAGE_KEY, JSON.stringify({ "ds-1": "atlas" })]]);
    vi.stubGlobal("localStorage", {
      getItem: (key: string) => values.get(key) ?? null,
      setItem: (key: string, value: string) => void values.set(key, value),
    });

    const { body } = await render(DatasetCard, {
      props: {
        dataset: BASE_DATASET,
        funnel: [funnelStage("collect", "succeeded"), funnelStage("clean", "idle")],
      },
    });
    expect(body).toContain('href="/datasets/ds-1/atlas"');
  });

  it("uses funnel intelligence when no remembered stage exists, falling back to collect", async () => {
    const { body: withFunnel } = await render(DatasetCard, {
      props: {
        dataset: BASE_DATASET,
        funnel: [
          funnelStage("collect", "succeeded"),
          funnelStage("clean", "succeeded"),
          funnelStage("dedup", "succeeded", true),
          funnelStage("tag", "idle"),
          funnelStage("export", "idle"),
        ],
      },
    });
    expect(withFunnel).toContain('href="/datasets/ds-1/dedup"');

    const { body: withoutFunnel } = await render(DatasetCard, {
      props: { dataset: BASE_DATASET },
    });
    expect(withoutFunnel).toContain('href="/datasets/ds-1/collect"');
  });
});
