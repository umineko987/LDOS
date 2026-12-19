package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/config"
	"ldos/backend/internal/downloads"
	"ldos/backend/internal/httpapi"
	"ldos/backend/internal/knowledge"
	"ldos/backend/internal/policy"
	"ldos/backend/internal/store"
)

func TestKnowledgeMountedBehindHTTPAPIGuard(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := store.Open(filepath.Join(tmp, "backend.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	settings := config.Settings{
		RuntimeDir:  filepath.Join(tmp, "runtime"),
		SettingsDir: filepath.Join(tmp, "settings"),
		Dedup:       config.Dedup{ModelDir: filepath.Join(tmp, "models")},
		Server:      config.Server{Host: "127.0.0.1", Port: 8787},
	}
	bus := activity.NewBus(16)
	defer bus.Close()
	jobs := activity.NewRegistry(bus)
	dl := downloads.New(settings.EffectiveSettingsDir())
	ks, err := knowledge.New(ctx, knowledge.Dependencies{
		Settings:  settings,
		Downloads: dl,
		Jobs:      jobs,
		Options:   knowledge.Options{DisableRateLimit: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ks.Close()

	handler := httpapi.New(
		settings,
		db,
		http.NotFoundHandler(),
		bus,
		dl,
		policy.New(map[string]any{}, db),
		httpapi.WithKnowledge(ks),
	)

	// Guard blocks untrusted cross-origin requests on /api/v1/knowledge/status.
	blocked := httptest.NewRequest("GET", "http://127.0.0.1:8787/api/v1/knowledge/status", nil)
	blocked.Header.Set("Origin", "https://evil.example")
	wBlocked := httptest.NewRecorder()
	handler.ServeHTTP(wBlocked, blocked)
	if wBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected Guard 403 for untrusted origin, got %d", wBlocked.Code)
	}

	// Local request succeeds with graceful uninstalled status.
	okReq := httptest.NewRequest("GET", "http://127.0.0.1:8787/api/v1/knowledge/status", nil)
	wOK := httptest.NewRecorder()
	handler.ServeHTTP(wOK, okReq)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/v1/knowledge/status, got %d: %s", wOK.Code, wOK.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(wOK.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["installed"] != false {
		t.Fatalf("expected installed=false, got %+v", payload)
	}
	if payload["pack_path"] != filepath.Join(tmp, "models", "knowledge", "knowledge.sqlite3") {
		t.Fatalf("unexpected pack_path: %v", payload["pack_path"])
	}
	if payload["personal_path"] != filepath.Join(tmp, "settings", "personal_knowledge.sqlite3") {
		t.Fatalf("unexpected personal_path: %v", payload["personal_path"])
	}
}
