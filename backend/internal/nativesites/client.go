package nativesites

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
	"ldos/backend/internal/proxytransport"
)

// Client is per operation, so the cookie jar, timeouts and proxy lease never
// cross accounts or channels. Tests can supply an HTTP client with a fixture transport.
type Client struct{ HTTP *http.Client }

type StatusError struct{ Status int }

func (e *StatusError) Error() string {
	switch e.Status {
	case 401, 403:
		return fmt.Sprintf("authentication required (HTTP %d)", e.Status)
	default:
		return fmt.Sprintf("site returned %d %s", e.Status, http.StatusText(e.Status))
	}
}
func NewStatusError(status int) error { return &StatusError{Status: status} }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var siteDomains = map[string][]string{
	"danbooru": {"donmai.us"}, "pixiv": {"pixiv.net", "pximg.net"},
	"twitter":  {"x.com", "twitter.com", "twimg.com"},
	"exhentai": {"e-hentai.org", "exhentai.org", "ehgt.org", "hath.network", "hentaiathome.net"},
	"pawchive": {"pawchive.pw", "pawchive.st"},
}

func hostIn(host, domain string) bool { return host == domain || strings.HasSuffix(host, "."+domain) }
func allowedTarget(site string, u *url.URL) bool {
	if u == nil || u.User != nil || u.Scheme != "https" || u.Opaque != "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "443" && !(site == "exhentai" && hostIn(h, "hath.network")) {
		return false
	}
	for _, d := range siteDomains[site] {
		if hostIn(h, d) {
			return true
		}
	}
	return false
}
func parseNetscapeCookieValue(raw string) (value string, quoted bool, ok bool) {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		raw = raw[1 : len(raw)-1]
		quoted = true
	}
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b < 0x20 || b >= 0x7f || b == '"' || b == ';' || b == '\\' {
			return "", false, false
		}
	}
	return raw, quoted, true
}

func loadJar(path, site string) (http.CookieJar, error) {
	jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	if err != nil || path == "" {
		return jar, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("credential cookie file unavailable")
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSuffix(s.Text(), "\r")
		if strings.HasPrefix(line, "#HttpOnly_") {
			line = strings.TrimPrefix(line, "#HttpOnly_")
		} else if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		p := strings.SplitN(line, "\t", 7)
		if len(p) != 7 {
			return nil, errors.New("invalid Netscape cookie file")
		}
		domain := strings.ToLower(strings.TrimPrefix(p[0], "."))
		u := &url.URL{Scheme: "https", Host: domain, Path: "/"}
		if !allowedTarget(site, u) {
			continue
		}
		value, quoted, ok := parseNetscapeCookieValue(p[6])
		if !ok {
			continue
		}
		ck := &http.Cookie{Name: p[5], Value: value, Quoted: quoted, Path: p[2], Secure: strings.EqualFold(p[3], "TRUE")}
		if strings.EqualFold(p[1], "TRUE") {
			ck.Domain = domain
		}
		if sec, e := strconv.ParseInt(p[4], 10, 64); e == nil && sec > 0 {
			ck.Expires = time.Unix(sec, 0)
		}
		jar.SetCookies(u, []*http.Cookie{ck})
	}
	if s.Err() != nil {
		return nil, errors.New("credential cookie file unreadable")
	}
	return jar, nil
}

func NewClient(ctx context.Context, in Input, proxy string, timeout time.Duration, validate func(context.Context, string) error) (*Client, func(), error) {
	var jar http.CookieJar
	if in.Site != "danbooru" { // This adapter resolves API cookies itself; never attach them to its CDN.
		var err error
		jar, err = loadJar(in.CookiesFile, in.Site)
		if err != nil {
			return nil, nil, err
		}
	}
	h, closeClient, err := proxytransport.NewHTTPClient(ctx, proxy, timeout)
	if err != nil {
		return nil, nil, err
	}
	h.Jar = jar
	base := h.Transport
	h.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !allowedTarget(in.Site, r.URL) {
			return nil, errors.New("site attempted an unsupported media or API host")
		}
		if validate != nil {
			if e := validate(r.Context(), r.URL.String()); e != nil {
				return nil, e
			}
		}
		return base.RoundTrip(r)
	})
	h.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 {
			return errors.New("site redirect limit exceeded")
		}
		if req.URL.Host != via[len(via)-1].URL.Host {
			// Some API clients send site-specific credentials in nonstandard headers.
			// Only the destination jar may attach credentials after a host change.
			req.Header = make(http.Header)
		}
		return nil
	}
	return &Client{HTTP: h}, closeClient, nil
}

func (c *Client) Do(r *http.Request) (*http.Response, error) {
	resp, err := c.HTTP.Do(r)
	var ue *url.Error
	if errors.As(err, &ue) {
		return resp, ue.Err
	} // Never propagate a signed media URL to a log.
	return resp, err
}
func (c *Client) JSON(ctx context.Context, method, target string, body io.Reader, headers http.Header, dst any) error {
	r, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return errors.New("invalid site API URL")
	}
	if headers != nil {
		r.Header = headers.Clone()
	}
	resp, err := c.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return NewStatusError(resp.StatusCode)
	}
	const maxJSON = 64 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
	if err != nil {
		return err
	}
	if len(b) > maxJSON {
		return errors.New("site JSON exceeded response limit")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return errors.New("invalid site JSON response")
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing site data")
	}
	return nil
}
