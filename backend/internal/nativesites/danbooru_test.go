package nativesites

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ldos/backend/internal/danboorurate"
)

type danbooruTestTransport func(*http.Request) (*http.Response, error)

func (f danbooruTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func danbooruTestReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func danbooruTestClient(t *testing.T, respond func(*http.Request) *http.Response) *Client {
	t.Helper()
	t.Setenv(danboorurate.Environment, "")
	return &Client{HTTP: &http.Client{Transport: danbooruTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != danbooruHost || r.Method != http.MethodGet {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		return respond(r), nil
	})}}
}

func danbooruTestItems(t *testing.T, client *Client, input Input) []Item {
	t.Helper()
	var items []Item
	if err := DanbooruItems(t.Context(), client, input, func(item Item) error { items = append(items, item); return nil }); err != nil {
		t.Fatal(err)
	}
	return items
}

func danbooruTestFile(t *testing.T, name, body string) string {
	t.Helper()
	name = filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(name, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestDanbooruPostOriginalAndPreview(t *testing.T) {
	const original = "https://cdn.donmai.us/original/8a/63/8a639a90d6f6a40a64b479c603db972d.png"
	const preview = "https://cdn.donmai.us/360x360/8a/63/8a639a90d6f6a40a64b479c603db972d.jpg"
	const sample = "https://cdn.donmai.us/sample/8a/63/8a639a90d6f6a40a64b479c603db972d.jpg"
	for _, tc := range []struct {
		name, mode, file, variants, expectedExt string
		pages                                   []int
		available                               bool
	}{
		{"original", "download", original, "", "png", nil, true},
		{"browse media descriptor", "browse", original, "", "png", nil, true},
		{"explicit original variant", "download", "", `,{"type":"original","url":"` + original + `"}`, "png", []int{1}, true},
		{"other page", "download", original, "", "", []int{2}, true},
		{"preview only", "download", "", "", "", nil, false},
		{"wrong file host", "download", "https://cdn.donmai.us.invalid/original/file.jpg", "", "", nil, false},
		{"wrong file quality", "download", sample, "", "", nil, false},
		{"video", "download", "/data/8a/63/video.webm", "", "webm", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := danbooruTestClient(t, func(r *http.Request) *http.Response {
				if r.URL.RequestURI() != "/posts/423.json" {
					t.Fatalf("unexpected target %s", r.URL)
				}
				return danbooruTestReply(200, `{"id":423,"created_at":"2024-11-17T15:28:01.635Z","source":"https://www.pixiv.net/artworks/125688501","tag_string":"fixture_artist blue_sky original highres","tag_string_artist":"fixture_artist","tag_string_copyright":"original","tag_string_character":"fixture_char","tag_string_meta":"highres commentary","rating":"g","image_width":2000,"image_height":1800,"score":7,"file_url":"`+tc.file+`","large_file_url":"`+sample+`","media_asset":{"variants":[{"type":"360x360","url":"`+preview+`","width":304}`+tc.variants+`]}}`)
			})
			items := danbooruTestItems(t, client, Input{URL: danbooruRoot + "/post/show/423", Mode: tc.mode, Pages: tc.pages})
			if len(items) != 1 {
				t.Fatalf("items: %+v", items)
			}
			item := items[0]
			if item.ID != "423" || item.URL != danbooruRoot+"/posts/423" || item.Kind != "work" || item.Title != "original" || item.Author != "fixture artist" || item.Date != "2024-11-17T15:28:01.635Z" || item.MediaCount != 1 || item.PreviewURL != preview || item.Meta["source_url"] != "https://www.pixiv.net/artworks/125688501" || item.Meta["downloadable"] != tc.available || !slices.Equal(item.Tags, []string{"fixture_artist", "blue_sky", "original", "highres"}) {
				t.Fatalf("item: %+v", item)
			}
			if metaTags, _ := item.Meta["meta_tags"].([]string); !slices.Equal(metaTags, []string{"highres", "commentary"}) {
				t.Fatalf("meta_tags = %#v", item.Meta["meta_tags"])
			}
			if chars, _ := item.Meta["characters"].([]string); !slices.Equal(chars, []string{"fixture_char"}) {
				t.Fatalf("characters = %#v", item.Meta["characters"])
			}
			if item.Meta["score"] != 7 || item.Meta["rating"] != "g" {
				t.Fatalf("score/rating = %#v / %#v", item.Meta["score"], item.Meta["rating"])
			}
			if tc.expectedExt == "" {
				if len(item.Media) != 0 {
					t.Fatalf("unexpected downloadable media: %+v", item.Media)
				}
			} else {
				if len(item.Media) != 1 || item.Media[0].Page != 1 || item.Media[0].Quality != "original" || item.Media[0].Extension != tc.expectedExt || len(item.Media[0].Headers) != 0 {
					t.Fatalf("media: %+v", item.Media)
				}
				if tc.expectedExt == "png" && item.Media[0].URL != original {
					t.Fatalf("expected original image, got %s", item.Media[0].URL)
				}
			}
		})
	}
}

func TestDanbooruCollectionInSourceOrder(t *testing.T) {
	for _, kind := range []string{"pools", "favorite_groups"} {
		t.Run(kind, func(t *testing.T) {
			var paths []string
			client := danbooruTestClient(t, func(r *http.Request) *http.Response {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/" + kind + "/12.json":
					return danbooruTestReply(200, `{"id":12,"name":"fixture_pool","post_ids":[15,19,11,24],"updated_at":"2024-12-01T00:00:00Z"}`)
				case "/posts.json":
					if q := r.URL.Query(); q.Get("tags") != "id:15,19,11" || q.Get("limit") != "3" {
						t.Fatalf("expected only selected IDs, got %s", q.Encode())
					}
					return danbooruTestReply(200, `[{"id":19,"file_url":"https://cdn.donmai.us/original/19.jpg"},{"id":15,"file_url":"https://cdn.donmai.us/original/15.png"}]`)
				}
				t.Fatalf("unexpected target: %s", r.URL)
				return nil
			})
			items := danbooruTestItems(t, client, Input{URL: danbooruRoot + "/" + kind + "/12", Mode: "download", Limit: 3})
			if len(items) != 3 || !slices.Equal(paths, []string{"/" + kind + "/12.json", "/posts.json"}) {
				t.Fatalf("items=%+v paths=%v", items, paths)
			}
			for i, id := range []string{"15", "19", "11"} {
				if items[i].ID != id || items[i].Meta["collection_position"] != i+1 {
					t.Fatalf("incorrect collection order: %+v", items)
				}
			}
			if len(items[2].Media) != 0 || items[2].Meta["download_unavailable_reason"] != "post_unavailable" {
				t.Fatalf("missing post became downloadable: %+v", items[2])
			}
		})
	}
}

func TestDanbooruFavoritesAndArtistRoutes(t *testing.T) {
	for _, tc := range []struct{ path, mode, first, query, resultKind string }{
		{"/favorites", "download", "/profile.json", "ordfav:fixture_user", "work"},
		{"/favorites?user_id=72", "download", "/users/72.json", "ordfav:fixture_user", "work"},
		{"/users/72/favorites", "download", "/users/72.json", "ordfav:fixture_user", "work"},
		{"/posts?tags=ordfav%3Afixture_user", "download", "/posts.json", "ordfav:fixture_user", "work"},
		{"/posts?tags=id%3A81%2C80", "download", "/posts.json", "id:81,80", "work"},
		{"/artists/21", "download", "/artists/21.json", "fixture_artist", "work"},
		{"/artists/21", "browse", "/artists/21.json", "fixture_artist", "work"},
		{"/artists?search%5Bany_name_matches%5D=fixture", "download", "/artists.json", "fixture_artist", "work"},
		{"/artists?search%5Bany_name_matches%5D=fixture", "browse", "/artists.json", "", "account"},
	} {
		t.Run(tc.path+"/"+tc.mode, func(t *testing.T) {
			const artist = `{"id":21,"name":"fixture_artist","other_names":["fixture"],"group_name":"studio"}`
			var requests []string
			client := danbooruTestClient(t, func(r *http.Request) *http.Response {
				requests = append(requests, r.URL.Path)
				switch r.URL.Path {
				case "/profile.json", "/users/72.json":
					return danbooruTestReply(200, `{"id":72,"name":"fixture_user","level":20,"is_anonymous":false}`)
				case "/artists/21.json":
					return danbooruTestReply(200, artist)
				case "/artists.json":
					if q := r.URL.Query(); q.Get("search[any_name_matches]") != "fixture" || q.Get("page") != "1" {
						t.Fatalf("unexpected directory query: %v", q)
					}
					return danbooruTestReply(200, "["+artist+"]")
				case "/posts.json":
					q := r.URL.Query()
					if q.Get("tags") != tc.query || (strings.Contains(tc.query, ":") && q.Get("page") != "1") || q.Get("limit") != "1" {
						t.Fatalf("unexpected post query: %v", q)
					}
					return danbooruTestReply(200, `[{"id":81,"tag_string_artist":"fixture_artist","file_url":"https://cdn.donmai.us/original/81.png"}]`)
				}
				t.Fatalf("unexpected target: %s", r.URL)
				return nil
			})
			items := danbooruTestItems(t, client, Input{URL: danbooruRoot + tc.path, Mode: tc.mode, Limit: 1})
			if len(items) != 1 || items[0].Kind != tc.resultKind || requests[0] != tc.first {
				t.Fatalf("items=%+v requests=%v", items, requests)
			}
			if tc.resultKind == "account" && (len(requests) != 1 || items[0].ID != "21" || items[0].URL != danbooruRoot+"/artists/21" || items[0].Meta["works_url"] != danbooruRoot+"/posts?tags=fixture_artist") {
				t.Fatalf("directory browse expanded works: items=%+v requests=%v", items, requests)
			}
		})
	}
}

func TestDanbooruTagKeysetPagination(t *testing.T) {
	for _, tc := range []struct {
		order, cursor          string
		first, step, nextFirst int
	}{
		{"", "b101", 300, -1, 100},
		{" order:id_asc", "a200", 1, 1, 202},
	} {
		t.Run(tc.cursor, func(t *testing.T) {
			client := danbooruTestClient(t, func(r *http.Request) *http.Response {
				q := r.URL.Query()
				if r.URL.Path != "/posts.json" || q.Get("tags") != "fixture_artist"+tc.order || q.Get("limit") != "200" {
					t.Fatalf("unexpected target: %s", r.URL)
				}
				switch q.Get("page") {
				case "":
					rows := make([]map[string]int, 200)
					for i := range rows {
						rows[i] = map[string]int{"id": tc.first + i*tc.step}
					}
					data, _ := json.Marshal(rows)
					return danbooruTestReply(200, string(data))
				case tc.cursor:
					return danbooruTestReply(200, `{"posts":[{"id":`+strconv.Itoa(tc.nextFirst)+`},{"id":`+strconv.Itoa(tc.nextFirst-1)+`}]}`)
				default:
					t.Fatalf("wrong keyset cursor: %s", r.URL)
					return nil
				}
			})
			items := danbooruTestItems(t, client, Input{Keyword: "fixture_artist" + tc.order, Mode: "download"})
			if len(items) != 202 || items[201].ID != strconv.Itoa(tc.nextFirst-(1-tc.step)/2) {
				t.Fatalf("wrong tag enumeration: %d posts", len(items))
			}
		})
	}
}

func TestDanbooruAuthAndCookiesDoNotFollowRedirect(t *testing.T) {
	config := danbooruTestFile(t, "config.json", `{"extractor":{"danbooru":{"post":{"username":"fixture","password":"fixture-key","headers":{"X-Fixture":"private"}}}}}`)
	cookie := danbooruTestFile(t, "cookies.txt", "# Netscape HTTP Cookie File\n"+
		".donmai.us\tTRUE\t/\tTRUE\t2147483647\t_danbooru2_session\tbrowser\n"+
		"danbooru.donmai.us\tFALSE\t/posts/42.json\tTRUE\t2147483647\t_danbooru2_session\tpath\n"+
		".donmai.us\tTRUE\t/\tTRUE\t2147483647\tsession\tfixture-cookie\n")
	calls := 0
	client := danbooruTestClient(t, func(r *http.Request) *http.Response {
		calls++
		if r.URL.Path != "/posts/42.json" || r.Header.Get("Cookie") != "session=fixture-cookie" || r.Header.Get("X-Fixture") != "private" {
			t.Fatal("expected scoped credentials on original API request")
		}
		if u, p, ok := r.BasicAuth(); !ok || u != "fixture" || p != "fixture-key" {
			t.Fatal("expected configured authentication")
		}
		resp := danbooruTestReply(302, "")
		resp.Header.Set("Location", "https://cdn.donmai.us/private.png")
		return resp
	})
	client.HTTP.Jar, _ = loadJar(cookie, "danbooru")
	err := DanbooruItems(t.Context(), client, Input{URL: danbooruRoot + "/posts/42", ConfigFile: config, CookiesFile: cookie, Mode: "download"}, func(Item) error { t.Fatal("unexpected item"); return nil })
	var status *StatusError
	if !errors.As(err, &status) || status.Status != 302 || calls != 1 {
		t.Fatalf("redirect handling: calls=%d err=%v", calls, err)
	}
}

func TestDanbooruRateLimitUsesSharedState(t *testing.T) {
	calls := 0
	client := danbooruTestClient(t, func(r *http.Request) *http.Response {
		calls++
		reply := danbooruTestReply(429, `{"success":false,"message":"Rate limit exceeded"}`)
		reply.Header.Set("Retry-After", "120")
		return reply
	})
	in := Input{URL: danbooruRoot + "/posts/56", Mode: "download", CacheFile: filepath.Join(t.TempDir(), "cache.sqlite3")}
	yield := func(Item) error { t.Fatal("unexpected item"); return nil }
	err := DanbooruItems(t.Context(), client, in, yield)
	var status *StatusError
	if !errors.As(err, &status) || status.Status != 429 {
		t.Fatalf("expected HTTP 429, got %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	if err := DanbooruItems(ctx, client, in, yield); !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
		t.Fatalf("shared cooldown must stop requests and respect cancellation: calls=%d err=%v", calls, err)
	}
}
