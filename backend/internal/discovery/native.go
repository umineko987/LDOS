package discovery

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"ldos/backend/internal/discoverydata"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/proxytransport"
	"ldos/backend/internal/redaction"
	"ldos/backend/internal/scheduler"
)

// NativeReader runs inside the selected transport attempt: a failed proxy never
// turns into an independent HTTP client using the machine's default route.
type NativeReader struct {
	CacheFile string
	Walk      func(context.Context, *nativesites.Client, nativesites.Input, func(nativesites.Item) error) error
}

func NewNativeReader(cacheFile string) *NativeReader {
	return &NativeReader{cacheFile, nativesites.Walk}
}

func (a *GalleryAdapter) Discover(ctx context.Context, r Request) (map[string]any, error) {
	spec, err := discoverydata.SearchSite(r.Site)
	if err != nil || nativesites.SiteForURL(r.URL) != spec.Site {
		return nil, &Error{Code: "unsupported_url", Message: "不支持该站点或发现地址"}
	}
	r.Site = spec.Site
	n := a.Transport.Native
	in := nativesites.Input{Site: r.Site, URL: r.URL, Limit: r.Limit, Mode: "browse", CacheFile: n.CacheFile, ConfigFile: r.ConfigFile, CookiesFile: r.CookiesFile, CredentialsRef: r.CredentialsRef}
	if r.Keyword != nil {
		in.Keyword = *r.Keyword
	}
	if err := nativesites.Options(&in, r.ExtraArgs); err != nil {
		return nil, &Error{Code: "unsupported_native_option", Message: err.Error()}
	}
	mode := r.ProxyMode
	if mode == "" {
		mode = r.Policy.ProxyMode
	}
	if r.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, duration(r.TimeoutSeconds))
		defer cancel()
	}
	out, err := a.Transport.Execute(ctx, ExecuteOptions{URL: r.URL, Mode: mode, Prefix: "discover", Policy: r.Policy, Secure: true, AcquireErrorFatal: mode == "required", NodeTags: r.Policy.NodeTags,
		Operation: func(ctx context.Context, attempt Attempt) (any, error) {
			validate := func(ctx context.Context, raw string) error {
				if attempt.Lease != nil {
					_, err := a.Transport.Validator.ValidateProxy(ctx, raw, attempt.Endpoint())
					return err
				}
				_, err := a.Transport.Validator.ValidateDirect(ctx, raw)
				return err
			}
			c, closeClient, err := nativesites.NewClient(ctx, in, attempt.Endpoint(), duration(r.Policy.HTTPTimeout), validate)
			if err != nil {
				return nil, err
			}
			defer closeClient()
			rows, authors := []map[string]any{}, []map[string]any{}
			seenAuthors := map[string]bool{}
			err = n.Walk(ctx, c, in, func(item nativesites.Item) error {
				row, author := nativeRow(r.Site, item, r.timeline)
				rows = append(rows, row)
				if author != nil && !seenAuthors[item.AuthorURL] {
					seenAuthors[item.AuthorURL] = true
					authors = append(authors, author)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			return map[string]any{"candidates": rows, "authors": authors, "candidate_count": len(rows), "author_count": len(authors)}, nil
		}, Classify: nativeFailure})
	if err != nil {
		var ex *Exhausted
		if !errors.As(err, &ex) {
			return nil, err
		}
		f := ex.Failure
		if f.ErrorClass == "authentication" {
			a.Transport.NotifyAuthFailure(ctx, r.Site, r.CookiesFile, f.Message)
		}
		return nil, &Error{Code: f.ErrorClass, Message: f.Message, Details: map[string]any{"attempts": ex.AttemptCount, "proxy": ex.Proxy}}
	}
	res := out.Value.(map[string]any)
	res["site"], res["search_url"], res["attempts"], res["proxy"] = r.Site, r.URL, out.Attempts, out.Proxy
	res["keyword"] = nil
	if r.Keyword != nil {
		res["keyword"] = *r.Keyword
	}
	return res, nil
}
func nativeFailure(err error, attempt Attempt) *Failure {
	message := redaction.Text(err.Error(), 500, leaseSecrets(attempt.Lease)...)
	code := 1
	var status *nativesites.StatusError
	if errors.As(err, &status) && (status.Status == http.StatusUnauthorized || status.Status == http.StatusForbidden) {
		code = 16
	}
	d := scheduler.Classify(&code, message, false, false)
	var ne net.Error
	if errors.Is(err, proxytransport.ErrProxyConnect) {
		d.ErrorClass = "proxy_failure"
		d.ProxyFault = attempt.Lease != nil
		d.Retryable = true
	} else if errors.As(err, &ne) && ne.Timeout() {
		d.ErrorClass = "network_timeout"
		d.Retryable = true
	}
	if d.ErrorClass == "gallery_error" {
		d.ErrorClass = "discovery_failed"
	}
	return &Failure{ErrorClass: d.ErrorClass, Message: message, Retryable: d.Retryable, ProxyFault: d.ProxyFault}
}
func nativeRow(site string, item nativesites.Item, timeline bool) (map[string]any, map[string]any) {
	meta := item.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	if item.Date != "" {
		meta["date"] = item.Date
	}
	if len(item.Tags) > 0 {
		meta["tags"] = item.Tags
	}
	var author map[string]any
	if item.AuthorURL != "" {
		author = map[string]any{"site": site, "name": item.Author, "display_name": item.Author, "id": item.AuthorID, "url": item.AuthorURL, "works_url": item.AuthorURL}
	}
	kind := item.Kind
	if kind == "work" && (site == "danbooru" || site == "pawchive") {
		kind = "post"
	}
	row := map[string]any{"id": item.ID, "site": site, "kind": kind, "title": item.Title, "author": author, "url": item.URL, "download_url": item.URL, "thumbnail_url": item.PreviewURL, "media_count": item.MediaCount, "metadata": meta}
	if timeline {
		row["author"] = item.Author
	}
	if site == "pixiv" && item.Kind == "work" && meta["type"] != "ugoira" && len(item.Media) == 0 && item.MediaCount > 0 {
		row["native_page_count"] = item.MediaCount // profile summaries need not fetch the individual pages
	}
	if item.Kind == "work" && (item.Restricted || len(item.Media) > 0 || site == "danbooru" || site == "twitter" || site == "pawchive" || meta["type"] == "ugoira") {
		pages := []int{}
		for _, m := range item.Media {
			switch strings.ToLower(strings.TrimPrefix(m.Extension, ".")) {
			case "jpg", "jpeg", "png", "webp":
				if m.URL != "" {
					pages = append(pages, m.Page)
				}
			}
		}
		row["native_image_pages"] = pages
		row["downloadable"] = len(pages) > 0
		if len(pages) == 0 {
			row["download_unavailable_reason"] = "no_collectible_images"
		}
	}
	return row, author
}
