import type { CollectResolveResponse } from "#lib/api/queries/collect.ts";
import { m } from "#lib/paraglide/messages.js";
import type { CollectSite } from "#lib/prefs/prefs.ts";

export type CollectFallbackReason =
  | "directory_error"
  | "artist_not_found"
  | "no_linked_accounts"
  | "site_no_matches";

export interface CollectLookupFallback {
  readonly reason: CollectFallbackReason;
  readonly query: string;
  readonly artistName?: string;
  readonly canTrySiteSearch: boolean;
  readonly hasAuthIssue: boolean;
}

export function collectLookupFeedback(
  response: CollectResolveResponse,
  { sites, query, siteSearch }: { sites: string; query: string; siteSearch: boolean },
) {
  const warnings = [...new Set([
    ...response.warnings,
    ...response.site_statuses.flatMap((status) => status.warnings ?? []),
  ])];
  if (response.resolved_mode !== "keyword") return { summary: null, notice: null, warnings };

  const limited = warnings.length > 0 || response.site_statuses.some((status) => !status.authorized);
  const notice = limited ? m.collect_v2_lookup_incomplete({ sites }) : null;
  const count = response.sources.length;
  let summary: string | null = null;
  if (siteSearch) {
    if (!limited && response.sources[0]?.kind === "search") {
      summary = m.collect_v2_paw_post_search();
    } else if (response.artist && (!limited || response.sources.some((source) => !source.alias_keyword))) {
      summary = m.collect_v2_canonical_results({ sites, name: response.artist.name, count: response.sources.filter((source) => !source.alias_keyword).length });
    } else if (count) {
      summary = m.collect_v2_site_matches({ sites, count });
    } else if (!limited && !response.artist_candidates?.length) {
      summary = m.collect_v2_site_no_matches({ sites });
    }
  } else if (response.artist) {
    const name = response.artist.name;
    if (count) summary = m.collect_v2_artist_sources({ name, sites, count });
    else if (!limited) summary = m.collect_v2_artist_no_accounts({ name, sites });
  } else if (response.artist_candidates?.length) {
    summary = m.collect_v2_artist_choose({ query });
  } else if (!limited) {
    summary = m.collect_v2_artist_not_found();
  }
  return { summary, notice, warnings };
}

/**
 * Derives an actionable fallback guide when a keyword lookup yields zero usable sources
 * (due to Danbooru directory error, missing artist entry, unlinked profiles, or empty site search).
 */
export function collectLookupFallback(params: {
  readonly query: string;
  readonly isUrlInput: boolean;
  readonly resolving: boolean;
  readonly selectedSites: readonly CollectSite[];
  readonly lookups: readonly {
    readonly sites: readonly CollectSite[];
    readonly response?: CollectResolveResponse;
    readonly error?: string;
  }[];
}): CollectLookupFallback | null {
  const trimmed = params.query.trim();
  if (params.resolving || params.isUrlInput || !trimmed || params.lookups.length === 0) {
    return null;
  }
  if (params.lookups.some((group) => (group.response?.artist_candidates?.length ?? 0) > 0)) {
    return null;
  }
  const incomingCount = params.lookups.reduce(
    (sum, group) => sum + (group.response?.sources.length ?? 0),
    0,
  );
  if (incomingCount > 0) return null;

  const hasError = params.lookups.some((group) => group.error !== undefined);
  const hasAuthIssue = params.lookups.some((group) =>
    group.response?.site_statuses.some(
      (st) => !st.authorized && st.site !== "danbooru" && st.site !== "pawchive",
    ),
  );
  const matchedArtist = params.lookups.find((group) => group.response?.artist)?.response?.artist;
  const canTrySiteSearch =
    !params.selectedSites.includes("exhentai") || !params.selectedSites.includes("pawchive");

  if (hasError) {
    return {
      reason: "directory_error",
      query: trimmed,
      canTrySiteSearch: false,
      hasAuthIssue,
    };
  }
  if (matchedArtist) {
    return {
      reason: "no_linked_accounts",
      query: trimmed,
      artistName: matchedArtist.name,
      canTrySiteSearch,
      hasAuthIssue,
    };
  }
  const usesDirectory = params.selectedSites.some(
    (site) => site === "danbooru" || site === "pixiv" || site === "twitter",
  );
  return {
    reason: usesDirectory ? "artist_not_found" : "site_no_matches",
    query: trimmed,
    canTrySiteSearch,
    hasAuthIssue,
  };
}
