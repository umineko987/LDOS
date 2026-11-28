package nativesites

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"ldos/backend/internal/pixivauth"
)

const (
	pixivWebRoot = "https://www.pixiv.net"
	pixivAppRoot = "https://app-api.pixiv.net"
)

var (
	pixivID          = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	pixivArtworkPath = regexp.MustCompile(`^/(?:en/)?(?:artworks|i)/([1-9][0-9]{0,19})/?$`)
	pixivArtistPath  = regexp.MustCompile(`^/(?:en/)?users/([1-9][0-9]{0,19})(?:/artworks)?/?$`)
	pixivErrTarget   = errors.New("unsupported Pixiv artwork, artist or search URL")
	pixivErrResponse = errors.New("invalid Pixiv API response")
)

type pixivTarget struct {
	kind, id string
	query    url.Values
}

func pixivParseTarget(raw string) (pixivTarget, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawPath != "" ||
		(!strings.EqualFold(u.Host, "www.pixiv.net") && !strings.EqualFold(u.Host, "pixiv.net")) {
		return pixivTarget{}, pixivErrTarget
	}
	if match := pixivArtworkPath.FindStringSubmatch(u.Path); match != nil {
		return pixivTarget{kind: "work", id: match[1]}, nil
	}
	if match := pixivArtistPath.FindStringSubmatch(u.Path); match != nil {
		return pixivTarget{kind: "artist", id: match[1]}, nil
	}
	if u.Path == "/search.php" {
		q, err := url.ParseQuery(u.RawQuery)
		word := strings.TrimSpace(q.Get("word"))
		if err == nil && len(q["word"]) == 1 && word != "" && word != "." && word != ".." &&
			utf8.ValidString(word) && utf8.RuneCountInString(word) <= 500 && !strings.ContainsFunc(word, unicode.IsControl) {
			// LDOS's existing canonical search route uses newest first and partial tag matching.
			return pixivTarget{kind: "search", query: url.Values{"word": {word}}}, nil
		}
	}
	return pixivTarget{}, pixivErrTarget
}

// PixivItems visits a canonical artwork, an artist's works, or results for the
// existing search.php URL. A URL is required; a keyword alone is not discovery.
func PixivItems(ctx context.Context, c *Client, in Input, yield func(Item) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := pixivParseTarget(in.URL)
	if err != nil {
		return err
	}
	// Do not allow a redirect to forward OAuth POST bodies, bearer tokens, or
	// web session cookies to another origin. Keep all other transport policy.
	httpClient := *c.HTTP
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	web := *c
	web.HTTP = &httpClient
	withoutCookies := httpClient
	withoutCookies.Jar = nil
	app := *c
	app.HTTP = &withoutCookies
	p := pixivReader{web: &web, app: &app, input: in, yield: yield, seen: make(map[string]bool)}
	if httpClient.Jar != nil {
		origin, _ := url.Parse(pixivWebRoot + "/ajax/")
		for _, cookie := range httpClient.Jar.Cookies(origin) {
			if cookie.Name == "PHPSESSID" && cookie.Value != "" {
				return p.webItems(ctx, target)
			}
		}
	}
	config, err := pixivLoadConfig(in, target.kind)
	if err != nil {
		return err
	}
	if config.refresh == "" || config.refresh == "cache" {
		config.refresh = ""
		if in.CacheFile != "" {
			config.refresh, err = pixivauth.LoadToken(ctx, in.CacheFile, config.username)
			if err != nil {
				return err
			}
		}
	}
	if config.refresh == "" {
		return p.webItems(ctx, target)
	}
	return p.appItems(ctx, target, config)
}

type pixivReader struct {
	web, app *Client
	input    Input
	yield    func(Item) error
	seen     map[string]bool
}

func (p *pixivReader) emit(ctx context.Context, item Item) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if p.seen[item.ID] {
		return false, nil
	}
	p.seen[item.ID] = true
	if err := p.yield(item); err != nil {
		return false, err
	}
	return p.input.Limit > 0 && len(p.seen) >= p.input.Limit, nil
}

func (p *pixivReader) wantsPage(page int) bool {
	if len(p.input.Pages) == 0 {
		return true
	}
	for _, selection := range p.input.Pages {
		if page == selection {
			return true
		}
	}
	return false
}

func pixivWorkItem(id, title, author, authorID, date string, tags []string, pages int, kind string) Item {
	item := Item{ID: id, Kind: "work", URL: pixivWebRoot + "/artworks/" + id, Title: title,
		Author: author, Date: date, Tags: tags, MediaCount: max(0, pages),
		Meta: map[string]any{"page_count": max(0, pages), "type": kind}}
	if pixivID.MatchString(authorID) {
		item.AuthorID = authorID
		item.AuthorURL = pixivWebRoot + "/users/" + authorID + "/artworks"
	}
	return item
}
