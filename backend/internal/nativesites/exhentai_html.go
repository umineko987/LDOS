package nativesites

import (
	"errors"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"
)

var (
	exhentaiLength    = regexp.MustCompile(`(?is)>\s*Length:\s*</td>\s*<td[^>]*>\s*([0-9][0-9,]*)\s+(?:pages?|files?)`)
	exhentaiPageCount = regexp.MustCompile(`(?i)\b([0-9][0-9,]*)\s+(?:pages?|files?)\b`)
	exhentaiNextURL   = regexp.MustCompile(`\bnexturl\s*=\s*["']([^"']*)["']`)
	exhentaiCSSURL    = regexp.MustCompile(`(?i)url\(\s*([^)]+?)\s*\)`)
)

type exhentaiTile struct {
	url       *url.URL
	thumbnail string
	sprite    map[string]int
}

func exhentaiWalk(node *xhtml.Node, visit func(*xhtml.Node)) {
	visit(node)
	if node.Data == "script" || node.Data == "style" {
		return
	}
	for n := node.FirstChild; n != nil; n = n.NextSibling {
		exhentaiWalk(n, visit)
	}
}

func exhentaiAttr(n *xhtml.Node, key string) string {
	for _, attr := range n.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func exhentaiText(n *xhtml.Node) string {
	var out strings.Builder
	exhentaiWalk(n, func(n *xhtml.Node) {
		if n.Type == xhtml.TextNode {
			out.WriteString(n.Data)
			out.WriteByte(' ')
		}
	})
	return strings.Join(strings.Fields(out.String()), " ")
}

func exhentaiTextLower(n *xhtml.Node) string { return strings.ToLower(exhentaiText(n)) }

func exhentaiPageError(doc *xhtml.Node) error {
	message := exhentaiTextLower(doc)
	for _, marker := range []string{"login required", "please log in", "gallery not available", "only accessible to logged in users", "only available to logged in users", "only available to users who are logged in", "temporarily banned"} {
		if strings.Contains(message, marker) {
			return exhentaiErrLogin
		}
	}
	for _, marker := range []string{"experiencing a heavy load", "currently overloaded", "currently at capacity", "bandwidth limit exceeded"} {
		if strings.Contains(message, marker) {
			return exhentaiErrCapacity
		}
	}
	for _, marker := range []string{"image limit", "image viewing limit", "image quota"} {
		if strings.Contains(message, marker) {
			return exhentaiErrImageLimit
		}
	}
	return nil
}

func exhentaiNumber(pattern *regexp.Regexp, text string) int {
	if m := pattern.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(strings.ReplaceAll(m[1], ",", "")); err == nil {
			return n
		}
	}
	return 0
}

func exhentaiSearchResults(base *url.URL, doc *xhtml.Node) []Item {
	var items []Item
	positions := map[string]int{}
	exhentaiWalk(doc, func(n *xhtml.Node) {
		if n.Type != xhtml.ElementNode || n.Data != "a" {
			return
		}
		link := exhentaiSiteLink(base, exhentaiAttr(n, "href"))
		if link == nil {
			return
		}
		g := exhentaiGalleryURL(link)
		if g == nil {
			return
		}
		gid := strings.Split(g.Path, "/")[2]
		idx, found := positions[gid]
		if !found {
			idx = len(items)
			positions[gid] = idx
			items = append(items, Item{ID: gid, Kind: "gallery", URL: g.String(), Meta: map[string]any{"gallery_token": strings.Split(g.Path, "/")[3]}})
		}
		item := &items[idx]
		if item.Title == "" {
			item.Title = exhentaiText(n)
		}
		// Compact/extended results use table rows; thumbnail mode uses a
		// gl1t card around the cover and the remaining gallery metadata.
		card := n
		for parent := n.Parent; parent != nil; parent = parent.Parent {
			if parent.Data == "tr" || exhentaiClass(parent, "gl1t") {
				card = parent
				break
			}
		}
		if item.MediaCount == 0 {
			item.MediaCount = exhentaiNumber(exhentaiPageCount, exhentaiText(card))
		}
		if item.PreviewURL == "" {
			exhentaiWalk(card, func(node *xhtml.Node) {
				if node.Data == "img" && item.PreviewURL == "" {
					item.PreviewURL = exhentaiThumbnail(base, node)
				}
			})
		}
	})
	for i := range items {
		if items[i].Title == "" {
			items[i].Title = "Gallery " + items[i].ID
		}
	}
	return items
}

func exhentaiClass(n *xhtml.Node, want string) bool {
	for _, class := range strings.Fields(exhentaiAttr(n, "class")) {
		if class == want {
			return true
		}
	}
	return false
}

func exhentaiSearchNext(base *url.URL, body string, doc *xhtml.Node) (*url.URL, error) {
	var next string
	if match := exhentaiNextURL.FindStringSubmatch(body); match != nil {
		next = html.UnescapeString(match[1])
	} else {
		exhentaiWalk(doc, func(n *xhtml.Node) {
			id := exhentaiAttr(n, "id")
			if next == "" && n.Data == "a" && (id == "unext" || id == "dnext" || exhentaiText(n) == ">") {
				next = exhentaiAttr(n, "href")
			}
		})
	}
	if next == "" {
		return nil, nil
	}
	u := exhentaiSiteLink(base, next)
	if u == nil || (u.Path != "/" && u.Path != "") {
		return nil, errors.New("invalid EH search pagination URL")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

func exhentaiGalleryMetadata(base *url.URL, gid, body string, doc *xhtml.Node) Item {
	g := Item{ID: gid, URL: base.String(), Kind: "gallery", MediaCount: exhentaiNumber(exhentaiLength, body)}
	seen := map[string]bool{}
	exhentaiWalk(doc, func(node *xhtml.Node) {
		switch exhentaiAttr(node, "id") {
		case "gn":
			g.Title = exhentaiText(node)
		case "gdn":
			g.Author = exhentaiText(node)
			exhentaiWalk(node, func(n *xhtml.Node) {
				if n.Data == "a" {
					if u := exhentaiSiteLink(base, exhentaiAttr(n, "href")); u != nil && strings.HasPrefix(u.Path, "/uploader/") {
						g.AuthorURL = u.String()
						g.AuthorID = strings.TrimPrefix(u.Path, "/uploader/")
					}
				}
			})
		}
		if node.Data == "td" && exhentaiText(node) == "Posted:" {
			for n := node.NextSibling; n != nil; n = n.NextSibling {
				if n.Data == "td" {
					if date, err := time.Parse("2006-01-02 15:04", exhentaiText(n)); err == nil {
						g.Date = date.Format(time.RFC3339)
					}
					break
				}
			}
		}
		if node.Data == "a" {
			u := exhentaiSiteLink(base, exhentaiAttr(node, "href"))
			if u != nil && strings.HasPrefix(u.Path, "/tag/") {
				tag := strings.ReplaceAll(strings.TrimPrefix(u.Path, "/tag/"), "+", " ")
				if tag != "" && !seen[tag] {
					g.Tags = append(g.Tags, tag)
					seen[tag] = true
				}
			}
		}
	})
	return g
}

func exhentaiIndexEntries(base *url.URL, gid string, total int, doc *xhtml.Node, entries map[int]exhentaiTile) {
	exhentaiWalk(doc, func(n *xhtml.Node) {
		if n.Data != "a" {
			return
		}
		link := exhentaiSiteLink(base, exhentaiAttr(n, "href"))
		if link == nil {
			return
		}
		m := exhentaiPagePath.FindStringSubmatch(link.Path)
		if m == nil || exhentaiID(m[2]) != gid {
			return
		}
		page, err := strconv.Atoi(m[3])
		if err != nil || page > total {
			return
		}
		tile := entries[page]
		if tile.url == nil {
			tile.url = &url.URL{Scheme: "https", Host: base.Host, Path: "/s/" + strings.ToLower(m[1]) + "/" + gid + "-" + m[3]}
		}
		exhentaiWalk(n, func(child *xhtml.Node) {
			if tile.thumbnail != "" {
				return
			}
			if child.Data == "img" {
				tile.thumbnail = exhentaiThumbnail(base, child)
			}
			if tile.thumbnail == "" {
				tile.thumbnail, tile.sprite = exhentaiSprite(base, exhentaiAttr(child, "style"))
			}
		})
		entries[page] = tile
	})
}

func exhentaiThumbnail(base *url.URL, node *xhtml.Node) string {
	for _, attr := range []string{"data-src", "data-original", "src"} {
		if u := exhentaiLink(base, exhentaiAttr(node, attr)); u != nil {
			return u.String()
		}
	}
	return ""
}

func exhentaiSprite(base *url.URL, style string) (string, map[string]int) {
	var u *url.URL
	var pos, shorthand string
	var width, height int
	for _, decl := range strings.Split(style, ";") {
		name, value, _ := strings.Cut(decl, ":")
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "width":
			width = exhentaiPixels(value)
		case "height":
			height = exhentaiPixels(value)
		case "background-position":
			pos = value
		case "background", "background-image":
			if m := exhentaiCSSURL.FindStringSubmatchIndex(value); m != nil {
				u = exhentaiLink(base, strings.Trim(value[m[2]:m[3]], `"'`))
				shorthand = value[m[1]:]
			}
		}
	}
	if u == nil {
		return "", nil
	}
	if width <= 0 || height <= 0 {
		return u.String(), nil
	}
	if pos == "" {
		pos = shorthand
	}
	x, y := 0, 0
	if fields := strings.Fields(pos); len(fields) >= 2 {
		x, y = exhentaiPixels(fields[0]), exhentaiPixels(fields[1])
	}
	return u.String(), map[string]int{"width": width, "height": height, "x": x, "y": y}
}

func exhentaiPixels(value string) int {
	n, _ := strconv.Atoi(strings.TrimSuffix(value, "px"))
	return n
}

func exhentaiImageLinks(base *url.URL, doc *xhtml.Node) (display, original *url.URL) {
	exhentaiWalk(doc, func(n *xhtml.Node) {
		switch n.Data {
		case "img":
			if display == nil && exhentaiAttr(n, "id") == "img" {
				display = exhentaiLink(base, exhentaiAttr(n, "src"))
			}
		case "a":
			if original == nil {
				if u := exhentaiSiteLink(base, exhentaiAttr(n, "href")); u != nil && u.Path == "/fullimg.php" {
					original = u
				}
			}
		}
	})
	return
}

func exhentaiImageGallery(base *url.URL, gid string, doc *xhtml.Node) *url.URL {
	var gallery *url.URL
	exhentaiWalk(doc, func(n *xhtml.Node) {
		if n.Data == "a" && gallery == nil {
			if u := exhentaiSiteLink(base, exhentaiAttr(n, "href")); u != nil {
				if g := exhentaiGalleryURL(u); g != nil && strings.Split(g.Path, "/")[2] == gid {
					gallery = g
				}
			}
		}
	})
	return gallery
}
