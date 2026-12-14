package main

import (
	"context"
	"encoding/json"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/collect"
	"ldos/backend/internal/credentials"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/proxypool"
	"ldos/backend/internal/scheduler"
	"ldos/backend/internal/search"
	"ldos/backend/internal/subscriptions"
)

func (b *businessRuntime) discoveryRequestFor(ctx context.Context, vault *credentials.Store, site string) (discovery.Request, error) {
	settings := b.settings.snapshot()
	policy, err := runtimePolicy(ctx, settings, b.db, site)
	if err != nil {
		return discovery.Request{}, err
	}
	resolved, err := searchCredentials(ctx, settings, vault, site, search.SourceOptions{})
	if err != nil {
		return discovery.Request{}, err
	}
	return discovery.Request{
		Site:           site,
		Policy:         policy,
		ProxyMode:      policy.ProxyMode,
		ConfigFile:     resolved.ConfigFile,
		CookiesFile:    resolved.CookiesFile,
		CredentialsRef: resolved.Reference,
		TimeoutSeconds: 60,
	}, nil
}

func (b *businessRuntime) newSubscriptions(jobs *activity.Registry, events *activity.Bus, vault *credentials.Store) (*subscriptions.Service, error) {
	return subscriptions.New(b.ctx, subscriptions.Dependencies{
		Store:          b.db,
		Jobs:           jobs,
		Events:         events,
		Collect:        b.collect,
		Transport:      b.discovery.Transport,
		RequireDataset: b.datasets.Require,
		AttachAssets:   b.datasets.AttachAssets,
		PublishDataset: b.datasets.PublishUpdated,
		RequestFor: func(ctx context.Context, site string) (discovery.Request, error) {
			return b.discoveryRequestFor(ctx, vault, site)
		},
		DanbooruBrowse: b.discovery.Danbooru.Browse,
		EnrichEH:       b.discovery.EnrichPreviews,
	})
}

func (b *businessRuntime) newCollect(
	vault *credentials.Store,
	pool *proxypool.Pool,
	authStatus func(context.Context, string) (map[string]any, error),
) *collect.Service {
	requestFor := func(ctx context.Context, site string) (discovery.Request, error) {
		return b.discoveryRequestFor(ctx, vault, site)
	}

	return collect.New(collect.Dependencies{
		Store:          b.db,
		RequireDataset: b.datasets.Require,
		MemberRows:     b.datasets.MemberRows,
		AttachAssets:   b.datasets.AttachAssets,
		StartCrawl: func(ctx context.Context, dataset string, body json.RawMessage, key string) (string, error) {
			link, err := b.datasets.StartCrawl(ctx, dataset, body, key)
			return valueString(link["batch_id"]), err
		},
		SearchSite: func(ctx context.Context, site, keyword string, limit int) (map[string]any, error) {
			request, err := requestFor(ctx, site)
			if err != nil {
				return nil, err
			}
			request.Keyword, request.Limit, request.TimeoutSeconds = &keyword, limit, 45
			result, err := b.discovery.Search(ctx, request)
			if err != nil || site != "exhentai" {
				return result, err
			}
			// Optional gdata supplies gallery titles, page counts and covers. Keep the
			// primary gallery links if that lookup is slow or unavailable.
			previewCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if enriched, err := b.discovery.EnrichPreviews(previewCtx, result, request.Policy, request.ProxyMode, 5); err == nil {
				return enriched, nil
			}
			return result, nil
		},
		CollectArtists:   b.discovery.Danbooru.CollectArtists,
		ActiveArtistURLs: b.discovery.Danbooru.ActiveArtistURLs,
		AuthStatus:       authStatus,
		PolicyFor: func(ctx context.Context, site string) (scheduler.Policy, error) {
			return runtimePolicy(ctx, b.settings.snapshot(), b.db, site)
		},
		DanbooruReq: func(ctx context.Context) (discovery.Request, error) {
			return requestFor(ctx, "danbooru")
		},
		DanbooruCount:  b.discovery.Danbooru.CountSearch,
		DanbooruBrowse: b.discovery.Danbooru.Browse,
		BrowseTimeline: func(ctx context.Context, site, target string, limit int) ([]map[string]any, bool, error) {
			request, err := requestFor(ctx, site)
			if err != nil {
				return nil, false, err
			}
			request.URL, request.Limit = target, limit
			return b.discovery.BrowseTimeline(ctx, request)
		},
		BrowseEHPages: func(ctx context.Context, target string, limit int) ([]map[string]any, int, error) {
			request, err := requestFor(ctx, "exhentai")
			if err != nil {
				return nil, 0, err
			}
			return b.crawls.BrowseEHPages(ctx, target, request.Policy, request.ProxyMode, request.CookiesFile, limit)
		},
		Discover: func(ctx context.Context, site, target string, limit int, rangeKind string) (map[string]any, error) {
			request, err := requestFor(ctx, site)
			if err != nil {
				return nil, err
			}
			request.URL, request.Limit, request.RangeKind = target, limit, rangeKind
			return b.discovery.Discover(ctx, request)
		},
		Transport:    b.discovery.Transport,
		Knowledge:    b.knowledge,
		PoolCapacity: pool.Capacity,
	})
}
