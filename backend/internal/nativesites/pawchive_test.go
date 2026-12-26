package nativesites

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type pawchiveTestTransport func(*http.Request) (*http.Response, error)

func (f pawchiveTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func pawchiveTestClient(t *testing.T, fixture func(*http.Request) (int, string)) *Client {
	t.Helper()
	return &Client{HTTP: &http.Client{Transport: pawchiveTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "pawchive.pw" || !strings.HasPrefix(req.URL.Path, "/api/v1/") {
			t.Fatalf("unexpected Pawchive request: %s %s", req.Method, req.URL)
		}
		status, body := fixture(req)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": {"application/json"}}}, nil
	})}}
}

func TestPawchiveCreatorSearch(t *testing.T) {
	const directory = `[
		{"id":"1","service":"patreon","name":"Anonymous Studio","public_id":"betanon-studio","favorited":999},
		{"id":"2","service":"fanbox","name":"anon","public_id":"betanon","favorited":10},
		{"id":"3","service":"patreon","name":"Anon","public_id":"betanon","favorited":20},
		{"id":"3295915","service":"patreon","name":"Maplestar","public_id":"maplestar","ever_imported":true,"favorited":200,"indexed":105},
		{"id":"777","service":"fanbox","name":"MAPLESTAR Studio","ever_imported":true,"favorited":320,"indexed":99},
		{"id":"778","service":"fanbox","name":"Maplestar Sketches","favorited":12,"indexed":101},
		{"id":"779","service":"fanbox","name":"Maplestar Elsewhere","ever_imported":false,"favorited":9999,"indexed":20},
		{"id":"780","service":"fanbox","name":"Another artist","favorited":1000,"indexed":15}
	]`
	wantTitles := map[string]string{
		"patreon:1": "Anonymous Studio（betanon-studio）· Patreon", "fanbox:2": "anon（betanon）· FANBOX", "patreon:3": "Anon（betanon）· Patreon",
		"patreon:3295915": "Maplestar · Patreon", "fanbox:777": "MAPLESTAR Studio · FANBOX", "fanbox:778": "Maplestar Sketches · FANBOX",
	}
	for _, tt := range []struct {
		name  string
		input Input
		want  []string
	}{
		{"exact display names precede popular substrings", Input{Keyword: "ANON", Limit: 2}, []string{"patreon:3", "fanbox:2"}},
		{"exact public handles precede popular substrings", Input{Keyword: "BETANON", Limit: 2}, []string{"patreon:3", "fanbox:2"}},
		{"partial public handle matches", Input{Keyword: "ETAN", Limit: 1}, []string{"patreon:1"}},
		{"keyword is a case-insensitive name substring, sorted by favorites", Input{Keyword: "mapLE", Mode: "browse", Limit: 2}, []string{"fanbox:777", "patreon:3295915"}},
		{"query URL takes precedence and accepts service and sorting", Input{Keyword: "ignored", URL: "http://www.pawchive.st/artists?q=maplestar&service=FANBOX&sort_by=indexed&order=asc", Mode: "browse"}, []string{"fanbox:777", "fanbox:778"}},
		{"no creator matches leaves fallback to the workbench", Input{Keyword: "maplestar fanbox", Mode: "browse"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			c := pawchiveTestClient(t, func(req *http.Request) (int, string) {
				calls++
				if req.URL.RequestURI() != "/api/v1/creators" {
					t.Fatalf("wrong creator directory request: %s", req.URL)
				}
				return http.StatusOK, directory
			})
			var got []string
			err := PawchiveItems(context.Background(), c, tt.input, func(item Item) error {
				got = append(got, item.ID)
				if item.Kind != "account" || item.Title != wantTitles[item.ID] || item.URL != item.AuthorURL || item.URL != "https://pawchive.pw/"+strings.Replace(item.ID, ":", "/user/", 1) || len(item.Media) != 0 || item.PreviewURL != "https://pawchive.pw/icons/"+strings.Replace(item.ID, ":", "/", 1) {
					t.Fatalf("wrong creator item: %+v", item)
				}
				if item.ID == "patreon:3" && (item.Author != "Anon" || item.Meta["public_id"] != "betanon") {
					t.Fatalf("creator names lost in projection: %+v", item)
				}
				return nil
			})
			if err != nil || calls != 1 || !slices.Equal(got, tt.want) {
				t.Fatalf("creators: got %v from %d calls, err %v; want %v", got, calls, err, tt.want)
			}
		})
	}
}

func TestPawchiveTimelineAndPostSearch(t *testing.T) {
	for _, tt := range []struct {
		name, target, endpoint string
	}{
		{"timeline", "https://pawchive.st/fanbox/user/75317652/?q=a%2Bb&tag=ink+work&o=49", "/api/v1/fanbox/user/75317652"},
		{"explicit fallback query", "https://pawchive.pw/posts?q=a%2Bb&tag=ink+work&o=49", "/api/v1/posts"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var offsets []int
			c := pawchiveTestClient(t, func(req *http.Request) (int, string) {
				q := req.URL.Query()
				offset, err := strconv.Atoi(q.Get("o"))
				if err != nil || req.URL.Path != tt.endpoint || q.Get("q") != "a+b" || q.Get("tag") != "ink work" {
					t.Fatalf("wrong post listing request: %s", req.URL)
				}
				offsets = append(offsets, offset)
				rows := make([]map[string]any, 0, 50)
				for n := offset; n < min(offset+50, 54); n++ {
					rows = append(rows, map[string]any{
						"id": strconv.Itoa(n + 100), "service": "fanbox", "user": "75317652", "title": "sample",
						"file":        map[string]string{"name": "cover.jpeg", "path": "/2b/81/" + strings.Repeat("a", 64) + ".jpeg"},
						"attachments": []any{},
					})
				}
				data, err := json.Marshal(rows)
				if err != nil {
					t.Fatal(err)
				}
				return http.StatusOK, string(data)
			})
			var got []string
			err := PawchiveItems(context.Background(), c, Input{URL: tt.target, Mode: "browse", Limit: 3}, func(item Item) error {
				got = append(got, item.ID)
				if item.Kind != "work" || item.MediaCount != 1 || len(item.Media) != 1 || item.Media[0].Page != 1 {
					t.Fatalf("wrong work item: %+v", item)
				}
				return nil
			})
			want := []string{"fanbox:75317652:149", "fanbox:75317652:150", "fanbox:75317652:151"}
			if err != nil || !slices.Equal(offsets, []int{0, 50}) || !slices.Equal(got, want) {
				t.Fatalf("listing: got %v from %v, err %v; want %v", got, offsets, err, want)
			}
		})
	}
}

func TestPawchiveSinglePostMedia(t *testing.T) {
	const postURL = "https://pawchive.pw/fanbox/user/75317652/post/12311822"
	const fixture = `{
		"id":"12311822", "user":"75317652", "service":"fanbox", "title":"sample",
		"user_profile":{"name":"Fixture artist"}, "published":"2026-01-01T00:00:00", "tags":"{\"two words\",ink}",
		"file":{"name":"cover.jpeg","path":"/2b/81/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.jpeg"},
		"attachments":[
			{"name":"deferred.png","deferred":true},
			{"name":"one.png","path":"/22/fa/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.png"},
			{"name":"preview.png","path":"/33/7b/cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc.png","preview_only":true},
			{"name":"complete.png","preview_only":true,"temp_url":"https://t1.pawchive.pw/f/7aa4e28efc630873/complete.png?e=123&s=fixture"},
			{"name":"archive.zip","path":"/92/43/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee.zip"},
			{"name":"unsafe.png","temp_url":"https://t1.pawchive.pw.invalid/f/private.png"}
		],
		"content":"<img src=\"/2b/81/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.jpeg\"><img src=\"/inline/visible.webp\"><img src=\"https://example.invalid/inline/ignored.png\">"
	}`
	c := pawchiveTestClient(t, func(req *http.Request) (int, string) {
		if req.URL.RequestURI() != "/api/v1/fanbox/user/75317652/post/12311822" {
			t.Fatalf("wrong single-post request: %s", req.URL)
		}
		return http.StatusOK, fixture
	})
	for _, tt := range []struct {
		selected, wantPages []int
		wantExts            []string
	}{
		{nil, []int{1, 3, 5, 6, 9}, []string{"jpeg", "png", "png", "zip", "webp"}},
		{[]int{9, 2, 3, 4, 3}, []int{3, 9}, []string{"png", "webp"}},
	} {
		var got []Item
		err := PawchiveItems(context.Background(), c, Input{URL: strings.Replace(postURL, ".pw", ".st", 1), Mode: "download", Pages: tt.selected}, func(item Item) error {
			got = append(got, item)
			return nil
		})
		if err != nil || len(got) != 1 {
			t.Fatalf("single post yielded %d items, err %v", len(got), err)
		}
		item := got[0]
		if item.URL != postURL || item.ID != "fanbox:75317652:12311822" || item.Title != "sample" || item.Author != "Fixture artist" || item.Date != "2026-01-01T00:00:00" || !slices.Equal(item.Tags, []string{"two words", "ink"}) || item.MediaCount != 5 || item.PreviewURL != "https://img.pawchive.pw/thumbnail/data/2b/81/"+strings.Repeat("a", 64)+".jpeg" {
			t.Fatalf("wrong post metadata: %+v", item)
		}
		if len(item.Media) != len(tt.wantPages) {
			t.Fatalf("wrong media count: %+v", item.Media)
		}
		for i, media := range item.Media {
			if media.Page != tt.wantPages[i] || media.Extension != tt.wantExts[i] || media.Quality != "original" || media.Headers.Get("Referer") != postURL || media.Headers.Get("Accept-Encoding") != "identity" {
				t.Fatalf("wrong media[%d]: %+v", i, media)
			}
			switch media.Page {
			case 5:
				if media.URL != "https://t1.pawchive.pw/f/7aa4e28efc630873/complete.png?e=123&s=fixture" {
					t.Fatalf("wrong temporary CDN URL: %s", media.URL)
				}
			default:
				if !strings.HasPrefix(media.URL, "https://file.pawchive.pw/data/") {
					t.Fatalf("wrong original CDN URL: %s", media.URL)
				}
			}
		}
	}
}

func TestPawchiveOriginalAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, fields, source string
	}{
		{"legacy post", `"file":{"path":"/a.jpg"}`, "https://file.pawchive.pw/data/a.jpg"},
		{"shard", `"file":{"path":"/a.jpg","server":"https://file2.pawchive.pw/"}`, "https://file2.pawchive.pw/data/a.jpg"},
		{"absolute path", `"file":{"path":"https://s3.pawchive.st/data/a.jpg"}`, "https://s3.pawchive.st/data/a.jpg"},
		{"missing originals", `"origin":"kemono","has_full":false,"file":{"path":"/a.jpg"}`, ""},
		{"unconfirmed import", `"origin":"kemono","file":{"path":"/a.jpg"}`, ""},
		{"confirmed archive", `"origin":"kemono","has_full":true,"file":{"path":"/a.jpg"}`, "https://file.pawchive.pw/data/a.jpg"},
		{"individual preview", `"has_full":true,"file":{"path":"/a.jpg","preview_only":true}`, ""},
		{"missing deferred link", `"file":{"path":"/a.jpg","deferred":true}`, ""},
		{"temporary original", `"origin":"kemono","has_full":false,"file":{"path":"/a.jpg","preview_only":true,"temp_url":"https://t1.pawchive.pw/f/key/a.jpg?s=private"}`, "https://t1.pawchive.pw/f/key/a.jpg?s=private"},
		{"invalid temporary link", `"origin":"kemono","file":{"path":"/a.jpg","temp_url":"https://t1.pawchive.pw.invalid/f/key/a.jpg"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pawchiveTestClient(t, func(*http.Request) (int, string) {
				return 200, `{"id":"34","service":"fanbox","user":"12",` + tc.fields + `}`
			})
			var items []Item
			err := PawchiveItems(t.Context(), c, Input{URL: downloadFixturePost, Mode: "browse"}, func(item Item) error {
				items = append(items, item)
				return nil
			})
			if err != nil || len(items) != 1 || items[0].PreviewURL != "https://img.pawchive.pw/thumbnail/data/a.jpg" {
				t.Fatalf("expected one preview without credentials, got %+v, %v", items, err)
			}
			item := items[0]
			if tc.source == "" {
				if len(item.Media) != 0 || len(item.ImagePages()) != 0 {
					t.Fatalf("invented an original: %+v", item)
				}
			} else if len(item.Media) != 1 || item.Media[0].URL != tc.source || item.Media[0].Quality != "original" || !slices.Equal(item.ImagePages(), []int{1}) {
				t.Fatalf("wrong original: %+v", item)
			}
		})
	}
}

func TestPawchiveRejectsInvalidShardAndInlinePreviewPromotion(t *testing.T) {
	for _, server := range []string{
		"http://file.pawchive.pw", "https://file.pawchive.pw.invalid", "https://img.pawchive.pw",
		"https://user@file.pawchive.pw", "https://file.pawchive.pw:444", "https://127.0.0.1",
		"https://file.pawchive.pw/other", "https://file.pawchive.pw?token=private", "https://file.pawchive.pw#frag",
	} {
		post := pawchivePost{
			File:        pawchiveFile{Path: "/inline/a.jpg", Server: server},
			Attachments: []pawchiveFile{{Path: "/inline/b.jpg", PreviewOnly: true}, {Path: "/inline/c.jpg", Server: "https://n2.pawchive.pw"}},
			Content:     `<img src="/inline/a.jpg"><img src="/inline/b.jpg"><img src="/inline/c.jpg"><img src="/inline/d.jpg">`,
		}
		item := pawchiveWork(post, nil)
		if !slices.Equal(item.ImagePages(), []int{3, 7}) || item.Media[0].URL != "https://n2.pawchive.pw/data/inline/c.jpg" {
			t.Fatalf("server %q: unexpected media %+v", server, item.Media)
		}
	}
}

func TestPawchiveDoesNotRetryDeniedPosts(t *testing.T) {
	calls := 0
	c := pawchiveTestClient(t, func(*http.Request) (int, string) {
		calls++
		return http.StatusForbidden, `{"private":"do not expose"}`
	})
	err := PawchiveItems(context.Background(), c, Input{URL: "https://pawchive.st/patreon/user/1/post/2", Mode: "download"}, func(Item) error {
		t.Fatal("forbidden post should not yield an item")
		return nil
	})
	var status *StatusError
	if !errors.As(err, &status) || status.Status != http.StatusForbidden || strings.Contains(err.Error(), "do not expose") || calls != 1 {
		t.Fatalf("got %v from %d calls; want HTTP 403 from one call", err, calls)
	}
}

func TestPawchiveStopsOnCancellationOrYieldError(t *testing.T) {
	const fixture = `[{"id":"1","service":"patreon","name":"Example"},{"id":"2","service":"fanbox","name":"Example"}]`
	for _, cancelDuringYield := range []bool{false, true} {
		c := pawchiveTestClient(t, func(req *http.Request) (int, string) { return http.StatusOK, fixture })
		ctx, cancel := context.WithCancel(context.Background())
		stop := errors.New("yield failed")
		want := stop
		if cancelDuringYield {
			want = context.Canceled
		}
		calls := 0
		err := PawchiveItems(ctx, c, Input{Keyword: "Example", Mode: "browse"}, func(Item) error {
			calls++
			if cancelDuringYield {
				cancel()
				return nil
			}
			return stop
		})
		cancel()
		if !errors.Is(err, want) || calls != 1 {
			t.Fatalf("got %v from %d yields; want %v from one yield", err, calls, want)
		}
	}
}
