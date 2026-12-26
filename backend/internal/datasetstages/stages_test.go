package datasetstages

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/captions"
	"ldos/backend/internal/config"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/store"
)

type fixture struct {
	t                    *testing.T
	db                   *store.Store
	ds                   *datasets.Service
	s                    *Service
	root, dbPath         string
	callback             func(Row)
	adopted              int
	failGroup, failAsset string
	createStatus         string
	clean                bool
	lines                []Row
	captured             captions.TaggerOptions
	capturedConfig       Row
}

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func expectCode(t *testing.T, e error, want string) {
	t.Helper()
	var api *Error
	if !errors.As(e, &api) || api.Code != want {
		t.Fatalf("%v want %s", e, want)
	}
}
func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "state.db")
	db, e := store.Open(dbPath)
	must(t, e)
	ds, e := datasets.New(context.Background(), datasets.Dependencies{Store: db})
	must(t, e)
	f := &fixture{t: t, db: db, ds: ds, root: root, dbPath: dbPath, createStatus: "ready"}
	f.exec(`INSERT INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at) VALUES('source','imported','Source',?,?,1,1)`, root, root)
	f.exec(`INSERT INTO gallery_directories(id,source_id,relative_path,name,sort_key,created_at,updated_at) VALUES('root','source','','Source','',1,1)`)
	for _, id := range []string{"a", "b", "c"} {
		p := filepath.Join(root, id+".png")
		must(t, os.WriteFile(p, []byte(id), 0600))
		st, e := os.Stat(p)
		must(t, e)
		f.exec(`INSERT INTO gallery_assets(id,source_id,directory_id,relative_path,name,extension,sort_key,size_bytes,modified_ns,width,height,format,read_state,created_at,updated_at) VALUES(?,'source','root',?,?,'.png',?,?,?,12,9,'PNG','ready',1,1)`, id, id+".png", id+".png", id, st.Size(), st.ModTime().UnixNano())
	}
	f.exec(`INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES('d','Dataset','character',1,1)`)
	f.exec(`INSERT INTO dataset_roots(id,dataset_id,source_id,directory_id,relative_path,origin,created_at) VALUES('attachment','d','source','root','','library',1)`)
	f.s = f.service()
	t.Cleanup(func() { _ = f.s.Stop(); _ = f.ds.Stop(); _ = f.db.Close() })
	return f
}
func (f *fixture) service() *Service {
	settings := config.Settings{Tagger: config.Tagger{Enabled: true}, Dedup: config.Dedup{Enabled: true}}
	s, e := New(context.Background(), Dependencies{Store: f.db, Settings: settings, StageInput: func(ctx context.Context, id, stage string) ([]Row, error) { return f.ds.StageInput(ctx, id, stage) }, StageInputDigest: f.ds.StageInputDigest, ApplyCaptions: func(ctx context.Context, id string, o captions.TaggerOptions) (Row, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		f.captured = o
		return Row{"dataset_id": id, "dry_run": o.DryRun}, nil
	}, Reviews: ReviewCallbacks{Create: f.createReview, Adopt: f.adopt, Finish: func(ctx context.Context, id string) error {
		return f.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, "DELETE FROM gallery_reviews WHERE review_id=?", id)
			return e
		})
	}, Presets: func(context.Context) ([]Row, error) {
		return []Row{{"id": "custom", "name": "custom", "options": Row{"basic_dedup": true, "similarity_groups": false, "filter_character": true}}}, nil
	}}, Tagger: TaggerCallbacks{Catalog: func(context.Context) ([]Row, error) {
		return []Row{{"key": "m", "installed": true, "adapter": "fake", "revision": "r", "default_thresholds": map[string]float64{"general": .5, "character": .7, "rating": 0}}}, nil
	}, Tag: func(ctx context.Context, models, paths []string, batch int, ref Row, done func(Row)) (string, error) {
		f.callback = done
		return "job", nil
	}, Cancel: func(context.Context, string) error { return nil }, Query: func(ctx context.Context, cmd string, models, inputs, extra []string) ([]Row, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		return f.lines, nil
	}}})
	must(f.t, e)
	return s
}
func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	must(f.t, f.db.WriteTransaction(context.Background(), func(tx *sql.Tx) error { _, e := tx.Exec(q, args...); return e }))
}
func (f *fixture) createReview(ctx context.Context, ids []string, cfg Row) (Row, error) {
	f.capturedConfig = cfg
	id := uuid.NewString()
	clean := !truth(object(cfg["options"])["basic_dedup"]) && !truth(object(cfg["options"])["similarity_groups"])
	e := f.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "INSERT INTO gallery_reviews(review_id,non_destructive,status,total_image_count,created_at,updated_at) VALUES(?,1,?,?,1,1)", id, f.createStatus, len(ids))
		if e != nil {
			return e
		}
		for ordinal, gid := range []string{"g", "auto"} {
			kind := "duplicate"
			decided := 0
			if clean {
				kind = "single"
			}
			if gid == "auto" {
				kind = "auto_exact"
				if clean {
					kind = "auto_filtered"
				}
				decided = 1
			}
			if _, e = tx.ExecContext(ctx, "INSERT INTO gallery_review_groups(review_id,id,ordinal,kind,decided,created_at,updated_at) VALUES(?,?,?,?,?,1,1)", id, gid, ordinal, kind, decided); e != nil {
				return e
			}
		}
		for i, aid := range ids {
			g, disposition, selected := "g", "kept", 1
			metadata := Row{"w": 24, "h": 18, "sharpness": 1.25, "review_metrics": Row{"similarity": .9}}
			if clean {
				metadata["classifications"] = []string{"monochrome"}
				if aid != "b" {
					metadata["classifications"] = []string{"monochrome", "rough"}
				}
			}
			if aid == "c" {
				g = "auto"
				disposition = "rejected"
				selected = 0
				metadata["automatic_dedup"] = Row{"winner_relative_path": "source/a.png"}
			}
			if _, e = tx.ExecContext(ctx, "INSERT INTO gallery_review_images(review_id,id,group_id,ordinal,relative_path,metadata_json,selected,recommended,disposition,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,1,1)", id, aid, g, i, "source/"+aid+".png", encode(metadata), selected, aid == "a", disposition); e != nil {
				return e
			}
		}
		return nil
	})
	return Row{"review_id": id}, e
}
func (f *fixture) adopt(ctx context.Context, id, group string, keep []string, version int64, automatic bool) (Row, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if f.failGroup == group {
		return nil, fail(409, "review_state_conflict", "rejected")
	}
	images, e := f.s.groupImages(ctx, id, group)
	if e != nil {
		return nil, e
	}
	f.adopted++
	e = f.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		r, e := store.QueryRowTx(ctx, tx, "SELECT version FROM gallery_reviews WHERE review_id=?", id)
		if e != nil {
			return e
		}
		if number(r["version"]) != version {
			return fail(409, "review_state_conflict", "version")
		}
		for _, image := range images {
			aid := text(image["id"])
			disposition := "rejected"
			if slices.Contains(keep, aid) {
				disposition = "kept"
			}
			if f.failAsset == aid {
				disposition = "failed"
			}
			if _, e = tx.ExecContext(ctx, "UPDATE gallery_review_images SET selected=?,disposition=?,error=? WHERE review_id=? AND id=?", slices.Contains(keep, aid), disposition, map[bool]string{true: "file_failed", false: ""}[f.failAsset == aid], id, aid); e != nil {
				return e
			}
		}
		if _, e = tx.ExecContext(ctx, "UPDATE gallery_review_groups SET decided=1 WHERE review_id=? AND id=?", id, group); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE gallery_reviews SET version=version+1 WHERE review_id=?", id)
		return e
	})
	if e == nil {
		f.s.OnReviewChanged(id)
	}
	return Row{}, e
}
func (f *fixture) run(stage string) Row {
	f.t.Helper()
	r, e := f.s.Run(context.Background(), "d", stage, RunOptions{})
	must(f.t, e)
	return r
}
func (f *fixture) request(method, url, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	f.s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, url, strings.NewReader(body)))
	return w
}
func (f *fixture) candidateLines() {
	models := []Row{{"key": "m", "adapter": "fake", "revision": "r", "fingerprint": "actual", "vocabulary_fingerprint": "vocabulary", "vocabulary_size": 8, "categories": []string{"general", "character", "rating"}, "default_thresholds": Row{"general": .5, "character": .7, "rating": 0}}}
	f.lines = []Row{{"type": "models", "models": models}, {"type": "candidates", "path": filepath.Join(f.root, "a.png"), "status": "ok", "models": Row{"m": [][]any{{"long_hair", "general", .5}, {"low", "general", .49999999999}, {"Miku_(vocaloid)", "character", .8}, {"safe", "rating", .7}, {"explicit", "rating", .2}, {"tiny", "general", .001}}}}, {"type": "candidates", "path": filepath.Join(f.root, "b.png"), "status": "missing_scores", "missing_models": []string{"m"}, "models": Row{}}, {"type": "candidates", "path": filepath.Join(f.root, "c.png"), "status": "decode_error", "models": Row{}}}
}

func TestTagRunImmediateCompletionCancellationAndRecovery(t *testing.T) {
	f := newFixture(t)
	f.s.deps.Tagger.Tag = func(ctx context.Context, m, p []string, b int, r Row, done func(Row)) (string, error) {
		done(Row{"status": "succeeded", "last_result": Row{"total": 3, "per_model": Row{"m": Row{"inferred": 2, "cache_hits": 1}}, "decode_errors": []string{"c"}}})
		return "fast", nil
	}
	run, e := f.s.RunTag(context.Background(), "d", []string{"m"}, 8)
	must(t, e)
	finished, e := f.s.WaitTag(context.Background(), text(run["run_id"]))
	must(t, e)
	if text(finished["status"]) != "succeeded" || number(object(finished["stats"])["decode_errors"]) != 1 {
		t.Fatal(finished)
	}
	f.s.deps.Tagger.Tag = func(ctx context.Context, m, p []string, b int, r Row, done func(Row)) (string, error) {
		f.callback = done
		return "late", nil
	}
	run, e = f.s.RunTag(context.Background(), "d", []string{"m"}, 8)
	must(t, e)
	cancelled, e := f.s.CancelTag(context.Background(), text(run["run_id"]))
	must(t, e)
	f.callback(Row{"status": "succeeded", "last_result": Row{"total": 999}})
	again, e := f.s.getRun(context.Background(), text(run["run_id"]))
	must(t, e)
	if text(cancelled["status"]) != "cancelled" || text(again["status"]) != "cancelled" || number(object(again["stats"])["total"]) == 999 {
		t.Fatal(cancelled, again)
	}
	f.exec("INSERT INTO dataset_stage_runs(id,dataset_id,stage,status,created_at,updated_at) VALUES('abandoned','d','tag','running',1,1)")
	n, e := f.s.Recover(context.Background())
	must(t, e)
	if n != 1 {
		t.Fatal(n)
	}
	r, e := f.s.getRun(context.Background(), "abandoned")
	must(t, e)
	if text(r["error_code"]) != "interrupted" {
		t.Fatal(r)
	}
}
func TestTaggerPreviewBindsPartialScoresAndEffectiveSettings(t *testing.T) {
	f := newFixture(t)
	f.candidateLines()
	f.exec(`INSERT INTO dataset_captions(dataset_id,asset_id,caption_text,row_version,updated_at) VALUES('d','b','manual',1,1)`)
	f.exec(`UPDATE datasets SET caption_revision=1 WHERE id='d'`)
	writer, err := captions.New(t.Context(), captions.Dependencies{
		Store: f.db, StageInput: f.s.deps.StageInput,
		ReadAnnotations: func(_ context.Context, ids []string, _ string) (map[string]captions.Annotation, error) {
			result := make(map[string]captions.Annotation, len(ids))
			for _, id := range ids {
				result[id] = captions.Annotation{State: "missing", DiskVersion: "missing"}
			}
			return result, nil
		},
		WriteAnnotation: func(context.Context, string, *string, captions.AnnotationWrite) (captions.Annotation, error) {
			return captions.Annotation{}, errors.New("unexpected gallery write")
		},
		WithSources: func(ctx context.Context, _ []string, fn func(context.Context) error) error { return fn(ctx) },
	})
	must(t, err)
	defer writer.Stop()
	f.s.deps.ApplyCaptions = writer.ApplyTagger
	body := Row{"models": []string{"m"}, "mode": "overwrite", "dry_run": true, "sample_limit": 1}
	post := func(status int) Row {
		t.Helper()
		w := f.request("POST", "/api/v1/datasets/d/captions/from-tagger", encode(body))
		if w.Code != status || status == 409 && !strings.Contains(w.Body.String(), "tagger_preview_changed") {
			t.Fatal(w.Code, w.Body.String())
		}
		var response Row
		must(t, json.Unmarshal(w.Body.Bytes(), &response))
		return response
	}
	preview := post(200)
	body["dry_run"], body["sample_limit"] = false, 0
	post(409)
	body["preview_token"] = preview["preview_token"]
	body["thresholds"] = Row{"m": Row{"general": .49}}
	post(409)
	delete(body, "thresholds")
	// Score drift below threshold must invalidate approval even with identical tags.
	scores := f.lines[1]["models"].(Row)["m"].([][]any)
	scores[1][2] = .4
	post(409)
	scores[1][2] = .49999999999
	// B was not scored in the original preview and must retain its manual text.
	f.lines[2]["status"] = "ok"
	f.lines[2]["missing_models"] = []string{}
	f.lines[2]["models"] = Row{"m": [][]any{{"new", "general", .9}}}
	post(409)
	rows, err := f.db.QueryRows(t.Context(), `SELECT asset_id,caption_text FROM dataset_captions WHERE dataset_id='d'`)
	must(t, err)
	if len(rows) != 1 || rows[0]["asset_id"] != "b" || rows[0]["caption_text"] != "manual" {
		t.Fatal("stale apply changed captions", rows)
	}
	body["dry_run"] = true
	fresh := post(200)
	body["dry_run"], body["preview_token"] = false, fresh["preview_token"]
	if got := number(object(post(200)["stats"])["written"]); got != 2 {
		t.Fatal("fresh preview written", got)
	}
}

func TestCandidatesProjectionComposeThresholdsAndHTTP(t *testing.T) {
	f := newFixture(t)
	f.candidateLines()
	etag, body, e := f.s.Candidates(context.Background(), "d", []string{"m"}, .01)
	must(t, e)
	var payload Row
	must(t, json.Unmarshal(body, &payload))
	stats := object(payload["stats"])
	if number(stats["ok"]) != 1 || number(stats["missing_scores"]) != 1 || number(stats["decode_error"]) != 1 {
		t.Fatal(payload)
	}
	models := anySlice(payload["models"])
	model := object(models[0])
	if text(model["fingerprint"]) != "actual" || len(anySlice(model["tags"])) != 5 {
		t.Fatal(model)
	}
	_, e = f.s.CaptionsFromTagger(context.Background(), "d", FromTaggerOptions{Models: []string{"m"}, Mode: "merge", EscapeParens: true, DryRun: true, SampleLimit: 10})
	must(t, e)
	if !reflect.DeepEqual(f.captured.Tags["a"], []string{"long hair", `Miku_\(vocaloid\)`, "safe"}) {
		t.Fatal(f.captured)
	}
	if f.captured.Unavailable["b"] != "missing_scores" || f.captured.Unavailable["c"] != "decode_error" {
		t.Fatal(f.captured.Unavailable)
	}
	_, e = f.s.CaptionsFromTagger(context.Background(), "d", FromTaggerOptions{Models: []string{"m"}, Mode: "overwrite", Thresholds: map[string]map[string]float64{"m": {"general": .6}}, Categories: []string{"rating", "general"}, DryRun: true})
	must(t, e)
	if !reflect.DeepEqual(f.captured.Tags["a"], []string{"safe"}) {
		t.Fatal(f.captured)
	}
	mux := http.NewServeMux()
	f.s.Register(mux)
	req := httptest.NewRequest("GET", "/api/v1/datasets/d/tagger/candidates?models=m", nil)
	req.Header.Set("If-None-Match", "W/"+etag)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	req = httptest.NewRequest("GET", "/api/v1/datasets/d/tagger/candidates?models=m", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if len(body) >= 1024 {
		if w.Header().Get("Content-Encoding") != "gzip" {
			t.Fatal(w.Header())
		}
		z, e := gzip.NewReader(w.Body)
		must(t, e)
		decompressed, e := io.ReadAll(z)
		must(t, e)
		must(t, z.Close())
		if !reflect.DeepEqual(decompressed, body) {
			t.Fatal("gzip altered result")
		}
	}
	for _, url := range []string{"/api/v1/datasets/d/tagger/candidates?models=unknown", "/api/v1/datasets/d/tagger/candidates?models=m&floor=NaN", "/api/v1/datasets/d/stages/clean/items?limit=0"} {
		w = f.request("GET", url, "")
		if w.Code != 422 {
			t.Fatal(url, w.Code, w.Body.String())
		}
	}
}
func TestInputSafetyHashesAndUnavailableProjection(t *testing.T) {
	f := newFixture(t)
	sha := strings.Repeat("a", 64)
	f.exec("UPDATE gallery_assets SET content_sha256=? WHERE id='a'", sha)
	ins, e := f.s.Inputs(context.Background(), "d", "tag", nil)
	must(t, e)
	if ins[0].SHA256 != sha || !strings.HasPrefix(ins[0].Line(), sha+"\t") {
		t.Fatal(ins)
	}
	must(t, os.WriteFile(filepath.Join(f.root, "a.png"), []byte("changed file"), 0600))
	ins, e = f.s.Inputs(context.Background(), "d", "tag", nil)
	must(t, e)
	if ins[0].SHA256 != "" {
		t.Fatal(ins)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	must(t, os.WriteFile(outside, []byte("secret"), 0600))
	must(t, os.Remove(filepath.Join(f.root, "b.png")))
	must(t, os.Symlink(outside, filepath.Join(f.root, "b.png")))
	must(t, os.Remove(filepath.Join(f.root, "c.png")))
	ins, e = f.s.Inputs(context.Background(), "d", "tag", nil)
	must(t, e)
	if ins[1].Unavailable != "unsafe_source_path" || ins[2].Unavailable != "file_missing" {
		t.Fatal(ins)
	}
	f.candidateLines()
	_, body, e := f.s.Candidates(context.Background(), "d", []string{"m"}, .01)
	must(t, e)
	var payload Row
	must(t, json.Unmarshal(body, &payload))
	if number(object(payload["stats"])["unavailable"]) != 2 {
		t.Fatal(payload)
	}
}
func TestTriageRunGroupsApplyUndoFunnelAndActualFailures(t *testing.T) {
	f := newFixture(t)
	summary := f.run("dedup")
	run := object(summary["run"])
	if text(run["status"]) != "succeeded" || summary["counts"].(map[string]int)["automatic_excluded"] != 1 {
		t.Fatal(summary)
	}
	groups, e := f.s.DedupGroups(context.Background(), "d", PageOptions{Limit: 50, IncludeAutomatic: true})
	must(t, e)
	items := groups["items"].([]Row)
	if len(items) != 2 || items[1]["winner_asset_id"] != "a" {
		t.Fatal(groups)
	}
	first := items[0]["members"].([]Row)[0]
	if first["width"] != int64(24) || first["thumbnail_url"] != "/api/v1/gallery/assets/a/thumbnail?size=256" || first["review_metrics"] == nil {
		t.Fatal(first)
	}
	_, e = f.s.Apply(context.Background(), "d", "dedup", text(run["run_id"]), []GroupDecision{{GroupID: "g", Keep: []string{"a"}}, {GroupID: "missing"}})
	expectCode(t, e, "triage_group_not_found")
	if f.adopted != 0 {
		t.Fatal("mutated before validation")
	}
	applied, e := f.s.Apply(context.Background(), "d", "dedup", text(run["run_id"]), []GroupDecision{{GroupID: "g", Keep: []string{"a"}}})
	must(t, e)
	if !reflect.DeepEqual(applied["kept"], []string{"a"}) || !reflect.DeepEqual(applied["rejected"], []string{"b"}) {
		t.Fatal(applied)
	}
	next, e := f.ds.StageInput(context.Background(), "d", "tag")
	must(t, e)
	if len(next) != 1 || text(next[0]["asset_id"]) != "a" {
		t.Fatal(next)
	}
	_, e = f.s.Undo(context.Background(), "d", "dedup", "wrong")
	expectCode(t, e, "triage_undo_not_latest")
	u, e := f.s.Undo(context.Background(), "d", "dedup", text(applied["batch_id"]))
	must(t, e)
	if u["undone_groups"] != 1 {
		t.Fatal(u)
	}
	rawUser, e := f.s.decisions(context.Background(), "d", "dedup")
	must(t, e)
	if len(rawUser) != 0 {
		t.Fatalf("expected no sticky user decisions after undo, got %v", rawUser)
	}
	d, e := f.s.effectiveDecisions(context.Background(), "d", "dedup")
	must(t, e)
	if d["a"] != nil || d["b"] != nil || text(d["c"]["reason"]) != "auto_exact" || text(d["c"]["origin"]) != "auto" {
		t.Fatal(d)
	}
	f.failAsset = "b"
	applied, e = f.s.Apply(context.Background(), "d", "dedup", text(run["run_id"]), []GroupDecision{{GroupID: "g", Keep: []string{"a"}}})
	must(t, e)
	if len(applied["rejected"].([]string)) != 0 || len(applied["failed"].([]Row)) != 1 {
		t.Fatal(applied)
	}
	d, e = f.s.decisions(context.Background(), "d", "dedup")
	must(t, e)
	if d["b"] != nil {
		t.Fatal("failure fabricated exclusion", d)
	}
	f.exec("UPDATE gallery_reviews SET status='applying' WHERE review_id=?", run["ref_id"])
	_, e = f.s.Undo(context.Background(), "d", "dedup", "")
	expectCode(t, e, "triage_undo_failed")
	f.exec("UPDATE gallery_reviews SET status='ready' WHERE review_id=?", run["ref_id"])
	_, e = f.s.Undo(context.Background(), "d", "dedup", "")
	must(t, e)
}
func TestCleanUndoRestoresPendingAndConfirmedDecisions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	run := object(f.run("clean")["run"])
	f.exec("UPDATE gallery_review_images SET disposition='pending' WHERE review_id=? AND group_id='g'", run["ref_id"])
	f.exec("INSERT INTO dataset_decisions(dataset_id,stage,asset_id,decision,reason,created_at,updated_at) VALUES('d','clean','b','approve','triage',1,2)")
	before, e := f.s.decisions(ctx, "d", "clean")
	must(t, e)
	applied, e := f.s.Apply(ctx, "d", "clean", text(run["run_id"]), []GroupDecision{{GroupID: "g"}, {GroupID: "auto", Keep: []string{"c"}}})
	must(t, e)
	undone, e := f.s.Undo(ctx, "d", "clean", text(applied["batch_id"]))
	must(t, e)
	if undone["undone_groups"] != 2 || undone["error"] != nil {
		t.Fatal(undone)
	}
	pending, e := f.s.groupImages(ctx, text(run["ref_id"]), "g")
	must(t, e)
	for _, item := range pending {
		if item["disposition"] != "pending" || !truth(item["selected"]) {
			t.Fatal(item)
		}
	}
	auto, e := f.s.groupImages(ctx, text(run["ref_id"]), "auto")
	must(t, e)
	if auto[0]["disposition"] != "rejected" || truth(auto[0]["selected"]) {
		t.Fatal(auto)
	}
	after, e := f.s.decisions(ctx, "d", "clean")
	must(t, e)
	if !reflect.DeepEqual(before, after) {
		t.Fatal(before, after)
	}
	summary := object(undone["summary"])
	if summary["undo_depth"] != 0 || summary["counts"].(map[string]int)["pending_groups"] != 1 {
		t.Fatal(summary)
	}
}

func TestCleanRerunPreservesConfirmedApprovalInFunnel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	run := object(f.run("clean")["run"])
	_, e := f.s.Apply(ctx, "d", "clean", text(run["run_id"]), []GroupDecision{{GroupID: "auto", Keep: []string{"c"}}})
	must(t, e)
	before, e := f.s.decisions(ctx, "d", "clean")
	must(t, e)
	summary := f.run("clean")
	if summary["counts"].(map[string]int)["automatic_excluded"] != 0 {
		t.Fatal(summary)
	}
	after, e := f.s.decisions(ctx, "d", "clean")
	must(t, e)
	if before["c"]["decision"] != "approve" || !reflect.DeepEqual(before, after) {
		t.Fatal(before, after)
	}
	next, e := f.ds.StageInput(ctx, "d", "dedup")
	must(t, e)
	if !slices.ContainsFunc(next, func(row Row) bool { return row["asset_id"] == "c" }) {
		t.Fatal(next)
	}
}

func TestCleanFiltersAutomaticRestoreAndExpiredRuns(t *testing.T) {
	f := newFixture(t)
	_, e := f.s.Run(context.Background(), "d", "clean", RunOptions{Options: Row{"filter_monochrome": false, "filter_sketch": false}})
	expectCode(t, e, "clean_stage_no_filters")
	_, e = f.s.Run(context.Background(), "d", "dedup", RunOptions{Options: Row{"basic_dedup": false, "similarity_groups": false}})
	expectCode(t, e, "dedup_stage_no_checks")
	summary := f.run("clean")
	opts := object(f.capturedConfig["options"])
	if truth(opts["basic_dedup"]) || truth(opts["similarity_groups"]) {
		t.Fatal(opts)
	}
	run := object(summary["run"])
	if summary["counts"].(map[string]int)["flagged"] != 3 {
		t.Fatalf("expected one flag per image: %v", summary["counts"])
	}
	page, e := f.s.CleanItems(context.Background(), "d", PageOptions{Limit: 100, Reason: "filter_character"})
	must(t, e)
	if page["total"] != 1 || page["items"].([]Row)[0]["asset_id"] != "c" {
		t.Fatal(page)
	}
	auto := page["items"].([]Row)[0]
	if !reflect.DeepEqual(auto["classifications"], []string{"monochrome", "rough"}) ||
		!reflect.DeepEqual(auto["reasons"], []string{"filter_character", "monochrome", "rough"}) {
		t.Fatal(auto)
	}
	page, e = f.s.CleanItems(context.Background(), "d", PageOptions{Limit: 1, Offset: 1, Reason: "rough"})
	must(t, e)
	if page["total"] != 2 || page["items"].([]Row)[0]["asset_id"] != "c" {
		t.Fatalf("expected filter before pagination: %v", page)
	}
	applied, e := f.s.Apply(context.Background(), "d", "clean", text(run["run_id"]), []GroupDecision{{GroupID: "auto", Keep: []string{"c"}}})
	must(t, e)
	if !reflect.DeepEqual(applied["kept"], []string{"c"}) {
		t.Fatal(applied)
	}
	_, e = f.s.Undo(context.Background(), "d", "clean", "")
	must(t, e)
	d, e := f.s.effectiveDecisions(context.Background(), "d", "clean")
	must(t, e)
	if text(d["c"]["reason"]) != "filter_character" || text(d["c"]["origin"]) != "auto" {
		t.Fatal(d)
	}
	f.exec("DELETE FROM gallery_reviews WHERE review_id=?", run["ref_id"])
	_, e = f.s.CleanItems(context.Background(), "d", PageOptions{Limit: 100})
	expectCode(t, e, "stage_triage_expired")
	s, e := f.s.Summary(context.Background(), "d", "clean")
	must(t, e)
	if s["review_status"] != "expired" || s["counts"].(map[string]int)["input"] != 3 {
		t.Fatal(s)
	}
}
func TestLateReviewNotificationPreservesActiveTriage(t *testing.T) {
	for _, stage := range []string{"dedup", "clean"} {
		t.Run(stage, func(t *testing.T) {
			f := newFixture(t)
			previous := object(f.run(stage)["run"])
			f.createStatus = "analyzing"
			pending := object(f.run(stage)["run"])
			f.exec("UPDATE gallery_reviews SET status='failed' WHERE review_id=?", pending["ref_id"])
			notify := func() {
				f.s.OnReviewChanged(text(pending["ref_id"]))
				f.s.wg.Wait()
			}
			notify()
			failed, err := f.s.Summary(t.Context(), "d", stage)
			must(t, err)
			if object(failed["run"])["status"] != "failed" {
				t.Fatal(failed)
			}
			next := object(f.run(stage)["run"])
			notify()
			summary, err := f.s.Summary(t.Context(), "d", stage)
			must(t, err)
			run := object(summary["run"])
			if run["run_id"] != next["run_id"] || run["status"] != "running" {
				t.Fatal("late callback displaced a new review", run)
			}
			state, err := f.db.QueryRow(t.Context(), "SELECT active_run_id FROM dataset_stage_state WHERE dataset_id='d' AND stage=?", stage)
			must(t, err)
			if state["active_run_id"] != previous["run_id"] {
				t.Fatal("previous automatic decisions lost", state)
			}
		})
	}
}

func TestPendingReviewListenerRecoveryAndHTTPRoutes(t *testing.T) {
	f := newFixture(t)
	f.createStatus = "analyzing"
	summary := f.run("dedup")
	run := object(summary["run"])
	_, e := f.s.Run(context.Background(), "d", "dedup", RunOptions{})
	expectCode(t, e, "stage_run_active")
	f.exec("UPDATE gallery_reviews SET status='ready' WHERE review_id=?", run["ref_id"])
	f.s.OnReviewChanged(text(run["ref_id"]))
	f.s.wg.Wait()
	r, e := f.s.getRun(context.Background(), text(run["run_id"]))
	must(t, e)
	if text(r["status"]) != "succeeded" {
		t.Fatal(r)
	}
	for _, url := range []string{"/api/v1/datasets/d/stages/dedup/triage", "/api/v1/datasets/d/stages/dedup/groups"} {
		w := f.request("GET", url, "")
		if w.Code != 200 {
			t.Fatal(url, w.Code, w.Body.String())
		}
	}
	f.exec("INSERT INTO dataset_stage_runs(id,dataset_id,stage,status,ref_id,created_at,updated_at) VALUES('lost','d','clean','running','absent',3,3)")
	must(t, f.s.Stop())
	must(t, f.ds.Stop())
	must(t, f.db.Close())
	f.db, e = store.Open(f.dbPath)
	must(t, e)
	f.ds, e = datasets.New(context.Background(), datasets.Dependencies{Store: f.db})
	must(t, e)
	f.s = f.service()
	must(t, f.s.Start())
	r, e = f.s.getRun(context.Background(), "lost")
	must(t, e)
	if text(r["error_code"]) != "interrupted" {
		t.Fatal(r)
	}
	w := f.request("POST", "/api/v1/datasets/d/stages/review/run", "")
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request("POST", "/api/v1/datasets/d/stages/tag/run", `{"models":["m"],"batch_size":0}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestCanceledStagesCannotCommitAndConcurrentSummary(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e := f.s.Run(ctx, "d", "dedup", RunOptions{})
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	rows, e := f.db.QueryRows(context.Background(), "SELECT * FROM dataset_stage_runs")
	must(t, e)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	summary := f.run("dedup")
	rid := text(object(summary["run"])["run_id"])
	_, e = f.s.Apply(ctx, "d", "dedup", rid, []GroupDecision{{GroupID: "g", Keep: []string{"a"}}})
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if f.adopted != 0 {
		t.Fatal("cancelled adoption")
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := f.s.Summary(context.Background(), "d", "dedup")
			if e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	run, e := f.s.RunTag(context.Background(), "d", []string{"m"}, 8)
	must(t, e)
	must(t, f.s.Stop())
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	r, e := f.s.WaitTag(ctx2, text(run["run_id"]))
	must(t, e)
	if text(r["status"]) != "cancelled" {
		t.Fatal(r)
	}
}

func TestUndoPersistsAcrossServiceRestart(t *testing.T) {
	f := newFixture(t)
	summary := f.run("dedup")
	run := object(summary["run"])
	runID := text(run["run_id"])

	// Batch 1: manual group adopt (keep a, reject b).
	b1, e := f.s.Apply(context.Background(), "d", "dedup", runID, []GroupDecision{{GroupID: "g", Keep: []string{"a"}}})
	must(t, e)
	// Batch 2: restore auto-rejected item c.
	b2, e := f.s.Apply(context.Background(), "d", "dedup", runID, []GroupDecision{{GroupID: "auto", Keep: []string{"c"}}})
	must(t, e)

	// Simulate full service restart against the same SQLite database.
	must(t, f.s.Stop())
	must(t, f.ds.Stop())
	must(t, f.db.Close())

	f.db, e = store.Open(f.dbPath)
	must(t, e)
	f.ds, e = datasets.New(context.Background(), datasets.Dependencies{Store: f.db})
	must(t, e)
	f.s = f.service()
	must(t, f.s.Start())

	afterRestart, e := f.s.Summary(context.Background(), "d", "dedup")
	must(t, e)
	if afterRestart["undo_depth"] != 2 || afterRestart["last_batch_id"] != b2["batch_id"] {
		t.Fatalf("undo stack did not survive restart: %v", afterRestart)
	}

	// Undo Batch 2 (auto restore) after restart.
	u2, e := f.s.Undo(context.Background(), "d", "dedup", text(b2["batch_id"]))
	must(t, e)
	if u2["undone_groups"] != 1 {
		t.Fatal(u2)
	}
	d, e := f.s.effectiveDecisions(context.Background(), "d", "dedup")
	must(t, e)
	if text(d["c"]["decision"]) != "exclude" || text(d["c"]["reason"]) != "auto_exact" || text(d["c"]["origin"]) != "auto" {
		t.Fatalf("auto-excluded decision not restored: %v", d["c"])
	}

	// Undo Batch 1 (manual group) after restart.
	u1, e := f.s.Undo(context.Background(), "d", "dedup", text(b1["batch_id"]))
	must(t, e)
	if u1["undone_groups"] != 1 {
		t.Fatal(u1)
	}
	d, e = f.s.decisions(context.Background(), "d", "dedup")
	must(t, e)
	if d["a"] != nil || d["b"] != nil {
		t.Fatalf("manual decisions not cleared after restart undo: %v", d)
	}
	afterAll, e := f.s.Summary(context.Background(), "d", "dedup")
	must(t, e)
	if afterAll["undo_depth"] != 0 || afterAll["last_batch_id"] != nil {
		t.Fatalf("expected empty undo stack after undoing all batches: %v", afterAll)
	}
	assets, e := f.db.QueryRows(context.Background(), "SELECT id,lifecycle_state FROM gallery_assets ORDER BY id")
	must(t, e)
	for _, a := range assets {
		if text(a["lifecycle_state"]) != "active" {
			t.Fatalf("expected active gallery asset, got %v", a)
		}
	}
}

func TestT02DecisionLayeringRerunReturnsClearedAutoFindingsAndPreservesDedupUserApproval(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Run 1: c is auto-excluded by dedup.
	summary1 := f.run("dedup")
	run1 := object(summary1["run"])
	run1ID := text(run1["run_id"])

	// Machine auto-exclusion must live in dataset_run_findings, NOT dataset_decisions.
	userOnly, e := f.s.decisions(ctx, "d", "dedup")
	must(t, e)
	if len(userOnly) != 0 {
		t.Fatalf("machine finding polluted user dataset_decisions: %v", userOnly)
	}
	inTag, e := f.ds.StageInput(ctx, "d", "tag")
	must(t, e)
	if slices.ContainsFunc(inTag, func(r Row) bool { return text(r["asset_id"]) == "c" }) {
		t.Fatalf("expected auto-excluded c to be absent from tag input: %v", inTag)
	}

	// User explicitly restores c in dedup.
	_, e = f.s.Apply(ctx, "d", "dedup", run1ID, []GroupDecision{{GroupID: "auto", Keep: []string{"c"}}})
	must(t, e)

	// Run 2: dedup re-runs and still flags c as auto_exact; user's explicit approve must survive in BOTH dedup review and funnel!
	summary2 := f.run("dedup")
	if summary2["counts"].(map[string]int)["automatic_excluded"] != 0 {
		t.Fatalf("dedup re-run overwrote user approval in review counts: %v", summary2["counts"])
	}
	inTag, e = f.ds.StageInput(ctx, "d", "tag")
	must(t, e)
	if !slices.ContainsFunc(inTag, func(r Row) bool { return text(r["asset_id"]) == "c" }) {
		t.Fatalf("expected user-approved c to remain in tag input after dedup re-run: %v", inTag)
	}

	// Clearing user decisions for dedup restores active machine finding immediately.
	cleared, e := f.ds.ClearStageDecisions(ctx, "d", "dedup")
	must(t, e)
	if cleared["cleared"] != int64(1) {
		t.Fatalf("expected 1 cleared user decision, got %v", cleared)
	}
	inTag, e = f.ds.StageInput(ctx, "d", "tag")
	must(t, e)
	if slices.ContainsFunc(inTag, func(r Row) bool { return text(r["asset_id"]) == "c" }) {
		t.Fatalf("expected c to revert to active machine auto-exclusion after clearing user overrides: %v", inTag)
	}

	// Run 3: re-run where c is NO LONGER flagged as auto-excluded -> c must automatically return!
	f.createStatus = "analyzing"
	summary3 := f.run("dedup")
	run3 := object(summary3["run"])
	f.exec("DELETE FROM gallery_review_images WHERE review_id=? AND group_id='auto'", run3["ref_id"])
	f.exec("DELETE FROM gallery_review_groups WHERE review_id=? AND id='auto'", run3["ref_id"])
	f.exec("UPDATE gallery_reviews SET status='ready' WHERE review_id=?", run3["ref_id"])
	f.s.OnReviewChanged(text(run3["ref_id"]))
	f.s.wg.Wait()

	inTag, e = f.ds.StageInput(ctx, "d", "tag")
	must(t, e)
	if !slices.ContainsFunc(inTag, func(r Row) bool { return text(r["asset_id"]) == "c" }) {
		t.Fatalf("expected c to automatically return after re-run without auto-exclusion: %v", inTag)
	}

	// Failed run 4 must not clobber active_run_id (run3).
	f.createStatus = "analyzing"
	summary4 := f.run("dedup")
	run4 := object(summary4["run"])
	f.exec("UPDATE gallery_reviews SET status='failed', error='boom' WHERE review_id=?", run4["ref_id"])
	f.s.OnReviewChanged(text(run4["ref_id"]))
	f.s.wg.Wait()
	state, e := f.db.QueryRow(ctx, "SELECT active_run_id, latest_run_id FROM dataset_stage_state WHERE dataset_id='d' AND stage='dedup'")
	must(t, e)
	if text(state["active_run_id"]) != text(run3["run_id"]) || text(state["latest_run_id"]) != text(run4["run_id"]) {
		t.Fatalf("unexpected stage state after failed run: %v (want active=%s latest=%s)", state, run3["run_id"], run4["run_id"])
	}
}
