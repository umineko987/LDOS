package gallery

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"ldos/backend/internal/nativesites"
)

type nativeTarget struct {
	info     SiteInfo
	url      string
	resample bool
}

var (
	extractorURL    = regexp.MustCompile(`(?i)^(?:([a-z0-9_-]+):(?:(r):)?)?(https?://.*)$`)
	danbooruPost    = regexp.MustCompile(`^/(?:posts|post/show)/[0-9]+$`)
	danbooruPool    = regexp.MustCompile(`^/(?:pools|pool/show)/[0-9]+$`)
	danbooruGroup   = regexp.MustCompile(`^/(?:favorite_groups|favorite_group/show)/[0-9]+$`)
	danbooruUser    = regexp.MustCompile(`^/users/[0-9]+(?:/favorites)?$`)
	pixivWork       = regexp.MustCompile(`^/(?:en/)?(?:artworks|i)/[1-9][0-9]{0,19}$`)
	pixivArtist     = regexp.MustCompile(`^/(?:en/)?users/[1-9][0-9]{0,19}(?:/artworks)?$`)
	twitterTweet    = regexp.MustCompile(`^/(?:[A-Za-z0-9_]{1,15}|i/web)/status(?:es)?/[1-9][0-9]{0,19}(?:/(?:photo|video)/[1-9][0-9]*)?$`)
	twitterTimeline = regexp.MustCompile(`^/([A-Za-z0-9_]{1,15})(?:/media)?$`)
	twitterMedia    = regexp.MustCompile(`^/media/[A-Za-z0-9_-]+(?:\.(?:jpe?g|png|webp))?$`)
	ehGallery       = regexp.MustCompile(`(?i)^/g/[0-9]+/[0-9a-f]{10}$`)
	ehPage          = regexp.MustCompile(`(?i)^/s/[0-9a-f]{10}/[0-9]+-[1-9][0-9]*$`)
	pawAccount      = regexp.MustCompile(`^/[^/]+/user/[^/]+$`)
	pawPost         = regexp.MustCompile(`^/[^/]+/user/[^/]+/post/[^/]+$`)
)

func nativeCategory(site string) string {
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "x", "twitter":
		return "twitter"
	case "eh", "e-hentai", "e_hentai", "exhentai":
		return "exhentai"
	case "pixiv", "danbooru", "pawchive":
		return strings.ToLower(strings.TrimSpace(site))
	}
	return ""
}

// classifyNativeURL keeps ownership (recognized sites are never passed to the
// legacy worker) separate from support for an individual route.
func classifyNativeURL(raw string) (target nativeTarget, owned bool, err error) {
	match := extractorURL.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return target, true, ErrUnsupportedNativeURL
	}
	prefix, raw := nativeCategory(match[1]), match[3]
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return target, true, ErrUnsupportedNativeURL
	}
	host := strings.ToLower(u.Hostname())
	site := nativesites.SiteForURL(raw)
	if site == "" && strings.HasSuffix(host, ".") {
		canonical := *u
		canonical.Host = strings.TrimSuffix(host, ".")
		if site = nativesites.SiteForURL(canonical.String()); site != "" {
			return nativeTarget{info: SiteInfo{Site: site, Host: host}}, true, nil
		}
	}
	if site == "" && prefix == "" {
		return nativeTarget{info: SiteInfo{Site: "unknown", Host: host}}, false, nil
	}
	if match[1] != "" && prefix != site {
		return target, true, ErrUnsupportedNativeURL
	}
	target = nativeTarget{url: u.String(), info: SiteInfo{Site: site, Host: host}, resample: site == "exhentai" && match[2] != ""}
	if u.Port() != "" || u.RawPath != "" {
		return target, true, nil
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return target, true, nil
	}
	u.Fragment = ""
	target.url = u.String()
	if sub := nativeSubcategory(site, host, strings.TrimSuffix(u.Path, "/"), query); sub != "" {
		target.info.Subcategory = sub
		target.info.Extractor = "native:" + site + ":" + sub
		target.info.Supported = true
	}
	return target, true, nil
}

func nativeSubcategory(site, host, p string, query url.Values) string {
	switch site {
	case "danbooru":
		if host != "danbooru.donmai.us" {
			return ""
		}
		for key := range query {
			switch strings.ToLower(key) {
			case "login", "api_key", "username", "password", "authorization", "cookie", "access_token":
				return ""
			}
		}
		p = strings.TrimSuffix(p, ".json")
		switch {
		case p == "/posts":
			return "tag"
		case danbooruPost.MatchString(p) && positivePathID(p):
			return "post"
		case danbooruPool.MatchString(p) && positivePathID(p):
			return "pool"
		case danbooruGroup.MatchString(p) && positivePathID(p):
			return "favgroup"
		case p == "/favorites" || p == "/profile":
			if !query.Has("user_id") || positiveID(query.Get("user_id")) {
				return "favorites"
			}
		case danbooruUser.MatchString(p) && positivePathID(strings.TrimSuffix(p, "/favorites")):
			return "favorites"
		}
	case "pixiv":
		if host != "www.pixiv.net" && host != "pixiv.net" {
			return ""
		}
		switch {
		case pixivWork.MatchString(p):
			return "work"
		case pixivArtist.MatchString(p):
			return "artworks"
		case p == "/search.php" && len(query["word"]) == 1 && strings.TrimSpace(query.Get("word")) != "":
			return "search"
		}
	case "twitter":
		switch host {
		case "pbs.twimg.com":
			if twitterMedia.MatchString(p) {
				return "media"
			}
			return ""
		case "video.twimg.com":
			return ""
		}
		if p == "/search" && len(query["q"]) == 1 && strings.TrimSpace(query.Get("q")) != "" {
			return "search"
		}
		if twitterTweet.MatchString(p) {
			return "tweet"
		}
		if match := twitterTimeline.FindStringSubmatch(p); match != nil {
			switch strings.ToLower(match[1]) {
			case "i", "home", "search", "intent", "share", "hashtag", "explore", "settings", "login", "logout", "signup", "account", "compose", "messages", "notifications", "bookmarks", "communities", "tos", "privacy", "about", "help", "download", "oauth", "jobs", "premium":
				return ""
			}
			switch query.Get("filter") {
			case "", "photo", "photos", "video", "videos":
				return "media"
			}
		}
	case "exhentai":
		switch {
		case ehGallery.MatchString(p):
			return "gallery"
		case ehPage.MatchString(p):
			return "image"
		case p == "" && strings.TrimSpace(query.Get("f_search")) != "":
			return "search"
		}
	case "pawchive":
		for _, part := range strings.Split(p, "/") {
			if part == "." || part == ".." || strings.ContainsAny(part, "\\\x00\r\n") {
				return ""
			}
		}
		switch {
		case p == "/posts":
			return "posts"
		case pawPost.MatchString(p):
			return "post"
		case pawAccount.MatchString(p):
			return "user"
		}
	}
	return ""
}

func positivePathID(p string) bool { return positiveID(p[strings.LastIndexByte(p, '/')+1:]) }

func positiveID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && s[0] != '+'
}
