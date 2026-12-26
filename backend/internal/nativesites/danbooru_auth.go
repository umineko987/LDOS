package nativesites

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/net/http/httpguts"
	"gopkg.in/yaml.v3"
)

var (
	danbooruErrConfig      = errors.New("invalid or unsupported Danbooru credential configuration")
	danbooruErrCredentials = errors.New("Danbooru authentication requires a complete username and API key")
	danbooruErrCookies     = errors.New("no valid Danbooru cookies for the API endpoint")
)

// DanbooruHeaders resolves operation-scoped credentials for the canonical HTTPS
// Danbooru API endpoint described by in.URL. Do not forward them to redirects,
// media requests, or any other host.
func DanbooruHeaders(in Input) (http.Header, error) {
	if in.URL != "" && !strings.HasPrefix(strings.TrimSpace(in.URL), "https://") {
		return nil, danbooruErrTarget
	}
	target, err := danbooruParseTarget(in)
	if err != nil {
		return nil, err
	}
	kind := target.kind
	if kind == "favorites" {
		kind = "tag"
	}
	auth, err := danbooruLoadAuth(in, kind)
	if err != nil {
		return nil, err
	}
	return auth.forEndpoint(&url.URL{Scheme: "https", Host: danbooruHost, Path: target.endpoint})
}

type danbooruAuth struct {
	headers http.Header
	jar     http.CookieJar
}

func (a *danbooruAuth) forEndpoint(u *url.URL) (http.Header, error) {
	if u.Scheme != "https" || u.Host != danbooruHost || u.User != nil {
		return nil, danbooruErrTarget
	}
	out := a.headers.Clone()
	scheme, _, _ := strings.Cut(strings.TrimSpace(out.Get("Authorization")), " ")
	apiKey := strings.EqualFold(scheme, "Basic")
	const session = "_danbooru2_session"
	var parts []*http.Cookie
	if danbooruHeaderPresent(out, "Cookie") {
		raw := out.Get("Cookie")
		if !apiKey || !strings.Contains(raw, session) {
			return out, nil
		}
		var err error
		parts, err = http.ParseCookie(raw)
		if err != nil {
			return nil, danbooruErrConfig
		}
		out.Del("Cookie")
	} else if a.jar != nil {
		parts = a.jar.Cookies(u)
		if len(parts) == 0 {
			return nil, danbooruErrCookies
		}
	}
	// Danbooru rejects API keys paired with a logged-in browser session.
	// Keep non-session cookies and never modify the source jar or headers.
	req := http.Request{Header: out}
	for _, ck := range parts {
		if apiKey && ck.Name == session {
			continue
		}
		if ck.Valid() != nil {
			return nil, danbooruErrConfig
		}
		req.AddCookie(ck)
	}
	return out, nil
}

func danbooruHeaderPresent(h http.Header, key string) bool { return len(h.Values(key)) != 0 }

func danbooruLoadAuth(in Input, kind string) (*danbooruAuth, error) {
	root, err := danbooruConfig(in.ConfigFile)
	if err != nil {
		return nil, err
	}
	extractor, _ := root["extractor"].(map[string]any)
	site, _ := extractor["danbooru"].(map[string]any)
	subcategory, _ := site[kind].(map[string]any)
	get := func(key string) any {
		// gallery_dl.config.interpolate gives global keys precedence.
		for _, scope := range []map[string]any{root, subcategory, site, extractor} {
			if v, ok := scope[key]; ok {
				return v
			}
		}
		return nil
	}
	if danbooruConfigTruthy(get("cookies-from-browser")) {
		return nil, danbooruErrConfig
	}
	if in.CookiesFile == "" && danbooruConfigTruthy(get("cookies-select")) {
		return nil, danbooruErrConfig
	}
	auth := &danbooruAuth{headers: make(http.Header)}
	if raw := get("headers"); danbooruConfigTruthy(raw) {
		values, ok := raw.(map[string]any)
		if !ok {
			return nil, danbooruErrConfig
		}
		for key, v := range values {
			value, ok := v.(string)
			if !ok || !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) || danbooruHeaderPresent(auth.headers, key) {
				return nil, danbooruErrConfig
			}
			switch strings.ToLower(key) {
			case "host", "proxy-authorization", "connection", "content-length", "transfer-encoding":
				return nil, danbooruErrConfig
			}
			auth.headers.Set(key, value)
		}
	}
	u, p := get("username"), get("password")
	if in.CredentialsRef != "" {
		key := strings.Map(func(c rune) rune {
			switch {
			case c >= 'a' && c <= 'z':
				return c - ('a' - 'A')
			case c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
				return c
			default:
				return '_'
			}
		}, in.CredentialsRef)
		prefix := "GDL_CREDENTIAL_" + key + "_"
		username, password := os.Getenv(prefix+"USERNAME"), os.Getenv(prefix+"PASSWORD")
		if username == "" && password == "" {
			return nil, danbooruErrCredentials
		}
		if username != "" {
			u = username
		}
		if password != "" {
			p = password
		}
	}
	if danbooruConfigTruthy(u) || danbooruConfigTruthy(p) {
		username, uok := u.(string)
		password, pok := p.(string)
		if !uok || !pok || username == "" || password == "" || strings.Contains(username, ":") {
			return nil, danbooruErrCredentials
		}
		// Requests uses Latin-1 for HTTP Basic credentials.
		basic := make([]byte, 0, len(username)+1+len(password))
		for _, c := range username + ":" + password {
			if c > 255 || c < 32 || c == 127 {
				return nil, danbooruErrCredentials
			}
			basic = append(basic, byte(c))
		}
		auth.headers.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString(basic))
	} else if danbooruConfigTruthy(get("netrc")) {
		return nil, danbooruErrConfig
	}
	cookies := get("cookies")
	if in.CookiesFile != "" {
		cookies = in.CookiesFile
	}
	if danbooruConfigTruthy(cookies) {
		switch v := cookies.(type) {
		case string:
			jar, err := loadJar(danbooruExpandPath(v), "danbooru")
			if err != nil {
				return nil, danbooruErrConfig
			}
			auth.jar = jar
		case map[string]any:
			jar, err := loadJar("", "danbooru")
			if err != nil {
				return nil, danbooruErrConfig
			}
			cks := make([]*http.Cookie, 0, len(v))
			for name, raw := range v {
				value, ok := raw.(string)
				ck := &http.Cookie{Name: name, Value: value, Path: "/", Secure: true}
				if !ok || ck.Valid() != nil {
					return nil, danbooruErrConfig
				}
				cks = append(cks, ck)
			}
			jar.SetCookies(&url.URL{Scheme: "https", Host: danbooruHost, Path: "/"}, cks)
			auth.jar = jar
		default:
			return nil, danbooruErrConfig
		}
	}
	if danbooruHeaderPresent(auth.headers, "Cookie") && strings.TrimSpace(auth.headers.Get("Cookie")) == "" && auth.jar != nil {
		return nil, danbooruErrCookies
	}
	return auth, nil
}

func danbooruExpandPath(s string) string {
	if s == "~" || strings.HasPrefix(s, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			s = home + s[1:]
		}
	}
	return os.Expand(s, func(key string) string {
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		return "${" + key + "}"
	})
}

func danbooruConfig(path string) (map[string]any, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, danbooruErrConfig
	}
	defer f.Close()
	const max = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || len(data) > max {
		return nil, danbooruErrConfig
	}
	var root map[string]any
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		d := yaml.NewDecoder(strings.NewReader(string(data)))
		err = d.Decode(&root)
		if err == nil && d.Decode(new(any)) != io.EOF {
			err = danbooruErrConfig
		}
	case ".toml":
		root, err = danbooruReadTOML(string(data))
	default:
		err = json.Unmarshal(data, &root)
	}
	// The native reader never follows undeclared config file references or
	// mutates the process environment to resolve credentials.
	if err != nil || root == nil || danbooruConfigTruthy(root["subconfigs"]) || danbooruConfigTruthy(root["environment"]) {
		return nil, danbooruErrConfig
	}
	return root, nil
}

func danbooruConfigTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case map[string]any:
		return len(x) != 0
	case []any:
		return len(x) != 0
	case int:
		return x != 0
	case float64:
		return x != 0
	default:
		return true
	}
}
