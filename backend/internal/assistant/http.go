package assistant

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

func body[T any](r *http.Request) (T, error) {
	var v T
	raw, e := io.ReadAll(io.LimitReader(r.Body, (8<<20)+1))
	if e != nil || len(raw) > 8<<20 {
		return v, invalid("body")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return v, invalid("body")
	}
	return v, nil
}
func reply(w http.ResponseWriter, v any, e error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if e != nil {
		f := failure(e)
		code := http.StatusConflict
		switch f.Code {
		case "ai_internal", "journal_error":
			code = 500
		case "invalid_parameter", "invalid_selection", "empty_selection", "invalid_image", "invalid_tool_call", "scope_empty", "dataset_required":
			code = 422
		case "run_missing", "session_missing", "provider_missing", "dataset_not_found", "image_version_missing", "dataset_asset_not_member":
			code = 404
		}
		w.WriteHeader(code)
		v = Row{"error": Row{"code": f.Code, "message": f.Error(), "details": f, "request_id": w.Header().Get("X-Request-ID")}}
	}
	_ = json.NewEncoder(w).Encode(v)
}
func (s *Service) Register(mux *http.ServeMux) {
	bind := func(pattern string, fn func(*http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { v, e := fn(r); reply(w, v, e) })
	}
	bind("GET /api/v1/ai/models", func(r *http.Request) (any, error) {
		return Row{"revision": aigateway.CatalogRevision, "items": aigateway.Catalog()}, nil
	})
	bind("GET /api/v1/ai/providers", func(r *http.Request) (any, error) { v, e := s.Gateway.List(r.Context()); return Row{"items": v}, e })
	bind("POST /api/v1/ai/providers", func(r *http.Request) (any, error) {
		v, e := body[aigateway.Update](r)
		if e != nil {
			return nil, e
		}
		return s.Gateway.Save(r.Context(), v)
	})
	bind("DELETE /api/v1/ai/providers/{provider_id}", func(r *http.Request) (any, error) {
		rev, e := strconv.Atoi(r.URL.Query().Get("revision"))
		if e != nil || rev < 1 {
			return nil, invalid("revision")
		}
		e = s.Gateway.Delete(r.Context(), r.PathValue("provider_id"), rev)
		return Row{"deleted": e == nil}, e
	})
	bind("POST /api/v1/ai/providers/discover", func(r *http.Request) (any, error) {
		v, e := body[aigateway.Update](r)
		if e != nil {
			return nil, e
		}
		ids, e := s.Gateway.DiscoverDraft(r.Context(), v)
		return Row{"items": ids}, e
	})
	bind("POST /api/v1/ai/providers/{provider_id}/discover", func(r *http.Request) (any, error) {
		p, e := s.Gateway.Get(r.Context(), r.PathValue("provider_id"))
		if e != nil {
			return nil, e
		}
		ids, e := s.Gateway.Discover(r.Context(), p)
		return Row{"items": ids}, e
	})
	bind("POST /api/v1/ai/providers/{provider_id}/preview", func(r *http.Request) (any, error) {
		p, e := s.Gateway.Get(r.Context(), r.PathValue("provider_id"))
		if e != nil {
			return nil, e
		}
		v, e := body[struct {
			Role       string `json:"role"`
			Parameters Row    `json:"parameters"`
			Count      int    `json:"count"`
			Masked     bool   `json:"masked"`
		}](r)
		if e != nil || v.Count < 0 || v.Count > 16 {
			return nil, invalid("preview")
		}
		i := aigateway.Input{Role: v.Role, Prompt: "preview", Params: v.Parameters}
		for j := 0; j < v.Count; j++ {
			i.Images = append(i.Images, []byte{1})
		}
		if v.Masked {
			i.MaskMode = p.MaskMode()
			if i.MaskMode != "local" {
				i.Mask = []byte{1}
			}
		}
		if i.Role == "agent" {
			i.Tools = Tools()
		}
		req, e := p.Build(i)
		return req.Preview, e
	})
	bind("GET /api/v1/agent/tools", func(r *http.Request) (any, error) {
		out := []Row{}
		for _, d := range toolDefinitions() {
			out = append(out, Row{"name": d.name, "description": d.help, "schema": schema(d), "requires_approval": d.approve})
		}
		return Row{"items": out}, nil
	})
	bind("GET /api/v1/agent/sessions", func(r *http.Request) (any, error) { rows, e := s.Sessions(r.Context()); return Row{"items": rows}, e })
	bind("POST /api/v1/agent/sessions", func(r *http.Request) (any, error) {
		v, e := body[struct {
			Title string `json:"title"`
		}](r)
		if e != nil {
			return nil, e
		}
		return s.Session(r.Context(), v.Title)
	})
	bind("GET /api/v1/agent/sessions/{session_id}", func(r *http.Request) (any, error) {
		id := r.PathValue("session_id")
		rows, e := s.Runs(r.Context(), id, "")
		return Row{"items": rows}, e
	})
	bind("POST /api/v1/agent/sessions/{session_id}/messages", func(r *http.Request) (any, error) {
		v, e := body[Message](r)
		if e != nil || v.Edit != nil {
			return nil, invalid("message")
		}
		return s.Submit(r.Context(), r.PathValue("session_id"), v)
	})
	bind("GET /api/v1/agent/runs", func(r *http.Request) (any, error) {
		rows, e := s.Runs(r.Context(), r.URL.Query().Get("session_id"), r.URL.Query().Get("dataset_id"))
		return Row{"items": rows}, e
	})
	bind("GET /api/v1/agent/runs/{run_id}", func(r *http.Request) (any, error) { return s.Trace(r.Context(), r.PathValue("run_id")) })
	bind("POST /api/v1/agent/runs/{run_id}/actions", func(r *http.Request) (any, error) {
		v, e := body[Action](r)
		if e != nil {
			return nil, e
		}
		return s.Act(r.Context(), r.PathValue("run_id"), v)
	})
	const base = "/api/v1/datasets/{dataset_id}"
	bind("GET "+base+"/image-edits", func(r *http.Request) (any, error) {
		id := r.PathValue("dataset_id")
		if e := s.Datasets.Require(r.Context(), id); e != nil {
			return nil, e
		}
		rows, e := s.Runs(r.Context(), "", id)
		filtered := []*Run{}
		for _, run := range rows {
			for j := range run.Steps {
				if imageStep(&run.Steps[j]) {
					filtered = append(filtered, run)
					break
				}
			}
		}
		return Row{"items": filtered}, e
	})
	bind("POST "+base+"/image-edits", func(r *http.Request) (any, error) {
		v, e := body[Manual](r)
		if e != nil {
			return nil, e
		}
		id := r.PathValue("dataset_id")
		if v.Scope.DatasetID != "" && v.Scope.DatasetID != id {
			return nil, invalid("dataset_id")
		}
		v.Scope.DatasetID = id
		return s.Submit(r.Context(), v.SessionID, Message{Scope: v.Scope, Budget: v.Budget, Edit: &v.Edit})
	})
	bind("POST "+base+"/image-edits/preview", func(r *http.Request) (any, error) {
		v, e := body[struct {
			AssetID string `json:"asset_id"`
			Edit    Edit   `json:"edit"`
		}](r)
		if e != nil {
			return nil, e
		}
		ctx := r.Context()
		id := r.PathValue("dataset_id")
		run := &Run{Scope: Scope{DatasetID: id, AssetIDs: []string{v.AssetID}}}
		step := &Step{Tool: "image_edit", Edit: &v.Edit}
		if e = s.prepareImage(ctx, run, step); e != nil {
			return nil, e
		}
		return step, nil
	})
	bind("GET "+base+"/image-versions", func(r *http.Request) (any, error) {
		id := r.PathValue("dataset_id")
		asset := r.URL.Query().Get("asset_id")
		if e := s.Datasets.Require(r.Context(), id); e != nil {
			return nil, e
		}
		rows, e := s.Library.List(r.Context(), id, asset, r.URL.Query().Get("run_id"))
		if e != nil {
			return nil, e
		}
		history := []Row{}
		if asset != "" {
			history, e = s.Library.History(r.Context(), id, asset)
		}
		if history == nil {
			history = []Row{}
		}
		return Row{"items": rows, "history": history}, e
	})
	bind("POST "+base+"/image-versions", func(r *http.Request) (any, error) {
		v, e := body[struct {
			Action string                   `json:"action"`
			Items  []datasetimages.Decision `json:"items"`
		}](r)
		if e != nil {
			return nil, e
		}
		if e = s.Library.Decide(r.Context(), r.PathValue("dataset_id"), v.Action, v.Items); e != nil {
			return nil, e
		}
		return Row{"count": len(v.Items)}, nil
	})
	for _, suffix := range []string{"/content", "/thumbnail"} {
		mux.HandleFunc("GET "+base+"/assets/{asset_id}"+suffix, s.media)
	}
}
func (s *Service) media(w http.ResponseWriter, r *http.Request) {
	id, asset := r.PathValue("dataset_id"), r.PathValue("asset_id")
	q := r.URL.Query()
	version := q.Get("version")
	snap, raw, e := s.Library.Read(r.Context(), id, asset, version)
	if e != nil {
		reply(w, nil, e)
		return
	}
	if v := q.Get("rev"); v != "" && v != strconv.FormatInt(snap.Revision, 10) {
		reply(w, nil, datasetimages.ErrConflict)
		return
	}
	size := 0
	if strings.HasSuffix(r.URL.Path, "/thumbnail") {
		size = 256
		if q.Get("size") == "512" {
			size = 512
		} else if q.Get("size") != "" && q.Get("size") != "256" {
			reply(w, nil, invalid("size"))
			return
		}
	}
	etag := "\"" + snap.SHA + "-" + strconv.FormatInt(snap.Revision, 10) + "-" + strconv.Itoa(size) + "\""
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(304)
		return
	}
	mime := http.DetectContentType(raw)
	if size != 0 || mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" && mime != "image/gif" {
		raw, e = imageedit.EncodeDisplay(raw, size)
		if e != nil {
			reply(w, nil, e)
			return
		}
		mime = "image/png"
	}
	w.Header().Set("Content-Type", mime)
	http.ServeContent(w, r, "image", time.Time{}, bytes.NewReader(raw))
}
