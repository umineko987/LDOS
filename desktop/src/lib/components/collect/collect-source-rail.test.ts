import { render } from "svelte/server";
import { describe, expect, it } from "vitest";

import type { CollectSiteStatus } from "#lib/api/queries/collect.ts";
import type { CollectSourceSpec } from "#lib/domain/collect-range.ts";
import { m } from "#lib/paraglide/messages.js";
import CollectSourceRail from "./collect-source-rail.svelte";

const actions = {
  onselectsource: () => {},
  ontoggleenabled: () => {},
  onauthorizesite: () => {},
  onclearall: () => {},
};

async function renderRail(sources: CollectSourceSpec[], siteStatuses: CollectSiteStatus[] = []) {
  return (await render(CollectSourceRail, {
    props: { sources, selections: {}, activeSourceId: null, siteStatuses, ...actions },
  })).body;
}

describe("collect source rail", () => {
  it.each([
    ["twitter", "timeline", "account", "work", m.collect_v2_source_type_account],
    ["pixiv", "timeline", "artist", "work", m.collect_v2_source_type_artist],
    ["danbooru", "search", "artist", "post", m.collect_v2_source_type_artist],
    ["pixiv", "single_work", "work", "work", m.collect_v2_source_type_work],
    ["twitter", "single_work", "work", "work", m.collect_v2_source_type_post],
    ["danbooru", "search", "work", "post", m.collect_v2_source_type_post],
    ["exhentai", "eh_gallery", undefined, "page", m.collect_v2_source_type_gallery],
    ["pawchive", "search", "search", "work", m.collect_v2_source_type_search],
  ] as const)("labels %s / %s / %s by source type", async (site, kind, badge, unit_kind, name) => {
    const body = await renderRail([{ id: "source", site, kind, badge, unit_kind, label: "Title", default_mode: "all" }]);
    expect(body).toContain(`data-source-group="${site}"`);
    expect(body.replace(/<!--[^>]*-->/g, "")).toContain(`>${name()}</span>`);
  });

  it("shows quiet idle state and sign-in separately when there are no sources", async () => {
    const body = await renderRail([], [{ site: "exhentai", authorized: false, state: "required", summary: "" }]);
    expect(body).toContain(m.collect_v2_rail_idle());
    expect(body).toContain(m.collect_v2_auth_required({ site: m.collect_v2_site_exhentai() }));
    expect(body).toContain(m.collect_v2_auth_action());
    expect(body).not.toContain(m.collect_v2_site_no_matches({ sites: m.collect_v2_site_exhentai() }));
  });
});
