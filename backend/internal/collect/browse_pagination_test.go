package collect

import (
	"context"
	"strconv"
	"testing"
)

func TestBrowseTimelinePageLimitWithPrefetchAndPreviewCap(t *testing.T) {
	for _, tc := range []struct {
		site  string
		total int
	}{
		{"pixiv", 221}, // The final prefix still has unread rows after hasMore becomes false.
		{"twitter", MaxBrowseLimit + 100},
	} {
		t.Run(tc.site, func(t *testing.T) {
			svc := New(Dependencies{
				RequireDataset: func(context.Context, string) error { return nil },
				BrowseTimeline: func(_ context.Context, site, _ string, depth int) ([]map[string]any, bool, error) {
					if site != tc.site || depth > MaxBrowseLimit {
						t.Fatalf("wrong site or preview depth: %s %d", site, depth)
					}
					rows := make([]map[string]any, min(tc.total, depth))
					for i := range rows {
						rows[i] = map[string]any{"id": strconv.Itoa(i + 1)}
					}
					return rows, tc.total > depth, nil
				},
			})
			req := BrowseRequest{Source: SourceSpec{Site: tc.site, Kind: "timeline"}, Limit: 48}
			want := min(tc.total, MaxBrowseLimit)
			for received := 0; received < want; {
				res, err := svc.Browse(t.Context(), "ds", req)
				if err != nil || len(res.Items) != min(req.Limit, want-received) {
					t.Fatalf("offset %d: received %d items, err=%v", received, len(res.Items), err)
				}
				for _, item := range res.Items {
					received++
					if item.ID != strconv.Itoa(received) {
						t.Fatalf("item %d: received %s", received, item.ID)
					}
				}
				if (res.NextCursor == "") != (received == want) {
					t.Fatalf("cursor %q after %d/%d items", res.NextCursor, received, want)
				}
				req.Cursor = res.NextCursor
			}
		})
	}
}
