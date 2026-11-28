package scheduler

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"ldos/backend/internal/gallery"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/proxytransport"
)

// GalleryRunner adapts native in-process downloads and optional legacy workers.
type GalleryRunner struct {
	Runner      *gallery.Runner
	ValidateURL func(context.Context, string, string) error
}

func (g GalleryRunner) Run(ctx context.Context, id string, r RunRequest) (RunResult, error) {
	if _, err := g.Runner.ValidateArgs(r.ExtraArgs); err != nil {
		return RunResult{}, ConfigurationError{err}
	}
	request := gallery.Request{
		ID: id, URL: r.URL, OutputDir: r.OutputDir, Site: r.Site,
		CookiesFile: r.CookiesFile, ConfigFile: r.ConfigFile, CredentialsRef: r.CredentialsRef, ProxyURL: r.ProxyURL,
		HTTPTimeout: seconds(r.Policy.HTTPTimeout), TaskTimeout: seconds(r.Policy.TaskTimeout), GalleryRetries: r.Policy.GalleryRetries,
		ExtraArgs: r.ExtraArgs, OnStarted: r.OnStarted,
	}
	if r.Policy.EHDownload != nil {
		request.EHDownload = &gallery.EHDownloadOptions{ImageMode: r.Policy.EHDownload.ImageMode, GPPolicy: r.Policy.EHDownload.GPPolicy}
	}
	requestOptions := gallery.RunRequest{Request: request, StallTimeout: seconds(r.Policy.StallTimeout), OnLine: r.OnLine, OnArtifact: r.OnArtifact}
	if g.ValidateURL != nil {
		requestOptions.ValidateURL = func(ctx context.Context, target string) error { return g.ValidateURL(ctx, target, r.ProxyURL) }
	}
	out, err := g.Runner.Run(ctx, requestOptions)
	result := RunResult{OutputTail: out.OutputTail, TimedOut: out.TimedOut}
	if out.PID > 0 {
		result.ExitCode = &out.ExitCode
	}
	if errors.Is(err, gallery.ErrNativeConfiguration) {
		return result, ConfigurationError{err}
	}
	var report gallery.ArtifactReportError
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.As(err, &report) {
		return result, err
	}
	if out.Native || errors.Is(err, gallery.ErrUnsupportedNativeURL) {
		decision := classifyNativeDownload(err, out.OutputTail, out.TimedOut, r.ProxyURL != "")
		result.Decision = &decision
		return result, nil
	}
	return result, err
}

func classifyNativeDownload(err error, tail string, timedOut, hasProxy bool) Decision {
	code := 4 // preserve existing extraction and partial-artifact transitions
	var status *nativesites.StatusError
	var network net.Error
	switch {
	case timedOut:
		return Classify(nil, tail, false, true)
	case err == nil:
		return Decision{ErrorClass: "success"}
	case errors.Is(err, gallery.ErrUnsupportedNativeURL):
		return Decision{"unsupported_url", false, false, err.Error()}
	case errors.Is(err, nativesites.ErrNoCollectibleImages):
		return Decision{"no_collectible_images", false, false, tail}
	case errors.Is(err, nativesites.ErrMediaIdleTimeout):
		return Decision{"download_stall_timeout", true, false, tail}
	case errors.As(err, &status) && (status.Status == http.StatusUnauthorized || status.Status == http.StatusForbidden):
		code = 16
	case errors.As(err, &status) && (status.Status == http.StatusTooManyRequests || status.Status >= 500):
		return Decision{"site_transient", true, false, tail}
	case errors.Is(err, proxytransport.ErrProxyConnect):
		return Decision{"proxy_failure", true, hasProxy, tail}
	case errors.As(err, &network) && network.Timeout():
		return Decision{"network_timeout", true, false, tail}
	}
	d := Classify(&code, tail, false, false)
	d.ProxyFault = d.ProxyFault && hasProxy
	return d
}

func seconds(value float64) time.Duration { return time.Duration(value * float64(time.Second)) }

func StaleProcessTerminator(grace time.Duration) func(context.Context, int, string) error {
	return func(ctx context.Context, pid int, marker string) error {
		_, err := gallery.TerminateStaleProcess(ctx, pid, marker, grace)
		return err
	}
}
