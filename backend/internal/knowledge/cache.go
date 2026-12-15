package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ldos/backend/internal/danboorurate"
	"ldos/backend/internal/redaction"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

const (
	defaultCacheTTL         = 7 * 24 * time.Hour
	maxDanbooruResponseBody = 4 << 20 // 4 MiB
)

const cacheSchemaSQL = `
CREATE TABLE IF NOT EXISTS pack_check (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	attempted_at INTEGER NOT NULL,
	version TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS cache_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	schema_version INTEGER NOT NULL
);
INSERT OR IGNORE INTO cache_meta (id, schema_version) VALUES (1, 1);

CREATE TABLE IF NOT EXISTS cache_entities (
	entity_kind TEXT NOT NULL,
	canonical_tag TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	fetched_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY (entity_kind, canonical_tag)
);
CREATE INDEX IF NOT EXISTS idx_cache_entities_expires ON cache_entities(expires_at);
`

type cacheStore struct {
	path string
	db   *sql.DB
	mu   sync.Mutex
}

func openCacheStore(path string) (*cacheStore, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := ensurePrivateDir(filepath.Dir(abs)); err != nil {
		return nil, err
	}
	if err := secureSQLiteFiles(abs); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", sqliteDSN(abs, false))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(cacheSchemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	_ = secureSQLiteFiles(abs)
	return &cacheStore{path: abs, db: db}, nil
}

func (c *cacheStore) Close() error {
	if c == nil || c.db == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.db.Close()
	_ = secureSQLiteFiles(c.path)
	return err
}

type cachedEntityPayload struct {
	Kind            string   `json:"kind"`
	CanonicalTag    string   `json:"canonical_tag"`
	Found           bool     `json:"found"`
	Copyright       string   `json:"copyright,omitempty"`
	Looks           []string `json:"looks"`
	Outfit          []string `json:"outfit"`
	CoreTags        []string `json:"core_tags"`
	CompositionTags []string `json:"composition_tags"`
	StyleMediumTags []string `json:"style_medium_tags"`
	OtherNames      []string `json:"other_names"`
	DanbooruCount   int      `json:"danbooru_count"`
	BasePriorTier   string   `json:"base_prior_tier"`
	IsBanned        bool     `json:"is_banned"`
	PixivTags       []string `json:"pixiv_tags"`
	URLs            []string `json:"urls"`
	WikiURL         string   `json:"wiki_url,omitempty"`
	WikiExcerpt     string   `json:"wiki_excerpt,omitempty"`
}

type cachedEntityRecord struct {
	Payload   cachedEntityPayload
	FetchedAt int64
	ExpiresAt int64
}

func (c *cacheStore) Put(ctx context.Context, kind, tag string, payload cachedEntityPayload, fetchedAt, expiresAt int64) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.db.ExecContext(
		ctx,
		`INSERT INTO cache_entities (entity_kind, canonical_tag, payload_json, fetched_at, expires_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(entity_kind, canonical_tag) DO UPDATE SET
		   payload_json = excluded.payload_json,
		   fetched_at = excluded.fetched_at,
		   expires_at = excluded.expires_at`,
		kind, tag, string(data), fetchedAt, expiresAt,
	)
	return err
}

func (c *cacheStore) Get(ctx context.Context, kind, tag string) (*cachedEntityRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var raw string
	var fetchedAt, expiresAt int64
	err := c.db.QueryRowContext(
		ctx,
		`SELECT payload_json, fetched_at, expires_at FROM cache_entities WHERE entity_kind = ? AND canonical_tag = ?`,
		kind, tag,
	).Scan(&raw, &fetchedAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var payload cachedEntityPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, nil
	}
	return &cachedEntityRecord{Payload: payload, FetchedAt: fetchedAt, ExpiresAt: expiresAt}, nil
}

func (c *cacheStore) Count(ctx context.Context) int {
	if c == nil || c.db == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var n int
	_ = c.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM cache_entities").Scan(&n)
	return n
}

func (c *cacheStore) LastPackCheckVersion(ctx context.Context) string {
	if c == nil || c.db == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var version string
	_ = c.db.QueryRowContext(ctx, "SELECT version FROM pack_check WHERE id = 1").Scan(&version)
	return version
}

func (c *cacheStore) RecordPackCheck(ctx context.Context, attemptedAt int64, version string) error {
	if c == nil || c.db == nil {
		return errors.New("knowledge cache unavailable")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.db.ExecContext(ctx, `INSERT OR REPLACE INTO pack_check (id, attempted_at, version) VALUES (1, ?, ?)`, attemptedAt, version)
	return err
}

func (c *cacheStore) ClaimPackCheck(ctx context.Context, now int64, automatic bool, cutoff int64) (int64, error) {
	if c == nil || c.db == nil {
		return 0, errors.New("knowledge cache unavailable")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	res, err := c.db.ExecContext(ctx, `INSERT INTO pack_check (id, attempted_at) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET attempted_at = excluded.attempted_at
		WHERE NOT ? OR attempted_at <= ? OR attempted_at > ?`, now, automatic, cutoff, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (c *cacheStore) SetPackCheckVersion(ctx context.Context, version string, attemptedAt int64) error {
	if c == nil || c.db == nil {
		return errors.New("knowledge cache unavailable")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.db.ExecContext(ctx, `UPDATE pack_check SET version = ? WHERE id = 1 AND attempted_at = ?`, version, attemptedAt)
	return err
}

func (c *cacheStore) Search(ctx context.Context, query, kind string, limit int) ([]EntitySearchResult, error) {
	if c == nil || c.db == nil {
		return nil, nil
	}
	qLower := strings.ToLower(strings.TrimSpace(query))
	if qLower == "" {
		return nil, nil
	}
	qNorm := normalizeTag(query)

	c.mu.Lock()
	defer c.mu.Unlock()
	var rows *sql.Rows
	var err error
	if kind != "" {
		rows, err = c.db.QueryContext(ctx, `SELECT payload_json FROM cache_entities WHERE entity_kind = ? ORDER BY fetched_at DESC LIMIT 200`, kind)
	} else {
		rows, err = c.db.QueryContext(ctx, `SELECT payload_json FROM cache_entities ORDER BY fetched_at DESC LIMIT 200`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := []EntitySearchResult{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var p cachedEntityPayload
		if json.Unmarshal([]byte(raw), &p) != nil || !p.Found {
			continue
		}
		matched := strings.Contains(strings.ToLower(p.CanonicalTag), qLower) ||
			(qNorm != "" && strings.Contains(p.CanonicalTag, qNorm)) ||
			strings.Contains(strings.ToLower(p.Copyright), qLower)
		if !matched {
			for _, alias := range p.OtherNames {
				if strings.Contains(strings.ToLower(alias), qLower) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		results = append(results, EntitySearchResult{
			Kind:          p.Kind,
			CanonicalTag:  p.CanonicalTag,
			BaseCharacter: p.CanonicalTag,
			Copyright:     p.Copyright,
			OtherNames:    nonNilStrings(p.OtherNames),
			DanbooruCount: p.DanbooruCount,
			BasePriorTier: p.BasePriorTier,
			IsBanned:      p.IsBanned,
			Source:        "live_cache",
		})
		if len(results) >= limit {
			break
		}
	}
	return results, rows.Err()
}

// RefreshEntity queries live Danbooru JSON endpoints for a character or artist,
// slices /related_tag.json co-occurrence through Tier 1's 8-slot ontology,
// stores the synthesized profile in knowledge_cache.sqlite3 with TTL, and
// returns the merged EntityProfile.
func (s *Service) RefreshEntity(ctx context.Context, kind, rawTag string) (EntityProfile, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if !ValidEntityKind(kind) {
		return EntityProfile{}, validationError("entity kind 必须为 character 或 artist")
	}
	tag := normalizeTag(rawTag)
	if tag == "" || len(tag) > 256 {
		return EntityProfile{}, validationError("entity tag 无效")
	}

	var client *http.Client
	var secrets []string
	if s.opts.DanbooruGETJSON == nil {
		var err error
		client, secrets, err = s.danbooruClient()
		if err != nil {
			return EntityProfile{}, failure(http.StatusUnprocessableEntity, "danbooru_client_failed", redaction.Text(err.Error(), 300, secrets...))
		}
	}
	baseURL := strings.TrimRight(s.danbooruBaseURL(), "/")

	// 1. /tags.json
	tagsPayload, err := s.danbooruGETJSON(ctx, client, baseURL+"/tags.json", url.Values{
		"search[name]": {tag},
		"limit":        {"5"},
	}, secrets)
	if err != nil {
		return EntityProfile{}, err
	}
	canonicalTag := tag
	postCount := 0
	foundAny := false
	if tagRows, ok := tagsPayload.([]any); ok {
		for _, item := range tagRows {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := normalizeTag(asString(m["name"]))
			if name == tag || canonicalTag == tag {
				if name != "" {
					canonicalTag = name
				}
				postCount = asInt(m["post_count"])
				foundAny = true
				if name == tag {
					break
				}
			}
		}
	}

	// 2. /wiki_pages.json (non-fatal if empty or missing)
	otherNames := []string{}
	wikiExcerpt := ""
	wikiURL := ""
	wikiPayload, wikiErr := s.danbooruGETJSON(ctx, client, baseURL+"/wiki_pages.json", url.Values{
		"search[title]": {canonicalTag},
		"limit":         {"5"},
	}, secrets)
	if wikiErr == nil {
		if wikiRows, ok := wikiPayload.([]any); ok {
			for _, item := range wikiRows {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if normalizeTag(asString(m["title"])) != canonicalTag && len(wikiRows) > 1 {
					continue
				}
				if asBool(m["is_deleted"]) {
					continue
				}
				otherNames = appendUniqueStrings(otherNames, asStringSlice(m["other_names"]))
				body := strings.TrimSpace(asString(m["body"]))
				if body != "" {
					wikiExcerpt = truncateRunes(body, 600)
				}
				wikiURL = baseURL + "/wiki_pages/" + url.PathEscape(canonicalTag)
				foundAny = true
				break
			}
		}
	}

	// 3. /related_tag.json?search[query]=<tag>
	relatedPayload, relErr := s.danbooruGETJSON(ctx, client, baseURL+"/related_tag.json", url.Values{
		"search[query]": {canonicalTag},
	}, secrets)
	if relErr != nil && !foundAny {
		return EntityProfile{}, relErr
	}
	relatedEntries := parseRelatedTags(relatedPayload)
	if len(relatedEntries) > 0 {
		foundAny = true
	}

	// Slice co-occurring related tags through Tier 1's 8-slot ontology (+ global personal overrides + fallback).
	looks, outfit, composition, styleMedium, copyrightTag := s.sliceRelatedTagsByOntology(ctx, canonicalTag, relatedEntries)

	// 4. Artist-specific endpoints: /artists.json & /artist_urls.json
	isBanned := false
	urls := []string{}
	pixivTags := []string{}
	if kind == "artist" {
		artistPayload, artistErr := s.danbooruGETJSON(ctx, client, baseURL+"/artists.json", url.Values{
			"search[name]": {canonicalTag},
			"limit":        {"10"},
		}, secrets)
		if artistErr == nil {
			if rows, ok := artistPayload.([]any); ok {
				for _, item := range rows {
					m, ok := item.(map[string]any)
					if !ok {
						continue
					}
					if normalizeTag(asString(m["name"])) != canonicalTag {
						continue
					}
					foundAny = true
					isBanned = asBool(m["is_banned"])
					otherNames = appendUniqueStrings(otherNames, asStringSlice(m["other_names"]))
					if group := strings.TrimSpace(asString(m["group_name"])); group != "" {
						otherNames = appendUniqueStrings(otherNames, []string{group})
					}
					artistID := asInt(m["id"])
					if artistID > 0 {
						urlPayload, urlErr := s.danbooruGETJSON(ctx, client, baseURL+"/artist_urls.json", url.Values{
							"search[artist_id]": {strconv.Itoa(artistID)},
							"limit":             {"100"},
						}, secrets)
						if urlErr == nil {
							if urlRows, ok := urlPayload.([]any); ok {
								for _, rawURL := range urlRows {
									um, ok := rawURL.(map[string]any)
									if !ok {
										continue
									}
									uStr := strings.TrimSpace(asString(um["url"]))
									if uStr == "" {
										continue
									}
									if activeVal, exists := um["is_active"]; exists && !asBool(activeVal) {
										continue
									}
									urls = appendUniqueStringsExact(urls, []string{uStr})
									if strings.Contains(strings.ToLower(uStr), "pixiv.net") {
										pixivTags = appendUniqueStrings(pixivTags, []string{canonicalTag})
									}
								}
							}
						}
					}
					break
				}
			}
		}
	}

	coreTags := appendUniqueStrings(nil, looks)
	if len(coreTags) > 10 {
		coreTags = coreTags[:10]
	}
	payload := cachedEntityPayload{
		Kind:            kind,
		CanonicalTag:    canonicalTag,
		Found:           foundAny,
		Copyright:       copyrightTag,
		Looks:           nonNilStrings(looks),
		Outfit:          nonNilStrings(outfit),
		CoreTags:        nonNilStrings(coreTags),
		CompositionTags: nonNilStrings(composition),
		StyleMediumTags: nonNilStrings(styleMedium),
		OtherNames:      nonNilStrings(otherNames),
		DanbooruCount:   postCount,
		BasePriorTier:   ComputeBasePriorTier(kind, postCount, 0),
		IsBanned:        isBanned,
		PixivTags:       nonNilStrings(pixivTags),
		URLs:            nonNilStrings(urls),
		WikiURL:         wikiURL,
		WikiExcerpt:     wikiExcerpt,
	}

	now := s.now().Unix()
	expiresAt := now + int64(s.cacheTTL().Seconds())
	if s.cache != nil {
		if err := s.cache.Put(ctx, kind, canonicalTag, payload, now, expiresAt); err != nil {
			return EntityProfile{}, failure(http.StatusInternalServerError, "knowledge_cache_write_failed", "写入知识缓存失败: "+err.Error())
		}
	}
	return s.GetEntity(ctx, kind, canonicalTag)
}

type relatedTagEntry struct {
	Name     string
	Category int
	Score    float64
}

func parseRelatedTags(payload any) []relatedTagEntry {
	out := []relatedTagEntry{}
	seen := map[string]bool{}
	add := func(name string, cat int, score float64) {
		norm := normalizeTag(name)
		if norm == "" || seen[norm] {
			return
		}
		seen[norm] = true
		out = append(out, relatedTagEntry{Name: norm, Category: cat, Score: score})
	}
	m, ok := payload.(map[string]any)
	if !ok {
		return out
	}
	// Modern Danbooru format: {"related_tags": [{"tag": {"name": "...", "category": 0}, "cosine_similarity": ...}]}
	if relRows, ok := m["related_tags"].([]any); ok {
		for _, item := range relRows {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			tagObj, _ := row["tag"].(map[string]any)
			name := asString(tagObj["name"])
			cat := asInt(tagObj["category"])
			if name == "" {
				name = asString(row["name"])
				cat = asInt(row["category"])
			}
			score := asFloat(row["overlap_coefficient"])
			if score == 0 {
				score = asFloat(row["cosine_similarity"])
			}
			if score == 0 {
				score = asFloat(row["frequency"])
			}
			add(name, cat, score)
		}
	}
	// Legacy Danbooru format: {"tags": [["long_hair", 0], ...]}
	if tagRows, ok := m["tags"].([]any); ok {
		for _, item := range tagRows {
			pair, ok := item.([]any)
			if !ok || len(pair) == 0 {
				continue
			}
			name := asString(pair[0])
			cat := 0
			if len(pair) > 1 {
				cat = asInt(pair[1])
			}
			add(name, cat, 0)
		}
	}
	return out
}

// sliceRelatedTagsByOntology partitions Danbooru /related_tag.json co-occurrence
// tags through Tier 1's 8-slot ontology (+ Tier 3 overrides + built-in fallback)
// so composition/lighting/anti-pattern tags never contaminate character looks or outfits.
func (s *Service) sliceRelatedTagsByOntology(
	ctx context.Context,
	entityTag string,
	entries []relatedTagEntry,
) (looks, outfit, composition, styleMedium []string, copyrightTag string) {
	generalTags := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Name == entityTag {
			continue
		}
		switch e.Category {
		case 3:
			if copyrightTag == "" {
				copyrightTag = e.Name
			}
		case 0:
			generalTags = append(generalTags, e.Name)
		}
	}
	if len(generalTags) == 0 {
		return nil, nil, nil, nil, copyrightTag
	}
	resolved, err := s.ResolveTags(ctx, ResolveTagsRequest{
		Tags:      generalTags,
		EntityTag: entityTag,
	})
	if err != nil {
		return nil, nil, nil, nil, copyrightTag
	}

	for _, item := range resolved.Items {
		if item.ImageActionHint == ActionExcludeImage {
			continue
		}
		tag := item.CanonicalTag
		if tag == "" || tag == entityTag {
			continue
		}
		switch item.LoraSlot {
		case SlotIdentityPermanent:
			if len(looks) < 25 && !slices.Contains(looks, tag) {
				looks = append(looks, tag)
			}
		case SlotIdentityMutable, SlotAmbiguousAccessory:
			if len(outfit) < 25 && !slices.Contains(outfit, tag) {
				outfit = append(outfit, tag)
			}
		case SlotSceneComposition, SlotEnvironmentLighting, SlotExpressionPose:
			if len(composition) < 20 && !slices.Contains(composition, tag) {
				composition = append(composition, tag)
			}
		case SlotStyleMedium:
			if len(styleMedium) < 20 && !slices.Contains(styleMedium, tag) {
				styleMedium = append(styleMedium, tag)
			}
		case SlotQualityNoiseMeta:
			// Never include meta/watermark noise in entity profiles.
		default:
			// Unclassified co-occurring general tags stay out of looks to avoid
			// accidentally absorbing composition/background traits.
			if len(outfit) < 25 && !slices.Contains(outfit, tag) {
				outfit = append(outfit, tag)
			}
		}
	}
	return looks, outfit, composition, styleMedium, copyrightTag
}

func (s *Service) danbooruClient() (*http.Client, []string, error) {
	if s.opts.DanbooruHTTPClient != nil {
		return s.opts.DanbooruHTTPClient, nil, nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 20 * time.Second
	var secrets []string
	if s.downloads != nil {
		if env, err := s.downloads.ProxySettings(); err == nil && env.Proxy != nil && *env.Proxy != "" {
			secrets = append(secrets, *env.Proxy)
			if parsed, err := url.Parse(*env.Proxy); err == nil {
				transport.Proxy = http.ProxyURL(parsed)
			}
		}
	}
	return &http.Client{Transport: transport, Timeout: 25 * time.Second}, secrets, nil
}

func (s *Service) danbooruGETJSON(ctx context.Context, client *http.Client, endpoint string, params url.Values, secrets []string) (any, error) {
	if s.opts.DanbooruGETJSON != nil {
		payload, err := s.opts.DanbooruGETJSON(ctx, endpoint, params)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var apiErr *Error
			if errors.As(err, &apiErr) {
				return nil, apiErr
			}
			return nil, failure(http.StatusBadGateway, "danbooru_refresh_failed", redaction.Text(err.Error(), 300, secrets...))
		}
		return payload, nil
	}
	if s.danbooruRatePath != "" {
		if err := danboorurate.Wait(ctx, s.danbooruRatePath); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, failure(http.StatusServiceUnavailable, "danbooru_rate_limit_failed", "Danbooru 限流锁不可用: "+redaction.Text(err.Error(), 300, secrets...))
		}
	}
	target := endpoint
	if len(params) > 0 {
		target += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, failure(http.StatusInternalServerError, "danbooru_request_failed", redaction.Text(err.Error(), 300, secrets...))
	}
	req.Header.Set("User-Agent", "ldos-knowledge/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, failure(http.StatusBadGateway, "danbooru_refresh_failed", "请求 Danbooru 失败: "+redaction.Text(err.Error(), 300, secrets...))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests && s.danbooruRatePath != "" {
		_ = danboorurate.Cooldown(ctx, s.danbooruRatePath, resp.Header.Get("Retry-After"))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDanbooruResponseBody+1))
	if err != nil {
		return nil, failure(http.StatusBadGateway, "danbooru_refresh_failed", "读取 Danbooru 响应失败: "+redaction.Text(err.Error(), 300, secrets...))
	}
	if len(body) > maxDanbooruResponseBody {
		return nil, failure(http.StatusBadGateway, "danbooru_refresh_failed", "Danbooru 响应体过大")
	}
	if resp.StatusCode == http.StatusNotFound {
		return []any{}, nil
	}
	if resp.StatusCode >= 400 {
		msg := fmt.Sprintf("Danbooru API 返回 HTTP %d", resp.StatusCode)
		if resp.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(string(body)), "cloudflare") {
			msg = "Danbooru API 遇到 Cloudflare 检查 (HTTP 403)"
		}
		return nil, failure(http.StatusBadGateway, "danbooru_refresh_failed", msg)
	}
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, failure(http.StatusBadGateway, "danbooru_refresh_failed", "Danbooru API 返回了无效 JSON")
	}
	return payload, nil
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(n))
		return i
	default:
		return 0
	}
}

func asFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	default:
		return 0
	}
}

func asBool(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case int:
		return b != 0
	case float64:
		return b != 0
	case string:
		return strings.EqualFold(strings.TrimSpace(b), "true") || strings.TrimSpace(b) == "1"
	default:
		return false
	}
}

func asStringSlice(v any) []string {
	switch list := v.(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s := strings.TrimSpace(asString(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}
