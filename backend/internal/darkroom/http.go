package darkroom

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/apijson"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/imageedit"
)

func (s *Service) Register(mux *http.ServeMux) {
	const base = "/api/v1/datasets/{dataset_id}"
	bind := func(pattern string, fn func(*http.Request) (any, error)) { apijson.Bind(mux, pattern, fn) }
	bind("GET "+base+"/darkroom", func(r *http.Request) (any, error) {
		members, e := s.Datasets.DarkroomMembers(r.Context(), r.PathValue("dataset_id"))
		if e != nil {
			return nil, e
		}
		if members == nil {
			members = []datasetimages.Row{}
		}
		for _, member := range members {
			member["conflict"] = member["conflict"] == int64(1)
		}
		return datasetimages.Row{"items": members}, nil
	})
	bind("POST "+base+"/external-edits", func(r *http.Request) (any, error) {
		v, e := apijson.Body[Target](r)
		if e != nil {
			return nil, e
		}
		return s.StartCopy(r.Context(), r.PathValue("dataset_id"), v)
	})
	bind("POST "+base+"/external-edits/{copy_id}/read", func(r *http.Request) (any, error) {
		v, e := apijson.Body[struct {
			Force bool `json:"force"`
		}](r)
		if e != nil {
			return nil, e
		}
		return s.ReadCopy(r.Context(), r.PathValue("dataset_id"), r.PathValue("copy_id"), v.Force)
	})
	bind("DELETE "+base+"/external-edits/{copy_id}", func(r *http.Request) (any, error) {
		e := s.closeCopies(r.PathValue("dataset_id"), "", r.PathValue("copy_id"))
		return CopyStatus{ID: r.PathValue("copy_id"), State: "closed"}, e
	})
	bind("POST "+base+"/image-crops", func(r *http.Request) (any, error) {
		req, err := apijson.Body[Crop](r)
		if err != nil {
			return nil, err
		}
		return s.Crop(r.Context(), r.PathValue("dataset_id"), req)
	})
	bind("POST "+base+"/image-edits", func(r *http.Request) (any, error) {
		v, err := apijson.Body[Batch](r)
		if err != nil {
			return nil, err
		}
		work, e := s.submit(r.Context(), r.PathValue("dataset_id"), v)
		if e != nil {
			return nil, e
		}
		return work.snapshot(), nil
	})
	bind("GET "+base+"/image-edits", func(r *http.Request) (any, error) {
		return s.Status(r.Context(), r.PathValue("dataset_id"), "")
	})
	bind("DELETE "+base+"/image-edits/{request_id}", func(r *http.Request) (any, error) {
		return s.Status(r.Context(), r.PathValue("dataset_id"), r.PathValue("request_id"))
	})
	bind("GET "+base+"/image-versions", func(r *http.Request) (any, error) {
		id := r.PathValue("dataset_id")
		asset := r.URL.Query().Get("asset_id")
		if e := s.Datasets.Require(r.Context(), id); e != nil {
			return nil, e
		}
		rows, e := s.Library.List(r.Context(), id, asset)
		if e != nil {
			return nil, e
		}
		history := []datasetimages.Row{}
		if asset != "" {
			history, e = s.Library.History(r.Context(), id, asset)
		}
		if history == nil {
			history = []datasetimages.Row{}
		}
		return datasetimages.Row{"items": rows, "history": history}, e
	})
	bind("POST "+base+"/image-versions", func(r *http.Request) (any, error) {
		v, e := apijson.Body[struct {
			Action string                   `json:"action"`
			Items  []datasetimages.Decision `json:"items"`
		}](r)
		if e != nil {
			return nil, e
		}
		if e = s.Library.Decide(r.Context(), r.PathValue("dataset_id"), v.Action, v.Items); e != nil {
			return nil, e
		}
		if v.Action != "reject" {
			for _, item := range v.Items {
				_ = s.closeCopies(r.PathValue("dataset_id"), item.AssetID, "")
			}
		}
		return datasetimages.Row{"count": len(v.Items)}, nil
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
		apijson.Reply(w, nil, e)
		return
	}
	if v := q.Get("rev"); v != "" && v != strconv.FormatInt(snap.Revision, 10) {
		apijson.Reply(w, nil, datasetimages.ErrConflict)
		return
	}
	size := 0
	if strings.HasSuffix(r.URL.Path, "/thumbnail") {
		size = 256
		if q.Get("size") == "512" {
			size = 512
		} else if q.Get("size") != "" && q.Get("size") != "256" {
			apijson.Reply(w, nil, aigateway.Invalid("size"))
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
			apijson.Reply(w, nil, e)
			return
		}
		mime = "image/png"
	}
	w.Header().Set("Content-Type", mime)
	http.ServeContent(w, r, "image", time.Time{}, bytes.NewReader(raw))
}
