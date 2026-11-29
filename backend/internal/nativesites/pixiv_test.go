package nativesites

import (
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ldos/backend/internal/pixivauth"
)

func pixivTestResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{Request: r, StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func pixivTestCollect(ctx context.Context, client *Client, in Input) ([]Item, error) {
	var items []Item
	err := PixivItems(ctx, client, in, func(item Item) error {
		items = append(items, item)
		return nil
	})
	return items, err
}

func TestPixivWebPagesAndFallback(t *testing.T) {
	const prefix = "https://i.pximg.net/"
	const date = "img/2025/04/07/03/02/01/904_p"
	const detail = `{"error":false,"body":{"id":"904","illustTitle":"Manga","illustType":1,"userId":"42","userName":"Pixiv Artist","createDate":"2025-04-07T03:02:01+09:00","pageCount":5,"tags":{"tags":[{"tag":"猫"}]},"urls":{"original":"https://i.pximg.net/img-original/img/2025/04/07/03/02/01/904_p0.png"}}}`
	pages := fmt.Sprintf(`{"error":false,"body":[{"urls":{"original":"%[1]simg-original/%[2]s0.png"}},{"urls":{"original":"%[1]simg-original/%[2]s1.jpg"}},{"urls":{"regular":"%[1]simg-master/%[2]s2_master1200.jpg"}},{"urls":{"small":"%[1]sc/250x250_80_a2/img-master/%[2]s3_square1200.jpg"}},{"urls":{"original":"https://i.pximg.net.evil.test/img-original/%[2]s4.jpg","regular":"%[1]simg-master/%[2]s4_master1200.jpg"}}]}`, prefix, date)
	cookieFile := filepath.Join(t.TempDir(), "pixiv.cookies.txt")
	if err := os.WriteFile(cookieFile, []byte("# Netscape HTTP Cookie File\n#HttpOnly_.pixiv.net\tTRUE\t/\tTRUE\t0\tPHPSESSID\tfixture-session\n"), 0600); err != nil {
		t.Fatal(err)
	}
	jar, err := loadJar(cookieFile, "pixiv")
	if err != nil {
		t.Fatal(err)
	}
	var gotPaths []string
	client := &Client{HTTP: &http.Client{Jar: jar, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotPaths = append(gotPaths, r.Method+" "+r.URL.Path)
		switch r.URL.Host {
		case "www.pixiv.net":
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "PHPSESSID=fixture-session" || r.Header.Get("Referer") != "https://www.pixiv.net/artworks/904" {
				t.Fatal("incorrect web credential or referer scope")
			}
			switch r.URL.Path {
			case "/ajax/illust/904":
				return pixivTestResponse(r, 200, detail), nil
			case "/ajax/illust/904/pages":
				return pixivTestResponse(r, 200, pages), nil
			}
		case "i.pximg.net":
			if r.Method != http.MethodHead || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "https://www.pixiv.net/" {
				t.Fatal("incorrect original probe or CDN credential scope")
			}
			if strings.HasSuffix(r.URL.Path, "_p0.png") {
				return pixivTestResponse(r, 200, ""), nil
			}
			return pixivTestResponse(r, 404, ""), nil
		}
		t.Fatalf("unexpected Pixiv request: %s %s", r.Method, r.URL)
		return nil, nil
	})}}
	in := Input{URL: "http://pixiv.net/en/i/904/?utm=test", Mode: "download", Pages: []int{5, 3, 2, 1, 4}, CookiesFile: cookieFile}
	items, err := pixivTestCollect(t.Context(), client, in)
	if err != nil || len(items) != 1 {
		t.Fatalf("Pixiv result: %v, %v", items, err)
	}
	item := items[0]
	if item.URL != "https://www.pixiv.net/artworks/904" || item.AuthorURL != "https://www.pixiv.net/users/42/artworks" || item.MediaCount != 5 ||
		item.Kind != "work" || item.Title != "Manga" || item.Date != "2025-04-07T03:02:01+09:00" || !slices.Equal(item.Tags, []string{"猫"}) {
		t.Fatalf("incorrect Pixiv item: %+v", item)
	}
	want := []struct{ suffix, ext, quality string }{
		{"img-original/" + date + "0.png", "png", "original"},
		{"img-master/" + date + "1_master1200.jpg", "jpg", "display"},
		{"img-master/" + date + "2_master1200.jpg", "jpg", "display"},
	}
	if len(item.Media) != len(want) {
		t.Fatalf("media: %+v", item.Media)
	}
	for i, media := range item.Media {
		if media.Page != i+1 || media.URL != prefix+want[i].suffix || media.Extension != want[i].ext || media.Quality != want[i].quality ||
			len(media.Headers) != 1 || media.Headers.Get("Referer") != "https://www.pixiv.net/" {
			t.Fatalf("page %d: %+v", i+1, media)
		}
	}
	gotPaths = nil
	in.Mode, in.Pages = "browse", []int{2}
	items, err = pixivTestCollect(t.Context(), client, in)
	if err != nil || len(items) != 1 || len(items[0].Media) != 0 || items[0].PreviewURL != prefix+"img-master/"+date+"0_master1200.jpg" ||
		!slices.Equal(gotPaths, []string{"GET /ajax/illust/904"}) {
		t.Fatalf("browse: %v, %v; requests: %v", items, err, gotPaths)
	}
	gotPaths = nil
	in.Mode = "download"
	items, err = pixivTestCollect(t.Context(), client, in)
	if err != nil || len(items) != 1 || len(items[0].Media) != 1 || items[0].Media[0].Page != 2 ||
		!slices.Equal(gotPaths, []string{"GET /ajax/illust/904", "GET /ajax/illust/904/pages", "HEAD /img-original/" + date + "1.jpg"}) {
		t.Fatalf("selected page: %v, %v; requests: %v", items, err, gotPaths)
	}
}

func TestPixivOAuthCacheAndArtistPagination(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cache.sqlite3")
	cache, err := pixivauth.NewCache(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.SaveToken(t.Context(), "fixture-refresh"); err != nil {
		t.Fatal(err)
	}
	const comic = `{"id":904,"title":"Manga","type":"manga","user":{"id":42,"name":"Pixiv Artist"},"page_count":2,"visible":true,"tags":[{"name":"manga"}],"meta_pages":[{"image_urls":{"original":"https://i.pximg.net/img-original/img/2025/04/07/03/02/01/904_p0.png"}},{"image_urls":{"original":"https://i.pximg.net/img-original/img/2025/04/07/03/02/01/904_p1.jpg"}}]}`
	const animation = `{"id":901,"type":"ugoira","page_count":1,"user":{"id":42}}`
	const locked = `{"id":900,"type":"illust","page_count":4,"visible":false,"user":{"id":42},"meta_single_page":{"original_image_url":"https://s.pximg.net/common/images/limit_mypixiv_360.png"}}`
	var tokenRequests, listRequests int
	client := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "oauth.secure.pixiv.net/auth/token":
			tokenRequests++
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			stamp := r.Header.Get("X-Client-Time")
			wantHash := fmt.Sprintf("%x", md5.Sum([]byte(stamp+pixivClientHashSecret)))
			if r.Method != http.MethodPost || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "fixture-refresh" ||
				r.Header.Get("Authorization") != "" || stamp == "" || r.Header.Get("X-Client-Hash") != wantHash {
				t.Fatal("wrong refresh request")
			}
			return pixivTestResponse(r, 200, `{"response":{"access_token":"fixture-access","expires_in":3600,"refresh_token":"fixture-refresh"}}`), nil
		case "app-api.pixiv.net/v1/user/illusts":
			listRequests++
			if r.Header.Get("Authorization") != "Bearer fixture-access" || r.URL.Query().Get("user_id") != "42" || r.Header.Get("Cookie") != "" {
				t.Fatal("wrong app request")
			}
			if r.URL.Query().Get("offset") == "" {
				return pixivTestResponse(r, 200, `{"illusts":[`+comic+`],"next_url":"https://app-api.pixiv.net/v1/user/illusts?user_id=42&offset=30"}`), nil
			}
			if r.URL.Query().Get("offset") == "30" {
				return pixivTestResponse(r, 200, `{"illusts":[`+comic+","+animation+","+locked+`],"next_url":null}`), nil
			}
		}
		t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		return nil, nil
	})}}
	items, err := pixivTestCollect(t.Context(), client, Input{URL: "https://www.pixiv.net/users/42/artworks", Mode: "browse", Limit: 3, CacheFile: file})
	if err != nil || len(items) != 3 || tokenRequests != 1 || listRequests != 2 {
		t.Fatalf("artist browse: %v, %v; requests: OAuth %d, app %d", items, err, tokenRequests, listRequests)
	}
	if items[0].ID != "904" || items[0].MediaCount != 2 || !strings.HasSuffix(items[0].PreviewURL, "904_p0_master1200.jpg") ||
		items[1].ID != "901" || items[1].MediaCount != 1 || items[1].Restricted || items[2].ID != "900" || items[2].MediaCount != 0 || !items[2].Restricted || items[2].PreviewURL != "" {
		t.Fatalf("unexpected artist work projection: %v", items)
	}
}

func TestPixivWebArtistAndExistingSearch(t *testing.T) {
	var calls []string
	client := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Path)
		if r.URL.Host != "www.pixiv.net" || r.Method != http.MethodGet {
			t.Fatalf("unexpected host or method: %v", r)
		}
		switch r.URL.Path {
		case "/ajax/user/42/profile/all":
			return pixivTestResponse(r, 200, `{"error":false,"body":{"illusts":{"9":null,"900":null},"manga":{"1000":null,"900":null}}}`), nil
		case "/ajax/user/42/profile/illusts":
			if !slices.Equal(r.URL.Query()["ids[]"], []string{"1000", "900"}) || r.URL.Query().Get("work_category") != "illustManga" {
				t.Fatalf("wrong browse prefix: %s", r.URL.RawQuery)
			}
			return pixivTestResponse(r, 200, `{"error":false,"body":{"works":{"900":{"id":"900","userId":"42","pageCount":1},"1000":{"id":"1000","userId":"42","pageCount":4,"illustType":1}}}}`), nil
		case "/ajax/search/artworks/猫 C++":
			q := r.URL.Query()
			if q.Get("word") != "猫 C++" || q.Get("s_mode") != "s_tag" || q.Get("order") != "date_d" || q.Get("token") != "" {
				t.Fatal("noncanonical search")
			}
			switch q.Get("p") {
			case "1":
				return pixivTestResponse(r, 200, `{"error":false,"body":{"illustManga":{"data":[{"isAdContainer":true},{"id":"904","title":"Manga","userId":"42","pageCount":3}],"lastPage":2}}}`), nil
			case "2":
				return pixivTestResponse(r, 200, `{"error":false,"body":{"illustManga":{"data":[{"illustId":"901","illustTitle":"Animation","userId":"42","illustType":2,"pageCount":1}],"lastPage":2}}}`), nil
			}
		}
		t.Fatalf("unexpected request: %s", r.URL)
		return nil, nil
	})}}
	works, err := pixivTestCollect(t.Context(), client, Input{URL: "https://pixiv.net/en/users/42", Mode: "browse", Limit: 2})
	if err != nil || len(works) != 2 || works[0].ID != "1000" || works[1].ID != "900" || len(calls) != 2 {
		t.Fatalf("artist prefix: %v, %v; %v", works, err, calls)
	}
	calls = nil
	works, err = pixivTestCollect(t.Context(), client, Input{URL: "https://pixiv.net/search.php?word=%E7%8C%AB+C%2B%2B&token=ignored", Mode: "browse"})
	if err != nil || len(works) != 2 || works[0].ID != "904" || works[1].ID != "901" || works[1].Title != "Animation" || len(calls) != 2 {
		t.Fatalf("existing search: %v, %v; %v", works, err, calls)
	}
	if err := PixivItems(t.Context(), client, Input{Keyword: "猫"}, func(Item) error { return nil }); !errors.Is(err, pixivErrTarget) {
		t.Fatalf("keyword alone enabled discovery: %v", err)
	}
}

func TestPixivCDNDenialAndAnimation(t *testing.T) {
	client := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "www.pixiv.net/ajax/illust/904":
			return pixivTestResponse(r, 200, `{"error":false,"body":{"id":"904","pageCount":1,"urls":{"original":"https://i.pximg.net/img-original/img/2025/04/07/03/02/01/904_p0.jpg","regular":"https://i.pximg.net/img-master/img/2025/04/07/03/02/01/904_p0_master1200.jpg"}}}`), nil
		case "www.pixiv.net/ajax/illust/901":
			return pixivTestResponse(r, 200, `{"error":false,"body":{"id":"901","pageCount":1,"illustType":2,"urls":{"original":"https://i.pximg.net/img-original/img/2025/04/07/03/02/01/901_ugoira0.jpg"}}}`), nil
		case "www.pixiv.net/ajax/illust/902":
			return pixivTestResponse(r, 200, `{"error":false,"body":{"id":"902","pageCount":4,"isMasked":true}}`), nil
		case "i.pximg.net/img-original/img/2025/04/07/03/02/01/904_p0.jpg":
			return pixivTestResponse(r, 403, ""), nil
		}
		t.Fatalf("unexpected fallback or archive request: %s", r.URL)
		return nil, nil
	})}}
	in := Input{URL: "https://www.pixiv.net/artworks/904", Mode: "download"}
	items, err := pixivTestCollect(t.Context(), client, in)
	var status *StatusError
	if !errors.As(err, &status) || status.Status != 403 || len(items) != 0 {
		t.Fatalf("CDN rejection did not stop the work: %v, %v", items, err)
	}
	in.URL = "https://www.pixiv.net/artworks/901"
	items, err = pixivTestCollect(t.Context(), client, in)
	if err != nil || len(items) != 1 || len(items[0].Media) != 1 || items[0].Media[0].Extension != "zip" || items[0].Media[0].URL != "" {
		t.Fatalf("animation should only report a skip marker: %v, %v", items, err)
	}
	in.URL, in.Mode = "https://www.pixiv.net/artworks/902", "browse"
	items, err = pixivTestCollect(t.Context(), client, in)
	if err != nil || len(items) != 1 || !items[0].Restricted || items[0].MediaCount != 0 || items[0].PreviewURL != "" {
		t.Fatalf("masked work should keep metadata without a downloadable image: %v, %v", items, err)
	}
}

func TestPixivYAMLCredentialPrecedence(t *testing.T) {
	config := filepath.Join(t.TempDir(), "pixiv.yaml")
	if err := os.WriteFile(config, []byte(`extractor:
  username: global-fixture
  pixiv:
    username: pixiv-fixture
    refresh-token: cache
    client-id: fixture-id
    work:
      refresh-token: fixture-refresh
`), 0600); err != nil {
		t.Fatal(err)
	}
	work, err := pixivLoadConfig(Input{ConfigFile: config}, "work")
	if err != nil || work.username != "pixiv-fixture" || work.refresh != "fixture-refresh" || work.clientID != "fixture-id" {
		t.Fatal("Pixiv work authorization did not load from YAML")
	}
	artist, err := pixivLoadConfig(Input{ConfigFile: config}, "artist")
	if err != nil || artist.refresh != "cache" {
		t.Fatal("work-only authorization applied to artist listing")
	}
}

func TestPixivSecretRedirectAndCanceledContext(t *testing.T) {
	config := filepath.Join(t.TempDir(), "pixiv.json")
	if err := os.WriteFile(config, []byte(`{"extractor":{"pixiv":{"refresh-token":"fixture-override"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != pixivTokenURL {
			t.Fatal("OAuth redirect was followed")
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("refresh_token") != "fixture-override" {
			t.Fatal("missing config refresh token")
		}
		resp := pixivTestResponse(r, 307, "")
		resp.Header.Set("Location", "https://i.pximg.net/")
		return resp, nil
	})}}
	in := Input{URL: "https://pixiv.net/artworks/904", Mode: "browse", ConfigFile: config}
	_, err := pixivTestCollect(t.Context(), client, in)
	var status *StatusError
	if !errors.As(err, &status) || status.Status != 307 || strings.Contains(err.Error(), "fixture-override") || calls != 1 {
		t.Fatalf("redirect returned %v after %d requests", err, calls)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := pixivTestCollect(ctx, client, in); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancellation returned %v after %d requests", err, calls)
	}
}
