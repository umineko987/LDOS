package knowledge

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"ldos/backend/internal/config"
)

func TestInstallPackModesAndDanbooruHook(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	projectRoot := filepath.Clean(filepath.Join("..", "..", ".."))
	scriptPath := filepath.Join(projectRoot, "scripts", "build-knowledge-pack.py")
	if _, err := os.Stat(scriptPath); err != nil {
		t.Fatalf("missing build-knowledge-pack.py at %s: %v", scriptPath, err)
	}

	hookCalls := 0
	svc, err := New(ctx, Dependencies{
		Settings: config.Settings{
			ProjectDir:  projectRoot,
			RuntimeDir:  filepath.Join(tmp, "runtime"),
			SettingsDir: filepath.Join(tmp, "settings"),
			Dedup:       config.Dedup{ModelDir: filepath.Join(tmp, "models")},
		},
		Options: Options{
			DisableRateLimit: true,
			DanbooruGETJSON: func(_ context.Context, endpoint string, params url.Values) (any, error) {
				hookCalls++
				switch {
				case filepath.Base(endpoint) == "tags.json":
					return []any{map[string]any{"name": params.Get("search[name]"), "post_count": 320}}, nil
				case filepath.Base(endpoint) == "wiki_pages.json":
					return []any{map[string]any{"title": params.Get("search[title]"), "other_names": []any{"测试角色"}, "body": "Test wiki"}}, nil
				case filepath.Base(endpoint) == "related_tag.json":
					return map[string]any{
						"related_tags": []any{
							map[string]any{"tag": map[string]any{"name": "blue_hair", "category": 0}, "cosine_similarity": 0.9},
							map[string]any{"tag": map[string]any{"name": "school_uniform", "category": 0}, "cosine_similarity": 0.8},
							map[string]any{"tag": map[string]any{"name": "1girl", "category": 0}, "cosine_similarity": 0.95},
						},
					}, nil
				default:
					return []any{}, nil
				}
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Invalid mode must fail with 422.
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "invalid_mode"}); err == nil {
		t.Fatal("expected invalid mode error")
	}
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "seed_minimal", URL: "https://example.com/a.sqlite3"}); err == nil {
		t.Fatal("expected conflicting seed_minimal + url error")
	}

	// mode=seed_minimal builds and hot-reloads the baseline pack cleanly.
	status, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "seed_minimal"})
	if err != nil {
		t.Fatalf("seed_minimal install failed: %v", err)
	}
	if !status.Installed || status.Counts.Tags < 300 || status.Counts.Characters < 10 {
		t.Fatalf("unexpected seed_minimal status: %+v", status)
	}

	// Copy the built pack and verify mode=local_file and mode=remote both succeed.
	packCopy := filepath.Join(tmp, "copy.sqlite3")
	raw, err := os.ReadFile(status.PackPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(packCopy, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "local_file", LocalPath: packCopy}); err != nil {
		t.Fatalf("mode=local_file failed: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "remote", URL: srv.URL + "/knowledge.sqlite3"}); err != nil {
		t.Fatalf("mode=remote failed: %v", err)
	}

	// Verify DanbooruGETJSON hook powers Tier 2 RefreshEntity.
	profile, err := svc.RefreshEntity(ctx, "character", "brand_new_2026_char")
	if err != nil {
		t.Fatalf("RefreshEntity via hook failed: %v", err)
	}
	if !profile.Found || profile.DanbooruCount != 320 || hookCalls < 3 {
		t.Fatalf("unexpected refreshed profile: %+v (calls=%d)", profile, hookCalls)
	}
}

func gzipBytes(t *testing.T, raw []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	out := buf.Bytes()
	sum := sha256.Sum256(out)
	return out, hex.EncodeToString(sum[:])
}

func TestRetiredBuildModesOfficialModeAndGzipPacks(t *testing.T) {
	ctx := context.Background()
	packPath, _ := buildMinimalSeedPack(t, "official-2026.05")
	rawSQLite, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatal(err)
	}
	gzBytes, gzSHA := gzipBytes(t, rawSQLite)

	gzLocalPath := filepath.Join(t.TempDir(), "knowledge.sqlite3.gz")
	if err := os.WriteFile(gzLocalPath, gzBytes, 0600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/knowledge.sqlite3.gz":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(gzBytes)
		case "/corrupt.sqlite3.gz":
			// Valid gzip magic header followed by truncated/corrupt payload.
			_, _ = w.Write([]byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Unconfigured official pack reports official_pack_configured=false and rejects mode=official with 422.
	t.Setenv("LDOS_KNOWLEDGE_PACK_URL", "")
	t.Setenv("LDOS_KNOWLEDGE_PACK_SHA256", "")
	t.Setenv("LDOS_KNOWLEDGE_PACK_VERSION", "")

	svc, _, _, _ := newTestService(t, Options{})
	st := svc.Status(ctx)
	if st.OfficialPackConfigured || st.OfficialPackVersion != "" {
		t.Fatalf("expected unconfigured official pack status, got %+v", st)
	}
	for _, mode := range []string{"build", "fetch_hf", "official"} {
		_, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: mode})
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnprocessableEntity {
			t.Fatalf("mode=%s expected 422 validation error, got %v", mode, err)
		}
	}

	// 2. Local .sqlite3.gz import verifies SHA256 on raw gzip bytes and decompresses before SQLite validation.
	st, err = svc.InstallOrUpdate(ctx, InstallPackRequest{
		Mode:           "local_file",
		LocalPath:      gzLocalPath,
		ExpectedSHA256: gzSHA,
	})
	if err != nil {
		t.Fatalf("local_file .sqlite3.gz install failed: %v", err)
	}
	if !st.Installed || st.Meta == nil || st.Meta.PackVersion != "official-2026.05" {
		t.Fatalf("unexpected status after local .sqlite3.gz install: %+v", st)
	}

	// 3. Corrupt gzip stream is rejected cleanly with 422.
	_, err = svc.InstallOrUpdate(ctx, InstallPackRequest{
		Mode: "remote",
		URL:  srv.URL + "/corrupt.sqlite3.gz",
	})
	var corruptErr *Error
	if !errors.As(err, &corruptErr) || corruptErr.Status != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for corrupt gzip pack, got %v", err)
	}

	// 4. Configured official pack via env vars exposes Status fields and installs .sqlite3.gz with SHA verification.
	t.Setenv("LDOS_KNOWLEDGE_PACK_URL", srv.URL+"/knowledge.sqlite3.gz")
	t.Setenv("LDOS_KNOWLEDGE_PACK_SHA256", gzSHA)
	t.Setenv("LDOS_KNOWLEDGE_PACK_VERSION", "2026.05")

	st = svc.Status(ctx)
	if !st.OfficialPackConfigured || st.OfficialPackVersion != "2026.05" {
		t.Fatalf("expected official pack configured with version 2026.05, got %+v", st)
	}
	st, err = svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "official"})
	if err != nil {
		t.Fatalf("mode=official install failed: %v", err)
	}
	if !st.Installed || st.Meta == nil || st.Meta.PackVersion != "official-2026.05" {
		t.Fatalf("unexpected status after mode=official install: %+v", st)
	}

	// 5. Wrong official SHA-256 fails checksum verification before decompression.
	t.Setenv("LDOS_KNOWLEDGE_PACK_SHA256", "0000000000000000000000000000000000000000000000000000000000000000")
	if _, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "official"}); err == nil {
		t.Fatal("expected checksum mismatch error for bad official pack SHA-256")
	}
}

func TestResolveDefaultBuildScriptDevSandboxLayout(t *testing.T) {
	repoRoot := t.TempDir()
	scriptPath := filepath.Join(repoRoot, "scripts", "build-knowledge-pack.py")
	if err := os.MkdirAll(filepath.Dir(scriptPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte("#!/usr/bin/env python3\n"), 0755); err != nil {
		t.Fatal(err)
	}
	sandboxDir := filepath.Join(repoRoot, "gallery-dl-backend", ".dev-sandbox")
	if err := os.MkdirAll(sandboxDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Case 1: WorkspaceDir is repo root, ProjectDir is .dev-sandbox
	got := resolveDefaultBuildScript(config.Settings{
		ProjectDir:   sandboxDir,
		WorkspaceDir: repoRoot,
	})
	if got != scriptPath {
		t.Fatalf("WorkspaceDir priority failed: got %q, want %q", got, scriptPath)
	}

	// Case 2: WorkspaceDir defaulted to gallery-dl-backend (parent of .dev-sandbox),
	// script lives one level higher at repoRoot/scripts/build-knowledge-pack.py.
	got = resolveDefaultBuildScript(config.Settings{
		ProjectDir:   sandboxDir,
		WorkspaceDir: filepath.Join(repoRoot, "gallery-dl-backend"),
	})
	if got != scriptPath {
		t.Fatalf("dev-sandbox grandparent fallback failed: got %q, want %q", got, scriptPath)
	}
}
