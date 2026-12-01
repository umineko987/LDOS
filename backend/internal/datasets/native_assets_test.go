package datasets

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"ldos/backend/internal/gallerycatalog"
)

func TestNativePageMembershipSurvivesRenameAndUndo(t *testing.T) {
	f := newFixture(t, nil)
	gallery, err := gallerycatalog.New(f.ctx, gallerycatalog.Dependencies{Store: f.db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gallery.Stop() })
	const directory = "exhentai/work-42%2Ftoken/page-000007"
	const original = directory + "/page-000007.png"
	const renamed = directory + "/keep.png"
	const metadata = `{"site":"exhentai","work_id":"42/token","page":7,"title":"Source title"}`
	const caption = "edited annotation"
	if err := os.MkdirAll(filepath.Join(f.root, directory), 0700); err != nil {
		t.Fatal(err)
	}
	img, err := os.Create(filepath.Join(f.root, original))
	if err != nil {
		t.Fatal(err)
	}
	encodeErr := png.Encode(img, image.NewGray(image.Rect(0, 0, 4, 3)))
	if closeErr := img.Close(); encodeErr != nil || closeErr != nil {
		t.Fatalf("write image: %v, %v", encodeErr, closeErr)
	}
	for rel, data := range map[string]string{original + ".json": metadata, gallerycatalog.CaptionRelativePath(original): caption} {
		if err := os.WriteFile(filepath.Join(f.root, rel), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gallery.Scan(f.ctx, f.source); err != nil {
		t.Fatal(err)
	}
	key := gallerycatalog.NativeImageKey{Site: "exhentai", WorkID: "42/token", Page: 7}
	row, err := f.db.QueryRow(f.ctx, "SELECT id FROM gallery_assets WHERE source_id=? AND relative_path=?", f.source, original)
	if err != nil || row == nil {
		t.Fatalf("lookup asset id: %v %v", row, err)
	}
	assetID := str(row["id"])
	assertMembership := func(want string) {
		t.Helper()
		assets, err := NativeImageAssets(f.ctx, f.db, f.dataset, key.Site, []string{key.WorkID})
		if err != nil || assets[key] != want {
			t.Fatalf("native page assets = %v, %v; want %q", assets, err, want)
		}
	}
	assertBytes := func(rel, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(f.root, rel))
		if err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v; want %q", rel, b, err, want)
		}
	}
	assertMembership(assetID)
	if _, err := gallery.Rename(f.ctx, assetID, "keep"); err != nil {
		t.Fatal(err)
	}
	if _, err := gallery.Scan(f.ctx, f.source); err != nil {
		t.Fatal(err)
	}
	assertMembership(assetID)
	assertBytes(renamed+".json", metadata)
	if _, err := os.Stat(filepath.Join(f.root, original+".json")); !os.IsNotExist(err) {
		t.Fatalf("old sidecar still present: %v", err)
	}
	trash, err := gallery.Trash(f.ctx, gallerycatalog.Selection{AssetIDs: []string{assetID}})
	if err != nil {
		t.Fatal(err)
	}
	assertMembership("")
	assertBytes(filepath.Join(".ldos/trash", trash.OperationID, "files", renamed+".json"), metadata)
	if _, err := gallery.Undo(f.ctx, trash.OperationID); err != nil {
		t.Fatal(err)
	}
	assertMembership(assetID)
	assertBytes(renamed+".json", metadata)
	assertBytes(gallerycatalog.CaptionRelativePath(renamed), caption)
}
