package aigateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"mime/multipart"
	"net/textproto"
	"slices"
	"strings"
)

type Input struct {
	Role     string
	Prompt   string
	System   string
	Images   [][]byte // oriented, metadata-free PNGs. The first one is the selected source.
	Mask     []byte
	MaskMode string
}
type Request struct {
	OnDelta    func(string) `json:"-"`
	Endpoint   string
	Encoding   string
	Body       Object
	Images     [][]byte
	Mask       []byte
	parameters Object // For classifying rejected parameters. No prompts or image bytes.
	Role       string
}

func (p Profile) MaskMode() string {
	if verdict := p.Capabilities["mask"]; verdict == "rejected" || verdict == "suspected_ignored" {
		return "local"
	}
	m := Preset(p.Preset)
	switch p.Protocol {
	case Interactions:
		if m.Mask == "binary" {
			return "binary"
		}
	case Edits, Responses:
		if m.Mask == "alpha" || p.Capabilities["mask"] == "verified" {
			return "alpha"
		}
	}
	return "local"
}
func (p Profile) defaultParams(role string) Object {
	m := Preset(p.Preset)
	params := Object{}
	if role == "edit" {
		switch p.Protocol {
		case Chat:
			params["modalities"] = []string{"image", "text"}
			if m.Family == "gemini" {
				if s, ok := m.Defaults["image_size"]; ok {
					params["image_size"] = s
				}
			}
		case Router:
			params["n"] = 1
			params["output_format"] = "png"
			if m.Family == "gpt" {
				params["quality"] = "auto"
			} else if m.Family == "seedream" {
				params["resolution"] = "2K"
			}
		case Responses:
			params = Object{"store": false, "quality": "auto", "size": "auto", "output_format": "png"}
		default:
			maps.Copy(params, m.Defaults)
		}
	} else if p.Protocol == Responses || p.Protocol == Interactions {
		params["store"] = false
	}
	if p.Protocol == Interactions {
		params["store"] = false
	}
	maps.Copy(params, p.Parameters)
	for _, k := range p.Omit {
		delete(params, k)
	}
	return params
}
func (p Profile) ParametersFor(role string, inputs int) (Object, error) {
	if !p.Supports(role) {
		return nil, Invalid("role")
	}
	if e := ValidateExtra(p.Parameters); e != nil {
		return nil, e
	}
	params := p.defaultParams(role)
	if role == "edit" {
		if e := p.validateSelectors(params); e != nil {
			return nil, e
		}
		if e := Preset(p.Preset).Validate(params, inputs); e != nil {
			return nil, e
		}
		if p.Protocol == Responses && p.ToolModel == "" {
			return nil, Invalid("tool_model")
		}
		if p.Protocol == Responses && Int(params["n"]) > 1 {
			return nil, Invalid("n")
		}
	} else if _, ok := params["n"]; ok && Int(params["n"]) != 1 {
		return nil, Invalid("n")
	}
	if p.Auth == chatGPT {
		if !p.directResponses(role) || len(p.Parameters) > 0 || len(p.Omit) > 0 {
			return nil, Invalid("parameters")
		}
		if p.ChatGPT == nil || !p.ChatGPT.Enabled {
			return nil, &Failure{Code: "plan_disabled"}
		}
		if !available(p.ChatGPT.Models, p.Model) {
			return nil, &Failure{Code: "model_unavailable"}
		}
	}
	if p.directResponses(role) {
		params["stream"] = true
		params["store"] = false

	}
	if role == "text" {
		params["stream"] = p.textStreaming()

		if p.Protocol == Responses {
			params["store"] = false

		}
	}
	return params, nil
}

// Conflicting spellings could silently override an approved value while
// building a nested native request. Require a single unambiguous source.
func (p Profile) validateSelectors(params Object) error {
	var paths map[string]string
	switch p.Protocol {
	case Gemini:
		paths = map[string]string{"aspect_ratio": "generationConfig.imageConfig.aspectRatio", "image_size": "generationConfig.imageConfig.imageSize", "mime_type": "generationConfig.imageConfig.imageOutputOptions.mimeType", "background": "generationConfig.imageConfig.background", "response_modalities": "generationConfig.responseModalities", "thinking_level": "generationConfig.thinkingConfig.thinkingLevel"}
		if lookup(params, "generationConfig.imageConfig.imageDimensions") != nil {
			return Invalid("image_size")
		}
	case Interactions:
		paths = map[string]string{"thinking_level": "generation_config.thinking_level"}
	case Chat:
		paths = map[string]string{"image_size": "image_config.image_size", "aspect_ratio": "image_config.aspect_ratio"}
		if v, ok := params["modalities"]; ok {
			var mods []string
			if json.Unmarshal([]byte(stringify(v)), &mods) != nil || !slices.Contains(mods, "image") {
				return Invalid("modalities")
			}
		}
	}
	for k, path := range paths {
		if params[k] != nil && lookup(params, path) != nil {
			return Invalid(k)
		}
	}
	for _, key := range []string{"generationConfig", "generation_config", "image_config"} {
		if v, ok := params[key]; ok && asObject(v) == nil {
			return Invalid(key)
		}
	}
	return nil
}
func dataURL(b []byte) string { return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b) }
func imageRef(data []byte) Object {
	return Object{"type": "image_url", "image_url": Object{"url": dataURL(data)}}
}
func take(o Object, key string) any { v := o[key]; delete(o, key); return v }
func move(o, into Object, from, to string) {
	if v, ok := o[from]; ok {
		into[to] = v
		delete(o, from)
	}
}
func (p Profile) Build(i Input) (Request, error) {
	if i.Role == TextCapability && (len(i.Images) != 0 || len(i.Mask) != 0 || i.MaskMode != "") {
		return Request{}, Invalid("text_only")
	}
	params, e := p.ParametersFor(i.Role, len(i.Images))
	if e != nil {
		return Request{}, e
	}
	// The tag table alone can be 32 KiB. Allow room for the training goal,
	// its instruction and JSON escaping without widening image-edit prompts.
	if strings.TrimSpace(i.Prompt) == "" || len(i.Prompt) > 256<<10 || i.Role != TextCapability && len([]rune(i.Prompt)) > 32000 {
		return Request{}, Invalid("prompt")
	}
	if len(i.Images) > 16 || len(i.Mask) > 4<<20 && i.MaskMode == "alpha" {
		return Request{}, Invalid("image_size")
	}
	total := len(i.Mask)
	for _, b := range i.Images {
		total += len(b)
		if len(b) == 0 || len(b) > 50<<20 || Preset(p.Preset).Family == "seedream" && len(b) > 30<<20 {
			return Request{}, Invalid("image_size")
		}
	}
	if total > 96<<20 {
		return Request{}, Invalid("input_bytes")
	}
	encoding := p.Encoding
	if encoding == "" {
		encoding = "json"
	}
	if encoding != "json" && (encoding != "multipart" || p.Protocol != Edits && p.Protocol != Async) {
		return Request{}, Invalid("encoding")
	}
	r := Request{Endpoint: p.Endpoint(""), Role: i.Role, Encoding: encoding, parameters: clone(params)}
	if len(i.Mask) > 0 && (i.Role != "edit" || i.MaskMode != p.MaskMode() || i.MaskMode == "local") {
		return Request{}, Invalid("mask")
	}
	body := Object{"model": p.Model}
	r.Body = body
	switch p.Protocol {
	case Edits, Generations, Ark, BytePlus, Async, Router:
		if p.Protocol == Generations && strings.HasPrefix(p.BaseURL, "https://api.openai.com") {
			return Request{}, Invalid("image_edit_protocol")
		}
		if i.Role != "edit" {
			return Request{}, Invalid("protocol")
		}
		body["prompt"] = i.Prompt
		switch {
		case encoding == "multipart":
			r.Images = i.Images
			r.Mask = i.Mask
		case p.Protocol == Edits:
			refs := []Object{}
			for _, b := range i.Images {
				if base64.StdEncoding.EncodedLen(len(b))+22 > 20971520 {
					return Request{}, Invalid("image_size")
				}
				refs = append(refs, Object{"image_url": dataURL(b)})
			}
			body["images"] = refs
			if len(i.Mask) > 0 {
				body["mask"] = Object{"image_url": dataURL(i.Mask)}
			}
		case p.Protocol == Router:
			refs := []Object{}
			for _, b := range i.Images {
				refs = append(refs, imageRef(b))
			}
			body["input_references"] = refs
			body["provider"] = Object{"allow_fallbacks": false}
		default:
			urls := []string{}
			for _, b := range i.Images {
				urls = append(urls, dataURL(b))
			}
			if len(urls) == 1 {
				body["image"] = urls[0]
			} else {
				body["image"] = urls
			}
		}
	case Chat, Responses:
		content := []Object{}
		if p.Protocol == Chat {
			content = append(content, Object{"type": "text", "text": i.Prompt})
			for _, b := range i.Images {
				content = append(content, imageRef(b))
			}
		} else {
			content = append(content, Object{"type": "input_text", "text": i.Prompt})
			for _, b := range i.Images {
				content = append(content, Object{"type": "input_image", "image_url": dataURL(b)})
			}
		}
		messages := []Object{}
		if i.System != "" && (p.directResponses(i.Role) || i.Role == "text" && p.Protocol == Responses) {
			body["instructions"] = i.System
		} else if i.System != "" {
			messages = append(messages, Object{"role": "system", "content": i.System})
		}
		if i.Role == "text" && p.Protocol == Chat {
			messages = append(messages, Object{"role": "user", "content": i.Prompt})
		} else {
			messages = append(messages, Object{"role": "user", "content": content})
		}
		if p.Protocol == Chat {
			body["messages"] = messages
		} else {
			body["input"] = messages
		}
		if i.Role == "edit" && p.Protocol == Responses {
			tool := Object{"type": "image_generation", "model": p.ToolModel, "action": "edit"}
			for _, k := range strings.Fields("size quality background output_format output_compression partial_images moderation input_fidelity complexity") {
				move(params, tool, k, k)
			}
			if len(i.Mask) > 0 {
				tool["input_image_mask"] = Object{"image_url": dataURL(i.Mask)}
			}
			body["tools"] = []Object{tool}
			body["tool_choice"] = Object{"type": "image_generation"}

		} else if i.Role == "edit" {
			conf := clone(asObject(take(params, "image_config")))
			for _, k := range []string{"aspect_ratio", "image_size"} {
				move(params, conf, k, k)
			}
			if len(conf) > 0 {
				body["image_config"] = conf
			}
		}
	case Interactions:

		content := []Object{}
		image := func(b []byte, role string) Object {
			v := Object{"type": "image", "mime_type": "image/png", "data": base64.StdEncoding.EncodeToString(b)}
			if role != "" {
				v["annotations"] = []Object{{"type": "image_metadata", "reference_type": role}}
			}
			return v
		}
		for index, b := range i.Images {
			if index == 0 && len(i.Mask) > 0 {
				content = append(content, image(b, "base_image"), image(i.Mask, "mask"))
			} else {
				content = append(content, image(b, ""))
			}
		}
		content = append(content, Object{"type": "text", "text": i.Prompt})
		body["input"] = content
		if i.Role == "edit" {
			format := Object{"type": "image"}
			for _, k := range []string{"image_size", "aspect_ratio", "mime_type", "background", "layers", "image_dimensions"} {
				move(params, format, k, k)
			}
			if s := Text(format["image_size"]); s != "" {
				if w, h := Dimensions(s); w > 0 {
					delete(format, "image_size")
					format["image_dimensions"] = Object{"width": w, "height": h}
				}
			}
			body["response_format"] = format
			if v := params["response_modalities"]; v != nil {
				var types []string
				if json.Unmarshal([]byte(stringify(v)), &types) != nil || !slices.Contains(types, "image") {
					return Request{}, Invalid("response_modalities")
				}

			}
		} else {
			body["response_format"] = Object{"type": "text"}
		}
		cfg := clone(asObject(take(params, "generation_config")))
		move(params, cfg, "thinking_level", "thinking_level")
		if len(cfg) > 0 {
			body["generation_config"] = cfg
		}
	case Gemini:
		delete(body, "model")
		parts := []Object{{"text": i.Prompt}}
		for _, b := range i.Images {
			parts = append(parts, Object{"inlineData": Object{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(b)}})
		}
		body["contents"] = []Object{{"role": "user", "parts": parts}}
		cfg := clone(asObject(take(params, "generationConfig")))
		if i.Role == "edit" {
			img := clone(asObject(cfg["imageConfig"]))
			move(params, img, "aspect_ratio", "aspectRatio")
			move(params, img, "image_size", "imageSize")
			if mime := take(params, "mime_type"); mime != nil {
				output := clone(asObject(img["imageOutputOptions"]))
				output["mimeType"] = mime
				img["imageOutputOptions"] = output
			}
			move(params, img, "background", "background")
			if w, h := Dimensions(Text(img["imageSize"])); w > 0 {
				delete(img, "imageSize")
				img["imageDimensions"] = Object{"width": w, "height": h}
			}
			if len(img) > 0 {
				cfg["imageConfig"] = img
			}
			if mods := take(params, "response_modalities"); mods != nil {
				var types []string
				if json.Unmarshal([]byte(stringify(mods)), &types) != nil || len(types) == 0 {
					return Request{}, Invalid("response_modalities")
				}
				for i := range types {
					types[i] = strings.ToUpper(types[i])
				}
				if !slices.Contains(types, "IMAGE") {
					return Request{}, Invalid("response_modalities")
				}
				cfg["responseModalities"] = types
			}
		}
		if v := take(params, "thinking_level"); v != nil {
			thinking := clone(asObject(cfg["thinkingConfig"]))
			thinking["thinkingLevel"] = strings.ToUpper(Text(v))
			cfg["thinkingConfig"] = thinking
		}
		if len(cfg) > 0 {
			body["generationConfig"] = cfg
		}
		if take(params, "stream") == true {
			if !strings.Contains(r.Endpoint, ":generateContent") && !strings.Contains(r.Endpoint, ":streamGenerateContent") {
				return Request{}, Invalid("stream")
			}
			r.Endpoint = strings.Replace(r.Endpoint, ":generateContent", ":streamGenerateContent", 1) + "?alt=sse"

		}
	default:
		return Request{}, Invalid("protocol")
	}
	if len(p.Routing) > 0 {
		body["provider"] = Object{"only": p.Routing, "allow_fallbacks": false}
	}
	for k, v := range params {
		if _, ok := body[k]; ok {
			return Request{}, Invalid(k)
		}
		body[k] = v
	}
	return r, nil
}
func (r Request) encode() ([]byte, string, error) {
	if r.Encoding != "multipart" {
		b, e := json.Marshal(r.Body)
		return b, "application/json", e
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range r.Body {
		s, ok := v.(string)
		if !ok {
			s = stringify(v)
		}
		if e := w.WriteField(k, s); e != nil {
			return nil, "", e
		}
	}
	file := func(key string, j int, b []byte) error {
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", "image/png")
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="input-%d.png"`, key, j))
		part, e := w.CreatePart(h)
		if e == nil {
			_, e = part.Write(b)
		}
		return e
	}
	key := "image"
	if len(r.Images) > 1 {
		key = "image[]"
	}
	for j, b := range r.Images {
		if e := file(key, j, b); e != nil {
			return nil, "", e
		}
	}
	if len(r.Mask) > 0 {
		if e := file("mask", len(r.Images), r.Mask); e != nil {
			return nil, "", e
		}
	}
	e := w.Close()
	return buf.Bytes(), w.FormDataContentType(), e
}
