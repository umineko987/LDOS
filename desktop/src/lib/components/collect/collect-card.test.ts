import { render } from "svelte/server";
import { describe, expect, it } from "vitest";

import { m } from "#lib/paraglide/messages.js";
import CollectCard from "./collect-card.svelte";
import { PreviewQueue } from "./preview-queue.ts";

const baseItem = {
  id: "42",
  title: "A film still",
  author: "Alice",
  width: 1600,
  height: 900,
  file_ext: "png",
  media_count: 1,
  url: "https://danbooru.donmai.us/posts/42",
  downloadable: true,
  local_state: "none",
} as const;

describe("collect-card", () => {
  it("renders preview image with crossorigin=anonymous and metadata", async () => {
    const { body } = await render(CollectCard, {
      props: {
        item: { ...baseItem, media_count: 3 },
        index: 0,
        previewUrl: "http://127.0.0.1:8787/api/v1/collect/media/tok",
        previews: new PreviewQueue(),
        selected: false,
        excluded: false,
        onclick: () => {},
        onselectuntil: () => {},
      },
    });

    expect(body).toContain('crossorigin="anonymous"');
    expect(body).not.toContain('src="http://127.0.0.1:8787/api/v1/collect/media/tok"');
    expect(body).toContain(m.collect_v2_card_preview_queued());
    expect(body).not.toContain(m.collect_v2_card_preview_retry());
    expect(body).toContain("1600×900 · PNG");
    expect(body).toContain(m.collect_v2_badge_pages({ count: 3 }));
    expect(body).toContain('aria-pressed="false"');
  });

  it("renders selected gold indicator and library reuse / dataset lock badges", async () => {
    const { body: selectedBody } = await render(CollectCard, {
      props: {
        item: { ...baseItem, local_state: "in_library", local_asset_id: "asset-1" },
        index: 0,
        previewUrl: null,
        previews: new PreviewQueue(),
        selected: true,
        excluded: false,
        onclick: () => {},
        onselectuntil: () => {},
      },
    });
    expect(selectedBody).toContain('aria-pressed="true"');
    expect(selectedBody).toContain("bg-gold");
    expect(selectedBody).toContain(m.collect_v2_badge_in_library());
    expect(selectedBody).toContain("lucide-image-off");
    expect(selectedBody).toContain(m.collect_v2_card_preview_missing());
    expect(selectedBody).not.toContain(m.collect_v2_card_preview_failed());
    expect(selectedBody).not.toContain(m.collect_v2_card_preview_retry());

    const { body: datasetBody } = await render(CollectCard, {
      props: {
        item: { ...baseItem, local_state: "in_dataset" },
        index: 0,
        previewUrl: null,
        previews: new PreviewQueue(),
        selected: false,
        excluded: false,
        onclick: () => {},
        onselectuntil: () => {},
      },
    });
    expect(datasetBody).toMatch(/\sdisabled(?:=|\s|>)/);
    expect(datasetBody).toContain(m.collect_v2_badge_in_dataset());
  });

  it.each([
    { media_count: 8, existing_image_count: 6, skipped_media_count: 0, total: 8 },
    { media_count: 4, existing_image_count: 1, skipped_media_count: 1, total: 3 },
  ])("keeps partial posts selectable with $existing_image_count/$total images present", async ({ total, ...counts }) => {
    const { body } = await render(CollectCard, {
      props: {
        item: { ...baseItem, ...counts },
        index: 0,
        previews: new PreviewQueue(),
        onclick: () => {},
        onselectuntil: () => {},
      },
    });
    const card = body.match(/<button[^>]+data-collect-card="42"[^>]*>/)?.[0];
    expect(card).toBeDefined();
    expect(card).not.toMatch(/\sdisabled(?:=|\s|>)/);
    expect(body).toContain(m.collect_v2_card_existing_images({ count: counts.existing_image_count, total }));
    expect(body).toContain(m.collect_v2_badge_pages({ count: total }));
    if (counts.skipped_media_count) {
      expect(body).toContain(m.collect_v2_card_skipped_media({ count: counts.skipped_media_count }));
      expect(body).not.toContain(m.collect_v2_badge_pages({ count: counts.media_count }));
    }
  });

  it("localizes the zero-image reason and leaves the item disabled", async () => {
    const { body } = await render(CollectCard, {
      props: {
        item: { ...baseItem, media_count: 2, skipped_media_count: 2, downloadable: false, unavailable_reason: "no_collectible_images" },
        index: 0,
        previews: new PreviewQueue(),
        onclick: () => {},
        onselectuntil: () => {},
      },
    });
    const card = body.match(/<button[^>]+data-collect-card="42"[^>]*>/)?.[0];
    expect(card).toMatch(/\sdisabled(?:=|\s|>)/);
    expect(body).toContain(m.collect_v2_card_no_collectible_images());
    expect(body).not.toContain("no_collectible_images");
    expect(body).not.toContain(m.collect_v2_badge_pages({ count: 2 }));
  });
});
