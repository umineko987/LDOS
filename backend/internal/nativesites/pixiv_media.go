package nativesites

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const pixivCDN = "https://i.pximg.net"

var (
	pixivOriginalPath = regexp.MustCompile(`^/img-original(/img/[0-9]{4}(?:/[0-9]{2}){5}/([1-9][0-9]*)_p([0-9]+))[.](jpg|jpeg|png|gif|webp)$`)
	pixivDisplayPath  = regexp.MustCompile(`^/(?:c/600x1200[A-Za-z0-9_-]*/)?img-master/img/[0-9]{4}(?:/[0-9]{2}){5}/([1-9][0-9]*)_p([0-9]+)_master1200[.](jpg|jpeg|png|webp)$`)
	pixivPreviewPath  = regexp.MustCompile(`^/(?:c/[A-Za-z0-9_-]+/)?(?:img-master|custom-thumb)/img/[0-9]{4}(?:/[0-9]{2}){5}/([1-9][0-9]*)_p0_(?:master|square|custom)[0-9]+[.](?:jpg|jpeg|png|webp)$`)
)

type pixivImageURLs struct {
	Original string `json:"original"`
	Regular  string `json:"regular"`
	Large    string `json:"large"`
	Medium   string `json:"medium"`
	Small    string `json:"small"`
	Square   string `json:"square_medium"`
	Thumb    string `json:"thumb"`
}

func pixivCDNPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "i.pximg.net" || u.User != nil || u.RawPath != "" {
		return ""
	}
	return u.Path
}

func pixivLimitURL(raw string) bool {
	return strings.HasPrefix(raw, "https://s.pximg.net/common/images/limit_")
}

func pixivPreview(id string, images pixivImageURLs) string {
	for _, raw := range []string{images.Regular, images.Large, images.Medium, images.Small, images.Square, images.Thumb} {
		path := pixivCDNPath(raw)
		if match := pixivPreviewPath.FindStringSubmatch(path); match != nil && match[1] == id {
			return pixivCDN + path
		}
	}
	if match := pixivOriginalPath.FindStringSubmatch(pixivCDNPath(images.Original)); match != nil && match[2] == id && match[3] == "0" {
		return pixivCDN + "/img-master" + match[1] + "_master1200.jpg"
	}
	return ""
}

func (p *pixivReader) markPixivUgoira(item *Item) {
	item.MediaCount = 1
	if p.input.Mode == "download" && p.wantsPage(1) {
		// An ugoira is an archive, not a still image. Report a skip without
		// requesting its metadata/archive or substituting an animation thumbnail.
		item.Media = append(item.Media, Media{Page: 1, Extension: "zip", Quality: "original"})
	}
}

func (p *pixivReader) addPixivPage(ctx context.Context, item *Item, page int, images pixivImageURLs) error {
	if !p.wantsPage(page) || pixivLimitURL(images.Original) {
		return nil
	}
	pageIndex := strconv.Itoa(page - 1)
	var original, display Media
	headers := http.Header{"Referer": {pixivWebRoot + "/"}}
	path := pixivCDNPath(images.Original)
	if match := pixivOriginalPath.FindStringSubmatch(path); match != nil && match[2] == item.ID && match[3] == pageIndex {
		original = Media{URL: pixivCDN + path, Extension: match[4], Quality: "original", Page: page, Headers: headers}
		display = Media{URL: pixivCDN + "/img-master" + match[1] + "_master1200.jpg", Extension: "jpg", Quality: "display", Page: page, Headers: headers}
	} else if images.Original != "" {
		// An invalid, mismatched or access-restricted URL is not evidence of
		// an absent original, and must not trigger a download of another URL.
		return nil
	}
	for _, raw := range []string{images.Regular, images.Large} {
		path := pixivCDNPath(raw)
		if match := pixivDisplayPath.FindStringSubmatch(path); match != nil && match[1] == item.ID && match[2] == pageIndex {
			display = Media{URL: pixivCDN + path, Extension: match[3], Quality: "display", Page: page, Headers: headers}
			break
		}
	}
	if original.URL == "" {
		if display.URL != "" {
			item.Media = append(item.Media, display)
		}
		return nil
	}
	// The downstream file contract has one URL per page. Only a definite
	// 404/410 from a credential-free HEAD allows the documented master fallback.
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, original.URL, nil)
	if err != nil {
		return err
	}
	req.Header = headers.Clone()
	response, err := p.app.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
	} else {
		response.Body.Close()
		switch response.StatusCode {
		case http.StatusNotFound, http.StatusGone:
			item.Media = append(item.Media, display)
			return nil
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
			return NewStatusError(response.StatusCode)
		}
	}
	item.Media = append(item.Media, original)
	return nil
}
