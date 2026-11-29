package crawls

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"ldos/backend/internal/datasets"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/scheduler"
)

func TestNativePagePlanKeepsSourceOrdinalsAndOnlyMissingTasks(t *testing.T) {
	s, _, _ := fixture(t)
	const target = "https://www.pixiv.net/artworks/101"
	const workID = "101"
	plan := func(candidates []map[string]any, maxTasks int, completedPage int) ([]Unit, int, error) {
		t.Helper()
		present := map[gallerycatalog.NativeImageKey]string{
			{Site: "pixiv", WorkID: workID, Page: completedPage}: "already here",
			{Site: "danbooru", WorkID: workID, Page: 4}:          "unrelated site",
		}
		skipped := 0
		units, _, err := s.planMedia(context.Background(), candidates, scheduler.DefaultPolicy(), "direct", "", maxTasks, present, &skipped)
		return units, skipped, err
	}
	t.Run("sparse images and explicit empty", func(t *testing.T) {
		rows := []map[string]any{
			{"site": "pixiv", "id": workID, "url": target, "native_image_pages": []int{1, 4}, "media_count": 5},
			{"site": "twitter", "id": "80", "url": "https://x.com/a/status/80", "native_image_pages": []int{}, "media_count": 2},
		}
		units, skipped, err := plan(rows, 1, 1)
		good(t, err)
		if len(units) != 1 || skipped != 1 || units[0].SourceID != "101:4" || !slices.Equal(units[0].ExtraArgs, []string{"--range", "4"}) {
			t.Fatalf("units=%+v skipped=%d", units, skipped)
		}
	})
	t.Run("zero budget with present page", func(t *testing.T) {
		row := map[string]any{"site": "pixiv", "id": workID, "url": target, "native_image_pages": []int{4}}
		units, skipped, err := plan([]map[string]any{row}, 0, 4)
		good(t, err)
		if len(units) != 0 || skipped != 1 {
			t.Fatalf("units=%+v skipped=%d", units, skipped)
		}
	})
	t.Run("lazy page count", func(t *testing.T) {
		row := map[string]any{"site": "pixiv", "id": workID, "url": target, "native_page_count": 2}
		units, skipped, err := plan([]map[string]any{row}, 1, 2)
		good(t, err)
		if len(units) != 1 || skipped != 1 || units[0].SourceID != "101:1" {
			t.Fatalf("units=%+v skipped=%d", units, skipped)
		}
		row["native_page_count"] = 1_000_000_000
		if _, _, err = plan([]map[string]any{row}, 1, 2); err == nil {
			t.Fatal("an unbounded count must exceed remaining capacity")
		}
	})
}

func TestNativeRepastePlansOnlyMissingEHPagesInThatDataset(t *testing.T) {
	s, db, _ := fixture(t)
	ctx := context.Background()
	s.deps.Discovery.Transport.Native = discovery.NewNativeReader("")
	serveEHFixture(s, func(*http.Request) *http.Response { return response(200, ehIndexFixture(2, 1, 2, 0)) })
	g, err := gallerycatalog.New(ctx, gallerycatalog.Dependencies{Store: db, Settings: s.deps.Settings})
	good(t, err)
	defer g.Stop()
	req := Request{Concurrency: 1, MaxTasks: 2, Sources: []Source{{Site: "exhentai", Addresses: []Address{{URL: ehGalleryFixtureURL}}}}}
	d, err := datasets.New(ctx, datasets.Dependencies{
		Store: db, Settings: s.deps.Settings,
		Crawls: datasets.CrawlCallback(func(ctx context.Context, _ json.RawMessage, _ string) (string, error) {
			batch, _, err := s.Create(ctx, req, nil)
			if err != nil {
				return "", err
			}
			id := str(batch["id"])
			link, err := db.QueryRow(ctx, "SELECT dataset_id FROM dataset_crawls WHERE batch_id=?", id)
			good(t, err)
			if link == nil {
				t.Fatal("new batch must already be linked before the planner can run")
			}
			return id, nil
		}),
	})
	good(t, err)
	defer d.Stop()
	ds, err := d.Create(ctx, datasets.CreateOptions{Name: "Repaste", Kind: "character"})
	good(t, err)
	datasetID := str(ds["dataset_id"])
	other, err := d.Create(ctx, datasets.CreateOptions{Name: "Other", Kind: "character"})
	good(t, err)

	start := func(dataset string) map[string]any {
		t.Helper()
		link, err := d.StartCrawl(ctx, dataset, nil, "")
		good(t, err)
		batch, err := s.Get(ctx, str(link["batch_id"]))
		good(t, err)
		return batch
	}
	first := start(datasetID)
	firstID := str(first["id"])
	good(t, s.RunOnce(ctx))
	rows, err := s.ListTasks(ctx, firstID, "", 10, 0)
	good(t, err)
	if len(rows) != 2 {
		t.Fatalf("first tasks: %+v", rows)
	}
	root := str(first["output_dir"])
	good(t, os.MkdirAll(root, 0700))
	file := filepath.Join(root, "exhentai", "work-42", "page-000001", "page-000001.png")
	good(t, os.MkdirAll(filepath.Dir(file), 0700))
	out, err := os.Create(file)
	good(t, err)
	good(t, png.Encode(out, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	good(t, out.Close())
	good(t, os.WriteFile(file+".json", []byte(`{"site":"exhentai","work_id":"42","page":1}`), 0600))
	markTasks(t, s, firstID, "failed")
	good(t, s.exec(ctx, "UPDATE tasks SET status='succeeded',artifact_count=1 WHERE id=?", rows[0]["id"]))
	good(t, s.RunOnce(ctx))

	src, err := g.RegisterBatchSource(ctx, firstID, root, "Partial", false)
	good(t, err)
	_, err = g.Scan(ctx, str(src["source_id"]))
	good(t, err)
	good(t, d.OnBatchFinished(ctx, firstID))
	link, err := d.ListCrawls(ctx, datasetID)
	good(t, err)
	if len(link) != 1 || link[0]["state"] != "attached" || link[0]["batch_status"] != "completed_with_errors" {
		t.Fatalf("partial link: %+v", link)
	}

	repaste := func(dataset string, want []string) {
		t.Helper()
		batch := start(dataset)
		id := str(batch["id"])
		if id == firstID {
			t.Fatal("repaste did not create a new batch")
		}
		good(t, s.RunOnce(ctx))
		rows, e := s.ListTasks(ctx, id, "", 10, 0)
		good(t, e)
		urls := make([]string, 0, len(rows))
		for _, row := range rows {
			urls = append(urls, str(row["url"]))
		}
		if !reflect.DeepEqual(urls, want) {
			t.Fatalf("new batch %s tasks=%v want=%v", id, urls, want)
		}
	}
	both := []string{str(rows[0]["url"]), str(rows[1]["url"])}
	repaste(datasetID, both[1:])
	repaste(str(other["dataset_id"]), both)
	// A stale active gallery row and its sidecar cannot hide a deleted file.
	good(t, os.Remove(file))
	repaste(datasetID, both)
}
