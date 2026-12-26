package datasets

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/imageedit"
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
	summary, e := f.s.Get(f.ctx, f.dataset)
	if e != nil {
		t.Fatal(e)
	}
	urls := summary["cover_thumbnail_urls"].([]string)
	if len(urls) != 2 || urls[0] != ThumbnailURL("a.png") || urls[1] != "/api/v1/datasets/"+f.dataset+"/assets/b.jpg/thumbnail?size=256&rev=1" {
		t.Fatal(urls)
	}
	summary, e = f.s.Get(f.ctx, other)
	if e != nil {
		t.Fatal(e)
	}
	if urls = summary["cover_thumbnail_urls"].([]string); len(urls) != 1 || urls[0] != ThumbnailURL(s.AssetID) {
		t.Fatal(urls)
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
	summary, e = f.s.Update(f.ctx, f.dataset, Record{"cover_asset_id": s.AssetID})
	if e != nil {
		t.Fatal(e)
	}
	urls = summary["cover_thumbnail_urls"].([]string)
	if len(urls) != 2 || urls[0] != "/api/v1/datasets/"+f.dataset+"/assets/b.jpg/thumbnail?size=256&rev=2" || urls[0] != summary["cover_thumbnail_url"] || urls[1] != ThumbnailURL("a.png") {
		t.Fatal(summary)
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
func TestExportRequiresFreshApprovalAfterUnrelatedCropAndUndo(t *testing.T) {
	f, lib, unrelated := privateFixture(t)
	f.asset("winner.png", string(testPixels(t, 1))) // exact duplicate of a.png
	f.asset("manual.png", string(testPixels(t, 3)))
	if _, err := f.s.Decide(f.ctx, f.dataset, "dedup", []string{"manual.png"}, "exclude", "manual"); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO dataset_stage_runs(id,dataset_id,stage,status,created_at,updated_at) VALUES('dedup',?,'dedup','succeeded',1,1)`, f.dataset)
	f.exec(`INSERT INTO dataset_stage_state(dataset_id,stage,active_run_id,latest_run_id,updated_at) VALUES(?,'dedup','dedup','dedup',1)`, f.dataset)
	f.exec(`INSERT INTO dataset_run_findings(run_id,asset_id,finding_kind,recommended) VALUES('dedup','a.png','auto_exact',0),('dedup','winner.png','auto_exact',1)`)
	opts := Record{"target_path": f.target, "include_captions": false}
	before, err := f.s.PreviewExport(f.ctx, f.dataset, opts)
	if err != nil || num(before["image_count"]) != 2 || num(before["reintroduced_count"]) != 0 {
		t.Fatal(before, err)
	}
	if _, err := lib.Crop(f.ctx, f.dataset, unrelated, imageedit.CropRect{X: 1, Width: 2, Height: 3}); err != nil {
		t.Fatal(err)
	}
	review := func() string {
		t.Helper()
		result, err := f.s.PreviewExport(f.ctx, f.dataset, opts)
		items := records(result["reintroduced"])
		if err != nil || num(result["image_count"]) != 3 || num(result["reintroduced_count"]) != 1 || len(items) != 1 || items[0]["asset_id"] != "a.png" {
			t.Fatal(result, err)
		}
		return str(result["preview_token"])
	}
	cropped := review()
	_, err = f.s.CreateExport(f.ctx, f.dataset, opts)
	assertCode(t, err, "approval_expired")
	if err := lib.Decide(f.ctx, f.dataset, "undo", []datasetimages.Decision{{AssetID: unrelated.AssetID, Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	fresh := review()
	opts["preview_token"] = cropped
	_, err = f.s.CreateExport(f.ctx, f.dataset, opts)
	assertCode(t, err, "approval_expired")
	opts["preview_token"] = fresh
	job := f.wait(f.createExport(opts), "succeeded")
	out := str(job["output_path"])
	for _, name := range []string{"winner.png", "a.png", unrelated.AssetID} {
		if readFile(t, filepath.Join(out, name)) != readFile(t, filepath.Join(f.root, name)) {
			t.Fatal("wrong restored image", name)
		}
	}
	missing(t, filepath.Join(out, "manual.png"))
}

func TestExportReviewsInvalidatedAutomaticExclusions(t *testing.T) {
	f, lib, base := privateFixture(t)
	f.exec(`INSERT INTO dataset_stage_runs(id,dataset_id,stage,status,created_at,updated_at) VALUES
		('old',?,'dedup','succeeded',1,1),('active',?,'dedup','succeeded',2,2),('failed',?,'dedup','failed',3,3)`, f.dataset, f.dataset, f.dataset)
	f.exec(`INSERT INTO dataset_stage_state(dataset_id,stage,active_run_id,latest_run_id,updated_at) VALUES(?,'dedup','active','failed',3)`, f.dataset)
	f.exec(`INSERT INTO dataset_run_findings(run_id,asset_id,finding_kind,recommended) VALUES
		('old','b.jpg','auto_exact',0),('active','a.png','auto_exact',0),('active','a.png','auto_compression',0)`)
	opts := Record{"target_path": f.target, "image_source": "original"}
	preview := func(count, affected int) Record {
		t.Helper()
		p, err := f.s.PreviewExport(f.ctx, f.dataset, opts)
		if err != nil || num(p["image_count"]) != int64(count) || num(p["reintroduced_count"]) != int64(affected) || len(records(p["reintroduced"])) != affected {
			t.Fatal(p, err)
		}
		if affected == 1 {
			r := records(p["reintroduced"])[0]
			stages := stringList(r["stages"])
			if r["asset_id"] != "a.png" || r["name"] != "a.png" || r["source_relative_path"] != "a.png" || len(stages) != 1 || stages[0] != "dedup" {
				t.Fatal(r)
			}
		}
		return p
	}
	preview(1, 0)
	version, err := lib.Add(f.ctx, datasetimages.Candidate{DatasetID: f.dataset, Base: base, PNG: testPixels(t, 8)})
	if err != nil {
		t.Fatal(err)
	}
	change := func(action string, revision int64, versionID string) {
		t.Helper()
		if err := lib.Decide(f.ctx, f.dataset, action, []datasetimages.Decision{{AssetID: base.AssetID, Revision: revision, VersionID: versionID}}); err != nil {
			t.Fatal(err)
		}
	}
	change("adopt", 0, version)
	first := preview(2, 1)
	_, err = f.s.CreateExport(f.ctx, f.dataset, opts)
	assertCode(t, err, "approval_expired")
	opts["preview_token"] = first["preview_token"]
	approved, err := f.s.planExport(f.ctx, f.dataset, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err = approved.sign(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(f.target, "managed")
	managed, err := f.s.ManagedExport(f.ctx, f.dataset, target, "flat", false, "")
	if err != nil || num(managed["reintroduced_count"]) != 1 {
		t.Fatal(managed, err)
	}
	change("undo", 1, "")
	// The original-only manifest is byte-identical but the head changed after
	// approval, including between planning and insertion.
	assertCode(t, f.s.insertExport(f.ctx, "expired", approved), "approval_expired")
	_, err = f.s.CreateExport(f.ctx, f.dataset, opts)
	assertCode(t, err, "approval_expired")
	_, err = f.s.ManagedExport(f.ctx, f.dataset, target, "flat", false, str(managed["plan_digest"]))
	assertCode(t, err, "approval_expired")
	missing(t, target)
	change("restore", 2, version)
	delete(opts, "preview_token")
	decide := func(stage, choice string) {
		t.Helper()
		if _, err := f.s.Decide(f.ctx, f.dataset, stage, []string{"a.png"}, choice, "manual"); err != nil {
			t.Fatal(err)
		}
	}
	decide("dedup", "approve")
	preview(2, 0)
	decide("dedup", "clear")
	decide("export", "exclude")
	preview(1, 0)
	decide("export", "clear")
	opts["preview_token"] = preview(2, 1)["preview_token"]
	opts["rename"] = "sequential"
	_, err = f.s.CreateExport(f.ctx, f.dataset, opts)
	assertCode(t, err, "approval_expired")
	delete(opts, "rename")
	job := f.wait(f.createExport(opts), "succeeded")
	if got := readFile(t, filepath.Join(str(job["output_path"]), "a.png")); got != string(testPixels(t, 1)) {
		t.Fatal("approved asset missing")
	}

	// A successful rerun that found nothing supersedes all older findings,
	// even after another change invalidates that empty result.
	f.exec(`INSERT INTO dataset_stage_runs(id,dataset_id,stage,status,created_at,updated_at) VALUES('empty',?,'dedup','succeeded',4,4)`, f.dataset)
	f.exec(`UPDATE dataset_stage_state SET active_run_id='empty',latest_run_id='empty' WHERE dataset_id=? AND stage='dedup'`, f.dataset)
	change("undo", 3, "")
	delete(opts, "preview_token")
	preview(2, 0)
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
