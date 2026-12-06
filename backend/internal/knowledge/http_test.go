package knowledge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func doJSON(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestHTTPAPIAllRoutes(t *testing.T) {
	packPath, packSHA := buildMinimalSeedPack(t, "http-1.0.0")

	danServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/tags.json":
			_, _ = w.Write([]byte(`[{"name":"fresh_char_2026","category":4,"post_count":88}]`))
		case "/wiki_pages.json":
			_, _ = w.Write([]byte(`[{"title":"fresh_char_2026","other_names":["新鲜角色"],"body":"Wiki summary"}]`))
		case "/related_tag.json":
			_, _ = w.Write([]byte(`{"related_tags":[{"tag":{"name":"blue_hair","category":0}},{"tag":{"name":"1girl","category":0}}]}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer danServer.Close()

	svc, _, _, _ := newTestService(t, Options{
		DanbooruHTTPClient: danServer.Client(),
		DanbooruBaseURL:    danServer.URL,
	})
	mux := http.NewServeMux()
	svc.Register(mux)

	// 1. GET /api/v1/knowledge/status (uninstalled)
	rec := doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store")
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.Installed {
		t.Fatalf("expected installed=false, got %+v err=%v", st, err)
	}

	// 2. POST /api/v1/knowledge/pack/install (validation error on unknown field)
	rec = doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/pack/install", map[string]any{"unknown_field": 1})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on unknown field, got %d: %s", rec.Code, rec.Body.String())
	}
	var errEnv map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errEnv); err != nil || errEnv["error"]["code"] != "validation_error" {
		t.Fatalf("unexpected LDOS error envelope: %s", rec.Body.String())
	}

	// 3. POST /api/v1/knowledge/pack/install (local import)
	rec = doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/pack/install", InstallPackRequest{
		LocalPath:      packPath,
		ExpectedSHA256: packSHA,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("pack install HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || !st.Installed || st.Meta.PackVersion != "http-1.0.0" {
		t.Fatalf("unexpected installed status: %+v err=%v", st, err)
	}

	// 4. GET /api/v1/knowledge/entities/search
	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/entities/search?q=%E8%8A%99%E8%8E%89%E8%8E%B2&kind=character&limit=10", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var searchRes EntitySearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &searchRes); err != nil || !searchRes.Installed || len(searchRes.Items) == 0 || searchRes.Items[0].CanonicalTag != "frieren" {
		t.Fatalf("unexpected search response: %+v err=%v", searchRes, err)
	}
	// Invalid limit returns 422
	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/entities/search?limit=999", nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on limit=999, got %d", rec.Code)
	}

	// 5. GET /api/v1/knowledge/entities/{kind}/{tag}
	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/entities/character/hoshino_(blue_archive)", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get entity HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var ent EntityProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &ent); err != nil || !ent.Found || ent.Copyright != "blue_archive" {
		t.Fatalf("unexpected entity: %+v err=%v", ent, err)
	}

	// 6. POST /api/v1/knowledge/entities/{kind}/{tag}/refresh
	rec = doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/entities/character/fresh_char_2026/refresh", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var refreshed EntityProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &refreshed); err != nil || !refreshed.Found || refreshed.BasePriorTier != TierModerate {
		t.Fatalf("unexpected refreshed entity: %+v err=%v", refreshed, err)
	}

	// 7. Personal Overrides CRUD
	rec = doJSON(t, mux, http.MethodPut, "/api/v1/knowledge/personal/overrides", map[string]any{
		"scope":             "global",
		"tag":               "hair_ribbon",
		"lora_slot":         SlotIdentityPermanent,
		"image_action_hint": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put override HTTP %d: %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/personal/overrides?scope=global", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list overrides HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var ovList struct {
		Items []PersonalOverride `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ovList); err != nil || len(ovList.Items) != 1 || ovList.Items[0].Tag != "hair_ribbon" {
		t.Fatalf("unexpected override list: %+v err=%v", ovList, err)
	}

	// 8. POST /api/v1/knowledge/tags/resolve reflects merged personal override
	rec = doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/tags/resolve", ResolveTagsRequest{
		Tags: []string{"hair_ribbon", "1girl", "chibi"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve tags HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var resolved ResolveTagsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resolved); err != nil {
		t.Fatalf("unmarshal resolve: %v", err)
	}
	if !resolved.ByTag["hair_ribbon"].OverrideApplied || resolved.ByTag["hair_ribbon"].LoraSlot != SlotIdentityPermanent {
		t.Fatalf("expected personal override merged on hair_ribbon: %+v", resolved.ByTag["hair_ribbon"])
	}

	// Delete override
	rec = doJSON(t, mux, http.MethodDelete, "/api/v1/knowledge/personal/overrides?scope=global&tag=hair_ribbon", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete override HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// Bulk clear overrides via ?all=true
	for _, ov := range []map[string]any{
		{"scope": "global", "tag": "glasses", "lora_slot": SlotIdentityPermanent},
		{"scope": "entity:frieren", "tag": "choker", "lora_slot": SlotIdentityMutable},
	} {
		rec = doJSON(t, mux, http.MethodPut, "/api/v1/knowledge/personal/overrides", ov)
		if rec.Code != http.StatusOK {
			t.Fatalf("seed override HTTP %d: %s", rec.Code, rec.Body.String())
		}
	}
	rec = doJSON(t, mux, http.MethodDelete, "/api/v1/knowledge/personal/overrides?all=true", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear all overrides HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var clearRes struct {
		Deleted      bool  `json:"deleted"`
		DeletedCount int64 `json:"deleted_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clearRes); err != nil || !clearRes.Deleted || clearRes.DeletedCount != 2 {
		t.Fatalf("unexpected clear-all overrides response: %s (err=%v)", rec.Body.String(), err)
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/personal/overrides", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list overrides after clear HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ovList); err != nil || len(ovList.Items) != 0 {
		t.Fatalf("expected 0 overrides after clear-all, got %+v", ovList)
	}

	// 9. Personal Cards CRUD (including concept kind and artist->style normalization)
	rec = doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/personal/cards", map[string]any{
		"kind":          "concept",
		"name":          "公主抱动作",
		"canonical_tag": "princess_carry",
		"notes":         "Concept LoRA card",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create concept card HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var conceptCard PersonalCard
	if err := json.Unmarshal(rec.Body.Bytes(), &conceptCard); err != nil || conceptCard.Kind != "concept" {
		t.Fatalf("unexpected concept card: %+v err=%v", conceptCard, err)
	}
	rec = doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/personal/cards", map[string]any{
		"kind":          "artist",
		"name":          "兼容画师卡片",
		"canonical_tag": "compat_artist",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create artist-normalized card HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var compatCard PersonalCard
	if err := json.Unmarshal(rec.Body.Bytes(), &compatCard); err != nil || compatCard.Kind != "style" {
		t.Fatalf("expected artist kind normalized to style, got %+v err=%v", compatCard, err)
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/personal/cards?kind=concept", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list concept cards HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var conceptList struct {
		Items []PersonalCard `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conceptList); err != nil || len(conceptList.Items) != 1 || conceptList.Items[0].ID != conceptCard.ID {
		t.Fatalf("unexpected concept card list: %+v err=%v", conceptList, err)
	}
	rec = doJSON(t, mux, http.MethodPost, "/api/v1/knowledge/personal/cards", map[string]any{
		"kind":                   "style",
		"name":                   "我的赛璐璐画风",
		"canonical_tag":          "my_cel_style",
		"is_oc":                  false,
		"style_medium_tags":      []string{"cel_shading", "thin_lineart"},
		"kaloscope_centroid_b64": base64.StdEncoding.EncodeToString([]byte("vector-bytes")),
		"notes":                  "Test personal style card",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create card HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var created PersonalCard
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("unexpected created card: %+v err=%v", created, err)
	}

	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/personal/cards/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get card HTTP %d: %s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, mux, http.MethodPut, "/api/v1/knowledge/personal/cards/"+created.ID, map[string]any{
		"kind":              "style",
		"name":              "我的赛璐璐画风 v2",
		"canonical_tag":     "my_cel_style",
		"style_medium_tags": []string{"cel_shading", "vibrant_colors"},
		"notes":             "Updated",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update card HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var updated PersonalCard
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil || updated.Name != "我的赛璐璐画风 v2" {
		t.Fatalf("unexpected updated card: %+v err=%v", updated, err)
	}

	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/personal/cards?kind=style", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list cards HTTP %d: %s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, mux, http.MethodDelete, "/api/v1/knowledge/personal/cards/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete card HTTP %d: %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodGet, "/api/v1/knowledge/personal/cards/"+created.ID, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after card delete, got %d", rec.Code)
	}

	// 10. DELETE /api/v1/knowledge/pack
	rec = doJSON(t, mux, http.MethodDelete, "/api/v1/knowledge/pack", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete pack HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.Installed {
		t.Fatalf("expected installed=false after DELETE pack, got %+v err=%v", st, err)
	}
}
