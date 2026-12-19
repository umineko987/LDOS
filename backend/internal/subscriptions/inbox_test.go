package subscriptions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/crawls"
	"ldos/backend/internal/gallerycatalog"
)

func (e *testEnv) inboxExec(query string, args ...any) {
	e.t.Helper()
	if err := e.db.WriteTransaction(e.t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) inboxBatch(id, key, status string) {
	e.t.Helper()
	e.inboxExec(`INSERT INTO crawl_batches(id,idempotency_key,status,output_dir,concurrency,max_tasks,created_at,updated_at,finished_at)
		VALUES(?,NULLIF(?,''),?,'/tmp/out',4,100,90,100,CASE WHEN ?='running' THEN NULL ELSE 100 END)`, id, key, status, status)
}

func (e *testEnv) seedInbox(s *Service, query string, items ...discoveredItem) []string {
	e.t.Helper()
	ctx := e.t.Context()
	spec := collect.SourceSpec{Site: "danbooru", Kind: "search", Query: query}
	switch items[0].Site {
	case "exhentai":
		spec = collect.SourceSpec{Site: "exhentai", Kind: "eh_search", URL: "https://e-hentai.org/?f_search=" + query}
	case "twitter":
		spec = collect.SourceSpec{Site: "twitter", Kind: "timeline", URL: "https://x.com/artist/media"}
	}
	created, err := s.Create(ctx, e.datasetID, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{{Source: spec, InitBaseline: "defer"}}})
	if err != nil {
		e.t.Fatal(err)
	}
	sub := created.Created[0]
	for i := range items {
		items[i].DatasetID = e.datasetID
		items[i].SubscriptionID = sub.ID
		items[i].Downloadable = true
		items[i].DiscoveredAt = float64(len(items) - i)
	}
	if n, err := s.insertCheckedItems(ctx, sub, items); err != nil || n != len(items) {
		e.t.Fatalf("seeded %d: %v", n, err)
	}
	rows, err := e.db.QueryRows(ctx, `SELECT id FROM dataset_subscription_items WHERE subscription_id=? ORDER BY discovered_at DESC`, sub.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, rowStr(r, "id"))
	}
	return ids
}

func inboxGallery(id int) discoveredItem {
	return discoveredItem{Site: "exhentai", WorkID: fmt.Sprint(id), MediaCount: 10, CanonicalURL: fmt.Sprintf("https://e-hentai.org/g/%d/abcdef0123/", id)}
}

func (e *testEnv) assertInbox(s *Service, status string, count int) []InboxItem {
	e.t.Helper()
	inbox, err := s.ListInbox(e.t.Context(), e.datasetID, InboxQuery{Status: status})
	if err != nil || inbox.Total != count {
		e.t.Fatalf("expected %d %s items, got %d: %v", count, status, inbox.Total, err)
	}
	return inbox.Items
}

func TestInboxReserveBeforeSubmitAndIgnorePropagation(t *testing.T) {
	e := newTestEnv(t)
	ctx := t.Context()
	var s *Service
	var duplicate []string
	batch := "batch"
	e.inboxBatch(batch, "", "running")
	s = e.newService(Dependencies{SubmitCollect: func(ctx context.Context, _ string, _ collect.SubmitRequest, _ string) (*collect.SubmitResponse, error) {
		_, err := s.DecideInbox(ctx, e.datasetID, InboxDecisionRequest{Action: "ignore", ItemIDs: duplicate})
		var conflict *Error
		if !errors.As(err, &conflict) || conflict.Status != 409 {
			t.Fatalf("ignore during submit should conflict: %v", err)
		}
		return &collect.SubmitResponse{BatchID: &batch}, nil
	}})
	ids := e.seedInbox(s, "first", inboxGallery(1))
	duplicate = e.seedInbox(s, "second", inboxGallery(1))
	ignored, err := s.DecideInbox(ctx, e.datasetID, InboxDecisionRequest{ItemIDs: ids, Action: "ignore"})
	if err != nil || ignored.ChangedCount != 2 {
		t.Fatalf("ignore did not propagate: %+v %v", ignored, err)
	}
	restored, err := s.DecideInbox(ctx, e.datasetID, InboxDecisionRequest{ItemIDs: ignored.ItemIDs, Action: "restore"})
	if err != nil || restored.ChangedCount != 2 {
		t.Fatalf("restore: %+v %v", restored, err)
	}
	resp, err := s.CollectInbox(ctx, e.datasetID, CollectInboxRequest{ItemIDs: ids}, "one")
	if err != nil || resp.QueuedCount != 1 || len(resp.ItemIDs) != 2 {
		t.Fatalf("collect: %+v %v", resp, err)
	}
	for _, item := range e.assertInbox(s, "queued", 2) {
		if item.CrawlBatchID == nil || *item.CrawlBatchID != batch {
			t.Fatal("missing batch association")
		}
	}
}

func TestInboxAtomicReceiptAndInterruptedRecovery(t *testing.T) {
	for _, mode := range []string{"retry", "restart", "new-key", "downstream-interrupted", "downstream-retry"} {
		t.Run(mode, func(t *testing.T) {
			e := newTestEnv(t)
			ctx := t.Context()
			calls := 0
			collector := collect.New(collect.Dependencies{
				Store: e.db, RequireDataset: func(context.Context, string) error { return nil },
				StartCrawl: func(_ context.Context, _ string, _ json.RawMessage, key string) (string, error) {
					calls++
					e.inboxBatch("batch", key, "running")
					return "batch", nil
				},
			})
			s := e.newService(Dependencies{Collect: collector})
			req := CollectInboxRequest{ItemIDs: e.seedInbox(s, "inbox", inboxGallery(5))}
			prefix := "sub_inbox:"
			if strings.HasPrefix(mode, "downstream-") {
				prefix = "collect_inbox:"
			}
			e.inboxExec(`CREATE TRIGGER fail_receipt BEFORE UPDATE OF result_json ON danbooru_collect_requests
				WHEN NEW.request_key='` + prefix + `one' BEGIN SELECT RAISE(ABORT,'receipt fault'); END`)
			if _, err := s.CollectInbox(ctx, e.datasetID, req, "one"); err == nil || !strings.Contains(err.Error(), "receipt fault") {
				t.Fatalf("expected receipt failure: %v", err)
			}
			e.assertInbox(s, "pending", 1)
			e.inboxExec("DROP TRIGGER fail_receipt")
			switch mode {
			case "restart", "downstream-interrupted":
				s = e.newService(Dependencies{Collect: collector})
				if err := s.Start(); err != nil {
					t.Fatal(err)
				}
				e.assertInbox(s, "queued", 1)
			case "new-key":
				if _, err := s.CollectInbox(ctx, e.datasetID, req, "two"); err != nil {
					t.Fatal(err)
				}
				e.assertInbox(s, "queued", 1)
			}
			result, err := s.CollectInbox(ctx, e.datasetID, req, "one")
			if err != nil || result.BatchID == nil || *result.BatchID != "batch" || result.QueuedCount != 1 || !slices.Equal(req.ItemIDs, result.ItemIDs) {
				t.Fatalf("lost receipt: %+v %v", result, err)
			}
			replay, err := s.CollectInbox(ctx, e.datasetID, req, "one")
			if err != nil || !reflect.DeepEqual(result, replay) || calls != 1 {
				t.Fatalf("replayed %+v, calls=%d: %v", replay, calls, err)
			}
		})
	}
}

func TestInboxAccepts500GalleriesInOneBatchAndFullKey(t *testing.T) {
	e := newTestEnv(t)
	ctx := t.Context()
	calls := 0
	collector := collect.New(collect.Dependencies{
		Store: e.db, RequireDataset: func(context.Context, string) error { return nil },
		StartCrawl: func(_ context.Context, _ string, raw json.RawMessage, key string) (string, error) {
			calls++
			body, err := crawls.DecodeRequest(raw)
			if err != nil || len(body.Sources) != 1 || len(body.Sources[0].Addresses) != MaxCollectInboxItems {
				t.Fatalf("unexpected compiled request: %v", err)
			}
			e.inboxBatch("batch", key, "running")
			return "batch", nil
		},
	})
	if _, err := collector.Submit(ctx, e.datasetID, collect.SubmitRequest{Sources: make([]collect.SubmitSource, 51)}, "public"); err == nil {
		t.Fatal("public source limit changed")
	}
	s := e.newService(Dependencies{Collect: collector})
	items := make([]discoveredItem, MaxCollectInboxItems)
	for i := range items {
		items[i] = inboxGallery(i + 1)
	}
	req := CollectInboxRequest{ItemIDs: e.seedInbox(s, "inbox", items...)}
	key := strings.Repeat("k", 200)
	if _, err := s.CollectInbox(ctx, e.datasetID, req, key+"k"); err == nil {
		t.Fatal("201-character key accepted")
	}
	result, err := s.CollectInbox(ctx, e.datasetID, req, key)
	if err != nil || result.QueuedCount != MaxCollectInboxItems || calls != 1 {
		t.Fatalf("queued=%d calls=%d: %v", result.QueuedCount, calls, err)
	}
}

func TestInboxMixedSubmissionFailureBoundaries(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		t.Run(fmt.Sprintf("invalid=%t", invalid), func(t *testing.T) {
			e := newTestEnv(t)
			ctx := t.Context()
			attached := 0
			collector := collect.New(collect.Dependencies{
				Store: e.db, RequireDataset: func(context.Context, string) error { return nil },
				StartCrawl: func(_ context.Context, _ string, _ json.RawMessage, key string) (string, error) {
					e.inboxBatch("batch", key, "running")
					return "batch", nil
				},
			})
			s := e.newService(Dependencies{
				Collect: collector,
				DanbooruLocal: func(context.Context, string, []string) (map[string]string, map[string]bool, error) {
					return map[string]string{"42": "library"}, nil, nil
				},
				AttachAssets: func(context.Context, string, []string) (int, error) {
					attached++
					return 0, errors.New("library offline")
				},
			})
			gallery := inboxGallery(1)
			if invalid {
				gallery.CanonicalURL = "https://e-hentai.org/"
			}
			library := e.seedInbox(s, "dan", discoveredItem{Site: "danbooru", WorkID: "42", MediaCount: 1})
			ids := append(e.seedInbox(s, "eh", gallery), library...)
			if _, err := s.CollectInbox(ctx, e.datasetID, CollectInboxRequest{ItemIDs: ids}, "one"); err == nil {
				t.Fatal("expected submission failure")
			}
			if invalid {
				if attached != 0 {
					t.Fatal("attached before validation")
				}
				e.assertInbox(s, "pending", 2)
			} else {
				if attached != 1 || e.assertInbox(s, "queued", 1)[0].Site != "exhentai" {
					t.Fatal("lost previously queued gallery")
				}
				e.assertInbox(s, "pending", 1)
			}
			if changed, err := s.DecideInbox(ctx, e.datasetID, InboxDecisionRequest{ItemIDs: library, Action: "ignore"}); err != nil || changed.ChangedCount != 1 {
				t.Fatalf("stale claim after failure: %+v %v", changed, err)
			}
		})
	}
}

func TestInboxSettlementWaitsForActualScan(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		nested       bool
	}{
		{"direct", "succeeded", false},
		{"nested", "completed_with_errors", true},
		{"cancelled", "cancelled", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t)
			ctx := t.Context()
			ready := false
			batch := "batch"
			var s *Service
			s = e.newService(Dependencies{
				SubmitCollect: func(context.Context, string, collect.SubmitRequest, string) (*collect.SubmitResponse, error) {
					e.inboxBatch(batch, "", tc.status)
					var owner any = batch
					if tc.nested {
						owner = nil
					}
					e.inboxExec(`INSERT INTO gallery_sources(id,kind,batch_id,display_name,root_path,canonical_root_key,last_scanned_at,created_at,updated_at)
						VALUES('src','directory',?,'src','/tmp','/tmp',99.95,90,100)`, owner)
					e.inboxExec(`INSERT INTO dataset_roots(id,dataset_id,source_id,directory_id,relative_path,origin,created_at)
						VALUES('root',?,'src','dir','out','crawl',100)`, e.datasetID)
					e.inboxExec(`INSERT INTO dataset_crawls(dataset_id,batch_id,state,root_id,created_at,updated_at)
						VALUES(?,?,'attached','root',90,100)`, e.datasetID, batch)
					return &collect.SubmitResponse{BatchID: &batch}, nil
				},
				NativeImageAssets: func(context.Context, string, string, []string) (map[gallerycatalog.NativeImageKey]string, error) {
					assets := map[gallerycatalog.NativeImageKey]string{}
					if ready {
						for page := 1; page <= 10; page++ {
							assets[gallerycatalog.NativeImageKey{Site: "exhentai", WorkID: "1", Page: page}] = fmt.Sprint(page)
						}
						assets[gallerycatalog.NativeImageKey{Site: "exhentai", WorkID: "2", Page: 1}] = "partial"
					}
					return assets, nil
				},
			})
			ids := e.seedInbox(s, "eh", inboxGallery(1), inboxGallery(2))
			if _, err := s.CollectInbox(ctx, e.datasetID, CollectInboxRequest{ItemIDs: ids}, "one"); err != nil {
				t.Fatal(err)
			}
			if err := s.OnBatchSettled(ctx, batch); err != nil {
				t.Fatal(err)
			}
			e.assertInbox(s, "queued", 2)
			ready = true
			e.inboxExec("UPDATE gallery_sources SET last_scanned_at=100 WHERE id='src'")
			if err := s.OnScanCommitted(ctx, "src"); err != nil {
				t.Fatal(err)
			}
			complete := e.assertInbox(s, "collected", 1)[0]
			partial := e.assertInbox(s, "pending", 1)[0]
			if complete.WorkID != "1" || complete.LocalState != "in_dataset" || partial.WorkID != "2" || partial.LocalState != "none" || partial.CrawlBatchID != nil {
				t.Fatalf("incorrect settlement: %+v %+v", complete, partial)
			}
		})
	}
}

func TestInboxCallbackBeforeAssociationAndPageIdentity(t *testing.T) {
	e := newTestEnv(t)
	ctx := t.Context()
	batch := "fast-batch"
	ready := false
	var s *Service
	s = e.newService(Dependencies{
		SubmitCollect: func(ctx context.Context, _ string, _ collect.SubmitRequest, _ string) (*collect.SubmitResponse, error) {
			e.inboxBatch(batch, "", "succeeded")
			ready = true
			if err := s.OnBatchSettled(ctx, batch); err != nil {
				t.Fatal(err)
			}
			return &collect.SubmitResponse{BatchID: &batch}, nil
		},
		DatasetSourceKeys: func(context.Context, string) (map[string]bool, error) {
			return map[string]bool{"twitter:1": true, "twitter:2": true}, nil
		},
		NativeImageAssets: func(context.Context, string, string, []string) (map[gallerycatalog.NativeImageKey]string, error) {
			assets := map[gallerycatalog.NativeImageKey]string{}
			if ready {
				for _, id := range []string{"1", "2"} {
					for _, page := range []int{1, 3} {
						assets[gallerycatalog.NativeImageKey{Site: "twitter", WorkID: id, Page: page}] = id + fmt.Sprint(page)
					}
				}
			}
			return assets, nil
		},
	})
	ids := e.seedInbox(s, "twitter",
		discoveredItem{Site: "twitter", WorkID: "1", MediaCount: 3, ImagePages: []int{1, 3}},
		discoveredItem{Site: "twitter", WorkID: "2", MediaCount: 2},
	)
	if _, err := s.CollectInbox(ctx, e.datasetID, CollectInboxRequest{ItemIDs: ids}, "one"); err != nil {
		t.Fatal(err)
	}
	if e.assertInbox(s, "collected", 1)[0].WorkID != "1" || e.assertInbox(s, "pending", 1)[0].WorkID != "2" {
		t.Fatal("used page count or legacy work key rather than original page identity")
	}
}

func TestInboxMixedSubmitVerifiesWhichWorksWereReused(t *testing.T) {
	e := newTestEnv(t)
	var submitted bool
	s := e.newService(Dependencies{
		DanbooruLocal: func(context.Context, string, []string) (map[string]string, map[string]bool, error) {
			if submitted {
				return map[string]string{"42": "asset"}, map[string]bool{"asset": true}, nil
			}
			return nil, nil, nil
		},
		SubmitCollect: func(context.Context, string, collect.SubmitRequest, string) (*collect.SubmitResponse, error) {
			submitted = true
			batch := "batch"
			e.inboxBatch(batch, "", "running")
			return &collect.SubmitResponse{ReusedCount: 1, BatchID: &batch}, nil
		},
	})
	ids := e.seedInbox(s, "dan", discoveredItem{Site: "danbooru", WorkID: "42", MediaCount: 1})
	ids = append(ids, e.seedInbox(s, "eh", inboxGallery(1))...)
	result, err := s.CollectInbox(t.Context(), e.datasetID, CollectInboxRequest{ItemIDs: ids}, "one")
	if err != nil || result.ReusedCount != 1 || result.QueuedCount != 1 || len(result.ItemIDs) != 2 {
		t.Fatalf("mixed result: %+v %v", result, err)
	}
	if e.assertInbox(s, "collected", 1)[0].WorkID != "42" || e.assertInbox(s, "queued", 1)[0].WorkID != "1" {
		t.Fatal("mixed result assigned to the wrong work")
	}
}

func TestInboxReuseCountsAreNotProofOfCompletion(t *testing.T) {
	e := newTestEnv(t)
	s := e.newService(Dependencies{
		DanbooruLocal: func(context.Context, string, []string) (map[string]string, map[string]bool, error) {
			return map[string]string{"42": "library"}, nil, nil
		},
		AttachAssets: func(context.Context, string, []string) (int, error) { return 1, nil },
		SubmitCollect: func(context.Context, string, collect.SubmitRequest, string) (*collect.SubmitResponse, error) {
			return &collect.SubmitResponse{ReusedCount: 1}, nil
		},
	})
	ids := e.seedInbox(s, "dan", discoveredItem{Site: "danbooru", WorkID: "42", MediaCount: 1})
	ids = append(ids, e.seedInbox(s, "eh", inboxGallery(1))...)
	result, err := s.CollectInbox(t.Context(), e.datasetID, CollectInboxRequest{ItemIDs: ids}, "one")
	if err != nil || result.ReusedCount != 0 || result.SkippedCount != 2 || len(result.ItemIDs) != 0 {
		t.Fatalf("unverified reuse: %+v %v", result, err)
	}
	e.assertInbox(s, "pending", 2)
}

func TestInboxReuseOnlyMissingRequiredLibraryPages(t *testing.T) {
	it := InboxItem{MediaCount: 4, imagePages: []int{1, 3}}
	present := map[int]string{1: "one"}
	lib := map[int]string{1: "duplicate", 2: "other", 4: "video"}
	if _, ok := resolveLibraryPages(it, present, lib); ok {
		t.Fatal("missing required page was accepted")
	}
	lib[3] = "three"
	if res, ok := resolveLibraryPages(it, present, lib); !ok || !slices.Equal(res.libraryAssets, []string{"three"}) {
		t.Fatalf("incorrect pin set: %+v", res)
	}
	it.imagePages = []int{}
	if _, ok := resolveLibraryPages(it, present, lib); ok {
		t.Fatal("work with no collectible pages was reused")
	}
}
