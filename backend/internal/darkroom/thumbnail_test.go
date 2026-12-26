package darkroom

import (
	"bytes"
	"database/sql"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

func TestPrivateThumbnailVersions(t *testing.T) {
	f := newFixture(t, "ok")
	mux := http.NewServeMux()
	f.Register(mux)
	get := func(dataset, query, tag string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v1/datasets/"+dataset+"/assets/a/thumbnail"+query, nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("thumbnail%s: got %d, want %d", query, w.Code, code)
		}
		return w
	}
	get(f.id, "?size=257", "", 422)
	get(f.id, "?size=large", "", 422)
	original := get(f.id, "", "", 200)
	snap, _, err := f.Library.Read(f.ctx, f.id, "a", "")
	check(t, err)
	version, err := f.Library.Crop(f.ctx, f.id, snap, imageedit.CropRect{X: 2, Y: 2, Width: 80, Height: 60})
	check(t, err)
	adopted := get(f.id, "?rev=1", original.Header().Get("ETag"), 200)
	tag := adopted.Header().Get("ETag")
	img, err := png.Decode(bytes.NewReader(adopted.Body.Bytes()))
	check(t, err)
	if tag == "" || img.Bounds().Size() != image.Pt(80, 60) || color.NRGBAModel.Convert(img.At(1, 1)) != (color.NRGBA{R: 6, G: 6, B: 100, A: 6}) {
		t.Fatal("private PNG enlarged or lost exact transparent pixels")
	}
	get(f.id, "?rev=1&size=256", tag, 304)
	get(f.id, "?rev=1&version="+version, tag, 304)
	get(f.other, "?version="+version, tag, 404)
	for _, w := range []*httptest.ResponseRecorder{get(f.other, "", tag, 200), get(f.id, "?version=original&rev=1", tag, 200)} {
		if !bytes.Equal(w.Body.Bytes(), original.Body.Bytes()) {
			t.Fatal("private version leaked into a different dataset or original")
		}
	}
	check(t, f.Library.Decide(f.ctx, f.id, "undo", []datasetimages.Decision{{AssetID: "a", Revision: 1}}))
	get(f.id, "?rev=1", tag, 409)
	undo := get(f.id, "?rev=2", tag, 200)
	if !bytes.Equal(undo.Body.Bytes(), original.Body.Bytes()) {
		t.Fatal("undo returned stale crop")
	}
	check(t, f.Library.Decide(f.ctx, f.id, "restore", []datasetimages.Decision{{AssetID: "a", VersionID: version, Revision: 2}}))
	restored := get(f.id, "?rev=3", tag, 200)
	if !bytes.Equal(restored.Body.Bytes(), adopted.Body.Bytes()) {
		t.Fatal("restore did not return adopted pixels")
	}
	tag = restored.Header().Get("ETag")
	snap, _, err = f.Library.Read(f.ctx, f.id, "a", "")
	check(t, err)
	blob := filepath.Join(datasetimages.Directory(f.Library.SettingsDir), snap.SHA+".png")
	check(t, os.Rename(blob, blob+".old"))
	check(t, os.Symlink(blob+".old", blob))
	get(f.id, "?rev=3", tag, 404)
	check(t, os.Remove(blob))
	check(t, os.Rename(blob+".old", blob))
	tag = get(f.id, "?rev=3", "", 200).Header().Get("ETag")
	check(t, os.WriteFile(filepath.Join(f.dir, "private-file-a.png"), []byte("changed"), 0600))
	get(f.id, "?rev=3", tag, 409)
	check(t, f.Library.Store.WriteTransaction(f.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM dataset_roots WHERE dataset_id=?", f.id)
		return err
	}))
	get(f.id, "?rev=3", tag, 404)
}

func TestPrivateThumbnailTiers(t *testing.T) {
	f := newFixture(t, "ok")
	src := image.NewNRGBA(image.Rect(0, 0, 1600, 400))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i], src.Pix[i+3] = 255, 128
	}
	var b bytes.Buffer
	check(t, png.Encode(&b, src))
	path := filepath.Join(f.dir, "private-file-a.png")
	check(t, os.WriteFile(path, b.Bytes(), 0600))
	st, err := os.Stat(path)
	check(t, err)
	check(t, f.Library.Store.WriteTransaction(f.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE gallery_assets SET width=1600,height=400,size_bytes=?,modified_ns=? WHERE id='a'", st.Size(), st.ModTime().UnixNano())
		return err
	}))
	snap, _, err := f.Library.Read(f.ctx, f.id, "a", "")
	check(t, err)
	_, err = f.Library.Crop(f.ctx, f.id, snap, imageedit.CropRect{Width: 1536, Height: 384})
	check(t, err)
	mux := http.NewServeMux()
	f.Register(mux)
	last := ""
	for _, size := range []int{256, 512, 768, 1024} {
		url := "/api/v1/datasets/" + f.id + "/assets/a/thumbnail?rev=1&size=" + strconv.Itoa(size)
		var responses [3]*httptest.ResponseRecorder
		var wg sync.WaitGroup
		for i := range responses {
			wg.Go(func() {
				r := httptest.NewRequest("GET", url, nil)
				r.Header.Set("If-None-Match", last)
				responses[i] = httptest.NewRecorder()
				mux.ServeHTTP(responses[i], r)
			})
		}
		wg.Wait()
		last = responses[0].Header().Get("ETag")
		for _, w := range responses {
			if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || last == "" || w.Header().Get("ETag") != last || !bytes.Equal(w.Body.Bytes(), responses[0].Body.Bytes()) {
				t.Fatalf("concurrent %dpx response mismatch: status %d", size, w.Code)
			}
		}
		img, err := png.Decode(responses[0].Body)
		check(t, err)
		if img.Bounds().Size() != image.Pt(size, size/4) || color.NRGBAModel.Convert(img.At(5, 5)) != (color.NRGBA{R: 255, A: 128}) {
			t.Fatalf("bad %dpx private thumbnail: %v %v", size, img.Bounds(), img.At(5, 5))
		}
	}
}
