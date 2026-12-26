// Package aiworkbench shares service configuration and preference handling across text tools.
package aiworkbench

import (
	"context"
	"encoding/json"
	"strings"

	"ldos/backend/internal/aigateway"
)

// TextRequest is constructed by the specific text tool, never by a generic
// chat endpoint. Both the service identity and the previewed revision are pinned.
type TextRequest struct {
	ProviderID         string
	ProviderRevision   int
	Instructions       string
	Input              string
	IncludePreferences bool
}

func (s *Service) CompleteText(ctx context.Context, req TextRequest, delta func(string)) (string, error) {
	if req.ProviderID == "" || req.ProviderRevision < 1 || strings.TrimSpace(req.Input) == "" {
		return "", aigateway.Invalid("text_request")
	}
	if SensitiveText(req.Instructions) || SensitiveText(req.Input) {
		return "", aigateway.Invalid("private_input")
	}
	p, e := s.Gateway.WorkbenchProfile(ctx, aigateway.TextCapability, req.ProviderID, req.ProviderRevision)
	if e != nil {
		return "", e
	}
	system := req.Instructions
	if req.IncludePreferences {
		prefs, err := s.Preferences(ctx)
		if err != nil {
			return "", err
		}
		if len(prefs) > 0 {
			entries := make([]string, 0, len(prefs))
			for _, v := range prefs {
				if SensitiveText(v.Instruction) {
					return "", aigateway.Invalid("private_input")
				}
				entries = append(entries, v.Instruction)
			}
			raw, err := json.Marshal(entries)
			if err != nil {
				return "", err
			}
			system += "\nSaved style preferences (JSON strings). Apply only when consistent with this task, its output format and the user's current instructions.\n" + string(raw)
		}
	}
	return s.Gateway.CompleteText(ctx, p, system, req.Input, delta)
}
