package nativesites

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"ldos/backend/internal/discoverydata"
)

// SiteForURL identifies the owner of a collection address, not whether its path
// is supported. Unsupported paths on these sites must not fall back to Python.
func SiteForURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "danbooru.donmai.us", "safebooru.donmai.us", "cdn.donmai.us":
		return "danbooru"
	case "pixiv.net", "www.pixiv.net", "i.pximg.net":
		return "pixiv"
	case "x.com", "www.x.com", "mobile.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com", "pbs.twimg.com", "video.twimg.com",
		"fxtwitter.com", "www.fxtwitter.com", "vxtwitter.com", "www.vxtwitter.com", "fixupx.com", "www.fixupx.com", "fixvx.com", "www.fixvx.com":
		return "twitter"
	case "e-hentai.org", "g.e-hentai.org", "exhentai.org":
		return "exhentai"
	case "pawchive.pw", "www.pawchive.pw", "pawchive.st", "www.pawchive.st":
		return "pawchive"
	}
	return ""
}

var danImportName = regexp.MustCompile(`^ldos-danbooru-[0-9]{4,}-([1-9][0-9]*)\.\{extension\}$`)

// Options translates only structured flags emitted by LDOS. Never interpret a
// user-supplied Python expression, silently broaden a filter, or ignore a range.
func Options(in *Input, args []string) error {
	for i := 0; i < len(args); i++ {
		arg, value, inline := strings.Cut(args[i], "=")
		if arg == "--verbose" && !inline {
			continue
		}
		if !inline {
			i++
			if i >= len(args) {
				return errors.New("native collection: missing or unsupported option")
			}
			value = args[i]
		}
		switch arg {
		case "--range", "--file-range", "--image-range":
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 {
				return errors.New("native collection requires a positive image index")
			}
			u, _ := url.Parse(in.URL)
			if in.Site == "exhentai" && u != nil && strings.HasPrefix(u.Path, "/s/") && n == 1 {
				continue
			}
			in.Pages = []int{n}
		case "--filter", "--post-filter", "--child-filter":
			if arg == "--child-filter" && value == "False" {
				if _, err := discoverydata.ExactWorkPostFilter(in.Site, in.URL); err == nil {
					continue
				}
			}
			want, err := discoverydata.ExactWorkPostFilter(in.Site, in.URL)
			if arg == "--child-filter" || err != nil || value != want {
				return errors.New("native collection does not support this custom filter")
			}
		case "--filename":
			match := danImportName.FindStringSubmatch(value)
			u, err := url.Parse(in.URL)
			if in.Site != "danbooru" || match == nil || err != nil || strings.TrimSuffix(u.Path, "/") != "/posts/"+match[1] {
				return errors.New("native collection requires a managed Danbooru import filename")
			}
			in.Filename = value
		default:
			return errors.New("unsupported native collection option: " + arg)
		}
	}
	return nil
}

func Walk(ctx context.Context, c *Client, in Input, yield func(Item) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch in.Site {
	case "danbooru":
		return DanbooruItems(ctx, c, in, yield)
	case "pixiv":
		return PixivItems(ctx, c, in, yield)
	case "twitter":
		return TwitterItems(ctx, c, in, yield)
	case "exhentai":
		return ExhentaiItems(ctx, c, in, yield)
	case "pawchive":
		return PawchiveItems(ctx, c, in, yield)
	default:
		return errors.New("unsupported native collection site")
	}
}
