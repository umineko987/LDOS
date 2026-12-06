package collect

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"ldos/backend/internal/discovery"
	"ldos/backend/internal/discoverydata"
	"ldos/backend/internal/knowledge"
	"ldos/backend/internal/redaction"
)

const characterCleanExcludes = "-comic -4koma -monochrome -chibi"

func emptyKeywordResult() ResolveResponse {
	return ResolveResponse{ResolvedMode: "keyword", Sources: []SourceSpec{}, SiteStatuses: []SiteStatus{}, Warnings: []string{}}
}

func normalizeKnowledgeTag(raw string) string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(raw)))
	return strings.Join(fields, "_")
}

func pixivTagSearchURL(tag string) string {
	query := url.Values{"word": {strings.TrimSpace(tag)}, "s_mode": {"s_tag"}, "order": {"date_d"}}
	return "https://www.pixiv.net/search.php?" + query.Encode()
}

func resolvedEntityFromProfile(profile knowledge.EntityProfile) *ResolvedEntity {
	return &ResolvedEntity{
		Kind:          profile.Kind,
		CanonicalTag:  profile.CanonicalTag,
		BaseCharacter: profile.BaseCharacter,
		Copyright:     profile.Copyright,
		OtherNames:    nonNilCollectStrings(profile.OtherNames),
		BasePriorTier: profile.BasePriorTier,
		DanbooruCount: profile.DanbooruCount,
		SoloCount:     profile.SoloCount,
		IsBanned:      profile.IsBanned,
		Variants:      profile.Variants,
		PixivTags:     profile.PixivTags,
		Looks:         profile.Looks,
		Outfit:        profile.Outfit,
	}
}

func nonNilCollectStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return in
}

func (s *Service) resolveKeyword(ctx context.Context, keyword string, sites []string, artistID *int, entityKind, datasetKind string) (ResolveResponse, error) {
	if artistID != nil && *artistID < 1 {
		return ResolveResponse{}, problem(422, "invalid_collect_artist", "artist_id 必须是正整数")
	}
	if artistID != nil && (entityKind == "character" || entityKind == "tag") {
		return ResolveResponse{}, problem(422, "invalid_collect_artist", "artist_id 只能用于画师解析")
	}

	if entityKind == "tag" {
		return s.resolveTagKeyword(ctx, keyword, sites)
	}
	if entityKind == "character" || (entityKind == "auto" && datasetKind == "character" && artistID == nil) {
		return s.resolveCharacterKeyword(ctx, keyword, sites)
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
	var req discovery.Request
	var err error
	var artists []discovery.ArtistIdentity
	if s.deps.DanbooruReq != nil && s.deps.CollectArtists != nil {
		req, err = s.deps.DanbooruReq(lookupCtx)
		if err == nil {
			artists, err = s.deps.CollectArtists(lookupCtx, req, keyword)
		}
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

	// Auto fallback to Knowledge Pack when Danbooru artist directory has no match.
	if res.Artist == nil && entityKind == "auto" && s.deps.Knowledge != nil {
		if handled, kRes, kErr := s.resolveFromKnowledgeAuto(ctx, keyword, sites); kErr != nil {
			return ResolveResponse{}, kErr
		} else if handled {
			return kRes, nil
		}
	}

	if res.Artist != nil {
		terms[0] = res.Artist.Name
		if !strings.EqualFold(res.Artist.Name, keyword) {
			terms = append(terms, keyword)
		}
	}

	var artistProfile *knowledge.EntityProfile
	if res.Artist != nil && s.deps.Knowledge != nil {
		if profile, kErr := s.deps.Knowledge.GetEntity(ctx, "artist", res.Artist.Name); kErr == nil && profile.Found {
			artistProfile = &profile
			res.ResolvedEntity = resolvedEntityFromProfile(profile)
			if profile.IsBanned {
				res.Warnings = append(res.Warnings, "画师 "+profile.CanonicalTag+" 在 Danbooru 受限（banned），建议优先使用 Pixiv 或 X (Twitter) 作为主采集源")
			}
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

	if artistProfile != nil && len(artistProfile.URLs) > 0 {
		s.appendKnowledgeArtistURLs(ctx, directory, artistProfile.URLs, &res)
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
		res.SiteStatuses = appendSiteStatuses(res.SiteStatuses, part.SiteStatuses)
		res.Warnings = append(res.Warnings, part.Warnings...)
	}
	res.Sources = append(res.Sources, aliases...)
	return res, nil
}

func (s *Service) resolveTagKeyword(ctx context.Context, keyword string, sites []string) (ResolveResponse, error) {
	res := emptyKeywordResult()
	cleanTag := strings.TrimSpace(keyword)
	res.ResolvedEntity = &ResolvedEntity{
		Kind:         "tag",
		CanonicalTag: normalizeKnowledgeTag(cleanTag),
		OtherNames:   []string{},
	}
	statusSites := []string{}
	if slices.Contains(sites, "danbooru") {
		res.Sources = append(res.Sources, SourceSpec{
			ID:          "danbooru:tag:" + cleanTag,
			Site:        "danbooru",
			Kind:        "search",
			Label:       cleanTag,
			Badge:       "tag",
			Query:       cleanTag,
			URL:         "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(cleanTag),
			UnitKind:    "post",
			DefaultMode: "top_n",
			DefaultTopN: 50,
			AutoEnable:  true,
		})
		statusSites = append(statusSites, "danbooru")
	}
	if slices.Contains(sites, "pixiv") {
		res.Sources = append(res.Sources, SourceSpec{
			ID:          "pixiv:tag:" + cleanTag,
			Site:        "pixiv",
			Kind:        "search",
			Label:       "Pixiv 标签: " + cleanTag,
			Badge:       "tag",
			Query:       cleanTag,
			URL:         pixivTagSearchURL(cleanTag),
			UnitKind:    "work",
			DefaultMode: "top_n",
			DefaultTopN: 50,
		})
		statusSites = append(statusSites, "pixiv")
	}
	res.SiteStatuses = s.siteStatuses(ctx, statusSites)
	s.appendIndependentSearches(ctx, sites, keyword, []string{cleanTag}, &res)
	if err := ctx.Err(); err != nil {
		return ResolveResponse{}, err
	}
	return res, nil
}

func pickMatchedKnowledgeEntity(keyword string, items []knowledge.EntitySearchResult) (*knowledge.EntitySearchResult, bool) {
	if len(items) == 0 {
		return nil, false
	}
	if len(items) == 1 {
		picked := items[0]
		return &picked, true
	}
	qNorm := normalizeKnowledgeTag(keyword)
	qLower := strings.ToLower(strings.TrimSpace(keyword))

	// 1. Exact canonical_tag match wins immediately.
	for i := range items {
		if normalizeKnowledgeTag(items[i].CanonicalTag) == qNorm {
			picked := items[i]
			return &picked, true
		}
	}

	// 2. If all candidates are variants of the same base_character, pick the base/primary variant.
	base := ""
	sameBase := true
	for _, item := range items {
		if item.Kind != "character" {
			sameBase = false
			break
		}
		candidateBase := strings.TrimSpace(item.BaseCharacter)
		if candidateBase == "" {
			candidateBase = item.CanonicalTag
		}
		if base == "" {
			base = candidateBase
		} else if candidateBase != base {
			sameBase = false
			break
		}
	}
	if sameBase && base != "" {
		for i := range items {
			if items[i].CanonicalTag == base {
				picked := items[i]
				return &picked, true
			}
		}
		picked := items[0]
		return &picked, true
	}

	// 3. Unique exact alias match in other_names (or display_name) across distinct base entities.
	var exactAlias []knowledge.EntitySearchResult
	exactBases := map[string]bool{}
	for _, item := range items {
		matched := strings.EqualFold(strings.TrimSpace(item.DisplayName), qLower)
		if !matched {
			for _, alias := range item.OtherNames {
				if strings.EqualFold(strings.TrimSpace(alias), qLower) || normalizeKnowledgeTag(alias) == qNorm {
					matched = true
					break
				}
			}
		}
		if matched {
			exactAlias = append(exactAlias, item)
			b := item.BaseCharacter
			if b == "" {
				b = item.CanonicalTag
			}
			exactBases[item.Kind+":"+b] = true
		}
	}
	if len(exactAlias) == 1 || (len(exactAlias) > 1 && len(exactBases) == 1) {
		picked := exactAlias[0]
		for i := range exactAlias {
			if exactAlias[i].CanonicalTag == exactAlias[i].BaseCharacter {
				picked = exactAlias[i]
				break
			}
		}
		return &picked, true
	}
	return nil, false
}

func (s *Service) resolveCharacterKeyword(ctx context.Context, keyword string, sites []string) (ResolveResponse, error) {
	if s.deps.Knowledge != nil {
		searchRes, err := s.deps.Knowledge.SearchEntities(ctx, keyword, "character", 12)
		if err == nil && len(searchRes.Items) > 0 {
			picked, unique := pickMatchedKnowledgeEntity(keyword, searchRes.Items)
			if !unique {
				res := emptyKeywordResult()
				res.EntityCandidates = searchRes.Items
				return res, nil
			}
			profile, pErr := s.deps.Knowledge.GetEntity(ctx, "character", picked.CanonicalTag)
			if pErr == nil && profile.Found {
				return s.buildCharacterResponse(ctx, keyword, sites, profile)
			}
			fallbackProfile := knowledge.EntityProfile{
				Found:         true,
				Kind:          "character",
				CanonicalTag:  picked.CanonicalTag,
				BaseCharacter: picked.BaseCharacter,
				Copyright:     picked.Copyright,
				OtherNames:    picked.OtherNames,
				DanbooruCount: picked.DanbooruCount,
				SoloCount:     picked.SoloCount,
				BasePriorTier: picked.BasePriorTier,
			}
			return s.buildCharacterResponse(ctx, keyword, sites, fallbackProfile)
		}
	}

	// Graceful fallback when knowledge pack is uninstalled or OC/unlisted character.
	fallbackTag := normalizeKnowledgeTag(keyword)
	if fallbackTag == "" {
		fallbackTag = strings.TrimSpace(keyword)
	}
	fallbackProfile := knowledge.EntityProfile{
		Found:         false,
		Kind:          "character",
		CanonicalTag:  fallbackTag,
		OtherNames:    []string{},
		BasePriorTier: knowledge.TierUnlisted,
	}
	return s.buildCharacterResponse(ctx, keyword, sites, fallbackProfile)
}

func (s *Service) resolveFromKnowledgeAuto(ctx context.Context, keyword string, sites []string) (bool, ResolveResponse, error) {
	searchRes, err := s.deps.Knowledge.SearchEntities(ctx, keyword, "", 12)
	if err != nil || len(searchRes.Items) == 0 {
		return false, ResolveResponse{}, nil
	}
	picked, unique := pickMatchedKnowledgeEntity(keyword, searchRes.Items)
	if !unique {
		res := emptyKeywordResult()
		res.EntityCandidates = searchRes.Items
		return true, res, nil
	}
	if picked.Kind == "character" {
		profile, pErr := s.deps.Knowledge.GetEntity(ctx, "character", picked.CanonicalTag)
		if pErr == nil && profile.Found {
			res, rErr := s.buildCharacterResponse(ctx, keyword, sites, profile)
			return true, res, rErr
		}
		res, rErr := s.buildCharacterResponse(ctx, keyword, sites, knowledge.EntityProfile{
			Found:         true,
			Kind:          "character",
			CanonicalTag:  picked.CanonicalTag,
			BaseCharacter: picked.BaseCharacter,
			Copyright:     picked.Copyright,
			OtherNames:    picked.OtherNames,
			DanbooruCount: picked.DanbooruCount,
			SoloCount:     picked.SoloCount,
			BasePriorTier: picked.BasePriorTier,
		})
		return true, res, rErr
	}
	if picked.Kind == "artist" {
		profile, pErr := s.deps.Knowledge.GetEntity(ctx, "artist", picked.CanonicalTag)
		if pErr == nil && profile.Found {
			res, rErr := s.buildKnowledgeArtistResponse(ctx, keyword, sites, profile)
			return true, res, rErr
		}
	}
	return false, ResolveResponse{}, nil
}

func (s *Service) buildCharacterResponse(ctx context.Context, keyword string, sites []string, profile knowledge.EntityProfile) (ResolveResponse, error) {
	res := emptyKeywordResult()
	res.ResolvedEntity = resolvedEntityFromProfile(profile)
	canonical := strings.TrimSpace(profile.CanonicalTag)
	if canonical == "" {
		canonical = normalizeKnowledgeTag(keyword)
	}
	statusSites := []string{}
	if slices.Contains(sites, "danbooru") {
		res.Sources = append(res.Sources, SourceSpec{
			ID:          "danbooru:character:" + canonical,
			Site:        "danbooru",
			Kind:        "search",
			Label:       canonical,
			Badge:       "tag",
			Query:       canonical,
			URL:         "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(canonical),
			UnitKind:    "post",
			DefaultMode: "top_n",
			DefaultTopN: 50,
			AutoEnable:  true,
		})
		cleanQuery := canonical + " " + characterCleanExcludes
		res.Sources = append(res.Sources, SourceSpec{
			ID:          "danbooru:character_clean:" + canonical,
			Site:        "danbooru",
			Kind:        "search",
			Label:       canonical + " (排除漫画/Q版/黑白)",
			Badge:       "tag",
			Query:       cleanQuery,
			URL:         "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(cleanQuery),
			UnitKind:    "post",
			DefaultMode: "top_n",
			DefaultTopN: 50,
			AutoEnable:  false,
		})
		statusSites = append(statusSites, "danbooru")
	}
	if slices.Contains(sites, "pixiv") {
		pixivTags := uniqueStrings(profile.PixivTags)
		if len(pixivTags) == 0 {
			fallback := strings.TrimSpace(keyword)
			if fallback == "" {
				fallback = canonical
			}
			pixivTags = []string{fallback}
		}
		if len(pixivTags) > 2 {
			pixivTags = pixivTags[:2]
		}
		for i, ptag := range pixivTags {
			res.Sources = append(res.Sources, SourceSpec{
				ID:          "pixiv:tag:" + ptag,
				Site:        "pixiv",
				Kind:        "search",
				Label:       "Pixiv 标签: " + ptag,
				Badge:       "tag",
				Query:       ptag,
				URL:         pixivTagSearchURL(ptag),
				UnitKind:    "work",
				DefaultMode: "top_n",
				DefaultTopN: 50,
				AutoEnable:  i == 0 && len(profile.PixivTags) > 0,
			})
		}
		statusSites = append(statusSites, "pixiv")
	}
	res.SiteStatuses = s.siteStatuses(ctx, statusSites)
	terms := []string{canonical}
	if !strings.EqualFold(canonical, keyword) {
		terms = append(terms, keyword)
	}
	s.appendIndependentSearches(ctx, sites, keyword, terms, &res)
	if err := ctx.Err(); err != nil {
		return ResolveResponse{}, err
	}
	return res, nil
}

func (s *Service) buildKnowledgeArtistResponse(ctx context.Context, keyword string, sites []string, profile knowledge.EntityProfile) (ResolveResponse, error) {
	res := emptyKeywordResult()
	res.ResolvedEntity = resolvedEntityFromProfile(profile)
	canonical := strings.TrimSpace(profile.CanonicalTag)
	if profile.IsBanned {
		res.Warnings = append(res.Warnings, "画师 "+canonical+" 在 Danbooru 受限（banned），建议优先使用 Pixiv 或 X (Twitter) 作为主采集源")
	}
	statusSites := []string{}
	if slices.Contains(sites, "danbooru") && canonical != "" {
		res.Sources = append(res.Sources, SourceSpec{
			ID:          "danbooru:artist:" + canonical,
			Site:        "danbooru",
			Kind:        "search",
			Label:       canonical,
			Badge:       "artist",
			Query:       canonical,
			URL:         "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(canonical),
			UnitKind:    "post",
			DefaultMode: "top_n",
			DefaultTopN: 50,
			AutoEnable:  !profile.IsBanned,
		})
		statusSites = append(statusSites, "danbooru")
	}
	res.SiteStatuses = s.siteStatuses(ctx, statusSites)
	s.appendKnowledgeArtistURLs(ctx, sites, profile.URLs, &res)
	if slices.Contains(sites, "pixiv") && len(profile.PixivTags) > 0 {
		hasPixiv := false
		for _, src := range res.Sources {
			if src.Site == "pixiv" {
				hasPixiv = true
				break
			}
		}
		if !hasPixiv {
			ptag := profile.PixivTags[0]
			res.Sources = append(res.Sources, SourceSpec{
				ID:          "pixiv:tag:" + ptag,
				Site:        "pixiv",
				Kind:        "search",
				Label:       "Pixiv 标签: " + ptag,
				Badge:       "tag",
				Query:       ptag,
				URL:         pixivTagSearchURL(ptag),
				UnitKind:    "work",
				DefaultMode: "top_n",
				DefaultTopN: 50,
				AutoEnable:  profile.IsBanned,
			})
			res.SiteStatuses = appendSiteStatuses(res.SiteStatuses, s.siteStatuses(ctx, []string{"pixiv"}))
		}
	}
	terms := []string{canonical}
	if !strings.EqualFold(canonical, keyword) {
		terms = append(terms, keyword)
	}
	s.appendIndependentSearches(ctx, sites, keyword, terms, &res)
	if err := ctx.Err(); err != nil {
		return ResolveResponse{}, err
	}
	return res, nil
}

func (s *Service) appendKnowledgeArtistURLs(ctx context.Context, allowedSites, rawURLs []string, res *ResolveResponse) {
	seen := map[string]bool{}
	for _, src := range res.Sources {
		seen[src.ID] = true
	}
	addedSites := []string{}
	for _, raw := range rawURLs {
		u, err := parseHTTPURL(raw)
		if err != nil {
			continue
		}
		site := collectURLSite(strings.ToLower(u.Hostname()))
		if !slices.Contains(allowedSites, site) {
			continue
		}
		spec, ok := browsableSource(site, u)
		if ok && !seen[spec.ID] {
			seen[spec.ID] = true
			res.Sources = append(res.Sources, spec)
			if !slices.Contains(addedSites, site) {
				addedSites = append(addedSites, site)
			}
		}
	}
	if len(addedSites) > 0 {
		res.SiteStatuses = appendSiteStatuses(res.SiteStatuses, s.siteStatuses(ctx, addedSites))
	}
}

func (s *Service) appendIndependentSearches(ctx context.Context, sites []string, keyword string, terms []string, res *ResolveResponse) {
	var independent []string
	for _, site := range sites {
		if site == "exhentai" || site == "pawchive" {
			independent = append(independent, site)
		}
	}
	if len(independent) == 0 || s.deps.SearchSite == nil {
		return
	}
	var work sync.WaitGroup
	parts := make([]ResolveResponse, len(independent))
	for i, site := range independent {
		work.Go(func() { parts[i] = s.resolveSiteSearch(ctx, site, keyword, terms) })
	}
	work.Wait()
	var aliases []SourceSpec
	for _, part := range parts {
		for _, src := range part.Sources {
			if src.AliasKeyword == "" {
				res.Sources = append(res.Sources, src)
			} else {
				aliases = append(aliases, src)
			}
		}
		res.SiteStatuses = appendSiteStatuses(res.SiteStatuses, part.SiteStatuses)
		res.Warnings = append(res.Warnings, part.Warnings...)
	}
	res.Sources = append(res.Sources, aliases...)
}

func appendSiteStatuses(existing, extra []SiteStatus) []SiteStatus {
	seen := map[string]bool{}
	for _, st := range existing {
		seen[st.Site] = true
	}
	for _, st := range extra {
		if !seen[st.Site] {
			seen[st.Site] = true
			existing = append(existing, st)
		}
	}
	return existing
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
