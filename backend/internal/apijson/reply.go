package apijson

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"ldos/backend/internal/aigateway"
	"ldos/backend/internal/datasetimages"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/imageedit"
)

func Body[T any](r *http.Request) (T, error) {
	var v T
	raw, e := io.ReadAll(io.LimitReader(r.Body, (8<<20)+1))
	if e != nil || len(raw) > 8<<20 {
		return v, aigateway.Invalid("body")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return v, aigateway.Invalid("body")
	}
	return v, nil
}
func Reply(w http.ResponseWriter, v any, e error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if e != nil {
		f := failure(e)
		code := http.StatusConflict
		switch f.Code {
		case "ai_internal", "journal_error":
			code = 500
		case "invalid_parameter", "invalid_selection", "empty_selection", "invalid_image", "dataset_required":
			code = 422
		case "provider_missing", "dataset_not_found", "image_version_missing", "dataset_asset_not_member":
			code = 404
		}
		w.WriteHeader(code)
		details := struct {
			*aigateway.Failure
			Stop bool `json:"stop_batch"`
		}{f, f.StopBatch()}
		v = map[string]any{"error": map[string]any{"code": f.Code, "message": f.Error(), "details": details, "request_id": w.Header().Get("X-Request-ID")}}
	}
	_ = json.NewEncoder(w).Encode(v)
}
func failure(e error) *aigateway.Failure {
	var a *aigateway.Failure
	var d *datasets.Error
	switch {
	case errors.As(e, &a):
		return a
	case errors.As(e, &d):
		return &aigateway.Failure{Code: d.Code}
	case errors.Is(e, context.Canceled):
		return &aigateway.Failure{Code: "cancelled"}
	case errors.Is(e, context.DeadlineExceeded):
		return &aigateway.Failure{Code: "timeout"}
	}
	for _, known := range []error{datasetimages.ErrSource, datasetimages.ErrConflict, datasetimages.ErrMissing, datasetimages.ErrData, datasetimages.ErrRisk, datasetimages.ErrBusy, imageedit.ErrLimit, imageedit.ErrMask, imageedit.ErrEmpty, imageedit.ErrImage, imageedit.ErrOutside} {
		if errors.Is(e, known) {
			return &aigateway.Failure{Code: known.Error()}
		}
	}
	return &aigateway.Failure{Code: "ai_internal"}
}
func Bind(mux *http.ServeMux, pattern string, f func(*http.Request) (any, error)) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { value, err := f(r); Reply(w, value, err) })
}
