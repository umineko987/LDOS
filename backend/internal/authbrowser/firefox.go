//go:build linux

package authbrowser

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

const PixivCallbackEnv = "LDOS_PIXIV_CALLBACK_FILE"

var ErrWindowClosed = errors.New("authorization browser window was closed")

// firefoxConfig describes a project-owned, non-WebDriver Firefox profile.
// Launching Firefox without --remote-debugging-port or --marionette keeps
// navigator.webdriver false and avoids remote-control anti-bot loops.
type firefoxConfig struct {
	executable string
	profileDir string
	proxy      string
	proxyArg   string
}

func firefoxPACDataURL(proxy string) string {
	u, _ := url.Parse(proxy)
	kind := map[string]string{"http": "PROXY", "https": "HTTPS", "socks4": "SOCKS4", "socks5": "SOCKS5"}[u.Scheme]
	script := "function FindProxyForURL() { return " + strconv.Quote(kind+" "+u.Host) + "; }"
	return "data:application/x-ns-proxy-autoconfig;base64," + base64.StdEncoding.EncodeToString([]byte(script))
}

func buildFirefoxUserJS(proxyArg string, allowPixivScheme bool) []byte {
	var b strings.Builder
	b.WriteString("// Managed by LDOS for isolated normal-browser authentication.\n")
	b.WriteString("user_pref(\"browser.shell.checkDefaultBrowser\", false);\n")
	b.WriteString("user_pref(\"browser.startup.homepage_override.mstone\", \"ignore\");\n")
	b.WriteString("user_pref(\"datareporting.policy.dataSubmissionPolicyBypassNotification\", true);\n")
	b.WriteString("user_pref(\"trailhead.firstrun.didSeeAboutWelcome\", true);\n")
	b.WriteString("user_pref(\"browser.aboutwelcome.enabled\", false);\n")
	if proxyArg == "" {
		b.WriteString("user_pref(\"network.proxy.type\", 0);\n")
		b.WriteString("user_pref(\"network.proxy.autoconfig_url\", \"\");\n")
	} else {
		b.WriteString("user_pref(\"network.proxy.type\", 2);\n")
		b.WriteString("user_pref(\"network.proxy.autoconfig_url\", " + strconv.Quote(firefoxPACDataURL(proxyArg)) + ");\n")
		b.WriteString("user_pref(\"network.proxy.socks_remote_dns\", true);\n")
	}
	if allowPixivScheme {
		b.WriteString("user_pref(\"network.protocol-handler.external.pixiv\", true);\n")
		b.WriteString("user_pref(\"network.protocol-handler.expose.pixiv\", false);\n")
		b.WriteString("user_pref(\"network.protocol-handler.warn-external.pixiv\", false);\n")
	}
	return []byte(b.String())
}

func writePrivateFileAt(dir *os.File, name string, data []byte) error {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return ErrProfile
	}
	tmpName := "." + name + ".tmp-" + hex.EncodeToString(suffix[:])
	fd, err := unix.Openat(int(dir.Fd()), tmpName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return ErrProfile
	}
	f := os.NewFile(uintptr(fd), tmpName)
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = unix.Unlinkat(int(dir.Fd()), tmpName, 0)
		return ErrProfile
	}
	if err := unix.Renameat(int(dir.Fd()), tmpName, int(dir.Fd()), name); err != nil {
		_ = unix.Unlinkat(int(dir.Fd()), tmpName, 0)
		return ErrProfile
	}
	return nil
}

func readPrivateFileAt(dir *os.File, name string, maxBytes int) ([]byte, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, os.ErrNotExist
		}
		return nil, ErrProfile
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size > int64(maxBytes) {
		return nil, ErrProfile
	}
	buf := make([]byte, st.Size)
	n, err := f.Read(buf)
	if err != nil && n == 0 && st.Size > 0 {
		return nil, ErrProfile
	}
	return buf[:n], nil
}

func writeFirefoxProfileFiles(profileDir, proxyArg, callbackHelperPath string) error {
	if err := prepareProfile(profileDir); err != nil {
		return err
	}
	dir, err := openDirectory(profileDir, false)
	if err != nil {
		return ErrProfile
	}
	defer dir.Close()
	if err := writePrivateFileAt(dir, "user.js", buildFirefoxUserJS(proxyArg, callbackHelperPath != "")); err != nil {
		return err
	}
	if callbackHelperPath == "" {
		return nil
	}
	handlers := map[string]any{
		"defaultHandlersVersion": map[string]any{},
		"mimeTypes":              map[string]any{},
		"schemes": map[string]any{
			"pixiv": map[string]any{
				"action": 2,
				"ask":    false,
				"handlers": []map[string]any{
					{"name": "LDOS", "path": callbackHelperPath},
				},
			},
		},
		"isDownloadsImprovementsAlreadyMigrated": true,
		"isSVGXMLAlreadyMigrated":                true,
	}
	encoded, err := json.Marshal(handlers)
	if err != nil {
		return ErrProfile
	}
	return writePrivateFileAt(dir, "handlers.json", encoded)
}

// WritePixivCallback validates and persists a Pixiv callback URL delivered to the local protocol helper.
func WritePixivCallback(callbackFile, rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if !pixivCallback(rawURL) {
		return ErrLoginURL
	}
	if !filepath.IsAbs(callbackFile) {
		return ErrProfile
	}
	dirPath, name := filepath.Dir(callbackFile), filepath.Base(callbackFile)
	if name == "" || name == "." || name == ".." {
		return ErrProfile
	}
	dir, err := openDirectory(dirPath, false)
	if err != nil {
		return ErrProfile
	}
	defer dir.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil || st.Mode&0077 != 0 {
		return ErrProfile
	}
	return writePrivateFileAt(dir, name, []byte(rawURL))
}

// MaybeHandleCallbackHelper intercepts protocol-handler invocations of ldos-backend
// when LDOS_PIXIV_CALLBACK_FILE is present in the process environment.
func MaybeHandleCallbackHelper(args []string, getenv func(string) string) (bool, error) {
	target := strings.TrimSpace(getenv(PixivCallbackEnv))
	if target == "" || len(args) != 1 {
		return false, nil
	}
	candidate := strings.TrimSpace(args[0])
	if !strings.HasPrefix(candidate, "pixiv://") && !strings.HasPrefix(candidate, "https://app-api.pixiv.net/") {
		return false, nil
	}
	return true, WritePixivCallback(target, candidate)
}

func copyNoFollowFile(srcDir *os.File, name, dstPath string, required bool) (bool, error) {
	fd, err := unix.Openat(int(srcDir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) && !required {
			return false, nil
		}
		if errors.Is(err, unix.ENOENT) {
			return false, os.ErrNotExist
		}
		return false, ErrProfile
	}
	src := os.NewFile(uintptr(fd), name)
	defer src.Close()

	var st unix.Stat_t
	if err := unix.Fstat(int(src.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size > 64<<20 {
		return false, ErrProfile
	}
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, ErrCDP
	}
	_, copyErr := io.Copy(dst, io.LimitReader(src, 64<<20))
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		return false, ErrCDP
	}
	return true, nil
}

func readFirefoxProfileCookies(ctx context.Context, profileDir, site string) ([]Cookie, error) {
	spec, ok := Sites[site]
	if !ok {
		return nil, ErrSite
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := openDirectory(profileDir, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrProfile
	}
	defer dir.Close()

	// Ensure cookies.sqlite-shm (if left behind) is not a symlink or multi-hardlink file.
	var shmStat unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), "cookies.sqlite-shm", &shmStat, unix.AT_SYMLINK_NOFOLLOW); err != nil && !errors.Is(err, unix.ENOENT) {
		return nil, ErrProfile
	} else if err == nil && (shmStat.Mode&unix.S_IFMT != unix.S_IFREG || shmStat.Nlink != 1) {
		return nil, ErrProfile
	}

	// Copy cookies.sqlite (+ cookies.sqlite-wal) from pinned O_NOFOLLOW descriptors
	// into an isolated private temp dir so SQLite can replay uncheckpointed WAL frames
	// left behind when Firefox exits on SIGTERM without touching the profile directory.
	tmpDir, err := os.MkdirTemp("", "ldos-ff-cookies-*")
	if err != nil {
		return nil, ErrCDP
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0700); err != nil {
		return nil, ErrCDP
	}

	snapshotDB := filepath.Join(tmpDir, "cookies.sqlite")
	present, err := copyNoFollowFile(dir, "cookies.sqlite", snapshotDB, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	if _, err := copyNoFollowFile(dir, "cookies.sqlite-wal", snapshotDB+"-wal", false); err != nil {
		return nil, err
	}

	dbURI := url.URL{
		Scheme:   "file",
		Path:     snapshotDB,
		RawQuery: "mode=rw&_pragma=busy_timeout(2000)&_pragma=trusted_schema(OFF)",
	}
	db, err := sql.Open("sqlite", dbURI.String())
	if err != nil {
		return nil, ErrCDP
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := db.QueryContext(queryCtx, "SELECT host, path, name, value, expiry, isSecure FROM moz_cookies WHERE originAttributes = ''")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil, nil
		}
		return nil, ErrCDP
	}
	defer rows.Close()

	var cookies []Cookie
	for rows.Next() {
		var host, path, name, value string
		var expiry float64
		var secure int
		if err := rows.Scan(&host, &path, &name, &value, &expiry, &secure); err != nil {
			return nil, controlled(ctx, ErrCDP)
		}
		cookies = append(cookies, Cookie{
			Domain:  host,
			Path:    path,
			Name:    name,
			Value:   value,
			Expires: normalizeCookieExpiry(expiry),
			Secure:  secure != 0,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, controlled(ctx, ErrCDP)
	}
	cookies = mirrorSiteAuthCookies(site, cookies)
	return filterCookies(cookies, spec.Domains, time.Now()), nil
}

func (b *Browser) captureFirefoxPixiv(ctx context.Context, cfg firefoxConfig, loginURL string) (string, error) {
	callbackDir := filepath.Join(b.profileDir, "pixiv-callback")
	if err := prepareProfile(callbackDir); err != nil {
		return "", err
	}
	dir, err := openDirectory(callbackDir, false)
	if err != nil {
		return "", ErrProfile
	}
	defer dir.Close()
	_ = unix.Unlinkat(int(dir.Fd()), "callback", 0)

	helperPath, err := os.Executable()
	if err != nil {
		return "", ErrStart
	}
	if err := writeFirefoxProfileFiles(cfg.profileDir, cfg.proxyArg, helperPath); err != nil {
		return "", err
	}
	callbackFile := filepath.Join(callbackDir, "callback")
	h, err := b.startFirefoxProcess(ctx, cfg, []string{loginURL}, PixivCallbackEnv+"="+callbackFile)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = unix.Unlinkat(int(dir.Fd()), "callback", 0)
	}()

	readCallback := func() string {
		data, err := readPrivateFileAt(dir, "callback", 8192)
		if err != nil {
			return ""
		}
		candidate := strings.TrimSpace(string(data))
		if pixivCallback(candidate) {
			return candidate
		}
		return ""
	}

	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		if got := readCallback(); got != "" {
			return got, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-h.done:
			if got := readCallback(); got != "" {
				return got, nil
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", ErrWindowClosed
		case <-ticker.C:
		}
	}
}
