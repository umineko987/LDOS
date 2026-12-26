package aigateway

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
)

const (
	chatGPT        = "chatgpt"
	openAIBase     = "https://api.openai.com"
	openAIResource = openAIBase + "/v1"
	issuer         = "https://auth.openai.com"
	accountsURL    = issuer + "/api/accounts"
	dynamicClient  = "dynamic_agent_client"
	directScope    = "chatgpt.tokens.use.direct"
)

type SignIn struct {
	ProviderID string `json:"provider_id,omitempty"`
	Language   string `json:"language,omitempty"`
}

// Authorization is safe to return to the UI. The start link is a one-time
// loopback redirect, so an ID token hint never passes through the webview.
type Authorization struct {
	ID         string `json:"id"`
	URL        string `json:"url,omitempty"`
	Status     string `json:"status"`
	ProviderID string `json:"provider_id,omitempty"`
	Error      string `json:"error,omitempty"`
}
type login struct {
	Authorization
	cancel                                              context.CancelFunc
	clientID, subject, verifier, nonce, state, callback string
	revision                                            int
}
type accounts struct {
	mu      sync.Mutex
	pending *login
	closed  bool
	client  *http.Client
	keys    oidc.KeySet
	locks   sync.Map // one rotating refresh token per registration
	active  map[string]map[string]context.CancelFunc
}

func newAccounts() *accounts {
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &accounts{client: client, keys: oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), client), issuer+"/.well-known/jwks.json"), active: map[string]map[string]context.CancelFunc{}}
}
func (a *accounts) lock(id string) func() {
	v, _ := a.locks.LoadOrStore(id, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}
func (a *accounts) track(ctx context.Context, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	key := uuid.NewString()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		cancel()
		return ctx, cancel
	}
	if a.active[id] == nil {
		a.active[id] = map[string]context.CancelFunc{}
	}
	a.active[id][key] = cancel
	return ctx, func() {
		cancel()
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.active[id], key)
		if len(a.active[id]) == 0 {
			delete(a.active, id)
		}
	}
}
func (a *accounts) stop(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == "" {
		a.closed = true
	}
	if p := a.pending; p != nil && (id == "" || id == p.ProviderID) && p.Status == "pending" {
		p.Status = "cancelled"
		p.URL = ""
		p.cancel()
	}
	for provider, requests := range a.active {
		if id == "" || id == provider {
			for _, cancel := range requests {
				cancel()
			}
		}
	}
}
func (g *Gateway) Close() { g.accounts.stop("") }

func (g *Gateway) hostID(ctx context.Context) (string, error) {
	var id string
	err := g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, "INSERT OR IGNORE INTO meta(key,value) VALUES('openai_host_id',?)", "urn:uuid:"+uuid.NewString()); e != nil {
			return e
		}
		return tx.QueryRowContext(ctx, "SELECT value FROM meta WHERE key='openai_host_id'").Scan(&id)
	})
	return id, err
}
func (g *Gateway) StartSignIn(ctx context.Context, req SignIn) (Authorization, error) {
	a := g.accounts
	host, err := g.hostID(ctx)
	if err != nil {
		return Authorization{}, err
	}
	l := &login{Authorization: Authorization{ID: uuid.NewString(), Status: "pending", ProviderID: req.ProviderID}, clientID: dynamicClient, nonce: oauth2.GenerateVerifier(), verifier: oauth2.GenerateVerifier(), state: oauth2.GenerateVerifier()}
	options := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(l.verifier), oauth2.SetAuthURLParam("nonce", l.nonce), oauth2.SetAuthURLParam("resource", openAIResource), oauth2.SetAuthURLParam("ext_agent_host_id", host)}
	if req.ProviderID == "" {
		options = append(options, oauth2.SetAuthURLParam("agent_name_hint", "LDOS"))
	} else {
		p, e := g.Get(ctx, req.ProviderID)
		if e != nil {
			return Authorization{}, e
		}
		if p.ChatGPT == nil {
			return Authorization{}, Invalid("provider")
		}
		r, e := g.db.QueryRow(ctx, "SELECT client_id,subject,enabled FROM ai_chatgpt_accounts WHERE provider_id=?", p.ID)
		if e != nil {
			return Authorization{}, e
		}
		l.clientID, l.subject, l.revision = Text(r["client_id"]), Text(r["subject"]), p.Revision
		if t, e := g.tokens(ctx, p); e == nil && t.IDToken != "" {
			options = append(options, oauth2.SetAuthURLParam("id_token_hint", t.IDToken))
		}
		if p.HasKey && Int(r["enabled"]) == 0 {
			options = append(options, oauth2.SetAuthURLParam("prompt", "consent"))
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.pending != nil && a.pending.Status == "pending" {
		return Authorization{}, &Failure{Code: "sign_in_busy"}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return Authorization{}, &Failure{Code: "callback_unavailable"}
	}
	addr := ln.Addr().String()
	start := "/open/" + oauth2.GenerateVerifier()
	l.callback = "http://" + addr + "/auth/callback"
	l.URL = "http://" + addr + start
	cfg := oauth2.Config{ClientID: l.clientID, RedirectURL: l.callback, Endpoint: oauth2.Endpoint{AuthURL: accountsURL + "/authorize"}, Scopes: []string{"openid", "profile", "email", "offline_access", "resource.invoke", directScope}}
	target := cfg.AuthCodeURL(l.state, options...)
	lifetime, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	l.cancel = cancel
	a.pending = l
	var once sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if r.Method != "GET" || r.Host != addr {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == start {
			// Keep the manual fallback available until the browser actually opens it.
			a.mu.Lock()
			unused := l.Status == "pending" && l.URL != "" && lifetime.Err() == nil
			l.URL = ""
			a.mu.Unlock()
			if !unused {
				w.WriteHeader(http.StatusGone)
				return
			}
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusFound)
			return
		}
		if r.URL.Path != "/auth/callback" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q, e := url.ParseQuery(r.URL.RawQuery)
		if e != nil || len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(l.state)) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		once.Do(func() { go g.finishSignIn(lifetime, l, q) })
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		message := "Return to LDOS to check sign-in. You can close this tab."
		if strings.HasPrefix(req.Language, "zh") {
			message = "请返回 LDOS 查看登录结果。现在可以关闭此标签页。"
		}
		_, _ = io.WriteString(w, message)
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 4 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 16384}
	go func() {
		if e := srv.Serve(ln); e != nil && !errors.Is(e, http.ErrServerClosed) {
			cancel()
		}
	}()
	go func() {
		<-lifetime.Done()
		a.mu.Lock()
		if l.Status == "pending" {
			l.Status = "failed"
			l.Error = "sign_in_expired"
			l.URL = ""
		}
		a.mu.Unlock()
		closeCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_ = srv.Shutdown(closeCtx)
		_ = srv.Close()
	}()
	return l.Authorization, nil
}
func (g *Gateway) SignInStatus(id string, cancel bool) (Authorization, error) {
	a := g.accounts
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.pending
	if l == nil || l.ID != id {
		return Authorization{}, &Failure{Code: "sign_in_expired"}
	}
	if cancel && l.Status == "pending" {
		l.Status = "cancelled"
		l.URL = ""
		l.cancel()
	}
	return l.Authorization, nil
}
func (g *Gateway) finishSignIn(ctx context.Context, l *login, q url.Values) {
	defer l.cancel()
	id, err := g.exchange(ctx, l, q)
	a := g.accounts
	a.mu.Lock()
	defer a.mu.Unlock()
	if l.Status != "pending" {
		return
	}
	l.URL = ""
	if err == nil {
		l.Status = "completed"
		l.ProviderID = id
		return
	}
	l.Status = "failed"
	l.Error = "sign_in_failed"
	var f *Failure
	if errors.As(err, &f) {
		l.Error = f.Code
	}
}
func (g *Gateway) exchange(ctx context.Context, l *login, q url.Values) (string, error) {
	if q.Get("error") == "access_denied" {
		return "", &Failure{Code: "consent_declined"}
	}
	if q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" || len(q["client_id"]) > 1 {
		return "", &Failure{Code: "sign_in_failed"}
	}
	clientID := q.Get("client_id")
	if l.clientID != dynamicClient {
		if q.Has("client_id") && clientID != l.clientID {
			return "", &Failure{Code: "account_mismatch"}
		}
		clientID = l.clientID
	}
	if clientID == dynamicClient || !remoteID.MatchString(clientID) {
		return "", &Failure{Code: "invalid_registration"}
	}
	t, e := g.grant(ctx, url.Values{"client_id": {clientID}, "grant_type": {"authorization_code"}, "code": {q.Get("code")}, "redirect_uri": {l.callback}, "code_verifier": {l.verifier}, "resource": {openAIResource}})
	if e != nil {
		return "", e
	}
	verifier := oidc.NewVerifier(issuer, g.accounts.keys, &oidc.Config{ClientID: clientID, SupportedSigningAlgs: []string{oidc.RS256}})
	token, e := verifier.Verify(ctx, t.IDToken)
	if e != nil || token.Subject == "" || token.Nonce != l.nonce {
		return "", &Failure{Code: "invalid_identity"}
	}
	if l.subject != "" && token.Subject != l.subject {
		return "", &Failure{Code: "account_mismatch"}
	}
	var claims struct {
		Email string `json:"email"`
	}
	_ = token.Claims(&claims)
	t.ClientID = clientID
	t.Subject = token.Subject
	models := []AccountModel{}
	if t.enabled() {
		if list, e := g.catalog(ctx, t.AccessToken); e == nil {
			models = list
		}
	}
	return g.connectAccount(ctx, l, claims.Email, t, models)
}
