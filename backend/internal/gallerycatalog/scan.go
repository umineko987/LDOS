package gallerycatalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"ldos/backend/internal/activity"
	"ldos/backend/internal/store"
)

func decodeCaption(b []byte) (string, bool) {
	b = []byte(strings.TrimPrefix(string(b), "\ufeff"))
	return string(b), utf8.Valid(b)
}
func captionState(data []byte, exists, readOK, conflict bool) string {
	if conflict {
		return "pair_conflict"
	}
	if !readOK {
		return "io_error"
	}
	if !exists {
		return "missing"
	}
	content, valid := decodeCaption(data)
	if !valid {
		return "invalid_encoding"
	}
	if strings.TrimSpace(content) == "" {
		return "blank"
	}
	return "normal"
}

type scannedAnnotation struct {
	relative, state, hash, content string
	stat                           fileIdentity
}

func scanAnnotation(root *SafeRoot, image string, track annotationTrack, conflict bool) (scannedAnnotation, error) {
	relative := track.relativePath(image)
	data, _, st, err := root.ReadVersion(relative, 8<<20)
	a := scannedAnnotation{relative: relative, stat: st, state: captionState(data, data != nil, err == nil, conflict)}
	if data != nil {
		a.hash = digest(data)
	}
	if track == tagsTrack && a.state == "normal" {
		a.content, _ = decodeCaption(data)
	}
	return a, err
}

func (a scannedAnnotation) changed(prior Row, track annotationTrack) bool {
	prefix := track.prefix + "_"
	return a.stat.Size != num(prior, prefix+"size_bytes") || a.stat.Modified != num(prior, prefix+"modified_ns") ||
		a.hash != str(prior, prefix+"sha256") || a.state != str(prior, prefix+"state")
}
func (s *Service) Scan(ctx context.Context, sourceID string) (Row, error) {
	return s.scan(ctx, sourceID, nil)
}

func (s *Service) scan(ctx context.Context, sourceID string, validate func(context.Context) error) (Row, error) {
	release, e := s.LockSources(ctx, sourceID)
	if e != nil {
		return nil, e
	}
	if validate != nil {
		if e := validate(ctx); e != nil {
			release()
			return nil, e
		}
	}
	stats, e := s.scanTreeLocked(ctx, sourceID, validate, "")
	release()
	if e == nil && !truth(stats, "offline") {
		s.mu.Lock()
		listeners := append([]func(string){}, s.scanListeners...)
		s.mu.Unlock()
		for _, fn := range listeners {
			fn(sourceID)
		}
		_ = s.EnqueueMissingHashes(ctx, sourceID)
	}
	return stats, e
}

// For a transfer, commit the resulting index and operation journal together.
func (s *Service) scanTreeLocked(ctx context.Context, sourceID string, validate func(context.Context) error, transferID string) (Row, error) {
	// A crawl finishing during the walk may have added files we did not see.
	snapshotAt := now()
	source, e := s.Source(ctx, sourceID)
	if e != nil {
		return nil, e
	}
	root, e := OpenSafeRoot(str(source, "root_path"))
	stats := Row{"asset_count": 0, "candidate_count": 0, "kept_count": 0, "removed_count": 0, "directory_count": 0, "content_changed": false, "annotation_changed": false, "indexed_version": num(source, "indexed_version"), "offline": false, "skipped_temporary": 0, "skipped_unsupported": 0}
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			if transferID != "" {
				return nil, failure("source_offline", 409)
			}
			if e = s.exec(ctx, "UPDATE gallery_sources SET availability='offline',updated_at=? WHERE id=?", now(), sourceID); e != nil {
				return nil, e
			}
			stats["offline"] = true
			for _, k := range []string{"asset_count", "candidate_count", "kept_count", "removed_count"} {
				stats[k] = source[k]
			}
			return stats, nil
		}
		return nil, wrapIO(e, "unsafe_source_path")
	}
	defer root.Close()
	previous, e := s.db.QueryRows(ctx, "SELECT * FROM gallery_assets WHERE source_id=?", sourceID)
	if e != nil {
		return nil, e
	}
	old := map[string]Row{}
	for _, a := range previous {
		old[str(a, "relative_path")] = a
	}
	assets := []Row{}
	dirs := map[string]bool{"": true}
	jobID := "scan:" + sourceID
	var walk func(string) error
	walk = func(relative string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		entries, e := root.ReadDir(relative)
		if e != nil {
			return e
		}
		pairs := imageStemCounts(entries)
		jsonFiles := map[string]bool{}
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".json") {
				jsonFiles[entry.Name()] = true
			}
		}
		for _, entry := range entries {
			if e := ctx.Err(); e != nil {
				return e
			}
			rel := path.Join(relative, entry.Name())
			if reserved(rel) || strings.HasPrefix(entry.Name(), ".ldos-txt-") {
				stats["skipped_temporary"] = num(stats, "skipped_temporary") + 1
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 || ValidateRelativePath(rel, false) != nil {
				continue
			}
			if entry.IsDir() {
				if e = walk(rel); e != nil {
					return e
				}
				continue
			}
			if !SupportedImage(entry.Name()) {
				stats["skipped_unsupported"] = num(stats, "skipped_unsupported") + 1
				continue
			}
			st, e := root.Stat(rel)
			if errors.Is(e, os.ErrNotExist) {
				continue
			}
			if e != nil {
				return e
			}
			if st.Mode&unix.S_IFMT != unix.S_IFREG {
				continue
			}
			conflict := pairs[imageStem(entry.Name())] > 1
			// Errors are indexed per track as io_error, without masking the other sidecar.
			tags, _ := scanAnnotation(root, rel, tagsTrack, conflict)
			prose, _ := scanAnnotation(root, rel, proseTrack, conflict)
			format, width, height, readState, code := "", 0, 0, "ok", ""
			prior := old[rel]
			if prior != nil && num(prior, "size_bytes") == st.Size && num(prior, "modified_ns") == st.Modified && str(prior, "lifecycle_state") == "active" {
				format = str(prior, "format")
				width = int(num(prior, "width"))
				height = int(num(prior, "height"))
				readState = str(prior, "read_state")
				code = str(prior, "error_code")
			} else {
				f, e := root.Open(rel)
				if e != nil {
					readState = "failed"
					code = "image_read_failed"
				} else {
					format, width, height, e = s.probeImage(ctx, f)
					f.Close()
					if e != nil {
						readState = "failed"
						code = "image_read_failed"
					}
				}
			}
			a := Row{"relative_path": rel, "name": entry.Name(), "extension": strings.ToLower(path.Ext(rel)), "size_bytes": st.Size, "modified_ns": st.Modified, "format": format, "width": width, "height": height, "read_state": readState, "error_code": code, "tags": tags, "prose": prose, "txt_state": tags.state}
			if jsonFiles[entry.Name()+".json"] {
				if prov, _, provVersion := root.readNativeProvenanceSnapshot(rel); prov != nil {
					a["provenance"] = prov
					a["provenance_version"] = provVersion
				}
			}
			assets = append(assets, a)
			for d := parentRelative(rel); ; d = parentRelative(d) {
				dirs[d] = true
				if d == "" {
					break
				}
			}
			s.progressJob(jobID, len(assets), nil)
		}
		return nil
	}
	if e = walk(""); e != nil {
		return nil, wrapIO(e, "io_error")
	}
	if e = root.AssertCurrent(); e != nil {
		return nil, e
	}
	total := len(assets)
	s.progressJob(jobID, total, &total)
	sorted := make([]string, 0, len(dirs))
	for d := range dirs {
		sorted = append(sorted, d)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if len(sorted[i]) != len(sorted[j]) {
			return len(sorted[i]) < len(sorted[j])
		}
		return sorted[i] < sorted[j]
	})
	if validate != nil {
		if e = validate(ctx); e != nil {
			return nil, e
		}
	}
	e = s.commitScan(ctx, source, sorted, assets, stats, snapshotAt, transferID)
	if e != nil || transferID != "" {
		return nil, e
	}
	fresh, e := s.Source(ctx, sourceID)
	if e != nil {
		return nil, e
	}
	for _, k := range []string{"asset_count", "candidate_count", "kept_count", "removed_count", "indexed_version"} {
		stats[k] = fresh[k]
	}
	stats["directory_count"] = len(sorted)
	return stats, nil
}
func (s *Service) commitScan(ctx context.Context, source Row, dirs []string, assets []Row, stats Row, snapshotAt float64, transferID string) error {
	sid := str(source, "source_id")
	at := now()
	return s.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		current, e := store.QueryRowTx(ctx, tx, "SELECT * FROM gallery_sources WHERE id=?", sid)
		if e != nil {
			return e
		}
		if current == nil {
			return failure("source_not_found", 404)
		}
		if num(current, "indexed_version") != num(source, "indexed_version") {
			return failure("scan_snapshot_conflict", 409)
		}
		rows, e := store.QueryRowsTx(ctx, tx, "SELECT * FROM gallery_assets WHERE source_id=?", sid)
		if e != nil {
			return e
		}
		previous := map[string]Row{}
		occupiedIDs := make(map[string]bool, len(rows))
		for _, r := range rows {
			previous[str(r, "relative_path")] = r
			occupiedIDs[str(r, "id")] = true
		}
		rejected := map[string]bool{}
		original := map[string]bool{}
		kept := map[string]bool{}
		rules, e := store.QueryRowsTx(ctx, tx, `SELECT i.relative_path,i.disposition FROM gallery_reconciliation_items i JOIN gallery_reconciliation_events e ON i.event_id=e.id WHERE e.source_id=?`, sid)
		if e != nil {
			return e
		}
		for _, r := range rules {
			switch str(r, "disposition") {
			case "excluded":
				rejected[str(r, "relative_path")] = true
			case "excluded_original":
				original[str(r, "relative_path")] = true
			case "kept":
				kept[str(r, "relative_path")] = true
			}
		}
		indexed := num(current, "indexed_version") + 1
		seen := map[string]bool{}
		contentChanged, annotationChanged := false, false
		for _, a := range assets {
			rel := str(a, "relative_path")
			seen[rel] = true
			prior := previous[rel]
			if prior == nil {
				if !rejected[rel] {
					contentChanged = true
				}
			} else {
				if str(prior, "lifecycle_state") == "missing" || num(prior, "size_bytes") != num(a, "size_bytes") || num(prior, "modified_ns") != num(a, "modified_ns") {
					contentChanged = true
				}
			}
		}
		for rel, prior := range previous {
			if !seen[rel] && str(prior, "lifecycle_state") == "active" && !(original[rel] && str(prior, "dedup_visibility") == "excluded") {
				contentChanged = true
			}
		}
		if _, e = tx.ExecContext(ctx, "UPDATE gallery_directories SET lifecycle_state='missing' WHERE source_id=? AND lifecycle_state='active'", sid); e != nil {
			return e
		}
		for _, rel := range dirs {
			if e = upsertDirectoryTx(ctx, tx, sid, rel, str(current, "display_name"), indexed, at); e != nil {
				return e
			}
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM gallery_search_index WHERE source_id=?", sid); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "UPDATE gallery_assets SET lifecycle_state='missing' WHERE source_id=? AND lifecycle_state='active'", sid); e != nil {
			return e
		}
		for _, a := range assets {
			rel := str(a, "relative_path")
			prior := previous[rel]
			if prior != nil && str(prior, "lifecycle_state") == "trashed" {
				continue
			}
			var aid string
			visibility := "candidate"
			hash := ""
			tags, prose := a["tags"].(scannedAnnotation), a["prose"].(scannedAnnotation)
			cv, fv, tv, pv := int64(1), int64(1), int64(1), int64(1)
			if prior != nil {
				aid = str(prior, "id")
				visibility = str(prior, "dedup_visibility")
				cv = num(prior, "content_version")
				fv = num(prior, "file_version")
				tv = num(prior, "txt_version")
				pv = num(prior, "prose_version")
				hash = str(prior, "content_sha256")
				if num(prior, "size_bytes") != num(a, "size_bytes") || num(prior, "modified_ns") != num(a, "modified_ns") || str(prior, "lifecycle_state") != "active" {
					hash = ""
					cv++
					fv++
				}
				if tags.changed(prior, tagsTrack) {
					tv++
					annotationChanged = true
				}
				if prose.changed(prior, proseTrack) {
					pv++
					annotationChanged = true
				}
			} else {
				// Entity IDs are random and never derived from path so purged or moved
				// paths can never collide with or inherit decisions from a prior asset.
				aid = id()
				for occupiedIDs[aid] {
					aid = id()
				}
				occupiedIDs[aid] = true
			}
			if original[rel] && !rejected[rel] && (prior == nil || str(prior, "lifecycle_state") == "missing") {
				visibility = "candidate"
			}
			if kept[rel] {
				visibility = "kept"
			}
			if rejected[rel] {
				visibility = "excluded"
			}
			_, e = tx.ExecContext(ctx, `INSERT INTO gallery_assets(
				id,source_id,directory_id,relative_path,name,extension,sort_key,size_bytes,modified_ns,file_version,content_sha256,content_version,format,width,height,read_state,error_code,
				txt_relative_path,txt_size_bytes,txt_modified_ns,txt_sha256,txt_version,txt_state,
				prose_relative_path,prose_size_bytes,prose_modified_ns,prose_sha256,prose_version,prose_state,
				dedup_visibility,lifecycle_state,created_at,updated_at)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?, ?,?,?,?,?,?, ?,?,?,?,?,?, ?,'active',?,?)
				ON CONFLICT(source_id,relative_path) DO UPDATE SET directory_id=excluded.directory_id,name=excluded.name,extension=excluded.extension,sort_key=excluded.sort_key,
				size_bytes=excluded.size_bytes,modified_ns=excluded.modified_ns,file_version=excluded.file_version,content_sha256=excluded.content_sha256,content_version=excluded.content_version,
				format=excluded.format,width=excluded.width,height=excluded.height,read_state=excluded.read_state,error_code=excluded.error_code,
				txt_relative_path=excluded.txt_relative_path,txt_size_bytes=excluded.txt_size_bytes,txt_modified_ns=excluded.txt_modified_ns,txt_sha256=excluded.txt_sha256,txt_version=excluded.txt_version,txt_state=excluded.txt_state,
				prose_relative_path=excluded.prose_relative_path,prose_size_bytes=excluded.prose_size_bytes,prose_modified_ns=excluded.prose_modified_ns,prose_sha256=excluded.prose_sha256,prose_version=excluded.prose_version,prose_state=excluded.prose_state,
				dedup_visibility=excluded.dedup_visibility,lifecycle_state='active',updated_at=excluded.updated_at`,
				aid, sid, DirectoryID(sid, parentRelative(rel)), rel, a["name"], a["extension"], NaturalSortKey(str(a, "name")), a["size_bytes"], a["modified_ns"], fv, hash, cv, a["format"], a["width"], a["height"], a["read_state"], a["error_code"],
				tags.relative, tags.stat.Size, tags.stat.Modified, tags.hash, tv, tags.state,
				prose.relative, prose.stat.Size, prose.stat.Modified, prose.hash, pv, prose.state, visibility, at, at)
			if e != nil {
				return e
			}
			a["id"] = aid
			a["source_id"] = sid
			a["lifecycle_state"] = "active"
			a["dedup_visibility"] = visibility
			if e = refreshFTSTx(ctx, tx, a, tags.content); e != nil {
				return e
			}
			if prov, ok := a["provenance"].(*NativeProvenance); ok && prov != nil {
				if e = upsertAssetProvenanceTx(ctx, tx, aid, sid, prov, str(a, "provenance_version"), at); e != nil {
					return e
				}
			} else {
				if _, e = tx.ExecContext(ctx, "DELETE FROM gallery_asset_provenance WHERE asset_id=?", aid); e != nil {
					return e
				}
			}
		}
		if _, e = tx.ExecContext(ctx, `
			DELETE FROM gallery_asset_provenance
			WHERE source_id=?
			  AND NOT EXISTS (
				SELECT 1 FROM gallery_assets a
				WHERE a.id=gallery_asset_provenance.asset_id
				  AND a.source_id=?
				  AND a.lifecycle_state='active'
			  )`, sid, sid); e != nil {
			return e
		}
		state := str(current, "dedup_state")
		if truth(current, "dedup_required") && contentChanged && num(current, "dedup_applied_version") > 0 {
			state = "stale"
		}
		_, e = tx.ExecContext(ctx, `UPDATE gallery_sources SET availability='available',indexed_version=?,content_version=content_version+?,annotation_version=annotation_version+?,dedup_state=?,last_scanned_at=?,updated_at=? WHERE id=?`, indexed, contentChanged, annotationChanged, state, snapshotAt, at, sid)
		if e != nil {
			return e
		}
		stats["content_changed"] = contentChanged
		stats["annotation_changed"] = annotationChanged
		if err := refreshCountsTx(ctx, tx, sid); err != nil {
			return err
		}
		if transferID != "" {
			return finishOperationTx(ctx, tx, transferID)
		}
		return nil
	})
}

func upsertDirectoryTx(ctx context.Context, tx *sql.Tx, sid, rel, rootName string, indexed int64, at float64) error {
	var parent any
	name := rootName
	if rel != "" {
		parent = DirectoryID(sid, parentRelative(rel))
		name = path.Base(rel)
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO gallery_directories(id,source_id,parent_id,relative_path,name,sort_key,indexed_version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(source_id,relative_path) DO UPDATE SET parent_id=excluded.parent_id,name=excluded.name,sort_key=excluded.sort_key,indexed_version=excluded.indexed_version,lifecycle_state='active',updated_at=excluded.updated_at`, DirectoryID(sid, rel), sid, parent, rel, name, NaturalSortKey(name), indexed, at, at)
	return e
}

func jsonStringSlice(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func upsertAssetProvenanceTx(ctx context.Context, tx *sql.Tx, assetID, sourceID string, p *NativeProvenance, sidecarVersion string, at float64) error {
	pubUnix, pubSource, pubConfidence := CalibratePublishedAt(p)
	var publishedAt any
	if pubUnix > 0 {
		publishedAt = pubUnix
	}
	var score any
	if p.Score != nil {
		score = *p.Score
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO gallery_asset_provenance(
			asset_id,source_id,site,work_id,page,
			source_url,upstream_source_url,author,title,quality,
			rating,score,published_raw,published_at,published_source,published_confidence,
			artists_json,characters_json,copyrights_json,tags_json,meta_tags_json,
			sidecar_version,updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(asset_id) DO UPDATE SET
			source_id=excluded.source_id,
			site=excluded.site,
			work_id=excluded.work_id,
			page=excluded.page,
			source_url=excluded.source_url,
			upstream_source_url=excluded.upstream_source_url,
			author=excluded.author,
			title=excluded.title,
			quality=excluded.quality,
			rating=excluded.rating,
			score=excluded.score,
			published_raw=excluded.published_raw,
			published_at=excluded.published_at,
			published_source=excluded.published_source,
			published_confidence=excluded.published_confidence,
			artists_json=excluded.artists_json,
			characters_json=excluded.characters_json,
			copyrights_json=excluded.copyrights_json,
			tags_json=excluded.tags_json,
			meta_tags_json=excluded.meta_tags_json,
			sidecar_version=excluded.sidecar_version,
			updated_at=excluded.updated_at`,
		assetID, sourceID, p.Site, p.WorkID, p.Page,
		p.SourceURL, p.UpstreamSourceURL, p.Author, p.Title, p.Quality,
		p.Rating, score, p.Date, publishedAt, pubSource, pubConfidence,
		jsonStringSlice(p.Artists), jsonStringSlice(p.Characters), jsonStringSlice(p.Copyrights),
		jsonStringSlice(p.Tags), jsonStringSlice(p.MetaTags),
		sidecarVersion, at,
	)
	return err
}

type scanOperation struct {
	row  Row
	done chan struct{}
}

func (s *Service) StartScan(ctx context.Context, sourceID string) (Row, error) {
	scan, _, err := s.startScan(ctx, sourceID, nil)
	return scan, err
}

func (s *Service) ensureBatchScan(ctx context.Context, sourceID string, finished float64) error {
	for {
		_, op, err := s.startScanAfter(ctx, sourceID, nil, &finished)
		if err == nil || errorCode(err) != "scan_in_progress" {
			return err
		}
		// This scan predates the latest batch completion. Queue behind it
		// rather than treating a potentially stale result as covering the retry.
		select {
		case <-op.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
func (s *Service) startScan(ctx context.Context, sourceID string, validate func(context.Context) error) (Row, *scanOperation, error) {
	return s.startScanAfter(ctx, sourceID, validate, nil)
}

func (s *Service) startScanAfter(ctx context.Context, sourceID string, validate func(context.Context) error, since *float64) (Row, *scanOperation, error) {
	source, e := s.Source(ctx, sourceID)
	if e != nil {
		return nil, nil, e
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return nil, nil, failure("service_stopping", 503)
	}
	op := s.scans[sourceID]
	if since != nil {
		last, indexed := source["last_scanned_at"].(float64)
		if indexed && last >= *since {
			s.mu.Unlock()
			return nil, nil, nil
		}
		// The database read may have raced with a just-completed scan.
		if op != nil && op.row["started_at"].(float64) >= *since &&
			(str(op.row, "state") == "running" || str(op.row, "state") == "succeeded" && !truth(op.row["stats"].(Row), "offline")) {
			s.mu.Unlock()
			return nil, op, nil
		}
	}
	if op != nil && str(op.row, "state") == "running" {
		s.mu.Unlock()
		return nil, op, failure("scan_in_progress", 409)
	}
	row := Row{"operation_id": id(), "source_id": sourceID, "state": "running", "started_at": now(), "finished_at": nil, "error_code": "", "stats": nil}
	op = &scanOperation{row: row, done: make(chan struct{})}
	s.scans[sourceID] = op
	s.wg.Add(1)
	s.mu.Unlock()
	if s.jobs != nil {
		_, _ = s.jobs.Start("gallery.scan", "扫描 "+str(source, "display_name"), activity.StartOptions{ID: "scan:" + sourceID, Ref: map[string]string{"source_id": sourceID, "operation_id": str(row, "operation_id")}})
	}
	go func() {
		defer s.wg.Done()
		stats, e := s.scan(s.ctx, sourceID, validate)
		state, code := "succeeded", ""
		if e != nil {
			state = "failed"
			code = errorCode(e)
			if code == "io_error" {
				code = "scan_failed"
			}
		}
		s.mu.Lock()
		op.row = Row{"operation_id": row["operation_id"], "source_id": sourceID, "state": state, "started_at": row["started_at"], "finished_at": now(), "error_code": code, "stats": stats}
		s.finishJob("scan:"+sourceID, e, int(num(stats, "asset_count")))
		close(op.done)
		s.mu.Unlock()
	}()
	return clone(row), op, nil
}
func (s *Service) GetScan(ctx context.Context, sourceID string) (Row, error) {
	if _, e := s.Source(ctx, sourceID); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.scans[sourceID]; r != nil {
		return clone(r.row), nil
	}
	return Row{"operation_id": nil, "source_id": sourceID, "state": "idle", "started_at": nil, "finished_at": nil, "error_code": "", "stats": nil}, nil
}
