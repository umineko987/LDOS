package aigateway

import (
	"context"
	"database/sql"
	"net/url"
	"slices"
	"strings"
)

const (
	TextCapability  = "text"
	ImageCapability = "image_edit"
)

// The original installation database used these role keys. The legacy vision
// assignment has no public default and is never selected implicitly.
func storedRole(capability string) string {
	switch capability {
	case TextCapability:
		return "agent"
	case ImageCapability:
		return "edit"
	}
	return ""
}

// ServiceConfig is the supported settings surface. Protocol details are picked
// by the service template and preserved for pre-existing custom profiles.
type ServiceConfig struct {
	ID          string   `json:"id,omitempty"`
	Revision    int      `json:"revision,omitempty"`
	Capability  string   `json:"capability"`
	Template    string   `json:"template"`
	Name        string   `json:"name"`
	BaseURL     string   `json:"base_url"`
	Model       string   `json:"model"`
	Key         string   `json:"key,omitempty"`
	UnitPrice   *float64 `json:"unit_price"`
	Currency    string   `json:"currency"`
	Default     bool     `json:"default"`
	Stream      *bool    `json:"stream,omitempty"`
	SystemProxy bool     `json:"system_proxy"`
}

type ServiceInfo struct {
	CanObserve      bool         `json:"can_observe,omitempty"`
	Storage         string       `json:"storage,omitempty"`
	ID              string       `json:"id"`
	Revision        int          `json:"revision"`
	Capabilities    []string     `json:"capabilities"`
	Defaults        []string     `json:"defaults"`
	Template        string       `json:"template"`
	Name            string       `json:"name"`
	BaseURL         string       `json:"base_url"`
	Model           string       `json:"model"`
	HasKey          bool         `json:"has_key"`
	NeedsKey        bool         `json:"needs_key"`
	Local           bool         `json:"local"`
	UnitPrice       *float64     `json:"unit_price"`
	Currency        string       `json:"currency"`
	Stream          bool         `json:"stream"`
	CanChooseStream bool         `json:"can_choose_stream"`
	SystemProxy     bool         `json:"system_proxy"`
	ChatGPT         *AccountInfo `json:"chatgpt,omitempty"`
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && isLocal(u.Hostname())
}

func (p Profile) Local() bool {
	return loopbackURL(p.BaseURL)
}

func (p Profile) workbenchCapabilities() []string {
	result := []string{}
	if (p.Capability == "" || p.Capability == TextCapability) && p.textCompatible() {
		result = append(result, TextCapability)
	}
	if p.Auth == chatGPT || p.Capability == TextCapability {
		return result
	}
	if p.Capability == ImageCapability || p.LegacyEdit || slices.Contains(p.Roles, "edit") || p.Preset != "" || !p.textCompatible() {
		result = append(result, ImageCapability)
	}
	return result
}

func (p Profile) info() ServiceInfo {
	template := p.Template
	if p.Auth == chatGPT {
		template = "chatgpt"
	}
	if template == "" {
		template = "existing"
	}
	defaults := []string{}
	caps := p.workbenchCapabilities()
	for _, cap := range caps {
		if slices.Contains(p.Roles, storedRole(cap)) {
			defaults = append(defaults, cap)
		}
	}
	return ServiceInfo{
		CanObserve: p.CanObserve(), ID: p.ID, Revision: p.Revision, Capabilities: caps, Defaults: defaults, Template: template,
		Name: p.Name, BaseURL: p.BaseURL, Model: p.Model, HasKey: p.HasKey, NeedsKey: p.Auth != "none",
		Local: p.Local(), Currency: p.Currency, UnitPrice: p.UnitPrice, Stream: p.textStreaming(),
		CanChooseStream: p.Auth != chatGPT && (p.Protocol == Chat || p.Protocol == Responses),
		SystemProxy:     p.Proxy == "system", ChatGPT: p.ChatGPT, Storage: p.Storage,
	}
}

func (g *Gateway) Services(ctx context.Context) ([]ServiceInfo, error) {
	rows, err := g.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ServiceInfo, 0, len(rows))
	for _, p := range rows {
		out = append(out, p.info())
	}
	return out, nil
}

func (g *Gateway) WorkbenchProfile(ctx context.Context, capability, id string, revision int) (Profile, error) {
	role := storedRole(capability)
	if role == "" {
		return Profile{}, Invalid("capability")
	}
	var p Profile
	var err error
	if id == "" {
		p, err = g.Role(ctx, role)
	} else {
		p, err = g.Get(ctx, id)
	}
	if err != nil {
		return Profile{}, err
	}
	if revision > 0 && revision != p.Revision {
		return Profile{}, &Failure{Code: "revision_changed"}
	}
	if !slices.Contains(p.workbenchCapabilities(), capability) {
		return Profile{}, Invalid("capability")
	}
	if p.ChatGPT != nil && !p.ChatGPT.Enabled {
		return Profile{}, &Failure{Code: "sign_in_required"}
	}
	if p.Auth != "none" && !p.HasKey {
		return Profile{}, &Failure{Code: "key_missing"}
	}
	return p, nil
}

func (g *Gateway) configUpdate(ctx context.Context, c ServiceConfig) (Update, error) {
	if c.Key != "" && strings.TrimSpace(c.Key) == "" {
		return Update{}, Invalid("key")
	}
	role := storedRole(c.Capability)
	if role == "" {
		return Update{}, Invalid("capability")
	}
	p := Profile{}
	if c.ID != "" {
		var e error
		p, e = g.Get(ctx, c.ID)
		if e != nil {
			return Update{}, e
		}
		if c.Revision != p.Revision {
			return Update{}, &Failure{Code: "revision_changed"}
		}
		if !slices.Contains(p.workbenchCapabilities(), c.Capability) {
			return Update{}, Invalid("capability")
		}
		if p.Auth == chatGPT {
			if c.BaseURL != p.BaseURL || c.Template != "chatgpt" || c.Key != "" || c.Capability != TextCapability {
				return Update{}, Invalid("auth")
			}
			p.Model = c.Model
			p.Roles = []string{}
			if c.Default {
				p.Roles = []string{"agent"}
			}
			return Update{Profile: p}, nil
		}
		prior := p.info().Template
		if prior != c.Template {
			return Update{}, Invalid("template")
		}
	} else {
		p.Capability, p.Template = c.Capability, c.Template
		p.Auth = "bearer"
		switch c.Capability + ":" + c.Template {
		case "text:openai":
			p.Protocol, c.BaseURL = Responses, openAIBase
		case "text:compatible":
			p.Protocol = Chat
		case "text:openrouter":
			p.Protocol, c.BaseURL = Chat, "https://openrouter.ai/api"
		case "text:ollama", "text:lm_studio":
			p.Protocol = Chat
			if c.BaseURL == "" && c.Template == "ollama" {
				c.BaseURL = "http://127.0.0.1:11434"
			}
			if c.BaseURL == "" && c.Template == "lm_studio" {
				c.BaseURL = "http://127.0.0.1:1234"
			}
		case "image_edit:openai":
			p.Protocol, c.BaseURL = Edits, openAIBase
		case "image_edit:compatible":
			p.Protocol = Edits
		case "image_edit:google":
			p.Protocol, p.Auth, c.BaseURL = Gemini, "google", "https://generativelanguage.googleapis.com"
		case "image_edit:ark":
			p.Protocol = Ark
		case "image_edit:byteplus":
			p.Protocol = BytePlus
		case "image_edit:openrouter":
			p.Protocol, c.BaseURL = Chat, "https://openrouter.ai/api"
		default:
			return Update{}, Invalid("template")
		}
	}
	// Fixed-origin templates cannot be repointed by sending a modified form.
	switch c.Template {
	case "openai":
		c.BaseURL = openAIBase
	case "openrouter":
		c.BaseURL = "https://openrouter.ai/api"
	case "google":
		c.BaseURL = "https://generativelanguage.googleapis.com"
	case "ollama", "lm_studio":
		if !loopbackURL(c.BaseURL) {
			return Update{}, Invalid("base_url")
		}
	}
	if c.ID == "" || p.Auth == "none" || (p.Auth == "bearer" && loopbackURL(c.BaseURL) && p.secretID == "" && p.Env == "") {
		if loopbackURL(c.BaseURL) && c.Key == "" && !p.HasKey {
			p.Auth = "none"
		} else if p.Auth == "none" {
			p.Auth = "bearer"
		}
	}
	// A freshly supplied key replaces any environment reference on a legacy
	// profile. The previous credential can never follow an address change.
	if c.Key != "" {
		p.Env = ""
	}
	if p.Auth != "none" && p.secretID == "" && p.Env == "" && c.Key == "" {
		return Update{}, &Failure{Code: "key_missing"}
	}
	p.Name, p.BaseURL, p.Model, p.UnitPrice, p.Currency = c.Name, c.BaseURL, c.Model, c.UnitPrice, c.Currency
	if c.Capability == ImageCapability && c.Template != "existing" {
		model := Preset(strings.TrimSpace(c.Model))
		p.Preset = model.ID
		if c.Template == "google" && model.Family == "gemini" {
			p.Protocol = model.Protocol
		}
	}
	if c.Capability == TextCapability {
		p.Stream = c.Stream
	}
	p.Proxy = "direct"
	if c.SystemProxy {
		p.Proxy = "system"
	}
	p.Roles = slices.DeleteFunc(p.Roles, func(v string) bool { return v == role || v == "vision" })
	if c.Default {
		p.Roles = append(p.Roles, role)
	}
	return Update{Profile: p, Key: c.Key}, nil
}

func (g *Gateway) SaveService(ctx context.Context, c ServiceConfig) (ServiceInfo, error) {
	u, e := g.configUpdate(ctx, c)
	if e != nil {
		return ServiceInfo{}, e
	}
	p, e := g.Save(ctx, u)
	if e != nil {
		return ServiceInfo{}, e
	}
	return p.info(), nil
}

func (g *Gateway) DiscoverService(ctx context.Context, c ServiceConfig) ([]string, error) {
	u, e := g.configUpdate(ctx, c)
	if e != nil {
		return nil, e
	}
	if u.Profile.Auth == chatGPT {
		return g.Discover(ctx, u.Profile)
	}
	return g.DiscoverDraft(ctx, u)
}

func assignRole(ctx context.Context, tx *sql.Tx, role, id string, revision int) error {
	if role == "edit" {
		// Some pre-workbench profiles have no role snapshot at all. Record
		// the old default's capability before replacing its only evidence.
		_, err := tx.ExecContext(ctx, `UPDATE ai_providers SET profile_json=json_set(profile_json,'$.legacy_edit',json('true'))
			WHERE id=(SELECT provider_id FROM ai_roles WHERE role='edit') AND id<>?
			AND coalesce(json_extract(profile_json,'$.capability'),'')=''
			AND json_extract(profile_json,'$.protocol') IN (?,?)
			AND NOT coalesce(json_extract(profile_json,'$.legacy_edit'),0)`, id, Chat, Responses)
		if err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO ai_roles(role,provider_id) SELECT ?,id FROM ai_providers WHERE id=? AND revision=? ON CONFLICT(role) DO UPDATE SET provider_id=excluded.provider_id`, role, id, revision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return &Failure{Code: "revision_changed"}
	}
	return nil
}

func (g *Gateway) SetDefault(ctx context.Context, cap, id string, revision int) (ServiceInfo, error) {
	if revision < 1 || id == "" {
		return ServiceInfo{}, Invalid("provider")
	}
	p, e := g.WorkbenchProfile(ctx, cap, id, revision)
	if e != nil {
		return ServiceInfo{}, e
	}
	e = g.db.WriteTransaction(ctx, func(tx *sql.Tx) error {
		return assignRole(ctx, tx, storedRole(cap), id, revision)
	})
	if e != nil {
		return ServiceInfo{}, e
	}
	p, e = g.Get(ctx, p.ID)
	if e != nil {
		return ServiceInfo{}, e
	}
	return p.info(), nil
}
