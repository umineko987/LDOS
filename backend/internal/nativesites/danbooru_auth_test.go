package nativesites

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestDanbooruHeadersManagedCredentialPrecedence(t *testing.T) {
	t.Setenv("GDL_WORKER_USERNAME", "ambient")
	t.Setenv("GDL_WORKER_PASSWORD", "ambient-key")
	for _, tc := range []struct{ name, data string }{
		{"config.json", `{"extractor":{"username":"outer","password":"outer-key","danbooru":{"username":"site","password":"site-key","tag":{"username":"fixture","password":"fixture-key"}}}}`},
		{"config.yaml", "extractor:\n  danbooru:\n    username: fixture\n    password: fixture-key\n"},
		{"config.toml", "[extractor.danbooru]\nusername = 'fixture'\npassword = \"fixture-key\" # comment\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{URL: danbooruRoot + "/posts?tags=fixture", ConfigFile: danbooruTestFile(t, tc.name, tc.data)}
			h, err := DanbooruHeaders(in)
			if err != nil {
				t.Fatal(err)
			}
			if user, key, ok := (&http.Request{Header: h}).BasicAuth(); !ok || user != "fixture" || key != "fixture-key" {
				t.Fatal("expected explicit config credentials")
			}
			t.Setenv("GDL_CREDENTIAL_TEAM_ACCOUNT_USERNAME", "managed")
			t.Setenv("GDL_CREDENTIAL_TEAM_ACCOUNT_PASSWORD", "managed-key")
			in.CredentialsRef = "team-account"
			h, err = DanbooruHeaders(in)
			if err != nil {
				t.Fatal(err)
			}
			if user, key, ok := (&http.Request{Header: h}).BasicAuth(); !ok || user != "managed" || key != "managed-key" {
				t.Fatal("expected managed credential override")
			}
		})
	}
	if h, err := DanbooruHeaders(Input{}); err != nil || len(h) != 0 {
		t.Fatalf("ambient auth: %v", err)
	}
}

func TestDanbooruHeadersAPICookieScope(t *testing.T) {
	cookie := danbooruTestFile(t, "cookies.txt", "# Netscape HTTP Cookie File\n"+
		"#HttpOnly_danbooru.donmai.us\tFALSE\t/artists.json\tTRUE\t2147483647\tartist\tfixture-artist\n"+
		".donmai.us\tTRUE\t/posts.json\tTRUE\t2147483647\tpost\tfixture-post\n"+
		"danbooru.donmai.us\tFALSE\t/artists\tTRUE\t2147483647\tpath\twrong\n"+
		"danbooru.donmai.us\tFALSE\t/\tTRUE\t1\texpired\twrong\n"+
		"cdn.donmai.us\tFALSE\t/\tTRUE\t2147483647\tcdn\twrong\n")
	config := danbooruTestFile(t, "config.json", `{"extractor":{"danbooru":{"cookies":{"session":"fixture-config"},"artist-search":{"headers":{"X-Category":"artist"}}}}}`)
	for _, tc := range []struct{ target, cookie, category string }{
		{"/artists?search%5Bany_name_matches%5D=fixture", "artist=fixture-artist", "artist"},
		{"/posts?tags=fixture", "post=fixture-post", ""},
	} {
		h, err := DanbooruHeaders(Input{URL: danbooruRoot + tc.target, ConfigFile: config, CookiesFile: cookie})
		if err != nil || h.Get("Cookie") != tc.cookie || h.Get("X-Category") != tc.category {
			t.Fatalf("incorrect API cookie scope for %s: %v", tc.target, err)
		}
	}
	if h, err := DanbooruHeaders(Input{URL: danbooruRoot + "/posts?tags=fixture", ConfigFile: config}); err != nil || h.Get("Cookie") != "session=fixture-config" {
		t.Fatalf("incorrect inline cookie config: %v", err)
	}
	for _, target := range []string{"https://cdn.donmai.us/posts?tags=fixture", "https://danbooru.donmai.us.invalid/posts?tags=fixture", "http://danbooru.donmai.us/posts?tags=fixture"} {
		if h, err := DanbooruHeaders(Input{URL: target, CookiesFile: cookie}); err == nil || len(h) != 0 {
			t.Fatal("auth must only be available for the canonical HTTPS host")
		}
	}
}

func TestDanbooruSessionAndAPIKeyAreMutuallyExclusive(t *testing.T) {
	for _, tc := range []struct {
		name, config, wantCookie string
		basic                    bool
	}{
		{"cookie only", `{"cookies":{"_danbooru2_session":"browser"}}`, "_danbooru2_session=browser", false},
		{"key and session only", `{"username":"a","password":"key","cookies":{"_danbooru2_session":"browser"}}`, "", true},
		{"inline cookies", `{"username":"a","password":"key","cookies":{"_danbooru2_session":"browser","lang":"en"}}`, "lang=en", true},
		{"explicit header", `{"headers":{"Authorization":"basic YTprZXk=","Cookie":"lang=en; _danbooru2_session=one; other_session=a=b; _danbooru2_session=two"}}`, "lang=en; other_session=a=b", true},
		{"explicit header overrides jar", `{"username":"a","password":"key","cookies":{"ignored":"yes"},"headers":{"Cookie":"_danbooru2_session=browser"}}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := DanbooruHeaders(Input{URL: danbooruRoot + "/posts?tags=art", ConfigFile: danbooruTestFile(t, "config.json", tc.config)})
			_, _, basic := (&http.Request{Header: h}).BasicAuth()
			if err != nil || basic != tc.basic || h.Get("Cookie") != tc.wantCookie || (len(h.Values("Cookie")) != 0) != (tc.wantCookie != "") {
				t.Fatalf("incorrect API authentication: basic=%v, cookies=%q, err=%v", basic, h.Get("Cookie"), err)
			}
		})
	}
}

func TestDanbooruHeadersRejectCredentialDowngrade(t *testing.T) {
	for _, tc := range []struct{ name, config string }{
		{"username only", `{"extractor":{"danbooru":{"username":"private-secret"}}}`},
		{"password only", `{"extractor":{"danbooru":{"password":"private-secret"}}}`},
		{"cookie rotation", `{"extractor":{"danbooru":{"cookies":["firefox","private-secret"]}}}`},
		{"missing cookie file", `{"extractor":{"danbooru":{"cookies":"/private-secret"}}}`},
		{"header injection", `{"extractor":{"danbooru":{"headers":{"Authorization":"private-secret\r\ninvalid"}}}}`},
		{"malformed JSON", `{"private-secret":invalid-json}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := DanbooruHeaders(Input{ConfigFile: danbooruTestFile(t, "config.json", tc.config)})
			if err == nil || len(h) != 0 || strings.Contains(err.Error(), "private-secret") {
				t.Fatal("unsafe credential resolution")
			}
		})
	}
	cookie := danbooruTestFile(t, "cookies.txt", "# Netscape HTTP Cookie File\ndanbooru.donmai.us\tFALSE\t/\tTRUE\t1\tsession\texpired\n")
	if h, err := DanbooruHeaders(Input{CookiesFile: cookie}); !errors.Is(err, danbooruErrCookies) || len(h) != 0 {
		t.Fatalf("expired cookie silently downgraded: %v", err)
	}
	if h, err := DanbooruHeaders(Input{CredentialsRef: "danbooru_missing_fixture_ref"}); !errors.Is(err, danbooruErrCredentials) || len(h) != 0 {
		t.Fatalf("missing reference silently downgraded: %v", err)
	}
}
