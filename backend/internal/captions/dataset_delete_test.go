package captions

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"ldos/backend/internal/datasets"
)

func TestDatasetDeleteCutsOffCaptionWrites(t *testing.T) {
	for _, mode := range []string{"write", "undo"} {
		t.Run(mode, func(t *testing.T) {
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
				run := func() (Row, error) { return f.ops([]string{"a", "b"}, ops, false) }
				wantA, wantB := "original, new", "original"
				journalState := "i.write_state='written'"
				if mode == "undo" {
					r, err := run()
					must(t, err)
					batch := Text(r["batch_id"])
					run = func() (Row, error) { return f.s.Undo(ctx, batch) }
					wantA, wantB = wantB, wantA
					journalState = "i.undo_state='restored'"
				}
				// The delete must commit after the single in-flight item's journal update.
				f.exec(`CREATE TRIGGER check_caption_before_dataset_delete BEFORE DELETE ON datasets
					WHEN OLD.id='d' AND NOT EXISTS (
						SELECT 1 FROM caption_batch_items i JOIN caption_batches b ON b.id=i.batch_id
						WHERE b.dataset_id=OLD.id AND i.asset_id='a' AND ` + journalState + `
					) BEGIN SELECT RAISE(ABORT,'caption item not journaled'); END`)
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
				finished := make(chan error, 1)
				go func() { _, err := run(); finished <- err }()
				<-started
				deleted := make(chan error, 1)
				go func() { deleted <- ds.Delete(ctx, "d") }()
				synctest.Wait()
				select {
				case err := <-deleted:
					t.Fatalf("delete returned during the in-flight write: %v", err)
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
					t.Fatal("unrelated dataset write blocked by the in-flight write")
				}
				release()
				must(t, <-deleted)
				code(t, <-finished, "caption_batch_not_found")
				if a, b, c := f.value("a"), f.value("b"), f.value("c"); a != wantA || b != wantB || c != "independent, new" {
					t.Fatalf("sidecars a=%q, b=%q, c=%q; want %q, %q, %q", a, b, c, wantA, wantB, "independent, new")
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
			})
		})
	}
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
			wantA, wantB := "original, new", "original"
			if mode == "undo" {
				r, err := run()
				must(t, err)
				batch := Text(r["batch_id"])
				run = func() (Row, error) { return f.s.Undo(ctx, batch) }
				// Both sidecars now conflict with Undo; only final bookkeeping remains.
				wantA, wantB = "external a", "external b"
				f.put("a", &wantA)
				f.put("b", &wantB)
			} else {
				// Leave b planned, so settle reads it after the successful write of a.
				f.writeErrors["b"] = errors.New("unavailable for write")
			}
			f.s.deps.ReadAnnotations = func(ctx context.Context, ids []string) (map[string]Annotation, error) {
				rows, err := f.read(ctx, ids)
				if err != nil {
					return nil, err
				}
				if mode == "write" {
					if len(ids) != 1 || ids[0] != "b" {
						return rows, nil
					}
					a := rows["b"]
					a.Error = "unavailable for recovery"
					rows["b"] = a
				}
				return rows, ds.Delete(ctx, "d")
			}
			f.s.deps.Publish = func(kind string, data Row) { t.Errorf("unexpected %s: %v", kind, data) }
			r, err := run()
			code(t, err, "caption_batch_not_found")
			if r != nil {
				t.Fatalf("lost journal returned a result: %v", r)
			}
			if a, b := f.value("a"), f.value("b"); a != wantA || b != wantB {
				t.Fatalf("sidecars a=%q, b=%q; want %q, %q", a, b, wantA, wantB)
			}
		})
	}
}
