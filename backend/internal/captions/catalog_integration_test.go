package captions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ldos/backend/internal/config"
	"ldos/backend/internal/gallerycatalog"
)

func catalogCaptionDeps(deps Dependencies, cat *gallerycatalog.Service) Dependencies {
	convert := func(r gallerycatalog.Row) Annotation {
		a := Annotation{AssetID: Text(r["asset_id"]), State: Text(r["txt_state"]), DiskVersion: Text(r["disk_version"]), TXTVersion: Number(r["txt_version"]), Error: Text(r["error"])}
		a.TargetPath = Text(r["target_path"])
		if r["content"] != nil {
			v := Text(r["content"])
			a.Content = &v
		}
		return a
	}
	deps.ReadAnnotations = func(ctx context.Context, ids []string, track string) (map[string]Annotation, error) {
		rows, e := cat.ReadTrackAnnotations(ctx, ids, track)
		out := map[string]Annotation{}
		for k, r := range rows {
			out[k] = convert(r)
		}
		return out, e
	}
	deps.WriteAnnotation = func(ctx context.Context, id string, v *string, o AnnotationWrite) (Annotation, error) {
		r, e := cat.WriteAnnotation(ctx, id, v, gallerycatalog.AnnotationWrite{Track: o.Track, ExpectedTargetPath: o.TargetPath, ExpectedTxtVersion: o.TXTVersion, ExpectedDiskVersion: o.DiskVersion, PreserveBOM: o.BOM})
		var ge *gallerycatalog.Error
		if errors.As(e, &ge) {
			e = &Error{Status: ge.Status, Code: ge.Code, Message: ge.Error()}
		}
		return convert(r), e
	}
	deps.WithSources = cat.WithSources
	return deps
}
func TestNativeCatalogGuardsAndSearchIndex(t *testing.T) {
	f := newFixture(t)
	f.put("a", ptr("original"))
	must(t, os.WriteFile(filepath.Join(f.root, "a.png"), []byte("image"), 0600))
	f.exec(`INSERT INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at) VALUES('source','imported','Source',?,?,1,1)`, f.root, f.root)
	f.exec(`INSERT INTO gallery_directories(id,source_id,relative_path,name,sort_key,created_at,updated_at) VALUES('root','source','','Source','',1,1)`)
	f.exec(`INSERT INTO gallery_assets(id,source_id,directory_id,relative_path,name,extension,sort_key,size_bytes,modified_ns,txt_relative_path,txt_state,created_at,updated_at) VALUES('a','source','root','a.png','a.png','.png','a',5,1,'a.txt','normal',1,1)`)
	cat, e := gallerycatalog.New(context.Background(), gallerycatalog.Dependencies{Store: f.db, Settings: config.Settings{RuntimeDir: filepath.Join(f.root, "runtime")}})
	must(t, e)
	defer cat.Stop()
	deps := catalogCaptionDeps(f.s.deps, cat)
	must(t, f.s.Stop())
	f.s, e = New(context.Background(), deps)
	must(t, e)
	srcOwner := captionOwner{id: "source", source: true}
	a, e := f.s.read(context.Background(), []string{"a"}, "tags")
	must(t, e)
	// Direct gallery-source edit updates raw disk & search index.
	r, e := f.s.edit(context.Background(), srcOwner, "a", "searchable, caption", a["a"].DiskVersion)
	must(t, e)
	indexed, e := f.db.QueryRow(context.Background(), "SELECT txt_content FROM gallery_search_index WHERE asset_id='a'")
	must(t, e)
	if Text(indexed["txt_content"]) != "searchable, caption" {
		t.Fatal(indexed)
	}
	_, e = f.s.Undo(context.Background(), Text(r["batch_id"]))
	must(t, e)
	// Dataset edit writes to dataset_captions overlay without mutating gallery_search_index or raw disk,
	// until explicit SyncToGallery is invoked.
	dsEntries, e := f.s.readForOwner(context.Background(), captionOwner{id: "d"}, []string{"a"})
	must(t, e)
	_, e = f.s.Edit(context.Background(), "d", "a", "overlay, caption", dsEntries["a"].DiskVersion)
	must(t, e)
	if f.value("a") != "original" {
		t.Fatalf("dataset edit mutated raw disk: %q", f.value("a"))
	}
	preview, e := f.s.SyncToGallery(t.Context(), "d", SyncToGalleryOptions{DryRun: true, SampleLimit: 10})
	must(t, e)
	if dirs := preview["target_directories"].([]string); len(dirs) != 1 || dirs[0] != f.root {
		t.Fatalf("sync preview destinations: %v", dirs)
	}
	// A change of destination alone invalidates approval, even without diff samples.
	read := f.s.deps.ReadAnnotations
	f.s.deps.ReadAnnotations = func(ctx context.Context, ids []string, track string) (map[string]Annotation, error) {
		rows, err := read(ctx, ids, track)
		if err == nil {
			a := rows["a"]
			a.TargetPath = filepath.Join(f.root, "moved", "a.txt")
			rows["a"] = a
		}
		return rows, err
	}
	_, e = f.s.SyncToGallery(t.Context(), "d", SyncToGalleryOptions{PreviewToken: Text(preview["preview_token"])})
	code(t, e, "sync_preview_changed")
	// The preview and the batch snapshot agree, but the destination under the
	// catalog's source lock differs. The individual write must still be refused.
	moved, e := f.s.SyncToGallery(t.Context(), "d", SyncToGalleryOptions{DryRun: true})
	must(t, e)
	if got := moved["review"].(Row)["items"].([]Row)[0]; got["reason"] != "target_changed" || got["target_path"] != filepath.Join(f.root, "moved", "a.txt") {
		t.Fatalf("redirect was not flagged for review: %v", got)
	}
	blocked, e := f.s.SyncToGallery(t.Context(), "d", SyncToGalleryOptions{PreviewToken: Text(moved["preview_token"]), ApprovedReviewIDs: []string{"a"}})
	must(t, e)
	if blocked["stats"].(map[string]int)["conflicts"] != 1 || f.value("a") != "original" {
		t.Fatalf("wrote to unapproved destination: %v", blocked)
	}
	f.s.deps.ReadAnnotations = read
	syncRes, e := f.s.SyncToGallery(t.Context(), "d", SyncToGalleryOptions{PreviewToken: Text(preview["preview_token"])})
	must(t, e)
	if syncRes["stats"].(map[string]int)["written"] != 1 || f.value("a") != "overlay, caption" {
		t.Fatalf("sync-to-gallery failed: %v disk=%q", syncRes, f.value("a"))
	}
	indexed, e = f.db.QueryRow(context.Background(), "SELECT txt_content FROM gallery_search_index WHERE asset_id='a'")
	must(t, e)
	if Text(indexed["txt_content"]) != "overlay, caption" {
		t.Fatal(indexed)
	}
	// Restore original disk state and test raw disk guards on source owner.
	a, e = f.s.read(context.Background(), []string{"a"}, "tags")
	must(t, e)
	must(t, os.WriteFile(filepath.Join(f.root, "a.txt"), []byte("external"), 0600))
	_, e = f.s.edit(context.Background(), srcOwner, "a", "clobber", a["a"].DiskVersion)
	code(t, e, "caption_version_conflict")
	f.exec("UPDATE gallery_assets SET txt_state='pair_conflict' WHERE id='a'")
	_, e = f.s.edit(context.Background(), srcOwner, "a", "clobber", "v")
	code(t, e, "caption_not_editable")
	f.exec("UPDATE gallery_assets SET txt_state='normal' WHERE id='a'")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	must(t, os.WriteFile(outside, []byte("protected"), 0600))
	must(t, os.Remove(filepath.Join(f.root, "a.txt")))
	must(t, os.Symlink(outside, filepath.Join(f.root, "a.txt")))
	r, e = f.s.runOps(context.Background(), srcOwner, OpsOptions{AssetIDs: []string{"a"}, Ops: []Op{{Op: "add", Tags: []string{"clobber"}}}})
	must(t, e)
	if r["stats"].(map[string]int)["skipped"] != 1 {
		t.Fatal(r)
	}
	b, e := os.ReadFile(outside)
	must(t, e)
	if string(b) != "protected" {
		t.Fatal("escaped source")
	}
	f.exec("UPDATE gallery_sources SET availability='offline' WHERE id='source'")
	r, e = f.s.runOps(context.Background(), srcOwner, OpsOptions{AssetIDs: []string{"a"}, Ops: []Op{{Op: "add", Tags: []string{"x"}}}})
	must(t, e)
	if r["stats"].(map[string]int)["written"] != 0 {
		t.Fatal(r)
	}
}
