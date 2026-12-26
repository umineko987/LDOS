package aiworkbench

import (
	"net/http"
	"strconv"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/apijson"
	"ldos/backend/internal/captions"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/store"
)

type Service struct {
	DB       *store.Store
	Events   *activity.Bus
	Gateway  *aigateway.Gateway
	Datasets *datasets.Service
	Captions *captions.Service
}

func (s *Service) Register(mux *http.ServeMux) {
	s.registerStudio(mux)
	bind := func(pattern string, fn func(*http.Request) (any, error)) { apijson.Bind(mux, pattern, fn) }
	bind("POST /api/v1/ai/chatgpt/authorizations", func(r *http.Request) (any, error) {
		v, e := apijson.Body[aigateway.SignIn](r)
		if e != nil {
			return nil, e
		}
		return s.Gateway.StartSignIn(r.Context(), v)
	})
	bind("GET /api/v1/ai/chatgpt/authorizations/{authorization_id}", func(r *http.Request) (any, error) {
		return s.Gateway.SignInStatus(r.PathValue("authorization_id"), false)
	})
	bind("DELETE /api/v1/ai/chatgpt/authorizations/{authorization_id}", func(r *http.Request) (any, error) {
		return s.Gateway.SignInStatus(r.PathValue("authorization_id"), true)
	})
	bind("POST /api/v1/ai/chatgpt/accounts/{provider_id}/sign-out", func(r *http.Request) (any, error) { return s.Gateway.SignOut(r.Context(), r.PathValue("provider_id")) })
	bind("GET /api/v1/ai/services", func(r *http.Request) (any, error) {
		rows, err := s.Gateway.Services(r.Context())
		return map[string]any{"items": rows}, err
	})
	bind("POST /api/v1/ai/services", func(r *http.Request) (any, error) {
		c, err := apijson.Body[aigateway.ServiceConfig](r)
		if err != nil {
			return nil, err
		}
		return s.Gateway.SaveService(r.Context(), c)
	})
	bind("POST /api/v1/ai/services/discover", func(r *http.Request) (any, error) {
		c, err := apijson.Body[aigateway.ServiceConfig](r)
		if err != nil {
			return nil, err
		}
		models, err := s.Gateway.DiscoverService(r.Context(), c)
		return map[string]any{"items": models}, err
	})
	bind("POST /api/v1/ai/services/{provider_id}/discover", func(r *http.Request) (any, error) {
		p, err := s.Gateway.Get(r.Context(), r.PathValue("provider_id"))
		if err != nil {
			return nil, err
		}
		models, err := s.Gateway.Discover(r.Context(), p)
		return map[string]any{"items": models}, err
	})
	bind("POST /api/v1/ai/services/{provider_id}/default", func(r *http.Request) (any, error) {
		input, err := apijson.Body[struct {
			Capability string `json:"capability"`
			Revision   int    `json:"revision"`
		}](r)
		if err != nil {
			return nil, err
		}
		return s.Gateway.SetDefault(r.Context(), input.Capability, r.PathValue("provider_id"), input.Revision)
	})
	bind("DELETE /api/v1/ai/services/{provider_id}", func(r *http.Request) (any, error) {
		rev, err := strconv.Atoi(r.URL.Query().Get("revision"))
		if err != nil || rev < 1 {
			return nil, aigateway.Invalid("revision")
		}
		err = s.Gateway.Delete(r.Context(), r.PathValue("provider_id"), rev)
		return map[string]any{"deleted": err == nil}, err
	})
	bind("GET /api/v1/ai/preferences", func(r *http.Request) (any, error) {
		v, e := s.Preferences(r.Context())
		return map[string]any{"items": v}, e
	})
	bind("POST /api/v1/ai/preferences", func(r *http.Request) (any, error) {
		v, e := apijson.Body[Preference](r)
		if e != nil {
			return nil, e
		}
		return s.SavePreference(r.Context(), v)
	})
	bind("DELETE /api/v1/ai/preferences/{preference_id}", func(r *http.Request) (any, error) {
		e := s.deletePreference(r.Context(), r.PathValue("preference_id"))
		return map[string]any{"deleted": e == nil}, e
	})
}
