package aigateway

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// Internal request purpose only. It cannot be assigned a separate provider
// in settings. Workbench text requests still reject all image inputs.
const observation = "observe"

var visualModel = regexp.MustCompile(`(^|[/_.:-])(gpt-4o|gpt-4\.1|gpt-4\.5|gpt-5|o3|o4-mini|gemini|claude-(3|4|sonnet|opus|haiku)|qwen[0-9.]*-vl|llava|pixtral|gemma3|gemma-3|vision|vl)([._:/-]|$)`)

// Use previously verified support or conservative multimodal model names.
// An unrecognized alias never causes an undisclosed, billable probe.
func (p Profile) CanObserve() bool {
	if !slices.Contains([]string{Chat, Responses, Gemini, Interactions}, p.Protocol) || p.Capabilities["image_input"] == "rejected" {
		return false
	}
	if p.Capabilities["image_input"] == "verified" {
		return true
	}
	model := strings.ToLower(p.Model)
	if strings.Contains(model, "embedding") || strings.Contains(model, "text-only") || strings.Contains(model, "gpt-image") || strings.Contains(model, "o3-mini") {
		return false
	}
	if p.Capability == ImageCapability && (p.Protocol == Gemini || p.Protocol == Interactions) {
		return true
	}
	return visualModel.MatchString(model)
}

// ObserveImages never uses image-generation parameters, tools, text-tool
// preferences, or an alternate provider. Callers must pin the profile.
func (g *Gateway) ObserveImages(ctx context.Context, p Profile, prompt string, images [][]byte) (string, error) {
	if !p.CanObserve() || len(images) < 1 || len(images) > 2 {
		return "", Invalid("observation")
	}
	p.Parameters = nil
	p.Omit = nil
	p.Result = ""
	p.Poll = nil
	req, e := p.Build(Input{Role: observation, Prompt: prompt, Images: images})
	if e != nil {
		return "", e
	}
	if p.Protocol == Gemini {
		req.Body["generationConfig"] = Object{"responseModalities": []string{"TEXT"}}
	}
	if p.Protocol == Chat && p.Template == "openrouter" {
		req.Body["modalities"] = []string{"text"}
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	result, e := g.Do(ctx, p, req, nil)
	if e != nil {
		return "", e
	}
	if strings.TrimSpace(result.Text) == "" {
		return "", &Failure{Code: "invalid_response", Uncertain: true}
	}
	return result.Text, nil
}
