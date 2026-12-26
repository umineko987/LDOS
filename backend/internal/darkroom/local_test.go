package darkroom

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

func (f *fixture) target(asset string) Target {
	snap, _, e := f.Library.Read(f.ctx, f.id, asset, "")
	check(f.t, e)
	return Target{asset, snap.Revision, snap.ContentVersion}
}
func (f *fixture) imageSQL(query string, args ...any) {
	f.t.Helper()
	check(f.t, f.Library.Store.WriteTransaction(f.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}))
}

func (f *fixture) failCropCommit() {
	// Unlike an aborting trigger, a deferred reference fails COMMIT after
	// the pending file has already been renamed to its content digest.
	f.imageSQL(`CREATE TABLE crop_guard (id TEXT REFERENCES datasets(id) DEFERRABLE INITIALLY DEFERRED)`)
	f.imageSQL(`CREATE TRIGGER fail_commit AFTER INSERT ON dataset_image_history BEGIN INSERT INTO crop_guard VALUES('missing'); END`)
}

func TestRejectedCropLeavesNoBlobOrHistory(t *testing.T) {
	f := newFixture(t, "ok")
	req := Crop{f.target("a"), imageedit.CropRect{X: 8, Y: 9, Width: 48, Height: 64}}
	checkEmpty := func() {
		t.Helper()
		files, err := os.ReadDir(datasetimages.Directory(f.Library.SettingsDir))
		if !os.IsNotExist(err) {
			check(t, err)
		}
		versions, err := f.Library.List(f.ctx, f.id, "a")
		check(t, err)
		history, err := f.Library.History(f.ctx, f.id, "a")
		check(t, err)
		if len(files) != 0 || len(versions) != 0 || len(history) != 0 || f.target("a").Revision != 0 {
			t.Fatalf("failed crop left files %v, versions %v, history %v", files, versions, history)
		}
	}
	f.imageSQL(`INSERT INTO dataset_stage_runs(id,dataset_id,stage,status,created_at,updated_at) VALUES('running',?,'tag','running',1,1)`, f.id)
	if _, err := f.Crop(f.ctx, f.id, req); !errors.Is(err, datasetimages.ErrBusy) {
		t.Fatal(err)
	}
	checkEmpty()
	f.imageSQL(`DELETE FROM dataset_stage_runs WHERE id='running'`)
	f.imageSQL(`CREATE TRIGGER abort_history AFTER INSERT ON dataset_image_history BEGIN SELECT RAISE(ABORT, 'history failed'); END`)
	if _, err := f.Crop(f.ctx, f.id, req); err == nil {
		t.Fatal("crop committed despite history failure")
	}
	checkEmpty()
	f.imageSQL(`DROP TRIGGER abort_history`)
	f.failCropCommit()
	if _, err := f.Crop(f.ctx, f.id, req); err == nil {
		t.Fatal("crop committed despite deferred constraint failure")
	}
	checkEmpty()
}

func TestCropRollbackProtectsSharedBlob(t *testing.T) {
	f := newFixture(t, "ok")
	req := Crop{f.target("a"), imageedit.CropRect{X: 8, Y: 9, Width: 48, Height: 64}}
	other, err := f.Crop(f.ctx, f.other, req)
	check(t, err)
	snap, before, err := f.Library.Read(f.ctx, f.other, "a", "")
	check(t, err)
	path := filepath.Join(datasetimages.Directory(f.Library.SettingsDir), snap.SHA+".png")
	owned, err := os.Stat(path)
	check(t, err)
	f.imageSQL(`CREATE TRIGGER abort_head AFTER INSERT ON dataset_image_heads BEGIN SELECT RAISE(ABORT, 'head failed'); END`)
	if _, err := f.Crop(f.ctx, f.id, req); err == nil {
		t.Fatal("crop committed despite head failure")
	}
	if _, _, err := f.Library.Read(f.ctx, f.other, "a", ""); err != nil {
		t.Fatal("rollback removed another dataset's image", err)
	}
	f.imageSQL(`DROP TRIGGER abort_head`)
	_, err = f.Crop(f.ctx, f.id, req)
	check(t, err)
	after, data, err := f.Library.Read(f.ctx, f.other, "a", "")
	check(t, err)
	st, err := os.Stat(path)
	check(t, err)
	if !os.SameFile(st, owned) || after.VersionID != other.VersionID || !bytes.Equal(before, data) {
		t.Fatal("rollback or digest reuse replaced another dataset's private PNG")
	}

	// A new publication can also repair a missing, still-referenced digest.
	// On COMMIT failure the cleanup must see those other references.
	check(t, os.Remove(path))
	f.failCropCommit()
	req.Target = f.target("b")
	if _, err := f.Crop(f.ctx, f.id, req); err == nil {
		t.Fatal("crop committed despite deferred constraint failure")
	}
	_, data, err = f.Library.Read(f.ctx, f.other, "a", "")
	check(t, err)
	if !bytes.Equal(before, data) {
		t.Fatal("cleanup unlinked a digest referenced by another dataset")
	}
}

func TestCropAtomicPrivateHistory(t *testing.T) {
	f := newFixture(t, "ok")
	req := Crop{f.target("a"), imageedit.CropRect{X: 32, Y: 16, Width: 48, Height: 64}}
	result, e := f.Crop(f.ctx, f.id, req)
	check(t, e)
	snap, raw, e := f.Library.Read(f.ctx, f.id, "a", "")
	check(t, e)
	if snap.Revision != 1 || snap.VersionID != result.VersionID || snap.Width != 48 || snap.Height != 64 {
		t.Fatal(snap)
	}
	img, e := imageedit.Decode(raw)
	check(t, e)
	before, e := imageedit.Decode(f.src)
	check(t, e)
	for y := 0; y < 64; y++ {
		for x := 0; x < 48; x++ {
			if img.NRGBAAt(x, y) != before.NRGBAAt(x+32, y+16) {
				t.Fatal("sample mismatch")
			}
		}
	}
	if _, e := f.Crop(f.ctx, f.id, req); !errors.Is(e, datasetimages.ErrConflict) {
		t.Fatal(e)
	}
	rows, e := f.Library.List(f.ctx, f.id, "a")
	check(t, e)
	data, _ := json.Marshal(rows)
	if len(rows) != 1 || !bytes.Contains(data, []byte(`"x":32`)) || rows[0]["state"] != "accepted" {
		t.Fatal(string(data))
	}
	req.Target = f.target("a")
	req.Box = imageedit.CropRect{X: 2, Y: 4, Width: 9, Height: 12}
	_, e = f.Crop(f.ctx, f.id, req)
	check(t, e)
	for i, id := range []string{result.VersionID, "", result.VersionID} {
		check(t, f.Library.Decide(f.ctx, f.id, "restore", []datasetimages.Decision{{AssetID: "a", VersionID: id, Revision: int64(i + 2)}}))
		current, b, e := f.Library.Read(f.ctx, f.id, "a", "")
		check(t, e)
		if current.VersionID != id || (id == "") != bytes.Equal(f.src, b) {
			t.Fatal(current)
		}
	}
	_, other, e := f.Library.Read(f.ctx, f.other, "a", "")
	check(t, e)
	if !bytes.Equal(other, f.src) || f.calls.Load() != 0 {
		t.Fatal("cross-dataset edit or inference")
	}
}
func TestActualOutsideChangeCannotBeAcknowledged(t *testing.T) {
	f := newFixture(t, "ok")
	base, raw, e := f.Library.Read(f.ctx, f.id, "a", "")
	check(t, e)
	altered, e := imageedit.Decode(raw)
	check(t, e)
	altered.SetNRGBA(0, 0, color.NRGBA{R: 1, A: 255})
	var buf bytes.Buffer
	check(t, png.Encode(&buf, altered))
	id, e := f.Library.Add(f.ctx, datasetimages.Candidate{DatasetID: f.id, Base: base, PNG: buf.Bytes(), Detail: datasetimages.Row{"selection": f.input().Items[0].Selection, "quality": datasetimages.Row{"outside_verified": true}}})
	check(t, e)
	d := datasetimages.Decision{AssetID: "a", VersionID: id, AcknowledgeRisk: true}
	if e := f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{d}); !errors.Is(e, imageedit.ErrOutside) {
		t.Fatal(e)
	}
	if f.target("a").Revision != 0 {
		t.Fatal("outside change adopted")
	}
}
func TestExternalRoundTripStableReadAndCleanup(t *testing.T) {
	f := newFixture(t, "ok")
	target := f.target("a")
	opened, e := f.StartCopy(f.ctx, f.id, target)
	check(t, e)
	dir := filepath.Join(f.copyDir, opened.ID)
	path := filepath.Join(dir, copyName)
	if !ownedDirectory(dir) {
		t.Fatal("copy not private")
	}
	reclaimCopies(f.copyDir)
	read := func(state string, forced bool) CopyStatus {
		r, e := f.ReadCopy(f.ctx, f.id, opened.ID, forced)
		check(t, e)
		if r.State != state {
			t.Fatalf("want %s got %v", state, r)
		}
		return r
	}
	read("waiting", false)
	read("waiting", true)
	if _, e = f.ReadCopy(f.ctx, f.other, opened.ID, true); e == nil {
		t.Fatal("cross dataset read")
	}
	if _, e = f.StartCopy(f.ctx, f.id, target); e == nil {
		t.Fatal("duplicate session")
	}
	check(t, os.WriteFile(path, pixels(false)[:50], 0600))
	read("invalid", false)
	out := make(chan CopyStatus, 1)
	go func() { v, _ := f.ReadCopy(f.ctx, f.id, opened.ID, true); out <- v }()
	time.Sleep(50 * time.Millisecond)
	check(t, os.WriteFile(path+".new", pixels(false), 0600))
	check(t, os.Rename(path+".new", path))
	if v := <-out; v.State != "saving" {
		t.Fatal(v)
	}
	if list, e := f.Library.List(f.ctx, f.id, ""); e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	ready := read("ready", false)
	if ready.VersionID == "" || read("ready", true) != ready {
		t.Fatal(ready)
	}
	_, data, e := f.Library.Read(f.ctx, f.id, "a", "")
	check(t, e)
	if !bytes.Equal(data, f.src) {
		t.Fatal("premature write")
	}
	previous := ready.VersionID
	check(t, os.WriteFile(path, pixels(true), 0600))
	ready = read("ready", false)
	list, e := f.Library.List(f.ctx, f.id, "a")
	check(t, e)
	if ready.VersionID == previous || len(list) != 2 || list[1]["state"] != "rejected" {
		t.Fatal(list)
	}
	if f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{{AssetID: "a", VersionID: previous}}) == nil {
		t.Fatal("adopted a superseded save")
	}
	check(t, f.Library.Decide(f.ctx, f.id, "adopt", []datasetimages.Decision{{AssetID: "a", VersionID: ready.VersionID, AcknowledgeRisk: true}}))
	check(t, f.closeCopies(f.id, "a", ""))
	if _, e = os.Stat(dir); !os.IsNotExist(e) {
		t.Fatal("stale copy")
	}
	original, e := os.ReadFile(filepath.Join(f.dir, "private-file-a.png"))
	check(t, e)
	if !bytes.Equal(original, f.src) {
		t.Fatal("original overwritten")
	}
	if f.calls.Load() != 0 {
		t.Fatal("external edit spent tokens")
	}
}
func TestRejectedExternalSaveLeavesUnreadReplacementAvailable(t *testing.T) {
	f := newFixture(t, "ok")
	opened, err := f.StartCopy(f.ctx, f.id, f.target("a"))
	check(t, err)
	path := filepath.Join(f.copyDir, opened.ID, copyName)
	check(t, os.WriteFile(path, pixels(false), 0600))
	first, err := f.ReadCopy(f.ctx, f.id, opened.ID, true)
	check(t, err)
	mux := http.NewServeMux()
	f.Register(mux)
	reject := func(version string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"action": "reject", "items": []datasetimages.Decision{{AssetID: "a", VersionID: version}}})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/datasets/"+f.id+"/image-versions", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	check(t, os.WriteFile(path, pixels(true), 0600))
	reject(first.VersionID)
	second, err := f.ReadCopy(f.ctx, f.id, opened.ID, false)
	check(t, err)
	if second.State != "ready" || second.VersionID == "" || second.VersionID == first.VersionID {
		t.Fatalf("lost unread replacement: %+v", second)
	}
	reject(second.VersionID)
	next, err := f.ReadCopy(f.ctx, f.id, opened.ID, true)
	check(t, err)
	if next.State != "waiting" || next.VersionID != "" {
		t.Fatalf("resurrected rejected candidate: %+v", next)
	}
}

func TestExternalReplacementRollsBackOnSupersedeFailure(t *testing.T) {
	f := newFixture(t, "ok")
	opened, err := f.StartCopy(f.ctx, f.id, f.target("a"))
	check(t, err)
	path := filepath.Join(f.copyDir, opened.ID, copyName)
	check(t, os.WriteFile(path, pixels(false), 0600))
	first, err := f.ReadCopy(f.ctx, f.id, opened.ID, true)
	check(t, err)
	f.imageSQL(`CREATE TRIGGER fail_supersede BEFORE UPDATE OF state ON dataset_image_versions
		WHEN NEW.state='rejected' BEGIN SELECT RAISE(ABORT, 'reject failed'); END`)
	check(t, os.WriteFile(path, pixels(true), 0600))
	if got, err := f.ReadCopy(f.ctx, f.id, opened.ID, true); err == nil || got.VersionID != "" {
		t.Fatalf("published replacement without retiring the previous version: %+v, %v", got, err)
	}
	rows, err := f.Library.List(f.ctx, f.id, "a")
	check(t, err)
	if len(rows) != 1 || rows[0]["id"] != first.VersionID || rows[0]["state"] != "candidate" {
		t.Fatal(rows)
	}
	f.imageSQL("DROP TRIGGER fail_supersede")
	second, err := f.ReadCopy(f.ctx, f.id, opened.ID, false)
	check(t, err)
	if second.State != "ready" || second.VersionID == "" || second.VersionID == first.VersionID {
		t.Fatalf("save was consumed on rollback: %+v", second)
	}
}

func TestExternalUnsafeReplacementAndOrphan(t *testing.T) {
	f := newFixture(t, "ok")
	opened, e := f.StartCopy(f.ctx, f.id, f.target("a"))
	check(t, e)
	path := filepath.Join(f.copyDir, opened.ID, copyName)
	check(t, os.Remove(path))
	original := filepath.Join(f.dir, "private-file-a.png")
	check(t, os.Symlink(original, path))
	v, _ := f.ReadCopy(f.ctx, f.id, opened.ID, true)
	if v.State == "ready" {
		t.Fatal("symlink")
	}
	check(t, os.Remove(path))
	check(t, os.Link(original, path))
	if _, e := f.ReadCopy(f.ctx, f.id, opened.ID, true); e == nil {
		t.Fatal("hardlink")
	}
	check(t, f.CancelDataset(context.Background(), f.id))
	if _, e := os.Stat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("orphan")
	}
	if _, e := os.Stat(original); e != nil {
		t.Fatal(e)
	}
	orphan := filepath.Join(f.copyDir, uuid.NewString())
	check(t, os.Mkdir(orphan, 0700))
	check(t, os.WriteFile(filepath.Join(orphan, ".ldos-edit"), nil, 0600))
	reclaimCopies(f.copyDir)
	if _, e := os.Stat(orphan); !os.IsNotExist(e) {
		t.Fatal("orphan remains")
	}
}
