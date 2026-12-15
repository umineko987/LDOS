package knowledge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"ldos/backend/internal/downloads"
	"ldos/backend/internal/redaction"
)

const (
	defaultManifestURL = "https://github.com/umineko987/LDOS/releases/download/knowledge/manifest.json"
	checkInterval      = 7 * 24 * time.Hour
	maxManifestBytes   = 64 << 10
	ldosVersion        = "0.1.5" // desktop/package.json, checked by the release contract test
)

type packManifest struct {
	Version           string    `json:"version"`
	SchemaVersion     int       `json:"schema_version"`
	PublishedAt       time.Time `json:"published_at"`
	URL               string    `json:"url"`
	SHA256            string    `json:"sha256"`
	CompressedBytes   int64     `json:"compressed_bytes"`
	UncompressedBytes int64     `json:"uncompressed_bytes"`
	EntityCount       int       `json:"entity_count"`
	TagCount          int       `json:"tag_count"`
	MinVersion        string    `json:"min_ldos_version"`
}

func manifestURL() string {
	if u := strings.TrimSpace(os.Getenv("LDOS_KNOWLEDGE_PACK_MANIFEST_URL")); u != "" {
		return u
	}
	return defaultManifestURL
}

func compatibleVersion(minimum string) bool {
	want := strings.Split(strings.TrimPrefix(minimum, "v"), ".")
	if len(want) != 3 {
		return false
	}
	cmp := 0
	for i, part := range strings.Split(ldosVersion, ".") {
		current, _ := strconv.ParseUint(part, 10, 32)
		min, err := strconv.ParseUint(want[i], 10, 32)
		if err != nil {
			return false
		}
		if cmp == 0 {
			cmp = int(current) - int(min)
		}
	}
	return cmp >= 0
}

func fetchManifest(ctx context.Context, client *http.Client) (*packManifest, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL(), nil)
	if err != nil || req.URL.User != nil || req.URL.Hostname() == "" || (req.URL.Scheme != "https" && req.URL.Scheme != "http") {
		return nil, errors.New("无效的词库清单地址")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载词库清单失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载词库清单失败 (HTTP %d)", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	m := &packManifest{EntityCount: -1, TagCount: -1}
	if err != nil || len(body) > maxManifestBytes || json.Unmarshal(body, m) != nil ||
		strings.TrimSpace(m.Version) == "" || m.PublishedAt.IsZero() || m.TagCount < 0 || m.EntityCount < 0 ||
		m.CompressedBytes <= 0 || m.CompressedBytes > maxPackDownloadBytes || m.UncompressedBytes <= 0 || m.UncompressedBytes > maxPackDownloadBytes {
		return nil, errors.New("词库清单不完整或文件大小无效")
	}
	if m.SchemaVersion != PackSchemaVersion {
		return nil, fmt.Errorf("不支持词库格式 %d，请升级 LDOS", m.SchemaVersion)
	}
	if !compatibleVersion(m.MinVersion) {
		return nil, fmt.Errorf("该词库需要 LDOS %s 或更高版本", m.MinVersion)
	}
	if _, err := hex.DecodeString(m.SHA256); err != nil || len(m.SHA256) != 64 {
		return nil, errors.New("词库清单缺少有效的 SHA-256")
	}
	m.SHA256 = strings.ToLower(m.SHA256)
	u, err := url.Parse(m.URL)
	if err != nil || m.URL == "" {
		return nil, errors.New("词库清单中的下载地址无效")
	}
	// Relative assets live next to the published manifest, even when a CDN
	// redirects the request to a temporary signed object URL.
	u = req.URL.ResolveReference(u)
	if u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && !(u.Scheme == "http" && req.URL.Scheme == "http")) {
		return nil, errors.New("词库清单中的下载地址无效")
	}
	m.URL = u.String()
	return m, nil
}

func (s *Service) checkForUpdate(ctx context.Context, automatic bool) error {
	if direct, _, _ := s.officialPackConfig(); direct != "" {
		// Direct URL overrides are pinned, with optional version and digest.
		return nil
	}
	// Claim the cooldown before contacting the server. Failed startup checks
	// retain the last known version and do not generate jobs or notifications.
	now := s.now().Unix()
	res, err := s.cache.db.ExecContext(ctx, `INSERT INTO pack_check (id, attempted_at) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET attempted_at = excluded.attempted_at
		WHERE NOT ? OR attempted_at <= ? OR attempted_at > ?`, now, automatic, now-int64(checkInterval.Seconds()), now)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	env, err := s.downloads.Resolve(ctx, "knowledge-check-"+rand.Text(), downloads.Overrides{})
	if err != nil {
		return err
	}
	defer s.downloads.Release(context.WithoutCancel(ctx), env)
	client, err := s.packHTTPClient(env)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	m, err := fetchManifest(ctx, client)
	if err != nil {
		return err
	}
	_, err = s.cache.db.ExecContext(ctx, `UPDATE pack_check SET version = ? WHERE id = 1 AND attempted_at = ?`, m.Version, now)
	return err
}

func (s *Service) CheckForUpdate(ctx context.Context) (Status, error) {
	if err := s.checkForUpdate(ctx, false); err != nil {
		return Status{}, failure(http.StatusBadGateway, "knowledge_manifest_failed", redaction.Text(err.Error(), 400))
	}
	return s.Status(ctx), nil
}
