package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ldos/backend/internal/datasets"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/network"
	"ldos/backend/internal/workbench"
)

type workbenchFixture struct{ site, target, preview string }

type workbenchFixtureValidator struct{ network.URLValidator }

func (v workbenchFixtureValidator) ValidateDirect(_ context.Context, target string) ([]string, error) {
	_, err := v.ValidateStatic(target)
	return []string{"192.0.2.1"}, err
}

func TestNativeWorkbenchBrowseAndCollect(t *testing.T) {
	for _, tc := range []struct{ site, source, target, preview, selected string }{
		{
			"pixiv", "https://pixiv.net/search.php?word=猫+C%2B%2B&token=unused",
			"https://www.pixiv.net/search.php?order=date_d&s_mode=s_tag&word=%E7%8C%AB+C%2B%2B",
			"https://i.pximg.net/img-master/img/2025/01/01/00/00/00/101_p0_master1200.jpg",
			"https://www.pixiv.net/artworks/101",
		},
		{
			"twitter", "https://twitter.com/search?q=%23猫&f=user",
			"https://x.com/search?q=%23%E7%8C%AB+filter%3Amedia",
			"https://pbs.twimg.com/media/Photo?format=jpg&name=small",
			"https://x.com/fixture/status/101",
		},
	} {
		t.Run(tc.site, func(t *testing.T) {
			testNativeWorkbenchBrowseAndCollect(t, workbenchFixture{tc.site, tc.target, tc.preview}, tc.source, tc.selected)
		})
	}
}

func testNativeWorkbenchBrowseAndCollect(t *testing.T, capture workbenchFixture, source, selected string) {
	t.Helper()
	b, _ := nativeBusinessFixture(t, false)
	// Leave the real crawl creation and dataset registration wired, without executing queued work.
	nativeOK(t, b.crawls.Stop())
	b.discovery.Transport.Native.Walk = func(_ context.Context, _ *nativesites.Client, in nativesites.Input, emit func(nativesites.Item) error) error {
		if in.Site != capture.site || in.URL != capture.target || in.Limit != 3 || in.Keyword != "" {
			t.Fatalf("unexpected native timeline: %+v", in)
		}
		for _, id := range []string{"101", "102", "103"} {
			work := strings.TrimSuffix(selected, "101") + id
			count := 1
			if id == "101" {
				count = 2
			}
			if err := emit(nativesites.Item{ID: id, URL: work, Kind: "work", Title: "Selected", Author: "Fixture", PreviewURL: capture.preview, MediaCount: count}); err != nil {
				return err
			}
		}
		return nil
	}
	b.discovery.Transport.Validator = workbenchFixtureValidator{}
	dataset, err := b.datasets.Create(b.ctx, datasets.CreateOptions{Name: "Workbench", Kind: "character"})
	nativeOK(t, err)
	datasetID := valueString(dataset["dataset_id"])
	mux := http.NewServeMux()
	b.register(mux)
	post := func(action, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/datasets/"+datasetID+"/workbench/"+action, strings.NewReader(body))
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	browse := post("browse", `{"site":"`+capture.site+`","url":"`+source+`","limit":2}`, "")
	var result workbench.BrowseResult
	if err := json.Unmarshal(browse.Body.Bytes(), &result); browse.Code != 200 || err != nil || !result.HasMore || len(result.Items) != 2 || result.Items[0].ID != "101" || result.Items[1].ID != "102" || result.Items[0].MediaCount != 2 || !strings.HasPrefix(result.Items[0].PreviewURL, "/api/v1/datasets/"+datasetID+"/workbench/media/") {
		t.Fatalf("browse %d: %s (%v)", browse.Code, browse.Body.String(), err)
	}
	outside := post("collect", `{"snapshot_id":"`+result.SnapshotID+`","ids":["101","103"]}`, "outside")
	if outside.Code != 422 {
		t.Fatalf("outside prefix %d: %s", outside.Code, outside.Body.String())
	}
	body := `{"snapshot_id":"` + result.SnapshotID + `","ids":["101"]}`
	first, replay := post("collect", body, "same-key"), post("collect", body, "same-key")
	var collected struct {
		BatchID string `json:"batch_id"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &collected); first.Code != 200 || replay.Code != 200 || err != nil || collected.BatchID == "" || first.Body.String() != replay.Body.String() {
		t.Fatalf("collect %d %s, replay %d %s (%v)", first.Code, first.Body.String(), replay.Code, replay.Body.String(), err)
	}
	rows, err := b.db.QueryRows(b.ctx, "SELECT batch_id, url, address_type FROM crawl_addresses")
	nativeOK(t, err)
	if len(rows) != 1 || rows[0]["batch_id"] != collected.BatchID || rows[0]["url"] != selected || rows[0]["address_type"] != "workbench_work" {
		t.Fatalf("unexpected crawl addresses: %+v", rows)
	}
	links, err := b.datasets.ListCrawls(b.ctx, datasetID)
	nativeOK(t, err)
	if len(links) != 1 || links[0]["batch_id"] != collected.BatchID {
		t.Fatalf("unexpected dataset links: %+v", links)
	}
}
