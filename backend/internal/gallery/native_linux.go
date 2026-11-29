package gallery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/redaction"
)

var (
	ErrUnsupportedNativeURL = errors.New("unsupported native collection URL")
	ErrNativeConfiguration  = errors.New("invalid native download configuration")
)

// ArtifactReportError separates a persistence error from a site failure.
type ArtifactReportError struct{ error }

func (e ArtifactReportError) Unwrap() error { return e.error }

// ValidateNativeOptions checks the same URL-bound expressions as Run, without executing them.
func ValidateNativeOptions(rawURL string, args []string) error {
	target, err := classifyNativeURL(rawURL)
	if err != nil {
		return err
	}
	return nativesites.Options(&nativesites.Input{Site: target.info.Site, URL: target.url}, args)
}

// Run downloads images for a supported native target. It does not start a subprocess.
func (r *Runner) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	result := RunResult{ProcessResult: ProcessResult{ExitCode: -1}}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	target, err := classifyNativeURL(req.URL)
	if err != nil {
		return result, err
	}
	site := target.info.Site
	if !target.info.Supported || nativeCategory(req.Site) != site {
		return result, ErrUnsupportedNativeURL
	}
	if site != "danbooru" && site != "pixiv" && (req.ConfigFile != "" || req.CredentialsRef != "") {
		return result, fmt.Errorf("%w: this site does not support a config file or credential reference", ErrNativeConfiguration)
	}
	if err := r.validateNativeOutput(req.OutputDir); err != nil {
		return result, fmt.Errorf("%w: %s", ErrNativeConfiguration, err)
	}
	args, err := r.ValidateArgs(req.ExtraArgs)
	if err != nil {
		return result, fmt.Errorf("%w: %s", ErrNativeConfiguration, err)
	}
	in := nativesites.Input{Site: site, URL: target.url, Mode: "download", CacheFile: r.settings.CacheFile,
		CookiesFile: req.CookiesFile, ConfigFile: req.ConfigFile, CredentialsRef: req.CredentialsRef, MediaIdleTimeout: req.StallTimeout}
	if req.EHDownload != nil {
		in.EHImageMode, in.EHGPPolicy = req.EHDownload.ImageMode, req.EHDownload.GPPolicy
	}
	if err := nativesites.Options(&in, args); err != nil {
		return result, fmt.Errorf("%w: %s", ErrNativeConfiguration, err)
	}
	caller := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	active := &activeRun{cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	if r.active[req.ID] != nil {
		r.mu.Unlock()
		return result, errors.New("gallery operation already active")
	}
	r.active[req.ID] = active
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.active, req.ID)
		close(active.done)
		r.mu.Unlock()
	}()
	if req.TaskTimeout > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, req.TaskTimeout)
		defer stop()
	}
	client, closeClient, err := nativesites.NewClient(ctx, in, req.ProxyURL, req.HTTPTimeout, req.ValidateURL)
	if err == nil {
		defer closeClient()
		var count int
		count, err = nativesites.Download(ctx, client, in, req.OutputDir, func(path string) error {
			if req.OnLine != nil {
				_ = req.OnLine("native", redaction.Text(filepath.Base(path), r.settings.MaxLogLineChars))
			}
			if req.OnArtifact != nil {
				if err := req.OnArtifact(path); err != nil {
					return ArtifactReportError{err}
				}
			}
			return nil
		})
		if err == nil && count == 0 {
			err = nativesites.ErrNoCollectibleImages
		}
	}
	if caller.Err() != nil {
		return result, caller.Err()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.TimedOut = true
		return result, nil
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil {
		result.OutputTail = redaction.Text(err.Error(), r.settings.MaxLogLineChars, req.ProxyURL)
		if req.OnLine != nil {
			_ = req.OnLine("stderr", result.OutputTail)
		}
	}
	return result, err
}

func (r *Runner) validateNativeOutput(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("native download directory must be absolute")
	}
	if len(r.settings.OutputRoots) == 0 {
		return nil
	}
	for _, configured := range r.settings.OutputRoots {
		base, err := filepath.EvalSymlinks(configured)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(base, path)
		if err == nil && filepath.IsLocal(rel) {
			return nil // Download opens the canonical path without following symlinks.
		}
	}
	return os.ErrPermission
}
