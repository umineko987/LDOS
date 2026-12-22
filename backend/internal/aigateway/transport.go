package aigateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"ldos/backend/internal/network"
)

const maxReply = 128 << 20
const maxImage = 50 << 20
const interactionRevision = "2026-05-20"

var remoteID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,199}$`)

func (g *Gateway) acquire(ctx context.Context, p Profile) (func(), error) {
	key := p.BaseURL
	for {
		g.mu.Lock()
		if g.active[key] < max(p.Concurrency, 1) {
			g.active[key]++
			g.mu.Unlock()
			return func() {
				g.mu.Lock()
				defer g.mu.Unlock()
				g.active[key]--
				close(g.changed)
				g.changed = make(chan struct{})
			}, nil
		}
		wait := g.changed
		g.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, &Failure{Code: "cancelled"}
		}
	}
}
func sameOrigin(a, b string) bool {
	u, err := url.Parse(a)
	v, e := url.Parse(b)
	return err == nil && e == nil && strings.EqualFold(u.Scheme, v.Scheme) && strings.EqualFold(u.Host, v.Host)
}

// Only an explicitly configured loopback model may return loopback resources,
// on its own origin. Never use the authenticated transport for a result URL.
func (g *Gateway) transport(ctx context.Context, p Profile, raw string, resource bool) (*http.Transport, error) {
	t, e := network.ValidateSyntax(raw, true)
	local := isLocal(t.Hostname)
	if e != nil || (!resource || local) && !sameOrigin(raw, p.BaseURL) || local && t.Port == g.localPort || !local && t.Scheme != "https" {
		return nil, &Failure{Code: "unsafe_target"}
	}
	ips, e := network.ValidateDirect(ctx, raw, local, true, nil)
	if e != nil {
		return nil, &Failure{Code: "unsafe_target"}
	}
	if local {
		for _, addr := range ips {
			if !net.ParseIP(addr).IsLoopback() {
				return nil, &Failure{Code: "unsafe_target"}
			}
		}
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	tr := &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: 15 * time.Second, MaxResponseHeaderBytes: 1 << 20}
	if !resource && !local && p.Proxy == "system" {
		u, _ := url.Parse(raw)
		proxy, err := http.ProxyFromEnvironment(&http.Request{URL: u})
		if err != nil {
			return nil, Invalid("proxy")
		}
		if proxy != nil {
			tr.Proxy = http.ProxyURL(proxy)
			tr.DialContext = d.DialContext
			return tr, nil
		}
	}
	// Pin the validated DNS answers through connection establishment.
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		var last error
		for _, ip := range ips {
			c, e := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(t.Port)))
			if e == nil {
				return c, nil
			}
			last = e
		}
		return nil, last
	}
	return tr, nil
}
func (g *Gateway) send(ctx context.Context, p Profile, endpoint string, body []byte, mime string, resource bool, limit int64, params Object) ([]byte, string, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if e != nil {
		return nil, "", Invalid("endpoint")
	}
	if !resource {
		if e = g.authorize(p, req); e != nil {
			return nil, "", e
		}
		if p.Protocol == Interactions {
			req.Header.Set("Api-Revision", interactionRevision)
		}
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	tr, e := g.transport(ctx, p, endpoint, resource)
	if e != nil {
		return nil, "", e
	}
	defer tr.CloseIdleConnections()
	// One RoundTrip, no redirect, no replayable body. A 307 must never forward a key or a prompt.
	req.GetBody = nil
	resp, e := tr.RoundTrip(req)
	if e != nil {
		return nil, "", connectionFailure(ctx, body != nil)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
		return nil, "", classify(resp.StatusCode, b, resp.Header.Get("Retry-After"), params)
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil {
		return nil, "", connectionFailure(ctx, body != nil)
	}
	if int64(len(data)) > limit {
		return nil, "", &Failure{Code: "response_too_large", Uncertain: true}
	}
	return data, strings.ToLower(strings.Split(resp.Header.Get("Content-Type"), ";")[0]), nil
}
func connectionFailure(ctx context.Context, sent bool) error {
	code := "disconnected"
	if errors.Is(ctx.Err(), context.Canceled) {
		code = "cancelled"
	} else if ctx.Err() != nil {
		code = "timeout"
	}
	return &Failure{Code: code, Uncertain: sent}
}
func classify(status int, b []byte, wait string, params Object) *Failure {
	f := &Failure{HTTP: status, Code: "upstream_error", Uncertain: true}
	var root Object
	_ = json.Unmarshal(b, &root)
	problem := asObject(root["error"])
	if problem == nil {
		problem = root
	}
	msg := strings.ToLower(string(b))
	switch {
	case status >= 300 && status < 400:
		f.Code = "redirect_blocked"
	case status == 401 || status == 403:
		f.Code = "authentication"
		f.Uncertain = false
	case status == 402 || strings.Contains(msg, "insufficient_quota") || strings.Contains(msg, "insufficient balance") || strings.Contains(msg, "余额不足"):
		f.Code = "quota"
		f.Uncertain = false
	case status == 429:
		f.Code = "rate_limited"
		if n, e := strconv.Atoi(wait); e == nil && n >= 0 {
			f.RetryAfter = strconv.Itoa(n)
		} else if d, e := http.ParseTime(wait); e == nil {
			f.RetryAfter = d.Format(time.RFC3339)
		}
	case status == 408 || status == 504:
		f.Code = "timeout"
	case status == 415 || status == 400 && (strings.Contains(msg, "multipart") || strings.Contains(msg, "content-type")):
		f.Code = "encoding_rejected"
	case status == 400 || status == 422 || status == 200:
		f.Code = "request_rejected"
		if strings.Contains(msg, "safety") || strings.Contains(msg, "content_policy") || strings.Contains(msg, "moderation_blocked") {
			f.Code = "refused"
			break
		}
		key := Text(problem["param"])
		if key == "" {
			key = Text(problem["parameter"])
		}
		keys := []string{"mask", "markup", "strict"}
		for k := range params {
			if fieldName.MatchString(k) {
				keys = append(keys, k)
			}
		}
		if key != "" && slices.Contains(keys, key) {
			f.Parameter = key
		} else {
			matches := map[string]bool{}
			for _, k := range keys {
				if regexp.MustCompile(`\b` + regexp.QuoteMeta(strings.ToLower(k)) + `\b`).MatchString(msg) {
					matches[k] = true
				}
			}
			if len(matches) == 1 {
				for k := range matches {
					f.Parameter = k
				}
			}
		}
		if f.Parameter != "" {
			f.Code = "parameter_rejected"
		}
	}
	return f
}

func (g *Gateway) Discover(ctx context.Context, p Profile) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(30, p.Timeout))*time.Second)
	defer cancel()
	path := p.ListPath
	if path == "" {
		switch p.Protocol {
		case Gemini, Interactions:
			path = "/v1beta/models"
		case Router:
			path = "/api/v1/images/models"
		case Ark, BytePlus:
			path = "/api/v3/models"
		default:
			path = "/v1/models"
		}
	}
	raw, _, err := g.send(ctx, p, p.Endpoint(path), nil, "", false, 8<<20, nil)
	if err != nil {
		return nil, err
	}
	var response Object
	if json.Unmarshal(raw, &response) != nil {
		return nil, &Failure{Code: "invalid_response"}
	}
	items := []string{}
	for _, k := range []string{"data", "models"} {
		a, _ := response[k].([]any)
		for _, el := range a {
			o := asObject(el)
			id := Text(o["id"])
			if id == "" {
				id = strings.TrimPrefix(Text(o["name"]), "models/")
			}
			if id == "" {
				id = Text(el)
			}
			if modelName.MatchString(id) {
				items = append(items, id)
			}
		}
	}
	if response["data"] == nil && response["models"] == nil {
		return nil, &Failure{Code: "invalid_response"}
	}
	slices.Sort(items)
	return slices.Compact(items), nil
}

// Do submits once. The caller must durably journal the attempt before calling Do.
func (g *Gateway) Do(ctx context.Context, p Profile, req Request, remember func(string) error) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.Timeout)*time.Second)
	defer cancel()
	done, e := g.acquire(ctx, p)
	if e != nil {
		return Result{}, e
	}
	defer done()
	body, mime, e := req.encode()
	if e != nil {
		return Result{}, Invalid("encoding")
	}
	limit := int64(maxReply)
	if req.Role != "edit" {
		limit = 4 << 20
	}
	raw, typ, e := g.send(ctx, p, req.Endpoint, body, mime, false, limit, asObject(req.Preview["parameters"]))
	if e != nil {
		return Result{}, e
	}
	if a := p.Poll; a != nil && req.Role == "edit" {
		var response Object
		if json.Unmarshal(raw, &response) == nil && lookup(response, a.ID) != nil {
			id := scalar(lookup(response, a.ID))
			if !remoteID.MatchString(id) || strings.Contains(id, "..") {
				return Result{}, &Failure{Code: "invalid_task_id", Uncertain: true}
			}
			if remember == nil || remember(id) != nil {
				return Result{RemoteID: id}, &Failure{Code: "journal_error", Uncertain: true}
			}
			return g.poll(ctx, p, id)
		}
	}
	return g.decode(ctx, p, req.Role, raw, typ, p.Result)
}

// Query never submits an image, even when the old job no longer exists.
func (g *Gateway) Query(ctx context.Context, p Profile, id string) (Result, error) {
	if p.Poll == nil || !remoteID.MatchString(id) || strings.Contains(id, "..") {
		return Result{}, Invalid("task_id")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.Timeout)*time.Second)
	defer cancel()
	done, err := g.acquire(ctx, p)
	if err != nil {
		return Result{}, err
	}
	defer done()
	return g.poll(ctx, p, id)
}
func (g *Gateway) poll(ctx context.Context, p Profile, id string) (Result, error) {
	a := p.Poll
	path := strings.ReplaceAll(a.Path, "{id}", id)
	for {
		b, typ, e := g.send(ctx, p, p.Endpoint(path), nil, "", false, maxReply, nil)
		if e != nil {
			var f *Failure
			if errors.As(e, &f) {
				f.Uncertain = true
			}
			return Result{RemoteID: id}, e
		}
		var v Object
		if json.Unmarshal(b, &v) != nil || lookup(v, a.Status) == nil {
			return Result{RemoteID: id}, &Failure{Code: "invalid_status", Uncertain: true}
		}
		status := scalar(lookup(v, a.Status))
		switch {
		case slices.Contains(strings.Split(a.Success, ","), status):
			r, e := g.decode(ctx, p, "edit", b, typ, a.Result)
			r.RemoteID = id
			return r, e
		case slices.Contains(strings.Split(a.Failed, ","), status):
			return Result{RemoteID: id}, &Failure{Code: "remote_failed", Uncertain: true}
		}
		select {
		case <-ctx.Done():
			return Result{RemoteID: id}, connectionFailure(ctx, true)
		case <-time.After(time.Duration(a.Interval) * time.Second):
		}
	}
}
func scalar(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if n := Int(v); n >= 0 {
		return strconv.Itoa(n)
	}
	return ""
}
func lookup(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		switch o := v.(type) {
		case Object:
			v = o[k]
		case []any:
			i, e := strconv.Atoi(k)
			if e != nil || i < 0 || i >= len(o) {
				return nil
			}
			v = o[i]
		default:
			return nil
		}
	}
	return v
}
