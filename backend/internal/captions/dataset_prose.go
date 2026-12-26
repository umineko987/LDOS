package captions

import (
	"context"
	"strings"
)

// StudioProse reads one private or inherited value. The caller first checks
// export-stage membership. Never pass sidecar names, paths or IDs upstream.
func (s *Service) StudioProse(ctx context.Context, id, asset, version string) (string, error) {
	rows, err := s.readForOwner(ctx, captionOwner{id: id, prose: true}, []string{asset})
	if err != nil {
		return "", err
	}
	a := rows[asset]
	if version == "" || version != a.DiskVersion || a.State != "normal" || strings.TrimSpace(TextValue(a.Content)) == "" {
		return "", Fail(409, "caption_version_conflict", "描述已变动或为空，请刷新后重试")
	}
	return *a.Content, nil
}

type ProseChange struct {
	AssetID  string `json:"asset_id"`
	Expected string `json:"expected_version"`
	Text     string `json:"text"`
}

// ApplyRewrites is deliberately dataset-only. All accepted changes share
// one ordinary overlay journal. Dropped members and stale rows are isolated.
func (s *Service) ApplyRewrites(ctx context.Context, id string, changes []ProseChange) (Row, error) {
	owner := captionOwner{id: id, prose: true}
	ids := make([]string, 0, len(changes))
	versions := make(map[string]string, len(changes))
	replacement := make(map[string]string, len(changes))
	for _, change := range changes {
		if versions[change.AssetID] != "" || change.Expected == "" || len(change.Expected) > 128 || !validProse(change.Text) || strings.TrimSpace(change.Text) == "" {
			return nil, Fail(422, "invalid_prose", "请检查描述与版本，每张图片只可提交一次")
		}
		ids = append(ids, change.AssetID)
		versions[change.AssetID] = change.Expected
		replacement[change.AssetID] = change.Text
	}
	if e := ValidateIDs(ids, 1, 50000); e != nil {
		return nil, e
	}
	ctx, done, e := s.begin(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	return withCaptionOwner(ctx, s, owner, func(ctx context.Context) (Row, error) {
		_, members, e := s.selectForOwner(ctx, owner, nil)
		if e != nil {
			return nil, e
		}
		active := make(map[string]bool, len(members))
		for _, a := range members {
			active[a] = true
		}
		eligible := make([]string, 0, len(ids))
		var removed []Row
		for _, a := range ids {
			if active[a] {
				eligible = append(eligible, a)
			} else {
				removed = append(removed, Row{"asset_id": a, "reason": "caption_asset_not_in_stage"})
			}
		}
		p, e := s.makePlan(ctx, owner, eligible, func(a string, before []string) []string {
			if len(before) == 0 || strings.TrimSpace(before[0]) == "" {
				return before
			}
			return owner.parts(replacement[a])
		}, versions)
		if e != nil {
			return nil, e
		}
		p.total = len(ids)
		p.reportAll = true
		p.skipped = append(p.skipped, removed...)
		return s.execute(ctx, owner, p, "ops", Row{"action": "rewrite", "asset_count": len(ids)}, false, 0)
	})
}
