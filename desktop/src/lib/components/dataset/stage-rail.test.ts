import { render } from "svelte/server";
import { describe, expect, it, vi } from "vitest";

import { railStages } from "#lib/domain/funnel.ts";
import StageRail from "./stage-rail.svelte";

describe("stage-rail", () => {
  it("renders collect -> clean -> dedup -> tag -> atlas -> export with atlas distinct from funnel drop bars", async () => {
    const stages = railStages([
      {
        stage: "collect",
        input: 10,
        output: 10,
        excluded: 0,
        approved: 0,
        input_digest: "c",
        status: "idle",
        stale: false,
        last_run: null,
      },
      {
        stage: "clean",
        input: 10,
        output: 8,
        excluded: 2,
        approved: 0,
        input_digest: "cl",
        status: "succeeded",
        stale: false,
        last_run: null,
      },
    ]);

    const { body } = await render(StageRail, {
      props: { id: "ds-1", current: "atlas", stages, oninspect: vi.fn() },
    });

    const order = [...body.matchAll(/data-stage="([a-z]+)"/g)].map((match) => match[1]);
    expect(order).toEqual(["collect", "clean", "dedup", "tag", "atlas", "export"]);
    const atlasMatch = body.match(/<a[^>]*data-stage="atlas"[\s\S]*?<\/a>/);
    expect(atlasMatch).not.toBeNull();
    expect(atlasMatch![0]).toContain('aria-current="page"');
    expect(atlasMatch![0]).not.toContain("data-count");
    expect(atlasMatch![0]).not.toContain("data-removed");
    expect(atlasMatch![0]).not.toContain("scaleX(");
    expect(body.match(/data-removed="[a-z]+"/g)).toEqual(['data-removed="clean"']);
  });

  it("keeps stale stage counts and separates the local drop from cumulative yield", async () => {
    const stages = railStages([
      { stage: "collect", input: 20, output: 16, excluded: 4, approved: 0, input_digest: "a", status: "idle", stale: false, last_run: null },
      { stage: "clean", input: 16, output: 12, excluded: 4, approved: 0, input_digest: "b", status: "succeeded", stale: true, last_run: null },
    ]);
    const { body } = await render(StageRail, { props: { id: "ds-1", current: "clean", stages, oninspect: vi.fn() } });
    const clean = body.match(/<a[^>]*data-stage="clean"[\s\S]*?<\/a>/)?.[0];
    expect(clean).toContain('data-status="stale"');
    expect(clean).toMatch(/data-count[^>]*>12</);
    expect(clean).not.toContain("<button");
    expect(body).toMatch(/<button[^>]*data-removed="clean"[^>]*aria-haspopup="dialog"[^>]*>−4<\/button>/);
    expect(clean).toMatch(/data-yield[^>]*>60%</);
  });
});
