package gallerycatalog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPurgeAllReportsCommittedAndUnattemptedGroups(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	var sources, operations, roots []string
	for range 3 {
		root := t.TempDir()
		picture(t, root, "one.png")
		sid := importScan(t, s, root)
		op, e := s.Trash(ctx, Selection{AssetIDs: []string{assetIDAt(t, s, sid, "one.png")}})
		must(t, e)
		sources = append(sources, sid)
		operations = append(operations, op.OperationID)
		roots = append(roots, root)
	}
	// Removing root[1] on disk causes operations[1] to fail during PurgeAllTrash while
	// leaving operations[0] purged and operations[2] untouched and restorable.
	must(t, os.RemoveAll(roots[1]))
	_, err := s.PurgeAllTrash(ctx, operations)
	var reported *Error
	if !errors.As(err, &reported) || num(reported.Details, "purged_operations") != 1 || num(reported.Details, "purged_items") != 1 || reported.Details["failed_operation_id"] != operations[1] || num(reported.Details, "unattempted_operations") != 1 {
		t.Fatalf("wrong partial purge result: %#v", reported)
	}
	_, err = s.Restore(ctx, operations[2])
	must(t, err)
	_ = sources
}

func TestUnregisterSourceBlockedByTrashAndActions(t *testing.T) {
	for _, action := range []string{"restore", "purge"} {
		t.Run(action, func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			root := t.TempDir()
			picture(t, root, "one.png")
			put(t, root, "one.txt", []byte("caption"))
			sid := importScan(t, s, root)
			aid := assetIDAt(t, s, sid, "one.png")
			op, e := s.Trash(ctx, Selection{AssetIDs: []string{aid}})
			must(t, e)

			// Default unregister must block while trashed files belong to this source (G02).
			err := s.UnregisterSource(ctx, sid)
			wantError(t, err, "source_has_trashed_items")
			var reported *Error
			if !errors.As(err, &reported) || num(reported.Details, "trash_batch_count") != 1 || num(reported.Details, "trash_item_count") != 1 {
				t.Fatalf("unexpected details: %#v", reported)
			}

			must(t, s.UnregisterSourceWithTrash(ctx, sid, action, str(reported.Details, "trash_snapshot")))
			_, err = s.Source(ctx, sid)
			wantError(t, err, "source_not_found")
			trash, e := s.ListTrash(ctx, "", 10)
			must(t, e)
			if len(trash["operations"].([]Row)) != 0 {
				t.Fatalf("expected empty trash after unregister with %s, got %#v", action, trash)
			}
			if action == "restore" {
				if !exists(t, root, "one.png") || !exists(t, root, "one.txt") {
					t.Fatal("restore+unregister did not restore trashed files")
				}
			} else {
				if exists(t, root, "one.png") || exists(t, root, filepath.Join(".ldos/trash", op.OperationID, "files/one.png")) {
					t.Fatal("purge+unregister did not purge trashed files")
				}
			}
		})
	}
}

func TestPurgedPathReceivesFreshEntityID(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	root := t.TempDir()
	picture(t, root, "reused.png")
	sid := importScan(t, s, root)
	oldID := assetIDAt(t, s, sid, "reused.png")

	op, e := s.Trash(ctx, Selection{AssetIDs: []string{oldID}})
	must(t, e)
	_, e = s.Purge(ctx, op.OperationID)
	must(t, e)

	// New image placed at the exact same path must get a brand new entity ID (G03).
	picture(t, root, "reused.png")
	_, e = s.Scan(ctx, sid)
	must(t, e)
	newID := assetIDAt(t, s, sid, "reused.png")
	if newID == "" || newID == oldID {
		t.Fatalf("expected fresh entity ID after purge, old=%q new=%q", oldID, newID)
	}
}

func TestTrashAfterDeviceRenumber(t *testing.T) {
	for _, scenario := range []string{"legacy purge", "restore", "changed content", "different filesystem", "not btrfs"} {
		t.Run(scenario, func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			root := t.TempDir()
			var fs unix.Statfs_t
			must(t, unix.Statfs(root, &fs))
			if (fs.Type == unix.BTRFS_SUPER_MAGIC) == (scenario == "not btrfs") {
				t.Skip("run with TMPDIR on the corresponding filesystem")
			}
			picture(t, root, "one.png")
			put(t, root, "one.txt", []byte("kitten"))
			put(t, root, "one.caption", []byte("A kitten."))
			sid := importScan(t, s, root)
			aid := assetIDAt(t, s, sid, "one.png")
			_, e := s.HashImage(ctx, aid)
			must(t, e)
			op, e := s.Trash(ctx, Selection{AssetIDs: []string{aid}})
			must(t, e)
			_, items, e := s.operation(ctx, op.OperationID)
			must(t, e)
			it := items[0]
			for _, st := range []*fileIdentity{&it.Native.SourceRoot, &it.Native.TargetRoot, &it.Native.Image, &it.Native.Caption, &it.Native.Prose} {
				st.Device++ // simulate the persisted st_dev from before a remount
			}
			if scenario == "legacy purge" || scenario == "changed content" {
				it.Native.BtrfsFSID = nil // journal from before btrfs_fsid was recorded
			} else if scenario != "not btrfs" {
				if it.Native.BtrfsFSID == nil || *it.Native.BtrfsFSID != fs.Fsid.Val {
					t.Fatal("trash journal did not record the Btrfs filesystem ID")
				}
				if scenario == "different filesystem" {
					it.Native.BtrfsFSID[0]++
				}
			}
			must(t, s.updateItem(ctx, op.OperationID, it))
			if scenario == "changed content" {
				// Same inode, mode, size and mtime, but NOT the indexed caption.
				caption := filepath.Join(root, CaptionRelativePath(it.Target))
				st, err := os.Stat(caption)
				must(t, err)
				must(t, os.WriteFile(caption, []byte("rabbit"), 0600))
				must(t, os.Chtimes(caption, st.ModTime(), st.ModTime()))
			}
			if scenario == "restore" {
				_, e = s.Restore(ctx, op.OperationID)
				must(t, e)
				if !exists(t, root, "one.png") || !exists(t, root, "one.txt") || !exists(t, root, "one.caption") {
					t.Fatal("restore did not move the pair")
				}
				return
			}
			result, e := s.PurgeAllTrash(ctx, []string{op.OperationID})
			if scenario == "legacy purge" {
				must(t, e)
				if num(result, "purged_items") != 1 || exists(t, root, it.Target) || exists(t, root, CaptionRelativePath(it.Target)) || exists(t, root, proseTrack.relativePath(it.Target)) {
					t.Fatal("purge did not remove the pair", result)
				}
				return
			}
			code := "source_changed"
			if scenario == "changed content" {
				code = "target_path_changed"
			}
			wantError(t, e, code)
			if !exists(t, root, it.Target) || !exists(t, root, CaptionRelativePath(it.Target)) || !exists(t, root, proseTrack.relativePath(it.Target)) {
				t.Fatal("refusal removed a file")
			}
			row, e := s.db.QueryRow(ctx, "SELECT count(*) AS n FROM gallery_file_operations WHERE kind='purge'")
			must(t, e)
			if num(row, "n") != 0 {
				t.Fatal("refusal left a purge journal")
			}
		})
	}
}
