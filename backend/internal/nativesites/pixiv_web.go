package nativesites

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// Detail and profile/all also appear in the pinned extractor. The remaining
// web response and query shapes are documented by the PixivNow web API reference
// and AgMonk/pixiv-utils (not an official public API).
func pixivWebJSON[T any](ctx context.Context, c *Client, path, ref string) (T, error) {
	var result struct {
		Error *bool `json:"error"`
		Body  *T    `json:"body"`
	}
	var zero T
	headers := http.Header{"Referer": {ref}, "Accept": {"application/json"}}
	if err := c.JSON(ctx, http.MethodGet, pixivWebRoot+"/ajax"+path, nil, headers, &result); err != nil {
		return zero, err
	}
	if result.Error != nil && *result.Error {
		return zero, NewStatusError(http.StatusForbidden)
	}
	if result.Error == nil || result.Body == nil {
		return zero, pixivErrResponse
	}
	return *result.Body, nil
}

type pixivWebWork struct {
	ID          string `json:"id"`
	IllustID    string `json:"illustId"`
	Title       string `json:"title"`
	IllustTitle string `json:"illustTitle"`
	UserID      string `json:"userId"`
	UserName    string `json:"userName"`
	Type        int    `json:"illustType"`
	Pages       int    `json:"pageCount"`
	Date        string `json:"createDate"`
	Masked      bool   `json:"isMasked"`
}

func (w pixivWebWork) id() string {
	if w.ID != "" {
		return w.ID
	}
	return w.IllustID
}

func (w pixivWebWork) item(tags []string) Item {
	kind := "illust"
	switch w.Type {
	case 1:
		kind = "manga"
	case 2:
		kind = "ugoira"
	}
	title := w.Title
	if title == "" {
		title = w.IllustTitle
	}
	return pixivWorkItem(w.id(), title, w.UserName, w.UserID, w.Date, tags, w.Pages, kind)
}

type pixivWebDetail struct {
	pixivWebWork
	Images pixivImageURLs `json:"urls"`
	Tags   struct {
		Tags []struct {
			Name string `json:"tag"`
		} `json:"tags"`
	} `json:"tags"`
}

type pixivWebBrief struct {
	pixivWebWork
	URL  string   `json:"url"`
	Tags []string `json:"tags"`
}

func (p *pixivReader) webItems(ctx context.Context, target pixivTarget) error {
	switch target.kind {
	case "work":
		_, err := p.webWork(ctx, target.id, "")
		return err
	case "artist":
		return p.webArtist(ctx, target.id)
	case "search":
		return p.webSearch(ctx, target.query.Get("word"))
	}
	return pixivErrTarget
}

func (p *pixivReader) webWork(ctx context.Context, artwork, artist string) (bool, error) {
	path := "/illust/" + artwork
	ref := pixivWebRoot + "/artworks/" + artwork
	work, err := pixivWebJSON[pixivWebDetail](ctx, p.web, path, ref)
	if err != nil {
		return false, err
	}
	if work.id() != artwork || (artist != "" && work.UserID != artist) {
		return false, pixivErrResponse
	}
	tags := make([]string, 0, len(work.Tags.Tags))
	for _, tag := range work.Tags.Tags {
		tags = append(tags, tag.Name)
	}
	item := work.item(tags)
	if work.Masked || pixivLimitURL(work.Images.Original) || pixivLimitURL(work.Images.Regular) {
		item.MediaCount = 0
		item.Restricted = true
		return p.emit(ctx, item)
	}
	if work.Type == 2 {
		p.markPixivUgoira(&item)
		return p.emit(ctx, item)
	}
	item.PreviewURL = pixivPreview(artwork, work.Images)
	if p.input.Mode == "download" {
		if work.Pages > 1 {
			pages, err := pixivWebJSON[[]struct {
				Images pixivImageURLs `json:"urls"`
			}](ctx, p.web, path+"/pages", ref)
			if err != nil {
				return false, err
			}
			if len(pages) != work.Pages {
				return false, pixivErrResponse
			}
			for i, page := range pages {
				if err := p.addPixivPage(ctx, &item, i+1, page.Images); err != nil {
					return false, err
				}
			}
		} else if err := p.addPixivPage(ctx, &item, 1, work.Images); err != nil {
			return false, err
		}
	}
	return p.emit(ctx, item)
}

// Empty web API maps can be serialized as [] (PHP encodes empty arrays thus).
type pixivWebMap[T any] map[string]T

func (m *pixivWebMap[T]) UnmarshalJSON(data []byte) error {
	if string(data) == "[]" {
		return nil
	}
	return json.Unmarshal(data, (*map[string]T)(m))
}

func (p *pixivReader) webArtist(ctx context.Context, artist string) error {
	path := "/user/" + artist + "/profile/"
	ref := pixivWebRoot + "/users/" + artist + "/artworks"
	profile, err := pixivWebJSON[struct {
		Illusts pixivWebMap[json.RawMessage] `json:"illusts"`
		Manga   pixivWebMap[json.RawMessage] `json:"manga"`
	}](ctx, p.web, path+"all", ref)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(profile.Illusts)+len(profile.Manga))
	for id := range profile.Illusts {
		if pixivID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	for id := range profile.Manga {
		if _, found := profile.Illusts[id]; !found && pixivID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	// The ID maps have no order. Match the web profile's newest-first pages.
	slices.SortFunc(ids, func(a, b string) int {
		if len(a) != len(b) {
			return cmp.Compare(len(b), len(a))
		}
		return cmp.Compare(b, a)
	})
	if p.input.Mode == "download" {
		for _, id := range ids {
			if stop, err := p.webWork(ctx, id, artist); stop || err != nil {
				return err
			}
		}
		return nil
	}
	for first := true; len(ids) != 0; first = false {
		n := min(48, len(ids))
		if p.input.Limit > 0 {
			n = min(n, p.input.Limit-len(p.seen))
		}
		batch := ids[:n]
		ids = ids[n:]
		params := url.Values{"ids[]": batch, "work_category": {"illustManga"}, "is_first_page": {"0"}}
		if first {
			params.Set("is_first_page", "1")
		}
		data, err := pixivWebJSON[struct {
			Works pixivWebMap[pixivWebBrief] `json:"works"`
		}](ctx, p.web, path+"illusts?"+params.Encode(), ref)
		if err != nil {
			return err
		}
		for _, id := range batch {
			work, ok := data.Works[id]
			if ok && work.id() == id && work.UserID == artist {
				if stop, err := p.webBrief(ctx, work); stop || err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (p *pixivReader) webSearch(ctx context.Context, word string) error {
	path := "/search/artworks/" + url.PathEscape(word)
	q := url.Values{"word": {word}, "order": {"date_d"}, "s_mode": {"s_tag"}}
	ref := pixivWebRoot + "/search.php?" + q.Encode()
	read := 0
	for page := 1; ; page++ {
		q.Set("p", strconv.Itoa(page))
		data, err := pixivWebJSON[struct {
			Results *struct {
				Data     []pixivWebBrief `json:"data"`
				Total    *int            `json:"total"`
				LastPage int             `json:"lastPage"`
			} `json:"illustManga"`
		}](ctx, p.web, path+"?"+q.Encode(), ref)
		if err != nil {
			return err
		}
		if data.Results == nil || (data.Results.LastPage <= 0 && data.Results.Total == nil) {
			return pixivErrResponse
		}
		for _, work := range data.Results.Data {
			if id := work.id(); !pixivID.MatchString(id) || p.seen[id] {
				continue
			}
			if p.input.Mode == "download" && !work.Masked && !pixivLimitURL(work.URL) {
				if stop, err := p.webWork(ctx, work.id(), ""); stop || err != nil {
					return err
				}
			} else if stop, err := p.webBrief(ctx, work); stop || err != nil {
				return err
			}
		}
		read += len(data.Results.Data)
		if len(data.Results.Data) == 0 ||
			(data.Results.LastPage > 0 && page >= data.Results.LastPage) ||
			(data.Results.LastPage == 0 && data.Results.Total != nil && read >= *data.Results.Total) {
			return nil
		}
	}
}

func (p *pixivReader) webBrief(ctx context.Context, work pixivWebBrief) (bool, error) {
	item := work.item(work.Tags)
	if work.Masked || pixivLimitURL(work.URL) {
		item.MediaCount = 0
		item.Restricted = true
	} else if work.Type == 2 {
		p.markPixivUgoira(&item)
	} else {
		item.PreviewURL = pixivPreview(work.id(), pixivImageURLs{Thumb: work.URL})
	}
	return p.emit(ctx, item)
}
