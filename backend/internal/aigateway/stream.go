package aigateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
)

func (p Profile) directResponses(role string) bool {
	return (role == TextCapability || role == observation) && p.Protocol == Responses && p.OfficialOpenAI() && p.Endpoint("") == openAIResource+"/responses" && (p.Auth == chatGPT || p.Auth == "bearer" && p.textStreaming())
}

func (p Profile) textStreaming() bool {
	if !p.textCompatible() {
		return false
	}
	if p.Auth == chatGPT {
		return true
	}
	if p.Stream != nil {
		return *p.Stream
	}
	if configured, ok := p.Parameters["stream"].(bool); ok {
		return configured
	}
	return true
}
func accountFailure(resp *http.Response) *Failure {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
	f := classify(resp.StatusCode, raw, resp.Header.Get("Retry-After"), nil)
	if id := resp.Header.Get("x-request-id"); remoteID.MatchString(id) {
		f.RequestID = id
	}
	return f
}
func accountErrorCode(o Object) string {
	switch Text(o["code"]) {
	case "model_not_found", "model_unavailable", "unsupported_model":
		return "model_unavailable"
	case "insufficient_quota":
		return "quota"
	case "subscription_sharing_usage_limit_exceeded":
		return "plan_limit"
	case "subscription_sharing_user_not_eligible", "chatpass_v2_scope_not_authorized", "chatpass_v2_invalid_authorization_context":
		return "plan_unavailable"
	case "subscription_sharing_user_unavailable", "subscription_sharing_usage_unavailable":
		return "plan_busy"
	case "subscription_sharing_invalid_user":
		return "sign_in_required"
	case "subscription_sharing_unsupported_capability", "subscription_sharing_route_not_supported":
		return "plan_unsupported"
	}
	return ""
}
func (g *Gateway) runResponses(ctx context.Context, p Profile, r Request, body []byte) (Result, error) {
	if r.Endpoint != openAIResource+"/responses" || r.Body["model"] != p.Model || r.Body["store"] != false || r.Body["stream"] != true {
		return Result{}, Invalid("endpoint")
	}
	var key string
	var e error
	if p.Auth == chatGPT {
		var done func()
		ctx, done = g.accounts.track(ctx, p.ID)
		defer done()
		key, e = g.access(ctx, p, true)
	} else {
		key, e = g.key(ctx, p)
	}
	if e != nil {
		return Result{}, e
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", openAIResource+"/responses", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+key)
	req.GetBody = nil
	var rt http.RoundTripper = g.accounts.client.Transport
	if rt == nil {
		tr, e := g.transport(ctx, p, req.URL.String(), false)
		if e != nil {
			return Result{}, e
		}
		defer tr.CloseIdleConnections()
		rt = tr
	}
	resp, e := rt.RoundTrip(req)
	if e != nil {
		return Result{}, connectionFailure(ctx, true)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, accountFailure(resp)
	}
	result, e := g.readEvents(ctx, p, r, resp.Body)
	if f, ok := e.(*Failure); ok {
		if id := resp.Header.Get("x-request-id"); remoteID.MatchString(id) {
			f.RequestID = id
		}
	}
	return result, e
}

// Only a completed response supplies the final text. A broken stream has
// an unknown outcome and is never retried on a different service.
func (g *Gateway) readEvents(ctx context.Context, p Profile, r Request, reader io.Reader) (Result, error) {
	src := &io.LimitedReader{R: reader, N: 8 << 20}
	scan := bufio.NewScanner(src)
	scan.Buffer(make([]byte, 8192), 4<<20)
	var frame bytes.Buffer
	for scan.Scan() {
		line := scan.Bytes()
		if len(line) > 0 {
			if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
				frame.Write(bytes.TrimSpace(data))
				frame.WriteByte('\n')
			}
			continue
		}
		if frame.Len() == 0 {
			continue
		}
		var event Object
		if json.Unmarshal(frame.Bytes(), &event) != nil {
			return Result{}, &Failure{Code: "incomplete_response", Uncertain: true}
		}
		frame.Reset()
		switch Text(event["type"]) {
		case "response.output_item.done", "response.output_item.added":
			if Text(asObject(event["item"])["type"]) == "function_call" {
				return Result{}, &Failure{Code: "invalid_response", Uncertain: true}
			}
		case "response.output_text.delta":
			if r.OnDelta != nil && Text(event["delta"]) != "" {
				r.OnDelta(Text(event["delta"]))
			}
		case "response.completed":
			response := asObject(event["response"])
			if response == nil || Text(response["status"]) != "completed" || response["error"] != nil {
				return Result{}, &Failure{Code: "incomplete_response", Uncertain: true}
			}
			return g.decode(ctx, p, r.Role, []byte(stringify(response)), "application/json", "")
		case "response.failed", "response.incomplete", "error":
			for _, problem := range []Object{asObject(asObject(event["response"])["error"]), asObject(event["error"]), event} {
				if code := accountErrorCode(problem); code != "" {
					return Result{}, &Failure{Code: code}
				}
			}
			return Result{}, &Failure{Code: "incomplete_response", Uncertain: true}
		}
	}
	if src.N == 0 {
		return Result{}, &Failure{Code: "response_too_large", Uncertain: true}
	}
	if scan.Err() != nil || ctx.Err() != nil {
		return Result{}, connectionFailure(ctx, true)
	}
	return Result{}, &Failure{Code: "incomplete_response", Uncertain: true}
}
