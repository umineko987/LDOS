import { describe, expect, it } from "vitest";

import type { CollectResolveResponse } from "#lib/api/queries/collect.ts";
import type { CollectSourceSpec } from "#lib/domain/collect-range.ts";
import { m } from "#lib/paraglide/messages.js";
import { collectLookupFeedback } from "./collect-lookup-feedback.ts";

const empty: CollectResolveResponse = { resolved_mode: "keyword", sources: [], site_statuses: [], warnings: [] };
const eh = { sites: "EH", query: "Alice", siteSearch: true };
const directory = { sites: "Danbooru / Pixiv / X", query: "Alice", siteSearch: false };
const gallery: CollectSourceSpec = {
  id: "exhentai:gallery:1", site: "exhentai", kind: "eh_gallery", badge: "gallery",
  label: "Gallery", unit_kind: "page", default_mode: "all",
};

describe("Collect lookup feedback", () => {
  it("reports no matches only for a completed lookup without limitations", () => {
    expect(collectLookupFeedback(empty, eh)).toEqual({
      summary: m.collect_v2_site_no_matches(eh), notice: null, warnings: [],
    });
    expect(collectLookupFeedback(empty, directory).summary).toBe(m.collect_v2_artist_not_found());
  });

  it("does not report zero matches while EH and Pawchive are waiting for an artist choice", () => {
    const ambiguous = { ...empty, artist_candidates: [{ id: 1, name: "one" }, { id: 2, name: "two" }] };
    expect(collectLookupFeedback(ambiguous, { ...eh, sites: "Pawchive" }).summary).toBeNull();
    expect(collectLookupFeedback(ambiguous, eh).summary).toBeNull();
  });

  it("counts only the formal-name hits in the primary summary", () => {
    const response = { ...empty, artist: { id: 22, name: "canonical" }, sources: [gallery, { ...gallery, id: "other", alias_keyword: "Alice" }] };
    expect(collectLookupFeedback(response, eh).summary).toBe(m.collect_v2_canonical_results({ sites: "EH", name: "canonical", count: 1 }));
  });

  it("does not interpret an unauthenticated site with zero sources as no matches", () => {
    const response = { ...empty, site_statuses: [{ site: "exhentai", authorized: false, state: "required", summary: "" }] };
    expect(collectLookupFeedback(response, eh)).toEqual({
      summary: null, notice: m.collect_v2_lookup_incomplete(eh), warnings: [],
    });
  });

  it("keeps matches visible and includes site-level warnings on a limited lookup", () => {
    const warning = "Some galleries are unavailable";
    const response = {
      ...empty, sources: [gallery], warnings: [warning],
      site_statuses: [{ site: "exhentai", authorized: true, state: "authorized", summary: "", warnings: [warning] }],
    };
    expect(collectLookupFeedback(response, eh)).toEqual({
      summary: m.collect_v2_site_matches({ sites: eh.sites, count: 1 }),
      notice: m.collect_v2_lookup_incomplete(eh),
      warnings: [warning],
    });
  });

  it("does not report missing accounts when the directory response contains a warning", () => {
    const response = { ...empty, artist: { id: 21, name: "alice" }, warnings: ["Links unavailable"] };
    expect(collectLookupFeedback(response, directory)).toEqual({
      summary: null, notice: m.collect_v2_lookup_incomplete(directory), warnings: response.warnings,
    });
  });

  it("still distinguishes Pawchive's post search fallback from an empty lookup", () => {
    const fallback: CollectSourceSpec = {
      id: "pawchive:search:Alice", site: "pawchive", kind: "search", badge: "search",
      label: "Post search: Alice", query: "Alice", unit_kind: "work", default_mode: "top_n",
    };
    const response = { ...empty, sources: [fallback] };
    expect(collectLookupFeedback(response, { ...eh, sites: "Pawchive" }).summary).toBe(m.collect_v2_paw_post_search());
  });
});
