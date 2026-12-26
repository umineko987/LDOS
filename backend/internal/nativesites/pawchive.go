package nativesites

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	pawchiveRoot     = "https://pawchive.pw"
	pawchiveAPI      = pawchiveRoot + "/api/v1"
	pawchiveFileHost = "file.pawchive.pw"
	pawchivePreviews = "https://img.pawchive.pw/thumbnail"
	pawchiveBatch    = 50
)

var (
	pawchiveInline        = regexp.MustCompile(`src="(?:https?://pawchive\.(?:pw|st))?(/inline/[^\"]+|/[0-9a-f]{2,4}/[0-9a-f]{2}/[0-9a-f]{64}\.[^\"]+)"`)
	pawchiveShardHost     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.pawchive\.(?:pw|st)$`)
	pawchiveTemporaryHost = regexp.MustCompile(`^t[0-9]+\.pawchive\.pw$`)
)

type pawchiveCreator struct {
	ID           string          `json:"id"`
	Service      string          `json:"service"`
	Name         string          `json:"name"`
	PublicID     string          `json:"public_id"`
	Favorited    int             `json:"favorited"`
	Indexed      json.RawMessage `json:"indexed"`
	Updated      json.RawMessage `json:"updated"`
	EverImported *bool           `json:"ever_imported"`
}

type pawchiveFile struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Server      string `json:"server"`
	TempURL     string `json:"temp_url"`
	PreviewOnly bool   `json:"preview_only"`
	Deferred    bool   `json:"deferred"`
}

type pawchivePost struct {
	ID          string          `json:"id"`
	User        string          `json:"user"`
	Service     string          `json:"service"`
	Origin      string          `json:"origin"`
	HasFull     bool            `json:"has_full"`
	Title       string          `json:"title"`
	Username    string          `json:"username"`
	UserProfile pawchiveCreator `json:"user_profile"`
	Published   string          `json:"published"`
	Added       string          `json:"added"`
	Tags        json.RawMessage `json:"tags"`
	Content     string          `json:"content"`
	File        pawchiveFile    `json:"file"`
	Attachments []pawchiveFile  `json:"attachments"`
}

// PawchiveItems enumerates public Pawchive creators and posts. Keyword searches
// return creators; the workbench supplies a /posts?q= URL if no creators match.
func PawchiveItems(ctx context.Context, c *Client, in Input, yield func(Item) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if in.URL == "" {
		return pawchiveCreators(ctx, c, in, url.Values{"q": {strings.TrimSpace(in.Keyword)}}, yield)
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.User != nil || u.Port() != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("invalid Pawchive URL")
	}
	switch strings.ToLower(u.Hostname()) {
	case "pawchive.pw", "www.pawchive.pw", "pawchive.st", "www.pawchive.st":
	default:
		return errors.New("invalid Pawchive URL")
	}
	params := u.Query()
	p := strings.TrimSuffix(u.Path, "/")
	if p == "/artists" {
		if !params.Has("q") && in.Keyword != "" {
			params.Set("q", strings.TrimSpace(in.Keyword))
		}
		return pawchiveCreators(ctx, c, in, params, yield)
	}
	if p == "/posts" {
		return pawchivePostList(ctx, c, "/posts", params, in, yield)
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if (len(parts) != 3 && len(parts) != 5) || parts[1] != "user" || !pawchiveSegment(parts[0]) || !pawchiveSegment(parts[2]) {
		return errors.New("unsupported Pawchive source URL")
	}
	creatorPath := pawchiveCreatorPath(parts[0], parts[2])
	if len(parts) == 3 {
		return pawchivePostList(ctx, c, creatorPath, params, in, yield)
	}
	if parts[3] != "post" || !pawchiveSegment(parts[4]) {
		return errors.New("unsupported Pawchive source URL")
	}
	var post pawchivePost
	if err := pawchiveJSON(ctx, c, creatorPath+"/post/"+url.PathEscape(parts[4]), &post); err != nil {
		return err
	}
	if post.Service != parts[0] || post.User != parts[2] || post.ID != parts[4] {
		return errors.New("Pawchive returned a different post than requested")
	}
	return yield(pawchiveWork(post, in.Pages))
}

func pawchiveJSON(ctx context.Context, c *Client, endpoint string, dst any) error {
	return c.JSON(ctx, http.MethodGet, pawchiveAPI+endpoint, nil, http.Header{"Accept": {"application/json"}}, dst)
}

func pawchiveSegment(v string) bool {
	return v != "" && v != "." && v != ".." && !strings.ContainsAny(v, "/\\\x00\r\n")
}

func pawchiveCreatorPath(service, id string) string {
	return "/" + url.PathEscape(service) + "/user/" + url.PathEscape(id)
}

func pawchiveCreators(ctx context.Context, c *Client, in Input, params url.Values, yield func(Item) error) error {
	if in.Mode == "download" {
		return errors.New("Pawchive download requires a post, post search, or creator timeline")
	}
	var creators []pawchiveCreator
	if err := pawchiveJSON(ctx, c, "/creators", &creators); err != nil {
		return err
	}
	query, service := strings.ToLower(strings.TrimSpace(params.Get("q"))), strings.ToLower(params.Get("service"))
	creators = slices.DeleteFunc(creators, func(creator pawchiveCreator) bool {
		return !pawchiveSegment(creator.ID) || !pawchiveSegment(creator.Service) ||
			(creator.EverImported != nil && !*creator.EverImported) ||
			(service != "" && creator.Service != service) ||
			(!strings.Contains(strings.ToLower(creator.Name), query) && !strings.Contains(strings.ToLower(creator.PublicID), query))
	})
	matchRank := func(c pawchiveCreator) int {
		if query != "" && (strings.EqualFold(strings.TrimSpace(c.Name), query) || strings.EqualFold(strings.TrimSpace(c.PublicID), query)) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(creators, func(a, b pawchiveCreator) int {
		if rank := cmp.Compare(matchRank(a), matchRank(b)); rank != 0 {
			return rank
		}
		var order int
		switch params.Get("sort_by") {
		case "indexed":
			order = pawchiveCompareTimestamp(a.Indexed, b.Indexed)
		case "updated":
			order = pawchiveCompareTimestamp(a.Updated, b.Updated)
		case "id":
			order = cmp.Compare(a.ID, b.ID)
		case "name":
			order = cmp.Compare(a.Name, b.Name)
		case "service":
			order = cmp.Compare(a.Service, b.Service)
		default:
			order = cmp.Compare(a.Favorited, b.Favorited)
		}
		if params.Get("order") == "asc" {
			return order
		}
		return -order
	})
	if in.Limit > 0 && in.Limit < len(creators) {
		creators = creators[:in.Limit]
	}
	for _, creator := range creators {
		if err := ctx.Err(); err != nil {
			return err
		}
		profile := pawchiveRoot + pawchiveCreatorPath(creator.Service, creator.ID)
		if err := yield(Item{
			ID: creator.Service + ":" + creator.ID, URL: profile, Kind: "account",
			Title: creator.label(), Author: creator.Name, AuthorID: creator.ID, AuthorURL: profile,
			PreviewURL: pawchiveRoot + "/icons/" + url.PathEscape(creator.Service) + "/" + url.PathEscape(creator.ID),
			Meta:       map[string]any{"service": creator.Service, "public_id": creator.PublicID, "favorited": creator.Favorited, "updated": creator.Updated},
		}); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (c pawchiveCreator) label() string {
	platform := c.Service
	switch platform {
	case "patreon":
		platform = "Patreon"
	case "fanbox":
		platform = "FANBOX"
	}
	publicID := strings.TrimSpace(c.PublicID)
	name := cmp.Or(strings.TrimSpace(c.Name), publicID, c.ID)
	if publicID != "" && !strings.EqualFold(name, publicID) {
		return name + "（" + publicID + "）· " + platform
	}
	return name + " · " + platform
}

func pawchiveCompareTimestamp(a, b json.RawMessage) int {
	n, nErr := strconv.ParseInt(string(a), 10, 64)
	m, mErr := strconv.ParseInt(string(b), 10, 64)
	if nErr == nil && mErr == nil {
		return cmp.Compare(n, m)
	}
	return cmp.Compare(string(a), string(b))
}

func pawchivePostList(ctx context.Context, c *Client, endpoint string, params url.Values, in Input, yield func(Item) error) error {
	query := url.Values{}
	for _, key := range []string{"q", "tag"} {
		if value := params.Get(key); value != "" {
			query.Set(key, value)
		}
	}
	start := 0
	if n, err := strconv.Atoi(params.Get("o")); err == nil && n > 0 {
		start = n
	}
	// The API only serves 50-record page boundaries, but a workbench cursor
	// can fall inside a page when the caller requests a smaller page size.
	offset, skip := start-start%pawchiveBatch, start%pawchiveBatch
	count := 0
	for {
		query.Set("o", strconv.Itoa(offset))
		var posts []pawchivePost
		if err := pawchiveJSON(ctx, c, endpoint+"?"+query.Encode(), &posts); err != nil {
			return err
		}
		for _, post := range posts[min(skip, len(posts)):] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !pawchiveSegment(post.Service) || !pawchiveSegment(post.User) || !pawchiveSegment(post.ID) {
				continue
			}
			item := pawchiveWork(post, in.Pages)
			if err := yield(item); err != nil {
				return err
			}
			count++
			if in.Limit > 0 && count == in.Limit {
				return nil
			}
		}
		if len(posts) < pawchiveBatch {
			return nil
		}
		offset += pawchiveBatch
		skip = 0
	}
}

func pawchiveWork(post pawchivePost, pages []int) Item {
	creator := pawchiveRoot + pawchiveCreatorPath(post.Service, post.User)
	work := creator + "/post/" + url.PathEscape(post.ID)
	item := Item{
		ID: post.Service + ":" + post.User + ":" + post.ID, URL: work, Kind: "work",
		Title: strings.TrimSpace(post.Title), Author: post.Username, AuthorID: post.User, AuthorURL: creator,
		Date: post.Published, Tags: pawchiveTags(post.Tags),
		Meta: map[string]any{"service": post.Service, "published": post.Published},
	}
	if item.Title == "" {
		item.Title = "Post " + post.ID
	}
	if item.Author == "" {
		item.Author = post.UserProfile.Name
	}
	if item.Date == "" {
		item.Date = post.Added
	}
	files := make([]pawchiveFile, 0, len(post.Attachments)+1)
	if post.File != (pawchiveFile{}) {
		files = append(files, post.File)
	}
	files = append(files, post.Attachments...)
	inlineStart := len(files)
	for _, match := range pawchiveInline.FindAllStringSubmatch(post.Content, -1) {
		files = append(files, pawchiveFile{Path: html.UnescapeString(match[1])})
	}
	seen := make(map[string]bool, len(files))
	// Kemono imports often have only a thumbnail at the advertised path.
	// A signed attachment is independent of the post-level archive status.
	staticOriginals := post.HasFull || !strings.EqualFold(post.Origin, "kemono")
	// Keep the upstream attachment order even when a slot cannot be downloaded.
	for i, file := range files {
		file.Path = strings.ReplaceAll(file.Path, "\\", "/")
		static := pawchiveStaticURL(file.Path)
		if static != nil && inlineStart < len(files) {
			// An inline copy must not bypass a preview-only attachment or
			// duplicate an original served via a different host or temp URL.
			if i >= inlineStart && seen[static.Path] {
				continue
			}
			seen[static.Path] = true
		}
		if item.PreviewURL == "" && static != nil && pawchivePreviewImage(strings.ToLower(path.Ext(static.Path))) {
			item.PreviewURL = pawchivePreviews + static.EscapedPath()
		}
		mediaURL := pawchiveTempURL(file.TempURL)
		if mediaURL == nil && static != nil && staticOriginals && !file.PreviewOnly && !file.Deferred {
			if file.Server != "" && strings.HasPrefix(file.Path, "/") {
				server, err := url.Parse(file.Server)
				if err != nil || !pawchiveFileOrigin(server) || (server.Path != "" && server.Path != "/") ||
					server.RawQuery != "" || server.ForceQuery {
					continue
				}
				static.Host = server.Host
			}
			mediaURL = static
		}
		if mediaURL == nil {
			continue
		}
		source := mediaURL.String()
		if seen[source] {
			continue
		}
		seen[source] = true
		ext := strings.ToLower(path.Ext(mediaURL.Path))
		if ext == "" || ext == ".bin" {
			if nameExt := path.Ext(file.Name); nameExt != "" {
				ext = strings.ToLower(nameExt)
			}
		}
		item.MediaCount++
		page := i + 1
		if len(pages) == 0 || slices.Contains(pages, page) {
			item.Media = append(item.Media, Media{
				URL: source, Extension: strings.TrimPrefix(ext, "."), Quality: "original", Page: page,
				Headers: http.Header{"Accept-Encoding": {"identity"}, "Referer": {work}},
			})
		}
	}
	return item
}

func pawchiveTags(raw json.RawMessage) []string {
	var tags []string
	if json.Unmarshal(raw, &tags) == nil {
		return tags
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && len(s) >= 2 && s[0] == '{' && s[len(s)-1] == '}' && len(s) > 2 {
		return strings.Split(strings.ReplaceAll(s[1:len(s)-1], `"`, ""), ",")
	}
	return nil
}

func pawchiveFileOrigin(u *url.URL) bool {
	host := strings.ToLower(u.Host)
	return u.Scheme == "https" && u.User == nil && u.Fragment == "" && pawchiveShardHost.MatchString(host) &&
		!strings.HasPrefix(host, "img.") && !strings.HasPrefix(host, "www.")
}

func pawchiveStaticURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Path == "" || path.Clean(u.Path) != u.Path {
		return nil
	}
	if u.Host == "" && u.Scheme == "" && strings.HasPrefix(u.Path, "/") && !strings.HasPrefix(u.Path, "//") {
		return &url.URL{Scheme: "https", Host: pawchiveFileHost, Path: "/data" + u.Path, RawQuery: u.RawQuery}
	}
	if pawchiveFileOrigin(u) && strings.HasPrefix(u.Path, "/data/") {
		return u
	}
	return nil
}

func pawchiveTempURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || !pawchiveTemporaryHost.MatchString(strings.ToLower(u.Host)) || path.Clean(u.Path) != u.Path {
		return nil
	}
	if strings.HasPrefix(u.Path, "/f/") || strings.HasPrefix(u.Path, "/v/") {
		return u
	}
	return nil
}

func pawchivePreviewImage(ext string) bool {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif":
		return true
	}
	return false
}
