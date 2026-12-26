package aigateway

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"golang.org/x/oauth2"
	"ldos/backend/internal/store"
)

type testVault struct {
	offline bool
	items   sync.Map
}

func (v *testVault) write(_ context.Context, id, value string) bool {
	if v.offline {
		return false
	}
	v.items.Store(id, value)
	return true
}
func (v *testVault) read(_ context.Context, id string) string {
	val, _ := v.items.Load(id)
	return Text(val)
}
func (v *testVault) clear(_ context.Context, id string) bool { v.items.Delete(id); return true }

type roundTrip func(*http.Request) *http.Response

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	defer func() {
		if req.Body != nil {
			req.Body.Close()
		}
	}()
	return r(req), nil
}
func replyHTTP(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func loginGateway(t *testing.T) *Gateway {
	t.Helper()
	db, e := store.Open(filepath.Join(t.TempDir(), "test.db"))
	check(t, e)
	g := New(db, t.TempDir(), 1)
	g.vault.service = &testVault{}
	t.Cleanup(func() { g.Close(); _ = db.Close() })
	g.accounts.client.Transport = roundTrip(func(*http.Request) *http.Response { t.Error("unexpected network request"); return replyHTTP(403, "") })
	return g
}
func begin(t *testing.T, g *Gateway, id string) (Authorization, url.Values) {
	t.Helper()
	start, e := g.StartSignIn(t.Context(), SignIn{ProviderID: id})
	check(t, e)
	if !strings.HasPrefix(start.URL, "http://127.0.0.1:") || strings.Contains(start.URL, "hint") {
		t.Fatal("expected private loopback")
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Get(start.URL)
	check(t, e)
	defer resp.Body.Close()
	status, e := g.SignInStatus(start.ID, false)
	check(t, e)
	if status.Status != "pending" || status.URL != "" {
		t.Fatal("consumed redirect is still advertised")
	}
	repeated, e := client.Get(start.URL)
	check(t, e)
	repeated.Body.Close()
	if repeated.StatusCode != http.StatusGone || repeated.Header.Get("Location") != "" {
		t.Fatal("sign-in link allowed a second redirect")
	}
	target, e := resp.Location()
	check(t, e)
	q := target.Query()
	if target.Scheme+"://"+target.Host+target.Path != accountsURL+"/authorize" || q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge_method") != "S256" || !strings.HasPrefix(q.Get("ext_agent_host_id"), "urn:uuid:") || q.Get("resource") != openAIResource || !strings.Contains(q.Get("scope"), directScope) {
		t.Fatal("incomplete authorization")
	}
	if id == "" && (q.Get("client_id") != dynamicClient || q.Get("agent_name_hint") != "LDOS") {
		t.Fatal("registration")
	}
	return start, q
}
func callback(t *testing.T, g *Gateway, a Authorization, q url.Values, extra string) Authorization {
	t.Helper()
	resp, e := http.Get(q.Get("redirect_uri") + "?state=" + q.Get("state") + "&" + extra)
	check(t, e)
	resp.Body.Close()
	for range 500 {
		result, e := g.SignInStatus(a.ID, false)
		check(t, e)
		if result.Status != "pending" {
			return result
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("authorization timed out")
	return Authorization{}
}
func TestBrowserAuthorizationDeniedOrConfused(t *testing.T) {
	g := loginGateway(t)
	a, q := begin(t, g, "")
	wrong, e := http.Get(q.Get("redirect_uri") + "?state=other&code=123")
	check(t, e)
	wrong.Body.Close()
	if wrong.StatusCode != 400 {
		t.Fatal(wrong.StatusCode)
	}
	if done := callback(t, g, a, q, "error=access_denied"); done.Error != "consent_declined" {
		t.Fatal(done)
	}
	b, q2 := begin(t, g, "")
	if q.Get("state") == q2.Get("state") || q.Get("ext_agent_host_id") != q2.Get("ext_agent_host_id") {
		t.Fatal("host or state")
	}
	if done := callback(t, g, b, q2, "code=test"); done.Error != "invalid_registration" {
		t.Fatal(done)
	}
	c, _ := begin(t, g, "")
	status, e := g.SignInStatus(c.ID, true)
	check(t, e)
	if status.Status != "cancelled" {
		t.Fatal(status)
	}
	profiles, e := g.List(t.Context())
	check(t, e)
	if len(profiles) != 0 {
		t.Fatal(profiles)
	}
}
func TestBrowserAuthorizationAndRenewal(t *testing.T) {
	g := loginGateway(t)
	ctx := t.Context()
	key, e := rsa.GenerateKey(rand.Reader, 2048)
	check(t, e)
	g.accounts.keys = &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	signer, e := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	check(t, e)
	a, q := begin(t, g, "")
	identity, e := jwt.Signed(signer).Claims(Object{"iss": issuer, "aud": "issued-id", "sub": "sample-account", "email": "account@example.test", "nonce": q.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix()}).Serialize()
	check(t, e)
	var renew, revokes, modelCalls, textCalls atomic.Int32
	g.accounts.client.Transport = roundTrip(func(r *http.Request) *http.Response {
		switch r.URL.String() {
		case accountsURL + "/oauth/token":
			if r.FormValue("client_id") != "issued-id" || r.FormValue("resource") != openAIResource || r.Header.Get("Authorization") != "" {
				t.Error("wrong registration")
			}
			if r.FormValue("grant_type") == "refresh_token" {
				renew.Add(1)
				if r.FormValue("refresh_token") != "old-refresh" || r.Form.Has("scope") {
					t.Error("wrong refresh")
				}
				return replyHTTP(200, stringify(tokenSet{AccessToken: "new-access", TokenType: "Bearer", ExpiresIn: 3600, RefreshToken: "new-refresh"}))
			}
			if r.FormValue("redirect_uri") != q.Get("redirect_uri") || r.FormValue("code") != "code" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != q.Get("code_challenge") {
				t.Error("invalid exchange")
			}
			return replyHTTP(200, stringify(tokenSet{AccessToken: "old-access", RefreshToken: "old-refresh", Scope: directScope, IDToken: identity, TokenType: "Bearer", ExpiresIn: 15}))
		case openAIResource + "/models":
			modelCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer old-access" {
				t.Error("wrong model access")
			}
			return replyHTTP(200, `{"models":[{"visibility":"hide","slug":"z"},{"visibility":"list","slug":"b","display_name":"Preferred"},{"visibility":"list","slug":"a"}]}`)
		case openAIResource + "/responses":
			var body Object
			if json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("Authorization") != "Bearer new-access" || body["model"] != "a" || body["instructions"] != "Use concise English" || body["store"] != false || body["stream"] != true || body["tools"] != nil || strings.Contains(stringify(body), "input_image") {
				t.Error("unexpected subscription request")
			}
			if textCalls.Add(1) > 1 {
				return replyHTTP(429, `{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}`)
			}
			return replyHTTP(200, `data: {"type":"response.output_text.delta","delta":"ready"}

data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ready"}]}]}}

`)
		case accountsURL + "/oauth/revoke":
			revokes.Add(1)
			if r.FormValue("token") != "new-refresh" || r.FormValue("client_id") != "issued-id" {
				t.Error("wrong revocation")
			}
			return replyHTTP(200, "")
		}
		t.Error("unexpected HTTP request")
		return replyHTTP(500, "")
	})
	done := callback(t, g, a, q, "code=code&client_id=issued-id")
	if done.Status != "completed" || modelCalls.Load() != 1 {
		t.Fatal(done)
	}
	p, e := g.Role(ctx, "agent")
	check(t, e)
	if p.Model != "b" || p.ChatGPT == nil || len(p.ChatGPT.Models) != 2 || p.Storage != "keyring" || !p.ChatGPT.Enabled || p.Supports("edit") {
		t.Fatal(p)
	}
	for _, x := range []string{"old-access", "old-refresh", "sample-account", "issued-id", identity} {
		if strings.Contains(stringify(p), x) {
			t.Fatal("secret escaped")
		}
	}
	original := p
	p.BaseURL = "https://relay.example"
	if _, e = g.Save(ctx, Update{Profile: p}); e == nil {
		t.Fatal("redirected OAuth")
	}
	p = original
	p.Model = "z"
	if _, e = g.Save(ctx, Update{Profile: p}); e == nil {
		t.Fatal("hidden model")
	}
	p.Model = "a"
	p, e = g.Save(ctx, Update{Profile: p})
	check(t, e)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if key, e := g.access(ctx, p, true); e != nil || key != "new-access" {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if renew.Load() != 1 {
		t.Fatal("refresh was repeated")
	}
	// Even with a usable API-key default, a pinned subscription call stays on
	// the subscription for both normal streaming and quota exhaustion.
	_, e = g.SaveService(ctx, ServiceConfig{Template: "openai", Capability: TextCapability, Model: "key-model", Key: "test-key", Name: "other", Default: true})
	check(t, e)
	p, e = g.WorkbenchProfile(ctx, TextCapability, p.ID, p.Revision)
	check(t, e)
	var progress string
	result, e := g.CompleteText(ctx, p, "Use concise English", "text only", func(s string) { progress += s })
	check(t, e)
	if result != "ready" || progress != result {
		t.Fatal(result, progress)
	}
	_, e = g.CompleteText(ctx, p, "Use concise English", "text only", nil)
	if f, ok := e.(*Failure); !ok || f.Code != "plan_limit" || textCalls.Load() != 2 {
		t.Fatal("quota caused an unexpected retry or error", e, textCalls.Load())
	}
	b, q2 := begin(t, g, p.ID)
	if q2.Get("id_token_hint") != identity || q2.Get("client_id") != "issued-id" || q2.Has("agent_name_hint") {
		t.Fatal("missing reauthorization hints")
	}
	if done = callback(t, g, b, q2, "client_id=wrong&code=other"); done.Error != "account_mismatch" {
		t.Fatal(done)
	}
	out, e := g.SignOut(ctx, p.ID)
	check(t, e)
	if !out.Cleared || !out.Revoked || revokes.Load() != 1 {
		t.Fatal(out)
	}
	if _, e = g.access(ctx, p, true); e == nil {
		t.Fatal("signed out token")
	}
	c, q3 := begin(t, g, p.ID)
	if q3.Has("id_token_hint") || q3.Get("client_id") != "issued-id" {
		t.Fatal("logout lost registration")
	}
	_, _ = g.SignInStatus(c.ID, true)
}
func TestOpenAIStorageAndResponses(t *testing.T) {
	g := loginGateway(t)
	ctx := t.Context()
	g.vault.service = &testVault{offline: true}
	p, e := g.Save(ctx, Update{Profile: Profile{Name: "OpenAI", Model: "test", Protocol: Responses, BaseURL: openAIBase, Auth: "bearer"}, Key: "sample-key"})
	check(t, e)
	if p.Storage != "session" || !p.HasKey || strings.Contains(stringify(p), "sample-key") {
		t.Fatal(p.Storage)
	}
	again := New(g.db, t.TempDir(), 2)
	defer again.Close()
	old, e := again.Get(ctx, p.ID)
	check(t, e)
	if old.HasKey {
		t.Fatal("secret survived process")
	}
	input := Input{Role: "text", System: "private-instructions", Prompt: "private-question"}
	req, e := p.Build(input)
	check(t, e)
	if strings.Contains(stringify(req.parameters), "private-") {
		t.Fatal("prompt leaked into parameter diagnostics")
	}
	var delta string
	req.OnDelta = func(v string) { delta += v }
	stream := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" + "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"name\":\"export_run\",\"arguments\":\"{}\"}}\n\n"
	g.accounts.client.Transport = roundTrip(func(r *http.Request) *http.Response {
		var b Object
		if json.NewDecoder(r.Body).Decode(&b) != nil || b["store"] != false || b["stream"] != true || b["instructions"] != input.System || r.Header.Get("Authorization") != "Bearer sample-key" || r.URL.String() != openAIResource+"/responses" {
			t.Error("wrong request")
		}
		return replyHTTP(200, stream)
	})
	result, e := g.Do(ctx, p, req, nil)
	if e == nil || result.Text != "" || delta != "hello" {
		t.Fatal(result, e, delta)
	}
	completed := Object{"type": "response.completed", "response": Object{"status": "completed", "output": []Object{{"type": "message", "content": []Object{{"type": "output_text", "text": "hello"}}}}}}
	stream = "data: " + stringify(completed) + "\r\n\r\n"
	result, e = g.Do(ctx, p, req, nil)
	check(t, e)
	if result.Text != "hello" {
		t.Fatal(result)
	}
	p.Auth = chatGPT
	p.ChatGPT = &AccountInfo{Enabled: true, Models: []AccountModel{{Slug: "test"}}}
	req, e = p.Build(input)
	check(t, e)
	if req.Body["tools"] != nil {
		t.Fatal("text requests must not declare tools")
	}
	p.ChatGPT.Enabled = false
	if _, e = p.Build(input); e == nil {
		t.Fatal("no permission")
	}
	f := accountFailure(replyHTTP(429, `{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}`))
	if f.Code != "plan_limit" || f.Uncertain {
		t.Fatal(f)
	}
}

func TestCancelledAccountCannotPublishOrSwitchSessions(t *testing.T) {
	g := loginGateway(t)
	ctx := t.Context()
	a, _ := begin(t, g, "")
	l := g.accounts.pending
	_, e := g.SignInStatus(a.ID, true)
	check(t, e)
	token := tokenSet{Subject: "subject-a", ClientID: "client-a", AccessToken: "unit-access", Scope: directScope, ExpiresAt: time.Now().Add(time.Hour).Unix()}
	if _, e = g.connectAccount(ctx, l, "", token, nil); e == nil {
		t.Fatal("cancelled login published an account")
	}
	profiles, e := g.List(ctx)
	check(t, e)
	if len(profiles) != 0 {
		t.Fatal("unexpected cancelled registration")
	}
	_, _ = begin(t, g, "")
	id, e := g.connectAccount(ctx, g.accounts.pending, "", token, []AccountModel{{Slug: "demo", Name: "Demo"}})
	check(t, e)
	p, e := g.Get(ctx, id)
	check(t, e)
	// A session from a different account is not valid for this registration.
	token.Subject = "subject-b"
	g.vault.service.(*testVault).items.Store(strings.TrimPrefix(p.secretID, "secret:"), stringify(token))
	if _, e = g.access(ctx, p, true); e == nil {
		t.Fatal("used a different account")
	}
}
