package knowledge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const maxRequestBodyBytes = 2 << 20 // 2 MiB

// Register mounts all Three-Tier Domain Knowledge HTTP routes on mux.
func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/knowledge/status", func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, s.Status(r.Context()), nil)
	})

	mux.HandleFunc("POST /api/v1/knowledge/pack/check", func(w http.ResponseWriter, r *http.Request) {
		status, err := s.CheckForUpdate(r.Context())
		respondJSON(w, http.StatusOK, status, err)
	})
	mux.HandleFunc("POST /api/v1/knowledge/pack/install", func(w http.ResponseWriter, r *http.Request) {
		var req InstallPackRequest
		if err := decodeStrictJSON(w, r, &req); err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		status, err := s.InstallOrUpdate(r.Context(), req)
		respondJSON(w, http.StatusOK, status, err)
	})

	mux.HandleFunc("DELETE /api/v1/knowledge/pack", func(w http.ResponseWriter, r *http.Request) {
		status, err := s.Remove(r.Context())
		respondJSON(w, http.StatusOK, status, err)
	})

	mux.HandleFunc("GET /api/v1/knowledge/entities/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		query := strings.TrimSpace(q.Get("q"))
		if query == "" {
			query = strings.TrimSpace(q.Get("query"))
		}
		kind := strings.TrimSpace(q.Get("kind"))
		limit := 20
		if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
			n, err := strconv.Atoi(rawLimit)
			if err != nil || n < 1 || n > 100 {
				respondJSON(w, 0, nil, validationError("limit 必须为 1 到 100 之间的整数"))
				return
			}
			limit = n
		}
		res, err := s.SearchEntities(r.Context(), query, kind, limit)
		respondJSON(w, http.StatusOK, res, err)
	})

	mux.HandleFunc("GET /api/v1/knowledge/entities/{kind}/{tag}", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.GetEntity(r.Context(), r.PathValue("kind"), r.PathValue("tag"))
		respondJSON(w, http.StatusOK, res, err)
	})

	mux.HandleFunc("POST /api/v1/knowledge/entities/{kind}/{tag}/refresh", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.RefreshEntity(r.Context(), r.PathValue("kind"), r.PathValue("tag"))
		respondJSON(w, http.StatusOK, res, err)
	})

	mux.HandleFunc("POST /api/v1/knowledge/tags/resolve", func(w http.ResponseWriter, r *http.Request) {
		var req ResolveTagsRequest
		if err := decodeStrictJSON(w, r, &req); err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		res, err := s.ResolveTags(r.Context(), req)
		respondJSON(w, http.StatusOK, res, err)
	})

	// Tier 3: Personal Tag Slot Overrides CRUD
	mux.HandleFunc("GET /api/v1/knowledge/personal/overrides", func(w http.ResponseWriter, r *http.Request) {
		items, err := s.ListOverrides(r.Context(), r.URL.Query().Get("scope"))
		if err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"items": items}, nil)
	})

	upsertOverrideHandler := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Scope           string `json:"scope"`
			Tag             string `json:"tag"`
			LoraSlot        string `json:"lora_slot"`
			ImageActionHint string `json:"image_action_hint"`
		}
		if err := decodeStrictJSON(w, r, &body); err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		ov, err := s.UpsertOverride(r.Context(), PersonalOverride{
			Scope:           body.Scope,
			Tag:             body.Tag,
			LoraSlot:        body.LoraSlot,
			ImageActionHint: body.ImageActionHint,
		})
		respondJSON(w, http.StatusOK, ov, err)
	}
	mux.HandleFunc("PUT /api/v1/knowledge/personal/overrides", upsertOverrideHandler)
	mux.HandleFunc("POST /api/v1/knowledge/personal/overrides", upsertOverrideHandler)

	mux.HandleFunc("DELETE /api/v1/knowledge/personal/overrides", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		scope := strings.TrimSpace(q.Get("scope"))
		tag := strings.TrimSpace(q.Get("tag"))
		allParam := strings.ToLower(strings.TrimSpace(q.Get("all")))
		if allParam != "" {
			switch allParam {
			case "true", "1":
				if tag != "" {
					respondJSON(w, 0, nil, validationError("all=true 时不能同时指定 tag"))
					return
				}
				deletedCount, err := s.ClearOverrides(r.Context(), scope)
				if err != nil {
					respondJSON(w, 0, nil, err)
					return
				}
				respondJSON(w, http.StatusOK, map[string]any{
					"deleted":       deletedCount > 0,
					"deleted_count": deletedCount,
					"scope":         scope,
					"tag":           "",
				}, nil)
				return
			case "false", "0":
				// Fall through to single-override delete.
			default:
				respondJSON(w, 0, nil, validationError("all 参数必须为 true 或 false"))
				return
			}
		}
		if scope == "" && tag == "" && r.Body != nil && r.ContentLength != 0 {
			var body struct {
				Scope string `json:"scope"`
				Tag   string `json:"tag"`
			}
			if err := decodeStrictJSON(w, r, &body); err != nil {
				respondJSON(w, 0, nil, err)
				return
			}
			scope = body.Scope
			tag = body.Tag
		}
		deleted, err := s.DeleteOverride(r.Context(), scope, tag)
		if err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		deletedCount := int64(0)
		if deleted {
			deletedCount = 1
		}
		respondJSON(w, http.StatusOK, map[string]any{
			"deleted":       deleted,
			"deleted_count": deletedCount,
			"scope":         scope,
			"tag":           normalizeTag(tag),
		}, nil)
	})

	// Tier 3: Personal Local Entity Cards CRUD
	mux.HandleFunc("GET /api/v1/knowledge/personal/cards", func(w http.ResponseWriter, r *http.Request) {
		items, err := s.ListCards(r.Context(), r.URL.Query().Get("kind"))
		if err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"items": items}, nil)
	})

	mux.HandleFunc("POST /api/v1/knowledge/personal/cards", func(w http.ResponseWriter, r *http.Request) {
		var card PersonalCard
		if err := decodeStrictJSON(w, r, &card); err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		created, err := s.CreateCard(r.Context(), card)
		respondJSON(w, http.StatusCreated, created, err)
	})

	mux.HandleFunc("GET /api/v1/knowledge/personal/cards/{id}", func(w http.ResponseWriter, r *http.Request) {
		card, err := s.GetCard(r.Context(), r.PathValue("id"))
		if err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		if card == nil {
			respondJSON(w, 0, nil, failure(http.StatusNotFound, "personal_card_not_found", "本地实体卡片不存在"))
			return
		}
		respondJSON(w, http.StatusOK, card, nil)
	})

	mux.HandleFunc("PUT /api/v1/knowledge/personal/cards/{id}", func(w http.ResponseWriter, r *http.Request) {
		var card PersonalCard
		if err := decodeStrictJSON(w, r, &card); err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		updated, err := s.UpdateCard(r.Context(), r.PathValue("id"), card)
		respondJSON(w, http.StatusOK, updated, err)
	})

	mux.HandleFunc("DELETE /api/v1/knowledge/personal/cards/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		deleted, err := s.DeleteCard(r.Context(), id)
		if err != nil {
			respondJSON(w, 0, nil, err)
			return
		}
		if !deleted {
			respondJSON(w, 0, nil, failure(http.StatusNotFound, "personal_card_not_found", "本地实体卡片不存在"))
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id}, nil)
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return validationError("请求体不能为空")
	}
	reader := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	data, err := io.ReadAll(reader)
	if err != nil {
		return validationError("请求体读取失败或超过大小限制")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return validationError("请求体必须为 JSON 对象")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return validationError("请求 JSON 字段格式无效")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return validationError("请求体包含多余 JSON 数据")
	}
	return nil
}

func respondJSON(w http.ResponseWriter, status int, payload any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		apiErr := &Error{Status: http.StatusInternalServerError, Code: "internal_error", Message: "领域知识服务操作失败"}
		var specific *Error
		if errors.As(err, &specific) {
			apiErr = specific
		}
		status = apiErr.Status
		payload = map[string]any{
			"error": map[string]any{
				"code":       apiErr.Code,
				"message":    apiErr.Message,
				"details":    apiErr.Details,
				"request_id": w.Header().Get("X-Request-ID"),
			},
		}
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
