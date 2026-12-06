<script lang="ts">
  import Trash2Icon from "@lucide/svelte/icons/trash-2";
  import ChevronDownIcon from "@lucide/svelte/icons/chevron-down";
  import AlertTriangleIcon from "@lucide/svelte/icons/triangle-alert";

  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import type { CollectResolvedEntity, CollectSiteStatus } from "#lib/api/queries/collect.ts";
  import {
    describeSourceSelection,
    type CollectSourceSpec,
    type SourceSelectionState,
  } from "#lib/domain/collect-range.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { cn } from "#lib/utils.ts";

  let {
    sources,
    previousSourcesStart,
    selections,
    activeSourceId,
    siteStatuses,
    resolvedEntity = null,
    authorizingSite = null,
    onselectsource,
    ontoggleenabled,
    onauthorizesite,
    onclearall,
  }: {
    sources: readonly CollectSourceSpec[];
    previousSourcesStart?: string;
    selections: Readonly<Record<string, SourceSelectionState>>;
    activeSourceId: string | null;
    siteStatuses: readonly CollectSiteStatus[];
    resolvedEntity?: CollectResolvedEntity | null;
    authorizingSite?: string | null;
    onselectsource: (sourceId: string) => void;
    ontoggleenabled: (sourceId: string) => void;
    onauthorizesite?: (site: string) => void;
    onclearall: () => void;
  } = $props();

  const SITE_LABELS = $derived<Record<string, string>>({
    danbooru: m.collect_v2_site_danbooru(),
    pixiv: m.collect_v2_site_pixiv(),
    twitter: m.collect_v2_site_twitter(),
    exhentai: m.collect_v2_site_exhentai(),
    pawchive: m.collect_v2_site_pawchive(),
  });

  const componentId = $props.id();
  let collapsedSites = $state<string[]>([]);
  type SourceGroup = { site: string; primary: CollectSourceSpec[]; aliases: CollectSourceSpec[]; previous: CollectSourceSpec[] };
  const sourceGroups = $derived.by(() => {
    const groups: SourceGroup[] = [];
    const previousStartIndex = previousSourcesStart
      ? sources.findIndex((source) => source.id === previousSourcesStart)
      : -1;
    sources.forEach((source, index) => {
      let group = groups.find((item) => item.site === source.site);
      if (!group) {
        group = { site: source.site, primary: [], aliases: [], previous: [] };
        groups.push(group);
      }
      if (previousStartIndex >= 0 && index >= previousStartIndex) group.previous.push(source);
      else if (source.alias_keyword) group.aliases.push(source);
      else group.primary.push(source);
    });
    return groups;
  });

  function toggleSite(site: string) {
    collapsedSites = collapsedSites.includes(site)
      ? collapsedSites.filter((item) => item !== site)
      : [...collapsedSites, site];
  }

  function sourceTypeLabel(source: CollectSourceSpec): string {
    switch (source.badge ?? source.kind) {
      case "account": case "timeline": return m.collect_v2_source_type_account();
      case "artist": return m.collect_v2_source_type_artist();
      case "work": case "single_work":
        return source.site === "pixiv" ? m.collect_v2_source_type_work() : m.collect_v2_source_type_post();
      case "gallery": case "eh_gallery": return m.collect_v2_source_type_gallery();
      case "search": return m.collect_v2_source_type_search();
      case "pool": return m.collect_v2_source_type_pool();
      case "group": case "favorite_group": return m.collect_v2_source_type_group();
      case "favorites": return m.collect_v2_source_type_favorites();
      case "tag": return m.collect_v2_source_type_tag();
      default: return SITE_LABELS[source.site] ?? source.site;
    }
  }
  const unauthorizedSites = $derived(
    siteStatuses.filter((st) => !st.authorized && st.site !== "danbooru" && st.site !== "pawchive"),
  );
</script>

<aside
  class="flex h-full min-h-0 w-full flex-col border-b border-line bg-bg1 md:w-64 md:shrink-0 md:border-r md:border-b-0"
  aria-label={m.collect_v2_sources_heading({ count: sources.length })}
  data-testid="collect-source-rail"
>
  <div class="flex items-center justify-between border-b border-line px-3 py-2">
    <span class="text-xs font-medium text-fg2">
      {m.collect_v2_sources_heading({ count: sources.length })}
    </span>
    {#if sources.length > 0}
      <Button type="button" variant="ghost" size="sm" onclick={onclearall}>
        <Trash2Icon class="size-3.5" data-icon="inline-start" />
        {m.collect_v2_clear_all()}
      </Button>
    {/if}
  </div>

  {#if resolvedEntity}
    <div class="flex flex-wrap items-center gap-1.5 border-b border-line bg-bg2/55 px-3 py-1.5 text-2xs" data-testid="collect-rail-entity">
      <Badge variant="outline" class="px-1.5 py-0 text-2xs">
        {resolvedEntity.kind === "character"
          ? m.collect_entity_kind_character()
          : resolvedEntity.kind === "artist"
            ? m.collect_entity_kind_artist()
            : m.collect_entity_card_tag()}
      </Badge>
      <span class="min-w-0 flex-1 truncate font-mono text-fg">{resolvedEntity.canonical_tag}</span>
      {#if resolvedEntity.is_banned}
        <span class="text-warn" title={m.collect_entity_banned_warn()}>
          <AlertTriangleIcon class="size-3.5" aria-hidden="true" />
        </span>
      {/if}
    </div>
  {/if}

  {#if unauthorizedSites.length > 0}
    <div class="flex flex-col gap-1.5 border-b border-line bg-bg2 px-3 py-2">
      {#each unauthorizedSites as status (status.site)}
        {@const siteLabel = SITE_LABELS[status.site] ?? status.site}
        <div class="flex flex-wrap items-center justify-between gap-2 text-2xs text-warn">
          <div class="flex min-w-0 flex-1 basis-28 items-center gap-1.5" role="status">
            <AlertTriangleIcon class="size-3.5 shrink-0" aria-hidden="true" />
            <span title={status.summary || undefined}>
              {status.state === "unknown"
                ? m.collect_v2_auth_unknown({ site: siteLabel })
                : m.collect_v2_auth_required({ site: siteLabel })}
            </span>
          </div>
          {#if onauthorizesite}
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={authorizingSite === status.site}
              onclick={() => onauthorizesite(status.site)}
            >
              {authorizingSite === status.site ? m.collect_v2_auth_checking() : m.collect_v2_auth_action()}
            </Button>
          {/if}
        </div>
      {/each}
    </div>
  {/if}

  <div class="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto p-2">
    {#if sources.length === 0}
      <p class="px-2 py-4 text-center text-xs text-fg3" data-testid="collect-rail-idle">
        {m.collect_v2_rail_idle()}
      </p>
    {:else}
      {#each sourceGroups as group (group.site)}
        {@const collapsed = collapsedSites.includes(group.site)}
        {@const groupId = `${componentId}-sources-${group.site}`}
        <section class="flex flex-col gap-1" data-source-group={group.site}>
          <h3>
            <button
              type="button"
              class="flex min-h-8 w-full items-center justify-between gap-2 rounded px-2 text-left text-xs font-medium text-fg2 outline-none hover:bg-bg2/60 focus-visible:ring-2 focus-visible:ring-gold"
              aria-expanded={!collapsed}
              aria-controls={groupId}
              data-testid="collect-source-group-toggle"
              onclick={() => toggleSite(group.site)}
            >
              <span class="flex min-w-0 items-center gap-1.5">
                <ChevronDownIcon class={cn("size-3.5 shrink-0 transition-transform", collapsed && "-rotate-90")} aria-hidden="true" />
                <span class="truncate">{SITE_LABELS[group.site] ?? group.site}</span>
              </span>
              <Badge variant="outline" class="px-1.5 py-0 text-2xs tabular-nums">{group.primary.length + group.aliases.length + group.previous.length}</Badge>
            </button>
          </h3>
          <div id={groupId} hidden={collapsed} class="flex flex-col gap-1 pl-2">
            {#snippet sourceRow(source: CollectSourceSpec)}
              {@const state = selections[source.id]}
              {@const active = source.id === activeSourceId}
              {@const checked = state?.enabled ?? false}
              {@const summary = state ? describeSourceSelection(source, state) : m.collect_v2_source_skipped()}
              <div
                class={cn(
                  "flex items-center gap-2 rounded-md border px-2 py-2 transition-colors",
                  active ? "border-line2 bg-bg2" : "border-transparent hover:bg-bg2/60",
                )}
                data-source-id={source.id}
                data-source-active={active ? "true" : "false"}
              >
                <Checkbox
                  checked={checked}
                  aria-label={source.label}
                  onCheckedChange={() => ontoggleenabled(source.id)}
                />
                <button
                  type="button"
                  class="flex min-w-0 flex-1 flex-col gap-1 text-left outline-none focus-visible:ring-2 focus-visible:ring-gold"
                  onclick={() => onselectsource(source.id)}
                >
                  <div class="flex flex-wrap items-center justify-between gap-1.5">
                    <Badge variant="outline" class="px-1.5 py-0 text-2xs">
                      {sourceTypeLabel(source)}
                    </Badge>
                    <span
                      class={cn(
                        "text-2xs tabular-nums",
                        checked ? "font-medium text-fg" : "text-fg3",
                      )}
                    >
                      {summary}
                    </span>
                  </div>
                  <span class="truncate text-xs font-medium text-fg">{source.label}</span>
                </button>
              </div>
            {/snippet}
            {#each group.primary as source (source.id)}
              {@render sourceRow(source)}
            {/each}
            {#if group.aliases.length}
              {#key group.aliases[0].alias_keyword}
                <details class="group">
                  <summary class="flex min-h-8 cursor-pointer list-none items-center gap-1.5 rounded px-2 text-xs text-fg2 outline-none hover:bg-bg2/60 focus-visible:ring-2 focus-visible:ring-gold">
                    <ChevronDownIcon class="size-3.5 shrink-0 -rotate-90 group-open:rotate-0 motion-safe:transition-transform" aria-hidden="true" />
                    <span class="min-w-0 break-words">{m.collect_v2_alias_results({ alias: group.aliases[0].alias_keyword!, count: group.aliases.length })}</span>
                  </summary>
                  <div class="flex flex-col gap-1 pl-2">
                    {#each group.aliases as source (source.id)}
                      {@render sourceRow(source)}
                    {/each}
                  </div>
                </details>
              {/key}
            {/if}
            {#if group.previous.length}
              <h4 class="px-2 pt-2 text-xs font-medium text-fg2">{m.collect_v2_previous_sources()}</h4>
              {#each group.previous as source (source.id)}
                {@render sourceRow(source)}
              {/each}
            {/if}
          </div>
        </section>
      {/each}
      {/if}
  </div>
</aside>
