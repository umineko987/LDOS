package collect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"ldos/backend/internal/discovery"
	"ldos/backend/internal/network"
	"ldos/backend/internal/proxypool"
	"ldos/backend/internal/scheduler"
)

func TestPreviewCapacity(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		slots   int
		matched bool
		want    int
	}{
		{"required", 3, true, 3},
		{"required", 12, true, 8},
		{"required", 0, false, 0},
		{"prefer", 0, true, 0}, // busy, not absent
		{"prefer", 0, false, 8},
		{"direct", 0, false, 8},
	} {
		s := New(Dependencies{
			PolicyFor: func(context.Context, string) (scheduler.Policy, error) {
				return scheduler.Policy{ProxyMode: tc.mode}, nil
			},
			PoolCapacity: func(proxypool.Request, string) (int, bool) { return tc.slots, tc.matched },
		})
		got, err := s.previewCapacity(t.Context(), "pixiv")
		if err != nil || got != tc.want {
			t.Fatalf("%+v: got %d, %v", tc, got, err)
		}
	}
}

type previewTestPool struct {
	endpoints []string
	faults    []bool
	preview   *proxypool.PreviewLeaseTiming
}

func (p *previewTestPool) Acquire(_ context.Context, req proxypool.Request) (*proxypool.Lease, error) {
	p.preview = req.Preview
	for _, endpoint := range p.endpoints {
		if !slices.Contains(req.ExcludeIDs, endpoint) {
			return &proxypool.Lease{Owner: req.Owner, NodeID: endpoint, Endpoint: endpoint}, nil
		}
	}
	return nil, nil
}

func (p *previewTestPool) Release(_ context.Context, _ string, fault bool, _ string) error {
	p.faults = append(p.faults, fault)
	return nil
}

func (*previewTestPool) Status() map[string]any { return nil }

func TestPreviewProxyFailover(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		panic(http.ErrAbortHandler) // Drop the connection before sending any response.
	}))
	defer broken.Close()
	working := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("preview"))
	}))
	defer working.Close()

	for _, tc := range []struct {
		name      string
		target    string
		endpoints []string
		retries   int
		faults    []bool
		wantOK    bool
	}{
		{"drop rotates to working node", "http://cdn.example/image", []string{broken.URL, working.URL}, 2, []bool{true, false}, true},
		{"CONNECT failure exhausts budget", "https://cdn.example/image", []string{broken.URL, working.URL}, 0, []bool{true}, false},
		{"origin 404 does not rotate", "http://cdn.example/missing", []string{working.URL, broken.URL}, 2, []bool{false}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := &previewTestPool{endpoints: tc.endpoints}
			s := New(Dependencies{
				Transport: &discovery.Transport{Pool: pool, Validator: network.URLValidator{}},
				PolicyFor: func(context.Context, string) (scheduler.Policy, error) {
					return scheduler.Policy{ProxyMode: "required", RetryLimit: tc.retries}, nil
				},
			})
			var timing mediaTiming
			data, err := s.fetchHTTPMedia(t.Context(), "danbooru", tc.target, &timing)
			if pool.preview != &timing.lease || pool.preview.Site != "danbooru" {
				t.Fatal("preview lease scope not propagated to the pool")
			}
			if timing.connect <= 0 || (tc.wantOK && timing.fetch <= 0) {
				t.Fatalf("missing HTTP timing: %s", timing.serverTiming())
			}
			if (err == nil) != tc.wantOK || (tc.wantOK && string(data) != "preview") || !slices.Equal(pool.faults, tc.faults) {
				t.Fatalf("data=%q err=%v lease faults=%v, want success=%t faults=%v", data, err, pool.faults, tc.wantOK, tc.faults)
			}
		})
	}
}

func TestPreviewServerTiming(t *testing.T) {
	s := New(Dependencies{FetchMedia: func(context.Context, string, string) ([]byte, error) {
		return []byte("GIF89a"), nil
	}})
	path := s.signMedia("danbooru", "https://cdn.donmai.us/preview/private.jpg", nil)
	mux := http.NewServeMux()
	s.Register(mux)
	for i := range 2 {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		header := response.Header().Get("Server-Timing")
		want := []string{"media_slot;dur=", "lease;dur=", "probe;dur=", "ran=0 reused=0", "connect;dur=", "fetch;dur="}
		if i == 1 {
			want = []string{"media_cache;desc=hit", "media_slot;dur="}
		}
		for _, field := range want {
			if response.Code != http.StatusOK || !strings.Contains(header, field) || strings.Contains(header, "private.jpg") {
				t.Fatalf("status=%d timing=%q missing or unsafe field %q", response.Code, header, field)
			}
		}
	}
}
