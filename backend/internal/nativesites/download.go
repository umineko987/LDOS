package nativesites

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"
)

// ErrNoCollectibleImages means enumeration and media requests succeeded but no
// selected attachment was a collectible still image.
var ErrNoCollectibleImages = errors.New("no collectible images")

// ErrInvalidMediaResponse marks a failed transfer, not an unsupported attachment.
var ErrInvalidMediaResponse = errors.New("invalid image response")

// Download publishes each selected still image together with its provenance.
// onFile receives the absolute image path once per source position in this run,
// including complete pairs reused on retry. The count includes a published file
// even if its callback fails. Earlier files remain published on error.
func Download(ctx context.Context, c *Client, in Input, root string, onFile func(string) error) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if _, ok := siteDomains[in.Site]; !ok {
		return 0, errors.New("unsupported native collection site")
	}
	if root == "" {
		return 0, errors.New("missing native download directory")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	dir, err := openDownloadRoot(root)
	if err != nil {
		return 0, fmt.Errorf("open native download directory: %w", err)
	}
	defer dir.Close()
	in.Mode = "download"
	var count int
	seen := make(map[string]bool)
	yield := func(item Item) error {
		for _, media := range item.Media {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(in.Pages) != 0 && !slices.Contains(in.Pages, media.Page) {
				continue
			}
			declaration := strings.TrimPrefix(strings.ToLower(media.Extension), ".")
			if media.URL == "" || media.Quality == "thumbnail" || media.Quality == "preview" {
				continue
			}
			// Opaque download endpoints may not advertise an image extension.
			// Actual response bytes are always checked before publication.
			switch declaration {
			case "", "bin", "php", "jpg", "jpeg", "png", "webp":
			default:
				continue
			}
			if item.PreviewURL == media.URL && media.Quality == "original" {
				continue
			}
			workID := item.ID
			if in.Site == "exhentai" && item.Kind == "page" {
				workID, _ = item.Meta["gallery_id"].(string)
			}
			if workID == "" || media.Page < 1 {
				return errors.New("invalid native image identity")
			}
			// Use an injective escape, including for IDs with literal colons or slashes.
			work := "work-" + url.QueryEscape(workID)
			page := fmt.Sprintf("page-%06d", media.Page)
			rel := filepath.Join(in.Site, work, page)
			if seen[rel] {
				continue
			}
			stem := page
			if in.Filename != "" {
				match := danImportName.FindStringSubmatch(in.Filename)
				if in.Site != "danbooru" || match == nil || match[1] != workID || media.Page != 1 {
					return errors.New("invalid native Danbooru import filename")
				}
				stem = strings.TrimSuffix(in.Filename, ".{extension}")
			}
			meta := downloadProvenance{
				Site: in.Site, WorkID: workID, Page: media.Page,
				SourceURL: downloadSourceURL(in.Site, workID, item), Quality: media.Quality,
				Author: item.Author, Title: item.Title, Tags: item.Tags, Date: item.Date,
				Artists:           metaStrings(item.Meta, "artists"),
				Characters:        metaStrings(item.Meta, "characters"),
				Copyrights:        metaStrings(item.Meta, "copyrights"),
				MetaTags:          metaStrings(item.Meta, "meta_tags"),
				Rating:            metaString(item.Meta, "rating"),
				Score:             metaIntPtr(item.Meta, "score"),
				UpstreamSourceURL: downloadUpstreamSourceURL(metaString(item.Meta, "source_url")),
			}
			name, err := downloadPosition(ctx, c, dir, in.Site, work, page, stem, media, declaration, meta, in.MediaIdleTimeout)
			if err != nil {
				return fmt.Errorf("download %s image %d: %w", in.Site, media.Page, err)
			}
			if name == "" {
				continue
			}
			seen[rel] = true
			count++
			if onFile != nil {
				if err := onFile(filepath.Join(root, rel, name)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if item, direct := downloadTwitterDirect(in); direct {
		err = yield(item)
	} else {
		err = Walk(ctx, c, in, yield)
	}
	if err != nil {
		return count, err
	}
	if err := ctx.Err(); err != nil {
		return count, err
	}
	if count == 0 {
		return 0, ErrNoCollectibleImages
	}
	return count, nil
}

// Some existing X crawl units point at a CDN attachment, not a status. Accept
// only the public photo path, and generate its original-size request ourselves.
func downloadTwitterDirect(in Input) (Item, bool) {
	if in.Site != "twitter" {
		return Item{}, false
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.User != nil || u.Port() != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return Item{}, false
	}
	host := strings.ToLower(u.Hostname())
	if host != "pbs.twimg.com" && host != "video.twimg.com" {
		return Item{}, false
	}
	u.Scheme, u.Host = "https", host
	source, ext := twitterImage(u.String(), "orig")
	if source == "" || !strings.HasPrefix(u.Path, "/media/") {
		return Item{}, true
	}
	photo, _ := url.Parse(source)
	id := strings.TrimPrefix(photo.Path, "/media/")
	if id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" {
		return Item{}, true
	}
	photo.RawQuery = ""
	return Item{ID: "media:" + id, URL: photo.String(), Media: []Media{{URL: source, Extension: ext, Quality: "original", Page: 1}}}, true
}

func downloadSourceURL(site, workID string, item Item) string {
	u, err := url.Parse(item.URL)
	if err != nil || !allowedTarget(site, u) {
		return ""
	}
	if site == "exhentai" {
		// The canonical gallery token is part of the stable, reopenable work
		// address. Never use the signed image URL or /s/ token as a substitute.
		rawGallery, _ := item.Meta["gallery_url"].(string)
		gallery, err := url.Parse(rawGallery)
		if err != nil || !allowedTarget(site, gallery) || gallery.Host != u.Host || exhentaiHost(gallery.Host) == "" {
			return ""
		}
		canonical := exhentaiGalleryURL(gallery)
		if canonical == nil || !strings.HasPrefix(canonical.Path, "/g/"+workID+"/") {
			return ""
		}
		return canonical.String()
	}
	u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
	return u.String()
}

func downloadUpstreamSourceURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for key := range q {
		lower := strings.ToLower(key)
		if danbooruSecretParameter(lower) || lower == "token" || lower == "auth_token" || lower == "sig" || lower == "signature" {
			return ""
		}
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

func metaStrings(meta map[string]any, key string) []string {
	if meta == nil {
		return nil
	}
	switch raw := meta[key].(type) {
	case []string:
		var out []string
		for _, v := range raw {
			if s := strings.TrimSpace(v); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		var out []string
		for _, v := range raw {
			if s, ok := v.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	default:
		return nil
	}
}

func metaString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	s, _ := meta[key].(string)
	return strings.TrimSpace(s)
}

func metaIntPtr(meta map[string]any, key string) *int {
	if meta == nil {
		return nil
	}
	raw, ok := meta[key]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case int:
		n := v
		return &n
	case *int:
		if v == nil {
			return nil
		}
		n := *v
		return &n
	case int64:
		n := int(v)
		return &n
	case float64:
		n := int(v)
		return &n
	case json.Number:
		if parsed, err := v.Int64(); err == nil {
			n := int(parsed)
			return &n
		}
	}
	return nil
}

func downloadMedia(ctx context.Context, c *Client, site string, m Media, declaration string, idle time.Duration) (*http.Response, *bufio.Reader, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.URL, nil)
	if err != nil || !allowedTarget(site, req.URL) {
		return nil, nil, "", errors.New("invalid native media URL")
	}
	req.Header = m.Headers.Clone()
	var cancel context.CancelCauseFunc
	if site == "exhentai" && idle > 0 {
		ctx, cancel = context.WithCancelCause(ctx)
		req = req.WithContext(ctx)
	}
	resp, err := c.Do(req)
	if err != nil {
		if cancel != nil {
			cancel(nil)
		}
		return nil, nil, "", fmt.Errorf("request media: %w", err)
	}
	if cancel != nil {
		resp.Body = &mediaIdleBody{ReadCloser: resp.Body, ctx: ctx, cancel: cancel, idle: idle}
	}
	reader, ext, err := sniffDownloadMedia(resp, site, req.URL, m.Quality, declaration)
	if ext == "" {
		resp.Body.Close()
		return nil, nil, "", err
	}
	return resp, reader, ext, nil
}

func sniffDownloadMedia(resp *http.Response, site string, target *url.URL, quality, declaration string) (*bufio.Reader, string, error) {
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusResetContent {
		return nil, "", fmt.Errorf("%w: empty body", ErrInvalidMediaResponse)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", NewStatusError(resp.StatusCode)
	}
	if resp.Request != nil {
		target = resp.Request.URL
	}
	if site == "exhentai" && exhentaiLimitImage(target) {
		return nil, "", exhentaiErrImageLimit
	}
	loginPath := strings.TrimSuffix(target.Path, "/")
	if target.Hostname() == "forums.e-hentai.org" || strings.HasPrefix(loginPath, "/accounts/login") || loginPath == "/login" ||
		loginPath == "/i/flow/login" || (site == "danbooru" && loginPath == "/session/new") {
		return nil, "", NewStatusError(http.StatusUnauthorized)
	}
	reader := bufio.NewReader(resp.Body)
	prefix, err := reader.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, "", fmt.Errorf("read media: %w", err)
	}
	if err == io.EOF && resp.ContentLength > int64(len(prefix)) {
		return nil, "", io.ErrUnexpectedEOF
	}
	if len(prefix) == 0 {
		return nil, "", fmt.Errorf("%w: empty body", ErrInvalidMediaResponse)
	}
	detected := http.DetectContentType(prefix)
	contentType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	contentType = strings.TrimSpace(contentType)
	html := detected == "text/html; charset=utf-8" || strings.EqualFold(contentType, "text/html") ||
		strings.EqualFold(contentType, "application/xhtml+xml")
	if html || detected == "text/plain; charset=utf-8" {
		if site == "exhentai" {
			doc, err := xhtml.Parse(bytes.NewReader(prefix))
			if err != nil {
				return nil, "", err
			}
			if err := exhentaiPageError(doc); err != nil {
				return nil, "", err
			}
			if quality == "original" && strings.Contains(exhentaiTextLower(doc), " requires gp") {
				return nil, "", exhentaiErrGP
			}
		}
		// Some gateways retain the image Content-Type and return a fragment
		// or a BOM-prefixed page not recognized by DetectContentType.
		if html || bytes.HasPrefix(bytes.TrimSpace(bytes.TrimPrefix(prefix, []byte("\xef\xbb\xbf"))), []byte("<")) {
			return nil, "", fmt.Errorf("%w: HTML instead of image", ErrInvalidMediaResponse)
		}
	}
	if downloadThumbnail(site, target, quality) {
		return nil, "", nil
	}
	switch detected {
	case "image/jpeg":
		if declaration == "jpeg" {
			return reader, "jpeg", nil
		}
		return reader, "jpg", nil
	case "image/png":
		return reader, "png", nil
	case "image/webp":
		return reader, "webp", nil
	}
	return nil, "", nil
}

func downloadThumbnail(site string, u *url.URL, quality string) bool {
	switch site {
	case "danbooru":
		if quality == "display" {
			return DanbooruDisplayURL("jpg", u.String()) == ""
		}
		return danbooruMediaURL(u.String(), true) == nil
	case "pixiv":
		if quality == "original" {
			return !pixivOriginalPath.MatchString(u.Path)
		}
		return !pixivDisplayPath.MatchString(u.Path)
	case "twitter":
		return u.Hostname() != "pbs.twimg.com" || !strings.HasPrefix(u.Path, "/media/") || u.Query().Get("name") != "orig"
	case "exhentai":
		return strings.HasPrefix(u.Path, "/t/") && (hostIn(u.Hostname(), "ehgt.org") || u.Hostname() == "s.exhentai.org")
	case "pawchive":
		return strings.HasPrefix(strings.ToLower(u.Hostname()), "img.") || strings.HasPrefix(path.Clean(u.Path), "/thumbnail/")
	}
	return false
}
