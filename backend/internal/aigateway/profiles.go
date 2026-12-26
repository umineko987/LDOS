package aigateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/network"
	"ldos/backend/internal/store"
)

type Poll struct {
	Path     string `json:"path"`
	ID       string `json:"id"`
	Status   string `json:"status"`
	Success  string `json:"success"`
	Failed   string `json:"failed"`
	Result   string `json:"result"`
	Interval int    `json:"interval"`
}
type Profile struct {
	Capability   string            `json:"capability,omitempty"`
	LegacyEdit   bool              `json:"legacy_edit,omitempty"`
	Template     string            `json:"template,omitempty"`
	Stream       *bool             `json:"stream,omitempty"`
	ID           string            `json:"id"`
	Revision     int               `json:"revision"`
	Name         string            `json:"name"`
	BaseURL      string            `json:"base_url"`
	Protocol     string            `json:"protocol"`
	Model        string            `json:"model"`
	Preset       string            `json:"preset"`
	ToolModel    string            `json:"tool_model,omitempty"`
	Path         string            `json:"path,omitempty"`
	ListPath     string            `json:"list_path,omitempty"`
	Auth         string            `json:"auth"`
	Header       string            `json:"header,omitempty"`
	Env          string            `json:"env,omitempty"`
	HasKey       bool              `json:"has_key"`
	Proxy        string            `json:"proxy"`
	Encoding     string            `json:"encoding,omitempty"`
	Concurrency  int               `json:"concurrency"`
	Timeout      int               `json:"timeout"`
	UnitPrice    *float64          `json:"unit_price"`
	Currency     string            `json:"currency"`
	Parameters   Object            `json:"parameters"`
	Routing      []string          `json:"routing,omitempty"`
	Omit         []string          `json:"omit,omitempty"`
	Poll         *Poll             `json:"poll,omitempty"`
	Result       string            `json:"result,omitempty"`
	Roles        []string          `json:"roles"`
	Capabilities map[string]string `json:"capabilities,omitempty"`
	Storage      string            `json:"storage,omitempty"`
	ChatGPT      *AccountInfo      `json:"chatgpt,omitempty"`
	secretID     string
	discoveryKey string // Ephemeral, never staged on disk or returned through JSON.
}
type Update struct {
	Profile  Profile `json:"profile"`
	Key      string  `json:"key,omitempty"`
	ClearKey bool    `json:"clear_key,omitempty"`
}
type Gateway struct {
	db        *store.Store
	directory string
	localPort int
	mu        sync.Mutex
	active    map[string]int
	changed   chan struct{}
	vault     vault
	accounts  *accounts
}

func New(db *store.Store, settingsDir string, localPort int) *Gateway {
	return &Gateway{vault: vault{service: desktopKeyring{}}, accounts: newAccounts(), db: db, directory: filepath.Join(settingsDir, "ai-credentials"), localPort: localPort, active: map[string]int{}, changed: make(chan struct{})}
}

var paths = map[string]string{Chat: "/v1/chat/completions", Responses: "/v1/responses", Edits: "/v1/images/edits", Generations: "/v1/images/generations", Interactions: "/v1beta/interactions", Gemini: "/v1beta/models/{model}:generateContent", Ark: "/api/v3/images/generations", BytePlus: "/api/v3/images/generations", Router: "/api/v1/images", Async: ""}
var (
	headerName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{1,63}$`)
	modelName  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._:/@+-]{0,199}$`)
	envName    = regexp.MustCompile(`^LDOS_AI_[A-Z][A-Z0-9_]{0,80}$`)
	fieldName  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,100}$`)
	fieldPath  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*(\.[a-zA-Z0-9_-]+)*$`)
)

func isLocal(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }
func validPath(s string) bool {
	if s == "" {
		return true
	}
	return len(s) < 600 && strings.HasPrefix(s, "/") && !strings.Contains(s, "//") && !strings.Contains(s, "..") && !strings.ContainsAny(s, "\\?#% \t\r\n")
}

// Only the two official base paths are trusted. Do not case-fold the path,
// normalize an arbitrary relay, or accept userinfo, suffixes or other ports.
func canonicalBase(raw string) string {
	origin, v1 := strings.CutSuffix(strings.TrimSuffix(raw, "/"), "/v1")
	origin = strings.TrimSuffix(origin, ":443")
	if len(origin) != len(openAIBase) || !strings.EqualFold(origin, openAIBase) {
		return raw
	}
	if v1 {
		return openAIResource
	}
	return openAIBase
}

func (p Profile) Endpoint(path string) string {
	if path == "" {
		path = p.Path
		if path == "" {
			path = paths[p.Protocol]
		}
	}
	path = strings.ReplaceAll(path, "{model}", url.PathEscape(p.Model))
	base := strings.TrimRight(canonicalBase(p.BaseURL), "/")
	// Both https://host and https://host/prefix/v1 are common relay inputs.
	for _, prefix := range []string{"/api/v3", "/api/v1", "/v1beta", "/v1"} {
		if strings.HasSuffix(base, prefix) && strings.HasPrefix(path, prefix+"/") {
			path = strings.TrimPrefix(path, prefix)
			break
		}
	}
	return base + path
}
func (p Profile) textCompatible() bool { return p.Protocol == Responses || p.Protocol == Chat }
func (p Profile) Supports(role string) bool {
	switch role {
	case observation:
		return p.CanObserve()
	case TextCapability:
		return p.textCompatible() && p.Capability != ImageCapability
	case "edit":
		return p.Auth != chatGPT && p.Capability != TextCapability
	}
	return false
}
func (p *Profile) Validate(localPort int) error {
	p.Name = strings.TrimSpace(p.Name)
	p.Model = strings.TrimSpace(p.Model)
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	if strings.HasSuffix(p.BaseURL, "//") {
		return Invalid("base_url")
	}
	p.BaseURL = canonicalBase(strings.TrimSuffix(p.BaseURL, "/"))
	t, e := network.ValidateSyntax(p.BaseURL, true)
	u, ue := url.Parse(p.BaseURL)
	if e != nil || ue != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(p.BaseURL, "?#") || !validPath(u.EscapedPath()) {
		return Invalid("base_url")
	}
	if isLocal(t.Hostname) {
		if t.Port == localPort {
			return Invalid("base_url")
		}
	} else if _, e = network.ValidateSyntax(p.BaseURL, false); e != nil || t.Scheme != "https" {
		return Invalid("base_url")
	}
	if p.Name == "" || len(p.Name) > 180 || !modelName.MatchString(p.Model) || strings.Contains(p.Model, "..") || p.ToolModel != "" && !modelName.MatchString(p.ToolModel) {
		return Invalid("model")
	}
	if _, ok := paths[p.Protocol]; !ok || p.Protocol == Async && (p.Path == "" || p.Poll == nil) {
		return Invalid("protocol")
	}
	if p.Preset != "" && Preset(p.Preset).ID == "" {
		return Invalid("preset")
	}
	if !validPath(p.Path) || !validPath(p.ListPath) || p.Result != "" && !fieldPath.MatchString(p.Result) {
		return Invalid("path")
	}
	if p.Poll != nil {
		a := p.Poll
		states := map[string]bool{}
		for _, group := range []string{a.Success, a.Failed} {
			for state := range strings.SplitSeq(group, ",") {
				state = strings.TrimSpace(state)
				if state == "" || len(state) > 100 || states[state] {
					return Invalid("poll")
				}
				states[state] = true
			}
		}
		if !validPath(a.Path) || strings.Count(a.Path, "{id}") != 1 || !fieldPath.MatchString(a.ID) || !fieldPath.MatchString(a.Status) || !fieldPath.MatchString(a.Result) || a.Failed == "" || a.Success == "" || a.Interval < 1 || a.Interval > 120 {
			return Invalid("poll")
		}
	}
	if p.Auth == "" {
		p.Auth = "bearer"
	}
	if !slices.Contains([]string{"none", "bearer", "header", "google"}, p.Auth) {
		return Invalid("auth")
	}
	if p.Auth == "header" && (!headerName.MatchString(p.Header) || !strings.HasPrefix(strings.ToLower(p.Header), "x-") && strings.ToLower(p.Header) != "api-key") {
		return Invalid("header")
	}
	if p.Env != "" && !envName.MatchString(p.Env) {
		return Invalid("env")
	}
	if p.Proxy == "" {
		p.Proxy = "direct"
	}
	if p.Proxy != "direct" && p.Proxy != "system" {
		return Invalid("proxy")
	}
	if p.Encoding == "" {
		if p.Protocol == Edits {
			p.Encoding = "multipart"
		} else {
			p.Encoding = "json"
		}
	}
	if p.Encoding != "json" && (p.Encoding != "multipart" || p.Protocol != Edits && p.Protocol != Async) {
		return Invalid("encoding")
	}
	if p.Timeout == 0 {
		p.Timeout = 180
	}
	if p.Concurrency == 0 {
		p.Concurrency = 2
	}
	if p.Currency == "" {
		p.Currency = "USD"
	}
	if p.Concurrency < 1 || p.Concurrency > 8 || p.Timeout < 5 || p.Timeout > 3600 || p.UnitPrice != nil && (*p.UnitPrice < 0 || *p.UnitPrice > 100000) || !slices.Contains([]string{"CNY", "USD", "EUR"}, p.Currency) {
		return Invalid("limits")
	}
	if p.Roles == nil {
		p.Roles = []string{}
	}
	for _, role := range p.Roles {
		if role == storedRole(TextCapability) {
			role = TextCapability
		}
		if !p.Supports(role) {
			return Invalid("roles")
		}
	}
	if len(p.Routing) > 12 || len(p.Routing) > 0 && p.Protocol != Router && p.Protocol != Chat {
		return Invalid("routing")
	}
	for _, host := range p.Routing {
		if !modelName.MatchString(host) {
			return Invalid("routing")
		}
	}
	if p.Parameters == nil {
		p.Parameters = Object{}
	}
	if e = ValidateExtra(p.Parameters); e != nil {
		return e
	}
	for _, k := range p.Omit {
		if !allowedField(k) {
			return Invalid("omit")
		}
	}
	return nil
}
func allowedField(k string) bool {
	if !fieldName.MatchString(k) {
		return false
	}
	key := strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(k))
	for _, forbidden := range []string{"apikey", "authorization", "cookie", "secret", "password", "credential", "endpoint", "callback", "webhook", "headers", "proxy", "baseurl", "accesstoken", "url", "fileid", "previousresponseid", "previousinteractionid", "fallback", "models", "redirect", "requestpath", "fileuri", "filedata", "inputimage", "modelid", "deployment", "systeminstruction", "contenturi", "imagebytes", "toolconfig", "tooldefinition", "functiondeclaration", "requestheader", "authheader", "cachedcontent", "bearertoken", "overridemodel", "routing", "providerorder", "modelalias", "approval", "budget", "extrabody", "baseimage", "referenceimage", "sourceimage", "targetimage", "promptimage", "modelname", "modeloverride", "functioncall", "toolcalls", "resourceuri", "systemprompt", "userprompt"} {
		if strings.Contains(key, forbidden) {
			return false
		}
	}
	return !slices.Contains(strings.Fields("model input inputs prompt image images imageurl imageurls mask markup referenceimages inputreferences messages contents instructions tools toolchoice functions functioncall inlinedata safetysettings imageinput data role provider path auth api token method body streamoptions extraheaders content parts roleid system instructions instruction assistant contents promptid ref references reference source asset assets assetid assetids datasetid dataset imagesource inputdata file files uri headers cookies audio video streamurl user text conversations conversation session sessionid interactionid inputfile inputtext tools toolresult toolcalls toolname function functionschema functioncalls codeexecution websearch code mcp rawbody request extra extraoptions prompttemplate"), key)
}
func ValidateExtra(params Object) error {
	if len(stringify(params)) > 32768 {
		return Invalid("parameters")
	}
	var walk func(any, int) bool
	walk = func(value any, depth int) bool {
		if depth > 8 {
			return false
		}
		switch v := value.(type) {
		case Object:
			for k, sub := range v {
				if !allowedField(k) || strings.EqualFold(k, "store") || !walk(sub, depth+1) {
					return false
				}
			}
		case []any:
			for _, sub := range v {
				if !walk(sub, depth+1) {
					return false
				}
			}
		case string:
			trimmed := strings.ToLower(strings.TrimSpace(v))
			if strings.Contains(v, "://") || strings.HasPrefix(trimmed, "data:") || strings.HasPrefix(trimmed, "file:") || strings.HasPrefix(trimmed, "//") || len(v) > 4096 {
				return false
			}
		}
		return true
	}
	for k, v := range params {
		if !allowedField(k) || strings.EqualFold(k, "store") && (k != "store" || v != false) || !walk(v, 1) {
			return Invalid("parameters")
		}
	}
	return nil
}
func stamp() float64 { return float64(time.Now().UnixMicro()) / 1e6 }
func (g *Gateway) profiles(ctx context.Context, id string) ([]Profile, error) {
	rows, e := g.db.QueryRows(ctx, `SELECT p.*,coalesce((SELECT json_group_array(role) FROM ai_roles WHERE provider_id=p.id),'[]') roles,
 coalesce((SELECT json_group_object(parameter,state) FROM ai_capabilities WHERE provider_id=p.id AND revision=p.revision),'{}') caps, a.enabled, a.models_json
 FROM ai_providers p LEFT JOIN ai_chatgpt_accounts a ON a.provider_id=p.id WHERE ?='' OR p.id=? ORDER BY p.updated_at DESC`, id, id)
	if e != nil {
		return nil, e
	}
	out := []Profile{}
	for _, r := range rows {
		var p Profile
		if json.Unmarshal([]byte(Text(r["profile_json"])), &p) != nil {
			return nil, Invalid("stored_profile")
		}
		p.BaseURL = canonicalBase(p.BaseURL)
		// Old profiles recorded their original roles in the JSON. Those
		// roles are evidence of capability, never the current defaults.
		if p.Capability == "" && slices.Contains(p.Roles, "edit") {
			p.LegacyEdit = true
		}
		if json.Unmarshal([]byte(Text(r["roles"])), &p.Roles) != nil || json.Unmarshal([]byte(Text(r["caps"])), &p.Capabilities) != nil {
			return nil, Invalid("stored_profile")
		}
		p.secretID = Text(r["secret_id"])
		p.Storage, p.HasKey = g.vault.storage(p.secretID)
		if p.Env != "" {
			p.Storage = "environment"
			p.HasKey = os.Getenv(p.Env) != ""
		}
		if p.Auth == chatGPT {
			info := &AccountInfo{Enabled: Int(r["enabled"]) == 1 && p.HasKey}
			if json.Unmarshal([]byte(Text(r["models_json"])), &info.Models) != nil {
				return nil, Invalid("stored_profile")
			}
			p.ChatGPT = info
		}
		out = append(out, p)
	}
	return out, nil
}
func (g *Gateway) List(ctx context.Context) ([]Profile, error) { return g.profiles(ctx, "") }
func (g *Gateway) Get(ctx context.Context, id string) (Profile, error) {
	if id == "" {
		return Profile{}, Invalid("provider")
	}
	items, e := g.profiles(ctx, id)
	if e != nil {
		return Profile{}, e
	}
	if len(items) != 1 {
		return Profile{}, &Failure{Code: "provider_missing"}
	}
	return items[0], nil
}
func (g *Gateway) Role(ctx context.Context, role string) (Profile, error) {
	items, e := g.List(ctx)
	if e != nil {
		return Profile{}, e
	}
	for _, p := range items {
		if slices.Contains(p.Roles, role) {
			return p, nil
		}
	}
	return Profile{}, &Failure{Code: "provider_missing", Parameter: role}
}
func (g *Gateway) secretRoot() (*gallerycatalog.SafeRoot, error) {
	if !filepath.IsAbs(g.directory) {
		return nil, Invalid("settings_dir")
	}
	if err := os.MkdirAll(g.directory, 0700); err != nil {
		return nil, err
	}
	root, e := gallerycatalog.OpenSafeRoot(g.directory)
	if e != nil {
		return nil, e
	}
	st, e := os.Lstat(g.directory)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		root.Close()
		return nil, Invalid("secret_permissions")
	}
	return root, nil
}
func (g *Gateway) key(ctx context.Context, p Profile) (string, error) {
	if p.Auth == "none" {
		return "", nil
	}
	var key string
	if p.discoveryKey != "" {
		key = p.discoveryKey
	} else if p.Env != "" {
		key = os.Getenv(p.Env)
	} else if strings.Contains(p.secretID, ":") {
		key = g.vault.read(ctx, p.secretID)
	} else if p.secretID != "" {
		root, e := g.secretRoot()
		if e != nil {
			return "", Invalid("key")
		}
		defer root.Close()
		b, _, _, e := root.ReadVersion(p.secretID, 8192)
		if e != nil {
			return "", Invalid("key")
		}
		key = string(b)
	}
	if key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return "", &Failure{Code: "key_missing"}
	}
	return key, nil
}
func (g *Gateway) removeKey(id string) {
	if id == "" {
		return
	}
	if strings.Contains(id, ":") {
		g.vault.clear(context.Background(), id)
		return
	}
	r, e := g.secretRoot()
	if e == nil {
		defer r.Close()
		_ = r.Remove(id, nil)
	}
}

// DiscoverDraft performs only a model-list GET. A credential already saved
// for one service may not follow a draft to a new origin.
func (g *Gateway) DiscoverDraft(ctx context.Context, update Update) ([]string, error) {
	if update.Profile.Model == "" {
		update.Profile.Model = "discovery"
	}
	p, _, e := g.prepareUpdate(ctx, update)
	if e != nil {
		return nil, e
	}
	p.discoveryKey = update.Key
	return g.Discover(ctx, p)
}
func (g *Gateway) prepareUpdate(ctx context.Context, update Update) (Profile, Profile, error) {
	p := update.Profile
	p.ChatGPT = nil
	p.Storage = ""
	p.discoveryKey = ""
	p.secretID = ""
	p.Capabilities = nil
	p.HasKey = false
	if e := p.Validate(g.localPort); e != nil {
		return Profile{}, Profile{}, e
	}
	if len(update.Key) > 8192 || strings.ContainsAny(update.Key, "\x00\r\n") || update.Key != "" && (p.Env != "" || p.Auth == "none" || update.ClearKey) {
		return Profile{}, Profile{}, Invalid("key")
	}
	var old Profile
	if p.ID != "" {
		var e error
		old, e = g.Get(ctx, p.ID)
		if e != nil {
			return Profile{}, Profile{}, e
		}
		if old.Auth == chatGPT {
			return Profile{}, Profile{}, Invalid("auth")
		}
		if old.Revision != p.Revision {
			return Profile{}, Profile{}, &Failure{Code: "revision_changed"}
		}
		if old.BaseURL != p.BaseURL && (old.secretID != "" || old.Env != "") && update.Key == "" && !update.ClearKey && p.Auth != "none" {
			return Profile{}, Profile{}, Invalid("reenter_key")
		}
	} else {
		p.ID = uuid.NewString()
	}
	p.Revision = old.Revision + 1
	p.LegacyEdit = p.Capability == "" && p.textCompatible() && (old.LegacyEdit || slices.Contains(old.Roles, "edit") || slices.Contains(p.Roles, "edit"))
	if !update.ClearKey && p.Env == "" && p.Auth != "none" {
		p.secretID = old.secretID
	}
	return p, old, nil
}
func (g *Gateway) Save(ctx context.Context, update Update) (Profile, error) {
	if update.Profile.Auth == chatGPT {
		return g.saveAccountModel(ctx, update)
	}
	p, old, e := g.prepareUpdate(ctx, update)
	if e != nil {
		return Profile{}, e
	}
	sid := p.secretID
	if update.Key != "" && p.OfficialOpenAI() {
		sid = g.vault.write(ctx, update.Key)
	} else if update.Key != "" {
		r, e := g.secretRoot()
		if e != nil {
			return Profile{}, Invalid("secret_permissions")
		}
		defer r.Close()
		sid = uuid.NewString()
		if e = r.CreatePrivate(sid, []byte(update.Key)); e != nil {
			return Profile{}, Invalid("secret_write")
		}
	}
	e = g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		var res sql.Result
		var err error
		if old.ID == "" {
			res, err = tx.ExecContext(ctx, `INSERT INTO ai_providers(id,revision,profile_json,secret_id,updated_at) VALUES(?,?,?,?,?)`, p.ID, p.Revision, stringify(p), sid, stamp())
		} else {
			res, err = tx.ExecContext(ctx, `UPDATE ai_providers SET revision=?,profile_json=?,secret_id=?,updated_at=? WHERE id=? AND revision=?`, p.Revision, stringify(p), sid, stamp(), p.ID, old.Revision)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &Failure{Code: "revision_changed"}
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM ai_roles WHERE provider_id=?", p.ID); err != nil {
			return err
		}
		for _, role := range p.Roles {
			if err = assignRole(ctx, tx, role, p.ID, p.Revision); err != nil {
				return err
			}
		}
		return nil
	})
	if e != nil {
		if sid != old.secretID {
			g.removeKey(sid)
		}
		return Profile{}, e
	}
	if old.secretID != sid {
		g.removeKey(old.secretID)
	}
	return g.Get(ctx, p.ID)
}
func (g *Gateway) Delete(ctx context.Context, id string, revision int) error {
	p, e := g.Get(ctx, id)
	if e != nil {
		return e
	}
	if p.Auth == chatGPT && p.HasKey {
		return &Failure{Code: "sign_out_first"}
	}
	e = g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, "DELETE FROM ai_providers WHERE id=? AND revision=?", id, revision)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &Failure{Code: "revision_changed"}
		}
		return nil
	})
	if e == nil {
		g.removeKey(p.secretID)
	}
	return e
}
func (g *Gateway) authorize(p Profile, r *http.Request) error {
	if p.Auth == chatGPT {
		return Invalid("auth")
	}
	key, e := g.key(r.Context(), p)
	if e != nil {
		return e
	}
	switch p.Auth {
	case "bearer":
		r.Header.Set("Authorization", "Bearer "+key)
	case "header":
		r.Header.Set(p.Header, key)
	case "google":
		r.Header.Set("x-goog-api-key", key)
	case "none":
	default:
		return errors.New("unknown authentication")
	}
	return nil
}
