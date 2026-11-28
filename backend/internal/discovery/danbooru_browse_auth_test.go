package discovery

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Exercise the native credential resolver against each browse entry point.
func TestDanbooruBrowseWithRealAuthResolver(t *testing.T) {
	for _, authenticated := range []bool{false, true} {
		mode := "anonymous"
		if authenticated {
			mode = "configured"
		}
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			request := danTestRequest()
			request.TimeoutSeconds = 10
			if authenticated {
				request.ConfigFile = filepath.Join(dir, "auth.json")
				if err := os.WriteFile(request.ConfigFile, []byte(`{"extractor":{"danbooru":{"tag":{"username":"fixture","password":"fixture-key"}}}}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, options := range []DanbooruBrowseOptions{
				{Kind: "search"},
				{Kind: "search", Query: "scenery rating:g"},
				{Kind: "pool", Reference: "7"},
				{Kind: "favorite_group", Reference: "7"},
				{Kind: "favorites", Reference: "fixture"},
			} {
				t.Run(options.Kind+"/"+options.Query, func(t *testing.T) {
					a, _, _ := danTestAdapter()
					calls := 0
					a.Transport.HTTPRequest = func(ctx context.Context, method, target string, params url.Values, payload any, endpoint string, timeout time.Duration) (HTTPResult, error) {
						calls++
						if got := danbooruRequestHeaders(ctx).Get("Authorization") != ""; got != authenticated {
							t.Fatalf("authentication preserved = %v, want %v", got, authenticated)
						}
						var body any = []any{}
						if options.Kind == "pool" || options.Kind == "favorite_group" {
							body = map[string]any{"id": 7, "name": "fixture", "post_ids": []int{}, "updated_at": "2026-11-17T00:00:00Z"}
						}
						return HTTPResult{StatusCode: 200, Payload: body}, nil
					}
					page, err := a.Browse(context.Background(), request, options)
					if err != nil || page == nil || calls == 0 {
						t.Fatalf("browse failed before metadata: page=%v calls=%d err=%v", page != nil, calls, err)
					}
				})
			}
		})
	}
}
