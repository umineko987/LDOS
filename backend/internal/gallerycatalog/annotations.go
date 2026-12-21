package gallerycatalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"ldos/backend/internal/store"
)

type annotationTrack struct {
	prefix, extension string
}

var (
	tagsTrack  = annotationTrack{"txt", ".txt"}
	proseTrack = annotationTrack{"prose", ".caption"}
)

func selectTrack(name string) (annotationTrack, error) {
	switch name {
	case "tags":
		return tagsTrack, nil
	case "prose":
		return proseTrack, nil
	default:
		return annotationTrack{}, failure("invalid_annotation_track", 422)
	}
}

func (s *Service) GetAnnotation(ctx context.Context, assetID string) (Row, error) {
	row, err := s.GetAnnotationSnapshot(ctx, assetID)
	delete(row, "bom")
	delete(row, "target_path")
	return row, err
}

// GetAnnotationSnapshot exposes the path and BOM metadata only to trusted caption consumers.
func (s *Service) GetAnnotationSnapshot(ctx context.Context, assetID string) (Row, error) {
	return s.trackSnapshot(ctx, assetID, tagsTrack, nil)
}

func (s *Service) trackSnapshot(ctx context.Context, assetID string, track annotationTrack, pairs *AnnotationPairs) (Row, error) {
	a, e := s.GetImage(ctx, assetID)
	if e != nil {
		return nil, e
	}
	release, e := s.LockSources(ctx, str(a, "source_id"))
	if e != nil {
		return nil, e
	}
	defer release()
	return s.annotationSnapshotLocked(ctx, assetID, track, pairs)
}

func (s *Service) annotationSnapshotLocked(ctx context.Context, assetID string, track annotationTrack, pairs *AnnotationPairs) (Row, error) {
	a, e := s.GetImage(ctx, assetID)
	if e != nil {
		return nil, e
	}
	if str(a, "lifecycle_state") != "active" {
		return nil, failure("asset_not_active", 409)
	}
	root, e := s.OpenSource(ctx, str(a, "source_id"))
	if e != nil {
		return nil, e
	}
	defer root.Close()
	image := str(a, "relative_path")
	var conflict bool
	if pairs == nil {
		conflict, e = root.hasCaptionPeer(image)
	} else {
		var unique bool
		unique, e = pairs.Unique(root, image)
		conflict = !unique
	}
	if e != nil {
		return nil, wrapIO(e, "txt_io_error")
	}
	bytes, disk, _, e := root.ReadVersion(track.relativePath(image), 8<<20)
	if e != nil {
		return nil, wrapIO(e, "txt_io_error")
	}
	state := captionState(bytes, bytes != nil, true, conflict || str(a, track.prefix+"_state") == "pair_conflict")
	var content any
	if state == "normal" || state == "blank" {
		content, _ = decodeCaption(bytes)
	}
	row := Row{"asset_id": assetID, "txt_state": state, "content": content, "txt_version": num(a, track.prefix+"_version"), "disk_version": disk, "bom": strings.HasPrefix(string(bytes), "\ufeff")}
	row["target_path"] = filepath.Join(root.path, track.relativePath(image))
	return row, nil
}
func (s *Service) ReadAnnotations(ctx context.Context, assetIDs []string) (map[string]Row, error) {
	rows, err := s.ReadTrackAnnotations(ctx, assetIDs, "tags")
	for _, row := range rows {
		delete(row, "bom")
		delete(row, "target_path")
	}
	return rows, err
}

// ReadTrackAnnotations keeps the caption consumer's txt_* keys for both tracks.
func (s *Service) ReadTrackAnnotations(ctx context.Context, assetIDs []string, track string) (map[string]Row, error) {
	selected, err := selectTrack(track)
	if err != nil {
		return nil, err
	}
	if len(assetIDs) > 2000 {
		return nil, failure("invalid_asset_ids", 422)
	}
	out := map[string]Row{}
	var pairs AnnotationPairs
	for _, aid := range assetIDs {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		a, e := s.trackSnapshot(ctx, aid, selected, &pairs)
		if e != nil {
			a = Row{"asset_id": aid, "content": nil, "error": errorCode(e)}
		}
		out[aid] = a
	}
	return out, nil
}

type AnnotationWrite struct {
	Track               string // "tags" (default) or "prose"
	ExpectedTxtVersion  int64
	ExpectedDiskVersion string
	ExpectedTargetPath  string
	PreserveBOM         bool
}

func (s *Service) SaveAnnotation(ctx context.Context, assetID, content string, expectedTxtVersion int64, expectedDiskVersion string) (Row, error) {
	return s.WriteAnnotation(ctx, assetID, &content, AnnotationWrite{ExpectedTxtVersion: expectedTxtVersion, ExpectedDiskVersion: expectedDiskVersion})
}
func (s *Service) RemoveAnnotation(ctx context.Context, assetID string, expectedTxtVersion int64, expectedDiskVersion string) (Row, error) {
	return s.WriteAnnotation(ctx, assetID, nil, AnnotationWrite{ExpectedTxtVersion: expectedTxtVersion, ExpectedDiskVersion: expectedDiskVersion})
}

// WriteAnnotation takes nil content to delete a sidecar. Caption batches can retain
// a source BOM explicitly. Both the indexed version and opaque disk version are
// required; an unrelated external edit is never silently overwritten.
func (s *Service) WriteAnnotation(ctx context.Context, assetID string, content *string, opts AnnotationWrite) (Row, error) {
	if opts.Track == "" {
		opts.Track = "tags"
	}
	track, err := selectTrack(opts.Track)
	if err != nil {
		return nil, err
	}
	if opts.ExpectedTxtVersion < 1 || len(opts.ExpectedDiskVersion) != 64 {
		return nil, failure("invalid_annotation_version", 422)
	}
	if content != nil && (!utf8.ValidString(*content) || len([]rune(*content)) > 2<<20) {
		return nil, failure("invalid_annotation_content", 422)
	}
	a, e := s.GetImage(ctx, assetID)
	if e != nil {
		return nil, e
	}
	release, e := s.LockSources(ctx, str(a, "source_id"))
	if e != nil {
		return nil, e
	}
	defer release()
	a, e = s.GetImage(ctx, assetID)
	if e != nil {
		return nil, e
	}
	if str(a, "lifecycle_state") != "active" {
		return nil, failure("asset_not_active", 409)
	}
	if str(a, track.prefix+"_state") == "pair_conflict" {
		return nil, failure("txt_pair_conflict", 409)
	}
	if num(a, track.prefix+"_version") != opts.ExpectedTxtVersion {
		return nil, failure("txt_version_conflict", 409)
	}
	root, e := s.OpenSource(ctx, str(a, "source_id"))
	if e != nil {
		return nil, e
	}
	defer root.Close()
	image := str(a, "relative_path")
	conflict, e := root.hasCaptionPeer(image)
	if e != nil {
		return nil, wrapIO(e, "txt_io_error")
	}
	if conflict {
		return nil, failure("txt_pair_conflict", 409)
	}
	relative := track.relativePath(image)
	// A source can be relinked after the batch verified its preview token.
	if opts.ExpectedTargetPath != "" && filepath.Join(root.path, relative) != opts.ExpectedTargetPath {
		return nil, failure("txt_disk_conflict", 409)
	}
	before, disk, oldStat, e := root.ReadVersion(relative, 8<<20)
	if e != nil {
		return nil, wrapIO(e, "txt_io_error")
	}
	if disk != opts.ExpectedDiskVersion {
		return nil, failure("txt_disk_conflict", 409)
	}
	newDisk := MissingDiskVersion
	newStat := fileIdentity{}
	var bytes []byte
	if content != nil {
		bytes = []byte(*content)
		if opts.PreserveBOM && strings.HasPrefix(string(before), "\ufeff") && !strings.HasPrefix(*content, "\ufeff") {
			bytes = append([]byte("\ufeff"), bytes...)
		}
		if len(bytes) > 8<<20 {
			return nil, failure("invalid_annotation_content", 422)
		}
		newDisk, newStat, e = root.AtomicWrite(relative, bytes, disk)
	} else if before != nil {
		e = root.Remove(relative, &oldStat)
	}
	if e != nil {
		return nil, wrapIO(e, "txt_io_error")
	}
	state := captionState(bytes, content != nil, true, false)
	hash := ""
	if content != nil {
		hash = digest(bytes)
	}
	e = s.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		query := `UPDATE gallery_assets SET txt_relative_path=?,txt_size_bytes=?,txt_modified_ns=?,txt_sha256=?,txt_state=?,txt_version=txt_version+1,updated_at=? WHERE id=? AND txt_version=? AND lifecycle_state='active'`
		if track == proseTrack {
			query = `UPDATE gallery_assets SET prose_relative_path=?,prose_size_bytes=?,prose_modified_ns=?,prose_sha256=?,prose_state=?,prose_version=prose_version+1,updated_at=? WHERE id=? AND prose_version=? AND lifecycle_state='active'`
		}
		result, e := tx.ExecContext(ctx, query, relative, newStat.Size, newStat.Modified, hash, state, now(), assetID, opts.ExpectedTxtVersion)
		if e = checkRows(result, e, "txt_version_conflict"); e != nil {
			return e
		}
		if track == tagsTrack {
			updated, e := store.QueryRowTx(ctx, tx, "SELECT * FROM gallery_assets WHERE id=?", assetID)
			if e != nil {
				return e
			}
			txt, _ := decodeCaption(bytes)
			if e = refreshFTSTx(ctx, tx, updated, txt); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, "UPDATE gallery_sources SET annotation_version=annotation_version+1,indexed_version=indexed_version+1,updated_at=? WHERE id=?", now(), a["source_id"])
		return e
	})
	if e != nil {
		// Roll back only the inode/version this operation published. If a foreign
		// writer replaced it, report recovery rather than destroy their data.
		var rollback error
		if before == nil {
			if content != nil {
				rollback = root.Remove(relative, &newStat)
			}
		} else {
			_, _, rollback = root.AtomicWrite(relative, before, newDisk)
		}
		if rollback != nil {
			return nil, &Error{Code: "annotation_recovery_required", Status: 500, Cause: errors.Join(e, rollback)}
		}
		return nil, e
	}
	row, err := s.annotationSnapshotLocked(ctx, assetID, track, nil)
	delete(row, "bom")
	delete(row, "target_path")
	return row, err
}
