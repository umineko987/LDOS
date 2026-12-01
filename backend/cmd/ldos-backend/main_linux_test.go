package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ldos/backend/internal/config"
	"ldos/backend/internal/downloads"
)

func TestConfigurationRequired(t *testing.T) {
	if err := run(nil); err == nil || !strings.Contains(err.Error(), "--config") {
		t.Fatal(err)
	}
}

func TestPixivCallbackHelperShortCircuitsServer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pixiv-callback")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	callbackFile := filepath.Join(dir, "callback")
	t.Setenv("LDOS_PIXIV_CALLBACK_FILE", callbackFile)
	want := "pixiv://account/login?code=test-code&state=test-state"
	if err := run([]string{want}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(callbackFile)
	if err != nil || strings.TrimSpace(string(got)) != want {
		t.Fatalf("got %q, err %v", string(got), err)
	}
}

func TestBackendProcessHelper(t *testing.T) {
	if os.Getenv("LDOS_GO_TEST_HELPER") != "1" {
		return
	}
	if address := os.Getenv("LDOS_TEST_DNS"); address != "" {
		useNativeTaskDNS(address)
	}
	args := os.Args
	for i, arg := range args {
		if arg == "--" {
			if err := run(args[i+1:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			os.Exit(0)
		}
	}
	os.Exit(2)
}

func TestNativeServerWithoutPythonAndParentShutdown(t *testing.T) {
	dir := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	configuration := map[string]any{"runtime_dir": filepath.Join(dir, "runtime"), "database_path": filepath.Join(dir, "runtime", "backend.sqlite3"), "server": map[string]any{"host": "127.0.0.1", "port": port, "cors_origins": []string{"mygo://localhost"}}}
	configuration["gallery"] = map[string]any{"migrate_default_auth": false}
	data, _ := json.Marshal(configuration)
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestBackendProcessHelper$", "--", "--config", path)
	// No Python or other external executables are available to this child.
	cmd.Env = []string{"PATH=" + filepath.Join(dir, "empty-path"), "LDOS_GO_TEST_HELPER=1", "GDL_BACKEND_PARENT_PIPE=1"}
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	exited := false
	t.Cleanup(func() {
		input.Close()
		if !exited {
			cmd.Process.Kill()
			<-done
		}
	})
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(10 * time.Second)
	for {
		response, err := client.Get(base + "/healthz")
		if err == nil {
			response.Body.Close()
			if response.StatusCode == 200 {
				break
			}
		}
		select {
		case err := <-done:
			exited = true
			t.Fatalf("backend exited: %v %s", err, output.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("native backend did not become healthy")
		}
		time.Sleep(20 * time.Millisecond)
	}
	request := func(method, route, body string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(method, base+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "mygo://localhost")
		req.Header.Set("X-Request-ID", "integration-request")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var value map[string]any
		if err = json.NewDecoder(resp.Body).Decode(&value); err != nil {
			t.Fatal(err)
		}
		if resp.Header.Get("Access-Control-Allow-Origin") != "mygo://localhost" || resp.Header.Get("X-Request-ID") != "integration-request" {
			t.Fatal(resp.Header)
		}
		return resp.StatusCode, value
	}
	if status, body := request("GET", "/api/v1/auth?view=vault", ""); status != 200 || body["response_profile"] != "vault" || len(body["items"].([]any)) != 5 {
		t.Fatal(status, body)
	}
	if status, body := request("GET", "/api/v1/auth/pixiv?view=vault", ""); status != 200 || body["authorized"] != false || body["state"] != "required" {
		t.Fatal(status, body)
	}
	if status, body := request("PUT", "/api/v1/auth/proxy?view=vault", `{"proxy_url":"http://user:private-auth-password@127.0.0.1:7890"}`); status != 200 || body["proxy_url"] != "http://***@127.0.0.1:7890" {
		t.Fatal(status, body)
	}
	if status, body := request("DELETE", "/api/v1/auth/proxy?view=vault", ""); status != 200 || body["source"] != "none" {
		t.Fatal(status, body)
	}
	if status, body := request("PUT", "/api/v1/sites/policies/danbooru?view=policy", `{"max_concurrency":3,"retry_limit":1,"backoff_base_seconds":2,"proxy_mode":"direct"}`); status != 200 || body["has_override"] != true {
		t.Fatal(status, body)
	}
	if status, body := request("GET", "/api/v1/sites/policies/danbooru", ""); status != 200 || body["policy"].(map[string]any)["max_concurrency"] != float64(3) {
		t.Fatal(status, body)
	}
	if status, body := request("PUT", "/api/v1/settings/downloads", `{"hf_token":"test-token","hf_mirror":"https://mirror.example"}`); status != 200 || body["token_set"] != true {
		t.Fatal(status, body)
	}
	if status, body := request("GET", "/api/v1/settings/downloads", ""); status != 200 || body["token_set"] != true || body["hf_token"] != nil {
		t.Fatal(status, body)
	}
	if status, body := request("GET", "/api/v1/tasks", ""); status != 200 || len(body["items"].([]any)) != 0 {
		t.Fatal(status, body)
	}
	if status, body := request("GET", "/api/v1/jobs", ""); status != 200 || body["last_event_id"] == "" {
		t.Fatal(status, body)
	}
	// Missing model dependencies are reported by live diagnostics without
	// preventing the native process from serving requests.
	if status, body := request("GET", "/readyz", ""); status != 503 || body["ready"] != false || body["reason"] != nil {
		t.Fatal(status, body)
	} else {
		components := body["components"].(map[string]any)
		for _, name := range []string{"process", "database", "scheduler", "ordered_crawls"} {
			if components[name].(map[string]any)["status"] != "ok" {
				t.Fatal(name, components[name])
			}
		}
	}
	client.Timeout = 15 * time.Second // SSE stays open across the 10s server shutdown budget.
	stream, err := client.Get(base + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	reader := bufio.NewReader(stream.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "event: hello\n" {
		t.Fatal(line, err)
	}
	// net/http allows accepted connections with no request headers up to the
	// configured ReadHeaderTimeout; the test must honor the shutdown budget.
	idle, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	if err = input.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		exited = true
		if err != nil {
			t.Fatal(err, output.String())
		}
	case <-time.After(13 * time.Second): // 10s HTTP shutdown budget plus race-runtime exit overhead.
		t.Fatal("parent pipe close did not stop Go backend")
	}
	_, err = io.ReadAll(reader)
	if err != nil {
		t.Fatal("SSE did not close cleanly:", err)
	}
}

func TestSettingsDirSurvivesRuntimeReset(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"runtime_dir":"runtime","settings_dir":"settings","proxy":{"enabled":true,"auto_start":false,"transport_core_enabled":false},"dedup":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Load(cfgPath, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := newProxyRuntime(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.stop()
	downloadStore := downloads.NewWithPool(settings.EffectiveSettingsDir(), downloadPool{pool: proxy.pool})
	if _, err := downloadStore.Update(downloads.Update{HFMirror: downloads.String("https://mirror.example"), HFToken: downloads.String("hf_test_secret")}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy/sources/subscriptions?view=desktop", strings.NewReader(`{"url":"https://sub.example.test/nodes"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	proxy.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("add subscription failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, filename := range []string{"download-settings.json", "hf-token", filepath.Join("proxy", "managed-sources.json")} {
		if _, err := os.Stat(filepath.Join(settings.SettingsDir, filename)); err != nil {
			t.Fatalf("expected %s in settings_dir: %v", filename, err)
		}
		if _, err := os.Stat(filepath.Join(settings.RuntimeDir, filename)); !os.IsNotExist(err) {
			t.Fatalf("did not expect %s in runtime_dir: %v", filename, err)
		}
	}
	// Reset runtime_dir completely and verify persistent settings survive intact.
	if err := os.RemoveAll(settings.RuntimeDir); err != nil {
		t.Fatal(err)
	}
	reloadedProxy, err := newProxyRuntime(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer reloadedProxy.stop()
	reloadedDownloads := downloads.NewWithPool(settings.EffectiveSettingsDir(), downloadPool{pool: reloadedProxy.pool})
	view, err := reloadedDownloads.View()
	if err != nil {
		t.Fatal(err)
	}
	if view.HFMirror == nil || *view.HFMirror != "https://mirror.example" || !view.TokenSet {
		t.Fatalf("download settings lost after runtime reset: %+v", view)
	}
	statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/proxy/sources?view=desktop", nil)
	statusRec := httptest.NewRecorder()
	reloadedProxy.handler.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK || !strings.Contains(statusRec.Body.String(), "sub.example.test") {
		t.Fatalf("managed proxy sources lost after runtime reset: %d %s", statusRec.Code, statusRec.Body.String())
	}
}
