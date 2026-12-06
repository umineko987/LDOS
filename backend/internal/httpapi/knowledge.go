package httpapi

import "net/http"

// KnowledgeRegistrar mounts the Three-Tier Domain Knowledge HTTP routes.
type KnowledgeRegistrar interface {
	Register(*http.ServeMux)
}

// WithKnowledge mounts the /api/v1/knowledge/... endpoints inside the Guarded mux.
func WithKnowledge(service KnowledgeRegistrar) Option {
	return func(mux *http.ServeMux) {
		if service != nil {
			service.Register(mux)
		}
	}
}
