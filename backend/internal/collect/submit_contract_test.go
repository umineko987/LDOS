package collect

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"ldos/backend/internal/discovery"
)

func TestSubmitDanbooruCollectionLimitAndFixedPageLength(t *testing.T) {
	for _, tc := range []struct {
		kind, mode  string
		total, topN int
		want        int
	}{
		{"pool", "all", 2000, 0, 2000},
		{"pool", "all", 2001, 0, -1},
		{"favorite_group", "all", 2001, 0, -1},
		{"favorite_group", "top_n", 2001, 150, 150},
		{"search", "top_n", 270, 150, 150},
	} {
		t.Run(fmt.Sprintf("%s/%s/%d", tc.kind, tc.mode, tc.total), func(t *testing.T) {
			calls := 0
			svc := New(Dependencies{
				DanbooruReq: func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
				DanbooruBrowse: func(_ context.Context, _ discovery.Request, opts discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
					if opts.Limit != 100 || (calls > 0 && opts.Cursor != strconv.Itoa(calls*100)) {
						t.Fatalf("incompatible cursor/page size: %+v", opts)
					}
					start := calls * opts.Limit
					end := min(start+opts.Limit, tc.total)
					calls++
					page := &discovery.DanbooruBrowsePage{}
					if tc.kind != "search" {
						page.Total = &tc.total
					}
					for i := start + 1; i <= end; i++ {
						page.Items = append(page.Items, discovery.DanbooruPost{ID: strconv.Itoa(i)})
					}
					if end < tc.total {
						page.NextCursor = strconv.Itoa(end)
					}
					return page, nil
				},
			})
			posts, err := svc.resolveDanbooruTargetPosts(context.Background(), SourceSpec{Kind: tc.kind}, SubmitRange{Mode: tc.mode, TopN: tc.topN})
			if tc.want < 0 {
				if e, ok := err.(*Error); !ok || e.Status != 422 || calls != 1 || len(posts) > 0 {
					t.Fatalf("oversize all: posts=%d calls=%d err=%v", len(posts), calls, err)
				}
				return
			}
			if err != nil || len(posts) != tc.want || posts[len(posts)-1].ID != strconv.Itoa(tc.want) {
				t.Fatalf("selected prefix: posts=%d err=%v", len(posts), err)
			}
		})
	}
}

func TestResolveDanbooruPasteDoesNotReturnAnUnbrowsableQuery(t *testing.T) {
	svc := New(Dependencies{RequireDataset: func(context.Context, string) error { return nil }})
	var urls []string
	for i := range 110 {
		urls = append(urls, fmt.Sprintf("https://danbooru.donmai.us/posts/%d", 10000000+i))
	}
	urls = append(urls, "https://danbooru.donmai.us/posts/1000000")
	res, err := svc.Resolve(context.Background(), "ds", ResolveRequest{Input: strings.Join(urls, "\n")})
	if err != nil || len(res.Sources) != 1 || len(res.Sources[0].Query) != discovery.MaxDanbooruQueryBytes {
		t.Fatalf("exact query limit: %+v err=%v", res, err)
	}
	urls = append(urls, "https://danbooru.donmai.us/posts/1000001")
	res, err = svc.Resolve(context.Background(), "ds", ResolveRequest{Input: strings.Join(urls, "\n")})
	if e, ok := err.(*Error); !ok || e.Status != 422 || len(res.Sources) != 0 {
		t.Fatalf("oversize query: %+v err=%v", res, err)
	}
}
