package captions

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"

	"ldos/backend/internal/datasets"
)

func TestDatasetDeleteCutsOffSyncToGallery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		f := newFixture(t)
		ds, err := datasets.New(ctx, datasets.Dependencies{Store: f.db})
		must(t, err)
		t.Cleanup(func() { _ = ds.Stop() })
		f.put("a", ptr("original"))
		f.put("b", ptr("original"))
		f.put("c", ptr("independent"))
		f.exec("INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES('other','Other','character',1,1)")
		stageInput := f.s.deps.StageInput
		f.s.deps.StageInput = func(ctx context.Context, id, stage string) ([]Row, error) {
			if id == "other" {
				return []Row{{"asset_id": "c"}}, nil
			}
			return stageInput(ctx, id, stage)
		}
		ops := []Op{{Op: "add", Tags: []string{"new"}}}
		_, err = f.ops([]string{"a", "b"}, ops, false)
		must(t, err)
		// Raw disk is still untouched before explicit SyncToGallery.
		if f.value("a") != "original" || f.value("b") != "original" {
			t.Fatalf("overlay mutated disk: a=%q b=%q", f.value("a"), f.value("b"))
		}
		started, resume := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(resume) })
		defer release()
		f.s.deps.WriteAnnotation = func(ctx context.Context, id string, text *string, opts AnnotationWrite) (Annotation, error) {
			if id == "a" {
				close(started)
				<-resume
			}
			return f.write(ctx, id, text, opts)
		}
		preview, err := f.s.SyncToGallery(ctx, "d", SyncToGalleryOptions{AssetIDs: []string{"a", "b"}, DryRun: true})
		must(t, err)
		finished := make(chan error, 1)
		go func() {
			_, err := f.s.SyncToGallery(ctx, "d", SyncToGalleryOptions{AssetIDs: []string{"a", "b"}, PreviewToken: Text(preview["preview_token"])})
			finished <- err
		}()
		<-started
		deleted := make(chan error, 1)
		go func() { deleted <- ds.Delete(ctx, "d") }()
		synctest.Wait()
		select {
		case err := <-deleted:
			t.Fatalf("delete returned during in-flight SyncToGallery item: %v", err)
		default:
		}
		other := make(chan error, 1)
		go func() {
			_, err := f.s.RunOps(ctx, "other", OpsOptions{AssetIDs: []string{"c"}, Ops: ops})
			other <- err
		}()
		synctest.Wait()
		select {
		case err := <-other:
			must(t, err)
		default:
			t.Fatal("unrelated dataset write blocked by the in-flight SyncToGallery")
		}
		release()
		must(t, <-deleted)
		code(t, <-finished, "dataset_not_found")
		if a, b := f.value("a"), f.value("b"); a != "original, new" || b != "original" {
			t.Fatalf("sidecars a=%q, b=%q; want %q, %q", a, b, "original, new", "original")
		}
		if f.value("c") != "independent" {
			t.Fatalf("unrelated dataset overlay mutated raw disk c=%q", f.value("c"))
		}
		history, err := f.s.History(ctx, "other", 10)
		must(t, err)
		if len(history) != 1 || Number(history[0]["changed_count"]) != 1 || history[0]["can_undo"] != true {
			t.Fatalf("unrelated completed history: %v", history)
		}
		removed, err := f.s.history(ctx, captionOwner{id: "d"}, 10)
		must(t, err)
		if len(removed) != 0 {
			t.Fatalf("deleted dataset retained history: %v", removed)
		}
		ovRows, err := f.db.QueryRows(ctx, "SELECT * FROM dataset_captions WHERE dataset_id='d'")
		must(t, err)
		if len(ovRows) != 0 {
			t.Fatalf("deleted dataset retained dataset_captions: %v", ovRows)
		}
	})
}

func TestDatasetDeleteBeforeCaptionFinalUpdate(t *testing.T) {
	for _, mode := range []string{"write", "undo"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			f := newFixture(t)
			ds, err := datasets.New(ctx, datasets.Dependencies{Store: f.db})
			must(t, err)
			t.Cleanup(func() { _ = ds.Stop() })
			f.put("a", ptr("original"))
			f.put("b", ptr("original"))
			ops := []Op{{Op: "add", Tags: []string{"new"}}}
			run := func() (Row, error) { return f.ops([]string{"a", "b"}, ops, false) }
			if mode == "undo" {
				r, err := run()
				must(t, err)
				batch := Text(r["batch_id"])
				run = func() (Row, error) { return f.s.Undo(ctx, batch) }
				// Delete dataset right before overlay undo acquires deletion lock.
				must(t, ds.Delete(ctx, "d"))
				f.s.deps.Publish = func(kind string, data Row) { t.Errorf("unexpected %s: %v", kind, data) }
				r, err = run()
				code(t, err, "caption_batch_not_found")
				if r != nil {
					t.Fatalf("deleted dataset undo returned a result: %v", r)
				}
				return
			}
			// Delete dataset while RunOps is reading base annotations, before overlay transaction executes.
			f.s.deps.ReadAnnotations = func(ctx context.Context, ids []string, track string) (map[string]Annotation, error) {
				rows, err := f.read(ctx, ids, track)
				if err != nil {
					return nil, err
				}
				return rows, ds.Delete(ctx, "d")
			}
			f.s.deps.Publish = func(kind string, data Row) { t.Errorf("unexpected %s: %v", kind, data) }
			r, err := run()
			code(t, err, "dataset_not_found")
			if r != nil {
				t.Fatalf("deleted dataset write returned a result: %v", r)
			}
			if a, b := f.value("a"), f.value("b"); a != "original" || b != "original" {
				t.Fatalf("sidecars mutated a=%q, b=%q", a, b)
			}
		})
	}
}
