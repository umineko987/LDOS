package gallerycatalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeProvenanceProjectionPreservesCaption(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	const rel = "pixiv/work-101/page-000003/page-000003.png"
	const caption = "An edited caption, not source tags"
	picture(t, root, rel)
	put(t, root, rel+".json", []byte(`{"site":"pixiv","work_id":"101","page":3,"source_url":"https://www.pixiv.net/artworks/101","title":"Original title","author":"Original artist","quality":"original","date":"2024-11-17","tags":["source tag"]}`))
	put(t, root, CaptionRelativePath(rel), []byte(caption))
	source := importScan(t, s, root)
	asset := imageAt(t, s, source, rel)
	mux := http.NewServeMux()
	s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/gallery/assets/"+str(asset, "asset_id"), nil))
	var detail struct {
		Asset struct {
			Provenance *NativeProvenance `json:"provenance"`
		} `json:"asset"`
	}
	if w.Code != 200 {
		t.Fatalf("detail returned %d: %s", w.Code, w.Body.String())
	}
	must(t, json.Unmarshal(w.Body.Bytes(), &detail))
	p := detail.Asset.Provenance
	if p == nil || p.Site != "pixiv" || p.WorkID != "101" || p.Page != 3 || p.Quality != "original" || p.Date != "2024-11-17" || p.SourceURL != "https://www.pixiv.net/artworks/101" {
		t.Fatalf("wrong provenance: %+v", p)
	}
	contents, err := os.ReadFile(filepath.Join(root, CaptionRelativePath(rel)))
	must(t, err)
	if string(contents) != caption {
		t.Fatalf("caption was changed: %q", contents)
	}
}

func TestRenameLeavesUnownedJSONInPlace(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	const data = `{"site":"pixiv","work_id":"101","page":3}`
	const ordinary = "ordinary/image.png"
	const native = "pixiv/work-101/page-000003/image.png"
	picture(t, root, ordinary)
	picture(t, root, native)
	put(t, root, ordinary+".json", []byte(data))
	outside := t.TempDir()
	put(t, outside, "provenance.json", []byte(data))
	must(t, os.Symlink(filepath.Join(outside, "provenance.json"), filepath.Join(root, native+".json")))
	sid := importScan(t, s, root)
	for _, rel := range []string{ordinary, native} {
		_, err := s.Rename(s.ctx, assetIDAt(t, s, sid, rel), "renamed")
		must(t, err)
		if _, err := os.Lstat(filepath.Join(root, rel+".json")); err != nil {
			t.Fatalf("unowned sidecar %s was moved: %v", rel, err)
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.Dir(rel), "renamed.png.json")); !os.IsNotExist(err) {
			t.Fatalf("unexpected destination sidecar for %s: %v", rel, err)
		}
	}
}
