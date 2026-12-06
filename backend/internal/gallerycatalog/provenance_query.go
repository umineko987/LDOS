package gallerycatalog

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"ldos/backend/internal/store"
)

const provenanceQueryChunkSize = 500

// AssetProvenance is the indexed SQLite projection of an asset's native sidecar.
// It captures immutable observed source facts and is strictly separate from
// editable training captions (.txt files and dataset_captions).
type AssetProvenance struct {
	AssetID             string   `json:"asset_id"`
	SourceID            string   `json:"source_id"`
	Site                string   `json:"site"`
	WorkID              string   `json:"work_id,omitempty"`
	Page                int      `json:"page,omitempty"`
	SourceURL           string   `json:"source_url,omitempty"`
	UpstreamSourceURL   string   `json:"upstream_source_url,omitempty"`
	Author              string   `json:"author"`
	Title               string   `json:"title,omitempty"`
	Quality             string   `json:"quality"`
	Rating              string   `json:"rating"`
	Score               *int     `json:"score,omitempty"`
	PublishedRaw        string   `json:"published_raw,omitempty"`
	PublishedAt         *int64   `json:"published_at,omitempty"`
	PublishedSource     string   `json:"published_source"`
	PublishedConfidence string   `json:"published_confidence"`
	Artists             []string `json:"artists"`
	Characters          []string `json:"characters"`
	Copyrights          []string `json:"copyrights"`
	Tags                []string `json:"tags"`
	MetaTags            []string `json:"meta_tags"`
	SidecarVersion      string   `json:"sidecar_version,omitempty"`
}

// AuthorCount summarizes how many provenance-covered assets belong to an author.
// Share is computed against CoveredAssets when CoveredAssets > 0.
type AuthorCount struct {
	Author string  `json:"author"`
	Count  int     `json:"count"`
	Share  float64 `json:"share"`
}

// ProvenanceSummary aggregates dataset-level provenance metrics across a set of assets.
type ProvenanceSummary struct {
	TotalAssets       int            `json:"total_assets"`
	CoveredAssets     int            `json:"covered_assets"`
	CoverageRatio     float64        `json:"coverage_ratio"`
	DatedAssets       int            `json:"dated_assets"`
	DateCoverageRatio float64        `json:"date_coverage_ratio"`
	EarliestPublished *int64         `json:"earliest_published_at,omitempty"`
	LatestPublished   *int64         `json:"latest_published_at,omitempty"`
	SiteCounts        map[string]int `json:"site_counts"`
	AuthorCounts      map[string]int `json:"author_counts"`
	TopAuthors        []AuthorCount  `json:"top_authors"`
	RatingCounts      map[string]int `json:"rating_counts"`
	QualityCounts     map[string]int `json:"quality_counts"`
	CalibratedCount   int            `json:"calibrated_count"`
}

// QueryAssetProvenance loads indexed provenance projections for the given asset IDs.
// Missing assets (e.g., local images without native sidecars) are simply omitted
// from the returned map. Queries are chunked to stay well under SQLite variable limits.
func QueryAssetProvenance(ctx context.Context, db *store.Store, assetIDs []string) (map[string]AssetProvenance, error) {
	if db == nil {
		return nil, errors.New("gallerycatalog: store is required")
	}
	ids := nonEmptyUnique(assetIDs)
	out := make(map[string]AssetProvenance, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	const columns = `asset_id,source_id,site,work_id,page,source_url,upstream_source_url,
		author,title,quality,rating,score,published_raw,published_at,published_source,
		published_confidence,artists_json,characters_json,copyrights_json,tags_json,
		meta_tags_json,sidecar_version`
	for start := 0; start < len(ids); start += provenanceQueryChunkSize {
		end := min(start+provenanceQueryChunkSize, len(ids))
		chunk := ids[start:end]
		rows, err := db.QueryRows(ctx,
			"SELECT "+columns+" FROM gallery_asset_provenance WHERE asset_id IN ("+placeholders(len(chunk))+")",
			asArgs(chunk)...,
		)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			p := decodeAssetProvenanceRow(row)
			if p.AssetID != "" {
				out[p.AssetID] = p
			}
		}
	}
	return out, nil
}

// SummarizeAssetProvenance computes dataset-level provenance summary metrics
// (coverage ratio, date range, site/author/rating/quality distributions, calibration
// count) over the unique non-empty assetIDs using the preloaded provenance map.
func SummarizeAssetProvenance(assetIDs []string, byAsset map[string]AssetProvenance) ProvenanceSummary {
	ids := nonEmptyUnique(assetIDs)
	summary := ProvenanceSummary{
		TotalAssets:   len(ids),
		SiteCounts:    map[string]int{},
		AuthorCounts:  map[string]int{},
		TopAuthors:    []AuthorCount{},
		RatingCounts:  map[string]int{},
		QualityCounts: map[string]int{},
	}
	if len(ids) == 0 {
		return summary
	}
	var minTS, maxTS int64
	hasDate := false
	for _, assetID := range ids {
		p, ok := byAsset[assetID]
		if !ok {
			continue
		}
		summary.CoveredAssets++
		if site := strings.TrimSpace(p.Site); site != "" {
			summary.SiteCounts[site]++
		}
		author := strings.TrimSpace(p.Author)
		if author == "" && len(p.Artists) > 0 {
			author = strings.TrimSpace(p.Artists[0])
		}
		if author != "" {
			summary.AuthorCounts[author]++
		}
		if rating := strings.TrimSpace(p.Rating); rating != "" {
			summary.RatingCounts[rating]++
		}
		if quality := strings.TrimSpace(p.Quality); quality != "" {
			summary.QualityCounts[quality]++
		}
		if p.PublishedAt != nil && *p.PublishedAt > 0 {
			ts := *p.PublishedAt
			summary.DatedAssets++
			if !hasDate {
				minTS, maxTS = ts, ts
				hasDate = true
			} else {
				if ts < minTS {
					minTS = ts
				}
				if ts > maxTS {
					maxTS = ts
				}
			}
		}
		if p.PublishedSource == "pixiv_id_estimated" {
			summary.CalibratedCount++
		}
	}
	summary.CoverageRatio = float64(summary.CoveredAssets) / float64(summary.TotalAssets)
	summary.DateCoverageRatio = float64(summary.DatedAssets) / float64(summary.TotalAssets)
	if hasDate {
		earliest, latest := minTS, maxTS
		summary.EarliestPublished = &earliest
		summary.LatestPublished = &latest
	}
	if len(summary.AuthorCounts) > 0 {
		summary.TopAuthors = make([]AuthorCount, 0, len(summary.AuthorCounts))
		for author, count := range summary.AuthorCounts {
			share := 0.0
			if summary.CoveredAssets > 0 {
				share = float64(count) / float64(summary.CoveredAssets)
			}
			summary.TopAuthors = append(summary.TopAuthors, AuthorCount{
				Author: author,
				Count:  count,
				Share:  share,
			})
		}
		sort.Slice(summary.TopAuthors, func(i, j int) bool {
			if summary.TopAuthors[i].Count != summary.TopAuthors[j].Count {
				return summary.TopAuthors[i].Count > summary.TopAuthors[j].Count
			}
			return summary.TopAuthors[i].Author < summary.TopAuthors[j].Author
		})
	}
	return summary
}

// QueryAssetProvenanceSummary loads per-asset provenance projections and computes
// their aggregate dataset summary in a single helper call.
func QueryAssetProvenanceSummary(ctx context.Context, db *store.Store, assetIDs []string) (map[string]AssetProvenance, ProvenanceSummary, error) {
	byAsset, err := QueryAssetProvenance(ctx, db, assetIDs)
	if err != nil {
		return nil, ProvenanceSummary{}, err
	}
	return byAsset, SummarizeAssetProvenance(assetIDs, byAsset), nil
}

// AssetProvenance returns indexed provenance projections for the requested asset IDs.
func (s *Service) AssetProvenance(ctx context.Context, assetIDs []string) (map[string]AssetProvenance, error) {
	return QueryAssetProvenance(ctx, s.db, assetIDs)
}

// AssetProvenanceSummary returns per-asset provenance projections plus aggregate summary stats.
func (s *Service) AssetProvenanceSummary(ctx context.Context, assetIDs []string) (map[string]AssetProvenance, ProvenanceSummary, error) {
	return QueryAssetProvenanceSummary(ctx, s.db, assetIDs)
}

func nonEmptyUnique(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func decodeAssetProvenanceRow(row Row) AssetProvenance {
	return AssetProvenance{
		AssetID:             str(row, "asset_id"),
		SourceID:            str(row, "source_id"),
		Site:                str(row, "site"),
		WorkID:              str(row, "work_id"),
		Page:                int(num(row, "page")),
		SourceURL:           str(row, "source_url"),
		UpstreamSourceURL:   str(row, "upstream_source_url"),
		Author:              str(row, "author"),
		Title:               str(row, "title"),
		Quality:             str(row, "quality"),
		Rating:              str(row, "rating"),
		Score:               nullableIntPtr(row["score"]),
		PublishedRaw:        str(row, "published_raw"),
		PublishedAt:         nullableInt64Ptr(row["published_at"]),
		PublishedSource:     str(row, "published_source"),
		PublishedConfidence: str(row, "published_confidence"),
		Artists:             decodeStringSlice(str(row, "artists_json")),
		Characters:          decodeStringSlice(str(row, "characters_json")),
		Copyrights:          decodeStringSlice(str(row, "copyrights_json")),
		Tags:                decodeStringSlice(str(row, "tags_json")),
		MetaTags:            decodeStringSlice(str(row, "meta_tags_json")),
		SidecarVersion:      str(row, "sidecar_version"),
	}
}

func decodeStringSlice(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "[]" || s == "null" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func nullableIntPtr(v any) *int {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case int64:
		n := int(x)
		return &n
	case int:
		n := x
		return &n
	case float64:
		n := int(x)
		return &n
	}
	return nil
}

func nullableInt64Ptr(v any) *int64 {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case int64:
		n := x
		return &n
	case int:
		n := int64(x)
		return &n
	case float64:
		n := int64(x)
		return &n
	}
	return nil
}
