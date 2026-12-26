<script lang="ts">
  import ArrowLeftIcon from "@lucide/svelte/icons/arrow-left";
  import BookmarkCheckIcon from "@lucide/svelte/icons/bookmark-check";
  import BookmarkPlusIcon from "@lucide/svelte/icons/bookmark-plus";
  import CheckIcon from "@lucide/svelte/icons/check";
  import CompassIcon from "@lucide/svelte/icons/compass";
  import Link2Icon from "@lucide/svelte/icons/link-2";
  import LoaderCircleIcon from "@lucide/svelte/icons/loader-circle";
  import SearchIcon from "@lucide/svelte/icons/search";
  import Settings2Icon from "@lucide/svelte/icons/settings-2";
  import TriangleAlertIcon from "@lucide/svelte/icons/triangle-alert";
  import { createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { onDestroy, untrack } from "svelte";
  import { toast } from "svelte-sonner";

  import { resolve } from "$app/paths";
  import { captionsQuery } from "#lib/api/queries/captions.ts";
  import BackfillResult from "./backfill-result.svelte";
  import { useApi } from "#lib/api/context.ts";
  import { isAbortError } from "#lib/api/errors.ts";
  import { apiErrorMessage } from "#lib/api/messages.ts";
  import {
    applyCleanQueryFilter,
    browseCollect,
    collectMediaUrl,
    collectPreviewCapacity,
    countCollect,
    createCollectSubmitTracker,
    resolveCollect,
    submitCollect,
    type CollectDatasetKind,
    type CollectEntityCandidate,
    type CollectEntityKind,
    type CollectResolvedEntity,
    type CollectResolveResponse,
    type CollectSubmitResponse,
    type CollectSiteStatus,
  } from "#lib/api/queries/collect.ts";
  import { createDanbooruRequestScope } from "#lib/api/queries/danbooru.ts";
  import {
    datasetDetailQuery,
    datasetKeys,
    invalidateForDatasetEvent,
    updateDataset,
    type DatasetDetail,
  } from "#lib/api/queries/datasets.ts";
  import { accounts, accountsQuery, networkKeys } from "#lib/api/queries/network.ts";
  import {
    createSubscriptions,
    invalidateSubscriptions,
    subscriptionsQuery,
    type SubscriptionCreateItem,
  } from "#lib/api/queries/subscriptions.ts";
  import { useSubscriptionEvents } from "#lib/api/queries/subscriptions-live.svelte.ts";
  import Segmented from "#lib/components/segmented.svelte";
  import { Badge } from "#lib/components/ui/badge/index.ts";
  import { Button } from "#lib/components/ui/button/index.ts";
  import { Checkbox } from "#lib/components/ui/checkbox/index.ts";
  import { Kbd } from "#lib/components/ui/kbd/index.ts";
  import { Textarea } from "#lib/components/ui/textarea/index.ts";
  import type { BasePriorTier } from "#lib/domain/knowledge-types.ts";
  import {
    bindEntityToTrainingBrief,
    storedTrainingBrief,
    withTrainingBrief,
  } from "#lib/domain/training-brief.ts";
  import {
    clickCollectItem,
    compileSubmitSources,
    defaultSelectionForSource,
    estimateSelectedCount,
    isItemExplicitlyExcluded,
    isItemSelected,
    mergeBrowseItems,
    patchDanbooruQueryFilters,
    selectOnlyNewItems,
    selectUntilItem,
    setPageRange,
    setRangeMode,
    setTopN,
    toggleSourceEnabled,
    type CollectRangeMode,
    type CollectSourceSpec,
    type DanbooruRating,
    type DanbooruSort,
    type SourceSelectionState,
  } from "#lib/domain/collect-range.ts";
  import { accountsView, authorizingSite } from "#lib/domain/network.ts";
  import {
    buildEhSearchSource,
    buildSubscriptionSeeds,
    isSubscribableSource,
    normalizeSourceSignature,
  } from "#lib/domain/subscriptions.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { prefs } from "#lib/prefs/prefs.svelte.ts";
  import { COLLECT_SITES, type CollectSite } from "#lib/prefs/prefs.ts";

  import CollectCard from "./collect-card.svelte";
  import {
    clearCollectDraft,
    readCollectDraft,
    readCollectMemoryPages,
    writeCollectDraft,
    writeCollectMemoryPages,
    type CollectDraftLookup,
    type CollectSourcePageCache,
  } from "./collect-draft.ts";
  import { collectLookupFallback, collectLookupFeedback } from "./collect-lookup-feedback.ts";
  import CollectRangeBar from "./collect-range-bar.svelte";
  import CollectSourceRail from "./collect-source-rail.svelte";
  import { PreviewQueue } from "./preview-queue.ts";

  let {
    datasetId,
    datasetKind,
    directed = false,
    initialQuery,
    initialEntityKind,
    initialSite,
    onback,
    onjobs,
    onnetworksettings,
  }: {
    datasetId: string;
    datasetKind?: CollectDatasetKind;
    directed?: boolean;
    initialQuery?: string;
    initialEntityKind?: CollectEntityKind;
    initialSite?: CollectSite;
    onback: () => void;
    onjobs: (batchId: string) => void;
    onnetworksettings?: () => void;
  } = $props();

  const URL_OR_HANDLE_RE = /^(?:[a-zA-Z][a-zA-Z0-9+.-]*:\/\/|(?:https?|ftp|file|javascript|data|mailto):|\/\/|(?:www\.|mobile\.)?(?:pixiv\.net|x\.com|twitter\.com|danbooru\.donmai\.us|e-hentai\.org|exhentai\.org|pawchive\.(?:pw|st))(?:[/:?#]|$)|@[A-Za-z0-9_]{1,15}$)/;

  const uid = $props.id();
  const api = useApi();
  const client = useQueryClient();
  let resolveController = new AbortController();
  const browseScope = createDanbooruRequestScope();
  const submitTracker = createCollectSubmitTracker();
  let countController = new AbortController();
  const previews = new PreviewQueue();

  onDestroy(() => {
    resolveController.abort();
    browseScope.cancel();
    countController.abort();
    previews.setLimit(0);
  });

  let omniboxEl = $state<HTMLTextAreaElement | null>(null);
  let input = $state("");
  let entityKind = $state<CollectEntityKind>("auto");
  let cleanFilter = $state(false);
  let backfillSites = $state.raw<CollectSite[]>([]);
  let baseline = $state.raw<Set<string>>();
  let backfillResult = $state.raw<CollectSubmitResponse>();
  let disposed = false;
  onDestroy(() => { disposed = true; });
  const selectedSites = $derived(directed ? backfillSites : prefs.collectSites);
  function setSites(sites: readonly CollectSite[]) {
    if (directed) backfillSites = [...new Set(sites)];
    else prefs.setCollectSites(sites);
  }
  function toggleSite(site: CollectSite) {
    if (directed) setSites(selectedSites.includes(site) ? selectedSites.filter(s => s !== site) : [...selectedSites, site]);
    else prefs.toggleCollectSite(site);
  }
  let backfillBanner = $state(false);
  let appliedPrefillKey = $state<string | null>(null);
  let lookups = $state.raw<CollectDraftLookup[]>([]);
  let chosenArtistId = $state<number | undefined>(undefined);
  const artistChoiceGroup = $derived(lookups.find((group) => group.response?.artist_candidates?.length));
  const resolvedEntity = $derived<CollectResolvedEntity | null>(
    lookups.find((group) => group.response?.resolved_entity)?.response?.resolved_entity ?? null,
  );
  const entityCandidates = $derived<readonly CollectEntityCandidate[]>(
    lookups.find((group) => group.response?.entity_candidates?.length)?.response?.entity_candidates ?? [],
  );
  const resolving = $derived(lookups.some((group) => !group.response && group.error === undefined));
  let submitError = $state<string | null>(null);
  let submitting = $state(false);
  let subscribeOnSubmit = $state(false);
  let subscribingSourceId = $state<string | null>(null);
  let pendingAuthSite = $state<string | null>(null);

  const subscriptionsHref = $derived(`#/datasets/${encodeURIComponent(datasetId)}/collect/subscriptions`);
  const subsQuery = createQuery(() => ({
    ...subscriptionsQuery(api, datasetId),
    retry: false,
  }));
  useSubscriptionEvents(() => datasetId);
  const subscribedSignatures = $derived(
    new Set((subsQuery.data?.items ?? []).map((item) => item.canonical_key)),
  );

  const entityKindOptions = $derived<{ value: CollectEntityKind; label: string }[]>([
    { value: "auto", label: m.collect_entity_kind_auto() },
    { value: "character", label: m.collect_entity_kind_character() },
    { value: "artist", label: m.collect_entity_kind_artist() },
    { value: "tag", label: m.collect_entity_kind_tag() },
  ]);

  const PRIOR_LABELS: Record<BasePriorTier, () => string> = {
    strong: m.knowledge_prior_strong,
    moderate: m.knowledge_prior_moderate,
    sparse: m.knowledge_prior_sparse,
    unlisted: m.knowledge_prior_unlisted,
  };

  const PRIOR_TONE: Record<BasePriorTier, string> = {
    strong: "border-ok/35 bg-ok-12 text-ok",
    moderate: "border-info/35 bg-info-12 text-info",
    sparse: "border-warn/35 bg-warn-12 text-warn",
    unlisted: "border-line2 bg-bg2 text-fg2",
  };

  let sources = $state.raw<CollectSourceSpec[]>([]);
  let selections = $state.raw<Record<string, SourceSelectionState>>({});
  let pagesBySource = $state.raw<Record<string, CollectSourcePageCache>>({});
  const siteStatuses = $derived(lookups.flatMap((group) => group.response?.site_statuses ?? []));
  const incomingSources = $derived(lookups.flatMap((group) => group.response?.sources ?? []));
  let activeSourceId = $state<string | null>(null);
  let hydratedDatasetId = $state<string | null>(null);

  $effect(() => {
    const id = datasetId;
    untrack(() => {
      resolveController.abort();
      browseScope.cancel();
      countController.abort();
      countController = new AbortController();
      submitTracker.reset();

      const draft = directed ? null : readCollectDraft(id);
      if (draft) {
        input = draft.input;
        if (draft.sites.length > 0) setSites(draft.sites);
        chosenArtistId = draft.chosenArtistId;
        lookups = [...draft.lookups];
        sources = [...draft.sources];
        selections = { ...draft.selections };
        activeSourceId = draft.activeSourceId;
        pagesBySource = readCollectMemoryPages(id);
        submitError = null;
        hydratedDatasetId = id;
        if (draft.activeSourceId && !pagesBySource[draft.activeSourceId]) {
          void loadSourcePage(draft.activeSourceId, false);
        }
      } else {
        input = "";
        chosenArtistId = undefined;
        lookups = [];
        sources = [];
        selections = {};
        pagesBySource = {};
        activeSourceId = null;
        submitError = null;
        hydratedDatasetId = id;
      }
    });
  });

  $effect(() => {
    if (directed || hydratedDatasetId !== datasetId) return;
    writeCollectDraft({
      datasetId,
      input,
      sites: selectedSites,
      chosenArtistId,
      lookups,
      sources,
      selections,
      activeSourceId,
    });
  });

  $effect(() => {
    if (directed || hydratedDatasetId !== datasetId) return;
    writeCollectMemoryPages(datasetId, pagesBySource);
  });

  // 补采只预填本页，用户确认站点和词条后才开始搜索。
  $effect(() => {
    const q = initialQuery?.trim() ?? "";
    const kind = initialEntityKind;
    const site = initialSite;
    if (hydratedDatasetId !== datasetId || !q) return;
    const key = `${datasetId}|${q}|${kind ?? ""}|${site ?? ""}`;
    if (appliedPrefillKey === key) return;
    untrack(() => {
      appliedPrefillKey = key;
      input = q;
      backfillBanner = true;
      if (kind) entityKind = kind;
      if (directed) {
        setSites(site ? [site] : [...prefs.collectSites]);
        return;
      }
      if (site && !selectedSites.includes(site)) {
        setSites([...selectedSites, site]);
      }
      lookups = [];
      void handleResolve(q);
    });
  });

  const previousSourcesStart = $derived.by(() => {
    if (!lookups.some((group) => group.sites.length > 0)) return undefined;
    const current = new Set(incomingSources.map((source) => source.id));
    return sources.find((source) => !current.has(source.id))?.id;
  });
  const siteLabels = $derived<Record<CollectSite, string>>({
    danbooru: m.collect_v2_site_danbooru(),
    pixiv: m.collect_v2_site_pixiv(),
    twitter: m.collect_v2_site_twitter(),
    exhentai: m.collect_v2_site_exhentai(),
    pawchive: m.collect_v2_site_pawchive(),
  });
  const isUrlInput = $derived.by(() => {
    const tokens = input.trim().split(/\s+/).filter(Boolean);
    return tokens.length > 0 && tokens.every((tok) => URL_OR_HANDLE_RE.test(tok));
  });

  const fallbackGuide = $derived(
    collectLookupFallback({
      query: input,
      isUrlInput,
      resolving,
      selectedSites: selectedSites,
      lookups,
    }),
  );

  const accountsQ = createQuery(() => ({
    ...accountsQuery(api),
    refetchInterval: (current) =>
      current.state.data && authorizingSite(accountsView(current.state.data)) ? 2000 : false,
  }));

  const accountStatuses = $derived.by(() => {
    if (!accountsQ.data) return [];
    const view = accountsView(accountsQ.data);
    return view.accounts;
  });

  const effectiveSiteStatuses = $derived.by(() => {
    const bySite = new Map<string, CollectSiteStatus>(
      siteStatuses.map((st) => [st.site, st]),
    );
    for (const acc of accountStatuses) {
      const existing = bySite.get(acc.site);
      if (existing) {
        bySite.set(acc.site, {
          ...existing,
          authorized: acc.authorized,
          state: acc.session ? "authorizing" : acc.state,
          summary: acc.summary || existing.summary,
        });
      }
    }
    return [...bySite.values()];
  });

  const activeSource = $derived(
    sources.find((s) => s.id === activeSourceId) ?? null,
  );
  const activeSelection = $derived(
    activeSource ? selections[activeSource.id] ?? null : null,
  );
  const activeCache = $derived(
    activeSource ? pagesBySource[activeSource.id] ?? null : null,
  );

  const capacity = createQuery(() => {
    const site = activeSource?.site as CollectSite | undefined;
    return {
      queryKey: ["collect", "preview-capacity", site],
      enabled: !!site && !!activeCache?.items.length,
      queryFn: ({ signal }: { signal: AbortSignal }) => collectPreviewCapacity(api, site!, signal),
      refetchInterval: 3000,
    };
  });
  $effect(() => previews.setLimit(capacity.data?.limit ?? 0));

  const compiledSubmit = $derived.by(() => {
    const entries: { source: CollectSourceSpec; state: SourceSelectionState }[] = [];
    for (const source of sources) {
      const state = selections[source.id];
      if (state) entries.push({ source, state });
    }
    return compileSubmitSources(entries);
  });

  const subscribableCompiled = $derived(
    compiledSubmit.filter(
      ({ source }) => isSubscribableSource(source) && !subscribedSignatures.has(normalizeSourceSignature(source)),
    ),
  );

  const ehSearchCandidate = $derived.by(() => {
    if (isUrlInput) return null;
    const q = input.trim();
    if (!q) return null;
    const hasEhLookup = lookups.some((group) => group.sites.includes("exhentai") && group.response);
    if (!hasEhLookup) return null;
    return buildEhSearchSource(q);
  });

  const ehSearchSubscribed = $derived(
    ehSearchCandidate ? subscribedSignatures.has(normalizeSourceSignature(ehSearchCandidate)) : false,
  );

  const footerTotals = $derived.by(() => {
    let exactSum = 0;
    let approximate = false;
    let unknown = false;
    let sourceCount = 0;
    for (const { source } of compiledSubmit) {
      const state = selections[source.id];
      const est = estimateSelectedCount(source, state);
      if (est.count === 0 && !est.approximate) continue;
      sourceCount += 1;
      if (est.count === null) {
        unknown = true;
      } else {
        exactSum += est.count;
        if (est.approximate) approximate = true;
      }
    }
    return { sourceCount, count: exactSum, approximate, unknown };
  });

  const footerCountLabel = $derived.by(() => {
    if (footerTotals.sourceCount === 0) return "";
    if (footerTotals.unknown) {
      return m.collect_v2_count_unknown();
    }
    if (footerTotals.approximate) {
      return m.collect_v2_count_approx({ count: footerTotals.count });
    }
    return m.collect_v2_count_exact({ count: footerTotals.count });
  });

  function updateInput(next: string) {
    input = next;
    backfillBanner = false;
    resolveController.abort();
    lookups = [];
    if (directed) {
      // Selections belong only to the exact search the user reviewed.
      browseScope.cancel();
      countController.abort();
      countController = new AbortController();
      submitTracker.reset();
      chosenArtistId = undefined;
      sources = [];
      selections = {};
      pagesBySource = {};
      activeSourceId = null;
      submitError = null;
    }
  }

  function applyResolved(direct: boolean, keepActive: boolean) {
    const incoming = incomingSources.map((source) =>
      cleanFilter && source.site === "danbooru" && source.kind === "search" && source.query
        ? { ...source, query: applyCleanQueryFilter(source.query, true) }
        : source,
    );
    const existing = new Map(sources.map((source) => [source.id, source]));
    const byId = new Map<string, CollectSourceSpec>();
    for (const source of incoming) {
      const previous = existing.get(source.id);
      byId.set(source.id, previous ? { ...previous, query: source.query, alias_keyword: source.alias_keyword } : source);
    }
    for (const source of sources) {
      if (!byId.has(source.id) && (direct || selections[source.id]?.enabled)) byId.set(source.id, source);
    }
    sources = [...byId.values()];
    selections = Object.fromEntries(sources.map((source) => [
      source.id, selections[source.id] ?? (directed
        ? { ...defaultSelectionForSource(source, false), mode: "explicit" as const }
        : defaultSelectionForSource(source, source.auto_enable ?? direct)),
    ]));
    const activeAlias = activeSourceId ? byId.get(activeSourceId)?.alias_keyword : undefined;
    if (activeSourceId && (!byId.has(activeSourceId) || (activeAlias && activeAlias !== existing.get(activeSourceId)?.alias_keyword))) {
      browseScope.cancel();
      activeSourceId = null;
    }
    pagesBySource = Object.fromEntries(Object.entries(pagesBySource).filter(([id]) => byId.has(id)));
    const firstVisible = incoming.find((source) => !source.alias_keyword);
    if (firstVisible && (!keepActive || !activeSourceId)) selectSource(firstVisible.id);
  }

  function independent(site: CollectSite) {
    return site === "exhentai" || site === "pawchive";
  }

  function resolveMeta(): { entity_kind?: CollectEntityKind; dataset_kind?: CollectDatasetKind } {
    return {
      ...(entityKind !== "auto" ? { entity_kind: entityKind } : { entity_kind: "auto" }),
      ...(datasetKind ? { dataset_kind: datasetKind } : {}),
    };
  }

  async function resolveGroup(query: string, group: CollectDraftLookup, signal: AbortSignal, artistId?: number): Promise<CollectResolveResponse | undefined> {
    const direct = group.sites.length === 0;
    let result: CollectDraftLookup;
    try {
      const response = await resolveCollect(api, datasetId,
        direct
          ? { input: query, ...resolveMeta() }
          : { input: query, sites: [...group.sites], artist_id: artistId, ...resolveMeta() }, signal);
      result = { sites: [...group.sites], response };
    } catch (error) {
      result = { sites: [...group.sites], error: apiErrorMessage(error) };
    }
    if (signal.aborted) return;
    if (artistId === undefined && chosenArtistId !== undefined && result.response?.artist_candidates?.some((artist) => artist.id === chosenArtistId)) {
      return resolveGroup(query, group, signal, chosenArtistId);
    }
    const keepActive = incomingSources.length > 0;
    lookups = lookups.map((item) => item === group ? result : item);
    applyResolved(direct, keepActive);
    return result.response;
  }

  async function handleResolve(query: string) {
    if (!query || resolving || query !== input.trim()) return;
    submitTracker.reset();
    resolveController.abort();
    resolveController = new AbortController();
    chosenArtistId = undefined;
    submitError = null;
    const directory = selectedSites.filter((site) => !independent(site));
    const groups = isUrlInput ? [[]] : [directory, ...selectedSites.filter(independent).map((site) => [site])]
      .filter((sites) => sites.length > 0);
    lookups = groups.map((sites) => ({ sites }));
    const signal = resolveController.signal;
    if (lookups.length === 1) {
      await resolveGroup(query, lookups[0], signal);
      return;
    }
    // Look up identity separately from registered accounts: a site failure after
    // disambiguation is local, but a failed directory lookup must stop all groups.
    let identity: CollectResolveResponse;
    try {
      identity = await resolveCollect(api, datasetId, { input: query, sites: ["danbooru"], ...resolveMeta() }, signal);
    } catch (error) {
      if (!signal.aborted) {
        lookups = [{ sites: ["danbooru"], error: apiErrorMessage(error) }];
        applyResolved(false, false);
      }
      return;
    }
    if (signal.aborted) return;
    lookups = lookups.map((group) => identity.artist_candidates?.length || (group.sites.length === 1 && group.sites[0] === "danbooru")
      ? { ...group, response: identity } : group);
    applyResolved(false, false);
    for (const group of lookups) {
      if (!group.response) void resolveGroup(query, group, signal, identity.artist?.id);
    }
  }

  function pickEntity(tag: string, kind: CollectEntityKind) {
    entityKind = kind;
    updateInput(tag);
    void handleResolve(tag);
  }

  function enablePixivAndTwitter() {
    const next = new Set<CollectSite>(selectedSites);
    next.add("pixiv");
    next.add("twitter");
    setSites([...next]);
    const q = input.trim();
    if (q) {
      lookups = [];
      void handleResolve(q);
    }
  }

  function toggleCleanFilter(enabled: boolean) {
    cleanFilter = enabled;
    const changedIds = new Set<string>();
    sources = sources.map((source) => {
      if (source.site !== "danbooru" || source.kind !== "search" || !source.query) return source;
      const nextQuery = applyCleanQueryFilter(source.query, enabled);
      if (nextQuery === source.query) return source;
      changedIds.add(source.id);
      return { ...source, query: nextQuery, total: null };
    });
    if (changedIds.size > 0) {
      pagesBySource = Object.fromEntries(
        Object.entries(pagesBySource).filter(([id]) => !changedIds.has(id)),
      );
      if (activeSourceId && changedIds.has(activeSourceId)) {
        void loadSourcePage(activeSourceId, false);
      }
    }
  }

  function chooseArtist(artistId: number) {
    chosenArtistId = artistId;
    for (const group of lookups) {
      if (!group.response?.artist_candidates?.some((artist) => artist.id === artistId)) continue;
      const pending = { sites: [...group.sites] };
      lookups = lookups.map((item) => item === group ? pending : item);
      void resolveGroup(input.trim(), pending, resolveController.signal, artistId);
    }
  }

  function focusOmniboxForUrl() {
    omniboxEl?.focus();
    omniboxEl?.select();
  }

  function trySiteSearchFallback() {
    const query = input.trim();
    if (!query || resolving) return;
    setSites([...selectedSites, "exhentai", "pawchive"]);
    lookups = [];
    void handleResolve(query);
  }

  function selectSource(sourceId: string) {
    if (activeSourceId && activeSourceId !== sourceId) {
      const previous = pagesBySource[activeSourceId];
      if (previous?.loading) {
        browseScope.cancel();
        pagesBySource = { ...pagesBySource, [activeSourceId]: { ...previous, loading: false } };
      }
    }
    activeSourceId = sourceId;
    const cache = pagesBySource[sourceId];
    if (!cache || (!cache.loading && cache.items.length === 0 && !cache.error)) {
      void loadSourcePage(sourceId, false);
    }
  }

  async function loadSourcePage(sourceId: string, append: boolean) {
    const source = sources.find((s) => s.id === sourceId);
    if (!source) return;

    const prev = pagesBySource[sourceId] ?? {
      items: [],
      nextCursor: "",
      total: source.total ?? null,
      loading: false,
      error: null,
    };
    const cursor = append ? prev.nextCursor : "";
    if (append && !cursor) return;

    pagesBySource = {
      ...pagesBySource,
      [sourceId]: { ...prev, loading: true, error: null },
    };

    const req = browseScope.begin();
    const deferCount = !append && source.site === "danbooru" && source.kind === "search";
    try {
      const res = await browseCollect(
        api,
        datasetId,
        { source, cursor, limit: 48, ...(deferCount && { include_count: false }) },
        req.signal,
      );
      if (!req.isCurrent()) return;

      const mergedItems = append ? mergeBrowseItems(prev.items, res.items) : res.items;
      const total = res.total ?? res.source.total ?? pagesBySource[sourceId].total;

      sources = sources.map((s) => (s.id === sourceId ? { ...s, total } : s));
      pagesBySource = {
        ...pagesBySource,
        [sourceId]: {
          items: mergedItems,
          nextCursor: res.next_cursor,
          total,
          loading: false,
          error: null,
        },
      };
      if (deferCount && total === null) void loadCount(source, countController.signal);
    } catch (error) {
      if (!isAbortError(error) && req.isCurrent()) {
        pagesBySource = {
          ...pagesBySource,
          [sourceId]: { ...pagesBySource[sourceId], loading: false, error: apiErrorMessage(error) },
        };
      }
    }
  }

  async function loadCount(source: CollectSourceSpec, signal: AbortSignal) {
    try {
      const { total } = await countCollect(api, datasetId, { source }, signal);
      const current = sources.find((s) => s.id === source.id);
      if (total == null || signal.aborted || !current || current.query !== source.query) return;
      sources = sources.map((s) => (s.id === source.id ? { ...s, total } : s));
      pagesBySource = { ...pagesBySource, [source.id]: { ...pagesBySource[source.id], total } };
    } catch {
      // Optional metadata: an unavailable count must not hide browsable posts.
    }
  }

  function patchSelection(sourceId: string, updater: (cur: SourceSelectionState) => SourceSelectionState) {
    const cur = selections[sourceId];
    if (!cur) return;
    selections = { ...selections, [sourceId]: updater(cur) };
    submitError = null;
  }

  function updateDanbooruFilters(patch: { sort?: DanbooruSort; rating?: DanbooruRating }) {
    if (!activeSource || activeSource.site !== "danbooru" || activeSource.kind !== "search") return;
    const nextQuery = patchDanbooruQueryFilters(activeSource.query ?? "", patch);
    const updatedSource: CollectSourceSpec = {
      ...activeSource,
      query: nextQuery,
      total: null,
    };
    sources = sources.map((s) => (s.id === activeSource.id ? updatedSource : s));
    const { [activeSource.id]: _dropped, ...restPages } = pagesBySource;
    pagesBySource = restPages;
    void loadSourcePage(activeSource.id, false);
  }

  async function authorizeSite(site: string) {
    const account = accountStatuses.find((item) => item.site === site);
    const kind = account?.authorize ?? (site === "pixiv" ? "oauth" : "managed_browser");
    pendingAuthSite = site;
    try {
      await accounts.authorize(api, site as "pixiv" | "twitter" | "exhentai", kind);
      await client.invalidateQueries({ queryKey: networkKeys.accounts() });
    } catch (error) {
      toast.error(apiErrorMessage(error));
    } finally {
      pendingAuthSite = null;
    }
  }

  function clearAll() {
    resolveController.abort();
    browseScope.cancel();
    countController.abort();
    countController = new AbortController();
    submitTracker.reset();
    chosenArtistId = undefined;
    sources = [];
    selections = {};
    pagesBySource = {};
    activeSourceId = null;
    lookups = [];
    submitError = null;
  }

  function buildCreateItem(source: CollectSourceSpec): SubscriptionCreateItem {
    const loaded = pagesBySource[source.id]?.items ?? [];
    const seeds = buildSubscriptionSeeds(source, loaded);
    return {
      source,
      label: source.label,
      ...(resolvedEntity?.canonical_tag ? { entity_tag: resolvedEntity.canonical_tag } : {}),
      init_baseline: seeds.init_baseline,
      ...(seeds.seed_head_ids ? { seed_head_ids: [...seeds.seed_head_ids] } : {}),
      ...(seeds.seed_member_ids ? { seed_member_ids: [...seeds.seed_member_ids] } : {}),
    };
  }

  async function subscribeSources(sources: SubscriptionCreateItem[]) {
    const { created, skipped_keys } = await createSubscriptions(api, datasetId, { sources, skip_existing: true });
    invalidateSubscriptions(client, datasetId);
    const pending = created.filter((sub) => sub.baseline_state !== "ready" && sub.last_check_status === "never");
    const failed = created.filter((sub) => sub.last_check_status !== "never" && sub.last_check_status !== "ok");
    if (failed.length > 0) {
      const first = failed[0]!;
      toast.warning(m.collect_v2_sub_not_ready({ count: failed.length, label: first.label }), {
        description: first.last_error_message || undefined,
      });
    } else if (pending.length > 0) {
      toast.info(m.collect_v2_sub_initializing({ count: pending.length }));
    } else if (created.length > 0) {
      toast.success(sources.length === 1
        ? m.collect_v2_sub_added({ label: created[0]!.label })
        : m.collect_v2_sub_on_submit_done({ count: created.length }));
    } else if (skipped_keys.length > 0) {
      toast.info(m.collect_v2_sub_already());
    }
  }

  async function subscribeOne(source: CollectSourceSpec) {
    if (subscribingSourceId) return;
    subscribingSourceId = source.id;
    try {
      await subscribeSources([buildCreateItem(source)]);
    } catch (error) {
      if (!isAbortError(error)) toast.error(apiErrorMessage(error));
    } finally {
      subscribingSourceId = null;
    }
  }

  async function handleSubmit() {
    if (compiledSubmit.length === 0 || submitting) return;
    submitting = true;
    submitError = null;

    const { body, key } = submitTracker.attemptFor({ sources: compiledSubmit });
    const entityToBind = directed ? null : resolvedEntity;
    const toSubscribe: SubscriptionCreateItem[] = subscribeOnSubmit
      ? subscribableCompiled.map(({ source }) => buildCreateItem(source))
      : [];

    try {
      if (directed && !baseline) {
        try {
          const captions = await client.fetchQuery({ ...captionsQuery(api, datasetId), staleTime: 0, retry: false });
          baseline = new Set(captions.list.items.map(item => item.asset_id));
        } catch {
          // A failed baseline is shown as unknown and never counted as zero.
        }
        if (disposed) return;
      }
      const res = await submitCollect(api, datasetId, body, key);
      submitTracker.reset();

      if (toSubscribe.length > 0) {
        try {
          await subscribeSources(toSubscribe);
        } catch (subErr) {
          if (!isAbortError(subErr)) {
            toast.error(m.collect_v2_sub_on_submit_partial({ reason: apiErrorMessage(subErr) }));
          }
        }
      }

      if (entityToBind?.canonical_tag) {
        void (async () => {
          try {
            const detail =
              client.getQueryData<DatasetDetail>(datasetKeys.detail(datasetId)) ??
              (await client.fetchQuery(datasetDetailQuery(api, datasetId)));
            const currentBrief = storedTrainingBrief(detail?.config);
            if (!currentBrief || currentBrief.targetEntities.length === 0) {
              const targetKind = datasetKind ?? detail?.kind ?? "character";
              const nextBrief = bindEntityToTrainingBrief(currentBrief, targetKind, {
                canonical_tag: entityToBind.canonical_tag,
                kind: entityToBind.kind,
                display_name: entityToBind.other_names[0] || entityToBind.canonical_tag,
                base_prior_tier: entityToBind.base_prior_tier || undefined,
                copyright: entityToBind.copyright,
                danbooru_count: entityToBind.danbooru_count,
                solo_count: entityToBind.solo_count,
                is_banned: entityToBind.is_banned,
              });
              const updated = await updateDataset(api, datasetId, {
                config: withTrainingBrief(detail?.config, nextBrief), expected_config: detail?.config ?? {},
              });
              client.setQueryData<DatasetDetail>(datasetKeys.detail(datasetId), updated);
              void client.invalidateQueries({ queryKey: datasetKeys.list() });
            }
          } catch {
            // Non-blocking: entity auto-binding must not interrupt collect submission.
          }
        })();
      }

      void client.invalidateQueries({ queryKey: datasetKeys.crawls(datasetId) });
      invalidateForDatasetEvent(client, "dataset.updated", {
        dataset_id: datasetId,
        reason: "roots",
      });

      if (directed) { backfillResult = res; return; }

      const baseMsg = res.batch_id
        ? res.reused_count > 0
          ? m.collect_v2_result_reused({ reused: res.reused_count, queued: res.queued_sources })
          : m.collect_v2_result_queued({ queued: res.queued_sources })
        : res.reused_count > 0
          ? m.collect_v2_result_reused_only({ reused: res.reused_count })
          : m.collect_v2_result_none();
      const skipSuffix =
        res.skipped_count > 0 ? m.collect_v2_result_skipped({ skipped: res.skipped_count }) : "";

      const batchId = res.batch_id;
      input = "";
      chosenArtistId = undefined;
      sources = [];
      selections = {};
      pagesBySource = {};
      activeSourceId = null;
      lookups = [];
      clearCollectDraft(datasetId);
      onback();

      if (batchId) {
        toast.success(`${baseMsg}${skipSuffix}`, {
          action: {
            label: m.collect_crawl_view(),
            onClick: () => onjobs(batchId),
          },
        });
      } else {
        toast.success(`${baseMsg}${skipSuffix}`);
      }
    } catch (error) {
      if (!isAbortError(error)) {
        submitError = apiErrorMessage(error);
      }
    } finally {
      submitting = false;
    }
  }

  function onInputKeydown(event: KeyboardEvent) {
    if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
      event.preventDefault();
      void handleResolve(input.trim());
    }
  }
</script>

{#snippet fallbackActions(guide: NonNullable<typeof fallbackGuide>)}
  <div class="flex flex-wrap items-center gap-2">
    {#if guide.reason === "directory_error"}
      <Button
        type="button"
        size="sm"
        variant="secondary"
        onclick={() => void handleResolve(input.trim())}
      >
        {m.common_retry()}
      </Button>
    {/if}
    {#if guide.canTrySiteSearch}
      <Button
        type="button"
        size="sm"
        variant="secondary"
        data-testid="collect-fallback-site-search"
        onclick={trySiteSearchFallback}
      >
        {m.collect_v2_fallback_btn_site_search()}
      </Button>
    {/if}
    <Button
      type="button"
      size="sm"
      variant="outline"
      data-testid="collect-fallback-paste"
      onclick={focusOmniboxForUrl}
    >
      <Link2Icon class="size-3.5" data-icon="inline-start" />
      {m.collect_v2_fallback_btn_paste_url()}
    </Button>
    {#if guide.reason === "directory_error" || guide.hasAuthIssue}
      {#if onnetworksettings}
        <Button type="button" size="sm" variant="ghost" onclick={onnetworksettings}>
          <Settings2Icon class="size-3.5" data-icon="inline-start" />
          {m.collect_v2_network_settings()}
        </Button>
      {:else}
        <Button size="sm" variant="ghost" href={resolve("/settings/network")}>
          <Settings2Icon class="size-3.5" data-icon="inline-start" />
          {m.collect_v2_network_settings()}
        </Button>
      {/if}
    {/if}
  </div>
{/snippet}

{#if backfillResult}
  <BackfillResult dataset={datasetId} result={backfillResult} before={baseline} {onjobs} {onback} />
{:else}
<div class="flex min-h-0 flex-1 flex-col bg-bg0" data-testid="collect-workbench" data-directed={directed || undefined}>
  <div class="flex flex-col gap-2.5 border-b border-line bg-bg1 px-7 py-3">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex min-w-0 flex-wrap items-center gap-2.5">
        <Button
          type="button"
          variant="ghost"
          size="sm"
          class="-ml-2 text-fg2 hover:text-fg"
          data-testid={directed ? "backfill-return" : "collect-back"}
          disabled={submitting}
          onclick={onback}
        >
          <ArrowLeftIcon class="size-3.5" data-icon="inline-start" />
          {directed ? m.ai_search_back() : m.collect_v2_back_to_collect()}
          {#if !directed}<Kbd class="ml-1">Esc</Kbd>{/if}
        </Button>
        <span class="h-3.5 w-px bg-line2" aria-hidden="true"></span>
        <h2 class="text-sm font-semibold text-fg">{directed ? m.guide_online() : m.collect_v2_title()}</h2>
        <span class="hidden text-xs text-fg3 lg:inline">{directed ? m.ai_search_safe() : m.collect_v2_hint()}</span>
      </div>

      {#if onnetworksettings}
        <Button
          type="button"
          variant="outline"
          size="sm"
          onclick={onnetworksettings}
          data-testid="collect-network-settings"
        >
          <Settings2Icon class="size-3.5" data-icon="inline-start" />
          {m.collect_v2_network_settings()}
        </Button>
      {:else}
        <Button
          variant="outline"
          size="sm"
          href={resolve("/settings/network")}
          data-testid="collect-network-settings"
        >
          <Settings2Icon class="size-3.5" data-icon="inline-start" />
          {m.collect_v2_network_settings()}
        </Button>
      {/if}
    </div>

    <form class="flex flex-col gap-2" onsubmit={(event) => {
      event.preventDefault();
      void handleResolve(input.trim());
    }}>
      <div class="flex flex-col gap-2 sm:flex-row sm:items-start">
        <div class="min-w-0 flex-1">
          <label for="{uid}-omnibox" class="sr-only">{m.collect_v2_input_label()}</label>
          <Textarea
            bind:ref={omniboxEl}
            id="{uid}-omnibox"
            data-testid="collect-omnibox"
            rows={isUrlInput ? 2 : 1}
            class="min-h-control resize-none py-2 text-sm"
            placeholder={m.collect_v2_input_placeholder()}
            value={input}
            oninput={(event) => updateInput(event.currentTarget.value)}
            onkeydown={onInputKeydown}
          />
        </div>

        <Button
          type="submit"
          size="sm"
          class="shrink-0 sm:mt-0.5"
          disabled={!input.trim() || resolving}
          data-testid="collect-resolve-btn"
        >
          {#if resolving}
            <LoaderCircleIcon class="size-4 animate-spin" data-icon="inline-start" />
            {m.collect_v2_resolving()}
          {:else}
            <SearchIcon class="size-4" data-icon="inline-start" />
            {m.collect_v2_resolve_btn()}
          {/if}
        </Button>
      </div>

      {#if !isUrlInput}
        <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
          <div class="flex items-center gap-1.5">
            <span class="text-xs text-fg3">{m.collect_entity_kind_label()}</span>
            <Segmented
              size="sm"
              label={m.collect_entity_kind_label()}
              value={entityKind}
              options={entityKindOptions}
              onchange={(next) => {
                entityKind = next;
                if (directed) updateInput(input);
                if (!directed && input.trim() && !resolving) {
                  lookups = [];
                  void handleResolve(input.trim());
                }
              }}
              data-testid="collect-entity-kind"
            />
          </div>

          <div role="group" aria-label={m.collect_v2_sites_label()} data-testid="collect-site-pills" class="flex flex-wrap items-center gap-1.5">
            <span class="text-xs text-fg3">{m.collect_v2_sites_label()}</span>
            {#each COLLECT_SITES as site (site)}
              {@const checked = selectedSites.includes(site)}
              <Button type="button" size="sm" variant={checked ? "secondary" : "outline"}
                class="h-7 rounded-full" data-collect-site={site} aria-pressed={checked}
                disabled={resolving || (checked && selectedSites.length === 1)}
                onclick={() => { toggleSite(site); updateInput(input); }}>
                {#if checked}<CheckIcon data-icon="inline-start" aria-hidden="true" />{/if}
                {siteLabels[site]}
              </Button>
            {/each}
          </div>

          <label class="ml-auto flex items-center gap-1.5 text-2xs text-fg2" data-testid="collect-clean-filter">
            <Checkbox
              checked={cleanFilter}
              onCheckedChange={(value) => toggleCleanFilter(value === true)}
            />
            {m.collect_clean_filter_toggle()}
          </label>
        </div>
      {/if}

      {#if backfillBanner && !directed}
        <p class="text-2xs text-info" role="status" data-testid="collect-backfill-banner">
          {m.collect_backfill_banner()}
        </p>
      {/if}

      {#if resolvedEntity}
        {@const tier = (resolvedEntity.base_prior_tier || "unlisted") as BasePriorTier}
        <section
          class="flex flex-col gap-2 rounded-md border border-line2 bg-bg2/75 px-3.5 py-2.5"
          data-testid="collect-entity-card"
          data-entity-kind={resolvedEntity.kind}
        >
          <div class="flex flex-wrap items-center gap-2 text-xs">
            <Badge variant="outline" class="text-2xs">
              {resolvedEntity.kind === "character"
                ? m.collect_entity_card_character()
                : resolvedEntity.kind === "artist"
                  ? m.collect_entity_card_artist()
                  : m.collect_entity_card_tag()}
            </Badge>
            <span class="font-mono font-medium text-fg">{resolvedEntity.canonical_tag}</span>
            <span class="rounded-sm border px-1.5 py-0 text-2xs {PRIOR_TONE[tier] ?? PRIOR_TONE.unlisted}">
              {PRIOR_LABELS[tier]?.() ?? tier}
            </span>
            <span class="font-mono text-2xs text-fg2 tabular-nums">
              {m.collect_entity_posts({ count: resolvedEntity.danbooru_count.toLocaleString() })}
            </span>
            {#if resolvedEntity.kind === "character" && typeof resolvedEntity.solo_count === "number" && resolvedEntity.solo_count > 0}
              <span class="font-mono text-2xs text-fg3 tabular-nums">
                · {m.collect_entity_solo({ count: resolvedEntity.solo_count.toLocaleString() })}
              </span>
            {/if}
            {#if resolvedEntity.copyright}
              <span class="text-2xs text-fg3">· {resolvedEntity.copyright}</span>
            {/if}
          </div>

          {#if resolvedEntity.other_names.length > 0}
            <div class="flex flex-wrap items-center gap-1">
              {#each resolvedEntity.other_names.slice(0, 6) as alias (alias)}
                <span class="rounded-sm border border-line bg-bg1 px-1.5 py-0 text-2xs text-fg2">{alias}</span>
              {/each}
              {#if resolvedEntity.other_names.length > 6}
                <span class="text-2xs text-fg3">+{resolvedEntity.other_names.length - 6}</span>
              {/if}
            </div>
          {/if}

          {#if resolvedEntity.is_banned}
            <div
              class="flex flex-wrap items-center justify-between gap-2 rounded border border-warn/35 bg-warn-12/50 px-2.5 py-1.5 text-2xs text-warn"
              role="status"
              data-testid="collect-entity-banned"
            >
              <span class="flex items-center gap-1.5">
                <TriangleAlertIcon class="size-3.5 shrink-0" aria-hidden="true" />
                {m.collect_entity_banned_warn()}
              </span>
              {#if !selectedSites.includes("pixiv") || !selectedSites.includes("twitter")}
                <Button type="button" size="xs" variant="outline" onclick={enablePixivAndTwitter}>
                  {m.collect_entity_enable_pixiv_x()}
                </Button>
              {/if}
            </div>
          {/if}

          {#if resolvedEntity.variants?.length || resolvedEntity.base_character}
            <div class="flex flex-wrap items-center gap-1.5 text-2xs" data-testid="collect-entity-variants">
              <span class="text-fg3">{m.collect_entity_variants_label()}</span>
              {#if resolvedEntity.base_character && resolvedEntity.base_character !== resolvedEntity.canonical_tag}
                <button
                  type="button"
                  class="rounded-full border border-line2 bg-bg1 px-2 py-0.5 font-mono text-2xs text-fg2 transition-colors hover:border-line3 hover:bg-bg3 hover:text-fg"
                  onclick={() => pickEntity(resolvedEntity.base_character!, "character")}
                >
                  {resolvedEntity.base_character}
                </button>
              {/if}
              {#each (resolvedEntity.variants ?? []).slice(0, 8) as variant (variant.canonical_tag)}
                <button
                  type="button"
                  class="rounded-full border border-line2 bg-bg1 px-2 py-0.5 font-mono text-2xs text-fg2 transition-colors hover:border-line3 hover:bg-bg3 hover:text-fg"
                  onclick={() => pickEntity(variant.canonical_tag, "character")}
                >
                  {variant.canonical_tag}
                  {#if variant.danbooru_count > 0}
                    <span class="ml-1 text-fg3 tabular-nums">{variant.danbooru_count.toLocaleString()}</span>
                  {/if}
                </button>
              {/each}
            </div>
          {/if}
        </section>
      {/if}

      {#if entityCandidates.length > 0}
        <div class="flex flex-wrap items-center gap-1.5 text-2xs" data-testid="collect-entity-candidates">
          <span class="text-fg3">{m.collect_entity_candidates_label()}</span>
          {#each entityCandidates.slice(0, 6) as cand (`${cand.kind}:${cand.canonical_tag}`)}
            <Button
              type="button"
              size="xs"
              variant="outline"
              onclick={() => pickEntity(cand.canonical_tag, cand.kind === "concept" ? "tag" : cand.kind)}
            >
              <span class="font-mono">{cand.canonical_tag}</span>
              {#if cand.other_names[0]}<span class="text-fg3">({cand.other_names[0]})</span>{/if}
            </Button>
          {/each}
        </div>
      {/if}

      {#each lookups as group (group.sites.join(","))}
        {@const sites = group.sites.map((site) => siteLabels[site]).join(" / ")}
        {@const response = group.response}
        {@const siteSearch = independent(group.sites[0])}
        {@const feedback = response && collectLookupFeedback(response, { sites, query: input.trim(), siteSearch })}
        {#if group.error !== undefined}
          <p class="text-xs text-danger" role="alert" data-testid="collect-artist-status">{sites ? sites + ": " : ""}{group.error}</p>
        {:else if !response && sites}
          <p class="text-xs text-fg3" role="status">{m.collect_v2_sites_pending({ sites })}</p>
        {:else if feedback}
          {#if feedback.summary || (group.sites.includes("exhentai") && ehSearchCandidate)}
            <div class="flex flex-wrap items-center gap-2">
              {#if feedback.summary}
                <p class={["text-sm text-fg", !siteSearch && "font-medium"]} role="status"
                  data-testid={siteSearch ? "collect-site-status" : "collect-artist-status"}>
                  {feedback.summary}
                </p>
              {/if}
              {#if group.sites.includes("exhentai") && ehSearchCandidate}
                {#if ehSearchSubscribed}
                  <a
                    href={subscriptionsHref}
                    class="inline-flex items-center gap-1 rounded-full border border-ok/35 bg-ok-12/50 px-2 py-0.5 text-2xs font-medium text-ok"
                    data-testid="collect-subscribed-eh-search"
                  >
                    <BookmarkCheckIcon class="size-3" aria-hidden="true" />
                    {m.collect_v2_sub_eh_already()}
                  </a>
                {:else}
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={subscribingSourceId === ehSearchCandidate.id}
                    data-testid="collect-subscribe-eh-search"
                    onclick={() => void subscribeOne(ehSearchCandidate)}
                  >
                    {#if subscribingSourceId === ehSearchCandidate.id}
                      <LoaderCircleIcon class="size-3 animate-spin" aria-hidden="true" />
                    {:else}
                      <BookmarkPlusIcon class="size-3" aria-hidden="true" />
                    {/if}
                    {m.collect_v2_sub_eh_action({ query: ehSearchCandidate.query ?? "" })}
                  </Button>
                {/if}
              {/if}
            </div>
          {/if}
          {#if feedback.notice}
            <p class="text-xs text-warn" role="status">{feedback.notice}</p>
          {/if}
          {#if group === artistChoiceGroup && response?.artist_candidates?.length}
            {#if siteSearch}<p class="text-sm text-fg">{m.collect_v2_artist_choose({ query: input.trim() })}</p>{/if}
            <ul class="flex max-h-40 flex-col gap-1 overflow-y-auto p-1" data-testid="collect-artist-choices">
              {#each response.artist_candidates as artist (artist.id)}
                <li>
                  <Button type="button" size="sm" variant="outline" class="h-auto max-w-full gap-2 whitespace-normal text-left"
                    aria-label={artist.name} aria-describedby="{uid}-artist-{artist.id}"
                    onclick={() => chooseArtist(artist.id)}>
                    <span class="min-w-0 break-all">{artist.name}</span>
                    <span id="{uid}-artist-{artist.id}" class="min-w-0 break-all text-xs text-fg3">
                      {artist.other_names?.join(", ")} #{artist.id}
                    </span>
                  </Button>
                </li>
              {/each}
            </ul>
          {/if}
          {#each feedback.warnings as warning (warning)}
            <p class="text-xs text-warn" role="status">{warning}</p>
          {/each}
        {/if}
      {/each}

      {#if fallbackGuide && activeSource}
        <div
          class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line2 bg-bg2 px-3 py-2"
          data-testid="collect-fallback-guide"
        >
          <div class="flex min-w-0 items-center gap-2 text-xs text-fg2">
            <TriangleAlertIcon class="size-3.5 shrink-0 text-warn" aria-hidden="true" />
            <span class="font-medium text-fg">
              {#if fallbackGuide.reason === "directory_error"}
                {m.collect_v2_fallback_dir_error_title()}
              {:else if fallbackGuide.reason === "no_linked_accounts"}
                {m.collect_v2_fallback_no_accounts_title()}
              {:else if fallbackGuide.reason === "artist_not_found"}
                {m.collect_v2_fallback_not_found_title()}
              {:else}
                {m.collect_v2_fallback_site_empty_title()}
              {/if}
            </span>
          </div>
          {@render fallbackActions(fallbackGuide)}
        </div>
      {/if}
    </form>
  </div>

  <div class="flex min-h-0 flex-1 flex-col md:flex-row">
    <CollectSourceRail
      {sources}
      {previousSourcesStart}
      {selections}
      {activeSourceId}
      siteStatuses={effectiveSiteStatuses}
      {resolvedEntity}
      authorizingSite={pendingAuthSite}
      {subscribedSignatures}
      {subscribingSourceId}
      {subscriptionsHref}
      onselectsource={selectSource}
      ontoggleenabled={(sourceId) =>
        patchSelection(sourceId, (cur) => toggleSourceEnabled(cur))}
      onsubscribesource={(source) => void subscribeOne(source)}
      onauthorizesite={(site) => void authorizeSite(site)}
      onclearall={clearAll}
    />

    <main class="flex min-h-0 min-w-0 flex-1 flex-col bg-bg0">
      {#if activeSource && activeSelection}
        <CollectRangeBar
          source={activeSource}
          selection={activeSelection}
          loadedItems={activeCache?.items ?? []}
          onchangemode={(mode: CollectRangeMode) =>
            patchSelection(activeSource.id, (cur) => setRangeMode(activeSource, cur, mode))}
          onchangetopn={(n: number) =>
            patchSelection(activeSource.id, (cur) => setTopN(cur, n))}
          onchangepages={(start: number, end: number) =>
            patchSelection(activeSource.id, (cur) => setPageRange(activeSource, cur, start, end))}
          ononlynew={() =>
            patchSelection(activeSource.id, (cur) =>
              selectOnlyNewItems(activeSource, cur, activeCache?.items ?? []),
            )}
          onchangedanboorufilters={updateDanbooruFilters}
        />

        <div class="min-h-0 flex-1 overflow-y-auto p-3" data-testid="collect-grid-scroll">
          {#if activeCache?.error && !activeCache.items.length}
            <div class="flex flex-col items-center justify-center gap-2 py-12 text-center">
              <p class="text-sm text-danger" role="alert">{activeCache.error}</p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onclick={() => void loadSourcePage(activeSource.id, false)}
              >
                {m.common_retry()}
              </Button>
            </div>
          {:else if activeCache?.loading && activeCache.items.length === 0}
            <div class="flex items-center justify-center gap-2 py-16 text-sm text-fg3">
              <LoaderCircleIcon class="size-5 animate-spin" aria-hidden="true" />
              {m.collect_v2_loading()}
            </div>
          {:else if !activeCache || activeCache.items.length === 0}
            <div class="flex items-center justify-center py-16 text-sm text-fg3">
              {m.collect_v2_empty_grid()}
            </div>
          {:else}
            {#if capacity.isError}
              <p class="py-2 text-xs text-danger" role="alert">{apiErrorMessage(capacity.error)}</p>
            {:else if capacity.data?.limit === 0}
              <p class="py-2 text-xs text-fg3" role="status">{m.collect_v2_preview_waiting()}</p>
            {/if}
            <div class="grid grid-cols-[repeat(auto-fill,minmax(176px,1fr))] gap-2.5">
              {#each activeCache.items as item, idx (item.id)}
                <CollectCard
                  {item}
                  index={idx}
                  previewUrl={collectMediaUrl(api, item.preview_url)}
                  {previews}
                  selected={isItemSelected(activeSource, activeSelection, item, idx)}
                  excluded={isItemExplicitlyExcluded(activeSource, activeSelection, item, idx)}
                  onclick={(itemIdx, shiftKey) =>
                    patchSelection(activeSource.id, (cur) =>
                      clickCollectItem(activeSource, cur, activeCache.items, itemIdx, shiftKey),
                    )}
                  onselectuntil={(itemIdx) =>
                    patchSelection(activeSource.id, (cur) =>
                      selectUntilItem(activeSource, cur, activeCache.items, itemIdx),
                    )}
                />
              {/each}
            </div>

            {#if activeCache.error}
              <p class="mt-4 text-center text-xs text-danger" role="alert">{activeCache.error}</p>
            {/if}
            {#if activeCache.nextCursor}
              <div class="mt-4 flex justify-center">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={activeCache.loading}
                  data-testid="collect-load-more"
                  onclick={() => void loadSourcePage(activeSource.id, true)}
                >
                  {#if activeCache.loading}
                    <LoaderCircleIcon class="size-4 animate-spin" data-icon="inline-start" />
                  {/if}
                  {m.collect_v2_load_more()}
                </Button>
              </div>
            {/if}
          {/if}
        </div>
      {:else if fallbackGuide}
        <div class="flex flex-1 items-center justify-center overflow-y-auto p-6">
          <div
            class="flex w-full max-w-xl flex-col gap-3 rounded-lg border border-line2 bg-bg1 p-5"
            data-testid="collect-fallback-guide"
          >
            <div class="flex items-center gap-2">
              <TriangleAlertIcon class="size-4 shrink-0 text-warn" aria-hidden="true" />
              <h3 class="text-sm font-semibold text-fg">
                {#if fallbackGuide.reason === "directory_error"}
                  {m.collect_v2_fallback_dir_error_title()}
                {:else if fallbackGuide.reason === "no_linked_accounts"}
                  {m.collect_v2_fallback_no_accounts_title()}
                {:else if fallbackGuide.reason === "artist_not_found"}
                  {m.collect_v2_fallback_not_found_title()}
                {:else}
                  {m.collect_v2_fallback_site_empty_title()}
                {/if}
              </h3>
            </div>
            <p class="text-xs leading-relaxed text-fg2">
              {#if fallbackGuide.reason === "directory_error"}
                {m.collect_v2_fallback_dir_error_body()}
              {:else if fallbackGuide.reason === "no_linked_accounts"}
                {m.collect_v2_fallback_no_accounts_body({ name: fallbackGuide.artistName ?? fallbackGuide.query })}
              {:else if fallbackGuide.reason === "artist_not_found"}
                {m.collect_v2_fallback_not_found_body()}
              {:else}
                {m.collect_v2_fallback_site_empty_body()}
              {/if}
            </p>
            <p class="rounded border border-line bg-bg0 px-3 py-2 font-mono text-2xs text-fg3">
              {m.collect_v2_entry_direct_examples()}
            </p>
            {@render fallbackActions(fallbackGuide)}
          </div>
        </div>
      {:else}
        <div class="flex flex-1 items-center justify-center overflow-y-auto p-6" data-testid="collect-entry-guide">
          <div class="flex w-full max-w-3xl flex-col gap-4">
            <div class="flex flex-col gap-1">
              <h3 class="text-sm font-semibold text-fg">{m.collect_v2_entry_title()}</h3>
              <p class="text-xs text-fg3">{directed ? m.ai_search_safe() : m.collect_v2_hint()}</p>
            </div>
            <div class="grid gap-3 md:grid-cols-3">
              <div class="flex flex-col gap-1.5 rounded-lg border border-line bg-bg1 p-4">
                <div class="flex items-center gap-2 text-xs font-medium text-fg">
                  <CompassIcon class="size-3.5 shrink-0 text-fg2" aria-hidden="true" />
                  {m.collect_v2_entry_directory_title()}
                </div>
                <p class="text-xs leading-relaxed text-fg2">{m.collect_v2_entry_directory_body()}</p>
              </div>
              <div class="flex flex-col gap-1.5 rounded-lg border border-line bg-bg1 p-4">
                <div class="flex items-center gap-2 text-xs font-medium text-fg">
                  <SearchIcon class="size-3.5 shrink-0 text-fg2" aria-hidden="true" />
                  {m.collect_v2_entry_site_title()}
                </div>
                <p class="text-xs leading-relaxed text-fg2">{m.collect_v2_entry_site_body()}</p>
              </div>
              <div class="flex flex-col gap-1.5 rounded-lg border border-line bg-bg1 p-4">
                <div class="flex items-center gap-2 text-xs font-medium text-fg">
                  <Link2Icon class="size-3.5 shrink-0 text-fg2" aria-hidden="true" />
                  {m.collect_v2_entry_direct_title()}
                </div>
                <p class="text-xs leading-relaxed text-fg2">{m.collect_v2_entry_direct_body()}</p>
              </div>
            </div>
            <p class="rounded-md border border-line bg-bg1 px-3 py-2 font-mono text-2xs text-fg3">
              {m.collect_v2_entry_direct_examples()}
            </p>
          </div>
        </div>
      {/if}
    </main>
  </div>

  <div class="flex flex-wrap items-center justify-between gap-3 border-t border-line bg-bg1 px-7 py-2.5">
    <div class="flex min-w-0 flex-1 flex-col gap-0.5">
      {#if footerTotals.sourceCount > 0}
        <span class="text-xs font-medium text-fg tabular-nums" data-testid="collect-footer-summary">
          {m.collect_v2_footer_summary({
            sources: footerTotals.sourceCount,
            count: footerCountLabel,
          })}
        </span>
      {:else}
        <span class="text-xs text-fg3">{m.collect_v2_footer_empty()}</span>
      {/if}
      {#if submitError}
        <span class="text-xs text-danger" role="alert">{submitError}</span>
      {/if}
    </div>

    <div class="flex flex-wrap items-center gap-3">
      {#if subscribableCompiled.length > 0}
        <label class="flex items-center gap-1.5 text-xs text-fg2 select-none" data-testid="collect-subscribe-on-submit">
          <Checkbox
            checked={subscribeOnSubmit}
            onCheckedChange={(value) => {
              subscribeOnSubmit = value === true;
            }}
          />
          <span>{m.collect_v2_sub_on_submit()}</span>
        </label>
      {/if}
      <Button type="button" variant="ghost" size="sm" onclick={onback}>
        {directed ? m.ai_search_back() : m.collect_v2_back_to_collect()}
      </Button>
      <Button
        type="button"
        variant="primary"
        size="sm"
        disabled={compiledSubmit.length === 0 || submitting}
        data-testid="collect-submit-btn"
        onclick={() => void handleSubmit()}
      >
        {#if submitting}
          <LoaderCircleIcon class="size-4 animate-spin" data-icon="inline-start" />
          {m.collect_v2_submitting()}
        {:else}
          {m.collect_v2_submit()}
        {/if}
      </Button>
    </div>
  </div>
</div>
{/if}
