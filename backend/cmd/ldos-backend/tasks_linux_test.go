package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"ldos/backend/internal/store"
)

func TestNativeTaskProcessLifecycle(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		// A real site URL must use the HTTPS port. Use a private network
		// namespace if the host doesn't grant access to a loopback port 443.
		listener, err := net.Listen("tcp4", "127.0.0.2:443")
		if err == nil {
			testNativeTaskProcessLifecycle(t, listener)
			return
		}
		if !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EADDRINUSE) {
			t.Fatal(err)
		}
		self, err := os.Executable()
		nativeOK(t, err)
		ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
		defer stop()
		cmd := exec.CommandContext(ctx, self, "-test.run=^TestNativeTaskDirectNamespaceHelper$")
		cmd.Env = append(os.Environ(), "LDOS_TEST_DIRECT_NAMESPACE=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:                 syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
			UidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Geteuid(), Size: 1}},
			GidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getegid(), Size: 1}},
			GidMappingsEnableSetgroups: false,
		}
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		if err := cmd.Start(); err != nil {
			if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOSPC) {
				t.Skipf("direct HTTPS fixture needs loopback port 443 or a user/network namespace: %v", err)
			}
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("isolated direct lifecycle: %v\n%s", err, &output)
		}
	})
	t.Run("proxy", func(t *testing.T) { testNativeTaskProcessLifecycle(t, nil) })
}

func TestNativeTaskDirectNamespaceHelper(t *testing.T) {
	if os.Getenv("LDOS_TEST_DIRECT_NAMESPACE") != "1" {
		return
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	nativeOK(t, err)
	defer unix.Close(fd)
	lo, err := unix.NewIfreq("lo")
	nativeOK(t, err)
	nativeOK(t, unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, lo))
	lo.SetUint16(lo.Uint16() | unix.IFF_UP)
	nativeOK(t, unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, lo))
	listener, err := net.Listen("tcp4", "127.0.0.2:443")
	nativeOK(t, err)
	testNativeTaskProcessLifecycle(t, listener)
}

func testNativeTaskProcessLifecycle(t *testing.T, direct net.Listener) {
	t.Helper()
	root := t.TempDir()
	useProxy := direct == nil
	var imageBytes bytes.Buffer
	nativeOK(t, png.Encode(&imageBytes, image.NewNRGBA(image.Rect(0, 0, 3, 2))))
	payload := imageBytes.Bytes()
	type transfer struct {
		path string
		done <-chan struct{}
	}
	blocked := make(chan transfer, 2)
	release := make(chan struct{})
	defer close(release)
	var mediaHits atomic.Int32
	target := newNativeTaskOrigin(t, direct, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "danbooru.donmai.us":
			if r.URL.Path == "/probe" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/posts/"), ".json")
			if r.URL.Path == "/posts/"+id+".json" && (id == "101" || id == "102" || id == "103") {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":%s,"file_url":"https://cdn.donmai.us/%s.png","file_ext":"png"}`, id, id)
				return
			}
		case "cdn.donmai.us":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			switch r.URL.Path {
			case "/101.png":
				mediaHits.Add(1)
				_, _ = w.Write(payload)
				return
			case "/102.png", "/103.png":
				_, _ = w.Write(payload[:8])
				w.(http.Flusher).Flush()
				done := make(chan struct{})
				blocked <- transfer{r.URL.Path, done}
				select {
				case <-r.Context().Done():
					close(done)
				case <-release:
				}
				return
			}
		}
		t.Errorf("unexpected fixture request: %s %s%s", r.Method, r.Host, r.URL)
		http.NotFound(w, r)
	}))
	dns := nativeTaskDNS(t)
	self, err := os.Executable()
	nativeOK(t, err)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	nativeOK(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	nativeOK(t, listener.Close())
	dbPath := filepath.Join(root, "runtime", "backend.sqlite3")
	settings := map[string]any{
		"runtime_dir":         filepath.Dir(dbPath),
		"database_path":       dbPath,
		"server":              map[string]any{"port": port, "allow_private_targets": true, "cors_origins": []string{"mygo://localhost"}},
		"proxy":               map[string]any{"enabled": false},
		"gallery":             map[string]any{"migrate_default_auth": false},
		"dedup":               map[string]any{"enabled": false},
		"scheduler":           map[string]any{"poll_interval_seconds": .1, "shutdown_grace_seconds": 3},
		"default_site_policy": map[string]any{"proxy_mode": "direct"},
	}
	var proxyHits *atomic.Int32
	if useProxy {
		settings["proxy"], proxyHits = nativeProxyFixture(t, target)
		settings["default_site_policy"] = map[string]any{"proxy_mode": "required"}
	}
	data, err := json.Marshal(settings)
	nativeOK(t, err)
	configPath := filepath.Join(root, "config.json")
	nativeOK(t, os.WriteFile(configPath, data, 0600))
	cmd := exec.Command(self, "-test.run=^TestBackendProcessHelper$", "--", "--config", configPath)
	cmd.Env = []string{
		"PATH=" + filepath.Join(root, "empty-path"), "LDOS_GO_TEST_HELPER=1", "GDL_BACKEND_PARENT_PIPE=1", "GORACE=atexit_sleep_ms=0",
		"SSL_CERT_FILE=" + nativeTaskCA(t, root, target), "SSL_CERT_DIR=" + root, "LDOS_TEST_DNS=" + dns,
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	input, err := cmd.StdinPipe()
	nativeOK(t, err)
	nativeOK(t, cmd.Start())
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
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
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
			t.Fatal("native task backend not healthy")
		}
		time.Sleep(20 * time.Millisecond)
	}
	request := func(method, path, body string, expected int) map[string]any {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		nativeOK(t, err)
		req.Header.Set("Origin", "mygo://localhost")
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		nativeOK(t, err)
		defer resp.Body.Close()
		var row map[string]any
		nativeOK(t, json.NewDecoder(resp.Body).Decode(&row))
		if resp.StatusCode != expected {
			t.Fatalf("%s %s: HTTP %d %#v", method, path, resp.StatusCode, row)
		}
		return row
	}
	catalog := request("GET", "/api/v1/search/sites", "", 200)
	var sites []string
	for _, item := range catalog["items"].([]any) {
		sites = append(sites, item.(map[string]any)["site"].(string))
	}
	slices.Sort(sites)
	if !slices.Equal(sites, []string{"danbooru", "exhentai", "pawchive", "pixiv", "twitter"}) {
		t.Fatal(sites)
	}
	request("POST", "/api/v1/search?view=desktop", `{"keyword":""}`, 422)
	request("GET", "/api/v1/auth/twitter?view=vault", "", 200)
	if useProxy {
		status := request("GET", "/api/v1/proxy/status", "", 200)
		if status["running"] != true || status["healthy"] != float64(1) || status["reload_required"] != false {
			t.Fatal(status)
		}
		if text, _ := json.Marshal(status); strings.Contains(string(text), "private-proxy-password") {
			t.Fatal("proxy status leaked upstream credentials")
		}
	}
	create := func(post string) string {
		t.Helper()
		body := fmt.Sprintf(`{"url":"https://danbooru.donmai.us/posts/%s","max_attempts":2}`, post)
		return request("POST", "/api/v1/tasks", body, 202)["id"].(string)
	}
	wait := func(id, status string) map[string]any {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			row := request("GET", "/api/v1/tasks/"+id, "", 200)
			if row["status"] == status {
				return row
			}
			if time.Now().After(deadline) {
				t.Fatalf("wanted %s, got %#v", status, row)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	awaitTransfer := func(id, path string) <-chan struct{} {
		t.Helper()
		select {
		case tr := <-blocked:
			if tr.path != path {
				t.Fatalf("blocking media request: got %s, want %s", tr.path, path)
			}
			if row := wait(id, "running"); row["pid"] != nil {
				t.Fatalf("native task unexpectedly has a subprocess: %v", row)
			}
			return tr.done
		case <-time.After(8 * time.Second):
			t.Fatalf("native media request did not reach the fixture: %s (task: %v)", path, request("GET", "/api/v1/tasks/"+id, "", 200))
			return nil
		}
	}
	assertDisconnected := func(done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Fatal("backend did not close the in-flight media request")
		}
	}
	id := create("101")
	row := wait(id, "succeeded")
	if row["attempt_count"] != float64(1) || row["artifact_count"] != float64(1) || row["pid"] != nil {
		t.Fatal(row)
	}
	const artifact = "danbooru/work-101/page-000001/page-000001.png"
	files := request("GET", "/api/v1/tasks/"+id+"/files", "", 200)["items"].([]any)
	if len(files) != 2 || files[0].(map[string]any)["path"] != artifact || files[1].(map[string]any)["path"] != artifact+".json" {
		t.Fatal(files)
	}
	imagePath := filepath.Join(row["output_dir"].(string), artifact)
	stored, err := os.ReadFile(imagePath)
	nativeOK(t, err)
	if !bytes.Equal(stored, payload) {
		t.Fatal("published image differs from the requested media")
	}
	request("POST", "/api/v1/tasks/"+id+"/retry", `{}`, 202)
	row = wait(id, "succeeded")
	if row["attempt_count"] != float64(2) || row["artifact_count"] != float64(1) || mediaHits.Load() != 1 {
		t.Fatalf("retry should reuse the complete artifact: %v, media requests: %d", row, mediaHits.Load())
	}
	blocking := create("102")
	cancelledTransfer := awaitTransfer(blocking, "/102.png")
	if useProxy {
		status := request("GET", "/api/v1/proxy/status", "", 200)
		if status["leases"] != float64(1) {
			t.Fatal(status)
		}
		request("POST", "/api/v1/proxy/stop", `{}`, 409)
	}
	request("POST", "/api/v1/tasks/"+blocking+"/cancel", "", 200)
	assertDisconnected(cancelledTransfer)
	if row := wait(blocking, "cancelled"); row["artifact_count"] != float64(0) {
		t.Fatal(row)
	}
	if items := request("GET", "/api/v1/tasks/"+blocking+"/files", "", 200)["items"].([]any); len(items) != 0 {
		t.Fatalf("cancelled transfer left files: %v", items)
	}
	if useProxy {
		if status := request("GET", "/api/v1/proxy/status", "", 200); status["leases"] != float64(0) {
			t.Fatal(status)
		}
	}
	shutdown := create("103")
	shutdownTransfer := awaitTransfer(shutdown, "/103.png")
	nativeOK(t, input.Close())
	assertDisconnected(shutdownTransfer)
	select {
	case err := <-done:
		exited = true
		if err != nil {
			t.Fatal(err, output.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("parent shutdown did not drain the native tasks")
	}
	db, err := store.Open(dbPath)
	nativeOK(t, err)
	defer db.Close()
	row, err = db.GetTask(t.Context(), shutdown)
	nativeOK(t, err)
	if row["status"] != "queued" || row["last_error_class"] != "backend_shutdown" || row["pid"] != nil || row["artifact_count"] != int64(0) {
		t.Fatalf("shutdown did not persist a retryable interrupted attempt: %v", row)
	}
	if useProxy && proxyHits.Load() < 8 {
		t.Fatalf("expected the authenticated proxy to carry API and media requests: %d CONNECT tunnels", proxyHits.Load())
	}
}
