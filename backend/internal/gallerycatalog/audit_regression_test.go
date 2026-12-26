package gallerycatalog

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path"
	"path/filepath"
	"testing"
)

func checkDiskText(t *testing.T, root, rel, want string) {
	t.Helper()
	got, e := os.ReadFile(filepath.Join(root, rel))
	must(t, e)
	if string(got) != want {
		t.Fatalf("%s: got %q, want %q", rel, got, want)
	}
}

func TestRenameCaptionOwnership(t *testing.T) {
	s := testService(t)
	ctx := s.ctx
	root := t.TempDir()
	for _, rel := range []string{"alice.jpg", "bob.png", "free.jpg", "unlabeled.jpg", "tagged.png"} {
		picture(t, root, rel)
	}
	put(t, root, "alice.txt", []byte("Alice caption"))
	put(t, root, "tagged.txt", []byte("Tagged caption"))
	sid := importScan(t, s, root)
	bob := assetIDAt(t, s, sid, "bob.png")
	_, e := s.Rename(ctx, bob, "alice")
	wantError(t, e, "rename_target_conflict")
	if exists(t, root, "alice.png") || !exists(t, root, "bob.png") || !exists(t, root, "alice.jpg") || str(imageAt(t, s, sid, "bob.png"), "asset_id") != bob {
		t.Fatal("conflicting rename changed the source or target")
	}
	checkDiskText(t, root, "alice.txt", "Alice caption")

	_, e = s.Rename(ctx, assetIDAt(t, s, sid, "tagged.png"), "unlabeled")
	wantError(t, e, "rename_target_conflict")
	if !exists(t, root, "tagged.png") || exists(t, root, "unlabeled.png") || exists(t, root, "unlabeled.txt") {
		t.Fatal("incoming pair partially moved")
	}
	checkDiskText(t, root, "tagged.txt", "Tagged caption")

	// Images of different formats can share a stem. Neither owns a shared TXT.
	_, e = s.Rename(ctx, bob, "free")
	must(t, e)
	put(t, root, "free.txt", []byte("Shared caption"))
	for _, aid := range []string{bob, assetIDAt(t, s, sid, "free.jpg")} {
		a, e := s.GetAnnotation(ctx, aid)
		must(t, e)
		if str(a, "txt_state") != "pair_conflict" || a["content"] != nil {
			t.Fatal(a)
		}
		_, e = s.SaveAnnotation(ctx, aid, "wrong caption", num(a, "txt_version"), str(a, "disk_version"))
		wantError(t, e, "txt_pair_conflict")
	}
	_, e = s.Rename(ctx, bob, "another")
	wantError(t, e, "txt_pair_conflict")
	op, e := s.Trash(ctx, Selection{AssetIDs: []string{bob}})
	must(t, e)
	if op.HasTxtCount != 0 || exists(t, root, "free.png") || !exists(t, root, "free.jpg") || exists(t, root, path.Join(".ldos/trash", op.OperationID, "files/free.txt")) {
		t.Fatal(op)
	}
	checkDiskText(t, root, "free.txt", "Shared caption")
}

func TestRenameCarriesCaptionCreatedAfterScan(t *testing.T) {
	s := testService(t)
	ctx := s.ctx
	root := t.TempDir()
	picture(t, root, "album/before.png")
	sid := importScan(t, s, root)
	aid := assetIDAt(t, s, sid, "album/before.png")
	put(t, root, "album/before.txt", []byte("late caption"))
	op, e := s.Rename(ctx, aid, "after")
	must(t, e)
	if op.HasTxtCount != 1 || exists(t, root, "album/before.png") || exists(t, root, "album/before.txt") || !exists(t, root, "album/after.png") {
		t.Fatal(op)
	}
	checkDiskText(t, root, "album/after.txt", "late caption")
	page, e := s.ListImages(ctx, ImageQuery{SourceID: sid, Query: "late caption"})
	must(t, e)
	if len(page.Assets) != 1 || str(page.Assets[0], "asset_id") != aid || str(page.Assets[0], "txt_state") != "normal" {
		t.Fatal(page)
	}
	_, e = s.Scan(ctx, sid)
	must(t, e)
	a := imageAt(t, s, sid, "album/after.png")
	if str(a, "asset_id") != aid || str(a, "txt_state") != "normal" {
		t.Fatal(a)
	}
}

func TestRenameRejectsCaptionConflictAfterPlanning(t *testing.T) {
	s := testService(t)
	ctx := s.ctx
	root := t.TempDir()
	picture(t, root, "before.png")
	put(t, root, "before.txt", []byte("original caption"))
	sid := importScan(t, s, root)
	aid := assetIDAt(t, s, sid, "before.png")
	items, sources, e := s.selection(ctx, Selection{AssetIDs: []string{aid}})
	must(t, e)
	items[0].Target = "after.png"
	roots, close, e := s.openRoots(ctx, sources)
	must(t, e)
	defer close()
	must(t, s.prepareItems(ctx, items, roots, "rename"))
	op := id()
	must(t, s.persistOperation(ctx, op, "rename", sources, items))
	put(t, root, "after.txt", []byte("foreign caption"))
	wantError(t, s.applyOperation(ctx, op, "rename", items, roots), "target_name_conflict")
	if !exists(t, root, "before.png") || exists(t, root, "after.png") || str(imageAt(t, s, sid, "before.png"), "asset_id") != aid {
		t.Fatal("rename moved an image before validating the whole pair")
	}
	must(t, s.rollbackOperation(ctx, op, "rename", items, roots))
	checkDiskText(t, root, "before.txt", "original caption")
	checkDiskText(t, root, "after.txt", "foreign caption")
}

func TestScanRetainsRenamedIDWhenOldPathIsReused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		width int
	}{{"same dimensions", 16}, {"different dimensions", 24}} {
		t.Run(tc.name, func(t *testing.T) {
			s := testService(t)
			ctx := s.ctx
			root := t.TempDir()
			makeImage := func(width int, c color.RGBA) []byte {
				img := image.NewRGBA(image.Rect(0, 0, width, 8))
				for y := 0; y < 8; y++ {
					for x := 0; x < width; x++ {
						img.SetRGBA(x, y, c)
					}
				}
				var b bytes.Buffer
				must(t, png.Encode(&b, img))
				return b.Bytes()
			}
			old := makeImage(16, color.RGBA{B: 255, A: 255})
			fresh := makeImage(tc.width, color.RGBA{R: 255, A: 255})
			put(t, root, "mark.png", old)
			put(t, root, "mark.txt", []byte("original caption"))
			sid := importScan(t, s, root)
			oldID := assetIDAt(t, s, sid, "mark.png")
			_, e := s.Rename(ctx, oldID, "final")
			must(t, e)
			put(t, root, "mark.png", fresh)
			put(t, root, "mark.txt", []byte("new caption"))
			_, e = s.Scan(ctx, sid)
			must(t, e)
			newID := str(imageAt(t, s, sid, "mark.png"), "asset_id")
			if newID == oldID {
				t.Fatal("new image reused the renamed ID")
			}
			_, e = s.Scan(ctx, sid)
			must(t, e)
			if len(allImages(t, s, sid)) != 2 {
				t.Fatal("repeated scan did not keep both assets")
			}
			for _, asset := range []struct {
				id, rel, caption string
				image            []byte
			}{{oldID, "final.png", "original caption", old}, {newID, "mark.png", "new caption", fresh}} {
				f, row, e := s.OpenImage(ctx, asset.id)
				must(t, e)
				b, e := io.ReadAll(f)
				must(t, f.Close())
				must(t, e)
				a, e := s.GetAnnotation(ctx, asset.id)
				must(t, e)
				if str(row, "relative_path") != asset.rel || !bytes.Equal(b, asset.image) || str(a, "content") != asset.caption {
					t.Fatalf("mismatched image/TXT pair for %s: %+v %+v", asset.id, row, a)
				}
			}
		})
	}
}

func TestDirectoryTrashOnlyOwnsItsMovedMembers(t *testing.T) {
	for _, kind := range []string{"restore", "purge"} {
		t.Run(kind, func(t *testing.T) {
			s := testService(t)
			ctx := s.ctx
			root := t.TempDir()
			picture(t, root, "dir/deep/original.png")
			picture(t, root, "dir/remains.png")
			put(t, root, "dir/deep/original.txt", []byte("earlier caption"))
			put(t, root, "dir/unindexed.bin", []byte("moves with directory"))
			sid := importScan(t, s, root)
			childID, parentID := assetIDAt(t, s, sid, "dir/deep/original.png"), assetIDAt(t, s, sid, "dir/remains.png")
			_, e := s.Rename(ctx, childID, "renamed")
			must(t, e)
			child, e := s.Trash(ctx, Selection{AssetIDs: []string{childID}})
			must(t, e)
			parent, e := s.Trash(ctx, Selection{DirectoryIDs: []string{DirectoryID(sid, "dir")}})
			must(t, e)
			parentTrash := path.Join(".ldos/trash", parent.OperationID, "files/dir")
			checkDiskText(t, root, path.Join(parentTrash, "unindexed.bin"), "moves with directory")
			if kind == "restore" {
				_, e = s.Restore(ctx, parent.OperationID)
				must(t, e)
				if !exists(t, root, "dir/remains.png") || str(imageAt(t, s, sid, "dir/remains.png"), "lifecycle_state") != "active" {
					t.Fatal("parent's member was not restored")
				}
			} else {
				_, e = s.Purge(ctx, parent.OperationID)
				must(t, e)
				_, e = s.GetImage(ctx, parentID)
				wantError(t, e, "asset_not_found")
				if exists(t, root, parentTrash) {
					t.Fatal("parent's tree was not purged")
				}
			}
			a, e := s.GetImage(ctx, childID)
			must(t, e)
			if str(a, "lifecycle_state") != "trashed" || exists(t, root, "dir/deep/renamed.png") {
				t.Fatal("parent operation affected earlier child", a)
			}
			checkDiskText(t, root, path.Join(".ldos/trash", child.OperationID, "files/dir/deep/renamed.txt"), "earlier caption")
			_, e = s.Restore(ctx, child.OperationID)
			must(t, e)
			_, e = s.Scan(ctx, sid)
			must(t, e)
			a = imageAt(t, s, sid, "dir/deep/renamed.png")
			if str(a, "lifecycle_state") != "active" || str(a, "asset_id") != childID || !exists(t, root, "dir/deep/renamed.png") {
				t.Fatal(a)
			}
			checkDiskText(t, root, "dir/deep/renamed.txt", "earlier caption")
		})
	}
}

func TestSourceCoversFollowVisibleRootAssets(t *testing.T) {
	s := testService(t)
	ctx := s.ctx
	root := t.TempDir()
	for _, rel := range []string{"1.png", "sub/2.png", "3.png", "sub/deep/10.png"} {
		picture(t, root, rel)
	}
	sid := importScan(t, s, root)
	one := assetIDAt(t, s, sid, "1.png")
	two := assetIDAt(t, s, sid, "sub/2.png")
	three := assetIDAt(t, s, sid, "3.png")
	ten := assetIDAt(t, s, sid, "sub/deep/10.png")
	d, e := s.RootDirectory(ctx, sid)
	must(t, e)
	if ids := d["cover_asset_ids"].([]string); len(ids) != 4 || ids[3] != ten {
		t.Fatal(d)
	}
	list, e := s.ListSources(ctx)
	must(t, e)
	source := list[0]
	if source["root_directory_id"] != d["directory_id"] || source["cover_asset_ids_json"] != nil || source["canonical_root_key"] != nil {
		t.Fatal(source)
	}
	if ids := source["cover_asset_ids"].([]string); len(ids) != 3 || ids[0] != one || ids[1] != two || ids[2] != three {
		t.Fatal(source)
	}
	_, e = s.Trash(ctx, Selection{AssetIDs: []string{one, three}})
	must(t, e)
	source, e = s.GetSource(ctx, sid)
	must(t, e)
	if ids := source["cover_asset_ids"].([]string); len(ids) != 2 || ids[0] != two || ids[1] != ten {
		t.Fatal(source)
	}
	_, e = s.Trash(ctx, Selection{DirectoryIDs: []string{DirectoryID(sid, "sub")}})
	must(t, e)
	source, e = s.GetSource(ctx, sid)
	must(t, e)
	if ids := source["cover_asset_ids"].([]string); ids == nil || len(ids) != 0 {
		t.Fatal(source)
	}
}

func TestDirectorySubtreeUsesExactLinuxPath(t *testing.T) {
	s := testService(t)
	ctx := s.ctx
	root := t.TempDir()
	for _, rel := range []string{"Art/one.png", "Art/sub/three.png", "art/two.png", "Artist/four.png"} {
		picture(t, root, rel)
	}
	sid := importScan(t, s, root)
	did := DirectoryID(sid, "Art")
	one, three := assetIDAt(t, s, sid, "Art/one.png"), assetIDAt(t, s, sid, "Art/sub/three.png")
	d, e := s.GetDirectory(ctx, did)
	must(t, e)
	covers := d["cover_asset_ids"].([]string)
	if num(d, "recursive_asset_count") != 2 || len(covers) != 2 || covers[0] != one || covers[1] != three {
		t.Fatal(d)
	}
	page, e := s.ListImages(ctx, ImageQuery{DirectoryID: did, IncludeDescendants: true})
	must(t, e)
	if len(page.Assets) != 2 || str(page.Assets[0], "asset_id") != one || str(page.Assets[1], "asset_id") != three {
		t.Fatal(page)
	}
	op, e := s.Trash(ctx, Selection{DirectoryIDs: []string{did}})
	must(t, e)
	if exists(t, root, "Art") || str(imageAt(t, s, sid, "Art/sub/three.png"), "lifecycle_state") != "trashed" {
		t.Fatal("selected subtree was not moved")
	}
	for _, rel := range []string{"art/two.png", "Artist/four.png"} {
		if !exists(t, root, rel) || str(imageAt(t, s, sid, rel), "lifecycle_state") != "active" {
			t.Fatalf("sibling outside subtree was affected: %s", rel)
		}
	}
	_, e = s.Purge(ctx, op.OperationID)
	must(t, e)
	for _, rel := range []string{"art/two.png", "Artist/four.png"} {
		a, e := s.GetImage(ctx, assetIDAt(t, s, sid, rel))
		must(t, e)
		if str(a, "lifecycle_state") != "active" || !exists(t, root, rel) {
			t.Fatal(a)
		}
	}
}

func TestRestoreLastImageRebuildsAncestorsAfterScan(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	root := t.TempDir()
	picture(t, root, "top/deep/last.png")
	put(t, root, "top/deep/last.txt", []byte("restored caption"))
	must(t, os.MkdirAll(filepath.Join(root, "top/empty"), 0755))
	sid := importScan(t, s, root)
	aid := assetIDAt(t, s, sid, "top/deep/last.png")
	op, e := s.Trash(ctx, Selection{AssetIDs: []string{aid}})
	must(t, e)
	_, e = s.Scan(ctx, sid)
	must(t, e)
	must(t, s.Stop())
	s, e = New(ctx, Dependencies{Store: s.db, Settings: s.settings})
	must(t, e)
	t.Cleanup(func() { must(t, s.Stop()) })
	must(t, s.Start())
	_, e = s.GetDirectory(ctx, DirectoryID(sid, "top"))
	wantError(t, e, "directory_not_found")
	_, e = s.Restore(ctx, op.OperationID)
	must(t, e)
	checkDiskText(t, root, "top/deep/last.txt", "restored caption")
	if !exists(t, root, "top/deep/last.png") || str(imageAt(t, s, sid, "top/deep/last.png"), "asset_id") != aid {
		t.Fatal("image and ID were not restored together")
	}
	for _, rel := range []string{"", "top", "top/deep"} {
		entries, e := s.DirectoryEntries(ctx, DirectoryID(sid, rel), ImageQuery{})
		must(t, e)
		d := entries["directory"].(Row)
		covers := d["cover_asset_ids"].([]string)
		if num(d, "recursive_asset_count") != 1 || len(covers) != 1 || covers[0] != aid {
			t.Fatal(d)
		}
		if rel == "top/deep" {
			if assets := entries["assets"].([]Row); len(assets) != 1 || str(assets[0], "asset_id") != aid {
				t.Fatal(entries)
			}
		} else if dirs := entries["directories"].([]Row); len(dirs) != 1 {
			t.Fatal(entries)
		}
	}
	_, e = s.GetDirectory(ctx, DirectoryID(sid, "top/empty"))
	wantError(t, e, "directory_not_found")
}
