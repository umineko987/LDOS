package crawls

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"ldos/backend/internal/nativesites"
)

func TestWorkbenchExactWorkActivation(t *testing.T) {
	cases := []struct {
		name, site, url string
		items           []nativesites.Item
		wantURL         string
	}{
		{
			name: "pixiv with extra artwork", site: "pixiv", url: "https://www.pixiv.net/artworks/101",
			items:   []nativesites.Item{pixivWork(999, 12), pixivWork(101, 1)},
			wantURL: "https://www.pixiv.net/artworks/101",
		},
		{
			name: "twitter uses only matched post media", site: "twitter", url: "https://x.com/example/status/101",
			items:   []nativesites.Item{imagePost(999, "https://x.com/example/status/999", "https://pbs.twimg.com/media/extra.jpg"), imagePost(101, "https://x.com/example/status/101", "https://pbs.twimg.com/media/selected.jpg")},
			wantURL: "https://x.com/example/status/101",
		},
		{
			name: "video only", site: "twitter", url: "https://x.com/example/status/101",
			items: []nativesites.Item{imagePost(101, "https://x.com/example/status/101", "https://video.twimg.com/clip.mp4")},
		},
		{
			name: "no matching work", site: "twitter", url: "https://x.com/example/status/101",
			items: []nativesites.Item{imagePost(999, "https://x.com/example/status/999", "https://pbs.twimg.com/media/extra.jpg")},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _, _ := fixture(t)
			ctx := context.Background()
			s.deps.Discovery.Transport.Native.Walk = walkItems(c.items...)
			batch := createBatch(t, s, Request{Concurrency: 1, MaxTasks: 1, Sources: []Source{{Site: c.site, Addresses: []Address{{URL: c.url, AddressType: ptr("workbench_work")}}}}})
			id := str(batch["id"])
			good(t, s.RunOnce(ctx))
			rows, err := s.ListTasks(ctx, id, "", 10, 0)
			good(t, err)
			if c.wantURL == "" {
				updated, err := s.Get(ctx, id)
				good(t, err)
				if len(rows) != 0 || updated["status"] != "completed_with_errors" {
					t.Fatal(rows, updated["status"])
				}
				return
			}
			if len(rows) != 1 || rows[0]["url"] != c.wantURL || !reflect.DeepEqual(stringsOf(rows[0]["extra_args"]), []string{"--range", "1"}) {
				t.Fatal(rows)
			}
		})
	}
}

func TestWorkbenchWorkRequiresSiteIDAndURLToMatch(t *testing.T) {
	target := "https://x.com/example/status/101"
	for _, c := range []map[string]any{
		{"site": "pixiv", "id": "101", "url": target},
		{"site": "twitter", "id": "999", "url": target},
		{"site": "twitter", "id": "101", "url": "https://x.com/example/status/999"},
	} {
		_, err := exactWorkCandidates("twitter", target, []map[string]any{c})
		var failure *Error
		if !errors.As(err, &failure) || failure.Code != "selected_work_not_found" {
			t.Fatal(c, err)
		}
	}
}
