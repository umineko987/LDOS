import { render } from "svelte/server";
import { describe, expect, it } from "vitest";

import type { LibraryAsset } from "#lib/api/queries/library.ts";
import { m } from "#lib/paraglide/messages.js";
import AssetProvenance from "./asset-provenance.svelte";

const source = {
  site: "pixiv", work_id: "123456", page: 3,
} satisfies NonNullable<LibraryAsset["provenance"]>;

describe("asset provenance", () => {
  it("shows source identity, quality, optional metadata and a safe link", async () => {
    const source_url = "https://www.pixiv.net/artworks/123456";
    const { body } = await render(AssetProvenance, { props: { provenance: {
      ...source, source_url, quality: "display", title: "Evening", author: "Alice", tags: ["ink", "sky"], date: "2026-01-01",
    } } });
    for (const value of [m.collect_v2_site_pixiv(), "123456", "Evening", "Alice", "ink, sky", "2026-01-01", m.library_provenance_display()]) {
      expect(body).toContain(value);
    }
    expect(body).toMatch(/<dd[^>]*>3<\/dd>/);
    expect(body).toContain(`href="${source_url}" target="_blank" rel="noopener noreferrer"`);
    expect(body).toContain(m.library_provenance_open());
  });

  it.each([undefined, "javascript:alert(1)", "https://user:pass@example.com/post"])(
    "hides the link when the source URL is missing or unsafe (%s)", async (source_url) => {
      const { body } = await render(AssetProvenance, { props: { provenance: { ...source, source_url, quality: "original" } } });
      expect(body).toContain(m.library_provenance_original());
      expect(body).not.toContain(m.library_provenance_open());
      expect(body).not.toContain(m.library_provenance_tags());
    },
  );

  it("does not show an empty readout for historical assets", async () => {
    const { body } = await render(AssetProvenance, { props: {} });
    expect(body).not.toContain("library-asset-provenance");
  });
});
