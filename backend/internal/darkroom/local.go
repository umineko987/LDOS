package darkroom

import (
	"context"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

type Target struct {
	AssetID        string `json:"asset_id"`
	Revision       int64  `json:"revision"`
	ContentVersion int64  `json:"content_version"`
}

func (t Target) validate() error {
	if t.AssetID == "" || len(t.AssetID) > 200 || t.Revision < 0 || t.ContentVersion < 0 {
		return aigateway.Invalid("image_target")
	}
	return nil
}
func (s *Service) read(ctx context.Context, ds string, t Target) (datasetimages.Snapshot, []byte, error) {
	if e := t.validate(); e != nil {
		return datasetimages.Snapshot{}, nil, e
	}
	base, raw, e := s.Library.Read(ctx, ds, t.AssetID, "")
	if e == nil && (t.Revision != base.Revision || t.ContentVersion != base.ContentVersion) {
		e = datasetimages.ErrConflict
	}
	return base, raw, e
}

type Crop struct {
	Target
	Box imageedit.CropRect `json:"box"`
}
type VersionResult struct {
	VersionID string `json:"version_id"`
}

func (s *Service) Crop(ctx context.Context, ds string, req Crop) (VersionResult, error) {
	ctx, done, e := s.begin(ctx, [2]string{ds, req.AssetID})
	if e != nil {
		return VersionResult{}, e
	}
	defer done()
	base, _, e := s.read(ctx, ds, req.Target)
	if e != nil {
		return VersionResult{}, e
	}
	id, e := s.Library.Crop(ctx, ds, base, req.Box)
	return VersionResult{id}, e
}
