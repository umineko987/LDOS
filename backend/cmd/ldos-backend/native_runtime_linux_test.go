package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ldos/backend/internal/store"
)

func TestNativeBackendReadyWithoutLegacyDependencies(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "runtime")
	cache := filepath.Join(runtimeDir, "credentials", "managed", "cache.sqlite3")
	if err := os.MkdirAll(filepath.Dir(cache), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	configuration := map[string]any{
		"runtime_dir": runtimeDir, "server": map[string]any{"port": port},
		"proxy": map[string]any{"enabled": false}, "dedup": map[string]any{"enabled": false},
		"scheduler": map[string]any{"poll_interval_seconds": .1},
		"gallery": map[string]any{
			"cache_file": cache, "migrate_default_auth": false,
		},
		"default_site_policy": map[string]any{"proxy_mode": "direct"},
	}
	data, err := json.Marshal(configuration)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	const legacyURL = "https://x.com/example/status/42"
	const legacyRange = "--range=1-3"
	// A task persisted before the new admission check must still follow the old execution path.
	db, err := store.Open(filepath.Join(runtimeDir, "backend.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	legacy, _, err := db.CreateTask(t.Context(), map[string]any{
		"url": legacyURL, "site": "twitter", "proxy_mode": "direct", "max_attempts": 1,
		"output_dir": filepath.Join(runtimeDir, "downloads", "legacy"), "extra_args": []string{legacyRange},
	}, "legacy")
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("seed legacy task: %v, %v", err, closeErr)
	}
	id := legacy["id"].(string)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func(args ...string) *exec.Cmd {
		cmd := exec.Command(self, append([]string{"-test.run=^TestBackendProcessHelper$", "--", "--config", path}, args...)...)
		cmd.Env = []string{"LDOS_GO_TEST_HELPER=1", "GDL_BACKEND_PARENT_PIPE=1", "PATH=" + filepath.Join(root, "empty-path")}
		return cmd
	}
	cmd := command()
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	waited := false
	t.Cleanup(func() {
		input.Close()
		if !waited {
			_ = cmd.Process.Kill()
			<-done
		}
	})
	client := &http.Client{Timeout: time.Second}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	request := func(method, route, input string, key ...string) (int, map[string]any, error) {
		t.Helper()
		req, err := http.NewRequest(method, base+route, strings.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if len(key) != 0 {
			req.Header.Set("Idempotency-Key", key[0])
		}
		res, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer res.Body.Close()
		var row map[string]any
		err = json.NewDecoder(res.Body).Decode(&row)
		return res.StatusCode, row, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, row, err := request("GET", "/readyz", "")
		if err == nil && status == http.StatusOK && row["ready"] == true {
			break
		}
		select {
		case err := <-done:
			waited = true
			t.Fatalf("backend exited: %v %s", err, output.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("native readiness: HTTP %d, %+v, %v", status, row, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status, body, err := request("POST", "/api/v1/tasks", `{"url":"https://www.deviantart.com/fixture/art/101"}`); err != nil || status != http.StatusUnprocessableEntity {
		t.Fatalf("unsupported site should be rejected on admission: HTTP %d, %+v, %v", status, body, err)
	}
	for _, args := range []string{`["--range=1-3"]`, `["--image-range","1,3"]`, `["--post-filter","True"]`, `["--unsupported-native-option=1"]`} {
		payload := `{"url":"` + legacyURL + `", "extra_args":` + args + `}`
		if status, row, err := request("POST", "/api/v1/tasks", payload); err != nil || status != http.StatusUnprocessableEntity || row["error"] == nil {
			t.Fatalf("unsupported args %s admitted: HTTP %d, %+v, %v", args, status, row, err)
		}
	}
	if status, row, err := request("POST", "/api/v1/tasks", `{"url":"`+legacyURL+`", "extra_args":["`+legacyRange+`"]}`, "legacy"); err != nil || status != http.StatusOK || row["id"] != id {
		t.Fatalf("legacy idempotency replay: HTTP %d, %+v, %v", status, row, err)
	}
	if status, row, err := request("GET", "/api/v1/tasks", ""); err != nil || status != http.StatusOK || len(row["items"].([]any)) != 1 {
		t.Fatalf("rejected requests must not add tasks: HTTP %d, %+v, %v", status, row, err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		status, row, err := request("GET", "/api/v1/tasks/"+id, "")
		if err != nil || status != http.StatusOK {
			t.Fatalf("read task: HTTP %d, %+v, %v", status, row, err)
		}
		if row["status"] == "failed" {
			if row["last_error_class"] != "incompatible_legacy_args" || row["pid"] != nil || row["artifact_count"] != float64(0) {
				t.Fatalf("expected option rejection without a subprocess or artifact: %+v", row)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native attempt did not finish: %+v", row)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status, row, err := request("POST", "/api/v1/tasks", `{"url":"`+legacyURL+`", "proxy_mode":"required", "extra_args":["--range=2", "--post-filter", "tweet_id == 42 and not (retweet_id or quote_id)"]}`); err != nil || status != http.StatusAccepted || row["subcategory"] != "tweet" {
		t.Fatalf("supported native options: HTTP %d, %+v, %v", status, row, err)
	}
	input.Close()
	select {
	case err := <-done:
		waited = true
		if err != nil {
			t.Fatalf("backend shutdown: %v %s", err, output.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("backend did not exit after parent pipe closed")
	}
	doctor := command("--doctor", "--json")
	var stderr bytes.Buffer
	doctor.Stderr = &stderr
	data, err = doctor.Output()
	if err != nil {
		t.Fatalf("doctor exit: %v %s %s", err, data, stderr.String())
	}
	var check struct {
		Ready      bool
		Components map[string]struct {
			Status   string
			Required bool
		}
	}
	if err := json.Unmarshal(data, &check); err != nil || !check.Ready || check.Components["gallery_native"].Status != "ok" || !check.Components["gallery_native"].Required {
		t.Fatalf("native doctor: %s %v", data, err)
	}
	for _, removed := range []string{"gallery_python", "gallery_source"} {
		if _, ok := check.Components[removed]; ok {
			t.Fatalf("doctor still exposes %s: %s", removed, data)
		}
	}
}
