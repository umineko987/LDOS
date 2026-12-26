package discovery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDanAuthConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDanbooruSearchKeepsAuthenticationAcrossAttempts(t *testing.T) {
	for _, kind := range []string{"tag", "artist-search"} {
		t.Run(kind, func(t *testing.T) {
			a, _, _ := danTestAdapter()
			request := danTestRequest()
			request.ConfigFile = writeDanAuthConfig(t, `{"extractor":{"danbooru":{"`+kind+`":{"headers":{"Authorization":"Basic fixture-auth","Cookie":"_danbooru2_session=browser; session=fixture-cookie"}}}}}`)
			request.Policy.RetryLimit = 1
			called := 0
			a.Transport.HTTPRequest = func(ctx context.Context, _, target string, params url.Values, _ any, _ string, _ time.Duration) (HTTPResult, error) {
				called++
				headers := danbooruRequestHeaders(ctx)
				if headers.Get("Authorization") != "Basic fixture-auth" || headers.Get("Cookie") != "session=fixture-cookie" || strings.Contains(target+params.Encode(), "fixture-auth") || params.Has("login") || params.Has("api_key") {
					t.Fatal("credentials lost or exposed in URL")
				}
				if called == 1 {
					if err := os.Remove(request.ConfigFile); err != nil {
						t.Fatal(err)
					}
					return HTTPResult{StatusCode: 503}, nil
				}
				return HTTPResult{StatusCode: 200, Payload: []any{}}, nil
			}
			search := a.Search
			if kind == "artist-search" {
				search = a.SearchArtists
			}
			result, err := search(context.Background(), request)
			if err != nil || result == nil || called != 2 {
				t.Fatalf("result %v err %v requests %d", result, err, called)
			}
		})
	}
}

func TestDanbooruExplicitAuthCannotFallBackAnonymously(t *testing.T) {
	for _, field := range []string{"config", "cookies", "ref"} {
		t.Run(field, func(t *testing.T) {
			a, _, _ := danTestAdapter()
			request := danTestRequest()
			switch field {
			case "config":
				request.ConfigFile = writeDanAuthConfig(t, `{"username":"private-secret"}`)
			case "cookies":
				request.CookiesFile = filepath.Join(t.TempDir(), "missing")
			case "ref":
				t.Setenv("GDL_CREDENTIAL_MISSING_USERNAME", "")
				t.Setenv("GDL_CREDENTIAL_MISSING_PASSWORD", "")
				request.CredentialsRef = "missing"
			}
			a.Transport.HTTPRequest = func(context.Context, string, string, url.Values, any, string, time.Duration) (HTTPResult, error) {
				t.Fatal("anonymous HTTP request after auth resolution failure")
				return HTTPResult{}, nil
			}
			_, err := a.SearchPostsAPI(context.Background(), request)
			danErrorCode(t, err, "danbooru_auth_unavailable")
			if strings.Contains(err.Error(), "private-secret") {
				t.Fatal("resolver diagnostic leaked a secret")
			}
		})
	}
}

func TestRequestJSONResponseHeadersAndAuthOriginBoundary(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("request-scoped authentication leaked")
		}
		w.Header().Set("Retry-After", "3")
		w.Header().Set("X-Rate-Limit-Remaining", "0")
		w.Write([]byte(`[]`))
	}))
	defer server.Close()
	ctx := context.WithValue(context.Background(), danbooruHeadersKey{}, http.Header{"Authorization": {"Basic private-secret"}})
	if _, err := requestJSON(ctx, "GET", server.URL, nil, nil, "", time.Second); err == nil || strings.Contains(err.Error(), "private-secret") {
		t.Fatal("expected safe rejection for another origin", err)
	}
	result, err := requestJSON(context.Background(), "GET", server.URL, nil, nil, "", time.Second)
	if err != nil || calls != 1 || result.Headers.Get("Retry-After") != "3" || result.Headers.Get("X-Rate-Limit-Remaining") != "0" {
		t.Fatalf("HTTP response headers lost: %+v %v calls %d", result, err, calls)
	}
}
