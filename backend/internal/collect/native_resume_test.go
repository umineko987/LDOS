package collect

import (
	"context"
	"encoding/json"
	"testing"

	"ldos/backend/internal/crawls"
	"ldos/backend/internal/discovery"
)

func TestNativeSubmitKeepsPixivWorkWithLegacyOrPlannedDanbooruSourceKey(t *testing.T) {
	ctx := context.Background()
	db := openCollectTestStore(t)
	const work = "https://www.pixiv.net/artworks/800"
	execSQL(t, db, `INSERT INTO datasets(id,name,kind,created_at,updated_at) VALUES('ds','Repaste','character',1,1)`)
	execSQL(t, db, `INSERT INTO crawl_batches(id,status,output_dir,max_tasks,concurrency,created_at,updated_at) VALUES('old','completed_with_errors','/tmp/partial',10,1,1,1)`)
	execSQL(t, db, `INSERT INTO gallery_sources(id,kind,batch_id,display_name,root_path,canonical_root_key,availability,created_at,updated_at) VALUES('source','crawl','old','partial','/tmp/partial','/tmp/partial','available',1,1)`)
	execSQL(t, db, `INSERT INTO dataset_roots(id,dataset_id,source_id,directory_id,relative_path,origin,created_at) VALUES('root','ds','source','directory','','crawl',1)`)
	execSQL(t, db, `INSERT INTO dataset_crawls(dataset_id,batch_id,state,root_id,created_at,updated_at) VALUES('ds','old','attached','root',1,1)`)
	execSQL(t, db, `INSERT INTO crawl_addresses(id,batch_id,site,source_order,address_order,url,status,proxy_mode,max_attempts,created_at,updated_at) VALUES('address','old','danbooru',0,0,'https://danbooru.donmai.us/posts/101','succeeded','direct',1,1,1)`)
	execSQL(t, db, `INSERT INTO tasks(id,site,url,output_dir,proxy_mode,max_attempts,next_run_at,status,artifact_count,created_at,updated_at) VALUES('task','danbooru','https://danbooru.donmai.us/posts/101','/tmp/partial','direct',1,0,'succeeded',1,1,1)`)
	execSQL(t, db, `INSERT INTO crawl_address_tasks(address_id,task_id,sequence_no,created_at) VALUES('address','task',1,1)`)
	execSQL(t, db, `INSERT INTO crawl_task_source_keys(task_id,source_key,source_url,created_at) VALUES('task','pixiv:800',?,1)`, work)

	calls := 0
	svc := New(Dependencies{
		Store: db, Transport: &discovery.Transport{Native: discovery.NewNativeReader("")},
		RequireDataset: func(context.Context, string) error { return nil },
		MemberRows:     func(context.Context, string) ([]map[string]any, error) { return nil, nil },
		DanbooruReq:    func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
		DanbooruBrowse: func(context.Context, discovery.Request, discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
			return &discovery.DanbooruBrowsePage{Items: []discovery.DanbooruPost{{ID: "102", URL: "https://danbooru.donmai.us/posts/102", SourceURL: work, FileExt: "png", Downloadable: true}}}, nil
		},
		StartCrawl: func(_ context.Context, _ string, raw json.RawMessage, _ string) (string, error) {
			calls++
			batch, err := crawls.DecodeRequest(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(batch.Sources) != 2 || batch.Sources[1].Site != "pixiv" || len(batch.Sources[1].Addresses) != 1 || batch.Sources[1].Addresses[0].URL != work {
				t.Fatalf("work was suppressed before checking its pages: %+v", batch.Sources)
			}
			id := []string{"new", "repaste"}[calls-1]
			execSQL(t, db, `INSERT INTO crawl_batches(id,status,output_dir,max_tasks,concurrency,created_at,updated_at) VALUES(?,'queued','/tmp/next',10,1,1,1)`, id)
			return id, nil
		},
	})
	req := SubmitRequest{Sources: []SubmitSource{
		{Source: SourceSpec{Site: "danbooru", Kind: "single_work"}, Range: SubmitRange{Mode: "explicit", Items: []SubmitItem{{ID: "102"}}}},
		{Source: SourceSpec{Site: "pixiv", Kind: "single_work", URL: work, WorkID: "800"}, Range: SubmitRange{Mode: "explicit"}},
	}}
	for _, key := range []string{"new", "new", "repaste"} {
		res, err := svc.Submit(ctx, "ds", req, key)
		if err != nil || res.BatchID == nil || *res.BatchID != key || res.QueuedCount != 2 {
			t.Fatalf("key=%s res=%+v err=%v", key, res, err)
		}
	}
	if calls != 2 {
		t.Fatalf("expected first submission and new repaste to create different batches, got %d calls", calls)
	}
}
