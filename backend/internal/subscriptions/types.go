// Package subscriptions implements persistent living collection sources,
// incremental update checks across all five native sites, a review inbox with
// local library reuse, and crawl-batch settlement reconciliation.
package subscriptions

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/discoverydata"
)

const (
	DefaultCheckLimit    = 200
	MinCheckLimit        = 1
	MaxCheckLimit        = 2000
	MaxHeadAnchors       = 30
	MaxCreateSources     = 100
	MaxCollectInboxItems = 500
	MaxDecisionItems     = 500
	DefaultInboxLimit    = 48
	MaxInboxLimit        = 200
	DefaultRunsLimit     = 20
	MaxRunsLimit         = 100
	MaxCrossSiteWorkers  = 3
)

const (
	danbooruFavoritesStopK = 3
	pixivSearchStopK       = 5
	twitterTimelineStopK   = 3
	pawchiveStopK          = 5
	ehSearchStopK          = 3
)

// Error represents a structured API error emitted by the subscriptions service.
type Error struct {
	Status        int
	Code, Message string
	Details       any
}

func (e *Error) Error() string { return e.Message }

func problem(status int, code, message string, details ...any) error {
	var d any
	if len(details) > 0 {
		d = details[0]
	}
	return &Error{Status: status, Code: code, Message: message, Details: d}
}

// Subscription represents one persisted living collection source for a dataset.
type Subscription struct {
	ID               string             `json:"id"`
	DatasetID        string             `json:"dataset_id"`
	CanonicalKey     string             `json:"canonical_key"`
	Site             string             `json:"site"`
	Kind             string             `json:"kind"`
	Label            string             `json:"label"`
	Badge            string             `json:"badge"`
	Source           collect.SourceSpec `json:"source"`
	EntityTag        string             `json:"entity_tag"`
	Enabled          bool               `json:"enabled"`
	BaselineState    string             `json:"baseline_state"`    // uninitialized | ready | needs_rebaseline
	LastCheckStatus  string             `json:"last_check_status"` // never | ok | partial | auth_required | rate_limited | error
	LastCheckedAt    *float64           `json:"last_checked_at"`
	LastSuccessAt    *float64           `json:"last_success_at"`
	LastErrorCode    string             `json:"last_error_code"`
	LastErrorMessage string             `json:"last_error_message"`
	HasResumeCursor  bool               `json:"has_resume_cursor"`
	CheckLimit       int                `json:"check_limit"`
	PendingCount     int                `json:"pending_count"`
	QueuedCount      int                `json:"queued_count"`
	CollectedCount   int                `json:"collected_count"`
	IgnoredCount     int                `json:"ignored_count"`
	CreatedAt        float64            `json:"created_at"`
	UpdatedAt        float64            `json:"updated_at"`

	// Internal state loaded from DB, never exposed directly in SubscriptionView.
	checkRevision       int64
	watermarkID         string
	collectionUpdatedAt string
	headAnchors         []string
	memberIDs           []string
	resumeCursor        *ResumeCursor
}

// ResumeCursor captures mid-scan progress when a check stops before closing
// down to the previous watermark or anchor boundary.
type ResumeCursor struct {
	Version      int      `json:"v"`
	RunHeadID    string   `json:"run_head_id,omitempty"`
	RunHeads     []string `json:"run_heads,omitempty"`
	NextCursor   string   `json:"next_cursor,omitempty"`
	Offset       int      `json:"offset,omitempty"`
	PageSize     int      `json:"page_size,omitempty"`
	LastID       string   `json:"last_id,omitempty"`
	OldStreak    int      `json:"old_streak,omitempty"`
	SkippedIDs   []string `json:"skipped_ids,omitempty"`
	ScannedCount int      `json:"scanned_count,omitempty"`
	CreatedAt    float64  `json:"created_at"`
}

// SubscriptionSummary aggregates status counts for a dataset's subscriptions.
type SubscriptionSummary struct {
	Total        int     `json:"total"`
	Enabled      int     `json:"enabled"`
	PendingItems int     `json:"pending_items"`
	QueuedItems  int     `json:"queued_items"`
	ActiveJobID  *string `json:"active_job_id"`
	AutoCheck    bool    `json:"auto_check"`
}

// ListSubscriptionsResponse is returned by GET /datasets/{dataset_id}/subscriptions.
type ListSubscriptionsResponse struct {
	Items   []Subscription      `json:"items"`
	Summary SubscriptionSummary `json:"summary"`
}

// CreateSubscriptionSource defines one source to subscribe in POST /subscriptions.
type CreateSubscriptionSource struct {
	Source        collect.SourceSpec `json:"source"`
	Label         string             `json:"label,omitempty"`
	EntityTag     string             `json:"entity_tag,omitempty"`
	CheckLimit    int                `json:"check_limit,omitempty"`
	InitBaseline  string             `json:"init_baseline,omitempty"` // from_head | fetch_now | defer
	SeedHeadIDs   []string           `json:"seed_head_ids,omitempty"`
	SeedUpdatedAt string             `json:"seed_updated_at,omitempty"`
	SeedMemberIDs []string           `json:"seed_member_ids,omitempty"`
}

// CreateSubscriptionsRequest is the body for POST /datasets/{dataset_id}/subscriptions.
type CreateSubscriptionsRequest struct {
	Sources      []CreateSubscriptionSource `json:"sources"`
	SkipExisting bool                       `json:"skip_existing,omitempty"`
}

// CreateSubscriptionsResponse is returned with 201 by POST /datasets/{dataset_id}/subscriptions.
type CreateSubscriptionsResponse struct {
	Created     []Subscription `json:"created"`
	SkippedKeys []string       `json:"skipped_keys"`
}

// UpdateSubscriptionRequest is the body for PATCH /datasets/{dataset_id}/subscriptions/{subscription_id}.
type UpdateSubscriptionRequest struct {
	Label      *string             `json:"label,omitempty"`
	Enabled    *bool               `json:"enabled,omitempty"`
	CheckLimit *int                `json:"check_limit,omitempty"`
	Source     *collect.SourceSpec `json:"source,omitempty"`
}

// StartCheckRequest is the body for POST /datasets/{dataset_id}/subscriptions/check.
type StartCheckRequest struct {
	SubscriptionIDs []string `json:"subscription_ids,omitempty"`
	Mode            string   `json:"mode,omitempty"` // incremental | resume | rebaseline
}

// StartCheckResponse is returned with 202 Accepted by POST /subscriptions/check.
type StartCheckResponse struct {
	JobID           string   `json:"job_id"`
	SubscriptionIDs []string `json:"subscription_ids"`
}

// CancelCheckRequest is the body for POST /datasets/{dataset_id}/subscriptions/check/cancel.
type CancelCheckRequest struct {
	JobID string `json:"job_id"`
}

// CancelCheckResponse is returned by POST /subscriptions/check/cancel.
type CancelCheckResponse struct {
	Cancelled bool   `json:"cancelled"`
	JobID     string `json:"job_id"`
}

// InboxItem represents a discovered work awaiting review or action in the inbox.
type InboxItem struct {
	ID                string              `json:"id"`
	DatasetID         string              `json:"dataset_id"`
	SubscriptionID    string              `json:"subscription_id"`
	SubscriptionLabel string              `json:"subscription_label"`
	Site              string              `json:"site"`
	Kind              string              `json:"kind"` // post | work | eh_gallery
	WorkID            string              `json:"work_id"`
	CanonicalURL      string              `json:"canonical_url"`
	Title             string              `json:"title"`
	Author            string              `json:"author"`
	PreviewURL        string              `json:"preview_url"`
	Width             int                 `json:"width"`
	Height            int                 `json:"height"`
	FileExt           string              `json:"file_ext"`
	FileSize          int64               `json:"file_size"`
	Rating            string              `json:"rating"`
	Score             int                 `json:"score"`
	MediaCount        int                 `json:"media_count"`
	Downloadable      bool                `json:"downloadable"`
	UnavailableReason string              `json:"unavailable_reason"`
	SourceURL         string              `json:"source_url"`
	Tags              map[string][]string `json:"tags"`
	PublishedAt       *int64              `json:"published_at"`
	Status            string              `json:"status"`      // pending | queued | collected | ignored
	LocalState        string              `json:"local_state"` // none | in_library | in_dataset
	LocalAssetID      *string             `json:"local_asset_id"`
	CrawlBatchID      *string             `json:"crawl_batch_id"`
	ReusedAssetID     *string             `json:"reused_asset_id"`
	DiscoveredAt      float64             `json:"discovered_at"`
	DecidedAt         *float64            `json:"decided_at"`
	UpdatedAt         float64             `json:"updated_at"`

	// Raw sanitized preview fields stored in SQLite (signed dynamically on GET /inbox).
	rawPreviewURL string
	previewCrop   *[4]int
	imagePages    []int // Original collectible page numbers. nil denotes a contiguous work.
}

// InboxQuery controls pagination and filtering for GET /subscriptions/inbox.
type InboxQuery struct {
	Status         string
	SubscriptionID string
	Site           string
	Cursor         string
	Limit          int
}

// InboxCounts summarizes item totals by status for the inbox tabs.
type InboxCounts struct {
	Pending   int `json:"pending"`
	Queued    int `json:"queued"`
	Collected int `json:"collected"`
	Ignored   int `json:"ignored"`
}

// ListInboxResponse is returned by GET /datasets/{dataset_id}/subscriptions/inbox.
type ListInboxResponse struct {
	Items      []InboxItem `json:"items"`
	NextCursor string      `json:"next_cursor"`
	Total      int         `json:"total"`
	Counts     InboxCounts `json:"counts"`
}

// CollectInboxRequest is the body for POST /datasets/{dataset_id}/subscriptions/inbox/collect.
type CollectInboxRequest struct {
	ItemIDs []string `json:"item_ids"`
}

// CollectInboxResponse is returned by POST /datasets/{dataset_id}/subscriptions/inbox/collect.
type CollectInboxResponse struct {
	BatchID      *string  `json:"batch_id"`
	QueuedCount  int      `json:"queued_count"`
	ReusedCount  int      `json:"reused_count"`
	SkippedCount int      `json:"skipped_count"`
	ItemIDs      []string `json:"item_ids"`
}

// InboxDecisionRequest is the body for POST /datasets/{dataset_id}/subscriptions/inbox/decision.
type InboxDecisionRequest struct {
	ItemIDs []string `json:"item_ids"`
	Action  string   `json:"action"` // ignore | restore
}

// InboxDecisionResponse is returned by POST /datasets/{dataset_id}/subscriptions/inbox/decision.
type InboxDecisionResponse struct {
	ChangedCount int      `json:"changed_count"`
	ItemIDs      []string `json:"item_ids"`
}

// SubscriptionRun records one execution of a subscription update check.
type SubscriptionRun struct {
	ID                string   `json:"id"`
	DatasetID         string   `json:"dataset_id"`
	SubscriptionID    *string  `json:"subscription_id"`
	Trigger           string   `json:"trigger"` // manual | startup | resume | baseline | rebaseline
	Status            string   `json:"status"`  // running | ok | partial | auth_required | rate_limited | cancelled | error
	ScannedCount      int      `json:"scanned_count"`
	NewPendingCount   int      `json:"new_pending_count"`
	AlreadyInDataset  int      `json:"already_in_dataset"`
	AlreadyKnownCount int      `json:"already_known_count"`
	ErrorCode         string   `json:"error_code"`
	ErrorMessage      string   `json:"error_message"`
	StartedAt         float64  `json:"started_at"`
	FinishedAt        *float64 `json:"finished_at"`
}

// ListRunsResponse is returned by GET /datasets/{dataset_id}/subscriptions/{sub_id}/runs.
type ListRunsResponse struct {
	Items []SubscriptionRun `json:"items"`
}

var (
	positiveIDRe      = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	closedIDRangeRe   = regexp.MustCompile(`^id:[0-9]+\.\.[0-9]+$`)
	danPoolPathRe     = regexp.MustCompile(`^/pools/([1-9][0-9]{0,19})/?$`)
	danFavGroupPathRe = regexp.MustCompile(`^/favorite_groups/([1-9][0-9]{0,19})/?$`)
	danUserFavPathRe  = regexp.MustCompile(`^/users/([1-9][0-9]{0,19})/favorites/?$`)
	pixivUserPathRe   = regexp.MustCompile(`^/(?:en/)?users/([1-9][0-9]{0,19})(?:/artworks)?/?$`)
	xMediaPathRe      = regexp.MustCompile(`^/([A-Za-z0-9_]{1,15})(?:/media)?/?$`)
	pawUserPathRe     = regexp.MustCompile(`^/([A-Za-z0-9_-]+)/user/([^/]+)/?$`)
	ehGalleryPathRe   = regexp.MustCompile(`(?i)^/g/([1-9][0-9]{0,19})/([0-9a-f]{10})/?$`)
	ehPagePathRe      = regexp.MustCompile(`(?i)^/s/([0-9a-f]{10})/([0-9]+)-([1-9][0-9]*)/?$`)
)

// NormalizedSource holds the validated, credential-free source specification and
// its deterministic canonical key for uniqueness enforcement.
type NormalizedSource struct {
	Site         string
	Kind         string
	CanonicalKey string
	Label        string
	Spec         collect.SourceSpec
}

// DanbooruCheckQuery strips order:* modifiers (such as order:score or
// order:favcount) so incremental checks walk default id DESC without injecting
// id:>N and without consuming the user's Danbooru tag quota.
func DanbooruCheckQuery(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		lower := strings.ToLower(field)
		if strings.HasPrefix(lower, "order:") {
			continue
		}
		out = append(out, field)
	}
	return strings.Join(out, " ")
}

// NormalizeSource validates that a collect.SourceSpec represents a subscribable
// living source, strips any unsafe fields, and computes its canonical_key.
func NormalizeSource(raw collect.SourceSpec, labelOverride string) (NormalizedSource, error) {
	site := strings.ToLower(strings.TrimSpace(raw.Site))
	if site == "x" {
		site = "twitter"
	}
	kind := strings.ToLower(strings.TrimSpace(raw.Kind))
	if kind == "single_work" || kind == "eh_gallery" {
		return NormalizedSource{}, problem(422, "subscription_unsupported_source", "固定作品或单画廊不会产生后续更新，不支持订阅")
	}

	spec := collect.SourceSpec{
		Site:      site,
		Kind:      kind,
		Label:     strings.TrimSpace(raw.Label),
		Badge:     strings.TrimSpace(raw.Badge),
		URL:       strings.TrimSpace(raw.URL),
		Query:     strings.TrimSpace(raw.Query),
		Reference: strings.TrimSpace(raw.Reference),
	}
	if cover, ok := collect.AllowedMediaURL(site, raw.CoverURL); ok {
		spec.CoverURL = cover
	}

	var key string
	var defaultLabel string

	switch site {
	case "danbooru":
		switch kind {
		case "search":
			q := spec.Query
			if q == "" && spec.URL != "" {
				if u, err := parseSafeHTTPURL(spec.URL); err == nil && isDanbooruHost(u.Hostname()) && strings.TrimSuffix(u.Path, "/") == "/posts" {
					q = strings.TrimSpace(u.Query().Get("tags"))
				}
			}
			q = strings.Join(strings.Fields(q), " ")
			if q == "" || len(q) > discovery.MaxDanbooruQueryBytes || !utf8.ValidString(q) || strings.ContainsFunc(q, unicode.IsControl) {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Danbooru 搜索订阅需要有效的标签查询")
			}
			if collect.ClosedDanbooruSearch(q) || isClosedDanbooruQuery(q) {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "固定帖子清单不支持订阅")
			}
			checkQ := DanbooruCheckQuery(q)
			if checkQ == "" {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Danbooru 搜索订阅必须包含非排序条件标签")
			}
			normTerms := normalizeDanbooruKeyTerms(checkQ)
			key = "danbooru:search:" + strings.Join(normTerms, " ")
			spec.ID = key
			spec.Query = q
			spec.Reference = ""
			spec.URL = "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape(q)
			spec.UnitKind = "post"
			spec.DefaultMode = "top_n"
			spec.DefaultTopN = 50
			if spec.Badge == "" {
				spec.Badge = "tag"
			}
			defaultLabel = q

		case "pool", "favorite_group":
			id, err := parseDanbooruCollectionID(kind, spec.Reference, spec.URL)
			if err != nil {
				return NormalizedSource{}, err
			}
			if spec.Reference != "" && spec.URL != "" {
				urlID, err := parseDanbooruCollectionID(kind, "", spec.URL)
				if err != nil || urlID != id {
					return NormalizedSource{}, problem(422, "validation_error", "Danbooru 集合链接与来源 ID 不一致")
				}
			}
			key = "danbooru:" + kind + ":" + id
			spec.ID = key
			spec.Reference = id
			spec.Query = ""
			if kind == "pool" {
				spec.URL = "https://danbooru.donmai.us/pools/" + id
				defaultLabel = "Pool #" + id
				if spec.Badge == "" {
					spec.Badge = "pool"
				}
			} else {
				spec.URL = "https://danbooru.donmai.us/favorite_groups/" + id
				defaultLabel = "收藏分组 #" + id
				if spec.Badge == "" {
					spec.Badge = "group"
				}
			}
			spec.UnitKind = "post"
			spec.DefaultMode = "all"

		case "favorites":
			ref, targetURL, favKey, favLabel, err := normalizeDanbooruFavorites(spec.Reference, spec.URL)
			if err != nil {
				return NormalizedSource{}, err
			}
			if spec.Reference != "" && spec.URL != "" {
				_, _, urlKey, _, err := normalizeDanbooruFavorites("", spec.URL)
				if err != nil || urlKey != favKey {
					return NormalizedSource{}, problem(422, "validation_error", "Danbooru 收藏链接与来源身份不一致")
				}
			}
			key = favKey
			spec.ID = key
			spec.Reference = ref
			spec.Query = ""
			spec.URL = targetURL
			spec.UnitKind = "post"
			spec.DefaultMode = "top_n"
			spec.DefaultTopN = 50
			if spec.Badge == "" {
				spec.Badge = "favorites"
			}
			defaultLabel = favLabel

		default:
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "不支持的 Danbooru 订阅来源类型: "+kind)
		}

	case "pixiv":
		switch kind {
		case "timeline":
			canonical, err := discoverydata.CanonicalTimelineAddress("pixiv", spec.URL)
			if err != nil {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pixiv 画师订阅需要有效的画师作品页地址")
			}
			u, _ := url.Parse(canonical)
			m := pixivUserPathRe.FindStringSubmatch(u.Path)
			if m == nil {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pixiv 画师订阅需要有效的画师主页地址")
			}
			uid := m[1]
			key = "pixiv:timeline:" + uid
			spec.ID = key
			spec.URL = canonical
			spec.Query = ""
			spec.Reference = ""
			spec.UnitKind = "work"
			spec.DefaultMode = "top_n"
			spec.DefaultTopN = 50
			if spec.Badge == "" {
				spec.Badge = "artist"
			}
			defaultLabel = "Pixiv 画师 #" + uid

		case "search":
			target := spec.URL
			if target == "" && spec.Query != "" {
				target = "https://www.pixiv.net/search.php?" + url.Values{"word": {spec.Query}, "s_mode": {"s_tag"}, "order": {"date_d"}}.Encode()
			}
			canonical, err := discoverydata.CanonicalTimelineAddress("pixiv", target)
			if err != nil {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pixiv 搜索订阅需要有效的关键词或搜索地址")
			}
			u, _ := url.Parse(canonical)
			if u.Path != "/search.php" {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pixiv 搜索订阅必须指向标签搜索地址")
			}
			word := strings.TrimSpace(u.Query().Get("word"))
			if word == "" {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pixiv 搜索订阅关键词不能为空")
			}
			key = "pixiv:search:" + strings.ToLower(word)
			spec.ID = key
			spec.URL = canonical
			spec.Query = word
			spec.Reference = ""
			spec.UnitKind = "work"
			spec.DefaultMode = "top_n"
			spec.DefaultTopN = 50
			if spec.Badge == "" {
				spec.Badge = "search"
			}
			defaultLabel = word

		default:
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "不支持的 Pixiv 订阅来源类型: "+kind)
		}

	case "twitter":
		if kind != "timeline" {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "X / Twitter 仅支持账号媒体流订阅")
		}
		target := spec.URL
		if strings.HasPrefix(target, "@") {
			target = "https://x.com/" + strings.TrimPrefix(target, "@") + "/media"
		}
		canonical, err := discoverydata.CanonicalTimelineAddress("twitter", target)
		if err != nil {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "X / Twitter 订阅需要有效的账号媒体流地址")
		}
		u, _ := url.Parse(canonical)
		m := xMediaPathRe.FindStringSubmatch(u.Path)
		if m == nil || collect.IsXReservedHandle(m[1]) {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "X / Twitter 订阅仅支持账号媒体主页，不支持搜索或单帖")
		}
		handle := strings.ToLower(m[1])
		key = "twitter:timeline:" + handle
		spec.ID = key
		spec.URL = "https://x.com/" + handle + "/media"
		spec.Query = ""
		spec.Reference = ""
		spec.UnitKind = "work"
		spec.DefaultMode = "top_n"
		spec.DefaultTopN = 50
		if spec.Badge == "" {
			spec.Badge = "account"
		}
		defaultLabel = "@" + handle

	case "pawchive":
		switch kind {
		case "timeline":
			u, err := parseSafeHTTPURL(spec.URL)
			if err != nil || !isPawchiveHost(u.Hostname()) {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pawchive 创作者订阅需要有效的创作者主页地址")
			}
			m := pawUserPathRe.FindStringSubmatch(u.Path)
			if m == nil || u.RawPath != "" || m[2] == "." || m[2] == ".." || strings.ContainsAny(m[2], "\\?#") || strings.ContainsFunc(m[2], unicode.IsControl) {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pawchive 创作者订阅地址无效")
			}
			svc, uid := strings.ToLower(m[1]), m[2]
			key = "pawchive:timeline:" + svc + ":" + uid
			spec.ID = key
			spec.URL = "https://pawchive.pw/" + svc + "/user/" + url.PathEscape(uid)
			spec.Query = ""
			spec.Reference = ""
			spec.UnitKind = "work"
			spec.DefaultMode = "top_n"
			spec.DefaultTopN = 50
			if spec.Badge == "" {
				spec.Badge = "account"
			}
			defaultLabel = svc + " / " + uid

		case "search":
			target := spec.URL
			if target == "" && spec.Query != "" {
				target = "https://pawchive.pw/posts?" + url.Values{"q": {spec.Query}}.Encode()
			}
			u, err := parseSafeHTTPURL(target)
			if err != nil || !isPawchiveHost(u.Hostname()) || strings.TrimSuffix(u.Path, "/") != "/posts" {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pawchive 搜索订阅需要有效的 /posts 搜索地址")
			}
			q := strings.TrimSpace(u.Query().Get("q"))
			tag := strings.TrimSpace(u.Query().Get("tag"))
			if (q == "" && tag == "") || utf8.RuneCountInString(q) > 500 || strings.ContainsFunc(q, unicode.IsControl) || strings.ContainsFunc(tag, unicode.IsControl) {
				return NormalizedSource{}, problem(422, "subscription_unsupported_source", "Pawchive 搜索订阅需要有效的搜索关键词")
			}
			clean := url.Values{}
			if q != "" {
				clean.Set("q", q)
			}
			if tag != "" {
				clean.Set("tag", tag)
			}
			encoded := clean.Encode()
			key = "pawchive:search:" + strings.ToLower(encoded)
			spec.ID = key
			spec.URL = "https://pawchive.pw/posts?" + encoded
			spec.Query = q
			if spec.Query == "" {
				spec.Query = tag
			}
			spec.Reference = ""
			spec.UnitKind = "work"
			spec.DefaultMode = "top_n"
			spec.DefaultTopN = 50
			if spec.Badge == "" {
				spec.Badge = "search"
			}
			defaultLabel = spec.Query

		default:
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "不支持的 Pawchive 订阅来源类型: "+kind)
		}

	case "exhentai":
		if kind != "eh_search" {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "ExHentai / E-Hentai 仅支持搜索源订阅，单画廊不支持订阅")
		}
		target := spec.URL
		if target == "" && spec.Query != "" {
			target = "https://e-hentai.org/?" + url.Values{"f_search": {spec.Query}}.Encode()
		}
		u, err := parseSafeHTTPURL(target)
		if err != nil {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "EH 搜索订阅地址无效")
		}
		host := normalizeEHHost(u.Hostname())
		if host == "" {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "EH 搜索订阅仅接受 e-hentai.org 或 exhentai.org 地址")
		}
		if ehGalleryPathRe.MatchString(u.Path) || ehPagePathRe.MatchString(u.Path) || (u.Path != "" && u.Path != "/") {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "EH 单画廊或非搜索页不支持订阅，请使用搜索地址")
		}
		params := u.Query()
		fSearch := strings.TrimSpace(params.Get("f_search"))
		if fSearch == "" {
			fSearch = strings.TrimSpace(spec.Query)
		}
		if fSearch == "" || utf8.RuneCountInString(fSearch) > 500 || !utf8.ValidString(fSearch) || strings.ContainsFunc(fSearch, unicode.IsControl) {
			return NormalizedSource{}, problem(422, "subscription_unsupported_source", "EH 搜索订阅需要有效的 f_search 关键词")
		}
		clean := url.Values{}
		clean.Set("f_search", fSearch)
		// Preserve only allowlisted safe search filters; strip pagination/auth params.
		for _, k := range []string{"f_cats", "advsearch", "f_srdd", "f_spf", "f_spt", "f_sh", "f_sto", "f_sfl", "f_sfu", "f_sft"} {
			if v := strings.TrimSpace(params.Get(k)); v != "" && len(v) <= 64 && !strings.ContainsFunc(v, unicode.IsControl) {
				clean.Set(k, v)
			}
		}
		encoded := clean.Encode()
		key = "exhentai:eh_search:" + host + ":" + strings.ToLower(encoded)
		spec.ID = key
		spec.URL = "https://" + host + "/?" + encoded
		spec.Query = fSearch
		spec.Reference = ""
		spec.UnitKind = "work"
		spec.DefaultMode = "all"
		if spec.Badge == "" {
			spec.Badge = "search"
		}
		defaultLabel = fSearch

	default:
		return NormalizedSource{}, problem(422, "subscription_unsupported_source", "不支持的订阅站点: "+site)
	}

	label := strings.TrimSpace(labelOverride)
	if label == "" {
		label = spec.Label
	}
	if label == "" {
		label = defaultLabel
	}
	if utf8.RuneCountInString(label) > 120 {
		label = string([]rune(label)[:120])
	}
	spec.Label = label

	return NormalizedSource{
		Site:         site,
		Kind:         kind,
		CanonicalKey: key,
		Label:        label,
		Spec:         spec,
	}, nil
}

func parseSafeHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Port() != "" || u.Host == "" || u.Opaque != "" {
		return nil, problem(422, "subscription_unsupported_source", "订阅来源地址格式无效")
	}
	return u, nil
}

func isDanbooruHost(host string) bool {
	h := strings.ToLower(host)
	return h == "danbooru.donmai.us" || h == "www.danbooru.donmai.us"
}

func isPawchiveHost(host string) bool {
	h := strings.ToLower(host)
	return h == "pawchive.pw" || h == "www.pawchive.pw" || h == "pawchive.st" || h == "www.pawchive.st"
}

func normalizeEHHost(host string) string {
	switch strings.ToLower(host) {
	case "e-hentai.org", "g.e-hentai.org":
		return "e-hentai.org"
	case "exhentai.org":
		return "exhentai.org"
	default:
		return ""
	}
}

func isClosedDanbooruQuery(q string) bool {
	terms := strings.Fields(strings.ToLower(q))
	if len(terms) == 0 {
		return true
	}
	for _, t := range terms {
		if strings.HasPrefix(t, "md5:") {
			return true
		}
		if closedIDRangeRe.MatchString(t) {
			return true
		}
		if strings.HasPrefix(t, "id:") && !strings.HasPrefix(t, "id:>") && !strings.HasPrefix(t, "id:<") && !strings.Contains(t, "..") {
			return true
		}
	}
	return false
}

func normalizeDanbooruKeyTerms(query string) []string {
	raw := strings.Fields(strings.ToLower(query))
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

func parseDanbooruCollectionID(kind, ref, rawURL string) (string, error) {
	candidate := strings.TrimSpace(ref)
	if candidate == "" {
		candidate = strings.TrimSpace(rawURL)
	}
	if positiveIDRe.MatchString(candidate) {
		return candidate, nil
	}
	u, err := parseSafeHTTPURL(candidate)
	if err != nil || !isDanbooruHost(u.Hostname()) {
		return "", problem(422, "subscription_unsupported_source", "Danbooru 集合订阅需要有效的图池或收藏分组 ID/链接")
	}
	var m []string
	if kind == "pool" {
		m = danPoolPathRe.FindStringSubmatch(u.Path)
	} else {
		m = danFavGroupPathRe.FindStringSubmatch(u.Path)
	}
	if m == nil {
		return "", problem(422, "subscription_unsupported_source", "Danbooru 集合链接路径无效")
	}
	return m[1], nil
}

func normalizeDanbooruFavorites(ref, rawURL string) (normRef, normURL, key, label string, err error) {
	candidate := strings.TrimSpace(ref)
	if candidate == "" {
		candidate = strings.TrimSpace(rawURL)
	}
	if candidate == "" {
		return "", "https://danbooru.donmai.us/favorites", "danbooru:favorites:self", "Danbooru 我的收藏", nil
	}
	if !strings.ContainsAny(candidate, ":/\\?#") {
		if !collect.ValidDanbooruFavoriteName(candidate) {
			return "", "", "", "", problem(422, "subscription_unsupported_source", "Danbooru 收藏用户名无效")
		}
		return candidate, "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape("ordfav:"+candidate),
			"danbooru:favorites:" + strings.ToLower(candidate), candidate + " 的收藏", nil
	}
	u, parseErr := parseSafeHTTPURL(candidate)
	if parseErr != nil || !isDanbooruHost(u.Hostname()) {
		return "", "", "", "", problem(422, "subscription_unsupported_source", "Danbooru 收藏链接无效")
	}
	p := strings.TrimSuffix(u.Path, "/")
	if p == "/favorites" {
		uid := strings.TrimSpace(u.Query().Get("user_id"))
		if uid == "" {
			return "", "https://danbooru.donmai.us/favorites", "danbooru:favorites:self", "Danbooru 我的收藏", nil
		}
		if !positiveIDRe.MatchString(uid) {
			return "", "", "", "", problem(422, "subscription_unsupported_source", "Danbooru 用户收藏 ID 无效")
		}
		target := "https://danbooru.donmai.us/users/" + uid + "/favorites"
		return target, target, "danbooru:favorites:uid:" + uid, "Danbooru 用户 #" + uid + " 收藏", nil
	}
	if m := danUserFavPathRe.FindStringSubmatch(u.Path); m != nil {
		target := "https://danbooru.donmai.us/users/" + m[1] + "/favorites"
		return target, target, "danbooru:favorites:uid:" + m[1], "Danbooru 用户 #" + m[1] + " 收藏", nil
	}
	if p == "/posts" {
		tags := strings.TrimSpace(u.Query().Get("tags"))
		if name, ok := strings.CutPrefix(tags, "ordfav:"); ok && collect.ValidDanbooruFavoriteName(name) {
			return name, "https://danbooru.donmai.us/posts?tags=" + url.QueryEscape("ordfav:"+name),
				"danbooru:favorites:" + strings.ToLower(name), name + " 的收藏", nil
		}
	}
	return "", "", "", "", problem(422, "subscription_unsupported_source", "Danbooru 收藏订阅地址无效")
}

func normalizeCheckLimit(v int) (int, error) {
	if v == 0 {
		return DefaultCheckLimit, nil
	}
	if v < MinCheckLimit || v > MaxCheckLimit {
		return 0, problem(422, "validation_error", fmt.Sprintf("check_limit 必须在 %d 到 %d 之间", MinCheckLimit, MaxCheckLimit))
	}
	return v, nil
}

func parseUint64ID(raw string) (uint64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	return n, err == nil && n > 0
}

func cleanIDList(ids []string, limit int) []string {
	out := make([]string, 0, min(len(ids), max(0, limit)))
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func encodeJSONText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
