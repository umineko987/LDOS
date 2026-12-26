package scheduler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"ldos/backend/internal/gallery"
	"ldos/backend/internal/nativesites"
)

func TestGalleryRunnerNativeProxyFailureHasNoProcess(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "pbs.twimg.com:443" {
			t.Errorf("unexpected fixture proxy request: %s %s", r.Method, r.Host)
		}
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	root := t.TempDir()
	runner, err := gallery.NewNative(gallery.Settings{CacheFile: filepath.Join(root, "cache.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	var checks int
	adapter := GalleryRunner{Runner: runner, ValidateURL: func(_ context.Context, target, endpoint string) error {
		checks++
		if target != "https://pbs.twimg.com/media/example?format=jpg&name=orig" || endpoint != proxy.URL {
			t.Errorf("incorrect URL or selected proxy: %q %q", target, endpoint)
		}
		return nil
	}}
	got, err := adapter.Run(context.Background(), "task", RunRequest{
		URL: "https://pbs.twimg.com/media/example?format=jpg", Site: "twitter", OutputDir: root, ProxyURL: proxy.URL,
		Policy:     Policy{HTTPTimeout: 1, TaskTimeout: 2},
		OnArtifact: func(string) error { t.Error("failed download reported an image"); return nil },
	})
	if err != nil || got.ExitCode != nil || got.Decision == nil || got.Decision.ErrorClass != "proxy_failure" || !got.Decision.Retryable || !got.Decision.ProxyFault || checks != 1 {
		t.Fatalf("attempt = %+v decision=%+v checks=%d err=%v", got, got.Decision, checks, err)
	}
}

func TestGalleryRunnerNativeTaskDeadline(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer proxy.Close()
	root := t.TempDir()
	runner, err := gallery.NewNative(gallery.Settings{CacheFile: filepath.Join(root, "cache.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := (GalleryRunner{Runner: runner}).Run(ctx, "task", RunRequest{
		URL: "https://pbs.twimg.com/media/example?format=jpg", Site: "twitter", OutputDir: root, ProxyURL: proxy.URL,
		Policy: Policy{HTTPTimeout: 1, TaskTimeout: .1},
	})
	if err != nil || got.ExitCode != nil || !got.TimedOut || got.Decision == nil || got.Decision.ErrorClass != "task_timeout" || !got.Decision.Retryable {
		t.Fatalf("attempt = %+v decision=%+v err=%v", got, got.Decision, err)
	}
}

func TestNativeDownloadClassification(t *testing.T) {
	for _, tc := range []struct {
		err       error
		class     string
		artifacts int
		retry     bool
	}{
		{gallery.ErrNativeConfiguration, "incompatible_legacy_args", 0, false},
		{nativesites.ErrNoCollectibleImages, "no_collectible_images", 0, false},
		{errors.Join(nativesites.ErrMediaIdleTimeout, errors.New("login required")), "download_stall_timeout", 1, true},
		{nativesites.ErrInvalidMediaResponse, "download_error", 0, true},
		{errors.Join(nativesites.ErrInvalidMediaResponse, errors.New("partial transfer")), "download_error", 1, true},
		{io.ErrUnexpectedEOF, "download_error", 0, true},
		{io.EOF, "download_error", 0, true},
		{nativesites.NewStatusError(http.StatusForbidden), "authentication", 1, false},
		{nativesites.NewStatusError(http.StatusTooManyRequests), "site_transient", 0, true},
		{errors.New("unrecognized gallery layout"), "extraction_error", 0, false},
		{errors.New("unrecognized gallery layout"), "extraction_partial", 1, true},
	} {
		d := PartialArtifactFailure(classifyNativeDownload(tc.err, tc.err.Error(), false, true), tc.artifacts)
		if d.ErrorClass != tc.class || d.Retryable != tc.retry || d.ProxyFault {
			t.Errorf("%v with %d artifacts: %+v", tc.err, tc.artifacts, d)
		}
	}
}

func TestS06GalleryRunnerClassifiesIncompatibleLegacyArgs(t *testing.T) {
	root := t.TempDir()
	runner, err := gallery.NewNative(gallery.Settings{CacheFile: filepath.Join(root, "cache.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	got, err := (GalleryRunner{Runner: runner}).Run(context.Background(), "legacy-task", RunRequest{
		URL: "https://x.com/example/status/42", Site: "twitter", OutputDir: root,
		ExtraArgs: []string{"--unsupported-legacy-flag=1"},
		Policy:    Policy{HTTPTimeout: 1, TaskTimeout: 2},
	})
	if err != nil || got.Decision == nil || got.Decision.ErrorClass != "incompatible_legacy_args" || got.Decision.Retryable {
		t.Fatalf("expected non-retryable incompatible_legacy_args, got res=%+v decision=%+v err=%v", got, got.Decision, err)
	}
}
