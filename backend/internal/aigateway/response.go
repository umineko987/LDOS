package aigateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"regexp"
	"slices"
	"strings"
)

type Result struct {
	Text    string
	Images  [][]byte
	Partial bool
}
type collector struct {
	Result
	urls     []string
	refusal  bool
	toolCall bool
}

var markdown = regexp.MustCompile(`!\[[^\]\r\n]*\]\((https?://[^\s\)]+|data:image/[^\s\)]+)\)`)

func (c *collector) addText(v any) {
	s := Text(v)
	if s == "" {
		return
	}
	if len(c.Text)+len(s) > 262144 {
		c.Partial = true
	} else {
		c.Text += s
	}
	for _, m := range markdown.FindAllStringSubmatch(s, 16) {
		c.urls = append(c.urls, m[1])
	}
}
func (c *collector) imageValue(v any) {
	switch val := v.(type) {
	case string:
		if val != "" {
			c.urls = append(c.urls, val)
		}
	case []any:
		for _, x := range val {
			c.imageValue(x)
		}
	case Object:
		if val["error"] != nil {
			c.Partial = true
			return
		}
		for _, key := range []string{"b64_json", "image_url", "url", "result", "image", "base64", "data", "uri", "inlineData", "inline_data", "images", "content"} {
			if v, yes := val[key]; yes && v != nil && v != "" {
				c.imageValue(v)
				return
			}
		}
	}
}
func (c *collector) parts(v any) {
	switch value := v.(type) {
	case string:
		c.addText(value)
	case []any:
		for _, el := range value {
			c.parts(el)
		}
	case Object:
		switch Text(value["type"]) {
		case "image", "image_url", "output_image", "image_generation_call":
			c.imageValue(value)
		case "refusal":
			c.refusal = true
		case "function_call":
			c.toolCall = true
		case "thought", "thought_signature", "reasoning", "user_input", "user_message", "input_image":
			return
		default:
			if value["thought"] == true {
				return
			}
			c.addText(value["text"])
			for _, k := range []string{"inline_data", "inlineData", "images"} {
				if x := value[k]; x != nil {
					c.imageValue(x)
				}
			}
			for _, k := range []string{"content", "parts", "model_output", "modelOutput"} {
				if x := value[k]; x != nil {
					c.parts(x)
				}
			}
		}
	}
}
func array(v any) []any { x, _ := v.([]any); return x }
func (c *collector) accept(root Object, mapping string) error {
	event := Text(root["type"])
	if root["error"] != nil || event == "error" || event == "response.failed" {
		return classify(200, []byte(stringify(root)), "", nil)
	}
	if strings.Contains(event, "partial_image") || strings.Contains(event, "in_progress") {
		return nil
	}
	if event == "response.completed" && root["response"] != nil {
		c.Text = ""
		c.urls = nil
		return c.accept(asObject(root["response"]), mapping)
	}
	if mapping != "" {
		c.imageValue(lookup(root, mapping))
		return nil
	}
	if typ := Text(root["status"]); typ == "incomplete" || typ == "failed" || event == "response.incomplete" {
		c.Partial = true
	}
	if root["refusal"] != nil || lookup(root, "promptFeedback.blockReason") != nil {
		c.refusal = true
	}
	if event == "response.output_item.done" {
		c.parts(root["item"])
		return nil
	}
	if event == "response.output_text.delta" {
		c.addText(root["delta"])
		return nil
	}
	if event == "content.delta" || event == "step.delta" {
		c.parts(root["delta"])
		return nil
	}
	for _, k := range []string{"data", "images", "image", "b64_json", "url", "image_url", "result"} {
		if root[k] != nil {
			c.imageValue(root[k])
			break
		}
	}
	for _, k := range []string{"output", "outputs", "steps", "candidates", "content", "parts"} {
		c.parts(root[k])
	}
	if root["output"] == nil {
		c.addText(root["output_text"])
	}
	c.addText(root["text"])
	for _, v := range array(root["choices"]) {
		choice := asObject(v)
		if choice["finish_reason"] == "length" {
			c.Partial = true
		}
		if choice["finish_reason"] == "content_filter" {
			c.refusal = true
		}
		delta := choice["delta"] != nil
		m := asObject(choice["message"])
		if delta {
			m = asObject(choice["delta"])
		}
		if Text(m["refusal"]) != "" {
			c.refusal = true
		}
		c.parts(m)
		if len(array(m["tool_calls"])) > 0 || m["function_call"] != nil {
			c.toolCall = true
		}
	}
	for _, v := range array(root["candidates"]) {
		if reason := Text(asObject(v)["finishReason"]); strings.Contains(reason, "SAFETY") || strings.Contains(reason, "PROHIBITED") {
			c.refusal = true
		}
	}
	return nil
}
func validImage(b []byte) bool {
	cfg, format, e := image.DecodeConfig(bytes.NewReader(b))
	return e == nil && slices.Contains([]string{"jpeg", "png", "webp"}, format) && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 32768 && cfg.Height <= 32768 && int64(cfg.Width)*int64(cfg.Height) <= 80_000_000
}
func (g *Gateway) resolve(ctx context.Context, p Profile, ref string) ([]byte, error) {
	ref = strings.TrimSpace(ref)
	var b []byte
	if strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "http://") {
		data, _, e := g.send(ctx, p, ref, nil, "", true, maxImage, nil)
		if e != nil {
			return nil, &Failure{Code: "download_failed", Uncertain: true}
		}
		b = data
	} else {
		if strings.HasPrefix(ref, "data:") {
			prefix, data, ok := strings.Cut(ref, ",")
			if !ok || !slices.Contains([]string{"data:image/jpeg;base64", "data:image/png;base64", "data:image/webp;base64"}, strings.ToLower(prefix)) {
				return nil, &Failure{Code: "invalid_image", Uncertain: true}
			}
			ref = data
		}
		if len(ref) > base64.StdEncoding.EncodedLen(maxImage) {
			return nil, &Failure{Code: "response_too_large", Uncertain: true}
		}
		var err error
		b, err = base64.StdEncoding.DecodeString(ref)
		if err != nil && len(ref)%4 != 0 {
			b, err = base64.RawStdEncoding.DecodeString(ref)
		}
		if err != nil {
			return nil, &Failure{Code: "invalid_image", Uncertain: true}
		}
	}
	if len(b) > maxImage || !validImage(b) {
		return nil, &Failure{Code: "invalid_image", Uncertain: true}
	}
	return b, nil
}
func (g *Gateway) decode(ctx context.Context, p Profile, role string, b []byte, mime, mapping string) (Result, error) {
	var c collector
	if role == "edit" && len(b) <= maxImage && validImage(b) {
		c.Images = [][]byte{b}
		return c.Result, nil
	}
	failure := func(code string) (Result, error) { return c.Result, &Failure{Code: code, Uncertain: true} }
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return failure("empty_response")
	}
	parse := func(b []byte) error {
		var data any
		if json.Unmarshal(b, &data) != nil {
			return &Failure{Code: "invalid_response", Uncertain: true}
		}
		switch v := data.(type) {
		case Object:
			return c.accept(v, mapping)
		case []any:
			for _, el := range v {
				if o := asObject(el); o != nil {
					if err := c.accept(o, mapping); err != nil {
						return err
					}
				} else {
					c.imageValue(el)
				}
			}
		case string:
			c.imageValue(v)
		}
		return nil
	}
	if mime == "text/event-stream" || bytes.HasPrefix(b, []byte("data:")) || bytes.HasPrefix(b, []byte("event:")) {
		for line := range bytes.SplitSeq(b, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if !bytes.HasPrefix(line, []byte("data:")) {
				continue
			}
			line = bytes.TrimSpace(line[5:])
			if bytes.Equal(line, []byte("[DONE]")) || len(line) == 0 {
				continue
			}
			if e := parse(line); e != nil {
				return c.Result, e
			}
		}
	} else if b[0] == '{' || b[0] == '[' || b[0] == '"' {
		if e := parse(b); e != nil {
			return c.Result, e
		}
	} else if role == "edit" && markdown.Match(b) {
		c.addText(string(b))
	} else if role == "edit" && len(b) > 60 {
		c.imageValue(string(b))
	} else {
		return failure("invalid_response")
	}
	if c.toolCall {
		return failure("invalid_response")
	}
	if c.refusal {
		return Result{}, &Failure{Code: "refused"}
	}
	if role != "edit" {
		if c.Partial {
			return failure("incomplete_response")
		}
		if strings.TrimSpace(c.Text) == "" {
			return failure("empty_response")
		}
		return c.Result, nil
	}
	if len(c.urls) == 0 {
		if c.Text != "" {
			return failure("text_only")
		}
		return failure("empty_response")
	}
	if len(c.urls) > 16 && !slices.Contains(Preset(p.Preset).Parameters, "layer_decomposition") || len(c.urls) > 100 {
		return failure("too_many_images")
	}
	total := 0
	var issue error
	for _, ref := range c.urls {
		data, e := g.resolve(ctx, p, ref)
		if e != nil {
			if issue == nil {
				issue = e
			}
			c.Partial = true
			continue
		}
		total += len(data)
		if total > maxReply {
			return failure("response_too_large")
		}
		c.Images = append(c.Images, data)
	}
	c.Text = ""
	return c.Result, issue
}
