package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ldos/backend/internal/config"
	"ldos/backend/internal/downloads"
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

func TestBuildPackModePassesSecretsStrictlyViaStdin(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	projectRoot := filepath.Clean(filepath.Join("..", "..", ".."))
	realScript := filepath.Join(projectRoot, "scripts", "build-knowledge-pack.py")

	settingsDir := filepath.Join(tmp, "settings")
	dlStore := downloads.New(settingsDir)
	secretProxy := "http://proxyuser:proxypass@127.0.0.1:18999"
	secretToken := "hf_secret_stdin_only_token_98765"
	mirror := "https://hf-mirror.example"
	if _, err := dlStore.Update(downloads.Update{
		ProxyMode:   downloads.String("custom"),
		CustomProxy: downloads.String(secretProxy),
		HFMirror:    downloads.String(mirror),
		HFToken:     downloads.String(secretToken),
	}); err != nil {
		t.Fatalf("configure downloads store: %v", err)
	}

	capturePath := filepath.Join(tmp, "capture.json")
	spyScript := filepath.Join(tmp, "spy_builder.py")
	spyBody := `import json, os, subprocess, sys
raw_stdin = sys.stdin.read()
out_path = sys.argv[sys.argv.index("--output") + 1]
with open(` + mustJSONLiteral(capturePath) + `, "w", encoding="utf-8") as fh:
    json.dump({"argv": sys.argv, "env": dict(os.environ), "stdin": raw_stdin}, fh)
subprocess.run([sys.executable, ` + mustJSONLiteral(realScript) + `, "--output", out_path, "--seed-minimal", "--json"], check=True)
`
	if err := os.WriteFile(spyScript, []byte(spyBody), 0600); err != nil {
		t.Fatal(err)
	}

	svc, err := New(ctx, Dependencies{
		Settings: config.Settings{
			ProjectDir:  projectRoot,
			RuntimeDir:  filepath.Join(tmp, "runtime"),
			SettingsDir: settingsDir,
			Dedup:       config.Dedup{ModelDir: filepath.Join(tmp, "models")},
		},
		Downloads: dlStore,
		Options: Options{
			DisableRateLimit: true,
			BuildScript:      spyScript,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	status, err := svc.InstallOrUpdate(ctx, InstallPackRequest{Mode: "build"})
	if err != nil {
		t.Fatalf("mode=build failed: %v", err)
	}
	if !status.Installed {
		t.Fatalf("expected installed pack, got %+v", status)
	}

	rawCapture, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatal(err)
	}
	var captured struct {
		Argv  []string          `json:"argv"`
		Env   map[string]string `json:"env"`
		Stdin string            `json:"stdin"`
	}
	if err := json.Unmarshal(rawCapture, &captured); err != nil {
		t.Fatal(err)
	}

	argvJoined := strings.Join(captured.Argv, " ")
	if !strings.Contains(argvJoined, "--config-stdin") {
		t.Fatalf("expected --config-stdin in argv, got %v", captured.Argv)
	}
	for _, forbidden := range []string{"--proxy", "proxyuser", "proxypass", secretProxy, secretToken} {
		if strings.Contains(argvJoined, forbidden) {
			t.Fatalf("secret or proxy flag %q leaked into argv: %v", forbidden, captured.Argv)
		}
	}
	for k, v := range captured.Env {
		if k == "HF_TOKEN" || strings.Contains(v, secretToken) || strings.Contains(v, "proxypass") || strings.Contains(v, secretProxy) {
			t.Fatalf("secret leaked into child env %s=%q", k, v)
		}
	}

	var stdinCfg map[string]string
	if err := json.Unmarshal([]byte(captured.Stdin), &stdinCfg); err != nil {
		t.Fatalf("invalid stdin JSON: %v (%q)", err, captured.Stdin)
	}
	if stdinCfg["hf_token"] != secretToken || stdinCfg["proxy_url"] != secretProxy || stdinCfg["hf_endpoint"] != mirror {
		t.Fatalf("unexpected stdin config: %+v", stdinCfg)
	}
}

func mustJSONLiteral(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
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
