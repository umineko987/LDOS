// Package aigateway translates a validated, explicitly selected model profile
// to one upstream protocol. It never retries a generation or selects a backup.
package aigateway

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Object = map[string]any

const CatalogRevision = "2026-12-22.2"
const (
	Chat         = "chat"
	Responses    = "responses"
	Edits        = "images_edits"
	Generations  = "images_generations"
	Interactions = "gemini_interactions"
	Gemini       = "gemini_content"
	Ark          = "ark"
	BytePlus     = "byteplus"
	Router       = "openrouter"
	Async        = "async"
)

// IDs in this table are capability presets. Request routing always uses
// Profile.Model, including an alias or a region-specific deployment ID.
type Model struct {
	ID         string   `json:"id"`
	Family     string   `json:"family"`
	Protocol   string   `json:"protocol"`
	Sizes      []string `json:"sizes"`
	MaxInputs  int      `json:"max_inputs"`
	MaxPixels  int      `json:"max_pixels"`
	Mask       string   `json:"mask"`
	Defaults   Object   `json:"defaults"`
	Parameters []string `json:"parameters"`
	Quality    []string `json:"quality,omitempty"`
	Deprecated string   `json:"deprecated,omitempty"`
}

func Catalog() []Model {
	out := []Model{}
	for _, id := range []string{"gpt-image-2.6-sunburst", "gpt-image-2.6-flare", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2", "gpt-image-1.5", "gpt-image-1", "gpt-image-1-mini"} {
		m := Model{ID: id, Family: "gpt", Protocol: Edits, MaxInputs: 16, MaxPixels: 8294400, Mask: "alpha", Sizes: []string{"auto", "1024x1024", "1536x1024", "1024x1536"}, Quality: []string{"auto", "low", "medium", "high"}, Defaults: Object{"size": "auto", "quality": "auto", "n": 1, "output_format": "png", "background": "auto", "moderation": "auto", "stream": false}, Parameters: strings.Fields("size quality background output_format output_compression n stream partial_images moderation")}
		if strings.HasPrefix(id, "gpt-image-2") {
			m.Sizes = append(m.Sizes, "custom")
		} else if id != "gpt-image-1-mini" {
			m.Parameters = append(m.Parameters, "input_fidelity")
			m.Defaults["input_fidelity"] = "high"
		}
		if id == "gpt-image-2" {
			m.Deprecated = "2027-02-10"
			delete(m.Defaults, "background")
			m.Parameters = slices.DeleteFunc(m.Parameters, func(k string) bool { return k == "background" })
		}
		if strings.HasPrefix(id, "gpt-image-2.") {
			m.Parameters = append(m.Parameters, "complexity", "store")
			m.Defaults["store"] = false
			m.Defaults["complexity"] = "medium"
			m.Quality = append(m.Quality, "xhigh", "max")
		}
		out = append(out, m)
	}
	for _, id := range []string{"gemini-nano-banana-3", "gemini-nano-banana-2.1", "gemini-3.1-flash-image", "gemini-3.1-flash-lite-image", "gemini-3-pro-image", "gemini-2.5-flash-image"} {
		m := Model{ID: id, Family: "gemini", Protocol: Interactions, MaxInputs: 14, Mask: "local", Sizes: []string{"1K", "2K", "4K"}, Defaults: Object{"image_size": "1K", "mime_type": "image/png", "response_modalities": []string{"text", "image"}}, Parameters: strings.Fields("image_size aspect_ratio mime_type response_modalities thinking_level stream")}
		switch id {
		case "gemini-nano-banana-3":
			m.Mask = "binary"
			m.Sizes = append(m.Sizes, "8K", "custom")
			m.Parameters = append(m.Parameters, "background")
			m.MaxPixels = 8192 * 8192
			m.Defaults["thinking_level"] = "medium"
		case "gemini-2.5-flash-image":
			m.Sizes = []string{"1K"}
			m.MaxInputs = 3
			m.Parameters = strings.Fields("aspect_ratio response_modalities stream")
			m.Protocol = Gemini
			delete(m.Defaults, "image_size")
			delete(m.Defaults, "mime_type")
		case "gemini-3.1-flash-lite-image":
			m.Sizes = []string{"512", "1K"}
		case "gemini-3.1-flash-image":
			m.Sizes = append(m.Sizes, "512")
		}
		out = append(out, m)
	}
	for _, id := range []string{"seedream-5.5", "seedream-5.0-pro", "seedream-5.0-flash", "seedream-5.0-lite", "seedream-4.5", "seedream-4.0"} {
		m := Model{ID: id, Family: "seedream", Protocol: Ark, MaxInputs: 10, MaxPixels: 4624220, Mask: "local", Sizes: []string{"1K", "1.5K", "2K", "custom"}, Parameters: strings.Fields("size output_format response_format watermark optimize_prompt_options background layer_decomposition"), Defaults: Object{"size": "2K", "output_format": "png", "response_format": "b64_json", "watermark": false, "layer_decomposition": false}}
		switch id {
		case "seedream-5.5":
			m.MaxPixels = 8294400
			m.Parameters = append(m.Parameters, "layer_decomposition_options")
		case "seedream-5.0-lite", "seedream-4.5", "seedream-4.0":
			m.MaxInputs = 14
			m.MaxPixels = 16777216
			m.Sizes = []string{"2K", "4K", "custom"}
			m.Parameters = strings.Fields("size response_format watermark optimize_prompt_options stream sequential_image_generation sequential_image_generation_options")
			delete(m.Defaults, "layer_decomposition")
			m.Defaults["stream"] = false
			m.Defaults["sequential_image_generation"] = "disabled"
			if id == "seedream-5.0-lite" {
				m.Sizes = []string{"2K", "3K", "custom"}
				m.MaxPixels = 10404496
				m.Parameters = append(m.Parameters, "output_format")
			} else {
				delete(m.Defaults, "output_format")
			}
			if id == "seedream-4.0" {
				m.Sizes = append(m.Sizes, "1K")
			}
		}
		out = append(out, m)
	}
	return out
}
func Preset(id string) Model {
	for _, m := range Catalog() {
		if id == m.ID {
			return m
		}
	}
	return Model{Family: "custom", Mask: "local", MaxInputs: 16, Defaults: Object{}}
}
func Text(v any) string { s, _ := v.(string); return s }
func Int(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		if n == float64(int(n)) {
			return int(n)
		}
	case int64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return -1
}
func clone(src Object) Object {
	o := Object{}
	for k, v := range src {
		o[k] = v
	}
	return o
}
func asObject(v any) Object  { o, _ := v.(Object); return o }
func stringify(v any) string { b, _ := json.Marshal(v); return string(b) }

var dimensions = regexp.MustCompile(`^([1-9][0-9]{1,4})x([1-9][0-9]{1,4})$`)

func Dimensions(s string) (int, int) {
	m := dimensions.FindStringSubmatch(s)
	if len(m) == 0 {
		return 0, 0
	}
	w, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	return w, h
}

func (m Model) Validate(params Object, inputs int) error {
	if inputs < 1 || inputs > m.MaxInputs {
		return Invalid("input_count")
	}
	for k, v := range params {
		if v == nil {
			return Invalid(k)
		}
		switch k {
		case "size", "image_size":
			size := Text(v)
			if size == "auto" && params["layer_decomposition"] == true && m.Family == "seedream" {
				continue
			}
			if size == "custom" || size == "" {
				return Invalid(k)
			}
			if m.Family == "custom" || slices.Contains(m.Sizes, size) {
				continue
			}
			w, h := Dimensions(size)
			n := w * h
			if !slices.Contains(m.Sizes, "custom") || n == 0 || m.MaxPixels > 0 && n > m.MaxPixels {
				return Invalid(k)
			}
			switch m.Family {
			case "gpt":
				if w%16 != 0 || h%16 != 0 || max(w, h) > 3840 || n < 655360 || max(w, h) > 3*min(w, h) {
					return Invalid(k)
				}
			case "seedream":
				if max(w, h) > 16*min(w, h) || n < 921600 || params["layer_decomposition"] == true {
					return Invalid(k)
				}
			case "gemini":
				if params["aspect_ratio"] != nil || n < 512*512 || max(w, h) > 8*min(w, h) {
					return Invalid(k)
				}
			}
		case "aspect_ratio":
			if m.Family == "gemini" && !slices.Contains(strings.Fields("1:1 1:4 1:8 2:3 3:2 3:4 4:3 4:1 4:5 5:4 8:1 9:16 16:9 21:9"), Text(v)) {
				return Invalid(k)
			}
		case "background":
			if m.Family == "seedream" && (!slices.Contains(m.Parameters, k) || v == "auto" && m.ID != "seedream-5.5" || params["layer_decomposition"] == true) {
				return Invalid(k)
			}
			if !slices.Contains(strings.Fields("auto opaque transparent"), Text(v)) || m.Family == "gpt" && !slices.Contains(m.Parameters, k) {
				return Invalid(k)
			}
		case "quality":
			if len(m.Quality) > 0 && !slices.Contains(m.Quality, Text(v)) {
				return Invalid(k)
			}
		case "complexity":
			if m.Family == "gpt" && !slices.Contains(m.Parameters, k) {
				return Invalid(k)
			}
			if !slices.Contains([]string{"low", "medium", "high"}, Text(v)) {
				return Invalid(k)
			}
		case "output_format":
			if m.Family == "seedream" && v == "webp" {
				return Invalid(k)
			}
			if !slices.Contains([]string{"jpeg", "png", "webp"}, Text(v)) || v == "jpeg" && params["background"] == "transparent" {
				return Invalid(k)
			}
		case "n":
			if Int(v) < 1 || Int(v) > 10 {
				return Invalid(k)
			}
		case "partial_images":
			if n := Int(v); n < 0 || n > 3 || n > 0 && params["stream"] != true {
				return Invalid(k)
			}
		case "output_compression":
			if n := Int(v); n < 0 || n > 100 || params["output_format"] == "png" {
				return Invalid(k)
			}
		case "mime_type":
			if m.Family == "gemini" && (v != "image/png" && v != "image/jpeg" || v == "image/jpeg" && params["background"] == "transparent") {
				return Invalid(k)
			}
		case "image_dimensions":
			// Express custom dimensions as image_size=WxH. Only the adapter
			// creates the native structure, after pixel and aspect checks.
			if m.Family == "gemini" {
				return Invalid("image_size")
			}
		case "thinking_level":
			if m.Family == "gemini" && !slices.Contains(strings.Fields("minimal low medium high"), Text(v)) {
				return Invalid(k)
			}
		case "moderation":
			if m.Family == "gpt" && v != "low" && v != "auto" {
				return Invalid(k)
			}
		case "response_format":
			if m.Family == "seedream" && v != "url" && v != "b64_json" {
				return Invalid(k)
			}
		case "optimize_prompt_options":
			if m.Family == "seedream" {
				mode := Text(asObject(v)["mode"])
				if mode != "standard" && (mode != "fast" || m.ID == "seedream-5.5" || m.ID == "seedream-5.0-flash") {
					return Invalid(k)
				}
			}
		case "layer_decomposition":
			if _, ok := v.(bool); !ok || !slices.Contains(m.Parameters, k) || v == true && (inputs != 1 || params["sequential_image_generation"] == "auto" || Int(params["n"]) > 1) {
				return Invalid(k)
			}
		case "layer_decomposition_options":
			if m.ID != "seedream-5.5" || params["layer_decomposition"] != true || asObject(v) == nil {
				return Invalid(k)
			}
			if n, ok := asObject(v)["max_images"]; ok && (Int(n) < 2 || Int(n) > 100) {
				return Invalid(k)
			}
		case "sequential_image_generation":
			if m.Family == "seedream" && !slices.Contains(m.Parameters, k) || v != "disabled" && v != "auto" || v == "auto" && params["sequential_image_generation_options"] == nil {
				return Invalid(k)
			}
		case "stream", "watermark", "store":
			if k == "stream" && v == true && m.Family == "seedream" && !slices.Contains(m.Parameters, k) {
				return Invalid(k)
			}
			if _, ok := v.(bool); !ok {
				return Invalid(k)
			}
		case "input_fidelity":
			if !slices.Contains([]string{"low", "high"}, Text(v)) || m.Family == "gpt" && !slices.Contains(m.Parameters, k) {
				return Invalid(k)
			}
		case "sequential_image_generation_options":
			n := Int(asObject(v)["max_images"])
			if n < 1 || n > 15 || inputs+n > 15 || params["sequential_image_generation"] != "auto" {
				return Invalid(k)
			}
		}
	}
	return nil
}

// Failure is safe for job records. Never expose upstream response bodies, URLs
// with signed query strings, network errors or request headers in error messages.
type Failure struct {
	RequestID  string `json:"request_id,omitempty"`
	Code       string `json:"code"`
	Parameter  string `json:"parameter,omitempty"`
	HTTP       int    `json:"http,omitempty"`
	Uncertain  bool   `json:"uncertain,omitempty"`
	RetryAfter string `json:"retry_after,omitempty"`
}

func (e *Failure) Error() string    { return fmt.Sprintf("%s %s", e.Code, e.Parameter) }
func Invalid(field string) *Failure { return &Failure{Code: "invalid_parameter", Parameter: field} }

// StopBatch applies to both paid queues. Only a known, item-specific outcome
// permits the next dispatch; a new provider failure must not multiply charges.
func (e *Failure) StopBatch() bool {
	if e.Uncertain || e.HTTP >= 500 {
		return true
	}
	switch e.Code {
	case "refused", "location_uncertain", "caption_asset_not_in_stage", "caption_version_conflict", "description_too_long":
		return false
	}
	return true
}
