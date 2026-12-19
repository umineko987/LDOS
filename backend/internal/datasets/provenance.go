package datasets

import (
	"context"

	"ldos/backend/internal/gallerycatalog"
)

// Provenance returns indexed source-provenance projections for active
// export-stage members of the dataset together with aggregate summary metrics.
func (s *Service) Provenance(ctx context.Context, id string) (Record, error) {
	if err := s.Require(ctx, id); err != nil {
		return nil, err
	}
	members, err := s.StageInput(ctx, id, "export")
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(members))
	for _, member := range members {
		if assetID := str(member["asset_id"]); assetID != "" {
			ids = append(ids, assetID)
		}
	}
	byAsset, summary, err := gallerycatalog.QueryAssetProvenanceSummary(ctx, s.deps.Store, ids)
	if err != nil {
		return nil, err
	}
	items := make([]gallerycatalog.AssetProvenance, 0, len(byAsset))
	seen := make(map[string]bool, len(byAsset))
	for _, assetID := range ids {
		if seen[assetID] {
			continue
		}
		if prov, ok := byAsset[assetID]; ok {
			seen[assetID] = true
			items = append(items, prov)
		}
	}
	return Record{
		"dataset_id": id,
		"items":      items,
		"by_asset":   byAsset,
		"summary": Record{
			"total_members":         summary.TotalAssets,
			"with_provenance":       summary.CoveredAssets,
			"coverage_ratio":        summary.CoverageRatio,
			"dated_members":         summary.DatedAssets,
			"date_coverage_ratio":   summary.DateCoverageRatio,
			"calibrated_count":      summary.CalibratedCount,
			"sites":                 summary.SiteCounts,
			"authors":               summary.AuthorCounts,
			"top_authors":           summary.TopAuthors,
			"rating_counts":         summary.RatingCounts,
			"quality_counts":        summary.QualityCounts,
			"earliest_published_at": summary.EarliestPublished,
			"latest_published_at":   summary.LatestPublished,
		},
	}, nil
}
