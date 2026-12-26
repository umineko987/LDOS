// Package inspection combines existing local evidence for the dataset panel.
package inspection

import (
	"context"
	"net/http"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/apijson"
	"ldos/backend/internal/atlas"
	"ldos/backend/internal/captions"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/datasetstages"
)

type Service struct {
	Datasets *datasets.Service
	Captions *captions.Service
	Stages   *datasetstages.Service
	Atlas    *atlas.Service
}

type Result struct {
	datasets.LocalInspection
	OutputCount        int                        `json:"output_count"`
	SizesKnown         int                        `json:"sizes_known"`
	TagsRead           int                        `json:"tags_read"`
	ScoreCoverageKnown bool                       `json:"score_coverage_known"`
	AtlasStatus        string                     `json:"atlas_status"`
	AtlasLens          string                     `json:"atlas_lens"`
	Groups             []datasets.InspectionGroup `json:"groups"`
}

func (s Service) Register(mux *http.ServeMux) {
	apijson.Bind(mux, "GET /api/v1/datasets/{dataset_id}/inspection", func(r *http.Request) (any, error) {
		return s.Inspect(r.Context(), r.PathValue("dataset_id"), r.URL.Query().Get("lens"))
	})
}

func (s Service) Inspect(ctx context.Context, id, lens string) (Result, error) {
	autoLens := lens == ""
	if autoLens {
		lens = "content"
	}
	if lens != "content" && lens != "style" {
		return Result{}, aigateway.Invalid("lens")
	}
	local, err := s.Datasets.Inspection(ctx, id)
	if err != nil {
		return Result{}, err
	}
	r := Result{LocalInspection: local, OutputCount: len(local.Survivors), AtlasStatus: "none", AtlasLens: lens, Groups: local.Exclusions}
	ids := make([]string, 0, len(local.Survivors))
	eligible := make(map[string]bool, len(local.Survivors))
	low := datasets.NewInspectionGroup("low_resolution", "")
	imgConflict := datasets.NewInspectionGroup("image_conflict", "")
	untagged := datasets.NewInspectionGroup("untagged", "")
	scored := datasets.NewInspectionGroup("scored_only", "")
	unreadable := datasets.NewInspectionGroup("tags_unavailable", "")
	outliers := datasets.NewInspectionGroup("outlier", "atlas")
	for _, m := range local.Survivors {
		a := aigateway.Text(m["asset_id"])
		ids = append(ids, a)
		eligible[a] = true
		if m["image_conflict"] == true {
			imgConflict.Add(a)
			continue
		}
		if short := min(aigateway.Int(m["width"]), aigateway.Int(m["height"])); short > 0 {
			r.SizesKnown++
			if short < 768 {
				low.Add(a)
			}
		}
	}
	var covered map[string]bool
	if s.Stages != nil && len(ids) > 0 {
		covered, _ = s.Stages.CachedCoverage(ctx, id)
	}
	r.ScoreCoverageKnown = covered != nil
	if s.Captions == nil {
		for _, aid := range ids {
			unreadable.Add(aid)
		}
	} else {
		for start := 0; start < len(ids); start += 2000 {
			batch := ids[start:min(len(ids), start+2000)]
			rows, err := s.Captions.DatasetTags(ctx, id, batch)
			if err != nil {
				if ctx.Err() != nil {
					return Result{}, ctx.Err()
				}
				for _, aid := range batch {
					unreadable.Add(aid)
				}
				continue
			}
			byID := map[string]captions.Row{}
			for _, row := range rows {
				byID[aigateway.Text(row["asset_id"])] = row
			}
			for _, aid := range batch {
				row := byID[aid]
				tags, ok := readableTags(row)
				if !ok {
					unreadable.Add(aid)
					continue
				}
				r.TagsRead++
				if len(tags) == 0 {
					untagged.Add(aid)
					if covered[aid] {
						scored.Add(aid)
					}
				}
			}
		}
	}
	if s.Atlas != nil {
		var found []string
		found, r.AtlasStatus = s.Atlas.InspectionOutliers(ctx, id, lens)
		if autoLens && r.AtlasStatus == "none" {
			if style, status := s.Atlas.InspectionOutliers(ctx, id, atlas.LensStyle); status != "none" {
				found, r.AtlasStatus, r.AtlasLens = style, status, atlas.LensStyle
			}
		}
		for _, aid := range found {
			if eligible[aid] {
				outliers.Add(aid)
			}
		}
	}
	for _, g := range []*datasets.InspectionGroup{imgConflict, untagged, low, scored, outliers, unreadable} {
		if g.Count > 0 {
			r.Groups = append(r.Groups, *g)
		}
	}
	return r, ctx.Err()
}

// A conflicted or unreadable sidecar is not evidence of an untagged image.
func readableTags(row captions.Row) ([]string, bool) {
	switch row["state"] {
	case "normal", "blank", "missing":
		tags, ok := row["tags"].([]string)
		return tags, ok
	default:
		return nil, false
	}
}
