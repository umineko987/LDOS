package aigateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// CompleteText is the common provider entry for text productivity tools. It
// deliberately has no image, conversation, tools, or provider fallback inputs.
func (g *Gateway) CompleteText(ctx context.Context, p Profile, system, prompt string, delta func(string)) (string, error) {
	r, err := p.Build(Input{Role: "text", System: system, Prompt: prompt})
	if err != nil {
		return "", err
	}
	r.OnDelta = delta
	result, err := g.Do(ctx, p, r, nil)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(result.Text) == "" {
		return "", &Failure{Code: "invalid_response", Uncertain: true}
	}
	return result.Text, nil
}

func (g *Gateway) runTextStream(ctx context.Context, p Profile, r Request, body []byte) (Result, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", r.Endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{}, Invalid("endpoint")
	}
	if err := g.authorize(p, req); err != nil {
		return Result{}, err
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	tr, err := g.transport(ctx, p, r.Endpoint, false)
	if err != nil {
		return Result{}, err
	}
	defer tr.CloseIdleConnections()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return Result{}, connectionFailure(ctx, true)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, accountFailure(resp)
	}
	if strings.EqualFold(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), "text/event-stream") {
		if p.Protocol == Responses {
			return g.readEvents(ctx, p, r, resp.Body)
		}
		return readChatEvents(ctx, r.OnDelta, resp.Body)
	}
	// Some compatible services return a complete JSON response despite the
	// stream request. Accept it from this same HTTP response, without a retry.
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Result{}, connectionFailure(ctx, true)
	}
	if len(raw) > limit {
		return Result{}, &Failure{Code: "response_too_large", Uncertain: true}
	}
	return g.decode(ctx, p, "text", raw, "application/json", "")
}

func readChatEvents(ctx context.Context, delta func(string), src io.Reader) (Result, error) {
	capped := &io.LimitedReader{R: src, N: 8 << 20}
	scan := bufio.NewScanner(capped)
	scan.Buffer(make([]byte, 8192), 4<<20)
	var output, frame strings.Builder
	complete, done := false, false
	fail := func(code string) (Result, error) { return Result{}, &Failure{Code: code, Uncertain: true} }
	for scan.Scan() {
		line := scan.Text()
		if line != "" {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				frame.WriteString(strings.TrimSpace(data))
				frame.WriteByte(10)
			}
			continue
		}
		if frame.Len() == 0 {
			continue
		}
		packet := strings.TrimSpace(frame.String())
		frame.Reset()
		if packet == "[DONE]" {
			done = true
			break
		}
		var doc Object
		if json.Unmarshal([]byte(packet), &doc) != nil {
			return fail("incomplete_response")
		}
		if doc["error"] != nil {
			return Result{}, classify(200, []byte(packet), "", nil)
		}
		for _, entry := range array(doc["choices"]) {
			choice := asObject(entry)
			if ix := Int(choice["index"]); ix > 0 {
				return fail("invalid_response")
			}
			m := asObject(choice["delta"])
			if len(array(m["tool_calls"])) > 0 || m["function_call"] != nil {
				return fail("invalid_response")
			}
			if Text(m["refusal"]) != "" || Text(choice["finish_reason"]) == "content_filter" {
				return Result{}, &Failure{Code: "refused"}
			}
			if finish := Text(choice["finish_reason"]); finish != "" {
				if finish != "stop" {
					return fail("incomplete_response")
				}
				complete = true
			}
			if piece := Text(m["content"]); piece != "" {
				if output.Len()+len(piece) > 262144 {
					return fail("response_too_large")
				}
				output.WriteString(piece)
				if delta != nil {
					delta(piece)
				}
			}
		}
	}
	if capped.N == 0 {
		return fail("response_too_large")
	}
	if scan.Err() != nil || ctx.Err() != nil {
		return Result{}, connectionFailure(ctx, true)
	}
	if !complete && !done {
		return fail("incomplete_response")
	}
	if strings.TrimSpace(output.String()) == "" {
		return fail("empty_response")
	}
	return Result{Text: output.String()}, nil
}
