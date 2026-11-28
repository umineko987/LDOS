package collect

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	"ldos/backend/internal/discovery"
	"ldos/backend/internal/discoverydata"
	"ldos/backend/internal/redaction"
)

func emptyKeywordResult() ResolveResponse {
	return ResolveResponse{ResolvedMode: "keyword", Sources: []SourceSpec{}, SiteStatuses: []SiteStatus{}, Warnings: []string{}}
}

func (s *Service) resolveKeyword(ctx context.Context, keyword string, sites []string, artistID *int) (ResolveResponse, error) {
	if artistID != nil && *artistID < 1 {
		return ResolveResponse{}, problem(422, "invalid_collect_artist", "artist_id 必须是正整数")
	}
	var directory, independent []string
	for _, site := range sites {
		if site == "exhentai" || site == "pawchive" {
			independent = append(independent, site)
		} else {
			directory = append(directory, site)
		}
	}

	ctx = discovery.WithRequiredProxyWait(ctx)
	lookupCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	req, err := s.deps.DanbooruReq(lookupCtx)
	var artists []discovery.ArtistIdentity
	if err == nil {
		artists, err = s.deps.CollectArtists(lookupCtx, req, keyword)
	}
	cancel()
	if err := ctx.Err(); err != nil {
		return ResolveResponse{}, err
	}

	res := emptyKeywordResult()
	terms := []string{keyword}
	switch {
	case err != nil:
		return ResolveResponse{}, err
	case artistID != nil:
		for i := range artists {
			if artists[i].ID == *artistID {
				res.Artist = &artists[i]
				break
			}
		}
		if res.Artist == nil {
			return ResolveResponse{}, problem(422, "invalid_collect_artist", "所选画师不匹配当前输入，请重新选择")
		}
	case len(artists) == 1:
		res.Artist = &artists[0]
	case len(artists) > 1:
		res.ArtistCandidates = artists
		return res, nil
	}
	if res.Artist != nil {
		terms[0] = res.Artist.Name
		if !strings.EqualFold(res.Artist.Name, keyword) {
			terms = append(terms, keyword)
		}
	}

	var work sync.WaitGroup
	results := make([]ResolveResponse, len(independent))
	for i, site := range independent {
		work.Go(func() { results[i] = s.resolveSiteSearch(ctx, site, keyword, terms) })
	}
	if res.Artist != nil && len(directory) != 0 {
		profilesCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := s.resolveArtistSources(profilesCtx, req, directory, &res)
		cancel()
		if err != nil {
			if len(independent) == 0 {
				return ResolveResponse{}, err
			}
			res.Warnings = append(res.Warnings, "Danbooru: "+redaction.Text(err.Error(), 500))
		}
	}
	work.Wait()
	if err := ctx.Err(); err != nil {
		return ResolveResponse{}, err
	}

	var aliases []SourceSpec
	for _, part := range results {
		for _, source := range part.Sources {
			if source.AliasKeyword == "" {
				res.Sources = append(res.Sources, source)
			} else {
				aliases = append(aliases, source)
			}
		}
		res.SiteStatuses = append(res.SiteStatuses, part.SiteStatuses...)
		res.Warnings = append(res.Warnings, part.Warnings...)
	}
	res.Sources = append(res.Sources, aliases...)
	return res, nil
}

func (s *Service) resolveSiteSearch(ctx context.Context, site, keyword string, terms []string) ResolveResponse {
	res := emptyKeywordResult()
	res.SiteStatuses = s.siteStatuses(ctx, []string{site})
	// A single site may have only one proxy slot. Finish the canonical lookup
	// before starting the alias; merging in this order keeps canonical metadata.
	seen := map[string]bool{}
	for i, term := range terms {
		sources, err := s.searchSiteSources(ctx, site, term)
		if err != nil {
			res.Warnings = append(res.Warnings, site+": "+redaction.Text(err.Error(), 500))
			continue
		}
		for _, spec := range sources {
			if seen[spec.ID] {
				continue
			}
			seen[spec.ID] = true
			if i > 0 {
				spec.AliasKeyword = keyword
			}
			res.Sources = append(res.Sources, spec)
		}
	}
	// Only confirmed zero account matches offer the original-input post search.
	if site == "pawchive" && len(res.Sources) == 0 && len(res.Warnings) == 0 {
		res.Sources = append(res.Sources, SourceSpec{
			ID: "pawchive:search:" + keyword, Site: site, Kind: "search", Label: "帖子搜索: " + keyword,
			Badge: "search", Query: keyword, URL: "https://pawchive.pw/posts?q=" + url.QueryEscape(keyword),
			UnitKind: "work", DefaultMode: "top_n", DefaultTopN: 50,
		})
	}
	return res
}

func (s *Service) searchSiteSources(ctx context.Context, site, keyword string) ([]SourceSpec, error) {
	const limit = 20
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, err := s.deps.SearchSite(ctx, site, keyword, limit)
	if err != nil {
		return nil, err
	}
	addresses, err := discoverydata.Addresses(site, raw, keyword, limit)
	if err != nil {
		return nil, err
	}
	var sources []SourceSpec
	for _, address := range addresses {
		rawURL, _ := address["url"].(string)
		u, err := parseHTTPURL(rawURL)
		if err != nil || collectURLSite(strings.ToLower(u.Hostname())) != site {
			continue
		}
		spec, ok := browsableSource(site, u)
		if !ok {
			continue
		}
		if label, _ := address["label"].(string); label != "" {
			spec.Label = label
		}
		if n := toInt(address["media_count"]); site == "exhentai" && n > 0 {
			spec.Total = intPtr(n)
		}
		thumb, _ := address["thumbnail_url"].(string)
		spec.CoverURL = s.signMedia(site, thumb, nil)
		sources = append(sources, spec)
	}
	return sources, nil
}
