package aigateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
)

type AccountModel struct {
	Slug string `json:"slug"`
	Name string `json:"display_name"`
}
type AccountInfo struct {
	Enabled bool           `json:"enabled"`
	Models  []AccountModel `json:"models"`
}
type SignOutResult struct {
	Revoked bool `json:"revoked"`
	Cleared bool `json:"cleared"`
}
type tokenSet struct {
	ClientID     string `json:"client_id"`
	Subject      string `json:"subject"`
	IDToken      string `json:"id_token"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	ExpiresAt    int64  `json:"expires_at"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
}

func (t tokenSet) enabled() bool { return slices.Contains(strings.Fields(t.Scope), directScope) }
func (g *Gateway) tokens(ctx context.Context, p Profile) (tokenSet, error) {
	var t tokenSet
	if p.Auth != chatGPT || !p.HasKey || json.Unmarshal([]byte(g.vault.read(ctx, p.secretID)), &t) != nil || t.AccessToken == "" || t.ClientID == "" || t.Subject == "" {
		return tokenSet{}, &Failure{Code: "sign_in_required"}
	}
	// The vault reference and the registered identity must agree, even after
	// a profile is restored from a backup or a login is cancelled mid-flight.
	row, e := g.db.QueryRow(ctx, "SELECT client_id,subject FROM ai_chatgpt_accounts WHERE provider_id=?", p.ID)
	if e != nil {
		return tokenSet{}, e
	}
	if Text(row["client_id"]) != t.ClientID || Text(row["subject"]) != t.Subject {
		return tokenSet{}, &Failure{Code: "account_mismatch"}
	}
	return t, nil
}
func (g *Gateway) grant(ctx context.Context, form url.Values) (tokenSet, error) {
	var t tokenSet
	req, _ := http.NewRequestWithContext(ctx, "POST", accountsURL+"/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.accounts.client.Do(req)
	if err != nil {
		return t, connectionFailure(ctx, false)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if e != nil {
		return t, connectionFailure(ctx, false)
	}
	if resp.StatusCode != 200 {
		var obj Object
		_ = json.Unmarshal(b, &obj)
		code := Text(obj["error"])
		if code == "" {
			code = Text(asObject(obj["error"])["code"])
		}
		switch code {
		case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused":
			return t, &Failure{Code: "sign_in_required", HTTP: resp.StatusCode}
		case "invalid_client":
			return t, &Failure{Code: "invalid_registration", HTTP: resp.StatusCode}
		}
		return t, &Failure{Code: "authorization_failed", HTTP: resp.StatusCode}
	}
	if json.Unmarshal(b, &t) != nil || t.AccessToken == "" || strings.ContainsAny(t.AccessToken, "\r\n\x00") || !strings.EqualFold(t.TokenType, "bearer") || t.ExpiresIn <= 0 {
		return t, &Failure{Code: "invalid_response"}
	}
	t.ExpiresAt = time.Now().Unix() + int64(t.ExpiresIn)
	return t, nil
}
func (g *Gateway) catalog(ctx context.Context, token string) ([]AccountModel, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", openAIResource+"/models", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, e := g.accounts.client.Do(req)
	if e != nil {
		return nil, connectionFailure(ctx, false)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, accountFailure(resp)
	}
	var data struct {
		Models []struct {
			Slug       string `json:"slug"`
			Name       string `json:"display_name"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&data) != nil || data.Models == nil {
		return nil, &Failure{Code: "invalid_response"}
	}
	models := []AccountModel{}
	seen := map[string]bool{}
	for _, m := range data.Models {
		if m.Visibility != "list" || !modelName.MatchString(m.Slug) || seen[m.Slug] {
			continue
		}
		seen[m.Slug] = true
		if m.Name == "" || len(m.Name) > 256 {
			m.Name = m.Slug
		}
		models = append(models, AccountModel{m.Slug, m.Name})
	}
	return models, nil
}
func available(models []AccountModel, slug string) bool {
	return slices.ContainsFunc(models, func(m AccountModel) bool { return m.Slug == slug })
}
func chooseModel(models []AccountModel, previous string) string {
	if available(models, previous) {
		return previous
	}
	if len(models) > 0 {
		return models[0].Slug
	}
	return ""
}
func (g *Gateway) connectAccount(ctx context.Context, l *login, email string, t tokenSet, models []AccountModel) (string, error) {
	unlock := g.accounts.lock(l.ProviderID)
	defer unlock()
	id := l.ProviderID
	sid := g.vault.write(ctx, stringify(t))
	var oldRef string
	// Cancellation and publication of the new profile have a single ordering.
	// Never hold this lock during a network request or keyring interaction.
	a := g.accounts
	a.mu.Lock()
	if ctx.Err() != nil || a.pending != l || l.Status != "pending" || a.closed {
		a.mu.Unlock()
		g.removeKey(sid)
		return "", &Failure{Code: "sign_in_expired"}
	}
	e := g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		if id == "" {
			id = uuid.NewString()
			name := "ChatGPT · " + id[:8]
			if len(email) < 128 && strings.Contains(email, "@") && !strings.ContainsAny(email, "\r\n") {
				name = email + " · " + id[:8]
			}
			p := Profile{ID: id, Revision: 1, Name: name, BaseURL: openAIBase, Protocol: Responses, Model: chooseModel(models, ""), Auth: chatGPT, Proxy: "system", Encoding: "json", Concurrency: 1, Timeout: 180, Currency: "USD", Parameters: Object{}, Roles: []string{}}
			if _, err := tx.ExecContext(ctx, "INSERT INTO ai_providers(id,revision,profile_json,secret_id,updated_at) VALUES(?,?,?,?,?)", id, 1, stringify(p), sid, stamp()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO ai_chatgpt_accounts(provider_id,client_id,subject,enabled,models_json) VALUES(?,?,?,?,?)", id, t.ClientID, t.Subject, t.enabled(), stringify(models)); err != nil {
				return &Failure{Code: "invalid_registration"}
			}
		} else {
			var raw string
			if e := tx.QueryRowContext(ctx, "SELECT profile_json,secret_id FROM ai_providers WHERE id=? AND revision=?", id, l.revision).Scan(&raw, &oldRef); e != nil {
				return &Failure{Code: "revision_changed"}
			}
			var p Profile
			if json.Unmarshal([]byte(raw), &p) != nil || p.Auth != chatGPT {
				return Invalid("stored_profile")
			}
			p.Revision++
			p.Model = chooseModel(models, p.Model)
			if _, e := tx.ExecContext(ctx, "UPDATE ai_providers SET revision=?,profile_json=?,secret_id=?,updated_at=? WHERE id=?", p.Revision, stringify(p), sid, stamp(), id); e != nil {
				return e
			}
			res, e := tx.ExecContext(ctx, "UPDATE ai_chatgpt_accounts SET enabled=?,models_json=? WHERE provider_id=? AND client_id=? AND subject=?", t.enabled(), stringify(models), id, t.ClientID, t.Subject)
			if e != nil {
				return e
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return &Failure{Code: "account_mismatch"}
			}
		}
		if t.enabled() && len(models) > 0 {
			_, e := tx.ExecContext(ctx, "INSERT OR IGNORE INTO ai_roles(role,provider_id) VALUES('agent',?)", id)
			return e
		}
		return nil
	})
	if e == nil {
		l.Status = "completed"
		l.URL = ""
		l.ProviderID = id
	}
	a.mu.Unlock()
	if e != nil {
		g.removeKey(sid)
		return "", e
	}
	if oldRef != "" {
		g.removeKey(oldRef)
	}
	return id, nil
}

// Only the selected model and text default are editable. Never accept a URL,
// header, parameter or extra credential from the general profile editor.
func (g *Gateway) saveAccountModel(ctx context.Context, u Update) (Profile, error) {
	in := u.Profile
	unlock := g.accounts.lock(in.ID)
	defer unlock()
	p, e := g.Get(ctx, in.ID)
	if e != nil {
		return Profile{}, e
	}
	if p.ChatGPT == nil || in.BaseURL != p.BaseURL || in.Protocol != Responses || in.Path != "" || in.ListPath != "" || in.Env != "" || u.Key != "" || u.ClearKey || len(in.Parameters) > 0 || len(in.Roles) > 1 || len(in.Roles) == 1 && in.Roles[0] != "agent" {
		return Profile{}, Invalid("auth")
	}
	if p.Revision != in.Revision {
		return Profile{}, &Failure{Code: "revision_changed"}
	}
	if !p.HasKey || !p.ChatGPT.Enabled || !available(p.ChatGPT.Models, in.Model) {
		return Profile{}, Invalid("model")
	}
	p.Model = in.Model
	p.Revision++
	p.ChatGPT = nil
	p.Storage = ""
	p.HasKey = false
	p.Capabilities = nil
	p.Roles = []string{}
	e = g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		r, e := tx.ExecContext(ctx, "UPDATE ai_providers SET revision=?,profile_json=?,updated_at=? WHERE id=? AND revision=?", p.Revision, stringify(p), stamp(), p.ID, in.Revision)
		if e != nil {
			return e
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return &Failure{Code: "revision_changed"}
		}
		if len(in.Roles) == 1 {
			_, e = tx.ExecContext(ctx, "INSERT OR REPLACE INTO ai_roles(role,provider_id) VALUES('agent',?)", p.ID)
		} else {
			_, e = tx.ExecContext(ctx, "DELETE FROM ai_roles WHERE provider_id=?", p.ID)
		}
		return e
	})
	if e != nil {
		return Profile{}, e
	}
	return g.Get(ctx, p.ID)
}
func (g *Gateway) refreshCatalog(ctx context.Context, p Profile) ([]string, error) {
	ctx, done := g.accounts.track(ctx, p.ID)
	defer done()
	token, e := g.access(ctx, p, false)
	if e != nil {
		return nil, e
	}
	models, e := g.catalog(ctx, token)
	if e != nil {
		return nil, e
	}
	unlock := g.accounts.lock(p.ID)
	defer unlock()
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.Slug)
	}
	model := chooseModel(models, p.Model)
	e = g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, "UPDATE ai_chatgpt_accounts SET models_json=? WHERE provider_id=? AND EXISTS(SELECT 1 FROM ai_providers WHERE id=? AND revision=?)", stringify(models), p.ID, p.ID, p.Revision)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &Failure{Code: "revision_changed"}
		}
		if model != p.Model {
			p.Revision++
			p.Model = model
			p.ChatGPT = nil
			p.Storage = ""
			p.HasKey = false
			p.Capabilities = nil
			p.Roles = []string{}
			_, e = tx.ExecContext(ctx, "UPDATE ai_providers SET revision=?,profile_json=?,updated_at=? WHERE id=?", p.Revision, stringify(p), stamp(), p.ID)
		}
		return e
	})
	return ids, e
}

func (g *Gateway) access(ctx context.Context, requested Profile, inference bool) (string, error) {
	unlock := g.accounts.lock(requested.ID)
	defer unlock()
	p, e := g.Get(ctx, requested.ID)
	if e != nil {
		return "", e
	}
	if p.ChatGPT == nil || !p.HasKey {
		return "", &Failure{Code: "sign_in_required"}
	}
	if p.Revision != requested.Revision || p.Model != requested.Model {
		return "", &Failure{Code: "revision_changed"}
	}
	if !p.ChatGPT.Enabled {
		return "", &Failure{Code: "plan_disabled"}
	}
	if inference && !available(p.ChatGPT.Models, p.Model) {
		return "", &Failure{Code: "model_unavailable"}
	}
	t, e := g.tokens(ctx, p)
	if e != nil {
		return "", e
	}
	if !t.enabled() {
		return "", &Failure{Code: "plan_disabled"}
	}
	if t.ExpiresAt > time.Now().Unix()+90 {
		return t.AccessToken, nil
	}
	if t.RefreshToken == "" {
		return "", &Failure{Code: "sign_in_required"}
	}
	next, e := g.grant(ctx, url.Values{"grant_type": {"refresh_token"}, "client_id": {t.ClientID}, "refresh_token": {t.RefreshToken}, "resource": {openAIResource}})
	if e != nil {
		var f *Failure
		if errors.As(e, &f) && f.Code == "sign_in_required" {
			_, _ = g.disconnect(p)
		}
		return "", e
	}
	if next.RefreshToken == "" {
		next.RefreshToken = t.RefreshToken
	}
	if next.Scope == "" {
		next.Scope = t.Scope
	}
	// A refreshed ID token is optional. A new identity must never replace a
	// registration silently, even if the provider also rotated its refresh token.
	if next.IDToken == "" {
		next.IDToken = t.IDToken
	} else {
		verify := oidc.NewVerifier(issuer, g.accounts.keys, &oidc.Config{ClientID: t.ClientID, SupportedSigningAlgs: []string{oidc.RS256}})
		identity, err := verify.Verify(ctx, next.IDToken)
		if err != nil || identity.Subject != t.Subject {
			_, _ = g.disconnect(p)
			return "", &Failure{Code: "invalid_identity"}
		}
	}
	next.ClientID = t.ClientID
	next.Subject = t.Subject
	// Finish persisting a rotating grant even when its caller has cancelled.
	persist := context.WithoutCancel(ctx)
	ref := g.vault.write(persist, stringify(next))
	e = g.db.WriteTransaction(persist, func(tx *sql.Tx) error {
		r, e := tx.ExecContext(persist, "UPDATE ai_providers SET secret_id=? WHERE id=? AND secret_id=?", ref, p.ID, p.secretID)
		if e != nil {
			return e
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return &Failure{Code: "revision_changed"}
		}
		_, e = tx.ExecContext(persist, "UPDATE ai_chatgpt_accounts SET enabled=? WHERE provider_id=?", next.enabled(), p.ID)
		return e
	})
	if e != nil {
		g.removeKey(ref)
		return "", e
	}
	g.removeKey(p.secretID)
	if !next.enabled() {
		return "", &Failure{Code: "plan_disabled"}
	}
	return next.AccessToken, nil
}
func (g *Gateway) disconnect(p Profile) (bool, error) {
	ctx := context.Background()
	p.ChatGPT = nil
	p.Storage = ""
	p.HasKey = false
	p.Capabilities = nil
	p.Roles = []string{}
	p.Model = ""
	p.Revision++
	e := g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		r, e := tx.ExecContext(ctx, "UPDATE ai_providers SET secret_id='',revision=?,profile_json=?,updated_at=? WHERE id=? AND revision=?", p.Revision, stringify(p), stamp(), p.ID, p.Revision-1)
		if e != nil {
			return e
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return &Failure{Code: "revision_changed"}
		}
		_, e = tx.ExecContext(ctx, "UPDATE ai_chatgpt_accounts SET enabled=0,models_json='[]' WHERE provider_id=?", p.ID)
		return e
	})
	if e != nil {
		return false, e
	}
	return g.vault.clear(ctx, p.secretID), nil
}
func (g *Gateway) SignOut(ctx context.Context, id string) (SignOutResult, error) {
	if id == "" {
		return SignOutResult{}, Invalid("provider")
	}
	g.accounts.stop(id)
	unlock := g.accounts.lock(id)
	defer unlock()
	p, e := g.Get(ctx, id)
	if e != nil {
		return SignOutResult{}, e
	}
	if p.ChatGPT == nil {
		return SignOutResult{}, Invalid("provider")
	}
	t, _ := g.tokens(ctx, p)
	result := SignOutResult{Revoked: g.revoke(ctx, t)}
	result.Cleared, e = g.disconnect(p)
	return result, e
}
func (g *Gateway) revoke(ctx context.Context, t tokenSet) bool {
	if t.RefreshToken == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	data := url.Values{"client_id": {t.ClientID}, "token_type_hint": {"refresh_token"}, "token": {t.RefreshToken}}
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Duration(i*i) * 250 * time.Millisecond):
			}
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", accountsURL+"/oauth/revoke", strings.NewReader(data.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, e := g.accounts.client.Do(req)
		if e != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode < 500 {
			return resp.StatusCode == 200
		}
	}
	return false
}
