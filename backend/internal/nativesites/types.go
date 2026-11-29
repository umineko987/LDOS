// Package nativesites reads the five collection channels without invoking an external extractor.
package nativesites

import (
	"net/http"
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
