package datasets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"ldos/backend/internal/datasetimages"
)

// errSimulatedCrash is used only by package tests to stop before finalization.
var errSimulatedCrash = errors.New("simulated process interruption")

func waitTick(ctx context.Context) error {
	t := time.NewTimer(time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
func (s *Service) runExport(ctx context.Context, id string) {
	defer s.release(id)
	output, e := s.executeExport(ctx, id)
	if errors.Is(e, errSimulatedCrash) {
		return
	}
	if e == nil {
		_ = s.finishCommittedExport(id, output)
		return
	}
	finalCtx := context.Background()
	status, code := "failed", "copy_io_error"
	var details Record
	var de *Error
	if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
		if s.ctx.Err() != nil {
			status = "interrupted"
			code = "export_interrupted"
		} else {
			status = "cancelled"
			code = ""
		}
	} else if errors.As(e, &de) {
		code = de.Code
		details, _ = de.Details.(Record)
	} else if errors.Is(e, os.ErrPermission) {
		code = "target_not_writable"
	}
	if status == "cancelled" || status == "failed" && code != "copy_io_error" && code != "export_target_exists" {
		_ = s.removeStaging(finalCtx, id)
	}
	_ = s.finishExport(finalCtx, id, status, code, nil, details)
}

type committedExport struct {
	stats Record
	dir   *os.File
}

func (s *Service) finishCommittedExport(id string, output *committedExport) error {
	defer output.dir.Close()
	var details Record
	if register := s.deps.RegisterExport; register != nil {
		// Once the rename is durable, cancellation no longer rolls it back. A
		// service shutdown leaves this in flight for the next startup to retry.
		sourceID, directoryID, err := register(s.ctx, str(output.stats["output_path"]), output.dir)
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		if err != nil {
			warning := "gallery_registration_failed"
			if errorCode(err) == "gallery_scan_failed" {
				warning = "gallery_scan_failed"
			}
			details = Record{"gallery_warning": warning}
		} else {
			details = Record{"gallery_location": Record{"source_id": sourceID, "directory_id": directoryID}}
		}
	}
	return s.finishExport(context.Background(), id, "succeeded", "", output.stats, details)
}

func (s *Service) executeExport(ctx context.Context, id string) (*committedExport, error) {
	row, e := s.exportRow(ctx, id)
	if e != nil {
		return nil, e
	}
	o := object(row["options_json"])
	targetPath := str(row["target_path"])
	folder := str(o["folder_name"])
	if !safeLeaf(folder) {
		return nil, failure(409, "target_path_unsafe", "导出目标无效")
	}
	expectedTarget, e := readIdentity(o["target_identity"])
	if e != nil {
		return nil, e
	}
	if e = verifyDirectory(targetPath, expectedTarget); e != nil {
		return nil, e
	}
	t := now()
	if e = s.exec(ctx, "UPDATE dataset_export_jobs SET status='running',updated_at=?,started_at=COALESCE(started_at,?) WHERE id=?", t, t, id); e != nil {
		return nil, e
	}
	s.publishExport(ctx, id)
	target, e := openDirectory(targetPath)
	if e != nil {
		return nil, e
	}
	defer target.Close()
	actual, e := identity(target)
	if e != nil {
		return nil, e
	}
	if actual != expectedTarget {
		return nil, failure(409, "target_root_changed", "导出目录已变化")
	}
	staging := StagingName(id)
	owned, resumed, e := s.stagingIdentity(ctx, id)
	if e != nil {
		return nil, e
	}
	if resumed {
		actual, err := identityAt(target, staging)
		if err != nil || actual != owned {
			output, recoveryErr := s.openCommittedExport(ctx, target, row, o, owned)
			if recoveryErr != nil {
				return nil, recoveryErr
			}
			if output != nil {
				return output, nil
			}
			if !errors.Is(err, unix.ENOENT) {
				return nil, failure(409, "target_path_changed", "临时目录被替换")
			}
			if e = s.exec(ctx, "UPDATE dataset_export_items SET copy_state='pending',committed_at=NULL WHERE job_id=?", id); e != nil {
				return nil, e
			}
			resumed = false
		}
	}
	if !resumed {
		if e = unix.Mkdirat(int(target.Fd()), staging, 0700); e != nil {
			if errors.Is(e, unix.EEXIST) {
				return nil, failure(409, "target_path_changed", "临时目录名字已被占用")
			}
			return nil, e
		}
		owned, e = identityAt(target, staging)
		if e != nil {
			return nil, e
		}
		if e = target.Sync(); e != nil {
			return nil, e
		}
		if e = s.exportEvent(ctx, id, "staging_created", Record{"name": staging, "identity": owned}); e != nil {
			_ = removeOwned(target, staging, owned)
			return nil, e
		}
	}
	dir, e := openChildDirectory(target, staging)
	if e != nil {
		return nil, e
	}
	defer func() {
		if dir != nil {
			dir.Close()
		}
	}()
	actual, e = identity(dir)
	if e != nil {
		return nil, e
	}
	if actual != owned {
		return nil, failure(409, "target_path_changed", "临时目录已变化")
	}
	items, e := s.exportItems(ctx, id)
	if e != nil {
		return nil, e
	}
	var plan struct {
		Captions map[string]captionSnapshot `json:"captions"`
	}
	planned, e := s.deps.Store.QueryRow(ctx, "SELECT detail_json FROM dataset_export_events WHERE job_id=? AND event_type='planned'", id)
	if e != nil {
		return nil, e
	}
	if json.Unmarshal([]byte(str(planned["detail_json"])), &plan) != nil || len(items) != int(num(row["sample_count"])) {
		return nil, failure(409, "source_changed", "导出清单不完整")
	}
	reader := s.newExportReader(str(row["dataset_id"]), o)
	reader.entityTag = str(o["entity_tag"])
	staged := 0
	for _, item := range items {
		if str(item["copy_state"]) == "staged" {
			staged++
		}
	}
	s.exportProgress(ctx, id, staged, len(items))
	for i, item := range items {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		if e = verifyDirectory(targetPath, expectedTarget); e != nil {
			return nil, e
		}
		if e = verifyOwned(target, staging, owned); e != nil {
			return nil, e
		}
		snap, ok := plan.Captions[str(item["asset_id"])]
		if !ok && o["include_captions"] == true || (snap.Metadata != nil) != (o["include_metadata_jsonl"] == true) {
			return nil, failure(409, "source_changed", "导出清单不完整")
		}
		if str(item["copy_state"]) == "staged" {
			continue
		}
		if resumed {
			for _, name := range []string{str(item["output_relative_path"]), str(item["txt_output_relative_path"]), snap.ProseName} {
				if name != "" {
					if e = removeOutput(dir, name); e != nil {
						return nil, e
					}
				}
			}
		}
		if e = s.copyExportItem(ctx, dir, reader, item, snap); e != nil {
			return nil, e
		}
		staged++
		s.exportProgress(ctx, id, staged, len(items))
		if s.afterItem != nil {
			if e = s.afterItem(id, i+1); e != nil {
				return nil, e
			}
		}
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	expected := map[string]exportFile{}
	for _, item := range items {
		snap := plan.Captions[str(item["asset_id"])]
		if snap.ProseName != "" {
			expected[snap.ProseName] = exportFile{snap.ProseBytes, snap.ProseHash}
		}
		expected[str(item["output_relative_path"])] = exportFile{num(item["image_size_bytes"]), str(item["image_sha256"])}
		if name := str(item["txt_output_relative_path"]); name != "" {
			expected[name] = exportFile{num(item["txt_size_bytes"]), str(item["txt_sha256"])}
		}
	}
	if o["include_metadata_jsonl"] == true {
		if resumed {
			if e = removeOutput(dir, "metadata.jsonl"); e != nil {
				return nil, e
			}
		}
		digest := sha256.New()
		e = writeExportFile(dir, "metadata.jsonl", func(w io.Writer) error {
			encoder := json.NewEncoder(io.MultiWriter(w, digest))
			for _, item := range items {
				if err := ctx.Err(); err != nil {
					return err
				}
				meta := plan.Captions[str(item["asset_id"])].Metadata
				meta.SHA256 = str(item["image_sha256"])
				if err := encoder.Encode(meta); err != nil {
					return err
				}
			}
			return nil
		})
		if e != nil {
			return nil, e
		}
		expected["metadata.jsonl"] = exportFile{num(o["metadata_bytes"]), hex.EncodeToString(digest.Sum(nil))}
	}
	if e = validateTree(ctx, dir, expected); e != nil {
		return nil, e
	}
	if e = dir.Sync(); e != nil {
		return nil, e
	}
	if e = verifyDirectory(targetPath, expectedTarget); e != nil {
		return nil, e
	}
	if e = s.exportEvent(ctx, id, "commit_started", Record{}); e != nil {
		return nil, e
	}
	// Cancellation observed before the atomic rename rolls back. Once rename
	// succeeds, this committed result wins a concurrent cancellation request.
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if e = commitDirectory(target, staging, folder, owned); e != nil {
		if errorCode(e) == "export_target_exists" {
			return nil, failure(409, "export_target_exists", "导出目录里已经有同名文件夹", Record{"output_path": filepath.Join(targetPath, folder)})
		}
		return nil, e
	}
	if s.afterCommit != nil {
		if e = s.afterCommit(id); e != nil {
			return nil, e
		}
	}
	output := &committedExport{stats: exportStats(id, o, row), dir: dir}
	dir = nil // ownership passes through to the gallery handoff
	return output, nil
}

// A surviving final directory with the journaled identity and commit intent
// proves the rename happened. Recovery never recopies or validates its files:
// a user may already have moved or trashed some of the exported images.
func (s *Service) openCommittedExport(ctx context.Context, target *os.File, row, options Record, owned fileIdentity) (*committedExport, error) {
	folder, id := str(options["folder_name"]), str(row["id"])
	dir, err := openChildDirectory(target, folder)
	if err != nil {
		return nil, nil
	}
	committed := false
	defer func() {
		if !committed {
			dir.Close()
		}
	}()
	actual, err := identity(dir)
	if err != nil || actual != owned {
		return nil, err
	}
	event, err := s.deps.Store.QueryRow(ctx, "SELECT event_type FROM dataset_export_events WHERE job_id=? AND event_type IN ('staging_created','commit_started') ORDER BY id DESC LIMIT 1", id)
	if err != nil || str(event["event_type"]) != "commit_started" {
		return nil, err
	}
	// If the process died just after rename, it may not have synced the parent.
	if err = target.Sync(); err != nil {
		return nil, err
	}
	committed = true
	return &committedExport{stats: exportStats(id, options, row), dir: dir}, nil
}

func (s *Service) recoverCommittedExport(ctx context.Context, row Record) (*committedExport, error) {
	owned, present, err := s.stagingIdentity(ctx, str(row["id"]))
	if err != nil || !present {
		return nil, err
	}
	options := object(row["options_json"])
	expected, err := readIdentity(options["target_identity"])
	if err != nil {
		return nil, nil
	}
	target, err := openDirectory(str(row["target_path"]))
	if err != nil {
		return nil, nil
	}
	defer target.Close()
	actual, err := identity(target)
	if err != nil || actual != expected {
		return nil, err
	}
	return s.openCommittedExport(ctx, target, row, options, owned)
}
func exportStats(id string, o, row Record) Record {
	return Record{"export_id": id, "exported": num(row["sample_count"]), "image_bytes": num(row["image_bytes"]), "txt_bytes": num(row["txt_bytes"]), "prose_bytes": num(o["prose_bytes"]), "metadata_bytes": num(o["metadata_bytes"]), "layout": o["layout"], "folder_name": o["folder_name"], "output_path": filepath.Join(str(row["target_path"]), str(o["folder_name"]))}
}
func (s *Service) copyExportItem(ctx context.Context, dir *os.File, reader *exportReader, item Record, snap captionSnapshot) error {
	assetID, sourceID := str(item["asset_id"]), str(item["source_id"])
	changed := failure(409, "source_changed", "来源图片或标注已变化", Record{"asset_id": assetID})
	unlock, e := s.lockSource(ctx, sourceID)
	if e != nil {
		return e
	}
	defer unlock()
	asset, e := s.deps.Store.QueryRow(ctx, "SELECT a.*,src.root_path FROM gallery_assets a JOIN gallery_sources src ON src.id=a.source_id WHERE a.id=?", assetID)
	if e != nil {
		return e
	}
	if asset == nil || str(asset["source_id"]) != sourceID || str(asset["lifecycle_state"]) != "active" || str(asset["relative_path"]) != str(item["source_relative_path"]) || num(asset["content_version"]) != num(item["expected_content_version"]) {
		return changed
	}
	input, e := s.openSource(ctx, sourceID, str(item["source_relative_path"]))
	if e != nil {
		if errorCode(e) == "source_offline" {
			return e
		}
		return changed
	}
	defer input.Close()
	if version := str(item["image_version_id"]); version != "" {
		pinned, err := s.deps.Store.QueryRow(ctx, `SELECT v.base_sha256,v.sha256 FROM dataset_image_versions v JOIN dataset_export_jobs j ON j.dataset_id=v.dataset_id WHERE j.id=? AND v.asset_id=? AND v.id=? AND v.base_content_version=?`, item["job_id"], assetID, version, item["expected_content_version"])
		if err != nil {
			return err
		}
		if pinned == nil || pinned["sha256"] != item["image_sha256"] {
			return changed
		}
		h := sha256.New()
		if _, err = copyContext(ctx, h, input); err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != pinned["base_sha256"] {
			return changed
		}
		input, e = datasetimages.OpenBlob(s.deps.Settings.EffectiveSettingsDir(), str(pinned["sha256"]))
		if e != nil {
			return changed
		}
		defer input.Close()
	}
	before, e := input.Stat()
	if e != nil {
		return e
	}
	if before.Size() != num(item["image_size_bytes"]) {
		return changed
	}
	output, e := createOutput(dir, str(item["output_relative_path"]))
	if e != nil {
		return targetError(e)
	}
	digest := sha256.New()
	copied, copyErr := copyContext(ctx, io.MultiWriter(output, digest), input)
	if copyErr == nil {
		copyErr = output.Sync()
	}
	if copyErr == nil {
		copyErr = verifyOutput(dir, str(item["output_relative_path"]), output)
	}
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	after, e := input.Stat()
	if e != nil {
		return e
	}
	sum := hex.EncodeToString(digest.Sum(nil))
	if copied != num(item["image_size_bytes"]) || after.Size() != before.Size() || after.ModTime() != before.ModTime() || str(item["image_sha256"]) != "" && str(item["image_sha256"]) != sum {
		return changed
	}
	item["image_sha256"] = sum
	c, e := reader.read(ctx, asset, assetID)
	if e != nil {
		return e
	}
	if c.blocker != "" || c.snapshot.Tags != snap.Tags || c.snapshot.Prose != snap.Prose || c.writeTxt != (str(item["txt_output_relative_path"]) != "") || (c.sidecar != "") != (snap.ProseName != "") {
		return changed
	}
	for _, file := range []struct{ name, text, hash string }{
		{str(item["txt_output_relative_path"]), c.txt, str(item["txt_sha256"])},
		{snap.ProseName, c.sidecar, snap.ProseHash},
	} {
		if file.name == "" {
			continue
		}
		if hashBytes([]byte(file.text)) != file.hash {
			return changed
		}
		if e = writeExportFile(dir, file.name, func(w io.Writer) error {
			_, err := io.WriteString(w, file.text)
			return err
		}); e != nil {
			return e
		}
	}
	if e = dir.Sync(); e != nil {
		return e
	}
	// The image and all selected sidecars must be durable before logging progress.
	return s.exec(ctx, "UPDATE dataset_export_items SET copy_state='staged',image_sha256=?,committed_at=? WHERE job_id=? AND asset_id=?", sum, now(), item["job_id"], assetID)
}

func writeExportFile(dir *os.File, name string, write func(io.Writer) error) error {
	f, err := createOutput(dir, name)
	if err != nil {
		return targetError(err)
	}
	if err = write(f); err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = verifyOutput(dir, name, f)
	}
	return errors.Join(err, f.Close())
}
func (s *Service) removeStaging(ctx context.Context, id string) error {
	r, e := s.exportRow(ctx, id)
	if e != nil {
		return e
	}
	owned, exists, e := s.stagingIdentity(ctx, id)
	if e != nil || !exists {
		return e
	}
	target, e := openDirectory(str(r["target_path"]))
	if e != nil {
		return e
	}
	defer target.Close()
	expected, e := readIdentity(object(r["options_json"])["target_identity"])
	if e != nil {
		return e
	}
	actual, e := identity(target)
	if e != nil {
		return e
	}
	if actual != expected {
		return failure(409, "target_root_changed", "导出目录已变化")
	}
	_, e = identityAt(target, StagingName(id))
	if errors.Is(e, unix.ENOENT) {
		return nil
	}
	if e != nil {
		return e
	}
	return removeOwned(target, StagingName(id), owned)
}
