//go:build linux

package authbrowser

import (
	"bufio"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxCookieImportBytes = 512 << 10

var (
	ErrInvalidImport   = errors.New("imported cookie payload is invalid")
	ErrMissingRequired = errors.New("imported cookies are missing required credentials")
)

// ParseCookiesInput parses user-supplied cookies for a supported site from
// Netscape cookies.txt text, a JSON array (e.g. Cookie-Editor), or a Cookie header.
func ParseCookiesInput(site, raw string, now time.Time) ([]Cookie, []string, error) {
	spec, ok := Sites[site]
	if !ok {
		return nil, nil, ErrSite
	}
	if len(raw) > maxCookieImportBytes || !utf8.ValidString(raw) {
		return nil, nil, ErrInvalidImport
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if trimmed == "" {
		return nil, nil, ErrInvalidImport
	}

	var parsed []Cookie
	var err error
	switch {
	case strings.HasPrefix(trimmed, "["):
		parsed, err = parseJSONCookies(trimmed)
	case looksLikeNetscapeCookies(trimmed):
		parsed, err = parseNetscapeCookies(trimmed)
	default:
		parsed, err = parseHeaderCookies(spec, trimmed)
	}
	if err != nil {
		return nil, nil, err
	}

	parsed = mirrorSiteAuthCookies(site, parsed)
	filtered := filterCookies(parsed, spec.Domains, now)
	present := make(map[string]bool, len(filtered))
	for _, c := range filtered {
		present[c.Name] = true
	}
	for _, req := range spec.Required {
		if !present[req] {
			return nil, nil, ErrMissingRequired
		}
	}
	missing := make([]string, 0, len(spec.Recommended))
	for _, rec := range spec.Recommended {
		if !present[rec] {
			missing = append(missing, rec)
		}
	}
	sort.Strings(missing)
	return filtered, missing, nil
}

func normalizeCookieExpiry(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	// Browser storage and some extensions report Unix milliseconds (> year 5138 in seconds).
	if v > 1e11 {
		v /= 1000
	}
	return v
}

func parseJSONCookies(raw string) ([]Cookie, error) {
	var items []struct {
		Domain         string   `json:"domain"`
		HostOnly       *bool    `json:"hostOnly"`
		Path           string   `json:"path"`
		Name           string   `json:"name"`
		Value          string   `json:"value"`
		Secure         bool     `json:"secure"`
		Session        bool     `json:"session"`
		ExpirationDate *float64 `json:"expirationDate"`
		Expires        *float64 `json:"expires"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	if err := dec.Decode(&items); err != nil || dec.More() {
		return nil, ErrInvalidImport
	}
	if len(items) == 0 {
		return nil, ErrInvalidImport
	}
	out := make([]Cookie, 0, len(items))
	for _, item := range items {
		domain := strings.TrimSpace(item.Domain)
		if domain == "" || item.Name == "" {
			continue
		}
		if item.HostOnly != nil {
			if *item.HostOnly {
				domain = strings.TrimPrefix(domain, ".")
			} else if !strings.HasPrefix(domain, ".") {
				domain = "." + domain
			}
		}
		expires := 0.0
		if !item.Session {
			if item.ExpirationDate != nil {
				expires = normalizeCookieExpiry(*item.ExpirationDate)
			} else if item.Expires != nil {
				expires = normalizeCookieExpiry(*item.Expires)
			}
		}
		path := item.Path
		if path == "" {
			path = "/"
		}
		out = append(out, Cookie{
			Domain:  domain,
			Path:    path,
			Name:    item.Name,
			Value:   item.Value,
			Secure:  item.Secure,
			Expires: expires,
		})
	}
	return out, nil
}

func looksLikeNetscapeCookies(raw string) bool {
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "# netscape http cookie file") || strings.HasPrefix(lower, "# http cookie file") {
		return true
	}
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "#HttpOnly_"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return strings.Count(line, "\t") == 6
	}
	return false
}

func parseNetscapeCookies(raw string) ([]Cookie, error) {
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 64<<10)
	var out []Cookie
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		line = strings.TrimPrefix(line, "#HttpOnly_")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "$") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 7 {
			return nil, ErrInvalidImport
		}
		domain := strings.TrimSpace(fields[0])
		subdomains := strings.TrimSpace(fields[1])
		if strings.EqualFold(subdomains, "TRUE") {
			if !strings.HasPrefix(domain, ".") {
				domain = "." + domain
			}
		} else if strings.EqualFold(subdomains, "FALSE") {
			domain = strings.TrimPrefix(domain, ".")
		} else {
			return nil, ErrInvalidImport
		}
		expires := 0.0
		expRaw := strings.TrimSpace(fields[4])
		if expRaw != "" && expRaw != "0" {
			parsed, err := strconv.ParseFloat(expRaw, 64)
			if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
				return nil, ErrInvalidImport
			}
			expires = normalizeCookieExpiry(parsed)
		}
		path := strings.TrimSpace(fields[2])
		if path == "" {
			path = "/"
		}
		out = append(out, Cookie{
			Domain:  domain,
			Path:    path,
			Name:    fields[5],
			Value:   fields[6],
			Secure:  strings.EqualFold(strings.TrimSpace(fields[3]), "TRUE"),
			Expires: expires,
		})
	}
	if scanner.Err() != nil || len(out) == 0 {
		return nil, ErrInvalidImport
	}
	return out, nil
}

func parseHeaderCookies(spec Spec, raw string) ([]Cookie, error) {
	if len(spec.Domains) == 0 {
		return nil, ErrSite
	}
	defaultDomain := "." + spec.Domains[0]
	var out []Cookie
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(line) >= 7 && strings.EqualFold(line[:7], "cookie:") {
			line = strings.TrimSpace(line[7:])
		}
		for _, segment := range strings.Split(line, ";") {
			segment = strings.TrimSpace(segment)
			if segment == "" {
				continue
			}
			eq := strings.IndexByte(segment, '=')
			if eq <= 0 {
				return nil, ErrInvalidImport
			}
			name := strings.TrimSpace(segment[:eq])
			value := strings.TrimSpace(segment[eq+1:])
			if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
				value = value[1 : len(value)-1]
			}
			if name == "" || strings.ContainsFunc(name, unicode.IsSpace) {
				return nil, ErrInvalidImport
			}
			out = append(out, Cookie{
				Domain: defaultDomain,
				Path:   "/",
				Name:   name,
				Value:  value,
				Secure: true,
			})
		}
	}
	if len(out) == 0 {
		return nil, ErrInvalidImport
	}
	return out, nil
}

// mirrorSiteAuthCookies ensures cross-domain login cookies (e.g. forums.e-hentai.org -> .exhentai.org)
// are available on all primary domains used by LDOS native site clients.
func mirrorSiteAuthCookies(site string, cookies []Cookie) []Cookie {
	switch site {
	case "exhentai":
		shared := map[string]Cookie{}
		hasEx := map[string]bool{}
		hasEh := map[string]bool{}
		for _, c := range cookies {
			if c.Name != "ipb_member_id" && c.Name != "ipb_pass_hash" && c.Name != "igneous" {
				continue
			}
			d := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
			if d == "exhentai.org" || strings.HasSuffix(d, ".exhentai.org") {
				hasEx[c.Name] = true
				shared[c.Name] = c
			} else if d == "e-hentai.org" || strings.HasSuffix(d, ".e-hentai.org") {
				hasEh[c.Name] = true
				if _, ok := shared[c.Name]; !ok {
					shared[c.Name] = c
				}
			}
		}
		for _, name := range []string{"ipb_member_id", "ipb_pass_hash", "igneous"} {
			src, ok := shared[name]
			if !ok {
				continue
			}
			if !hasEx[name] {
				cp := src
				cp.Domain, cp.Path = ".exhentai.org", "/"
				cookies = append(cookies, cp)
			}
			if !hasEh[name] && name != "igneous" {
				cp := src
				cp.Domain, cp.Path = ".e-hentai.org", "/"
				cookies = append(cookies, cp)
			}
		}
	case "twitter":
		shared := map[string]Cookie{}
		hasX := map[string]bool{}
		for _, c := range cookies {
			if c.Name != "auth_token" && c.Name != "ct0" {
				continue
			}
			d := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
			if d == "x.com" || strings.HasSuffix(d, ".x.com") {
				hasX[c.Name] = true
			}
			shared[c.Name] = c
		}
		for _, name := range []string{"auth_token", "ct0"} {
			if src, ok := shared[name]; ok && !hasX[name] {
				cp := src
				cp.Domain, cp.Path = ".x.com", "/"
				cookies = append(cookies, cp)
			}
		}
	}
	return cookies
}
