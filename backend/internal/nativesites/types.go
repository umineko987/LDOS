// Package nativesites reads the five collection channels without invoking an external extractor.
package nativesites

import (
	"net/http"
	"strings"
	"time"
)

// Limit bounds yielded works (zero enumerates all). Pages counts source positions
// from one, before excluding videos and other unsupported media.
type Input struct {
	Site, URL, Keyword, Mode                string
	CookiesFile, ConfigFile, CredentialsRef string
	CacheFile, EHImageMode, EHGPPolicy      string
	// MediaIdleTimeout bounds EH image body reads only, not metadata or response headers.
	MediaIdleTimeout time.Duration
	// Filename is set only for a validated, LDOS-generated Danbooru import basename.
	Filename string
	Limit    int
	Pages    []int
}

type Item struct {
	ID, URL, Kind, Title        string
	Author, AuthorID, AuthorURL string
	PreviewURL, Date            string
	Tags                        []string
	MediaCount                  int
	Restricted                  bool // known unavailable, not an unknown page count
	Media                       []Media
	Meta                        map[string]any
}

type Media struct {
	URL, Extension, Quality string
	Page                    int
	Headers                 http.Header
}

// ImagePages returns the original positions of collectible images. A video or
// other unsupported attachment leaves a gap in the sequence.
func (item Item) ImagePages() []int {
	pages := []int{}
	for _, media := range item.Media {
		switch strings.ToLower(strings.TrimPrefix(media.Extension, ".")) {
		case "jpg", "jpeg", "png", "webp":
			if media.URL != "" {
				pages = append(pages, media.Page)
			}
		}
	}
	return pages
}
