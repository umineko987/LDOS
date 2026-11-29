//go:build linux

package authbrowser

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseCookiesInputFormats(t *testing.T) {
	now := time.Unix(1700000000, 0)

	t.Run("netscape with HttpOnly and domain dot normalization", func(t *testing.T) {
		raw := strings.Join([]string{
			"# Netscape HTTP Cookie File",
			"#HttpOnly_.x.com\tTRUE\t/\tTRUE\t1800000000\tauth_token\tsecret_auth",
			"x.com\tTRUE\t/\tTRUE\t1800000000\tct0\tsecret_ct0",
			".unrelated.example\tTRUE\t/\tTRUE\t1800000000\tother\tignored",
		}, "\n")
		cookies, missing, err := ParseCookiesInput("twitter", raw, now)
		if err != nil || len(missing) != 0 || len(cookies) != 2 {
			t.Fatalf("got %+v, missing=%v, err=%v", cookies, missing, err)
		}
		exported := string(Netscape(cookies))
		if !strings.Contains(exported, ".x.com\tTRUE\t/\tTRUE\t1800000000\tauth_token\tsecret_auth") {
			t.Fatalf("unexpected Netscape export:\n%s", exported)
		}
	})

	t.Run("cookie-editor JSON with millisecond expiration and EH mirroring", func(t *testing.T) {
		raw := `[
			{"domain": "e-hentai.org", "hostOnly": false, "path": "/", "name": "ipb_member_id", "value": "42", "secure": true, "expirationDate": 1800000000000},
			{"domain": ".e-hentai.org", "path": "/", "name": "ipb_pass_hash", "value": "abcdef", "secure": true, "expirationDate": 1800000000}
		]`
		cookies, missing, err := ParseCookiesInput("exhentai", raw, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(missing) != 1 || missing[0] != "igneous" {
			t.Fatalf("expected missing=[igneous], got %v", missing)
		}
		if len(cookies) != 4 {
			t.Fatalf("expected mirrored .e-hentai.org and .exhentai.org cookies, got %+v", cookies)
		}
	})

	t.Run("Cookie header string", func(t *testing.T) {
		raw := "Cookie: ipb_member_id=99; ipb_pass_hash=hash99; igneous=ig99"
		cookies, missing, err := ParseCookiesInput("exhentai", raw, now)
		if err != nil || len(missing) != 0 {
			t.Fatalf("header import failed: missing=%v, err=%v", missing, err)
		}
		if len(cookies) != 6 {
			t.Fatalf("expected 6 cookies (3 on .e-hentai.org + 3 on .exhentai.org), got %d: %+v", len(cookies), cookies)
		}
	})

	t.Run("rejects missing required and malformed inputs", func(t *testing.T) {
		if _, _, err := ParseCookiesInput("twitter", "Cookie: ct0=only_csrf", now); !errors.Is(err, ErrMissingRequired) {
			t.Fatalf("expected ErrMissingRequired, got %v", err)
		}
		for _, bad := range []string{"", "   ", "not-a-cookie-pair", `[{"broken":`, "Cookie: =emptyname"} {
			if _, _, err := ParseCookiesInput("twitter", bad, now); !errors.Is(err, ErrInvalidImport) {
				t.Fatalf("ParseCookiesInput(%q) = %v, want ErrInvalidImport", bad, err)
			}
		}
		// Control characters in values are rejected by safeCookie before satisfying required names.
		if _, _, err := ParseCookiesInput("twitter", "auth_token=bad\x00val; ct0=ok", now); !errors.Is(err, ErrMissingRequired) {
			t.Fatalf("expected control-char cookie to be filtered out, got %v", err)
		}
	})
}
