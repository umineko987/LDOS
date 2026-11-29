//go:build linux

package authbrowser

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFirefoxDiscovery(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"firefox", "firefox-esr", "chromium"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0700); err != nil {
			t.Fatal(err)
		}
		if name != "chromium" {
			if got, family, err := Discover(path); got != path || family != "Firefox" || err != nil {
				t.Fatalf("Discover(%s) = %s, %s, %v", name, got, family, err)
			}
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("GDL_BACKEND_CHROME", "")
	if _, family, err := Discover(""); family != "Chromium" || err != nil {
		t.Fatalf("existing browser priority changed: %s, %v", family, err)
	}
}

func TestFirefoxLaunchOmitsRemoteDebuggingAndWritesUserJS(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "firefox-args.txt")
	fakeFF := filepath.Join(dir, "firefox")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\nsleep 10\n"
	if err := os.WriteFile(fakeFF, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	profileRoot := filepath.Join(t.TempDir(), "shared")
	b := New(profileRoot)
	t.Cleanup(func() { _ = b.Stop() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.Ensure(ctx, fakeFF, "socks5h://user:secret@127.0.0.1:1080"); err != nil {
		t.Fatal(err)
	}
	if !b.Unmanaged() {
		t.Fatal("expected Firefox to run in unmanaged mode")
	}
	userJS, err := os.ReadFile(filepath.Join(profileRoot, "firefox", "user.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(userJS), `user_pref("network.proxy.type", 2);`) || strings.Contains(string(userJS), "secret") {
		t.Fatalf("unexpected proxied user.js: %s", userJS)
	}

	if _, err := b.Open(ctx, "https://x.com/i/flow/login"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var recorded string
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(argsFile); err == nil && len(raw) > 0 {
			recorded = string(raw)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if recorded == "" {
		t.Fatal("fake Firefox did not record arguments")
	}
	if strings.Contains(recorded, "remote-debugging") || strings.Contains(recorded, "marionette") {
		t.Fatalf("Firefox launched with remote-control flags: %s", recorded)
	}
	if !strings.Contains(recorded, "--no-remote") || !strings.Contains(recorded, "--new-instance") || !strings.Contains(recorded, "https://x.com/i/flow/login") {
		t.Fatalf("unexpected Firefox argv: %s", recorded)
	}

	// Switching back to direct explicitly resets network.proxy.type to 0.
	if err := b.Ensure(ctx, fakeFF, ""); err != nil {
		t.Fatal(err)
	}
	directJS, err := os.ReadFile(filepath.Join(profileRoot, "firefox", "user.js"))
	if err != nil || !strings.Contains(string(directJS), `user_pref("network.proxy.type", 0);`) {
		t.Fatalf("direct user.js did not reset proxy: %s, %v", directJS, err)
	}
}

func TestFirefoxSQLiteCookiesAndCrossDomainMirroring(t *testing.T) {
	profileDir := filepath.Join(t.TempDir(), "firefox")
	if err := prepareProfile(profileDir); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(profileDir, "cookies.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE moz_cookies (
			id INTEGER PRIMARY KEY,
			originAttributes TEXT NOT NULL DEFAULT '',
			name TEXT,
			value TEXT,
			host TEXT,
			path TEXT,
			expiry INTEGER,
			isSecure INTEGER
		);
	`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	futureSec := time.Now().Add(24 * time.Hour).Unix()
	futureMillis := time.Now().Add(48 * time.Hour).UnixMilli()
	_, err = db.Exec(`
		INSERT INTO moz_cookies (originAttributes, name, value, host, path, expiry, isSecure) VALUES
		('', 'ipb_member_id', '12345', '.e-hentai.org', '/', ?, 1),
		('', 'ipb_pass_hash', 'hashval', '.e-hentai.org', '/', ?, 1),
		('^partitionKey=(https,other.example)', 'ipb_member_id', 'partitioned', '.e-hentai.org', '/', ?, 1),
		('', 'unrelated', 'skip', '.example.com', '/', ?, 1);
	`, futureSec, futureMillis, futureSec, futureSec)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}

	cookies, err := readFirefoxProfileCookies(context.Background(), profileDir, "exhentai")
	if err != nil {
		t.Fatal(err)
	}
	if len(cookies) != 4 {
		t.Fatalf("expected 4 mirrored cookies (.e-hentai.org + .exhentai.org), got %d: %+v", len(cookies), cookies)
	}
	for _, c := range cookies {
		if c.Value == "partitioned" || c.Name == "unrelated" {
			t.Fatalf("unexpected cookie retained: %+v", c)
		}
		if c.Expires <= float64(time.Now().Unix()) || c.Expires > 1e11 {
			t.Fatalf("cookie expiry was not normalized to Unix seconds: %+v", c)
		}
	}

	// Symlinked cookies.sqlite must fail closed.
	symlinkProfile := filepath.Join(t.TempDir(), "symlinked")
	if err := prepareProfile(symlinkProfile); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dbPath, filepath.Join(symlinkProfile, "cookies.sqlite")); err != nil {
		t.Fatal(err)
	}
	if _, err := readFirefoxProfileCookies(context.Background(), symlinkProfile, "exhentai"); !errors.Is(err, ErrProfile) {
		t.Fatalf("symlinked cookies.sqlite error = %v, want ErrProfile", err)
	}
}

func TestFirefoxPixivCallbackHelperAndWindowClose(t *testing.T) {
	const callback = "pixiv://account/login?code=PKCE_CODE_1&state=PKCE_STATE_1"
	dir := t.TempDir()

	// 1. Test callback helper delivery.
	deliverFF := filepath.Join(dir, "firefox")
	deliverScript := "#!/bin/sh\nprintf '%s' '" + callback + "' > \"$LDOS_PIXIV_CALLBACK_FILE\"\nsleep 5\n"
	if err := os.WriteFile(deliverFF, []byte(deliverScript), 0700); err != nil {
		t.Fatal(err)
	}
	b := New(filepath.Join(t.TempDir(), "shared"))
	t.Cleanup(func() { _ = b.Stop() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.Ensure(ctx, deliverFF, ""); err != nil {
		t.Fatal(err)
	}
	target, err := b.Open(ctx, "about:blank")
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.CapturePixiv(ctx, target, "https://app-api.pixiv.net/web/v1/login?client=pixiv-android")
	if err != nil || got != callback {
		t.Fatalf("CapturePixiv = %q, %v", got, err)
	}
	handlersRaw, err := os.ReadFile(filepath.Join(b.profileDir, "firefox", "handlers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var handlers map[string]any
	if json.Unmarshal(handlersRaw, &handlers) != nil || handlers["schemes"] == nil {
		t.Fatalf("invalid handlers.json: %s", handlersRaw)
	}

	// 2. Test MaybeHandleCallbackHelper directly.
	cbDir := filepath.Join(t.TempDir(), "cb")
	if err := prepareProfile(cbDir); err != nil {
		t.Fatal(err)
	}
	cbFile := filepath.Join(cbDir, "callback")
	handled, err := MaybeHandleCallbackHelper([]string{callback}, func(k string) string {
		if k == PixivCallbackEnv {
			return cbFile
		}
		return ""
	})
	if !handled || err != nil {
		t.Fatalf("MaybeHandleCallbackHelper = %v, %v", handled, err)
	}
	written, err := os.ReadFile(cbFile)
	if err != nil || string(written) != callback {
		t.Fatalf("callback file = %q, %v", written, err)
	}

	// 3. Test user closing Firefox window without completing Pixiv login.
	exitFF := filepath.Join(t.TempDir(), "firefox")
	if err := os.WriteFile(exitFF, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	b2 := New(filepath.Join(t.TempDir(), "shared2"))
	t.Cleanup(func() { _ = b2.Stop() })
	if err := b2.Ensure(ctx, exitFF, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.CapturePixiv(ctx, "firefox", "https://app-api.pixiv.net/web/v1/login"); !errors.Is(err, ErrWindowClosed) {
		t.Fatalf("expected ErrWindowClosed on early exit, got %v", err)
	}
}

// Opt in with LDOS_TEST_FIREFOX=/usr/bin/firefox. Verifies that real Firefox runs
// with navigator.webdriver === false (no remote control) and flushes cookies.sqlite on Stop.
func TestFirefoxLocalLogin(t *testing.T) {
	executable := os.Getenv("LDOS_TEST_FIREFOX")
	if executable == "" {
		t.Skip("set LDOS_TEST_FIREFOX to a Firefox executable")
	}
	t.Setenv("MOZ_HEADLESS", "1")
	t.Setenv("HOME", t.TempDir())

	webdriverCh := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "x.com" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/done" {
			select {
			case webdriverCh <- r.URL.Query().Get("webdriver"):
			default:
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "auth_token", Value: "tok123", Domain: "x.com", Path: "/", MaxAge: 3600, HttpOnly: true})
		http.SetCookie(w, &http.Cookie{Name: "ct0", Value: "csrf456", Domain: "x.com", Path: "/", MaxAge: 3600})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><script>fetch("http://x.com/done?webdriver=" + String(navigator.webdriver));</script>`))
	}))
	defer proxy.Close()

	b := New(filepath.Join(t.TempDir(), "shared"))
	t.Cleanup(func() { _ = b.Stop() })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	if err := b.Ensure(ctx, executable, proxy.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Open(ctx, "http://x.com/"); err != nil {
		t.Fatal(err)
	}
	select {
	case wd := <-webdriverCh:
		if wd != "false" {
			t.Fatalf("navigator.webdriver = %q, want \"false\" (no remote control)", wd)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for headless Firefox page load")
	}

	// Wait for Firefox's async CookiePersistentStorage writer to flush to cookies.sqlite-wal.
	for {
		live, err := b.Cookies(ctx, "twitter")
		if err != nil {
			t.Fatal(err)
		}
		if len(live) >= 2 {
			break
		}
		if err := pause(ctx, 100*time.Millisecond); err != nil {
			t.Fatal("Firefox did not flush cookies to cookies.sqlite-wal", err)
		}
	}

	if err := b.Stop(); err != nil || b.Running() {
		t.Fatalf("browser did not stop cleanly: %v", err)
	}
	cookies, err := b.Cookies(ctx, "twitter")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, c := range cookies {
		names[c.Name] = c.Value
	}
	if names["auth_token"] != "tok123" || names["ct0"] != "csrf456" {
		t.Fatalf("expected flushed cookies from cookies.sqlite, got %+v", cookies)
	}
	if cookiesOther, err := b.Cookies(ctx, "exhentai"); err != nil || len(cookiesOther) != 0 {
		t.Fatalf("unrelated cookies leaked: %+v, %v", cookiesOther, err)
	}
	if _, err := os.Stat(filepath.Join(b.profileDir, "firefox", "prefs.js")); err != nil {
		t.Fatal("Firefox did not use its project profile", err)
	}
	if err := b.ResetProfile(); err != nil || b.ProfilePresent() {
		t.Fatal("profile reset failed", err)
	}
}
