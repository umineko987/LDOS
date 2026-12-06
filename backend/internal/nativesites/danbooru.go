package nativesites

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"ldos/backend/internal/danboorurate"
)

const danbooruHost = "danbooru.donmai.us"
const danbooruRoot = "https://" + danbooruHost

var (
	danbooruErrTarget = errors.New("unsupported Danbooru URL")
	danbooruErrAPI    = errors.New("invalid Danbooru API response")
	danbooruErrRate   = errors.New("Danbooru local throttle state unavailable")
)

type danbooruTarget struct {
	kind, id, endpoint, tags string
	params                   url.Values
}

func danbooruParseTarget(in Input) (danbooruTarget, error) {
	if in.URL == "" {
		return danbooruTarget{kind: "tag", endpoint: "/posts.json", tags: strings.TrimSpace(in.Keyword)}, nil
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host != danbooruHost || u.User != nil || u.Opaque != "" || u.RawPath != "" {
		return danbooruTarget{}, danbooruErrTarget
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return danbooruTarget{}, danbooruErrTarget
	}
	for key := range q {
		if danbooruSecretParameter(key) {
			return danbooruTarget{}, danbooruErrTarget
		}
	}
	p := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".json")
	switch p {
	case "/posts":
		tags := q.Get("tags")
		if !q.Has("tags") {
			tags = in.Keyword
		}
		return danbooruTarget{kind: "tag", endpoint: "/posts.json", tags: strings.TrimSpace(tags)}, nil
	case "/artists":
		if in.Keyword != "" && len(q) == 0 {
			q.Set("search[any_name_matches]", strings.Join(strings.Fields(in.Keyword), " "))
		}
		return danbooruTarget{kind: "artist-search", endpoint: "/artists.json", params: q}, nil
	case "/favorites", "/profile":
		id := danbooruID(q.Get("user_id"))
		if q.Has("user_id") && id == "" {
			return danbooruTarget{}, danbooruErrTarget
		}
		if id != "" {
			return danbooruTarget{kind: "favorites", id: id, endpoint: "/users/" + id + ".json"}, nil
		}
		return danbooruTarget{kind: "favorites", endpoint: "/profile.json"}, nil
	}
	for _, route := range []struct{ path, kind, endpoint string }{
		{"/posts/", "post", "/posts/"}, {"/post/show/", "post", "/posts/"},
		{"/pools/", "pool", "/pools/"}, {"/pool/show/", "pool", "/pools/"},
		{"/favorite_groups/", "favgroup", "/favorite_groups/"}, {"/favorite_group/show/", "favgroup", "/favorite_groups/"},
		{"/artists/", "artist", "/artists/"}, {"/users/", "favorites", "/users/"},
	} {
		if rest, ok := strings.CutPrefix(p, route.path); ok {
			if route.kind == "favorites" {
				rest = strings.TrimSuffix(rest, "/favorites")
			}
			if id := danbooruID(rest); id != "" {
				return danbooruTarget{kind: route.kind, id: id, endpoint: route.endpoint + id + ".json"}, nil
			}
		}
	}
	return danbooruTarget{}, danbooruErrTarget
}

func danbooruID(s string) string {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || s[0] == '+' {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func danbooruSecretParameter(key string) bool {
	switch strings.ToLower(key) {
	case "login", "api_key", "username", "password", "authorization", "cookie", "access_token":
		return true
	}
	return false
}

// DanbooruItems enumerates posts using the Danbooru JSON API. Directory
// searches browse artist identities; downloading them follows their tag feeds.
func DanbooruItems(ctx context.Context, c *Client, in Input, yield func(Item) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := danbooruParseTarget(in)
	if err != nil {
		return err
	}
	r := danbooruReader{client: c, input: in, yield: yield, auth: make(map[string]*danbooruAuth), seen: make(map[string]bool)}
	if in.CacheFile != "" {
		r.rate = filepath.Join(filepath.Dir(in.CacheFile), danboorurate.FileName)
	} else {
		r.rate = os.Getenv(danboorurate.Environment)
	}
	switch target.kind {
	case "post":
		var post danbooruPost
		if err := r.get(ctx, target.kind, target.endpoint, nil, &post); err != nil {
			return err
		}
		if danbooruID(post.ID.String()) != target.id {
			return danbooruErrAPI
		}
		return r.emit(ctx, post.item(in))
	case "pool", "favgroup":
		return r.collection(ctx, target)
	case "favorites":
		var user struct {
			ID        json.Number `json:"id"`
			Name      string      `json:"name"`
			Anonymous bool        `json:"is_anonymous"`
			Level     *int        `json:"level"`
		}
		if err := r.get(ctx, "tag", target.endpoint, nil, &user); err != nil {
			return err
		}
		id := danbooruID(user.ID.String())
		if id == "" || user.Anonymous || (user.Level != nil && *user.Level == 0) || !danbooruName(user.Name) || strings.EqualFold(user.Name, "anonymous") {
			return NewStatusError(http.StatusUnauthorized)
		}
		if target.id != "" && id != target.id {
			return danbooruErrAPI
		}
		return r.posts(ctx, "ordfav:"+user.Name)
	case "artist", "artist-search":
		return r.artists(ctx, target)
	default:
		return r.posts(ctx, target.tags)
	}
}

type danbooruReader struct {
	client *Client
	input  Input
	yield  func(Item) error
	auth   map[string]*danbooruAuth
	rate   string
	seen   map[string]bool
	count  int
}

func (r *danbooruReader) done() bool { return r.input.Limit > 0 && r.count >= r.input.Limit }

func (r *danbooruReader) emit(ctx context.Context, item Item) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.seen[item.URL] {
		return nil
	}
	r.seen[item.URL] = true
	r.count++
	return r.yield(item)
}

func (r *danbooruReader) get(ctx context.Context, kind, endpoint string, q url.Values, dst any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	auth := r.auth[kind]
	if auth == nil {
		var err error
		auth, err = danbooruLoadAuth(r.input, kind)
		if err != nil {
			return err
		}
		r.auth[kind] = auth
	}
	u := &url.URL{Scheme: "https", Host: danbooruHost, Path: endpoint, RawQuery: q.Encode()}
	headers, err := auth.forEndpoint(u)
	if err != nil {
		return err
	}
	if r.rate != "" {
		if err := danboorurate.Wait(ctx, r.rate); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return danbooruErrRate
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return danbooruErrTarget
	}
	req.Header = headers
	if !danbooruHeaderPresent(req.Header, "Accept") {
		req.Header.Set("Accept", "application/json")
	}
	// No credential of any kind may follow an API redirect. The per-operation
	// transport still handles proxy routing and target validation.
	h := *r.client.HTTP
	h.Jar = nil
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := (&Client{HTTP: &h}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests && r.rate != "" {
		if err := danboorurate.Cooldown(ctx, r.rate, resp.Header.Get("Retry-After")); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return danbooruErrRate
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return NewStatusError(resp.StatusCode)
	}
	const max = 64 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return err
	}
	if len(data) > max || json.Unmarshal(data, dst) != nil {
		return danbooruErrAPI
	}
	return nil
}

type danbooruPost struct {
	ID         json.Number `json:"id"`
	CreatedAt  string      `json:"created_at"`
	Tags       string      `json:"tag_string"`
	Artists    string      `json:"tag_string_artist"`
	Copyrights string      `json:"tag_string_copyright"`
	Characters string      `json:"tag_string_character"`
	MetaTags   string      `json:"tag_string_meta"`
	Source     string      `json:"source"`
	Preview    string      `json:"preview_file_url"`
	Sample     string      `json:"large_file_url"`
	File       string      `json:"file_url"`
	Extension  string      `json:"file_ext"`
	Rating     string      `json:"rating"`
	Score      *int        `json:"score"`
	Width      int         `json:"image_width"`
	Height     int         `json:"image_height"`
	Asset      struct {
		Variants []struct {
			Type  string `json:"type"`
			URL   string `json:"url"`
			Width int    `json:"width"`
		} `json:"variants"`
	} `json:"media_asset"`
}

func (p danbooruPost) item(in Input) Item {
	id := danbooruID(p.ID.String())
	item := Item{ID: id, URL: danbooruRoot + "/posts/" + id, Kind: "work", Title: "Post " + id,
		Date: p.CreatedAt, Tags: strings.Fields(p.Tags), MediaCount: 1, Meta: make(map[string]any)}
	if copyright := strings.Fields(p.Copyrights); len(copyright) > 0 {
		item.Title = strings.Join(copyright, " / ")
		item.Meta["copyrights"] = copyright
	}
	if artists := strings.Fields(p.Artists); len(artists) > 0 {
		item.Author, item.AuthorID = strings.ReplaceAll(artists[0], "_", " "), artists[0]
		item.AuthorURL = danbooruRoot + "/artists?" + url.Values{"search[name]": {artists[0]}}.Encode()
		item.Meta["artists"] = artists
	}
	item.Meta["rating"] = p.Rating
	if p.Score != nil {
		item.Meta["score"] = *p.Score
	}
	item.Meta["width"], item.Meta["height"] = p.Width, p.Height
	item.Meta["characters"] = strings.Fields(p.Characters)
	if metaTags := strings.Fields(p.MetaTags); len(metaTags) > 0 {
		item.Meta["meta_tags"] = metaTags
	}
	if source := danbooruSourceURL(p.Source); source != "" {
		item.Meta["source_url"] = source
	}
	original := danbooruMediaURL(p.File, true)
	best := 0
	for _, v := range p.Asset.Variants {
		if v.Type == "original" {
			if original == nil {
				original = danbooruMediaURL(v.URL, true)
			}
			continue
		}
		size := v.Width
		if nominal, _, ok := strings.Cut(v.Type, "x"); ok {
			if n, err := strconv.Atoi(nominal); err == nil && n > 0 {
				size = n
			}
		}
		if u := danbooruMediaURL(v.URL, false); u != nil && size > 0 && (best == 0 || (size >= 360 && (best < 360 || size < best)) || (size < 360 && best < 360 && size > best)) {
			item.PreviewURL, best = u.String(), size
		}
	}
	if item.PreviewURL == "" {
		if u := danbooruMediaURL(p.Preview, false); u != nil {
			item.PreviewURL = u.String()
		} else if u := danbooruMediaURL(p.Sample, false); u != nil {
			item.PreviewURL = u.String()
		}
	}
	quality := "original"
	if original == nil {
		if display := DanbooruDisplayURL(p.Extension, p.Sample); display != "" {
			original, _ = url.Parse(display)
			quality = "display"
		}
	}
	item.Meta["downloadable"] = original != nil
	if original == nil {
		item.Meta["download_unavailable_reason"] = "missing_file_url"
		return item
	}
	if len(in.Pages) == 0 || slices.Contains(in.Pages, 1) {
		ext := strings.TrimPrefix(strings.ToLower(path.Ext(original.Path)), ".")
		if ext == "" {
			ext = strings.ToLower(p.Extension)
		}
		item.Media = []Media{{URL: original.String(), Page: 1, Extension: ext, Quality: quality}}
	}
	return item
}

// DanbooruDisplayURL accepts a declared still image's site-provided sample, never a poster or grid thumbnail.
func DanbooruDisplayURL(fileExt, raw string) string {
	switch strings.ToLower(fileExt) {
	case "jpg", "jpeg", "png", "webp":
	default:
		return ""
	}
	u := danbooruMediaURL(raw, false)
	if u == nil || !strings.HasPrefix(u.Path, "/sample/") {
		return ""
	}
	return u.String()
}

func danbooruSourceURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for key := range q {
		if danbooruSecretParameter(key) {
			return ""
		}
	}
	return u.String()
}

func danbooruMediaURL(raw string, original bool) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Host == "" && !strings.HasPrefix(u.Path, "/")) || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path == "" {
		return nil
	}
	u = (&url.URL{Host: danbooruHost, Scheme: "https"}).ResolveReference(u)
	if u.Scheme != "https" || (u.Host != danbooruHost && u.Host != "cdn.donmai.us") {
		return nil
	}
	if original {
		for _, part := range strings.Split(strings.ToLower(u.Path), "/") {
			switch part {
			case "preview", "sample", "180x180", "360x360", "720x720":
				return nil
			}
		}
	}
	return u
}

func danbooruPagePrefix(tags string) string {
	prefix := "b"
	for _, term := range strings.Fields(tags) {
		switch {
		case term == "order:id", term == "order:id_asc":
			prefix = "a"
		case term == "order:id_desc":
			prefix = "b"
		case strings.HasPrefix(term, "order:"):
			prefix = ""
		default:
			for _, explicit := range []string{"id:", "md5:", "ordfav:", "ordfavgroup:", "ordpool:"} {
				if strings.HasPrefix(term, explicit) {
					return ""
				}
			}
		}
	}
	return prefix
}

type danbooruPostList []danbooruPost

func (p *danbooruPostList) UnmarshalJSON(data []byte) error {
	if len(data) != 0 && data[0] == '{' {
		var wrapped struct {
			Posts []danbooruPost `json:"posts"`
		}
		if err := json.Unmarshal(data, &wrapped); err != nil {
			return err
		}
		*p = wrapped.Posts
	} else if err := json.Unmarshal(data, (*[]danbooruPost)(p)); err != nil {
		return err
	}
	if *p == nil {
		return danbooruErrAPI
	}
	return nil
}

func (r *danbooruReader) posts(ctx context.Context, tags string) error {
	prefix := danbooruPagePrefix(tags)
	limit := 200
	if r.input.Limit > 0 {
		limit = min(limit, r.input.Limit-r.count)
	}
	q := url.Values{"tags": {tags}, "limit": {strconv.Itoa(limit)}}
	seen := make(map[int64]bool)
	var boundary int64
	for page := 1; !r.done(); page++ {
		if prefix == "" {
			q.Set("page", strconv.Itoa(page))
		} else if page > 1 {
			q.Set("page", prefix+strconv.FormatInt(boundary, 10))
		}
		var rows danbooruPostList
		if err := r.get(ctx, "tag", "/posts.json", q, &rows); err != nil {
			return err
		}
		if len(rows) > limit {
			return danbooruErrAPI
		}
		if prefix == "a" && page > 1 {
			slices.Reverse(rows)
		}
		previous, advanced := boundary, false
		for _, post := range rows {
			n, err := post.ID.Int64()
			if err != nil || n <= 0 || (page > 1 && ((prefix == "a" && n <= previous) || (prefix == "b" && n >= previous))) {
				return danbooruErrAPI
			}
			if boundary == 0 || (prefix == "a" && n > boundary) || (prefix == "b" && n < boundary) {
				boundary = n
			}
			if !seen[n] {
				seen[n], advanced = true, true
				if err := r.emit(ctx, post.item(r.input)); err != nil || r.done() {
					return err
				}
			}
		}
		if len(rows) < limit {
			return nil
		}
		if !advanced {
			return danbooruErrAPI
		}
	}
	return nil
}

func (r *danbooruReader) collection(ctx context.Context, target danbooruTarget) error {
	var collection struct {
		ID      json.Number   `json:"id"`
		Name    string        `json:"name"`
		PostIDs []json.Number `json:"post_ids"`
	}
	if err := r.get(ctx, target.kind, target.endpoint, nil, &collection); err != nil {
		return err
	}
	if (collection.ID != "" && danbooruID(collection.ID.String()) != target.id) || collection.PostIDs == nil {
		return danbooruErrAPI
	}
	// Match the LDOS browse path: use the authorized collection's explicit order,
	// and retrieve only IDs from that response in modest batches.
	for start := 0; start < len(collection.PostIDs) && !r.done(); {
		batch := 50
		if r.input.Limit > 0 {
			batch = min(batch, r.input.Limit-r.count)
		}
		subset := collection.PostIDs[start:min(start+batch, len(collection.PostIDs))]
		ids := make([]string, len(subset))
		for i, n := range subset {
			ids[i] = danbooruID(n.String())
			if ids[i] == "" {
				return danbooruErrAPI
			}
		}
		q := url.Values{"tags": {"id:" + strings.Join(ids, ",")}, "limit": {strconv.Itoa(len(ids))}}
		var rows danbooruPostList
		if err := r.get(ctx, target.kind, "/posts.json", q, &rows); err != nil {
			return err
		}
		posts := make(map[string]danbooruPost, len(rows))
		for _, post := range rows {
			id := danbooruID(post.ID.String())
			if !slices.Contains(ids, id) {
				return danbooruErrAPI
			}
			posts[id] = post
		}
		for i, id := range ids {
			post, found := posts[id]
			if !found {
				post.ID = json.Number(id)
			}
			item := post.item(r.input)
			if !found {
				item.Meta["download_unavailable_reason"] = "post_unavailable"
			}
			item.Meta["collection_id"], item.Meta["collection_name"] = target.id, collection.Name
			item.Meta["collection_position"] = start + i + 1
			if err := r.emit(ctx, item); err != nil || r.done() {
				return err
			}
		}
		start += len(ids)
	}
	return nil
}

type danbooruArtist struct {
	ID         json.Number `json:"id"`
	Name       string      `json:"name"`
	OtherNames []string    `json:"other_names"`
	Group      string      `json:"group_name"`
}

func danbooruName(name string) bool {
	return name != "" && strings.IndexFunc(name, func(c rune) bool {
		return unicode.IsSpace(c) || unicode.IsControl(c) || strings.ContainsRune(":/\\?#&=%@", c)
	}) < 0
}

func (r *danbooruReader) artists(ctx context.Context, target danbooruTarget) error {
	if target.kind == "artist" {
		var artist danbooruArtist
		if err := r.get(ctx, target.kind, target.endpoint, nil, &artist); err != nil {
			return err
		}
		if danbooruID(artist.ID.String()) != target.id {
			return danbooruErrAPI
		}
		if !danbooruName(artist.Name) {
			return danbooruErrAPI
		}
		return r.posts(ctx, artist.Name)
	}
	q := target.params
	page, _ := strconv.Atoi(q.Get("page"))
	const count = 20
	q.Set("limit", strconv.Itoa(count))
	seen := make(map[string]bool)
	for page = max(1, page); !r.done(); page++ {
		q.Set("page", strconv.Itoa(page))
		var artists []danbooruArtist
		if err := r.get(ctx, target.kind, target.endpoint, q, &artists); err != nil {
			return err
		}
		if artists == nil || len(artists) > count {
			return danbooruErrAPI
		}
		advanced := false
		for _, artist := range artists {
			id := danbooruID(artist.ID.String())
			if id == "" {
				return danbooruErrAPI
			}
			if !seen[id] {
				seen[id], advanced = true, true
				if err := r.artist(ctx, artist); err != nil || r.done() {
					return err
				}
			}
		}
		if len(artists) < count {
			return nil
		}
		if !advanced {
			return danbooruErrAPI
		}
	}
	return nil
}

func (r *danbooruReader) artist(ctx context.Context, artist danbooruArtist) error {
	id := danbooruID(artist.ID.String())
	if id == "" || !danbooruName(artist.Name) {
		return danbooruErrAPI
	}
	if r.input.Mode == "download" {
		return r.posts(ctx, artist.Name)
	}
	profile := danbooruRoot + "/artists/" + id
	display := strings.ReplaceAll(artist.Name, "_", " ")
	return r.emit(ctx, Item{ID: id, URL: profile, Kind: "account", Title: display, Author: display, AuthorID: id, AuthorURL: profile,
		Meta: map[string]any{"name": artist.Name, "other_names": artist.OtherNames, "group_name": artist.Group,
			"works_url": danbooruRoot + "/posts?" + url.Values{"tags": {artist.Name}}.Encode()}})
}
