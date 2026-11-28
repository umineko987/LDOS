import type { CollectResolveResponse } from "#lib/api/queries/collect.ts";
import { m } from "#lib/paraglide/messages.js";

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
