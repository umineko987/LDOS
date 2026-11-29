package nativesites

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type twitterTestTransport func(*http.Request) (*http.Response, error)

func (f twitterTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func twitterFixture(t *testing.T, session bool, reply func(string, map[string]any) (int, string)) *Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if session {
		jar.SetCookies(&url.URL{Scheme: "https", Host: "x.com", Path: "/"}, []*http.Cookie{
			{Name: "auth_token", Value: "fixture-session", Path: "/", Secure: true},
			{Name: "ct0", Value: "fixture-csrf", Path: "/", Secure: true},
		})
	}
	return &Client{HTTP: &http.Client{Jar: jar, Transport: twitterTestTransport(func(req *http.Request) (*http.Response, error) {
		t.Helper()
		if req.Method != http.MethodGet || req.URL.Host != "x.com" || req.URL.Scheme != "https" || !strings.HasPrefix(req.URL.Path, "/i/api/graphql/") {
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		}
		cookie, err := req.Cookie("auth_token")
		if err != nil || cookie.Value != "fixture-session" || req.Header.Get("X-Csrf-Token") != "fixture-csrf" || req.Header.Get("X-Twitter-Auth-Type") != "OAuth2Session" || req.Header.Get("Authorization") == "" || req.Header.Get("X-Client-Transaction-Id") != "" {
			t.Fatal("request did not use only the authorized fixture session")
		}
		query := req.URL.Query()
		var variables map[string]any
		if err := json.Unmarshal([]byte(query.Get("variables")), &variables); err != nil || !json.Valid([]byte(query.Get("features"))) || !strings.HasSuffix(req.URL.Path, "/SearchTimeline") && !json.Valid([]byte(query.Get("fieldToggles"))) {
			t.Fatalf("invalid GraphQL parameters: %v", err)
		}
		status, body := reply(strings.TrimPrefix(req.URL.Path, "/i/api/graphql/"), variables)
		head := http.Header{"Content-Type": {"application/json"}}
		if status == http.StatusFound {
			head.Set("Location", "https://x.com/i/flow/login")
		}
		return &http.Response{StatusCode: status, Header: head, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})}}
}

const (
	twitterTestUser             = `{"data":{"user":{"result":{"__typename":"User","rest_id":"42","core":{"screen_name":"Alice","name":"Alice Art"}}}}}`
	twitterTestAuthor           = `"core":{"user_results":{"result":{"__typename":"User","rest_id":"42","core":{"screen_name":"Alice","name":"Alice Art"}}}}`
	twitterTestPhotoA           = `{"type":"photo","media_url_https":"https://pbs.twimg.com/media/Foo.jpg","original_info":{"width":1800,"height":1200}}`
	twitterTestPhotoB           = `{"type":"photo","media_url_https":"https://pbs.twimg.com/media/Bar?format=png&name=large","original_info":{"width":1600,"height":1600}}`
	twitterTestUnavailablePhoto = `{"type":"photo","media_url_https":"https://pbs.twimg.com/media/Unavailable.jpg","ext_media_availability":{"status":"Unavailable"}}`
	twitterTestVideo            = `{"type":"video","media_url_https":"https://pbs.twimg.com/ext_tw_video_thumb/204/pu/img/poster.jpg","video_info":{"variants":[{"content_type":"application/x-mpegURL","url":"https://video.twimg.com/ext_tw_video/204/pu/pl/playlist.m3u8"},{"bitrate":256000,"content_type":"video/mp4","url":"https://video.twimg.com/ext_tw_video/204/pu/vid/small.mp4"},{"bitrate":832000,"content_type":"video/mp4","url":"https://video.twimg.com/ext_tw_video/204/pu/vid/large.mp4"}]}}`
)

func twitterTestTweet(id, userID, attachments, extraLegacy string) string {
	return fmt.Sprintf(`{"__typename":"Tweet","rest_id":%q,%s,"legacy":{"id_str":%q,"user_id_str":%q,"full_text":"Paint &amp; ink https://t.co/fixture","created_at":"Tue Mar 18 09:00:00 +0000 2025","entities":{"hashtags":[{"text":"paint"}]},"extended_entities":{"media":[%s]}%s}}`, id, twitterTestAuthor, id, userID, attachments, extraLegacy)
}

func twitterTestEntry(id, result string) string {
	return fmt.Sprintf(`{"entryId":"tweet-%s","sortIndex":"1900000000000000000","content":{"entryType":"TimelineTimelineItem","itemContent":{"itemType":"TimelineTweet","tweet_results":{"result":%s}}}}`, id, result)
}

func twitterTestModuleItem(id, result string) string {
	return fmt.Sprintf(`{"entryId":"profile-photo-grid-1-tweet-%s","item":{"itemContent":{"itemType":"TimelineTweet","tweet_results":{"result":%s}}}}`, id, result)
}

func twitterTestFeed(instructions string) string {
	return `{"data":{"user":{"result":{"__typename":"User","rest_id":"42","timeline":{"timeline":{"instructions":[` + instructions + `]}}}}}}`
}

func TestTwitterAccountMediaPagination(t *testing.T) {
	for _, limit := range []int{2, 0} {
		t.Run(fmt.Sprintf("limit-%d", limit), func(t *testing.T) {
			var operations []string
			client := twitterFixture(t, true, func(operation string, vars map[string]any) (int, string) {
				operations = append(operations, path.Base(operation))
				switch operation {
				case "AMIBMjtxEEATh4z8V9GtRg/UserByScreenName":
					if vars["screen_name"] != "Alice" {
						t.Fatalf("unexpected account request: %v", vars)
					}
					return http.StatusOK, twitterTestUser
				case "9SiNhJMRCvjdE957jGo3aQ/UserPhotoTimeline":
					if vars["userId"] != "42" || vars["includePromotedContent"] != false {
						t.Fatalf("unexpected timeline parameters: %v", vars)
					}
					switch vars["cursor"] {
					case nil:
						first := twitterTestModuleItem("201", twitterTestTweet("201", "42", twitterTestPhotoA+","+twitterTestPhotoB, ""))
						repost := twitterTestModuleItem("202", twitterTestTweet("202", "42", twitterTestPhotoA, `,"retweeted_status_result":{"result":{"rest_id":"999"}}`))
						quote := twitterTestModuleItem("203", twitterTestTweet("203", "42", twitterTestPhotoB, `,"is_quote_status":true,"quoted_status_id_str":"888"`))
						return http.StatusOK, twitterTestFeed(`{"type":"TimelineAddEntries","entries":[{"entryId":"profile-photo-grid-1","content":{"entryType":"TimelineTimelineModule","items":[` + first + `,` + repost + `,` + quote + `]}},{"entryId":"cursor-bottom-1","content":{"entryType":"TimelineTimelineCursor","cursorType":"Bottom","value":"pg+2="}}]}`)
					case "pg+2=":
						second := twitterTestModuleItem("204", twitterTestTweet("204", "42", twitterTestPhotoB, ""))
						return http.StatusOK, twitterTestFeed(`{"type":"TimelineAddToModule","moduleItems":[` + second + `]},{"type":"TimelineReplaceEntry","entry":{"entryId":"cursor-bottom-2","content":{"cursorType":"Bottom","value":"pg+2="}}}`)
					default:
						t.Fatalf("cursor was not propagated unchanged: %v", vars)
					}
				case "pPxk1XFyAcJJ28hNFCLjTA/UserVideoTimeline":
					if vars["userId"] != "42" || vars["cursor"] != nil {
						t.Fatalf("video timeline did not start independently: %v", vars)
					}
					duplicate := twitterTestEntry("201", twitterTestTweet("201", "42", twitterTestPhotoA, ""))
					video := twitterTestEntry("205", twitterTestTweet("205", "42", twitterTestVideo, ""))
					return http.StatusOK, twitterTestFeed(`{"type":"TimelineAddEntries","entries":[` + duplicate + `,` + video + `]},{"type":"TimelineTerminateTimeline","direction":"Bottom"}`)
				}
				t.Fatalf("unexpected operation: %s", operation)
				return 0, ""
			})
			var items []Item
			err := TwitterItems(context.Background(), client, Input{URL: "https://mobile.twitter.com/Alice/media?s=20", Mode: "browse", Limit: limit}, func(item Item) error {
				items = append(items, item)
				return nil
			})
			var ids []string
			for _, item := range items {
				ids = append(ids, item.ID)
			}
			wantIDs := []string{"201", "204"}
			wantOps := []string{"UserByScreenName", "UserPhotoTimeline", "UserPhotoTimeline"}
			if limit == 0 {
				wantIDs = append(wantIDs, "205")
				wantOps = append(wantOps, "UserVideoTimeline")
			}
			if err != nil || !reflect.DeepEqual(ids, wantIDs) || !reflect.DeepEqual(operations, wantOps) {
				t.Fatalf("items=%v operations=%v error=%v", ids, operations, err)
			}
			first := items[0]
			if first.Title != "Paint & ink" || first.URL != "https://x.com/alice/status/201" || first.Kind != "work" || first.Author != "Alice Art" || first.AuthorID != "42" || first.AuthorURL != "https://x.com/alice" || first.Date != "2025-03-18T09:00:00Z" || !reflect.DeepEqual(first.Tags, []string{"paint"}) || first.MediaCount != 2 || first.PreviewURL != "https://pbs.twimg.com/media/Foo?format=jpg&name=small" {
				t.Fatalf("unexpected item: %+v", first)
			}
			wantMedia := []Media{
				{URL: "https://pbs.twimg.com/media/Foo?format=jpg&name=orig", Extension: "jpg", Quality: "original", Page: 1},
				{URL: "https://pbs.twimg.com/media/Bar?format=png&name=orig", Extension: "png", Quality: "original", Page: 2},
			}
			if !reflect.DeepEqual(first.Media, wantMedia) {
				t.Fatalf("incorrect source media order: %+v", first.Media)
			}
			if limit == 0 {
				video := items[2]
				if video.PreviewURL != "https://pbs.twimg.com/ext_tw_video_thumb/204/pu/img/poster.jpg" || !reflect.DeepEqual(video.Media, []Media{{URL: "https://video.twimg.com/ext_tw_video/204/pu/vid/large.mp4", Extension: "mp4", Quality: "display", Page: 1}}) {
					t.Fatalf("unexpected video (the poster must not be downloadable): %+v", video)
				}
			}
		})
	}
}

func TestTwitterKnownPostOnlyUsesOwnSelectedMedia(t *testing.T) {
	const requested = "1902870000000000001"
	client := twitterFixture(t, true, func(operation string, vars map[string]any) (int, string) {
		if operation != "qpemjmVMoTWDvcRT43JIVQ/TweetDetail" || vars["focalTweetId"] != requested || vars["cursor"] != nil {
			t.Fatalf("unexpected detail request: %s %v", operation, vars)
		}
		reply := twitterTestEntry("199", twitterTestTweet("199", "42", twitterTestPhotoA, ""))
		tweet := twitterTestTweet(requested, "42", strings.Join([]string{twitterTestPhotoA, twitterTestUnavailablePhoto, twitterTestPhotoB}, ","), `,"quoted_status_id_str":"198","is_quote_status":true`)
		wrapper := `{"__typename":"TweetWithVisibilityResults","tweet":` + tweet + `}`
		return http.StatusOK, `{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"type":"TimelineAddEntries","entries":[` + reply + `,` + twitterTestEntry(requested, wrapper) + `,{"entryId":"cursor-bottom-more","content":{"cursorType":"Bottom","value":"not-a-post-cursor"}}]}]}}}`
	})
	var items []Item
	err := TwitterItems(context.Background(), client, Input{URL: "https://x.com/i/web/status/" + requested + "/photo/1", Mode: "download", Pages: []int{3, 2}}, func(item Item) error {
		items = append(items, item)
		return nil
	})
	if err != nil || len(items) != 1 {
		t.Fatalf("unexpected items: %+v (%v)", items, err)
	}
	item := items[0]
	if item.ID != requested || item.URL != "https://x.com/alice/status/"+requested || item.MediaCount != 3 || len(item.Media) != 1 || item.Media[0].Page != 3 || !strings.Contains(item.Media[0].URL, "Bar?format=png&name=orig") {
		t.Fatalf("other posts, thumbnails or unavailable media were used or pages were renumbered: %+v", item)
	}
}

func TestTwitterUnavailableDoesNotFallback(t *testing.T) {
	for _, tc := range []struct {
		name, target, keyword, body, want string
		session                           bool
		status, requests, wantStatus      int
	}{
		{"keyword routing", "https://x.com/search?q=explicit", "private free text", "", "keyword routing is unavailable", true, 0, 0, 0},
		{"ambiguous search", "https://x.com/search?q=art&q=extra", "", "", "one nonempty q", true, 0, 0, 0},
		{"no credentials", "https://x.com/search?q=%23art", "", "", "authorized x.com session", false, 0, 0, http.StatusUnauthorized},
		{"expired remotely", "https://x.com/search?q=%23art", "", "", "unavailable", true, http.StatusUnauthorized, 1, http.StatusUnauthorized},
		{"login redirect", "https://x.com/alice/media", "", "", "unavailable", true, http.StatusFound, 1, http.StatusUnauthorized},
		{"blocked", "https://x.com/alice/media", "", "", "unavailable", true, http.StatusForbidden, 1, http.StatusForbidden},
		{"API error", "https://x.com/alice/media", "", `{"errors":[{"code":89,"message":"fixture-session"}]}`, "did not authorize", true, http.StatusOK, 1, http.StatusUnauthorized},
		{"post missing", "https://x.com/alice/status/101", "", `{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"type":"TimelineAddEntries","entries":[{"entryId":"tombstone-101","content":{"itemContent":{"tombstoneInfo":{"text":{"text":"This post is unavailable"}}}}}]}]}}}`, "post unavailable", true, http.StatusOK, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := twitterFixture(t, tc.session, func(string, map[string]any) (int, string) {
				calls++
				if calls > tc.requests {
					t.Fatal("unexpected fallback request")
				}
				return tc.status, tc.body
			})
			err := TwitterItems(context.Background(), client, Input{URL: tc.target, Keyword: tc.keyword, Mode: "browse"}, func(Item) error {
				t.Fatal("unexpected item")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "fixture-session") || calls != tc.requests {
				t.Fatalf("calls=%d error=%v", calls, err)
			}
			var status *StatusError
			if tc.wantStatus != 0 && (!errors.As(err, &status) || status.Status != tc.wantStatus) {
				t.Fatalf("expected wrapped HTTP %d, got %v", tc.wantStatus, err)
			}
		})
	}
}

func TestTwitterCanceledBeforeRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := twitterFixture(t, true, func(string, map[string]any) (int, string) {
		t.Fatal("request sent after cancellation")
		return 0, ""
	})
	if err := TwitterItems(ctx, client, Input{URL: "https://x.com/alice/media"}, func(Item) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestTwitterExplicitSearchURLPagination(t *testing.T) {
	requestCount := 0
	client := twitterFixture(t, true, func(operation string, vars map[string]any) (int, string) {
		requestCount++
		if operation != "3fEctOs2-FvTB7_mvm1hrQ/SearchTimeline" || vars["rawQuery"] != "#猫 C++ filter:media" || vars["product"] != "Latest" || vars["querySource"] != "typed_query" {
			t.Fatalf("unexpected search request: %s %v", operation, vars)
		}
		var instructions string
		switch vars["cursor"] {
		case nil:
			instructions = `{"type":"TimelineAddEntries","entries":[{"entryId":"cursor-bottom-1","content":{"cursorType":"Bottom","value":"next+page="}}]}`
		case "next+page=":
			quote := twitterTestEntry("301", twitterTestTweet("301", "42", twitterTestPhotoA, `,"is_quote_status":true`))
			repost := twitterTestEntry("302", twitterTestTweet("302", "42", twitterTestPhotoA, `,"retweeted_status_id_str":"101"`))
			text := twitterTestEntry("303", twitterTestTweet("303", "42", "", ""))
			work := twitterTestEntry("304", twitterTestTweet("304", "42", twitterTestPhotoB, ""))
			instructions = `{"type":"TimelineAddEntries","entries":[` + quote + "," + repost + "," + text + "," + work + `,{"entryId":"cursor-bottom-2","content":{"cursorType":"Bottom","value":"another-page"}}]}`
		default:
			t.Fatalf("unexpected search continuation: %v", vars)
		}
		return http.StatusOK, `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[` + instructions + `]}}}}}`
	})
	var ids []string
	err := TwitterItems(context.Background(), client, Input{URL: "https://twitter.com/search?q=%23%E7%8C%AB+C%2B%2B+filter%3Amedia", Mode: "browse", Limit: 1}, func(item Item) error {
		ids = append(ids, item.ID)
		return nil
	})
	if err != nil || requestCount != 2 || !reflect.DeepEqual(ids, []string{"304"}) {
		t.Fatalf("search items=%v requests=%d error=%v", ids, requestCount, err)
	}
}

func TestTwitterExplicitSearchNoResults(t *testing.T) {
	client := twitterFixture(t, true, func(string, map[string]any) (int, string) {
		return http.StatusOK, `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[]}}}}}`
	})
	err := TwitterItems(context.Background(), client, Input{URL: "https://x.com/search?q=art+filter%3Amedia"}, func(Item) error {
		t.Fatal("empty search emitted a result")
		return nil
	})
	if err != nil {
		t.Fatalf("valid empty search is not an error: %v", err)
	}
}

func TestTwitterKnownPostWithoutImages(t *testing.T) {
	const hls = `{"type":"video","media_url_https":"https://pbs.twimg.com/ext_tw_video_thumb/204/pu/img/poster.jpg","video_info":{"variants":[{"content_type":"application/x-mpegURL","url":"https://video.twimg.com/ext_tw_video/204/pu/pl/playlist.m3u8"}]}}`
	for _, tc := range []struct {
		name, attachments string
		count             int
		media             []Media
	}{
		{name: "text"},
		{name: "HLS only", attachments: hls, count: 1},
		{name: "MP4 after unsupported slot", attachments: hls + "," + twitterTestVideo, count: 2, media: []Media{{URL: "https://video.twimg.com/ext_tw_video/204/pu/vid/large.mp4", Extension: "mp4", Quality: "display", Page: 2}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := twitterFixture(t, true, func(operation string, vars map[string]any) (int, string) {
				if operation != "qpemjmVMoTWDvcRT43JIVQ/TweetDetail" || vars["focalTweetId"] != "205" {
					t.Fatalf("unexpected request: %s %v", operation, vars)
				}
				entry := twitterTestEntry("205", twitterTestTweet("205", "42", tc.attachments, ""))
				return http.StatusOK, `{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"type":"TimelineAddEntries","entries":[` + entry + `]}]}}}`
			})
			var items []Item
			err := TwitterItems(context.Background(), client, Input{URL: "https://x.com/alice/status/205", Mode: "download"}, func(item Item) error {
				items = append(items, item)
				return nil
			})
			if err != nil || len(items) != 1 || items[0].MediaCount != tc.count || !reflect.DeepEqual(items[0].Media, tc.media) {
				t.Fatalf("unexpected post or downloadable media: %+v (%v)", items, err)
			}
		})
	}
}

func TestLoadJarQuotedAndInvalidNetscapeCookieValues(t *testing.T) {
	cookieFile := filepath.Join(t.TempDir(), "twitter.cookies.txt")
	content := "# Netscape HTTP Cookie File\n" +
		".x.com\tTRUE\t/\tTRUE\t2147483647\tauth_token\tfixture-session\n" +
		".x.com\tTRUE\t/\tTRUE\t2147483647\tct0\tfixture-csrf\n" +
		".x.com\tTRUE\t/\tTRUE\t2147483647\tpersonalization_id\t\"v1_abc123==\"\n" +
		".x.com\tTRUE\t/\tTRUE\t2147483647\tg_state\t{\"i_l\":0}\n" +
		".x.com\tTRUE\t/\tTRUE\t2147483647\tbad_semi\ta;b\n"
	if err := os.WriteFile(cookieFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	jar, err := loadJar(cookieFile, "twitter")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)

	var sentHeader string
	hc := &http.Client{
		Jar: jar,
		Transport: twitterTestTransport(func(req *http.Request) (*http.Response, error) {
			sentHeader = req.Header.Get("Cookie")
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}),
	}
	resp, err := hc.Get("https://x.com/i/api/graphql/test")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if logs.Len() != 0 {
		t.Fatalf("unexpected net/http log warning: %q", logs.String())
	}
	for _, want := range []string{"auth_token=fixture-session", "ct0=fixture-csrf", `personalization_id="v1_abc123=="`} {
		if !strings.Contains(sentHeader, want) {
			t.Fatalf("Cookie header %q missing %q", sentHeader, want)
		}
	}
	for _, unwanted := range []string{"g_state", "bad_semi"} {
		if strings.Contains(sentHeader, unwanted) {
			t.Fatalf("Cookie header %q should omit invalid cookie %q", sentHeader, unwanted)
		}
	}
}
