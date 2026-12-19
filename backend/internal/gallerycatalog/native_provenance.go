package gallerycatalog

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const danbooruReuploadLagThresholdSeconds int64 = 180 * 24 * 60 * 60

// NativeImageKey identifies the source position, not an extractor task or a batch.
type NativeImageKey struct {
	Site   string `json:"site"`
	WorkID string `json:"work_id"`
	Page   int    `json:"page"`
}

// NativeProvenance is projected independently of the editable .txt annotation.
type NativeProvenance struct {
	NativeImageKey
	SourceURL         string   `json:"source_url,omitempty"`
	Title             string   `json:"title,omitempty"`
	Author            string   `json:"author,omitempty"`
	Tags              []string `json:"tags,omitempty"`
	Date              string   `json:"date,omitempty"`
	Quality           string   `json:"quality,omitempty"`
	Artists           []string `json:"artists,omitempty"`
	Characters        []string `json:"characters,omitempty"`
	Copyrights        []string `json:"copyrights,omitempty"`
	MetaTags          []string `json:"meta_tags,omitempty"`
	Rating            string   `json:"rating,omitempty"`
	Score             *int     `json:"score,omitempty"`
	UpstreamSourceURL string   `json:"upstream_source_url,omitempty"`
}

// IndexedImageExists checks the image still matches the catalog snapshot.
func (r *SafeRoot) IndexedImageExists(relative string, size, modified int64) bool {
	st, err := r.Stat(relative)
	return err == nil && st.Mode&unix.S_IFMT == unix.S_IFREG && st.Size == size && st.Modified == modified && size > 0
}

// ReadNativeProvenance only accepts sidecars for a still-live indexed image.
// A missing, stale, unsafe, or malformed pair cannot suppress collection.
func (r *SafeRoot) ReadNativeProvenance(relative string, size, modified int64) *NativeProvenance {
	if !SupportedImage(relative) || !r.IndexedImageExists(relative, size, modified) {
		return nil
	}
	p, _ := r.readNativeProvenance(relative)
	return p
}

// Only an adjacent native sidecar in its stated work/page directory belongs to
// the image. Support renaming its stem without treating unrelated JSON as owned.
func (r *SafeRoot) readNativeProvenance(relative string) (*NativeProvenance, fileIdentity) {
	p, id, _ := r.readNativeProvenanceSnapshot(relative)
	return p, id
}

func (r *SafeRoot) readNativeProvenanceSnapshot(relative string) (*NativeProvenance, fileIdentity, string) {
	f, err := r.Open(relative + ".json")
	if err != nil {
		return nil, fileIdentity{}, ""
	}
	defer f.Close()
	before, err := fileStat(f)
	if err != nil {
		return nil, fileIdentity{}, ""
	}
	const maxBytes = 256 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var p NativeProvenance
	if err != nil || len(data) > maxBytes || json.Unmarshal(data, &p) != nil || strings.TrimSpace(p.WorkID) == "" || p.Page < 1 {
		return nil, fileIdentity{}, ""
	}
	after, err := fileStat(f)
	if err != nil || !before.sameSnapshot(after) {
		return nil, fileIdentity{}, ""
	}
	switch p.Site {
	case "danbooru", "pixiv", "twitter", "exhentai", "pawchive":
	default:
		return nil, fileIdentity{}, ""
	}
	expectedDir := filepath.Join(p.Site, "work-"+url.QueryEscape(p.WorkID), fmt.Sprintf("page-%06d", p.Page))
	if !strings.HasSuffix(filepath.Dir(filepath.Join(r.path, relative)), "/"+expectedDir) {
		return nil, fileIdentity{}, ""
	}
	if u, err := url.Parse(p.SourceURL); err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		p.SourceURL = ""
	}
	if p.UpstreamSourceURL != "" {
		p.UpstreamSourceURL = sanitizeUpstreamURL(p.UpstreamSourceURL)
	}
	return &p, before, digest(data)
}

func sanitizeUpstreamURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Hostname() == "" || u.Opaque != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for key := range q {
		switch strings.ToLower(key) {
		case "login", "api_key", "username", "password", "authorization", "cookie", "access_token", "token", "auth_token", "sig", "signature":
			return ""
		}
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// CalibratePublishedAt resolves an asset's publication timestamp (UTC Unix seconds)
// along with its provenance source and confidence classification.
//
// For Pixiv, Twitter/X, ExHentai, and Pawchive, valid sidecar dates return
// (unix, "site_date", "exact"). For Danbooru, valid dates return
// (unix, "site_date", "reupload") unless UpstreamSourceURL references a Pixiv
// illust ID whose estimated creation timestamp is >180 days earlier than the
// Danbooru upload date (or Danbooru's Date is missing), in which case it returns
// (estimatedUnix, "pixiv_id_estimated", "estimated").
func CalibratePublishedAt(p *NativeProvenance) (unixSeconds int64, source string, confidence string) {
	if p == nil {
		return 0, "", ""
	}
	siteUnix, hasSiteDate := parsePublishedDate(p.Date)
	if p.Site == "danbooru" {
		if illustID, ok := extractPixivIllustID(p.UpstreamSourceURL); ok {
			if estUnix, ok := estimatePixivPublishedAt(illustID); ok {
				if !hasSiteDate || siteUnix-estUnix > danbooruReuploadLagThresholdSeconds {
					return estUnix, "pixiv_id_estimated", "estimated"
				}
			}
		}
		if hasSiteDate {
			return siteUnix, "site_date", "reupload"
		}
		return 0, "", ""
	}
	if hasSiteDate {
		return siteUnix, "site_date", "exact"
	}
	return 0, "", ""
}

var publishedDateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.999999999-0700",
	"2006-01-02T15:04:05-0700",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
	time.RubyDate,
}

func parsePublishedDate(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	for _, layout := range publishedDateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			unix := t.UTC().Unix()
			if unix > 0 {
				return unix, true
			}
		}
	}
	return 0, false
}

var (
	pixivWebArtworkPattern = regexp.MustCompile(`^/(?:en/)?(?:artworks|i)/([1-9][0-9]{0,12})/?$`)
	pixivDigitsPattern     = regexp.MustCompile(`^[1-9][0-9]{0,12}$`)
	pixivImageIDPattern    = regexp.MustCompile(`(?:^|/)([1-9][0-9]{0,12})(?:(?:_big)?_p[0-9]+(?:_(?:master|square)[0-9]+)?|_ugoira[0-9x]+|_(?:master|square)[0-9]+|_m)?\.[A-Za-z0-9]+$`)
)

func extractPixivIllustID(rawURL string) (int64, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" {
		return 0, false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "pixiv.net", "www.pixiv.net", "touch.pixiv.net":
		if m := pixivWebArtworkPattern.FindStringSubmatch(u.Path); m != nil {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
				return n, true
			}
		}
		if u.Path == "/member_illust.php" {
			id := strings.TrimSpace(u.Query().Get("illust_id"))
			if pixivDigitsPattern.MatchString(id) {
				if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 {
					return n, true
				}
			}
		}
		return 0, false
	}
	isPximg := host == "pximg.net" || strings.HasSuffix(host, ".pximg.net")
	isPixivCDN := strings.HasSuffix(host, ".pixiv.net") && (strings.HasPrefix(host, "i") || strings.HasPrefix(host, "img"))
	if !isPximg && !isPixivCDN {
		return 0, false
	}
	lowerPath := strings.ToLower(u.Path)
	if strings.Contains(lowerPath, "/user-profile/") || strings.Contains(lowerPath, "/novel-cover") || strings.Contains(lowerPath, "/background/") {
		return 0, false
	}
	if !strings.Contains(lowerPath, "/img/") && !strings.Contains(lowerPath, "/img-original/") &&
		!strings.Contains(lowerPath, "/img-master/") && !strings.Contains(lowerPath, "/img-zip-ugoira/") &&
		!strings.Contains(lowerPath, "/img-inf/") && !strings.Contains(lowerPath, "_p") && !strings.Contains(lowerPath, "_ugoira") {
		return 0, false
	}
	if m := pixivImageIDPattern.FindStringSubmatch(u.Path); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
			return n, true
		}
	}
	return 0, false
}

type pixivIDAnchor struct {
	id   int64
	unix int64
}

func utcAnchor(year int, month time.Month, day int) int64 {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix()
}

// Piecewise monotonic Pixiv illust_id -> UTC Unix timestamp anchors (2008..2026+,
// anchored from Pixiv's Sep 2007 launch through 2027).
var pixivIDAnchors = []pixivIDAnchor{
	{id: 1, unix: utcAnchor(2007, time.September, 10)},
	{id: 280_000, unix: utcAnchor(2008, time.January, 1)},
	{id: 2_600_000, unix: utcAnchor(2009, time.January, 1)},
	{id: 7_900_000, unix: utcAnchor(2010, time.January, 1)},
	{id: 15_600_000, unix: utcAnchor(2011, time.January, 1)},
	{id: 24_000_000, unix: utcAnchor(2012, time.January, 1)},
	{id: 32_500_000, unix: utcAnchor(2013, time.January, 1)},
	{id: 40_700_000, unix: utcAnchor(2014, time.January, 1)},
	{id: 47_900_000, unix: utcAnchor(2015, time.January, 1)},
	{id: 50_000_000, unix: utcAnchor(2015, time.April, 24)},
	{id: 54_400_000, unix: utcAnchor(2016, time.January, 1)},
	{id: 60_700_000, unix: utcAnchor(2017, time.January, 1)},
	{id: 66_600_000, unix: utcAnchor(2018, time.January, 1)},
	{id: 72_400_000, unix: utcAnchor(2019, time.January, 1)},
	{id: 78_600_000, unix: utcAnchor(2020, time.January, 1)},
	{id: 86_700_000, unix: utcAnchor(2021, time.January, 1)},
	{id: 95_200_000, unix: utcAnchor(2022, time.January, 1)},
	{id: 100_000_000, unix: utcAnchor(2022, time.July, 26)},
	{id: 104_100_000, unix: utcAnchor(2023, time.January, 1)},
	{id: 114_750_000, unix: utcAnchor(2024, time.January, 1)},
	{id: 125_800_000, unix: utcAnchor(2025, time.January, 1)},
	{id: 138_500_000, unix: utcAnchor(2026, time.January, 1)},
	{id: 152_000_000, unix: utcAnchor(2027, time.January, 1)},
}

var pixivMaxExtrapolatedUnix = utcAnchor(2035, time.January, 1)

func estimatePixivPublishedAt(illustID int64) (int64, bool) {
	if illustID <= 0 {
		return 0, false
	}
	if illustID <= pixivIDAnchors[0].id {
		return pixivIDAnchors[0].unix, true
	}
	for i := 0; i < len(pixivIDAnchors)-1; i++ {
		a, b := pixivIDAnchors[i], pixivIDAnchors[i+1]
		if illustID <= b.id {
			frac := float64(illustID-a.id) / float64(b.id-a.id)
			return a.unix + int64(math.Round(frac*float64(b.unix-a.unix))), true
		}
	}
	prev, last := pixivIDAnchors[len(pixivIDAnchors)-2], pixivIDAnchors[len(pixivIDAnchors)-1]
	rate := float64(last.unix-prev.unix) / float64(last.id-prev.id)
	delta := float64(illustID-last.id) * rate
	if delta >= float64(pixivMaxExtrapolatedUnix-last.unix) {
		return pixivMaxExtrapolatedUnix, true
	}
	return last.unix + int64(math.Round(delta)), true
}
