package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/captions"
	"ldos/backend/internal/config"
	"ldos/backend/internal/credentials"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/datasetstages"
	"ldos/backend/internal/diagnostics"
	"ldos/backend/internal/downloads"
	"ldos/backend/internal/httpapi"
	"ldos/backend/internal/policy"
	"ldos/backend/internal/reviews"
	"ldos/backend/internal/store"
)

func attachNativeDataset(t *testing.T, b *businessRuntime, path string) (string, string) {
	t.Helper()
	source, err := b.gallery.ImportSource(b.ctx, path, "Pipeline")
	nativeOK(t, err)
	sid := valueString(source["source_id"])
	_, err = b.gallery.Scan(b.ctx, sid)
	nativeOK(t, err)
	dataset, err := b.datasets.Create(b.ctx, datasets.CreateOptions{Name: "Pipeline", Kind: "style"})
	nativeOK(t, err)
	did := valueString(dataset["dataset_id"])
	_, _, err = b.datasets.AttachSource(b.ctx, did, sid)
	nativeOK(t, err)
	nativeOK(t, b.datasets.WaitHashing(b.ctx))
	return did, sid
}
func TestNativeCaptionBOMUndoAndExternalConflict(t *testing.T) {
	b, root := nativeBusinessFixture(t, false)
	images := filepath.Join(root, "images")
	nativePicture(t, filepath.Join(images, "a.png"), 30)
	original := "\ufeffcat, original"
	path := filepath.Join(images, "a.txt")
	nativeOK(t, os.WriteFile(path, []byte(original), 0600))
	did, sid := attachNativeDataset(t, b, images)
	id := nativeAssetID(t, b, sid, "a.png")
	annotations, err := b.readAnnotations(b.ctx, []string{id}, "tags")
	nativeOK(t, err)
	if !annotations[id].BOM {
		t.Fatal("BOM omitted from caption snapshot")
	}
	// Dataset edit writes to dataset_captions overlay without mutating raw disk .txt.
	_, err = b.pipeline.captions.Edit(b.ctx, did, id, "cat, dataset_overlay", "base:"+annotations[id].DiskVersion)
	nativeOK(t, err)
	content, err := os.ReadFile(path)
	nativeOK(t, err)
	if string(content) != original {
		t.Fatalf("dataset overlay edit mutated raw disk: %q", content)
	}
	// Direct gallery-source edit writes to disk, preserves BOM on undo, and rejects external disk conflict.
	mux := http.NewServeMux()
	b.pipeline.captions.Register(mux)
	putSource := func(text, expected string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"text": text, "expected_version": expected})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/gallery/sources/"+sid+"/captions/"+id, strings.NewReader(string(body))))
		return w
	}
	w := putSource("cat, edited", annotations[id].DiskVersion)
	if w.Code != http.StatusOK {
		t.Fatalf("source caption edit failed: %d %s", w.Code, w.Body.String())
	}
	var editResp map[string]any
	nativeOK(t, json.Unmarshal(w.Body.Bytes(), &editResp))
	content, err = os.ReadFile(path)
	nativeOK(t, err)
	if string(content) != "cat, edited" {
		t.Fatalf("caption normalization changed: %q", content)
	}
	_, err = b.pipeline.captions.Undo(b.ctx, valueString(editResp["batch_id"]))
	nativeOK(t, err)
	content, err = os.ReadFile(path)
	nativeOK(t, err)
	if string(content) != original {
		t.Fatalf("undo did not restore caption: %q", content)
	}
	annotations, err = b.readAnnotations(b.ctx, []string{id}, "tags")
	nativeOK(t, err)
	nativeOK(t, os.WriteFile(path, []byte("external edit"), 0600))
	w = putSource("overwrite", annotations[id].DiskVersion)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"caption_version_conflict"`) {
		t.Fatalf("expected 409 caption_version_conflict, got %d %s", w.Code, w.Body.String())
	}
	// Dataset edit also checks expected_version on overlay.
	_, err = b.pipeline.captions.Edit(b.ctx, did, id, "overwrite", "stale-version")
	var conflict *captions.Error
	if !errors.As(err, &conflict) || conflict.Code != "caption_version_conflict" {
		t.Fatal(err)
	}
	content, err = os.ReadFile(path)
	nativeOK(t, err)
	if string(content) != "external edit" {
		t.Fatal("external edit overwritten")
	}
	public, err := b.gallery.GetAnnotation(b.ctx, id)
	nativeOK(t, err)
	if _, ok := public["bom"]; ok {
		t.Fatal("private BOM metadata added to HTTP projection")
	}
}
func TestNativeDatasetReviewAcceptsCompleteInput(t *testing.T) {
	b, root := nativeBusinessFixture(t, true)
	images := filepath.Join(root, "images")
	for i := 0; i < 205; i++ {
		nativePicture(t, filepath.Join(images, fmt.Sprintf("%03d.png", i)), uint8(i))
	}
	did, _ := attachNativeDataset(t, b, images)
	members, err := b.datasets.MemberRows(b.ctx, did)
	nativeOK(t, err)
	ids := []string{}
	for _, m := range members {
		ids = append(ids, valueString(m["asset_id"]))
	}
	_, err = b.reviews.CreateGallery(b.ctx, nil, ids, nil)
	var bounded *reviews.Error
	if !errors.As(err, &bounded) || bounded.Status != 422 {
		t.Fatalf("interactive gallery lost its input bound: %v", err)
	}
	summary, err := b.pipeline.stages.Run(b.ctx, did, "dedup", datasetstages.RunOptions{})
	nativeOK(t, err)
	nativeWait(t, func() bool {
		summary, err = b.pipeline.stages.Summary(b.ctx, did, "dedup")
		nativeOK(t, err)
		run := summary["run"].(map[string]any)
		if run["status"] == "failed" {
			t.Fatal(summary)
		}
		return run["status"] == "succeeded"
	})
	rid := valueString(summary["review_id"])
	review, err := b.reviews.GetGallery(b.ctx, rid)
	nativeOK(t, err)
	if valueFloat(review["total_image_count"]) != 205 {
		t.Fatal("dataset input truncated", review)
	}
}
func TestNativeCrawlReviewJournalSurvivesRescan(t *testing.T) {
	b, root := nativeBusinessFixture(t, true)
	output := filepath.Join(root, "downloads/batch")
	nativePicture(t, filepath.Join(output, "a.png"), 10)
	nativePicture(t, filepath.Join(output, "b.png"), 20)
	nativeOK(t, b.db.WriteTransaction(b.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(b.ctx, `INSERT INTO crawl_batches(id,status,output_dir,concurrency,max_tasks,created_at,updated_at,finished_at) VALUES('review-batch','succeeded',?,1,100,1,1,2)`, output)
		return err
	}))
	batch, err := b.crawls.Get(b.ctx, "review-batch")
	nativeOK(t, err)
	nativeOK(t, b.batchFinished(b.ctx, batch))
	// Choice 3: batchFinished no longer auto-starts retired legacy crawl_reviews.
	if existing, err := b.db.QueryRow(b.ctx, "SELECT batch_id FROM crawl_reviews WHERE batch_id='review-batch'"); err != nil || existing != nil {
		t.Fatalf("batchFinished unexpectedly auto-started crawl_review: row=%v err=%v", existing, err)
	}
	// Historical reconciliation path: if a legacy crawl_review row exists, journal reconciliation still survives rescan.
	_, err = b.reviews.StartCrawl(b.ctx, "review-batch")
	nativeOK(t, err)
	nativeWait(t, func() bool {
		r, err := b.reviews.GetCrawl(b.ctx, "review-batch")
		nativeOK(t, err)
		if r["status"] == "failed" {
			t.Fatal(r)
		}
		return r["status"] == "ready"
	})
	sources, err := b.gallery.ListSources(b.ctx)
	nativeOK(t, err)
	if len(sources) != 1 {
		t.Fatal(sources)
	}
	sid := valueString(sources[0]["source_id"])
	_, err = b.gallery.Scan(b.ctx, sid)
	nativeOK(t, err)
	_, err = b.reviews.UpdateCrawlDecisions(b.ctx, "review-batch", []reviews.Decision{{GroupID: "fixture-group", SelectedImageIDs: []string{"a.png"}}})
	nativeOK(t, err)
	result, err := b.reviews.ApplyCrawl(b.ctx, "review-batch")
	nativeOK(t, err)
	if result["status"] != "applied" {
		t.Fatal(result)
	}
	event, err := b.db.QueryRow(b.ctx, "SELECT * FROM gallery_reconciliation_events WHERE batch_id='review-batch'")
	nativeOK(t, err)
	if event["status"] != "applied" {
		t.Fatal("review journal was not applied", event)
	}
	_, err = b.gallery.Scan(b.ctx, sid)
	nativeOK(t, err)
	rows, err := b.db.QueryRows(b.ctx, "SELECT relative_path,dedup_visibility FROM gallery_assets WHERE source_id=? AND lifecycle_state='active' ORDER BY relative_path", sid)
	nativeOK(t, err)
	if len(rows) != 2 || rows[0]["relative_path"] != "a.png" || rows[0]["dedup_visibility"] != "kept" || rows[1]["dedup_visibility"] != "excluded" {
		t.Fatal(rows)
	}
	nativePicture(t, filepath.Join(output, "b.png"), 99)
	_, err = b.gallery.Scan(b.ctx, sid)
	nativeOK(t, err)
	// The supervisor can replay the completion callback after a scan, including
	// on restart. It must not apply the old rejection to the replacement.
	nativeOK(t, b.batchFinished(b.ctx, batch))
	fresh, err := b.db.QueryRow(b.ctx, "SELECT dedup_visibility,lifecycle_state FROM gallery_assets WHERE source_id=? AND relative_path='b.png'", sid)
	nativeOK(t, err)
	if fresh["dedup_visibility"] != "candidate" || fresh["lifecycle_state"] != "active" {
		t.Fatal("new file at a rejected original path stayed excluded", fresh)
	}
	rejected, err := b.db.QueryRow(b.ctx, "SELECT dedup_visibility FROM gallery_assets WHERE source_id=? AND relative_path=?", sid, rows[1]["relative_path"])
	nativeOK(t, err)
	if rejected["dedup_visibility"] != "excluded" {
		t.Fatal("moved original lost its rejection", rejected)
	}
}
func TestNativeHTTPContractRoutesMounted(t *testing.T) {
	b, _ := nativeBusinessFixture(t, false)
	settings := b.settings.snapshot()
	bus := activity.NewBus(0)
	defer bus.Close()
	jobs := activity.NewRegistry(bus)
	proxy, err := newProxyRuntime(settings)
	nativeOK(t, err)
	defer proxy.stop()
	downloadSettings := downloads.NewWithPool(settings.RuntimeDir, downloadPool{pool: proxy.pool})
	auth, vault, err := newAuthorizationRuntime(b.ctx, settings, downloadSettings)
	nativeOK(t, err)
	defer auth.Stop()
	task, err := newTaskRuntime(settings, b.db, schedulerPool{pool: proxy.pool})
	nativeOK(t, err)
	defer task.stop()
	search, err := newSearchRuntime(settings, b.db, task.runner, proxy.pool, vault, auth)
	nativeOK(t, err)
	diagnostic := diagnostics.New(b.ctx, b.modelSettings)
	defer diagnostic.Stop()
	var mux *http.ServeMux
	httpapi.New(settings, b.db, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { httpapi.JSON(w, 200, jobs.List()) }), bus, downloadSettings, policy.New(settings.DefaultSitePolicy, b.db),
		httpapi.WithProxy(proxy.handler), httpapi.WithAuthorization(auth.Handler()), httpapi.WithTasks(task.service), httpapi.WithSearch(search), b.register,
		httpapi.WithDiagnostics(httpapi.RuntimeDiagnostics{Settings: b.modelSettings, Tasks: task.scheduler.Summary, Crawls: b.crawls.Status, Ready: func(ctx context.Context) map[string]any {
			return diagnostic.Readiness(ctx, true, proxy.pool.Status(), proxy.pool.HealthSummary(), task.scheduler.Summary(), b.crawls.Status())
		}}),
		func(m *http.ServeMux) { mux = m },
	)
	placeholder := regexp.MustCompile(`\{[^}]+\}`)
	for _, route := range httpapi.ContractRoutes() {
		path := placeholder.ReplaceAllString(route.Path, "fixture")
		_, pattern := mux.Handler(&http.Request{Method: route.Method, URL: &url.URL{Path: path}})
		if pattern == "" {
			t.Errorf("missing original route: %s %s", route.Method, route.Path)
		}
	}
}

func TestNativeNonDestructiveCleanDedupRestartUndoAndSharedSource(t *testing.T) {
	root := t.TempDir()
	images := filepath.Join(root, "images")
	for i, name := range []string{"a", "b", "c", "d"} {
		nativePicture(t, filepath.Join(images, name+".png"), uint8(10*(i+1)))
		nativeOK(t, os.WriteFile(filepath.Join(images, name+".txt"), []byte("tag_"+name), 0600))
	}

	raw, err := json.Marshal(map[string]any{
		"runtime_dir":          filepath.Join(root, "runtime"),
		"database_path":        filepath.Join(root, "runtime/db.sqlite3"),
		"workspace_dir":        filepath.Join(root, "workspace"),
		"default_output_root":  filepath.Join(root, "downloads"),
		"allowed_output_roots": []string{root},
		"allowed_cookie_roots": []string{filepath.Join(root, "cookies")},
		"allowed_config_roots": []string{root},
		"proxy":                map[string]any{"enabled": false},
		"server":               map[string]any{"allow_private_targets": true},
		"dedup":                map[string]any{"enabled": true},
		"gallery":              map[string]any{"cache_file": filepath.Join(root, "cache.sqlite3"), "migrate_default_auth": false},
		"default_site_policy":  map[string]any{"proxy_mode": "direct"},
	})
	nativeOK(t, err)
	cfgPath := filepath.Join(root, "config.json")
	nativeOK(t, os.WriteFile(cfgPath, raw, 0600))

	runner := func(ctx context.Context, input reviews.WorkerInput) (reviews.Manifest, string, error) {
		m := reviews.Manifest{
			SchemaVersion: 3,
			ReviewID:      input.ReviewID,
			FilterConfig:  input.FilterConfig,
			Counts:        map[string]int{"images": len(input.Images)},
			Groups:        []reviews.ManifestGroup{},
			AutoGroups:    []reviews.ManifestGroup{},
			FilteredItems: []reviews.ManifestImage{},
		}
		byPath := map[string]reviews.ManifestImage{}
		for n, v := range input.Images {
			byPath[v.RelativePath] = reviews.ManifestImage{
				ID:           v.AssetID,
				Ordinal:      n + 1,
				RelativePath: v.SourceID + "/" + v.RelativePath,
				Recommended:  n == 0,
				Metadata:     map[string]any{"w": 3, "h": 2},
			}
		}
		// Clean mode: BasicDedup=false, FilterMonochrome=true, FilterSketch=true
		if input.FilterConfig != nil && !input.FilterConfig.Options.BasicDedup {
			if im, ok := byPath["b.png"]; ok {
				im.Metadata["classifications"] = []any{"monochrome", "rough"}
				m.Groups = append(m.Groups, reviews.ManifestGroup{ID: "clean-b", Ordinal: len(m.Groups) + 1, Kind: "single", Items: []reviews.ManifestImage{im}})
			}
			if im, ok := byPath["c.png"]; ok && input.FilterConfig.Options.FilterCharacter {
				im.Reason = "filter_character"
				m.FilteredItems = append(m.FilteredItems, im)
			}
			for _, name := range []string{"a.png", "c.png", "d.png"} {
				if name == "c.png" && input.FilterConfig.Options.FilterCharacter {
					continue
				}
				if im, ok := byPath[name]; ok {
					m.Groups = append(m.Groups, reviews.ManifestGroup{ID: "clean-" + name, Ordinal: len(m.Groups) + 1, Kind: "single", Items: []reviews.ManifestImage{im}})
				}
			}
			return m, "", ctx.Err()
		}
		// Dedup or standalone mode: auto-reject d.png if present with a.png, manual duplicate for remaining pair.
		aIm, hasA := byPath["a.png"]
		dIm, hasD := byPath["d.png"]
		if hasA && hasD {
			m.AutoGroups = append(m.AutoGroups, reviews.ManifestGroup{ID: "auto-d", Kind: "exact", Winner: aIm, RejectedItems: []reviews.ManifestImage{dIm}})
		}
		var manual []reviews.ManifestImage
		for _, name := range []string{"a.png", "b.png", "c.png"} {
			if im, ok := byPath[name]; ok {
				manual = append(manual, im)
			}
		}
		if len(manual) > 0 {
			kind := "single"
			if len(manual) > 1 {
				kind = "duplicate"
			}
			m.Groups = append(m.Groups, reviews.ManifestGroup{ID: "manual-group", Ordinal: 1, Kind: kind, Items: manual})
		}
		return m, "", ctx.Err()
	}

	openRuntime := func() (*businessRuntime, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		settings, err := config.Load(cfgPath, func(string) string { return "" })
		nativeOK(t, err)
		db, err := store.Open(settings.DatabasePath)
		nativeOK(t, err)
		bus := activity.NewBus(0)
		jobs := activity.NewRegistry(bus)
		proxy, err := newProxyRuntime(settings)
		nativeOK(t, err)
		vault, err := credentials.New(filepath.Join(settings.AllowedCookieRoots[0], "managed"))
		nativeOK(t, err)
		task, err := newTaskRuntime(settings, db, schedulerPool{pool: proxy.pool})
		nativeOK(t, err)
		b, err := newBusinessRuntime(ctx, &liveSettings{value: settings}, db, jobs, bus, task, proxy.pool, vault, businessOptions{ReviewRunner: runner})
		nativeOK(t, err)
		b.pipeline.checkFilters = func(_ context.Context, names []string) (map[string]reviews.Capability, error) {
			out := make(map[string]reviews.Capability, len(names))
			for _, name := range names {
				out[name] = reviews.Capability{Available: true}
			}
			return out, nil
		}
		nativeOK(t, b.start())
		return b, func() {
			nativeOK(t, b.stop())
			nativeOK(t, task.stop())
			nativeOK(t, proxy.stop())
			bus.Close()
			cancel()
			nativeOK(t, db.Close())
		}
	}

	waitStage := func(b *businessRuntime, did, stage string) map[string]any {
		var summary map[string]any
		nativeWait(t, func() bool {
			var err error
			summary, err = b.pipeline.stages.Summary(b.ctx, did, stage)
			nativeOK(t, err)
			run, _ := summary["run"].(map[string]any)
			if run == nil {
				return false
			}
			if run["status"] == "failed" {
				t.Fatalf("stage %s failed: %v", stage, summary)
			}
			return run["status"] == "succeeded"
		})
		return summary
	}

	assetIDs := func(rows []datasets.Record) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, valueString(r["asset_id"]))
		}
		return out
	}

	b, cleanup := openRuntime()
	source, err := b.gallery.ImportSource(b.ctx, images, "Shared")
	nativeOK(t, err)
	sid := valueString(source["source_id"])
	_, err = b.gallery.Scan(b.ctx, sid)
	nativeOK(t, err)

	aID := nativeAssetID(t, b, sid, "a.png")
	bID := nativeAssetID(t, b, sid, "b.png")
	cID := nativeAssetID(t, b, sid, "c.png")
	dID := nativeAssetID(t, b, sid, "d.png")

	ds1, err := b.datasets.Create(b.ctx, datasets.CreateOptions{Name: "Dataset 1", Kind: "character"})
	nativeOK(t, err)
	did1 := valueString(ds1["dataset_id"])
	_, _, err = b.datasets.AttachSource(b.ctx, did1, sid)
	nativeOK(t, err)

	ds2, err := b.datasets.Create(b.ctx, datasets.CreateOptions{Name: "Dataset 2", Kind: "style"})
	nativeOK(t, err)
	did2 := valueString(ds2["dataset_id"])
	_, _, err = b.datasets.AttachSource(b.ctx, did2, sid)
	nativeOK(t, err)
	nativeOK(t, b.datasets.WaitHashing(b.ctx))

	// 1. Dataset 1 Clean: auto-filter c.png + manual exclude b.png -> files stay on disk, zero trash ops.
	_, err = b.pipeline.stages.Run(b.ctx, did1, "clean", datasetstages.RunOptions{
		Options: map[string]any{"filter_character": true, "reference_asset_ids": []string{aID}},
	})
	nativeOK(t, err)
	cleanSum := waitStage(b, did1, "clean")
	cleanRunID := valueString(cleanSum["run"].(map[string]any)["run_id"])
	for _, reason := range []string{"monochrome", "rough"} {
		page, err := b.pipeline.stages.CleanItems(b.ctx, did1, datasetstages.PageOptions{Reason: reason, Limit: 10})
		nativeOK(t, err)
		items := page["items"].([]datasetstages.Row)
		if len(items) != 1 || items[0]["asset_id"] != bID || !reflect.DeepEqual(items[0]["reasons"], []string{"monochrome", "rough"}) {
			t.Fatalf("%s should return the same dual match once: %v", reason, page)
		}
	}
	_, err = b.pipeline.stages.Apply(b.ctx, did1, "clean", cleanRunID, []datasetstages.GroupDecision{{GroupID: "clean-b", Keep: []string{}}})
	nativeOK(t, err)

	inDedup1, err := b.datasets.StageInput(b.ctx, did1, "dedup")
	nativeOK(t, err)
	if !reflect.DeepEqual(assetIDs(inDedup1), []string{aID, dID}) {
		t.Fatalf("expected [a d] after clean, got %v", assetIDs(inDedup1))
	}
	ops, err := b.db.QueryRows(b.ctx, "SELECT * FROM gallery_file_operations")
	nativeOK(t, err)
	if len(ops) != 0 {
		t.Fatalf("expected zero trash operations after clean, got %v", ops)
	}
	if _, err := os.Stat(filepath.Join(images, ".ldos/trash")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no .ldos/trash after clean, got %v", err)
	}

	// 2. Dataset 1 Dedup: auto-reject d.png, then restore d.png, then restart & undo!
	_, err = b.pipeline.stages.Run(b.ctx, did1, "dedup", datasetstages.RunOptions{})
	nativeOK(t, err)
	dedupSum := waitStage(b, did1, "dedup")
	dedupRunID := valueString(dedupSum["run"].(map[string]any)["run_id"])

	inTag1, err := b.datasets.StageInput(b.ctx, did1, "tag")
	nativeOK(t, err)
	if !reflect.DeepEqual(assetIDs(inTag1), []string{aID}) {
		t.Fatalf("expected [a] after auto dedup, got %v", assetIDs(inTag1))
	}
	// Restore auto-rejected d.png.
	restored, err := b.pipeline.stages.Apply(b.ctx, did1, "dedup", dedupRunID, []datasetstages.GroupDecision{{GroupID: "auto-d", Keep: []string{dID}}})
	nativeOK(t, err)
	batchID := valueString(restored["batch_id"])
	inTag1, err = b.datasets.StageInput(b.ctx, did1, "tag")
	nativeOK(t, err)
	if !reflect.DeepEqual(assetIDs(inTag1), []string{aID, dID}) {
		t.Fatalf("expected [a d] after auto restore, got %v", assetIDs(inTag1))
	}

	// Simulate full service restart against the same SQLite DB.
	cleanup()
	b, cleanup = openRuntime()
	defer cleanup()

	afterRestart, err := b.pipeline.stages.Summary(b.ctx, did1, "dedup")
	nativeOK(t, err)
	if afterRestart["undo_depth"] != 1 || afterRestart["last_batch_id"] != batchID {
		t.Fatalf("expected persisted undo batch after restart, got %v", afterRestart)
	}
	u, err := b.pipeline.stages.Undo(b.ctx, did1, "dedup", batchID)
	nativeOK(t, err)
	if u["undone_groups"] != 1 {
		t.Fatalf("expected 1 undone group, got %v", u)
	}
	inTag1, err = b.datasets.StageInput(b.ctx, did1, "tag")
	nativeOK(t, err)
	if !reflect.DeepEqual(assetIDs(inTag1), []string{aID}) {
		t.Fatalf("expected [a] after restart undo, got %v", assetIDs(inTag1))
	}

	// 3. Dataset 2 shares the same gallery source and excludes only a.png independently.
	_, err = b.pipeline.stages.Run(b.ctx, did2, "clean", datasetstages.RunOptions{})
	nativeOK(t, err)
	cleanSum2 := waitStage(b, did2, "clean")
	cleanRunID2 := valueString(cleanSum2["run"].(map[string]any)["run_id"])
	_, err = b.pipeline.stages.Apply(b.ctx, did2, "clean", cleanRunID2, []datasetstages.GroupDecision{{GroupID: "clean-a.png", Keep: []string{}}})
	nativeOK(t, err)

	inDedup2, err := b.datasets.StageInput(b.ctx, did2, "dedup")
	nativeOK(t, err)
	if !reflect.DeepEqual(assetIDs(inDedup2), []string{bID, cID, dID}) {
		t.Fatalf("expected dataset 2 [b c d], got %v", assetIDs(inDedup2))
	}
	// Dataset 1 remains completely unaffected.
	inTag1After, err := b.datasets.StageInput(b.ctx, did1, "tag")
	nativeOK(t, err)
	if !reflect.DeepEqual(assetIDs(inTag1After), []string{aID}) {
		t.Fatalf("dataset 2 modified dataset 1 inputs: %v", assetIDs(inTag1After))
	}
	funnel1, err := b.datasets.Funnel(b.ctx, did1)
	nativeOK(t, err)
	stages1 := funnel1["stages"].([]datasets.Record)
	if stages1[1]["excluded"] != 2 || stages1[2]["excluded"] != 1 || stages1[4]["output"] != 1 {
		t.Fatalf("unexpected dataset 1 funnel: %v", stages1)
	}
	funnel2, err := b.datasets.Funnel(b.ctx, did2)
	nativeOK(t, err)
	stages2 := funnel2["stages"].([]datasets.Record)
	if stages2[1]["excluded"] != 1 || stages2[4]["output"] != 3 {
		t.Fatalf("unexpected dataset 2 funnel: %v", stages2)
	}

	// All files and captions remain untouched on disk and active in gallery_assets.
	for _, name := range []string{"a", "b", "c", "d"} {
		for _, ext := range []string{".png", ".txt"} {
			if _, err := os.Stat(filepath.Join(images, name+ext)); err != nil {
				t.Fatalf("expected %s%s on disk: %v", name, ext, err)
			}
		}
	}
	assets, err := b.db.QueryRows(b.ctx, "SELECT id,lifecycle_state FROM gallery_assets WHERE source_id=?", sid)
	nativeOK(t, err)
	for _, a := range assets {
		if a["lifecycle_state"] != "active" {
			t.Fatalf("expected active gallery asset, got %v", a)
		}
	}
	ops, err = b.db.QueryRows(b.ctx, "SELECT * FROM gallery_file_operations")
	nativeOK(t, err)
	if len(ops) != 0 {
		t.Fatalf("expected zero trash operations from dataset stages, got %v", ops)
	}

	// 4. Standalone gallery review still physically trashes and restores.
	standalone, err := b.reviews.CreateGallery(b.ctx, nil, []string{aID, bID, dID}, nil)
	nativeOK(t, err)
	standaloneID := valueString(standalone["review_id"])
	nativeWait(t, func() bool {
		rv, err := b.reviews.GetGallery(b.ctx, standaloneID)
		nativeOK(t, err)
		return rv["status"] == "ready"
	})
	if _, err := os.Stat(filepath.Join(images, "d.png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected standalone auto_exact d.png to be physically trashed, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(images, "d.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected standalone auto_exact d.txt to be physically trashed, got %v", err)
	}
	rv, err := b.reviews.GetGallery(b.ctx, standaloneID)
	nativeOK(t, err)
	rv, err = b.reviews.AdoptGroup(b.ctx, standaloneID, "manual-group", []string{aID}, int64(valueFloat(rv["version"])), false)
	nativeOK(t, err)
	if _, err := os.Stat(filepath.Join(images, "b.png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected standalone manual reject b.png to be trashed, got %v", err)
	}
	_, err = b.reviews.AdoptGroup(b.ctx, standaloneID, "manual-group", []string{aID, bID}, int64(valueFloat(rv["version"])), false)
	nativeOK(t, err)
	if _, err := os.Stat(filepath.Join(images, "b.png")); err != nil {
		t.Fatalf("expected standalone restore b.png on disk, got %v", err)
	}
}
