package diagnostics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ldos/backend/internal/config"
	"ldos/backend/internal/proxypool"
	"ldos/backend/internal/proxysources"
)

func settingsForTest(t *testing.T) config.Settings {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"proxy":{"enabled":false,"auto_start":false},"dedup":{"enabled":false},"server":{"port":9876}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load(path, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func TestPublicViewsDoNotExposeSecrets(t *testing.T) {
	s := settingsForTest(t)
	s.Auth.AuthorizationProxy = "http://alice:AUTH_SECRET@127.0.0.1:9000/"
	s.Proxy.SubscriptionURLs = []string{"https://example.org/SUBSCRIPTION_SECRET"}
	s.Proxy.InlineNodes = []string{"ss://NODE_SECRET@host"}
	s.Proxy.ProbeURL = "https://bob:PROBE_SECRET@example.org/?key=QUERY_SECRET"
	for _, view := range []string{"legacy", "diagnostics"} {
		config := Config(s, view)
		gallery := config["gallery"].(map[string]any)
		if gallery["managed_auth_cache"] != true {
			t.Fatalf("%s omitted the managed auth cache", view)
		}
		for _, key := range []string{"repo_path", "python_executable"} {
			if _, exists := gallery[key]; exists {
				t.Fatalf("%s exposed obsolete gallery setting %q", view, key)
			}
		}
		encoded, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"AUTH_SECRET", "SUBSCRIPTION_SECRET", "NODE_SECRET", "PROBE_SECRET", "QUERY_SECRET"} {
			if strings.Contains(string(encoded), secret) {
				t.Fatalf("%s leaked %s", view, secret)
			}
		}
		if view == "diagnostics" && strings.Contains(string(encoded), s.RuntimeDir) {
			t.Fatal("diagnostic leaked local path")
		}
	}
	value := Scheduler(map[string]any{"running": true, "active": -2, "dispatch_loop": map[string]any{"state": "running", "operational": true, "last_error_category": "PASSWORD=secret"}}, nil)
	if value["tasks"].(map[string]any)["active"] != int64(0) {
		t.Fatal(value)
	}
	if Loop(map[string]any{"state": "unexpected_exit", "operational": true})["operational"] != false {
		t.Fatal("unexpected exit reported operational")
	}
}
func TestProjectProxyUsesEffectiveSources(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		static, managed, subscription bool
		want                          int
	}{
		{"managed_subscription", false, true, true, 1},
		{"managed_empty", true, true, false, 0},
		{"static_sources", true, false, false, 3},
		{"unconfigured", false, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := settingsForTest(t)
			s.Proxy.Enabled = true
			if tc.static {
				s.Proxy.SubscriptionURLs = []string{"https://static.example.test/sub", "https://static.example.test/sub", " "}
				s.Proxy.InlineNodes = []string{"http://127.0.0.1:18080"}
				s.Proxy.NodeFile = filepath.Join(s.RuntimeDir, "missing-nodes.txt")
			}
			if tc.managed {
				managed, err := proxysources.New(proxysources.Settings{}, s.RuntimeDir, s.ProjectDir)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := managed.ClearNodeFile(); err != nil {
					t.Fatal(err)
				}
				if tc.subscription {
					if _, err := managed.AddSubscription("https://managed.example.test/sub"); err != nil {
						t.Fatal(err)
					}
				}
			}
			sources, err := proxysources.New(s.Proxy.SourceSettings(), s.RuntimeDir, s.ProjectDir)
			if err != nil {
				t.Fatal(err)
			}
			pool := proxypool.New(s.Proxy.RuntimeSettings(s.RuntimeDir, s.ProjectDir), sources)
			running := pool.Status()
			running["running"] = true
			service := New(context.Background(), func() config.Settings { return s })
			defer service.Stop()
			for _, autoStart := range []bool{false, true} {
				s.Proxy.AutoStart = autoStart
				for _, live := range []map[string]any{nil, {"running": false}, pool.Status(), running} {
					wantStatus, wantSummary, wantRequired := "ok", "项目抓取代理池已配置", true
					if tc.want == 0 {
						wantStatus, wantSummary = "error", "项目抓取代理池已启用，但没有配置节点源"
						if !autoStart {
							wantStatus, wantRequired = "optional_missing", false
						}
					} else if autoStart && live != nil && live["running"] != true {
						wantStatus, wantSummary = "error", "项目抓取代理池自动启动后未运行"
					}
					result := service.Readiness(context.Background(), true, live, nil, nil, nil)
					got := result["components"].(Snapshot)["project_proxy"]
					if got["source_count"] != tc.want || got["status"] != wantStatus || got["summary"] != wantSummary || got["required"] != wantRequired {
						t.Fatalf("auto_start=%t live=%t running=%t: got %v", autoStart, live != nil, live["running"] == true, got)
					}
				}
			}
			wantStatus := "ok"
			if tc.want == 0 {
				wantStatus = "error"
			}
			got := service.Doctor(context.Background())["components"].(Snapshot)["project_proxy"]
			if got["source_count"] != tc.want || got["status"] != wantStatus {
				t.Fatalf("doctor: count=%v status=%v", got["source_count"], got["status"])
			}
		})
	}
}

func TestManualProjectProxyDoesNotMaskRequiredFailures(t *testing.T) {
	s := settingsForTest(t)
	s.Proxy.Enabled = true
	assertError := func(got Component) {
		t.Helper()
		if got["status"] != "error" || got["required"] != true {
			t.Fatalf("expected a required error: %v", got)
		}
	}
	s.DefaultSitePolicy["proxy_mode"] = "required"
	assertError(ProjectProxy(s, nil, nil))
	s.DefaultSitePolicy["proxy_mode"] = "prefer"
	assertError(ProjectProxy(s, map[string]any{"source_count": 0}, map[string]any{"state": "unexpected_exit"}))
	s.Proxy.TransportCoreBinary = filepath.Join(t.TempDir(), "missing-mihomo")
	assertError(Core(s))
	sources, err := proxysources.New(s.Proxy.SourceSettings(), s.RuntimeDir, s.ProjectDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sources.Path(), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	assertError(ProjectProxy(s, nil, nil))
}

func TestReadinessUsesLiveDependencies(t *testing.T) {
	s := settingsForTest(t)
	service := New(context.Background(), func() config.Settings { return s })
	defer service.Stop()
	tasks := map[string]any{"running": true, "dispatch_loop": map[string]any{"state": "running", "running": true, "operational": true}}
	crawls := map[string]any{"running": true}
	readiness := service.Readiness(context.Background(), true, nil, nil, tasks, crawls)
	if readiness["ready"] != true {
		t.Fatal(readiness)
	}
	for name, snapshot := range map[string]map[string]any{"readiness": readiness, "doctor": service.Doctor(context.Background())} {
		components := snapshot["components"].(Snapshot)
		if native := components["gallery_native"]; native["required"] != true || native["status"] != "ok" {
			t.Fatalf("%s: incorrect native collection status: %v", name, native)
		}
		for _, key := range []string{"gallery_python", "gallery_source"} {
			if _, exists := components[key]; exists {
				t.Fatalf("%s reported obsolete component %q", name, key)
			}
		}
	}
	s.Dedup.Enabled = true
	s.Dedup.PythonExecutable = filepath.Join(t.TempDir(), "missing-model-python")
	value := service.Readiness(context.Background(), true, nil, nil, tasks, crawls)
	if value["ready"] != false || value["components"].(Snapshot)["gallery_native"]["status"] != "ok" {
		t.Fatal("native gallery masked the required model dependency", value)
	}
	s.Dedup.Enabled = false
	if value := service.Readiness(context.Background(), false, nil, nil, tasks, crawls); value["ready"] != false {
		t.Fatal("database failure not reflected")
	}
	tasks["dispatch_loop"] = map[string]any{"state": "unexpected_exit", "operational": false}
	if value := service.Readiness(context.Background(), true, nil, nil, tasks, crawls); value["ready"] != false {
		t.Fatal("scheduler exit not reflected")
	}
}
func TestModelProbeCacheSingleFlightAndShutdown(t *testing.T) {
	s := settingsForTest(t)
	s.Dedup.Enabled = true
	service := New(context.Background(), func() config.Settings { return s })
	var calls atomic.Int64
	started, release := make(chan struct{}), make(chan struct{})
	service.probe = func(ctx context.Context, _ config.Settings) Snapshot {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return Snapshot{"dedup": component("ok", "ready", true)}
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if value := service.Models(context.Background(), false); value["dedup"]["status"] != "ok" {
				t.Error(value)
			}
		}()
	}
	<-started
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent cache calls: %d", calls.Load())
	}
	service.mu.Lock()
	service.at = time.Now().Add(-3 * time.Minute)
	service.mu.Unlock()
	if value := service.Models(context.Background(), false); value["dedup"]["stale"] != true {
		t.Fatal("stale cache blocked rather than refreshing")
	}
	service.Stop()
	if calls.Load() != 2 {
		t.Fatalf("refresh calls: %d", calls.Load())
	}
}
func TestProbeUsesControlledResults(t *testing.T) {
	s := settingsForTest(t)
	s.Dedup.Enabled = true
	s.Dedup.NoSSCD = true
	s.Dedup.NoDINO = true
	s.Dedup.PythonExecutable = filepath.Join(t.TempDir(), "python")
	s.Dedup.WorkerScript = filepath.Join(t.TempDir(), "worker.py")
	s.Dedup.CoreScript = filepath.Join(t.TempDir(), "core.py")
	for _, path := range []string{s.Dedup.WorkerScript, s.Dedup.CoreScript} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(s.Dedup.PythonExecutable, []byte("#!/bin/sh\nprintf '%s\\n' '{\"torch_version\":\"2+cpu\",\"actual_device\":\"cpu\",\"cuda_available\":false,\"opencv_variants\":[\"opencv-python-headless\"],\"forbidden_cpu_package_count\":0}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if value := probeModels(context.Background(), s); !ready(value) {
		t.Fatal(value)
	}
	s.Dedup.NoSSCD, s.Dedup.NoDINO = false, false
	s.Dedup.ModelDir = t.TempDir()
	if value := probeModels(context.Background(), s); !ready(value) || value["sscd_model"]["status"] != "optional_missing" || value["dino_model"]["status"] != "optional_missing" {
		t.Fatalf("missing optional weights blocked exact matching: %v", value)
	}
	if err := os.WriteFile(s.Dedup.PythonExecutable, []byte("#!/bin/sh\necho 'PRIVATE_PATH SECRET_PASSWORD' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	value := probeModels(context.Background(), s)
	encoded, _ := json.Marshal(value)
	if ready(value) || strings.Contains(string(encoded), "SECRET_PASSWORD") || strings.Contains(string(encoded), "PRIVATE_PATH") {
		t.Fatal(string(encoded))
	}
}

func TestSettingsDirDiagnosticsAndProxySources(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"runtime_dir":"runtime","settings_dir":"settings","proxy":{"enabled":true,"auto_start":false},"dedup":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load(cfgPath, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.RuntimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	managed, err := proxysources.New(s.Proxy.SourceSettings(), s.EffectiveSettingsDir(), s.ProjectDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := managed.AddSubscription("https://managed.example.test/sub"); err != nil {
		t.Fatal(err)
	}
	if got := ProjectProxy(s, nil, nil); got["status"] != "ok" || got["source_count"] != 1 {
		t.Fatalf("ProjectProxy did not read from settings_dir: %v", got)
	}
	diagCfg, err := json.Marshal(Config(s, "diagnostics"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diagCfg), s.SettingsDir) {
		t.Fatal("diagnostics config leaked settings_dir")
	}
	service := New(context.Background(), func() config.Settings { return s })
	defer service.Stop()
	doctor := service.Doctor(context.Background())["components"].(Snapshot)
	if got, ok := doctor["settings_permissions"]; !ok || got["status"] != "ok" {
		t.Fatalf("expected settings_permissions=ok when settings_dir differs from runtime_dir: %v", got)
	}
	if got := doctor["project_proxy"]; got["status"] != "ok" || got["source_count"] != 1 {
		t.Fatalf("doctor project_proxy did not read settings_dir: %v", got)
	}
}
