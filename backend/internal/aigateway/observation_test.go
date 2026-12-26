package aigateway

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestObservationIsSeparateFromTextAndEditing(t *testing.T) {
	for _, tc := range []struct {
		model, protocol string
		allow           bool
	}{
		{"gpt-4o-mini", Responses, true}, {"gpt-5.1", Responses, true}, {"google/gemini-3-pro", Chat, true}, {"qwen2.5-vl:7b", Chat, true}, {"org/Qwen3-VL-8B-Instruct", Chat, true}, {"local-text", Chat, false}, {"editor", Edits, false}, {"gpt-image-1", Edits, false}, {"gemini-2.5-flash-image", Gemini, true}, {"text-only-vision", Chat, false},
	} {
		p := Profile{Model: tc.model, Protocol: tc.protocol, BaseURL: "https://example.test", Auth: "bearer", Capability: TextCapability}
		if tc.protocol == Gemini {
			p.Capability = ImageCapability
		}
		if p.CanObserve() != tc.allow || p.info().CanObserve != tc.allow {
			t.Fatal(tc)
		}
		input := Input{Role: observation, Images: [][]byte{[]byte("sample")}, Prompt: "Locate"}
		r, e := p.Build(input)
		if (e == nil) != tc.allow {
			t.Fatal(tc, e)
		}
		if tc.allow {
			raw, _ := json.Marshal(r.Body)
			if !strings.Contains(string(raw), "c2FtcGxl") || strings.Contains(string(raw), "tools") {
				t.Fatalf("%s: %s", tc.model, raw)
			}
		}
		input.Role = TextCapability
		if _, e = p.Build(input); e == nil {
			t.Fatal("text path allowed an image")
		}
		p.Capabilities = map[string]string{"image_input": "rejected"}
		if p.CanObserve() {
			t.Fatal(tc)
		}
	}
	p := Profile{Model: "unknown", Protocol: Edits}
	if p.MaskMode() != "local" {
		t.Fatal("unverified native mask")
	}
	p.Preset = "gpt-image-1"
	if p.MaskMode() != "alpha" {
		t.Fatal("missing native mask")
	}
	for _, failure := range []string{"rejected", "suspected_ignored"} {
		p.Capabilities = map[string]string{"mask": failure}
		if p.MaskMode() != "local" {
			t.Fatal("provider-specific restriction must override the model preset")
		}
	}
}
