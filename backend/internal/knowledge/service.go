package knowledge

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/config"
	"ldos/backend/internal/danboorurate"
	"ldos/backend/internal/downloads"
)

type Options struct {
	// PackDir overrides the default <models_dir>/knowledge directory.
	PackDir string
	// PackHTTPClient constructs the HTTP client used for Tier 1 pack downloads.
	PackHTTPClient func(downloads.Environment) (*http.Client, error)
	// DanbooruHTTPClient overrides the HTTP client used for Tier 2 live refreshes.
	DanbooruHTTPClient *http.Client
	// DanbooruGETJSON optionally delegates Tier 2 live Danbooru JSON fetches
	// (e.g. through discovery.Danbooru transport + proxy pool + shared rate limit).
	DanbooruGETJSON func(ctx context.Context, endpoint string, params url.Values) (any, error)
	// DanbooruBaseURL overrides https://danbooru.donmai.us (for tests/mirrors).
	DanbooruBaseURL string
	// DanbooruRatePath overrides the shared flock rate limiter file path.
	// Set DisableRateLimit=true in unit tests to skip 1 req/s sleeping.
	DanbooruRatePath string
	DisableRateLimit bool
	// PythonExecutable resolves the Python binary used by mode="seed_minimal".
	PythonExecutable func() string
	// BuildScript overrides scripts/build-knowledge-pack.py for test seed_minimal builds.
	BuildScript string
	// OfficialPackURL, OfficialPackSHA256, and OfficialPackVersion optionally
	// override LDOS_KNOWLEDGE_PACK_URL, LDOS_KNOWLEDGE_PACK_SHA256, and
	// LDOS_KNOWLEDGE_PACK_VERSION for mode="official".
	OfficialPackURL     string
	OfficialPackSHA256  string
	OfficialPackVersion string
	CheckOnStartup      bool
	// CacheTTL controls Tier 2 cache freshness (defaults to 7 days).
	CacheTTL time.Duration
	// Now allows deterministic time injection in tests.
	Now func() time.Time
}

type Dependencies struct {
	Settings  config.Settings
	Downloads *downloads.Store
	Jobs      *activity.Registry
	Options   Options
}

// Service owns all three tiers of LDOS's domain knowledge foundation.
type Service struct {
	packDir          string
	runtimeDir       string
	settingsDir      string
	danbooruRatePath string
	buildScript      string
	defaultPython    string

	downloads *downloads.Store
	jobs      *activity.Registry
	opts      Options

	packMu    sync.RWMutex
	pack      *packHandle
	installMu sync.Mutex

	stateMu        sync.Mutex
	installing     bool
	installMessage string
	lastError      string

	cache    *cacheStore
	personal *personalStore

	cancelCheck context.CancelFunc
	checks      sync.WaitGroup
	closeOnce   sync.Once
	closeErr    error
}

// New initializes the Three-Tier Knowledge Service. Missing offline knowledge
// packs degrade gracefully (installed: false) and never fail startup.
func New(ctx context.Context, deps Dependencies) (*Service, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runtimeDir := deps.Settings.RuntimeDir
	settingsDir := deps.Settings.EffectiveSettingsDir()
	if runtimeDir == "" {
		return nil, errors.New("knowledge service requires RuntimeDir")
	}
	if settingsDir == "" {
		settingsDir = runtimeDir
	}

	packDir := deps.Options.PackDir
	if packDir == "" {
		if deps.Settings.Dedup.ModelDir != "" {
			packDir = filepath.Join(deps.Settings.Dedup.ModelDir, "knowledge")
		} else if deps.Settings.Tagger.ModelDir != "" {
			packDir = filepath.Join(deps.Settings.Tagger.ModelDir, "knowledge")
		} else {
			packDir = filepath.Join(runtimeDir, "knowledge")
		}
	}

	dlStore := deps.Downloads
	if dlStore == nil {
		dlStore = downloads.New(settingsDir)
	}

	ratePath := deps.Options.DanbooruRatePath
	if ratePath == "" && !deps.Options.DisableRateLimit {
		rateDir := runtimeDir
		if deps.Settings.Gallery.CacheFile != "" {
			rateDir = filepath.Dir(deps.Settings.Gallery.CacheFile)
		}
		ratePath = filepath.Join(rateDir, danboorurate.FileName)
	}

	cache, err := openCacheStore(filepath.Join(runtimeDir, CacheFileName))
	if err != nil {
		return nil, err
	}
	personal, err := openPersonalStore(filepath.Join(settingsDir, PersonalFileName))
	if err != nil {
		_ = cache.Close()
		return nil, err
	}

	buildScript := deps.Options.BuildScript
	if buildScript == "" {
		buildScript = resolveDefaultBuildScript(deps.Settings)
	}

	s := &Service{
		packDir:          packDir,
		runtimeDir:       runtimeDir,
		settingsDir:      settingsDir,
		danbooruRatePath: ratePath,
		buildScript:      buildScript,
		defaultPython:    deps.Settings.Dedup.PythonExecutable,
		downloads:        dlStore,
		jobs:             deps.Jobs,
		opts:             deps.Options,
		cache:            cache,
		personal:         personal,
	}
	s.loadInitialPack(ctx)
	if s.opts.CheckOnStartup {
		checkCtx, cancel := context.WithCancel(ctx)
		s.cancelCheck = cancel
		s.checks.Go(func() { _ = s.checkForUpdate(checkCtx, true) })
	}
	return s, nil
}

func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		if s.cancelCheck != nil {
			s.cancelCheck()
			s.checks.Wait()
		}
		s.swapPack(nil)
		var errs []error
		if s.cache != nil {
			errs = append(errs, s.cache.Close())
		}
		if s.personal != nil {
			errs = append(errs, s.personal.Close())
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

func (s *Service) now() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now()
	}
	return time.Now()
}

func (s *Service) cacheTTL() time.Duration {
	if s.opts.CacheTTL > 0 {
		return s.opts.CacheTTL
	}
	return defaultCacheTTL
}

func (s *Service) danbooruBaseURL() string {
	if s.opts.DanbooruBaseURL != "" {
		return s.opts.DanbooruBaseURL
	}
	return DefaultDanbooruBaseURL
}

func (s *Service) PackInstalled() bool {
	s.packMu.RLock()
	installed := s.pack != nil
	s.packMu.RUnlock()
	return installed
}

func (s *Service) officialPackConfig() (packURL, packSHA, packVersion string) {
	packURL = strings.TrimSpace(s.opts.OfficialPackURL)
	if packURL == "" {
		packURL = strings.TrimSpace(os.Getenv("LDOS_KNOWLEDGE_PACK_URL"))
	}
	packSHA = strings.ToLower(strings.TrimSpace(s.opts.OfficialPackSHA256))
	if packSHA == "" {
		packSHA = strings.ToLower(strings.TrimSpace(os.Getenv("LDOS_KNOWLEDGE_PACK_SHA256")))
	}
	packVersion = strings.TrimSpace(s.opts.OfficialPackVersion)
	if packVersion == "" {
		packVersion = strings.TrimSpace(os.Getenv("LDOS_KNOWLEDGE_PACK_VERSION"))
	}
	return packURL, packSHA, packVersion
}

// Status returns the combined health and inventory of Tiers 1, 2, and 3.
func (s *Service) Status(ctx context.Context) Status {
	s.packMu.RLock()
	h := s.pack
	var installed bool
	var meta *PackMeta
	var counts PackCounts
	var packSize int64
	if h != nil {
		installed = true
		m := h.meta
		meta = &m
		counts = h.counts
		packSize = h.size
	}
	s.packMu.RUnlock()

	s.stateMu.Lock()
	installing := s.installing
	installMsg := s.installMessage
	lastErr := s.lastError
	s.stateMu.Unlock()

	overrides, cards := 0, 0
	if s.personal != nil {
		overrides, cards = s.personal.Counts(ctx)
	}
	cacheEntries := 0
	if s.cache != nil {
		cacheEntries = s.cache.Count(ctx)
	}
	officialURL, _, officialVersion := s.officialPackConfig()
	if officialURL == "" {
		_ = s.cache.db.QueryRowContext(ctx, "SELECT version FROM pack_check WHERE id = 1").Scan(&officialVersion)
	}
	return Status{
		Installed:              installed,
		PackPath:               s.packPath(),
		PackSizeBytes:          packSize,
		Meta:                   meta,
		Counts:                 counts,
		Installing:             installing,
		InstallMessage:         installMsg,
		OfficialPackConfigured: true,
		OfficialPackVersion:    officialVersion,
		CachePath:              filepath.Join(s.runtimeDir, CacheFileName),
		CacheEntries:           cacheEntries,
		PersonalPath:           filepath.Join(s.settingsDir, PersonalFileName),
		PersonalOverrides:      overrides,
		PersonalCards:          cards,
		LastError:              lastErr,
	}
}

func (s *Service) startActivityJob(kind, title string, ref map[string]string) string {
	if s.jobs == nil {
		return ""
	}
	job, err := s.jobs.Start(kind, title, activity.StartOptions{Ref: ref})
	if err != nil || job == nil {
		return ""
	}
	return job.ID
}

func (s *Service) setInstallProgress(jobID, message string, current, total int) {
	s.stateMu.Lock()
	s.installMessage = message
	s.stateMu.Unlock()
	if s.jobs == nil || jobID == "" {
		return
	}
	var curPtr, totPtr *int
	if current > 0 || total > 0 {
		curPtr = &current
	}
	if total > 0 {
		totPtr = &total
	}
	_, _ = s.jobs.Update(jobID, activity.UpdateOptions{Current: curPtr, Total: totPtr, Message: &message})
}

func (s *Service) finishActivityJob(jobID string, status activity.JobStatus, message string) {
	if s.jobs == nil || jobID == "" {
		return
	}
	_, _ = s.jobs.Finish(jobID, activity.FinishOptions{Status: status, Message: &message})
}

func resolveDefaultBuildScript(settings config.Settings) string {
	var roots []string
	addRoot := func(dir string) {
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		for _, existing := range roots {
			if existing == clean {
				return
			}
		}
		roots = append(roots, clean)
	}
	addRoot(settings.WorkspaceDir)
	if settings.Dedup.AtlasScript != "" {
		addRoot(filepath.Dir(filepath.Dir(settings.Dedup.AtlasScript)))
	}
	if settings.ProjectDir != "" {
		addRoot(settings.ProjectDir)
		parent := filepath.Dir(settings.ProjectDir)
		addRoot(parent)
		addRoot(filepath.Dir(parent))
	}
	var fallback string
	for _, root := range roots {
		candidate := filepath.Join(root, "scripts", "build-knowledge-pack.py")
		if fallback == "" {
			fallback = candidate
		}
		if st, err := os.Lstat(candidate); err == nil && st.Mode().IsRegular() {
			return candidate
		}
	}
	return fallback
}
