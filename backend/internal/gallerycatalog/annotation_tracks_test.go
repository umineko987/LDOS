package gallerycatalog

import (
	"os"
	"path/filepath"
	"testing"
)

func trackRow(t *testing.T, s *Service, aid, track string) Row {
	t.Helper()
	rows, err := s.ReadTrackAnnotations(s.ctx, []string{aid}, track)
	must(t, err)
	row := rows[aid]
	if row == nil || row["error"] != nil || row["bom"] == nil || num(row, "txt_version") < 1 || len(str(row, "disk_version")) != 64 {
		t.Fatalf("bad %s snapshot: %#v", track, row)
	}
	return row
}

func writeOptions(track string, r Row) AnnotationWrite {
	return AnnotationWrite{Track: track, ExpectedTxtVersion: num(r, "txt_version"), ExpectedDiskVersion: str(r, "disk_version"), PreserveBOM: true}
}

func TestAnnotationTrackIndependentVersions(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	picture(t, root, "a.png")
	put(t, root, "a.txt", []byte("kitten"))
	put(t, root, "a.caption", []byte("\ufeffA kitten, sleeping.\r\n"))
	sid := importScan(t, s, root)
	aid := assetIDAt(t, s, sid, "a.png")
	tags := trackRow(t, s, aid, "tags")
	prose := trackRow(t, s, aid, "prose")
	if str(prose, "content") != "A kitten, sleeping.\r\n" || prose["bom"] != true || tags["bom"] != false || str(tags, "content") != "kitten" {
		t.Fatal(tags, prose)
	}
	text := " A cat, on a mat.\n第二行\r\n{\"a\": 1, \"b\": 2} "
	written, err := s.WriteAnnotation(s.ctx, aid, &text, writeOptions("prose", prose))
	must(t, err)
	if str(written, "content") != text || num(written, "txt_version") != num(prose, "txt_version")+1 {
		t.Fatal(written)
	}
	checkDiskText(t, root, "a.caption", "\ufeff"+text)
	checkDiskText(t, root, "a.txt", "kitten")
	page, err := s.ListImages(s.ctx, ImageQuery{SourceID: sid, Query: "kitten"})
	must(t, err)
	if len(page.Assets) != 1 {
		t.Fatal("prose edit lost tag search index")
	}
	_, err = s.WriteAnnotation(s.ctx, aid, nil, writeOptions("prose", prose))
	wantError(t, err, "txt_version_conflict")
	newTags := "bunny, white_fur"
	updated, err := s.WriteAnnotation(s.ctx, aid, &newTags, writeOptions("", tags))
	must(t, err)
	_, err = s.WriteAnnotation(s.ctx, aid, nil, writeOptions("tags", tags))
	wantError(t, err, "txt_version_conflict")
	checkDiskText(t, root, "a.caption", "\ufeff"+text)
	put(t, root, "a.caption", []byte("external"))
	_, err = s.WriteAnnotation(s.ctx, aid, nil, writeOptions("prose", written))
	wantError(t, err, "txt_disk_conflict")
	put(t, root, "a.txt", []byte("external tags"))
	_, err = s.WriteAnnotation(s.ctx, aid, nil, writeOptions("tags", updated))
	wantError(t, err, "txt_disk_conflict")
	removed, err := s.WriteAnnotation(s.ctx, aid, nil, writeOptions("prose", trackRow(t, s, aid, "prose")))
	must(t, err)
	if str(removed, "txt_state") != "missing" || str(removed, "disk_version") != MissingDiskVersion || exists(t, root, "a.caption") {
		t.Fatal(removed)
	}
	_, err = s.WriteAnnotation(s.ctx, aid, &text, writeOptions("invalid", removed))
	wantError(t, err, "invalid_annotation_track")
	_, err = s.ReadTrackAnnotations(s.ctx, []string{aid}, "invalid")
	wantError(t, err, "invalid_annotation_track")
	checkDiskText(t, root, "a.txt", "external tags")
}

func TestScanTrackIsolationAndSameStatExternalEdit(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	picture(t, root, "a.png")
	put(t, root, "a.txt", []byte("tag"))
	put(t, root, "a.caption", []byte("one"))
	sid := importScan(t, s, root)
	prior := imageAt(t, s, sid, "a.png")
	for _, tc := range []struct{ prefix, ext, content string }{{"prose", ".caption", "two"}, {"txt", ".txt", "fox"}} {
		file := filepath.Join(root, "a"+tc.ext)
		st, err := os.Stat(file)
		must(t, err)
		put(t, root, "a"+tc.ext, []byte(tc.content))
		must(t, os.Chtimes(file, st.ModTime(), st.ModTime()))
		stats, err := s.Scan(s.ctx, sid)
		must(t, err)
		current := imageAt(t, s, sid, "a.png")
		if stats["annotation_changed"] != true || stats["content_changed"] != false || str(current, tc.prefix+"_sha256") != digest([]byte(tc.content)) {
			t.Fatal(stats, current)
		}
		for _, prefix := range []string{"txt", "prose"} {
			want := num(prior, prefix+"_version")
			if prefix == tc.prefix {
				want++
			}
			if num(current, prefix+"_version") != want {
				t.Fatal(prior, current)
			}
		}
		prior = current
	}
	put(t, root, "a.caption", []byte{0xff})
	_, err := s.Scan(s.ctx, sid)
	must(t, err)
	a := imageAt(t, s, sid, "a.png")
	if str(a, "prose_state") != "invalid_encoding" || str(a, "txt_state") != "normal" {
		t.Fatal(a)
	}
}

func TestProseUnsafePathAndRollback(t *testing.T) {
	s := testService(t)
	root, other := t.TempDir(), t.TempDir()
	picture(t, root, "a.png")
	put(t, root, "a.txt", []byte("tag"))
	put(t, other, "outside", []byte("private"))
	file := filepath.Join(root, "a.caption")
	must(t, os.Symlink(filepath.Join(other, "outside"), file))
	sid := importScan(t, s, root)
	a := imageAt(t, s, sid, "a.png")
	aid := str(a, "asset_id")
	rows, err := s.ReadTrackAnnotations(s.ctx, []string{aid}, "prose")
	must(t, err)
	if str(a, "prose_state") != "io_error" || rows[aid]["content"] != nil || str(rows[aid], "error") != "unsafe_source_path" || str(trackRow(t, s, aid, "tags"), "content") != "tag" {
		t.Fatal(a, rows)
	}
	text := "new"
	_, err = s.WriteAnnotation(s.ctx, aid, &text, AnnotationWrite{Track: "prose", ExpectedTxtVersion: 1, ExpectedDiskVersion: MissingDiskVersion})
	wantError(t, err, "unsafe_source_path")
	_, err = s.Trash(s.ctx, Selection{AssetIDs: []string{aid}})
	wantError(t, err, "unsafe_source_path")
	checkDiskText(t, other, "outside", "private")
	must(t, os.Remove(file))
	put(t, root, "a.caption", []byte("old"))
	must(t, s.exec(s.ctx, `CREATE TRIGGER fail_prose BEFORE UPDATE OF prose_version ON gallery_assets BEGIN SELECT RAISE(ABORT,'test'); END`))
	for _, value := range []*string{&text, nil} {
		_, err = s.WriteAnnotation(s.ctx, aid, value, writeOptions("prose", trackRow(t, s, aid, "prose")))
		if err == nil {
			t.Fatal("database failure ignored")
		}
		checkDiskText(t, root, "a.caption", "old")
		checkDiskText(t, root, "a.txt", "tag")
	}
}

func TestTrackPairingScannedAndLive(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	picture(t, root, "a.png")
	picture(t, root, "target/keep.png")
	put(t, root, "a.caption", []byte("Shared prose"))
	sid := importScan(t, s, root)
	aid := assetIDAt(t, s, sid, "a.png")
	dir, err := OpenSafeRoot(root)
	must(t, err)
	defer dir.Close()
	var pairs AnnotationPairs
	unique, err := pairs.Unique(dir, "a.png")
	must(t, err)
	if !unique {
		t.Fatal("single image failed pairing")
	}
	picture(t, root, "a.jpg")
	unique, err = pairs.Unique(dir, "a.png")
	must(t, err)
	if unique {
		t.Fatal("cached pairing survived a new same-stem image")
	}
	for _, scan := range []bool{false, true} {
		if scan {
			_, err := s.Scan(s.ctx, sid)
			must(t, err)
			a := imageAt(t, s, sid, "a.jpg")
			if str(a, "txt_state") != "pair_conflict" || str(a, "prose_state") != "pair_conflict" {
				t.Fatal(a)
			}
		}
		for _, track := range []string{"tags", "prose"} {
			row := trackRow(t, s, aid, track)
			if str(row, "txt_state") != "pair_conflict" || row["content"] != nil {
				t.Fatal(row)
			}
			value := "wrong"
			_, err := s.WriteAnnotation(s.ctx, aid, &value, writeOptions(track, row))
			wantError(t, err, "txt_pair_conflict")
		}
	}
	selection := Selection{AssetIDs: []string{aid}}
	_, err = s.Rename(s.ctx, aid, "other")
	wantError(t, err, "txt_pair_conflict")
	_, err = s.Transfer(s.ctx, selection, DirectoryID(sid, "target"), "move")
	wantError(t, err, "txt_pair_conflict")
	put(t, root, "a.txt", []byte("shared tags"))
	op, err := s.Trash(s.ctx, selection)
	must(t, err)
	checkDiskText(t, root, "a.txt", "shared tags")
	checkDiskText(t, root, "a.caption", "Shared prose")
	_, err = s.Restore(s.ctx, op.OperationID)
	must(t, err)
	if str(trackRow(t, s, aid, "prose"), "txt_state") != "pair_conflict" {
		t.Fatal("restored image claimed a shared sidecar")
	}
}

func TestTrackTransferAndDestinationOwnership(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	picture(t, root, "a.png")
	picture(t, root, "target/keep.png")
	picture(t, root, "other/keep.png")
	put(t, root, "a.caption", []byte("Only prose"))
	put(t, root, "target/a.txt", []byte("Orphan tags"))
	sid := importScan(t, s, root)
	aid := assetIDAt(t, s, sid, "a.png")
	selection := Selection{AssetIDs: []string{aid}}
	_, err := s.Transfer(s.ctx, selection, DirectoryID(sid, "target"), "copy")
	wantError(t, err, "transfer_target_conflict")
	checkDiskText(t, root, "target/a.txt", "Orphan tags")
	must(t, os.Remove(filepath.Join(root, "target/a.txt")))
	_, err = s.Transfer(s.ctx, selection, DirectoryID(sid, "target"), "copy")
	must(t, err)
	checkDiskText(t, root, "target/a.caption", "Only prose")
	if exists(t, root, "target/a.txt") {
		t.Fatal("prose was copied as tags")
	}
	put(t, root, "a.txt", []byte("Late tags"))
	_, err = s.Transfer(s.ctx, selection, DirectoryID(sid, "other"), "move")
	must(t, err)
	checkDiskText(t, root, "other/a.txt", "Late tags")
	checkDiskText(t, root, "other/a.caption", "Only prose")
	if exists(t, root, "a.caption") || exists(t, root, "a.txt") || exists(t, root, "a.png") {
		t.Fatal("move left files behind")
	}
}

func TestTrackTransferJournalFailureRollsBackIndexAndFiles(t *testing.T) {
	for _, kind := range []string{"move", "copy"} {
		t.Run(kind, func(t *testing.T) {
			s := testService(t)
			root := t.TempDir()
			picture(t, root, "a.png")
			picture(t, root, "target/keep.png")
			put(t, root, "a.txt", []byte("tags"))
			put(t, root, "a.caption", []byte("Prose"))
			sid := importScan(t, s, root)
			aid := assetIDAt(t, s, sid, "a.png")
			must(t, s.exec(s.ctx, `CREATE TRIGGER fail_journal BEFORE UPDATE OF status ON gallery_file_operations WHEN NEW.status='committed' BEGIN SELECT RAISE(ABORT,'test'); END`))
			_, err := s.Transfer(s.ctx, Selection{AssetIDs: []string{aid}}, DirectoryID(sid, "target"), kind)
			if err == nil || errorCode(err) == "operation_recovery_required" {
				t.Fatalf("expected a clean rollback, got %v", err)
			}
			checkDiskText(t, root, "a.txt", "tags")
			checkDiskText(t, root, "a.caption", "Prose")
			if !exists(t, root, "a.png") || exists(t, root, "target/a.png") || exists(t, root, "target/a.txt") || exists(t, root, "target/a.caption") {
				t.Fatal("incomplete file rollback")
			}
			if len(allImages(t, s, sid)) != 2 || str(trackRow(t, s, aid, "prose"), "content") != "Prose" {
				t.Fatal("transfer index survived failed transaction")
			}
		})
	}
}

func TestTrackRecoveryWithProvenance(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	const dir = "pixiv/work-101/page-000003/"
	const metadata = `{"site":"pixiv","work_id":"101","page":3}`
	picture(t, root, dir+"a.png")
	put(t, root, dir+"a.png.json", []byte(metadata))
	put(t, root, dir+"a.txt", []byte("tags"))
	sid := importScan(t, s, root)
	aid := assetIDAt(t, s, sid, dir+"a.png")
	put(t, root, dir+"a.caption", []byte("Late prose"))
	put(t, root, dir+"b.caption", []byte("Occupied"))
	_, err := s.Rename(s.ctx, aid, "b")
	wantError(t, err, "rename_target_conflict")
	checkDiskText(t, root, dir+"b.caption", "Occupied")
	_, err = s.Rename(s.ctx, aid, "c")
	must(t, err)
	row := imageAt(t, s, sid, dir+"c.png")
	if str(row, "prose_relative_path") != dir+"c.caption" || num(row, "prose_version") != 2 || num(row, "txt_version") != 1 {
		t.Fatal(row)
	}
	op, items, roots, close := plannedTrash(t, s, sid, aid)
	it := items[0]
	origins, destinations, identities := itemPaths(it, true), itemPaths(it, false), itemIdentities(it)
	if len(origins) != 4 || !it.HasProse || it.Native.Provenance == nil {
		t.Fatal(it)
	}
	for i := 0; i < 3; i++ {
		must(t, roots[sid].RenameTo(origins[i], roots[sid], destinations[i], &identities[i]))
	}
	close()
	recovered, err := s.Recover(s.ctx)
	must(t, err)
	if len(recovered) != 1 || str(recovered[0], "outcome") != "committed" {
		t.Fatal(recovered)
	}
	checkDiskText(t, root, proseTrack.relativePath(it.Target), "Late prose")
	checkDiskText(t, root, it.Target+".json", metadata)
	picture(t, root, dir+"c.jpg")
	_, err = s.Restore(s.ctx, op)
	wantError(t, err, "restore_target_conflict")
	must(t, os.Remove(filepath.Join(root, dir+"c.jpg")))
	_, err = s.Restore(s.ctx, op)
	must(t, err)
	checkDiskText(t, root, dir+"c.txt", "tags")
	checkDiskText(t, root, dir+"c.caption", "Late prose")
	checkDiskText(t, root, dir+"c.png.json", metadata)
	if str(trackRow(t, s, aid, "prose"), "content") != "Late prose" {
		t.Fatal("restored prose missing")
	}
}
