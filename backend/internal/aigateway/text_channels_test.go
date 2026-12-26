package aigateway

import (
	"strings"
	"testing"
)

func TestTextBudgetAllowsFullAuditTableWithInstructions(t *testing.T) {
	p := Profile{Model: "writer", Protocol: Responses, BaseURL: openAIBase}
	prompt := `{"frequencies":["` + strings.Repeat("x", (32<<10)-4) + `"],"instruction":"简洁表达"}`
	r, err := p.Build(Input{Role: TextCapability, Prompt: prompt})
	check(t, err)
	if !strings.Contains(stringify(r.Body), strings.Repeat("x", (32<<10)-4)) || !strings.Contains(stringify(r.Body), "简洁表达") {
		t.Fatal("audit table or instruction was truncated")
	}
	if _, err := p.Build(Input{Role: TextCapability, Prompt: strings.Repeat("x", (256<<10)+1)}); err == nil {
		t.Fatal("oversized text was accepted")
	}
}

func TestTextTemplatesKeepPreferencesInSystemInstructions(t *testing.T) {
	g := loginGateway(t)
	const prompt = "Revise this caption."
	const task = "Keep the language of the caption."
	const preference = "Prefer a concise description."
	for _, name := range []string{"chatgpt", "openai", "openrouter", "compatible", "ollama", "lm_studio"} {
		t.Run(name, func(t *testing.T) {
			var p Profile
			if name == "chatgpt" {
				p = Profile{BaseURL: openAIBase, Protocol: Responses, Auth: chatGPT, Model: "writer", ChatGPT: &AccountInfo{Enabled: true, Models: []AccountModel{{Slug: "writer"}}}}
			} else {
				c := ServiceConfig{Template: name, Capability: TextCapability, Name: name, Model: "writer"}
				switch name {
				case "openai", "openrouter":
					c.Key = "test-only"
				case "compatible":
					c.BaseURL = "http://127.0.0.1:11234/v1"
				}
				u, err := g.configUpdate(t.Context(), c)
				check(t, err)
				p = u.Profile
				check(t, p.Validate(g.localPort))
			}
			for _, system := range []string{task, task + "\n" + preference} {
				r, err := p.Build(Input{Role: TextCapability, System: system, Prompt: prompt})
				check(t, err)
				want := Object{"model": p.Model, "stream": true}
				switch name {
				case "chatgpt", "openai":
					want["store"] = false
					want["instructions"] = system
					want["input"] = []Object{{"role": "user", "content": []Object{{"type": "input_text", "text": prompt}}}}
				default:
					want["messages"] = []Object{{"role": "system", "content": system}, {"role": "user", "content": prompt}}
				}
				if stringify(r.Body) != stringify(want) {
					t.Fatalf("unexpected text-only payload %s", stringify(r.Body))
				}
				preview := stringify(r.parameters)
				if strings.Contains(preview, task) || strings.Contains(preview, preference) || strings.Contains(preview, prompt) {
					t.Fatal("parameter diagnostics exposed writing instructions or captions")
				}
			}
		})
	}
}
