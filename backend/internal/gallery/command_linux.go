// Package gallery owns native in-process image downloads.
package gallery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Settings is independent of backend configuration. A zero MaxLogLineChars
// uses 4000, and nil ForbiddenArgs uses the default managed options.
type Settings struct {
	CacheFile       string
	MaxLogLineChars int
	ForbiddenArgs   []string
	OutputRoots     []string
}

type EHDownloadOptions struct {
	ImageMode string // original (default) or resample
	GPPolicy  string // stop (default) or resized
}

// Request carries resolved paths and policies from the caller.
// A zero TaskTimeout disables the overall timer.
type Request struct {
	ID             string
	URL            string
	OutputDir      string
	ProxyURL       string
	CookiesFile    string
	ConfigFile     string
	CredentialsRef string
	Site           string
	HTTPTimeout    time.Duration
	TaskTimeout    time.Duration
	ExtraArgs      []string
	EHDownload     *EHDownloadOptions
}

type RunRequest struct {
	Request
	StallTimeout time.Duration
	// Logging errors do not interrupt the download.
	OnLine func(stream, line string) error
	// OnArtifact reports only a published native image, never its sidecar.
	OnArtifact  func(path string) error
	ValidateURL func(context.Context, string) error
}

type ProcessResult struct {
	ExitCode int // -1 for an in-process operation
	PID      int // zero for an in-process operation
	Marker   string
	TimedOut bool // task timeout, not caller context cancellation
}

type RunResult struct {
	ProcessResult
	OutputTail string
}

type Runner struct {
	settings Settings
	mu       sync.Mutex
	active   map[string]*activeRun
}

type activeRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// NewNative constructs the in-process runner for the five supported sites.
func NewNative(settings Settings) (*Runner, error) {
	if settings.CacheFile == "" {
		return nil, errors.New("gallery CacheFile is required")
	}
	cacheFile, err := filepath.Abs(settings.CacheFile)
	if err != nil {
		return nil, err
	}
	settings.CacheFile = cacheFile
	if settings.MaxLogLineChars == 0 {
		settings.MaxLogLineChars = 4000
	}
	if settings.MaxLogLineChars < 0 {
		return nil, errors.New("gallery log line limit must not be negative")
	}
	if settings.ForbiddenArgs == nil {
		settings.ForbiddenArgs = []string{
			"--proxy", "--destination", "--directory", "--config-ignore",
			"--ignore-config", "--server", "--write-log", "--input-file",
			"--exec", "--exec-after", "--option", "--config", "--config-json",
			"--config-yaml", "--config-toml", "--cookies", "--cookies-export",
			"--cookies-from-browser", "--cache-file", "--username", "--password",
			"-d", "-D", "-S", "-o", "-c", "-C", "-u", "-p",
		}
	} else {
		settings.ForbiddenArgs = append([]string(nil), settings.ForbiddenArgs...)
	}
	return &Runner{settings: settings, active: make(map[string]*activeRun)}, nil
}

// ValidateArgs rejects options managed by the backend without mutating the request.
func (r *Runner) ValidateArgs(args []string) ([]string, error) {
	for _, arg := range args {
		token, _, _ := strings.Cut(arg, "=")
		for _, forbidden := range r.settings.ForbiddenArgs {
			long := strings.HasPrefix(forbidden, "--")
			if strings.HasPrefix(token, "--") && len(token) > 2 {
				if long && (strings.HasPrefix(token, forbidden) || strings.HasPrefix(forbidden, token)) {
					return nil, fmt.Errorf("参数由后端管理: %s", forbidden)
				}
			} else if !long && strings.HasPrefix(arg, forbidden) {
				return nil, fmt.Errorf("参数由后端管理: %s", forbidden)
			}
		}
	}
	return append([]string(nil), args...), nil
}
