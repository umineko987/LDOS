package discovery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"ldos/backend/internal/gallery"
)

// The real auth/proxy/APIJSON path runs; only the network response and offline
// credential resolver are fixtures. Neither may receive an external profile target.
func danCollectFixture(t *testing.T, resource string, reply func(url.Values) HTTPResult) (*DanbooruAdapter, Request) {
	t.Helper()
	a, _, _ := danTestAdapter()
	r := danTestRequest()
	r.ProxyMode, r.CredentialsRef = "required", "fixture-account"
	resolutions := 0
	a.Transport.Gallery = danAuthTestCapturer{resolve: func(_ context.Context, req gallery.Request) (http.Header, error) {
		resolutions++
		if !strings.HasPrefix(req.URL, danBaseURL+"/artists?") || req.CredentialsRef != r.CredentialsRef {
			t.Fatalf("wrong auth target or account: %s", req.URL)
		}
		return http.Header{"Authorization": {"fixture-token"}}, nil
	}}
	t.Cleanup(func() {
		if resolutions != 1 {
			t.Errorf("auth resolutions = %d, want 1 per operation", resolutions)
		}
	})
	a.Transport.HTTPRequest = func(ctx context.Context, method, target string, params url.Values, _ any, proxy string, _ time.Duration) (HTTPResult, error) {
		if method != "GET" || target != danBaseURL+resource || proxy == "" || params.Get("limit") != "100" || danbooruRequestHeaders(ctx).Get("Authorization") != "fixture-token" || strings.Contains(params.Encode(), "fixture-token") {
			t.Fatalf("wrong API request: %s %s", method, target)
		}
		return reply(params), nil
	}
	return a, r
}

func danCollectArtistRow(id int, name string, aliases ...string) map[string]any {
	return map[string]any{"id": id, "name": name, "other_names": aliases, "is_deleted": false, "is_banned": false}
}

func TestDanbooruCollectArtistsIncludesPrimaryAndAliasMatches(t *testing.T) {
	const aliasFilter = "search[other_names_include_any_lower_array][]"
	for _, failAliases := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "alias-query-failed"}[failAliases], func(t *testing.T) {
			primary := danCollectArtistRow(17, "some-one__a_b", "some-one__a_b")
			alias := danCollectArtistRow(18, "other", "Some-ONE__A B")
			a, r := danCollectFixture(t, "/artists.json", func(p url.Values) HTTPResult {
				if p.Get("search[is_deleted]") != "false" || p.Get("search[is_banned]") != "false" || p.Has("page") {
					t.Fatal(p)
				}
				switch {
				case p.Get("search[name]") == "some-one__a_b":
					return HTTPResult{StatusCode: 200, Payload: []any{danCollectArtistRow(19, "some_one_a_b"), alias, primary}}
				case p.Get(aliasFilter) == "some-one__a_b":
					if failAliases {
						return HTTPResult{StatusCode: 403}
					}
					return HTTPResult{StatusCode: 200, Payload: []any{alias, primary}}
				default:
					t.Fatal(p)
					return HTTPResult{}
				}
			})
			got, err := a.CollectArtists(context.Background(), r, " Some-ONE__A B ")
			if failAliases {
				if err == nil || got != nil {
					t.Fatalf("incomplete lookup must not select the primary: %+v, %v", got, err)
				}
				return
			}
			want := []ArtistIdentity{{17, "some-one__a_b", []string{"some-one__a_b"}}, {18, "other", []string{"Some-ONE__A B"}}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("artists = %+v, err = %v", got, err)
			}
		})
	}
}

func TestDanbooruCollectArtistsCompleteExactAliases(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "upstream-failure"}[fail], func(t *testing.T) {
			a, r := danCollectFixture(t, "/artists.json", func(p url.Values) HTTPResult {
				if p.Has("search[name]") {
					return HTTPResult{StatusCode: 200, Payload: []any{}}
				}
				if p.Get("search[other_names_include_any_lower_array][]") != "café_art" || p.Get("search[is_deleted]") != "false" || p.Get("search[is_banned]") != "false" {
					t.Fatal(p)
				}
				switch p.Get("page") {
				case "":
					rows := make([]map[string]any, 100)
					for i := range rows {
						rows[i] = danCollectArtistRow(200-i, "unrelated", "café_artworks")
					}
					rows[0] = danCollectArtistRow(200, "one", "Café_Art")
					rows[1] = rows[0]
					rows[2] = danCollectArtistRow(198, "deleted", "café_art")
					rows[2]["is_deleted"] = true
					rows[3] = danCollectArtistRow(197, "banned", "café_art")
					rows[3]["is_banned"] = true
					return HTTPResult{StatusCode: 200, Payload: rows}
				case "b101":
					if fail {
						return HTTPResult{StatusCode: 403}
					}
					row := danCollectArtistRow(7, "two")
					row["id"], row["other_names"] = json.Number("7"), []any{"CAFÉ_art"}
					return HTTPResult{StatusCode: 200, Payload: []any{row}}
				default:
					t.Fatalf("wrong cursor: %v", p)
					return HTTPResult{}
				}
			})
			got, err := a.CollectArtists(context.Background(), r, "Cafe\u0301  Art")
			if fail {
				danErrorCode(t, err, "danbooru_api_failed")
				if got != nil {
					t.Fatalf("partial candidate set escaped: %v", got)
				}
			} else if err != nil || !reflect.DeepEqual(got, []ArtistIdentity{{200, "one", []string{"Café_Art"}}, {7, "two", []string{"CAFÉ_art"}}}) {
				t.Fatalf("artists = %+v, err = %v", got, err)
			}
		})
	}
}

func TestDanbooruCollectArtistsNoFuzzyFallback(t *testing.T) {
	for _, input := range []string{"fke", "fk*", "/fkey/"} {
		t.Run(input, func(t *testing.T) {
			calls := 0
			a, r := danCollectFixture(t, "/artists.json", func(p url.Values) HTTPResult {
				calls++
				if calls == 1 && p.Get("search[name]") != input || calls == 2 && p.Get("search[other_names_include_any_lower_array][]") != input || calls > 2 {
					t.Fatal(p)
				}
				return HTTPResult{StatusCode: 200, Payload: []any{danCollectArtistRow(1, "fkey", "fkey123")}}
			})
			got, err := a.CollectArtists(context.Background(), r, input)
			if err != nil || len(got) != 0 || calls != 2 {
				t.Fatalf("got %v, err %v, calls %d", got, err, calls)
			}
		})
	}
}

func TestDanbooruCollectActiveArtistURLs(t *testing.T) {
	const first, second = "https://x.example/fkey", "https://art.example/fkey"
	for _, mode := range []string{"complete", "bad-cursor", "api-failure", "bad-payload"} {
		t.Run(mode, func(t *testing.T) {
			a, r := danCollectFixture(t, "/artist_urls.json", func(p url.Values) HTTPResult {
				if p.Get("search[artist_id]") != "52796" || p.Get("search[is_active]") != "true" || p.Get("search[artist][is_deleted]") != "false" || p.Get("search[artist][is_banned]") != "false" {
					t.Fatal(p)
				}
				if !p.Has("page") {
					rows := make([]map[string]any, 100)
					for i := range rows {
						rows[i] = map[string]any{"id": 200 - i, "artist_id": 52796, "url": first, "is_active": true}
					}
					for i := 2; i <= 7; i++ {
						rows[i]["url"] = "https://skip.example/wrong"
					}
					rows[2]["is_active"] = false
					delete(rows[3], "is_active")
					rows[4]["is_active"] = "true"
					rows[5]["artist_id"] = 52797
					rows[6]["artist_id"] = 52796.5
					rows[7]["is_deleted"] = true
					return HTTPResult{StatusCode: 200, Payload: rows}
				}
				if p.Get("page") != "b101" {
					t.Fatal(p)
				}
				row := map[string]any{"id": 99, "artist_id": json.Number("52796"), "url": second, "is_active": true}
				switch mode {
				case "bad-cursor":
					row["id"] = 101
				case "api-failure":
					return HTTPResult{StatusCode: 401}
				case "bad-payload":
					return HTTPResult{StatusCode: 200, Payload: map[string]any{"success": false}}
				}
				return HTTPResult{StatusCode: 200, Payload: []any{row}}
			})
			got, err := a.ActiveArtistURLs(context.Background(), r, 52796)
			if mode == "complete" {
				if err != nil || !reflect.DeepEqual(got, []string{first, second}) {
					t.Fatalf("urls = %v, err = %v", got, err)
				}
			} else if err == nil || got != nil {
				t.Fatalf("partial URL list escaped: %v, %v", got, err)
			}
		})
	}
}
