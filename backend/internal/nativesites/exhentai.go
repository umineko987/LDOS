package nativesites

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
)

const (
	exhentaiPublic  = "e-hentai.org"
	exhentaiPrivate = "exhentai.org"
	exhentaiHTMLMax = 8 << 20
)

var (
	exhentaiGalleryPath   = regexp.MustCompile(`(?i)^/g/([0-9]+)/([0-9a-f]{10})/?$`)
	exhentaiPagePath      = regexp.MustCompile(`(?i)^/s/([0-9a-f]{10})/([0-9]+)-([1-9][0-9]*)/?$`)
	exhentaiOriginalSize  = regexp.MustCompile(`;xres=org(?:[;/]|$)`)
	exhentaiErrLogin      = errors.New("AuthorizationError: EH requires valid site cookies or permission to view this gallery")
	exhentaiErrCapacity   = errors.New("EH gallery capacity or bandwidth limit exceeded")
	exhentaiErrImageLimit = errors.New("EH image limit exceeded")
	exhentaiErrGP         = errors.New("EH original download requires GP")
)

// ExhentaiItems browses search results as galleries and a gallery index as
// pages. Download mode resolves only the requested original page numbers.
func ExhentaiItems(ctx context.Context, c *Client, in Input, yield func(Item) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target := &url.URL{Scheme: "https", Host: exhentaiPublic, Path: "/"}
	if strings.TrimSpace(in.URL) != "" {
		u, err := url.Parse(strings.TrimSpace(in.URL))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Port() != "" || exhentaiHost(u.Host) == "" {
			return errors.New("invalid EH source URL")
		}
		u.Scheme, u.Host, u.Fragment, u.RawPath = "https", exhentaiHost(u.Host), "", ""
		target = u
	}
	if g := exhentaiGalleryURL(target); g != nil {
		return exhentaiGallery(ctx, c, in, g, target.Query(), yield)
	}
	if m := exhentaiPagePath.FindStringSubmatch(target.Path); m != nil {
		gid := exhentaiID(m[2])
		n, err := strconv.Atoi(m[3])
		if err != nil || (len(in.Pages) > 0 && (len(in.Pages) != 1 || in.Pages[0] != n)) {
			return errors.New("EH image URL does not match the selected page")
		}
		target.Path = "/s/" + strings.ToLower(m[1]) + "/" + gid + "-" + m[3]
		target.RawQuery = ""
		return exhentaiImage(ctx, c, in, target, exhentaiPageItem(Item{ID: gid}, target, n, exhentaiTile{}), yield)
	}
	if target.Path != "" && target.Path != "/" {
		return errors.New("unsupported EH source URL: expected a search, gallery, or image page")
	}
	if len(in.Pages) > 0 {
		return errors.New("EH page selection requires a gallery or image URL")
	}
	target.Path = "/"
	if q := target.Query(); !q.Has("f_search") && strings.TrimSpace(in.Keyword) != "" {
		q.Set("f_search", strings.TrimSpace(in.Keyword))
		target.RawQuery = q.Encode()
	}
	return exhentaiSearch(ctx, c, in, target, yield)
}

func exhentaiHost(host string) string {
	switch strings.ToLower(host) {
	case exhentaiPublic, "g.e-hentai.org":
		return exhentaiPublic
	case exhentaiPrivate:
		return exhentaiPrivate
	}
	return ""
}

func exhentaiID(raw string) string {
	if s := strings.TrimLeft(raw, "0"); s != "" {
		return s
	}
	return "0"
}

func exhentaiGalleryURL(u *url.URL) *url.URL {
	if m := exhentaiGalleryPath.FindStringSubmatch(u.Path); m != nil {
		return &url.URL{Scheme: "https", Host: exhentaiHost(u.Host), Path: "/g/" + exhentaiID(m[1]) + "/" + strings.ToLower(m[2]) + "/"}
	}
	return nil
}

func exhentaiLink(base *url.URL, raw string) *url.URL {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	u, err := base.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil
	}
	u.Fragment = ""
	return u
}

func exhentaiSiteLink(base *url.URL, raw string) *url.URL {
	u := exhentaiLink(base, raw)
	if u == nil || exhentaiHost(u.Host) != base.Host {
		return nil
	}
	u.Host, u.Scheme = base.Host, "https"
	return u
}

func exhentaiRead(body io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(body, exhentaiHTMLMax+1))
	if err != nil {
		return "", err
	}
	if len(data) > exhentaiHTMLMax {
		return "", errors.New("EH HTML response is too large")
	}
	return string(data), nil
}

func exhentaiDocument(ctx context.Context, c *Client, target *url.URL, referer string) (string, *xhtml.Node, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", nil, err
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", nil, exhentaiErrLogin
	case 509:
		return "", nil, exhentaiErrCapacity
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return "", nil, NewStatusError(resp.StatusCode)
	}
	if resp.Request != nil {
		final := resp.Request.URL
		if strings.EqualFold(final.Hostname(), "forums.e-hentai.org") {
			return "", nil, exhentaiErrLogin
		}
		if exhentaiHost(final.Host) != target.Host || final.Path != target.Path {
			return "", nil, errors.New("EH redirected away from the requested source")
		}
	}
	body, err := exhentaiRead(resp.Body)
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode == http.StatusOK && target.Host == exhentaiPrivate && strings.TrimSpace(body) == "" {
		return "", nil, exhentaiErrLogin
	}
	doc, err := xhtml.Parse(strings.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		if err := exhentaiPageError(doc); err != nil {
			return "", nil, err
		}
		return "", nil, NewStatusError(resp.StatusCode)
	}
	return body, doc, nil
}

func exhentaiSearch(ctx context.Context, c *Client, in Input, root *url.URL, yield func(Item) error) error {
	seen := map[string]bool{}
	visited := map[string]bool{}
	for target := root; target != nil; {
		key := target.String()
		if visited[key] {
			return errors.New("EH search pagination repeated")
		}
		visited[key] = true
		body, doc, err := exhentaiDocument(ctx, c, target, "")
		if err != nil {
			return err
		}
		items := exhentaiSearchResults(target, doc)
		if len(items) == 0 {
			if strings.Contains(exhentaiTextLower(doc), "no hits found") {
				return nil
			}
			if err := exhentaiPageError(doc); err != nil {
				return err
			}
			return errors.New("EH search response has no recognized gallery results")
		}
		before := len(seen)
		for _, item := range items {
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			if err := ctx.Err(); err != nil {
				return err
			}
			if in.Mode == "download" {
				g, _ := url.Parse(item.URL)
				selection := in
				selection.Limit = 0 // the search limit counts galleries, not their pages
				if err := exhentaiGallery(ctx, c, selection, g, url.Values{}, yield); err != nil {
					return err
				}
			} else if err := yield(item); err != nil {
				return err
			}
			if in.Limit > 0 && len(seen) >= in.Limit {
				return nil
			}
		}
		if len(seen) == before {
			return errors.New("EH search pagination did not advance")
		}
		target, err = exhentaiSearchNext(target, body, doc)
		if err != nil {
			return err
		}
	}
	return nil
}

func exhentaiGallery(ctx context.Context, c *Client, in Input, gallery *url.URL, q url.Values, yield func(Item) error) error {
	gid := strings.Split(gallery.Path, "/")[2]
	selected := slices.Clone(in.Pages)
	slices.Sort(selected)
	for i, n := range selected {
		if n < 1 || (i > 0 && selected[i-1] == n) {
			return errors.New("EH page selection must contain distinct positive page numbers")
		}
	}
	q.Del("p")
	var meta Item
	var total, count, emitted int
	entries := map[int]exhentaiTile{}
	for index := 0; ; index++ {
		target := *gallery
		if index > 0 {
			q.Set("p", strconv.Itoa(index))
		}
		target.RawQuery = q.Encode()
		body, doc, err := exhentaiDocument(ctx, c, &target, "")
		if err != nil {
			return err
		}
		if index == 0 {
			meta = exhentaiGalleryMetadata(gallery, gid, body, doc)
			total = meta.MediaCount
			if meta.Title == "" || total == 0 {
				if err := exhentaiPageError(doc); err != nil {
					return err
				}
				return errors.New("EH gallery index lacks the title or page count")
			}
			count = total
			if len(selected) > 0 {
				if last := selected[len(selected)-1]; last > total {
					return fmt.Errorf("EH page %d exceeds gallery length %d", last, total)
				}
				count = len(selected)
			}
			if in.Limit > 0 {
				count = min(count, in.Limit)
			}
		}
		before := len(entries)
		exhentaiIndexEntries(gallery, gid, total, doc, entries)
		if len(entries) == before {
			if err := exhentaiPageError(doc); err != nil {
				return err
			}
			return fmt.Errorf("EH gallery index ended before all requested pages were found (%d of %d)", emitted, count)
		}
		for emitted < count {
			n := emitted + 1
			if len(selected) > 0 {
				n = selected[emitted]
			}
			tile, ok := entries[n]
			if !ok {
				break
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			item := exhentaiPageItem(meta, tile.url, n, tile)
			if in.Mode == "download" {
				err = exhentaiImage(ctx, c, in, tile.url, item, yield)
			} else {
				err = yield(item)
			}
			if err != nil {
				return err
			}
			emitted++
		}
		if emitted == count {
			return nil
		}
	}
}

func exhentaiPageItem(g Item, page *url.URL, n int, tile exhentaiTile) Item {
	item := Item{
		ID: g.ID + ":" + strconv.Itoa(n), URL: page.String(), Kind: "page", Title: fmt.Sprintf("P%d", n),
		Author: g.Author, AuthorID: g.AuthorID, AuthorURL: g.AuthorURL, Date: g.Date, Tags: g.Tags,
		PreviewURL: tile.thumbnail, MediaCount: 1,
		Meta: map[string]any{"page": n, "gallery_id": g.ID},
	}
	if g.Title != "" {
		item.Title = fmt.Sprintf("%s · P%d", g.Title, n)
	}
	if g.URL != "" {
		item.Meta["gallery_url"], item.Meta["gallery_total"] = g.URL, g.MediaCount
	}
	if tile.sprite != nil {
		item.Meta["thumbnail_sprite"] = tile.sprite
	}
	return item
}

func exhentaiImage(ctx context.Context, c *Client, in Input, page *url.URL, item Item, yield func(Item) error) error {
	referer, _ := item.Meta["gallery_url"].(string)
	_, doc, err := exhentaiDocument(ctx, c, page, referer)
	if err != nil {
		return err
	}
	display, original := exhentaiImageLinks(page, doc)
	if display == nil {
		if err := exhentaiPageError(doc); err != nil {
			return err
		}
		return errors.New("EH image page lacks the full display image")
	}
	if exhentaiLimitImage(display) {
		return exhentaiErrImageLimit
	}
	if display.String() == item.PreviewURL || (strings.HasPrefix(display.Path, "/t/") && (hostIn(strings.ToLower(display.Hostname()), "ehgt.org") || strings.EqualFold(display.Hostname(), "s.exhentai.org"))) {
		return errors.New("EH image page returned a thumbnail instead of the full image")
	}
	if referer == "" {
		if gallery := exhentaiImageGallery(page, item.Meta["gallery_id"].(string), doc); gallery != nil {
			item.Meta["gallery_url"] = gallery.String()
		}
	}
	if in.Mode != "download" {
		item.PreviewURL = display.String()
		return yield(item)
	}
	m := Media{
		URL: display.String(), Page: item.Meta["page"].(int), Extension: exhentaiExt(display.Path), Quality: "display",
		Headers: http.Header{"Referer": {page.String()}},
	}
	// The display route can itself serve the original. Record its actual
	// quality without changing the user's fullimg or GP policy.
	if exhentaiOriginalSize.MatchString(display.EscapedPath()) {
		m.Quality = "original"
	}
	if original != nil && in.EHImageMode != "resample" {
		switch m.Extension {
		case "", "jpg", "jpeg", "png", "gif", "webp", "avif", "bmp", "tiff", "tif", "jxl":
			resolved, ext, err := exhentaiOriginal(ctx, c, page, original)
			if err == nil {
				m.URL, m.Extension, m.Quality = resolved, ext, "original"
			} else if !errors.Is(err, exhentaiErrGP) || in.EHGPPolicy != "resized" {
				return err
			}
		}
	}
	item.Media = []Media{m}
	return yield(item)
}

func exhentaiLimitImage(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	return (exhentaiHost(host) != "" && u.Path == "/img/509.gif") ||
		((host == "ehgt.org" || strings.HasSuffix(host, ".ehgt.org")) && u.Path == "/g/509.gif")
}

func exhentaiExt(name string) string {
	name, _, _ = strings.Cut(path.Base(name), ";xres=")
	return strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
}

func exhentaiOriginal(ctx context.Context, c *Client, page, original *url.URL) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, original.String(), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Referer", page.String())
	// The GET route can return a GP page instead of a redirect. Inspect a
	// small range without reading the original image body. Reapply only the
	// Range header after the shared client strips cross-host headers.
	const probeRange = "bytes=0-511"
	req.Header.Set("Range", probeRange)
	probe := *c
	client := *c.HTTP
	if checkRedirect := client.CheckRedirect; checkRedirect != nil {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if err := checkRedirect(req, via); err != nil {
				return err
			}
			req.Header.Set("Range", probeRange)
			return nil
		}
	}
	probe.HTTP = &client
	resp, err := probe.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", "", exhentaiErrLogin
	case 509:
		return "", "", exhentaiErrImageLimit
	case http.StatusOK, http.StatusPartialContent:
	default:
		return "", "", NewStatusError(resp.StatusCode)
	}
	final := original
	if resp.Request != nil {
		final = resp.Request.URL
	}
	if exhentaiLimitImage(final) {
		return "", "", exhentaiErrImageLimit
	}
	if strings.EqualFold(final.Hostname(), "forums.e-hentai.org") {
		return "", "", exhentaiErrLogin
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/html" || mediaType == "text/plain" || mediaType == "application/xhtml+xml" || mediaType == "" {
		text, err := exhentaiRead(resp.Body)
		if err != nil {
			return "", "", err
		}
		doc, err := xhtml.Parse(strings.NewReader(text))
		if err != nil {
			return "", "", err
		}
		if err := exhentaiPageError(doc); err != nil {
			return "", "", err
		}
		if exhentaiHost(final.Host) == page.Host && final.Path == original.Path && strings.Contains(exhentaiTextLower(doc), " requires gp") {
			return "", "", exhentaiErrGP
		}
		return "", "", fmt.Errorf("%w: EH original link did not return an image", ErrInvalidMediaResponse)
	}
	if !strings.HasPrefix(mediaType, "image/") && mediaType != "application/octet-stream" {
		return "", "", errors.New("EH original link returned an unexpected media type")
	}
	_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	ext := exhentaiExt(params["filename"])
	if ext == "" {
		ext = exhentaiExt(final.Path)
		if ext == "" || ext == "php" {
			ext = strings.TrimPrefix(mediaType, "image/")
			if ext == "jpeg" {
				ext = "jpg"
			}
			if mediaType == "application/octet-stream" {
				return "", "", errors.New("EH original image has no recognizable file extension")
			}
		}
	}
	return final.String(), ext, nil
}
