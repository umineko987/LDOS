package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/crawls"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/discoverydata"
	"ldos/backend/internal/httpapi"
	"ldos/backend/internal/redaction"
)

// Register mounts all subscription HTTP endpoints onto mux.
func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/datasets/{dataset_id}/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.List(r.Context(), r.PathValue("dataset_id"))
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("PATCH /api/v1/datasets/{dataset_id}/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AutoCheck *bool `json:"auto_check"`
		}
		if err := decodeBody(w, r, &body, 1024, false); err != nil {
			writeError(w, err)
			return
		}
		if body.AutoCheck == nil {
			writeError(w, problem(422, "validation_error", "请指定是否启动时检查过期订阅"))
			return
		}
		if err := s.setAutoCheck(r.Context(), r.PathValue("dataset_id"), *body.AutoCheck); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/v1/datasets/{dataset_id}/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		var body CreateSubscriptionsRequest
		if err := decodeBody(w, r, &body, 1<<20, false); err != nil {
			writeError(w, err)
			return
		}
		res, err := s.Create(r.Context(), r.PathValue("dataset_id"), body)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusCreated, res)
	})

	mux.HandleFunc("PATCH /api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}", func(w http.ResponseWriter, r *http.Request) {
		var body UpdateSubscriptionRequest
		if err := decodeBody(w, r, &body, 128<<10, false); err != nil {
			writeError(w, err)
			return
		}
		res, err := s.Update(r.Context(), r.PathValue("dataset_id"), r.PathValue("subscription_id"), body)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("DELETE /api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Delete(r.Context(), r.PathValue("dataset_id"), r.PathValue("subscription_id")); err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/v1/datasets/{dataset_id}/subscriptions/check", func(w http.ResponseWriter, r *http.Request) {
		var body StartCheckRequest
		if err := decodeBody(w, r, &body, 64<<10, true); err != nil {
			writeError(w, err)
			return
		}
		res, err := s.StartCheck(r.Context(), r.PathValue("dataset_id"), body)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusAccepted, res)
	})

	mux.HandleFunc("POST /api/v1/datasets/{dataset_id}/subscriptions/check/cancel", func(w http.ResponseWriter, r *http.Request) {
		var body CancelCheckRequest
		if err := decodeBody(w, r, &body, 16<<10, false); err != nil {
			writeError(w, err)
			return
		}
		res, err := s.CancelCheck(r.Context(), r.PathValue("dataset_id"), body.JobID)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("GET /api/v1/datasets/{dataset_id}/subscriptions/inbox", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit := 0
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > MaxInboxLimit {
				writeError(w, problem(422, "validation_error", "limit 参数无效"))
				return
			}
			limit = n
		}
		res, err := s.ListInbox(r.Context(), r.PathValue("dataset_id"), InboxQuery{
			Status:         strings.TrimSpace(q.Get("status")),
			SubscriptionID: strings.TrimSpace(q.Get("subscription_id")),
			Site:           strings.TrimSpace(q.Get("site")),
			Cursor:         strings.TrimSpace(q.Get("cursor")),
			Limit:          limit,
		})
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/v1/datasets/{dataset_id}/subscriptions/inbox/collect", func(w http.ResponseWriter, r *http.Request) {
		var body CollectInboxRequest
		if err := decodeBody(w, r, &body, 256<<10, false); err != nil {
			writeError(w, err)
			return
		}
		res, err := s.CollectInbox(r.Context(), r.PathValue("dataset_id"), body, r.Header.Get("Idempotency-Key"))
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/v1/datasets/{dataset_id}/subscriptions/inbox/decision", func(w http.ResponseWriter, r *http.Request) {
		var body InboxDecisionRequest
		if err := decodeBody(w, r, &body, 256<<10, false); err != nil {
			writeError(w, err)
			return
		}
		res, err := s.DecideInbox(r.Context(), r.PathValue("dataset_id"), body)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("GET /api/v1/datasets/{dataset_id}/subscriptions/{subscription_id}/runs", func(w http.ResponseWriter, r *http.Request) {
		limit := 0
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > MaxRunsLimit {
				writeError(w, problem(422, "validation_error", "limit 参数无效"))
				return
			}
			limit = n
		}
		res, err := s.ListRuns(r.Context(), r.PathValue("dataset_id"), r.PathValue("subscription_id"), limit)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httpapi.JSON(w, http.StatusOK, res)
	})
}

func decodeBody(w http.ResponseWriter, r *http.Request, target any, limit int64, allowEmpty bool) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(target)
	if errors.Is(err, io.EOF) && allowEmpty {
		return nil
	}
	if err != nil || decoder.Decode(new(any)) != io.EOF {
		return problem(422, "validation_error", "请求必须是有效 JSON，且只能包含支持的字段")
	}
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	w.Header().Set("Cache-Control", "no-store")
	status, code, message, details := 500, "internal_error", "服务内部错误", any(nil)
	var own *Error
	var collectErr *collect.Error
	var remote *discovery.Error
	var remoteData *discoverydata.Error
	var dataset *datasets.Error
	var crawl *crawls.Error
	switch {
	case errors.Is(err, context.Canceled):
		status, code, message = 499, "request_cancelled", "请求已取消"
	case errors.Is(err, context.DeadlineExceeded):
		status, code, message = 504, "request_timeout", "请求超时，请重试"
	case errors.As(err, &own):
		status, code, message, details = own.Status, own.Code, own.Message, own.Details
	case errors.As(err, &collectErr):
		status, code, message, details = collectErr.Status, collectErr.Code, collectErr.Message, collectErr.Details
	case errors.As(err, &dataset) && dataset.Status >= 400 && dataset.Status < 600:
		status, code, message, details = dataset.Status, dataset.Code, dataset.Message, dataset.Details
	case errors.As(err, &crawl) && crawl.Status >= 400 && crawl.Status < 600:
		status, code, message, details = crawl.Status, crawl.Code, crawl.Message, crawl.Details
	case errors.As(err, &remote):
		status, code, message, details = 502, remote.Code, remote.Message, remote.Details
		if strings.HasPrefix(remote.Code, "invalid_") {
			status = 422
		} else if remote.Code == "authentication" || remote.Code == "danbooru_auth_required" {
			status = 401
		}
		if info, ok := remote.Details.(map[string]any); ok {
			if upstream, ok := info["status_code"].(int); ok && (upstream == 401 || upstream == 403 || upstream == 404 || upstream == 422 || upstream == 429) {
				status = upstream
			}
		}
	case errors.As(err, &remoteData):
		status, code, message = 502, remoteData.Code, remoteData.Message
		if strings.HasPrefix(code, "invalid_") {
			status = 422
		}
	}
	httpapi.Error(w, status, code, redaction.Text(message, 500), details)
}
