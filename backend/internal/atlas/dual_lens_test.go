package atlas

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ldos/backend/internal/config"
	"ldos/backend/internal/knowledge"
)

func TestDualLensStyleAtlasProvenanceEraDriftAndTFIDF(t *testing.T) {
	ctx := context.Background()
	s, _ := fixture(t)

	// Install a minimal knowledge pack so character TF-IDF slot weighting is active.
	projectRoot := filepath.Clean(filepath.Join("..", "..", ".."))
	ks, err := knowledge.New(ctx, knowledge.Dependencies{
		Settings: config.Settings{
			ProjectDir:  projectRoot,
			RuntimeDir:  filepath.Join(t.TempDir(), "k-runtime"),
			SettingsDir: filepath.Join(t.TempDir(), "k-settings"),
		},
		Options: knowledge.Options{DisableRateLimit: true},
	})
	must(t, err)
	defer ks.Close()
	_, err = ks.InstallOrUpdate(ctx, knowledge.InstallPackRequest{Mode: "seed_minimal"})
	must(t, err)
	s.deps.Knowledge = ks

	// Seed provenance rows for a & b.
	pubA := int64(1640995200) // 2022-01-01
	pubB := int64(1704067200) // 2024-01-01
	must(t, s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO gallery_asset_provenance(asset_id,source_id,site,work_id,page,source_url,upstream_source_url,author,title,quality,rating,published_raw,published_at,published_source,published_confidence,artists_json,characters_json,copyrights_json,tags_json,meta_tags_json,sidecar_version,updated_at)
			VALUES('a','s','danbooru','1',0,'','','artist_one','A','original','g','2022-01-01',?,'exact','high','["artist_one"]','[]','[]','[]','[]','1',1),
			      ('b','s','pixiv','2',0,'','','artist_one','B','original','g','2024-01-01',?,'pixiv_id_estimated','medium','["artist_one"]','[]','[]','[]','[]','1',1)`, pubA, pubB)
		return e
	}))

	// 1. Missing Kaloscope model returns 409 model_unavailable with details.model_key.
	kaloscopeInstalled := false
	s.deps.KaloscopeInstalled = func() bool { return kaloscopeInstalled }
	mux := http.NewServeMux()
	s.Register(mux)

	req := httptest.NewRequest("POST", "/api/v1/datasets/d/atlas/run", bytes.NewBufferString(`{"lens":"style"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 409 {
		t.Fatalf("expected 409 when kaloscope missing, got %d: %s", w.Code, w.Body.String())
	}
	var errResp map[string]any
	must(t, json.Unmarshal(w.Body.Bytes(), &errResp))
	errObj := object(errResp["error"])
	if text(errObj["code"]) != "model_unavailable" || text(object(errObj["details"])["model_key"]) != "kaloscope-style" {
		t.Fatalf("unexpected 409 body: %+v", errResp)
	}

	// Invalid lens must fail with 422.
	wBad := httptest.NewRecorder()
	mux.ServeHTTP(wBad, httptest.NewRequest("GET", "/api/v1/datasets/d/atlas?lens=bogus", nil))
	if wBad.Code != 422 {
		t.Fatalf("expected 422 for bogus lens, got %d", wBad.Code)
	}

	// 2. Run content lens first so we verify style lens keeps content pointers intact.
	_, err = s.Run(ctx, "d", RunRequest{Lens: LensContent})
	must(t, err)
	waitRun(t, s, "d")
	contentRun := s.currentForLens("d", LensContent)
	if contentRun == "" {
		t.Fatal("content run not published")
	}

	// 3. Swap worker script to emit a realistic style-lens atlas.json with era_drift & style_summary.
	kaloscopeInstalled = true
	model := filepath.Join(s.deps.Settings.Dedup.ModelDir, "kaloscope", "kaloscope_2-0.onnx")
	must(t, os.MkdirAll(filepath.Dir(model), 0700))
	must(t, os.WriteFile(model, []byte("abc"), 0600))
	styleWorker := filepath.Join(t.TempDir(), "style_worker.py")
	workerCode := `import json, sys, pathlib
args = sys.argv[1:]
job_path = args[args.index("--job") + 1]
job = json.loads(pathlib.Path(job_path).read_text())
assert job["options"].get("lens") == "style", f"expected style lens, got {job['options']}"
assert job["options"]["repr_id"] == "kaloscope:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad:centered_rad1536_int8:v1"
assert all("published_ts" in it and "site" in it for it in job["items"]), f"missing provenance in job items: {job['items']}"
out = pathlib.Path(job["output_dir"])
(out / "sprites").mkdir(parents=True, exist_ok=True)
(out / "sprites" / "sheet-0000.webp").write_bytes(b"RIFFstyleWEBP")
items = [
  {"asset_id": it["asset_id"], "sha256": it["sha256"], "x": idx * 0.5, "y": 0.25, "cluster": idx, "outlier": 0.1, "sprite": [0, idx], "style_centroid_distance": 0.12 + idx * 0.05}
  for idx, it in enumerate(job["items"])
]
payload = {
  "schema_version": 1,
  "lens": "style",
  "method": "fixture-style",
  "items": items,
  "clusters": [
    {"id": 0, "size": 1, "share": 0.5, "x": 0.0, "y": 0.25, "medoid_asset_id": "a"},
    {"id": 1, "size": 1, "share": 0.5, "x": 0.5, "y": 0.25, "medoid_asset_id": "b"},
  ],
  "params": {"lens": "style", "outlier_threshold": 0.8},
  "counts": {"items": len(items), "clusters": 2},
  "vectors": {"dims": 2, "dtype": "int8", "encoding": "base64", "order": "items", "scales": [0.2, 0.3], "data": "AP9/gA=="},
  "sprites": {"format": "webp", "sheet_size": 1024, "cell_size": 32, "columns": 32, "per_sheet": 1024, "sheets": ["sprites/sheet-0000.webp"]},
  "skipped": [],
  "style_summary": {"median_centroid_distance": 0.145, "p90_centroid_distance": 0.17, "max_centroid_distance": 0.17},
  "top_artists": [{"artist": "artist_one", "mean_score": 0.85, "top1_share": 1.0, "max_score": 0.9}],
  "era_drift": {
    "granularity": "half_year",
    "dated_items": 2,
    "total_items": 2,
    "coverage": 1.0,
    "earliest_ts": 1640995200.0,
    "latest_ts": 1704067200.0,
    "max_step_drift": 0.31,
    "cumulative_drift": 0.31,
    "buckets": [
      {"bucket": "2022-H1", "start_ts": 1640995200.0, "end_ts": 1656633600.0, "count": 1, "asset_ids": ["a"], "drift_from_prev": None, "drift_from_first": 0.0},
      {"bucket": "2024-H1", "start_ts": 1704067200.0, "end_ts": 1719792000.0, "count": 1, "asset_ids": ["b"], "drift_from_prev": 0.31, "drift_from_first": 0.31},
    ],
    "inflection_points": [
      {"bucket": "2024-H1", "previous_bucket": "2022-H1", "boundary_ts": 1704067200.0, "drift": 0.31, "z_score": 2.9}
    ]
  }
}
(out / "atlas.json").write_text(json.dumps(payload))
print('{"type":"done"}')
`
	must(t, os.WriteFile(styleWorker, []byte(workerCode), 0600))
	s.deps.Settings.Dedup.AtlasScript = styleWorker
	s.deps.PythonExecutable = func() string { return "/usr/bin/python3" }

	wRun := httptest.NewRecorder()
	mux.ServeHTTP(wRun, httptest.NewRequest("POST", "/api/v1/datasets/d/atlas/run", bytes.NewBufferString(`{"lens":"style"}`)))
	if wRun.Code != 202 {
		t.Fatalf("expected 202 for style run, got %d: %s", wRun.Code, wRun.Body.String())
	}
	// Wait for style active run to finish.
	s.mu.Lock()
	activeStyle := s.active[lensKey("d", LensStyle)]
	s.mu.Unlock()
	if activeStyle != nil {
		select {
		case <-activeStyle.finished:
		case <-time.After(10 * time.Second):
			t.Fatal("style atlas run timed out")
		}
	}

	// Verify content run is still intact and separate from style run!
	styleRun := s.currentForLens("d", LensStyle)
	if styleRun == "" || styleRun == contentRun {
		t.Fatalf("expected distinct content (%q) and style (%q) runs", contentRun, styleRun)
	}
	if _, ok := s.loadRun("d", contentRun); !ok {
		t.Fatal("content run was unexpectedly pruned by style run")
	}

	// GET /atlas?lens=style returns normalized era_drift, style_summary, top_artists, and provenance fields!
	wGet := httptest.NewRecorder()
	mux.ServeHTTP(wGet, httptest.NewRequest("GET", "/api/v1/datasets/d/atlas?lens=style", nil))
	if wGet.Code != 200 {
		t.Fatalf("expected 200 for style payload, got %d: %s", wGet.Code, wGet.Body.String())
	}
	var stylePayload Record
	must(t, json.Unmarshal(wGet.Body.Bytes(), &stylePayload))
	if text(stylePayload["lens"]) != "style" || text(stylePayload["status"]) != "ready" {
		t.Fatalf("unexpected style payload header: %+v", stylePayload)
	}
	if stylePayload["style_summary"] == nil || len(array(stylePayload["top_artists"])) != 1 {
		t.Fatalf("missing style_summary or top_artists: %+v", stylePayload)
	}
	era := object(stylePayload["era_drift"])
	inflections := array(era["inflection_points"])
	if len(inflections) != 1 || text(inflections[0]) != "2024-H1" {
		t.Fatalf("expected normalized string inflection_points ['2024-H1'], got %+v", era)
	}
	buckets := array(era["buckets"])
	if len(buckets) != 2 || text(object(buckets[1])["label"]) != "2024-H1" || number(object(buckets[1])["drift_vs_prev"]) != 0.31 || object(buckets[1])["is_inflection"] != true {
		t.Fatalf("unexpected normalized era buckets: %+v", buckets)
	}
	items := array(stylePayload["items"])
	item0 := object(items[0])
	if number(item0["published_at"]) != float64(pubA) || text(item0["site"]) != "danbooru" || text(item0["author"]) != "artist_one" || text(item0["published_source"]) != "exact" || number(item0["style_centroid_distance"]) <= 0 {
		t.Fatalf("missing provenance / style_centroid_distance on atlas item: %+v", item0)
	}

	// 4. Verify semantic TF-IDF + Knowledge slot topTags deprioritizes identity_permanent & quality_noise_meta on character datasets.
	charItems := []Record{
		{"asset_id": "c1", "cluster": 0},
		{"asset_id": "c2", "cluster": 0},
		{"asset_id": "c3", "cluster": 1},
		{"asset_id": "c4", "cluster": 1},
	}
	charCaptions := map[string]string{
		"c1": "1girl, solo, blue_hair, red_eyes, masterpiece, school_uniform, serafuku",
		"c2": "1girl, solo, blue_hair, red_eyes, masterpiece, school_uniform, pleated_skirt",
		"c3": "1girl, solo, blue_hair, red_eyes, masterpiece, swimsuit, beach",
		"c4": "1girl, solo, blue_hair, red_eyes, masterpiece, swimsuit, ocean",
	}
	top := s.topTags(ctx, "d", "character", LensContent, charItems, charCaptions, "")
	joined0 := strings.Join(top[0], ",")
	joined1 := strings.Join(top[1], ",")
	if !strings.Contains(joined0, "school_uniform") || strings.Contains(joined0, "1girl") || strings.Contains(joined0, "blue_hair") || strings.Contains(joined0, "masterpiece") {
		t.Fatalf("expected cluster 0 outfit label without identity/meta noise, got %v", top[0])
	}
	if !strings.Contains(joined1, "swimsuit") || strings.Contains(joined1, "1girl") || strings.Contains(joined1, "blue_hair") {
		t.Fatalf("expected cluster 1 outfit/scene label without identity/meta noise, got %v", top[1])
	}
}
