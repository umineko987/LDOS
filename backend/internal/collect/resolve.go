package collect

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"ldos/backend/internal/discovery"
	"ldos/backend/internal/discoverydata"
)

var (
	danPoolPathRe     = regexp.MustCompile(`^/pools/([1-9][0-9]{0,19})/?$`)
	danFavGroupPathRe = regexp.MustCompile(`^/favorite_groups/([1-9][0-9]{0,19})/?$`)
	danPostPathRe     = regexp.MustCompile(`^/posts/([1-9][0-9]{0,19})/?$`)
	danUserFavPathRe  = regexp.MustCompile(`^/users/([1-9][0-9]{0,19})/favorites/?$`)
	pixivUserPathRe   = regexp.MustCompile(`^/(?:en/)?users/([1-9][0-9]{0,19})(?:/artworks)?/?$`)
	positiveIDRe      = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	danPostIDsRe      = regexp.MustCompile(`^id:([1-9][0-9]{0,19}(?:,[1-9][0-9]{0,19})*)$`)
	pixivWorkPathRe   = regexp.MustCompile(`^/(?:en/)?(?:artworks|i)/([1-9][0-9]{0,19})/?$`)
	xHandleRe         = regexp.MustCompile(`^@([A-Za-z0-9_]{1,15})$`)
	xMediaPathRe      = regexp.MustCompile(`^/([A-Za-z0-9_]{1,15})(?:/media)?/?$`)
	xStatusPathRe     = regexp.MustCompile(`^/([A-Za-z0-9_]{1,15}|i/web)/status/([1-9][0-9]{0,19})(?:/(?:photo|video)/[1-9][0-9]*)?/?$`)
	ehGalleryPathRe   = regexp.MustCompile(`(?i)^/g/([1-9][0-9]{0,19})/([0-9a-f]{10})/?$`)
	pawUserPathRe     = regexp.MustCompile(`^/([A-Za-z0-9_-]+)/user/([^/]+)/?$`)
	pawPostPathRe     = regexp.MustCompile(`^/([A-Za-z0-9_-]+)/user/([^/]+)/post/([^/]+)/?$`)
	knownHostTokenRe  = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9+.-]*://|(?:https?|ftp|file|javascript|data|mailto):|//|(?:www\.|mobile\.)?(?:pixiv\.net|x\.com|twitter\.com|danbooru\.donmai\.us|e-hentai\.org|exhentai\.org|pawchive\.(?:pw|st))(?:[/:?#]|$)|@[A-Za-z0-9_]{1,15}$)`)
)

var xReservedHandles = map[string]bool{
	"i": true, "home": true, "search": true, "intent": true, "share": true,
	"hashtag": true, "explore": true, "settings": true, "login": true, "logout": true,
	"signup": true, "account": true, "compose": true, "messages": true, "notifications": true,
	"bookmarks": true, "communities": true, "tos": true, "privacy": true, "about": true,
	"help": true, "download": true, "oauth": true, "jobs": true, "premium": true,
}

var defaultSiteOrder = []string{"danbooru", "pixiv", "twitter", "exhentai", "pawchive"}

// IsXReservedHandle reports whether an X handle is a reserved path segment.
func IsXReservedHandle(handle string) bool {
	return isXReserved(handle)
}

func isXReserved(handle string) bool {
	return xReservedHandles[strings.ToLower(handle)]
}

func normalizeResolveSites(sites []string) ([]string, error) {
	if len(sites) == 0 {
		return defaultSiteOrder, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(sites))
	for _, raw := range sites {
		spec, err := discoverydata.SearchSite(raw)
		if err != nil {
			return nil, problem(422, "invalid_collect_site", err.Error())
		}
		if !seen[spec.Site] {
			seen[spec.Site] = true
			out = append(out, spec.Site)
		}
	}
	return out, nil
}

func (s *Service) siteStatuses(ctx context.Context, sites []string) []SiteStatus {
	out := make([]SiteStatus, 0, len(sites))
	for _, site := range sites {
		if s.deps.AuthStatus == nil {
			out = append(out, SiteStatus{Site: site, Authorized: true, State: "ready"})
			continue
		}
		raw, err := s.deps.AuthStatus(ctx, site)
		if err != nil || raw == nil {
			out = append(out, SiteStatus{Site: site, Authorized: false, State: "unknown", Summary: "无法确认站点登录状态"})
			continue
		}
		authorized, _ := raw["authorized"].(bool)
		state, _ := raw["state"].(string)
		summary, _ := raw["summary"].(string)
		out = append(out, SiteStatus{Site: site, Authorized: authorized, State: state, Summary: summary})
	}
	return out
}

func looksLikeURLOrHandle(token string) bool {
	return knownHostTokenRe.MatchString(strings.TrimSpace(token))
}

func normalizeEntityKind(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "auto", nil
	case "artist", "character", "tag":
		return strings.ToLower(strings.TrimSpace(raw)), nil
	default:
		return "", problem(422, "validation_error", "entity_kind 必须为 auto、artist、character 或 tag")
	}
}

func normalizeDatasetKind(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case "character", "style", "concept":
		return strings.ToLower(strings.TrimSpace(raw)), nil
	default:
		return "", problem(422, "validation_error", "dataset_kind 必须为 character、style 或 concept")
	}
}

func (s *Service) Resolve(ctx context.Context, datasetID string, req ResolveRequest) (ResolveResponse, error) {
	if err := s.deps.RequireDataset(ctx, datasetID); err != nil {
		return ResolveResponse{}, err
	}
	entityKind, err := normalizeEntityKind(req.EntityKind)
	if err != nil {
		return ResolveResponse{}, err
	}
	datasetKind, err := normalizeDatasetKind(req.DatasetKind)
	if err != nil {
		return ResolveResponse{}, err
	}
	trimmed := strings.TrimSpace(req.Input)
	if trimmed == "" || len(trimmed) > 32768 {
		return ResolveResponse{}, problem(422, "invalid_collect_input", "请输入画师名、角色名、别名或图站链接")
	}

	tokens := strings.Fields(trimmed)
	allURLs := len(tokens) > 0
	for _, tok := range tokens {
		if !looksLikeURLOrHandle(tok) {
			allURLs = false
			break
		}
	}
	if allURLs {
		if req.ArtistID != nil {
			return ResolveResponse{}, problem(422, "invalid_collect_artist", "artist_id 只能用于画师名或别名")
		}
		return s.resolveURLTokens(ctx, tokens)
	}
	if len(trimmed) > 500 {
		return ResolveResponse{}, problem(422, "invalid_collect_keyword", "搜索关键词长度不能超过 500 个字符")
	}
	sites, err := normalizeResolveSites(req.Sites)
	if err != nil {
		return ResolveResponse{}, err
	}
	return s.resolveKeyword(ctx, trimmed, sites, req.ArtistID, entityKind, datasetKind)
}

func parseInputURL(token string) (*url.URL, error) {
	if m := xHandleRe.FindStringSubmatch(token); m != nil {
		if isXReserved(m[1]) {
			return nil, problem(422, "invalid_collect_url", "不支持该 X 保留用户名: "+token)
		}
		return url.Parse("https://x.com/" + strings.ToLower(m[1]) + "/media")
	}
	raw := token
	if !strings.Contains(raw, "://") && !strings.Contains(raw, ":") && !strings.HasPrefix(raw, "//") {
		raw = "https://" + raw
	}
	return parseHTTPURL(raw)
}

func parseHTTPURL(raw string) (*url.URL, error) {
	authorityCheck := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	if idx := strings.IndexAny(authorityCheck, "/?#"); idx >= 0 {
		authorityCheck = authorityCheck[:idx]
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Port() != "" || u.Host == "" {
		return nil, problem(422, "invalid_collect_url", "链接格式无效: "+raw)
	}
	if !strings.EqualFold(authorityCheck, u.Hostname()) {
		return nil, problem(422, "invalid_collect_url", "链接包含不支持的主机名或端口: "+raw)
	}
	return u, nil
}

func (s *Service) resolveURLTokens(ctx context.Context, tokens []string) (ResolveResponse, error) {
	sources := []SourceSpec{}
	var danPostIDs []string
	seenIDs := map[string]bool{}
	seenSites := map[string]bool{}
	siteOrder := []string{}

	addSite := func(site string) {
		if !seenSites[site] {
			seenSites[site] = true
			siteOrder = append(siteOrder, site)
		}
	}
	addSource := func(spec SourceSpec) {
		if seenIDs[spec.ID] {
			return
		}
		seenIDs[spec.ID] = true
		addSite(spec.Site)
		sources = append(sources, spec)
	}

	for _, tok := range tokens {
		u, err := parseInputURL(tok)
		if err != nil {
			return ResolveResponse{}, err
		}
		host := strings.ToLower(u.Hostname())
		site := collectURLSite(host)
		if spec, ok := browsableSource(site, u); ok {
			spec.AutoEnable = true
			addSource(spec)
			continue
		}
		switch site {
		case "danbooru":
			if m := danPoolPathRe.FindStringSubmatch(u.Path); m != nil {
				addSource(SourceSpec{
					ID: "danbooru:pool:" + m[1], Site: "danbooru", Kind: "pool",
					Label: "Pool #" + m[1], Badge: "pool", Reference: m[1],
					URL:      "https://danbooru.donmai.us/pools/" + m[1],
					UnitKind: "post", DefaultMode: "all", AutoEnable: true,
				})
				continue
			}
			if m := danFavGroupPathRe.FindStringSubmatch(u.Path); m != nil {
				addSource(SourceSpec{
					ID: "danbooru:favorite_group:" + m[1], Site: "danbooru", Kind: "favorite_group",
					Label: "收藏分组 #" + m[1], Badge: "group", Reference: m[1],
					URL:      "https://danbooru.donmai.us/favorite_groups/" + m[1],
					UnitKind: "post", DefaultMode: "all", AutoEnable: true,
				})
				continue
			}
			if m := danPostPathRe.FindStringSubmatch(u.Path); m != nil {
				danPostIDs = append(danPostIDs, m[1])
				addSite("danbooru")
				continue
			}
			if m := danUserFavPathRe.FindStringSubmatch(u.Path); m != nil {
				addSource(SourceSpec{
					ID: "danbooru:favorites:uid:" + m[1], Site: "danbooru", Kind: "favorites",
					Label: "Danbooru 用户 #" + m[1] + " 收藏", Badge: "favorites",
					Reference: "https://danbooru.donmai.us/users/" + m[1] + "/favorites",
					URL:       "https://danbooru.donmai.us/users/" + m[1] + "/favorites",
					UnitKind:  "post", DefaultMode: "top_n", DefaultTopN: 50, AutoEnable: true,
				})
				continue
			}
			pathTrimmed := strings.TrimSuffix(u.Path, "/")
			if pathTrimmed == "/favorites" {
				uid := strings.TrimSpace(u.Query().Get("user_id"))
				ref := ""
				target := "https://danbooru.donmai.us/favorites"
				label := "Danbooru 我的收藏"
				id := "danbooru:favorites:self"
				if uid != "" {
					if _, err := strconv.Atoi(uid); err != nil {
						return ResolveResponse{}, problem(422, "invalid_collect_url", "Danbooru 用户收藏链接无效: "+tok)
					}
					target += "?user_id=" + uid
					ref = target
					label = "Danbooru 用户 #" + uid + " 收藏"
					id = "danbooru:favorites:uid:" + uid
				}
				addSource(SourceSpec{
					ID: id, Site: "danbooru", Kind: "favorites", Label: label, Badge: "favorites",
					Reference: ref, URL: target,
					UnitKind: "post", DefaultMode: "top_n", DefaultTopN: 50, AutoEnable: true,
				})
				continue
			}
			if pathTrimmed == "/posts" {
				tags := strings.TrimSpace(u.Query().Get("tags"))
				if name, ok := strings.CutPrefix(tags, "ordfav:"); ok && validFavoriteName(name) && len(u.Query()["tags"]) == 1 {
					addSource(SourceSpec{
						ID: "danbooru:favorites:" + name, Site: "danbooru", Kind: "favorites",
						Label: name + " 的收藏", Badge: "favorites", Reference: name,
						URL:      "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(tags),
						UnitKind: "post", DefaultMode: "top_n", DefaultTopN: 50, AutoEnable: true,
					})
					continue
				}
				if m := danPostIDsRe.FindStringSubmatch(tags); m != nil && len(u.Query()["tags"]) == 1 {
					danPostIDs = append(danPostIDs, strings.Split(m[1], ",")...)
					addSite("danbooru")
					continue
				}
			}
			return ResolveResponse{}, problem(422, "invalid_collect_url", "不支持该 Danbooru 链接路径: "+tok)

		case "pixiv":
			if m := pixivWorkPathRe.FindStringSubmatch(u.Path); m != nil {
				target := "https://www.pixiv.net/artworks/" + m[1]
				addSource(SourceSpec{
					ID: "pixiv:work:" + m[1], Site: "pixiv", Kind: "single_work",
					Label: "Pixiv 作品 #" + m[1], Badge: "work", WorkID: m[1], URL: target,
					Total: intPtr(1), UnitKind: "work", DefaultMode: "all", AutoEnable: true,
				})
				continue
			}
			return ResolveResponse{}, problem(422, "invalid_collect_url", "不支持该 Pixiv 链接: "+tok)

		case "twitter":
			if m := xStatusPathRe.FindStringSubmatch(u.Path); m != nil {
				who := strings.ToLower(m[1])
				if who == "i" || who == "i/web" {
					who = "i/web"
				} else if isXReserved(who) {
					return ResolveResponse{}, problem(422, "invalid_collect_url", "不支持该 X 帖子链接: "+tok)
				}
				target := "https://x.com/" + who + "/status/" + m[2]
				addSource(SourceSpec{
					ID: "twitter:work:" + m[2], Site: "twitter", Kind: "single_work",
					Label: "X 帖子 #" + m[2], Badge: "work", WorkID: m[2], URL: target,
					Total: intPtr(1), UnitKind: "work", DefaultMode: "all", AutoEnable: true,
				})
				continue
			}
			return ResolveResponse{}, problem(422, "invalid_collect_url", "不支持该 X / Twitter 链接: "+tok)

		case "exhentai":
			return ResolveResponse{}, problem(422, "invalid_collect_url", "请输入具体的 EH 画廊链接 (/g/ID/TOKEN/): "+tok)

		case "pawchive":
			if m := pawPostPathRe.FindStringSubmatch(u.Path); m != nil {
				svc, uid, pid := strings.ToLower(m[1]), m[2], m[3]
				target := fmt.Sprintf("https://pawchive.pw/%s/user/%s/post/%s", svc, uid, pid)
				addSource(SourceSpec{
					ID: "pawchive:work:" + svc + ":" + uid + ":" + pid, Site: "pawchive", Kind: "single_work",
					Label: fmt.Sprintf("%s/%s #%s", svc, uid, pid), Badge: "work", WorkID: pid, URL: target,
					Total: intPtr(1), UnitKind: "work", DefaultMode: "all", AutoEnable: true,
				})
				continue
			}
			return ResolveResponse{}, problem(422, "invalid_collect_url", "不支持该 Pawchive 链接: "+tok)

		default:
			return ResolveResponse{}, problem(422, "invalid_collect_url", "暂不支持该图站链接: "+tok)
		}
	}

	if len(danPostIDs) > 0 {
		if len(danPostIDs) > 200 {
			return ResolveResponse{}, problem(422, "invalid_collect_url", "单次粘贴的 Danbooru 单帖链接不能超过 200 条")
		}
		uniq := uniqueStrings(danPostIDs)
		query := "id:" + strings.Join(uniq, ",")
		if len(query) > discovery.MaxDanbooruQueryBytes {
			return ResolveResponse{}, problem(422, "invalid_collect_url", fmt.Sprintf("合并后的 Danbooru 单帖查询超过当前浏览上限（%d 字节）", discovery.MaxDanbooruQueryBytes))
		}
		label := "Danbooru #" + uniq[0]
		if len(uniq) > 1 {
			label = fmt.Sprintf("Danbooru %d 张帖子", len(uniq))
		}
		addSource(SourceSpec{
			ID: "danbooru:posts:" + strings.Join(uniq, ","), Site: "danbooru", Kind: "search",
			Label: label, Badge: "work", Query: query,
			URL:      "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(query),
			Total:    intPtr(len(uniq)),
			UnitKind: "post", DefaultMode: "all", AutoEnable: true,
		})
	}

	return ResolveResponse{
		ResolvedMode: "url",
		Sources:      sources,
		SiteStatuses: s.siteStatuses(ctx, siteOrder),
		Warnings:     []string{},
	}, nil
}

func collectURLSite(host string) string {
	switch host {
	case "danbooru.donmai.us", "www.danbooru.donmai.us":
		return "danbooru"
	case "pixiv.net", "www.pixiv.net":
		return "pixiv"
	case "x.com", "www.x.com", "mobile.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com":
		return "twitter"
	case "pawchive.pw", "www.pawchive.pw", "pawchive.st", "www.pawchive.st":
		return "pawchive"
	case "e-hentai.org", "exhentai.org":
		return "exhentai"
	default:
		return ""
	}
}

// browsableSource accepts artist feeds and concrete EH galleries, not site searches.
func browsableSource(site string, u *url.URL) (SourceSpec, bool) {
	spec := SourceSpec{Site: site, Kind: "timeline", UnitKind: "work", DefaultMode: "top_n", DefaultTopN: 50}
	switch site {
	case "pixiv":
		var uid string
		if m := pixivUserPathRe.FindStringSubmatch(u.EscapedPath()); m != nil {
			uid = m[1]
		} else if path := strings.TrimSuffix(u.EscapedPath(), "/"); path == "/member.php" || path == "/en/member.php" {
			ids := u.Query()["id"]
			if len(ids) == 1 && positiveIDRe.MatchString(ids[0]) {
				uid = ids[0]
			}
		}
		if uid == "" {
			return SourceSpec{}, false
		}
		spec.ID, spec.Label, spec.Badge = "pixiv:timeline:"+uid, "Pixiv 画师 #"+uid, "artist"
		spec.URL = "https://www.pixiv.net/users/" + uid + "/artworks"
	case "twitter":
		m := xMediaPathRe.FindStringSubmatch(u.EscapedPath())
		if m == nil || isXReserved(m[1]) {
			return SourceSpec{}, false
		}
		handle := strings.ToLower(m[1])
		spec.ID, spec.Label, spec.Badge = "twitter:timeline:"+handle, "@"+handle, "account"
		spec.URL = "https://x.com/" + handle + "/media"
	case "pawchive":
		m := pawUserPathRe.FindStringSubmatch(u.Path)
		if m == nil || u.RawPath != "" || m[2] == "." || m[2] == ".." || strings.ContainsAny(m[2], "\\?#") || strings.ContainsFunc(m[2], unicode.IsControl) {
			return SourceSpec{}, false
		}
		svc, uid := strings.ToLower(m[1]), m[2]
		spec.ID, spec.Label, spec.Badge = "pawchive:timeline:"+svc+":"+uid, svc+" / "+uid, "account"
		spec.URL = "https://pawchive.pw/" + svc + "/user/" + url.PathEscape(uid)
	case "exhentai":
		m := ehGalleryPathRe.FindStringSubmatch(u.EscapedPath())
		if m == nil {
			return SourceSpec{}, false
		}
		return SourceSpec{
			ID: "exhentai:gallery:" + m[1], Site: site, Kind: "eh_gallery",
			Label: "EH 画廊 #" + m[1], Badge: "gallery", UnitKind: "page", DefaultMode: "all",
			URL: "https://" + strings.ToLower(u.Hostname()) + "/g/" + m[1] + "/" + strings.ToLower(m[2]) + "/",
		}, true
	default:
		return SourceSpec{}, false
	}
	return spec, true
}

// ValidDanbooruFavoriteName reports whether a Danbooru username is valid for ordfav:.
func ValidDanbooruFavoriteName(name string) bool {
	return validFavoriteName(name)
}

func validFavoriteName(name string) bool {
	return name != "" && !strings.EqualFold(name, "Anonymous") && !strings.ContainsAny(name, ":/\\?#&=%@") && !strings.ContainsFunc(name, unicode.IsSpace) && !strings.ContainsFunc(name, unicode.IsControl)
}

func (s *Service) resolveArtistSources(ctx context.Context, req discovery.Request, sites []string, res *ResolveResponse) error {
	var sourceSites []string
	if slices.Contains(sites, "danbooru") {
		name := res.Artist.Name
		res.Sources = append(res.Sources, SourceSpec{
			ID: "danbooru:artist:" + strconv.Itoa(res.Artist.ID), Site: "danbooru", Kind: "search",
			Label: name, Badge: "artist", Query: name, URL: "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(name),
			UnitKind: "post", DefaultMode: "top_n", DefaultTopN: 50,
		})
		sourceSites = append(sourceSites, "danbooru")
		if len(sites) == 1 {
			res.SiteStatuses = s.siteStatuses(ctx, sourceSites)
			return nil
		}
	}
	urls, err := s.deps.ActiveArtistURLs(ctx, req, res.Artist.ID)
	if err != nil {
		res.SiteStatuses = s.siteStatuses(ctx, sourceSites)
		return err
	}
	seen := map[string]bool{}
	for _, raw := range urls {
		u, err := parseHTTPURL(raw)
		if err != nil {
			continue
		}
		site := collectURLSite(strings.ToLower(u.Hostname()))
		if !slices.Contains(sites, site) {
			continue
		}
		spec, ok := browsableSource(site, u)
		if ok && !seen[spec.ID] {
			seen[spec.ID] = true
			res.Sources = append(res.Sources, spec)
			if !slices.Contains(sourceSites, site) {
				sourceSites = append(sourceSites, site)
			}
		}
	}
	res.SiteStatuses = s.siteStatuses(ctx, sourceSites)
	return nil
}

func intPtr(v int) *int { return &v }

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func mapSlice(v any) []map[string]any {
	if rows, ok := v.([]map[string]any); ok {
		return rows
	}
	if list, ok := v.([]any); ok {
		out := make([]map[string]any, 0, len(list))
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
