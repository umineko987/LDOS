package datasets

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/gallerycatalog"
	"os"
	"path/filepath"
	"testing"
)

func testPixels(t *testing.T, v byte) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	img.SetNRGBA(1, 1, color.NRGBA{v, 120, 99, 233})
	var b bytes.Buffer
	if e := png.Encode(&b, img); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func privateFixture(t *testing.T) (*fixture, *datasetimages.Library, datasetimages.Snapshot) {
	f := newFixture(t, map[string]string{"a.png": string(testPixels(t, 1)), "b.jpg": string(testPixels(t, 2))})
	f.s.deps.Settings.SettingsDir = t.TempDir()
	g, e := gallerycatalog.New(f.ctx, gallerycatalog.Dependencies{Store: f.db})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { g.Stop() })
	lib := f.s.ImageLibrary(g)
	s, _, e := lib.Read(f.ctx, f.dataset, "b.jpg", "")
	if e != nil {
		t.Fatal(e)
	}
	return f, lib, s
}
func TestPrivateImagesScopedAdoptionAndUndo(t *testing.T) {
	f, lib, s := privateFixture(t)
	other := newAssetRootDataset(t, f)
	if _, e := f.s.AttachAssets(f.ctx, other, []string{s.AssetID}); e != nil {
		t.Fatal(e)
	}
	initial, _ := f.s.StageInputDigest(f.ctx, f.dataset, "clean")
	edited := testPixels(t, 3)
	c := datasetimages.Candidate{DatasetID: f.dataset, Base: s, PNG: edited, Risk: true}
	id, e := lib.Add(f.ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = lib.Read(f.ctx, other, s.AssetID, id); !errors.Is(e, datasetimages.ErrMissing) {
		t.Fatal("candidate crossed dataset", e)
	}
	if a, _, e := lib.Read(f.ctx, f.dataset, s.AssetID, ""); e != nil || a != s {
		t.Fatal("auto-adopted", a, e)
	}
	d := datasetimages.Decision{AssetID: s.AssetID, VersionID: id}
	if e = lib.Decide(f.ctx, f.dataset, "adopt", []datasetimages.Decision{d}); !errors.Is(e, datasetimages.ErrRisk) {
		t.Fatal(e)
	}
	d.AcknowledgeRisk = true
	f.exec("INSERT INTO dataset_decisions(dataset_id,asset_id,stage,decision,created_at,updated_at) VALUES(?,?,'clean','approve',1,1)", f.dataset, s.AssetID)
	f.exec("INSERT INTO dataset_stage_state(dataset_id,stage,active_run_id,latest_run_id,updated_at) VALUES(?,'clean','old','old',1)", f.dataset)
	if e = lib.Decide(f.ctx, f.dataset, "adopt", []datasetimages.Decision{d}); e != nil {
		t.Fatal(e)
	}
	if e = lib.Decide(f.ctx, f.dataset, "adopt", []datasetimages.Decision{d}); !errors.Is(e, datasetimages.ErrConflict) {
		t.Fatal(e)
	}
	fresh, b, e := lib.Read(f.ctx, f.dataset, s.AssetID, "")
	if e != nil || fresh.Revision != 1 || fresh.VersionID != id || !bytes.Equal(b, edited) {
		t.Fatal(fresh, e)
	}
	old, b, e := lib.Read(f.ctx, other, s.AssetID, "")
	if e != nil || old.SHA != s.OriginalSHA || !bytes.Equal(b, testPixels(t, 2)) {
		t.Fatal(old, e)
	}
	digest, _ := f.s.StageInputDigest(f.ctx, f.dataset, "clean")
	if digest == initial {
		t.Fatal("unchanged digest")
	}
	page, e := f.s.MembersPage(f.ctx, f.dataset, MemberOptions{})
	if e != nil {
		t.Fatal(e)
	}
	m := records(page["items"])[1]
	if m["content_sha256"] != fresh.SHA || m["image_version_id"] != id || m["format"] != "png" {
		t.Fatal(m)
	}
	if _, e = lib.Check(f.ctx, f.dataset, s); !errors.Is(e, datasetimages.ErrConflict) {
		t.Fatal("stale approved input", e)
	}
	if _, e = lib.Add(f.ctx, c); !errors.Is(e, datasetimages.ErrConflict) {
		t.Fatal("stale result published", e)
	}
	r, e := f.db.QueryRow(f.ctx, "SELECT active_run_id,latest_run_id FROM dataset_stage_state WHERE dataset_id=?", f.dataset)
	if e != nil || r["active_run_id"] != "" || r["latest_run_id"] != "old" {
		t.Fatal(r, e)
	}
	if decs, e := f.s.ListDecisions(f.ctx, f.dataset); e != nil || len(decs) != 1 || decs[0]["decision"] != "approve" {
		t.Fatal(decs, e)
	}
	if e = lib.Decide(f.ctx, f.dataset, "undo", []datasetimages.Decision{{AssetID: s.AssetID, Revision: 1}}); e != nil {
		t.Fatal(e)
	}
	restored, _, e := lib.Read(f.ctx, f.dataset, s.AssetID, "")
	if e != nil || restored.Revision != 2 || restored.SHA != s.SHA {
		t.Fatal(restored, e)
	}
	d.Revision = 2
	if e = lib.Decide(f.ctx, f.dataset, "restore", []datasetimages.Decision{d}); e != nil {
		t.Fatal(e)
	}
	history, e := lib.History(f.ctx, f.dataset, s.AssetID)
	if e != nil || len(history) != 3 {
		t.Fatal(history, e)
	}
	if readFile(t, filepath.Join(f.root, s.AssetID)) != string(testPixels(t, 2)) {
		t.Fatal("source modified")
	}
	if e = os.WriteFile(filepath.Join(f.root, s.AssetID), testPixels(t, 4), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = lib.Read(f.ctx, f.dataset, s.AssetID, ""); !errors.Is(e, datasetimages.ErrSource) {
		t.Fatal("external modification ignored", e)
	}
}
func TestPrivateExportFreezesVersionAtPlanTime(t *testing.T) {
	f, lib, s := privateFixture(t)
	pixels := testPixels(t, 99)
	id, e := lib.Add(f.ctx, datasetimages.Candidate{DatasetID: f.dataset, Base: s, PNG: pixels})
	if e != nil {
		t.Fatal(e)
	}
	if e = lib.Decide(f.ctx, f.dataset, "adopt", []datasetimages.Decision{{AssetID: s.AssetID, VersionID: id}}); e != nil {
		t.Fatal(e)
	}
	original := f.wait(f.createExport(Record{"image_source": "original", "folder_name": "raw"}), "succeeded")
	if readFile(t, filepath.Join(str(original["output_path"]), s.AssetID)) != string(testPixels(t, 2)) {
		t.Fatal("original export did not match")
	}
	f.s.afterItem = func(string, int) error { return errSimulatedCrash }
	job := f.createExport(nil)
	f.s.wg.Wait()
	rows, e := f.s.exportItems(f.ctx, job)
	if e != nil || len(rows) != 2 || rows[1]["image_version_id"] != id || rows[1]["copy_state"] != "pending" {
		t.Fatal(rows, e)
	}
	if e = lib.Decide(f.ctx, f.dataset, "undo", []datasetimages.Decision{{AssetID: s.AssetID, Revision: 1}}); e != nil {
		t.Fatal(e)
	}
	recoverService(t, f)
	f.s.deps.Settings.SettingsDir = lib.SettingsDir
	if _, e = f.s.ResumeExport(f.ctx, job); e != nil {
		t.Fatal(e)
	}
	done := f.wait(job, "succeeded")
	if readFile(t, filepath.Join(str(done["output_path"]), "b.png")) != string(pixels) {
		t.Fatal("wrong pinned version")
	}
}
