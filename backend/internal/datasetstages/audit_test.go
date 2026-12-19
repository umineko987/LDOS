package datasetstages

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ldos/backend/internal/config"
	"ldos/backend/internal/store"
)

func TestSameFaceAuditAndRecommendAnchorsHTTP(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	imgDir := filepath.Join(tmp, "images")
	if err := os.MkdirAll(imgDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.png", "b.png", "c.png"} {
		if err := os.WriteFile(filepath.Join(imgDir, name), []byte("img-"+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	err = db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		if _, e := tx.Exec(`INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES('ds1','AuditDS','style',1,1)`); e != nil {
			return e
		}
		if _, e := tx.Exec(`INSERT INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at) VALUES('src1','imported','S',?,'k',1,1)`, imgDir); e != nil {
			return e
		}
		if _, e := tx.Exec(`INSERT INTO gallery_search_index(asset_id,source_id,file_name,relative_path,txt_content) VALUES
			('a','src1','a.png','a.png','1girl, looking_at_viewer'),
			('b','src1','b.png','b.png','1girl, 1boy, solo_focus')`); e != nil {
			return e
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	workerScript := filepath.Join(tmp, "fake_style_audit.py")
	counterPath := filepath.Join(tmp, "runs.txt")
	scriptBody := `import json, sys, pathlib
args = sys.argv[1:]
job_arg = args[args.index("--job") + 1]
assert job_arg == "-", f"expected stdin --job -, got {job_arg}"
job = json.loads(sys.stdin.read())
counter = pathlib.Path(` + jsonQuote(counterPath) + `)
count = int(counter.read_text()) + 1 if counter.exists() else 1
counter.write_text(str(count))
mode = job["mode"]
ids = [it["asset_id"] for it in job["items"]]
if mode == "same_face_audit":
    result = {
        "schema_version": 1,
        "mode": "same_face_audit",
        "analyzed_items": len(ids),
        "sampled_items": len(ids),
        "total_input_items": len(ids),
        "sampled": False,
        "match_threshold": job["options"]["match_threshold"],
        "clusters": [{"cluster_id": 0, "asset_ids": ids[:2], "size": 2, "share": 0.66667, "mean_internal_distance": 0.08, "representative_asset_id": ids[0]}],
        "recurring_cluster_count": 1,
        "singleton_count": max(0, len(ids) - 2),
        "max_cluster_share": 0.66667,
        "concentration_risk": "high",
        "skipped": [],
        "seconds": 0.01,
    }
else:
    # Verify solo_score and front_score were inferred for asset "a".
    by_id = {it["asset_id"]: it for it in job["items"]}
    assert by_id["a"].get("solo_score", 0) > 0.9, f"expected inferred solo_score: {by_id['a']}"
    assert by_id["a"].get("front_score", 0) > 0.85, f"expected inferred front_score: {by_id['a']}"
    assert by_id["b"]["solo_score"] < 0.2
    assert "front_score" not in by_id["b"]
    assert "solo_score" not in by_id["c"] and "front_score" not in by_id["c"]
    result = {
        "schema_version": 1,
        "mode": "recommend_ccip_anchors",
        "analyzed_items": len(ids),
        "recommended_asset_ids": ids[:3],
        "recommendations": [{"asset_id": aid, "rank": i + 1, "score": 0.9 - i * 0.05, "reason": "core_medoid"} for i, aid in enumerate(ids[:3])],
        "clusters_covered": [0],
        "total_clusters": 1,
        "skipped": [],
        "seconds": 0.01,
    }
print(json.dumps({"type": "done", "mode": mode, "result": result}))
`
	if err := os.WriteFile(workerScript, []byte(scriptBody), 0600); err != nil {
		t.Fatal(err)
	}

	ccipReady := false
	digest := "digest-v1"
	members := []Row{
		{"asset_id": "a", "source_id": "src1", "relative_path": "a.png", "width": 1024, "height": 1024},
		{"asset_id": "b", "source_id": "src1", "relative_path": "b.png", "width": 1024, "height": 1024},
		{"asset_id": "c", "source_id": "src1", "relative_path": "c.png", "width": 896, "height": 1152},
	}

	svc, err := New(ctx, Dependencies{
		Store: db,
		Settings: config.Settings{
			RuntimeDir: filepath.Join(tmp, "runtime"),
			Dedup:      config.Dedup{Enabled: true, ModelDir: filepath.Join(tmp, "models"), ShutdownGraceSeconds: 1},
		},
		PythonExecutable: func() string { return "/usr/bin/python3" },
		StyleAuditScript: workerScript,
		CheckCCIP: func(context.Context) (bool, string, error) {
			if !ccipReady {
				return false, "缺少 ccip 模型", nil
			}
			return true, "", nil
		},
		StageInput: func(context.Context, string, string) ([]Row, error) {
			return members, nil
		},
		StageInputDigest: func(context.Context, string, string) (string, error) {
			return digest, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	mux := http.NewServeMux()
	svc.Register(mux)

	// 1. GET before any audit returns status="none".
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/datasets/ds1/audit/same-face", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 for initial GET, got %d: %s", w.Code, w.Body.String())
	}
	var initial Row
	_ = json.Unmarshal(w.Body.Bytes(), &initial)
	if text(initial["status"]) != "none" {
		t.Fatalf("expected status=none, got %+v", initial)
	}

	// 2. POST when CCIP unavailable returns 409 model_unavailable.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/datasets/ds1/audit/same-face", bytes.NewBufferString(`{}`)))
	if w.Code != 409 {
		t.Fatalf("expected 409 when CCIP unavailable, got %d: %s", w.Code, w.Body.String())
	}

	// 3. POST runs worker, caches result, and second POST hits cache without re-running worker.
	ccipReady = true
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/datasets/ds1/audit/same-face", bytes.NewBufferString(`{}`)))
	if w.Code != 200 {
		t.Fatalf("expected 200 for same-face run, got %d: %s", w.Code, w.Body.String())
	}
	var runRes Row
	_ = json.Unmarshal(w.Body.Bytes(), &runRes)
	if float(runRes["match_threshold"]) != 0.165 || text(runRes["concentration_risk"]) != "high" || int(number(runRes["sampled_count"])) != 3 || int(number(runRes["total_count"])) != 3 || runRes["cached"] != false {
		t.Fatalf("unexpected same-face result: %+v", runRes)
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/datasets/ds1/audit/same-face", bytes.NewBufferString(`{}`)))
	var cachedRes Row
	_ = json.Unmarshal(w.Body.Bytes(), &cachedRes)
	if w.Code != 200 || cachedRes["cached"] != true {
		t.Fatalf("expected cached hit on second POST, got %d %+v", w.Code, cachedRes)
	}
	if rawCount, _ := os.ReadFile(counterPath); string(rawCount) != "1" {
		t.Fatalf("expected worker to run once (cached second time), got %q", string(rawCount))
	}

	// Changing the requested threshold must invalidate the cached analysis.
	custom := 0.20
	for _, req := range []SameFaceAuditRequest{{MatchThreshold: &custom}, {}} {
		result, err := svc.RunSameFaceAudit(ctx, "ds1", req)
		if err != nil || result["cached"] != false {
			t.Fatalf("unexpected threshold cache hit: %+v %v", result, err)
		}
	}
	// 4. Changing input_digest makes GET return status="stale".
	digest = "digest-v2"
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/datasets/ds1/audit/same-face", nil))
	var staleRes Row
	_ = json.Unmarshal(w.Body.Bytes(), &staleRes)
	if text(staleRes["status"]) != "stale" || staleRes["stale"] != true {
		t.Fatalf("expected stale GET after digest change, got %+v", staleRes)
	}

	// 5. POST /clean/recommend-anchors returns recommended asset_ids and reasons.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/datasets/ds1/clean/recommend-anchors", bytes.NewBufferString(`{"top_k":3}`)))
	if w.Code != 200 {
		t.Fatalf("expected 200 for recommend-anchors, got %d: %s", w.Code, w.Body.String())
	}
	var anchorRes Row
	_ = json.Unmarshal(w.Body.Bytes(), &anchorRes)
	if ids, ok := anchorRes["asset_ids"].([]any); !ok || len(ids) != 3 {
		t.Fatalf("unexpected anchor recommendation response: %+v", anchorRes)
	}

	// 6. Symlinked same-face.json is rejected by readAuditJSON (O_NOFOLLOW).
	cachePath, err := svc.sameFaceCachePath("ds1")
	if err != nil {
		t.Fatal(err)
	}
	targetJSON := filepath.Join(tmp, "external.json")
	if err := os.WriteFile(targetJSON, []byte(`{"status":"ready"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cachePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetJSON, cachePath); err != nil {
		t.Fatal(err)
	}
	if _, err := readAuditJSON(cachePath); err == nil {
		t.Fatal("expected symlinked audit cache to be rejected")
	}
}

func TestCancelForDeletionCancelsActiveAuditAndPreventsCacheResurrection(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	imgDir := filepath.Join(tmp, "images")
	if err := os.MkdirAll(imgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "a.png"), []byte("img-a"), 0600); err != nil {
		t.Fatal(err)
	}
	err = db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		if _, e := tx.Exec(`INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES('dsdel','DelAudit','style',1,1)`); e != nil {
			return e
		}
		if _, e := tx.Exec(`INSERT INTO gallery_sources(id,kind,display_name,root_path,canonical_root_key,created_at,updated_at) VALUES('src1','imported','S',?,'k',1,1)`, imgDir); e != nil {
			return e
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	startedMarker := filepath.Join(tmp, "worker.started")
	slowWorker := filepath.Join(tmp, "slow_audit.py")
	scriptBody := `import json, pathlib, sys, time
_ = json.loads(sys.stdin.read())
pathlib.Path(` + jsonQuote(startedMarker) + `).write_text("started")
time.sleep(30)
print(json.dumps({"type": "done", "mode": "same_face_audit", "result": {"analyzed_items": 1, "clusters": [], "max_cluster_share": 0.0, "concentration_risk": "low"}}))
`
	if err := os.WriteFile(slowWorker, []byte(scriptBody), 0600); err != nil {
		t.Fatal(err)
	}

	svc, err := New(ctx, Dependencies{
		Store: db,
		Settings: config.Settings{
			RuntimeDir: filepath.Join(tmp, "runtime"),
			Dedup:      config.Dedup{Enabled: true, ModelDir: filepath.Join(tmp, "models"), ShutdownGraceSeconds: 0.2},
		},
		PythonExecutable: func() string { return "/usr/bin/python3" },
		StyleAuditScript: slowWorker,
		CheckCCIP:        func(context.Context) (bool, string, error) { return true, "", nil },
		StageInput: func(context.Context, string, string) ([]Row, error) {
			return []Row{{"asset_id": "a", "source_id": "src1", "relative_path": "a.png", "width": 512, "height": 512}}, nil
		},
		StageInputDigest: func(context.Context, string, string) (string, error) { return "dig-del", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	auditDone := make(chan error, 1)
	go func() {
		_, runErr := svc.RunSameFaceAudit(ctx, "dsdel", SameFaceAuditRequest{})
		auditDone <- runErr
	}()

	// Wait for the slow audit worker process to start.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(startedMarker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slow audit worker did not start in time")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Mark dataset deleting and invoke CancelForDeletion while audit is in flight.
	if err := db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`UPDATE datasets SET lifecycle_state='deleting' WHERE id='dsdel'`)
		return e
	}); err != nil {
		t.Fatal(err)
	}

	cancelCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := svc.CancelForDeletion(cancelCtx, "dsdel"); err != nil {
		t.Fatalf("CancelForDeletion failed: %v", err)
	}

	select {
	case runErr := <-auditDone:
		if runErr == nil {
			t.Fatal("expected active RunSameFaceAudit to fail/cancel during deletion")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunSameFaceAudit did not exit after CancelForDeletion")
	}

	cachePath, err := svc.sameFaceCachePath("dsdel")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("expected same-face.json to be absent after deletion, got err=%v", err)
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
