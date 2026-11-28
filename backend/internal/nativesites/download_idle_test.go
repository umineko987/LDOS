package nativesites

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestDownloadExhentaiMediaIdleAndCallerCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prefix bool
		cancel bool
		want   error
	}{
		{"before first byte", false, false, ErrMediaIdleTimeout},
		{"during file write", true, false, ErrMediaIdleTimeout},
		{"caller cancelled", true, true, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			photo := append(fixtureDownloadBytes(t, "jpeg"), make([]byte, 8192)...)
			ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			started := make(chan struct{})
			stopped := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				if tc.prefix {
					_, _ = w.Write(photo)
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				close(stopped)
			}))
			defer server.Close()
			local, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case exhentaiFixturePage:
					return exhentaiFixtureResponse(r, 200, "text/html", exhentaiFixtureImageHTML), nil
				case exhentaiFixtureDisplay:
					localReq := r.Clone(r.Context())
					localReq.URL = local
					resp, err := server.Client().Transport.RoundTrip(localReq)
					if err != nil {
						return nil, err
					}
					if tc.cancel {
						resp.Body = &cancelOnEmptyRead{ReadCloser: resp.Body, remaining: len(photo), started: started}
					}
					return resp, nil
				default:
					t.Fatalf("unexpected EH request %s", r.URL)
					return nil, nil
				}
			})
			idle := 80 * time.Millisecond
			if tc.cancel {
				idle = time.Second
				go func() {
					select {
					case <-started:
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			root := t.TempDir()
			in := Input{Site: "exhentai", URL: exhentaiFixturePage, EHImageMode: "resample", MediaIdleTimeout: idle}
			count, err := Download(ctx, c, in, root, func(string) error {
				t.Error("incomplete body produced an artifact")
				return nil
			})
			if count != 0 || !errors.Is(err, tc.want) {
				t.Fatalf("download = %d, %v; want %v", count, err, tc.want)
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("blocked HTTP response was not cancelled")
			}
			assertDownloadFiles(t, root)
		})
	}
}

// Signal just as a reader starts waiting for the response to resume.
type cancelOnEmptyRead struct {
	io.ReadCloser
	remaining int
	started   chan struct{}
}

func (r *cancelOnEmptyRead) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		close(r.started)
	}
	n, err := r.ReadCloser.Read(p)
	r.remaining -= n
	return n, err
}

func TestDownloadExhentaiMediaIdleResetsOnProgress(t *testing.T) {
	const idle = 200 * time.Millisecond
	photo := fixtureDownloadBytes(t, "jpeg")
	reads := 0
	var mediaCtx context.Context
	c := fixtureDownloadClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case exhentaiFixturePage:
			resp := exhentaiFixtureResponse(r, 200, "text/html", exhentaiFixtureImageHTML)
			body := resp.Body
			first := true
			resp.Body = io.NopCloser(downloadFixtureReader(func(p []byte) (int, error) {
				if first {
					first = false
					time.Sleep(idle + 20*time.Millisecond)
					if err := r.Context().Err(); err != nil {
						return 0, err
					}
				}
				return body.Read(p)
			}))
			return resp, nil
		case exhentaiFixtureDisplay:
			mediaCtx = r.Context()
			// Waiting for headers does not consume the body idle budget either.
			time.Sleep(idle + 20*time.Millisecond)
			if err := mediaCtx.Err(); err != nil {
				return nil, err
			}
			resp := fixtureDownloadResponse(r, 200, nil)
			resp.ContentLength = -1
			resp.Body = io.NopCloser(downloadFixtureReader(func(p []byte) (int, error) {
				if reads == 6 {
					return 0, io.EOF
				}
				select {
				case <-mediaCtx.Done():
					return 0, mediaCtx.Err()
				case <-time.After(idle / 4):
				}
				reads++
				if reads == 1 {
					return copy(p, photo), nil
				}
				return copy(p, bytes.Repeat([]byte{0}, 64)), nil
			}))
			return resp, nil
		default:
			t.Fatalf("unexpected EH request %s", r.URL)
			return nil, nil
		}
	})
	in := Input{Site: "exhentai", URL: exhentaiFixturePage, EHImageMode: "resample", MediaIdleTimeout: idle}
	count, err := Download(context.Background(), c, in, t.TempDir(), nil)
	if err != nil || count != 1 || reads != 6 {
		t.Fatalf("download = %d, %v; reads = %d", count, err, reads)
	}
	if cause := context.Cause(mediaCtx); cause != context.Canceled {
		t.Fatalf("completed body did not cleanly close: %v", cause)
	}
}
