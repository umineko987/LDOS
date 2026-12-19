package subscriptions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"ldos/backend/internal/activity"
	"ldos/backend/internal/collect"
	"ldos/backend/internal/crawls"
	"ldos/backend/internal/datasets"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/scheduler"
	"ldos/backend/internal/store"
)

// Dependencies wires the subscriptions service to the rest of the backend.
// Optional function hooks default to the live runtime implementations when nil,
// allowing unit tests to inject deterministic site adapters without network I/O.
type Dependencies struct {
	Store          *store.Store
	Jobs           *activity.Registry
	Events         *activity.Bus
	Collect        *collect.Service
	Transport      *discovery.Transport
	RequireDataset func(context.Context, string) error
	AttachAssets   func(context.Context, string, []string) (int, error)
	PublishDataset func(datasetID, reason string)
	RequestFor     func(context.Context, string) (discovery.Request, error)
	DanbooruBrowse func(context.Context, discovery.Request, discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error)
	EnrichEH       func(context.Context, map[string]any, scheduler.Policy, string, float64) (map[string]any, error)

	// Optional test/override hooks:
	DanbooruCollection func(ctx context.Context, req discovery.Request, kind, ref string) (DanbooruCollectionMeta, error)
	WalkNative         func(ctx context.Context, req discovery.Request, targetURL string, limit int, yield func(nativesites.Item) error) error
	SignMedia          func(site, raw string, crop *[4]int) string
	DanbooruLocal      func(ctx context.Context, datasetID string, postIDs []string) (map[string]string, map[string]bool, error)
	DatasetSourceKeys  func(ctx context.Context, datasetID string) (map[string]bool, error)
	SubmitCollect      func(ctx context.Context, datasetID string, req collect.SubmitRequest, key string) (*collect.SubmitResponse, error)
	NativeImageAssets  func(ctx context.Context, datasetID, site string, workIDs []string) (map[gallerycatalog.NativeImageKey]string, error)
}

type activeDatasetCheck struct {
	jobID          string
	cancel         context.CancelFunc
	done           chan struct{}
	sources        map[string]activeSourceCheck // protected by Service.mu
	pending        []Subscription               // fetch_now requests received during this job
	discardPending bool
}

type activeSourceCheck struct {
	revision int64
	cancel   context.CancelFunc
	done     chan struct{}
}

// Service manages dataset living subscriptions, incremental update checks,
// inbox review workflows, and crawl-batch settlement reconciliation.
type Service struct {
	deps       Dependencies
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	collectMu  sync.Mutex
	stopping   bool
	activeJobs map[string]*activeDatasetCheck
	sites      map[string]*siteChecks
	workers    chan struct{}
	wg         sync.WaitGroup
}

// New constructs a subscriptions Service. Call Start() during runtime startup
// and Stop() during shutdown.
func New(parent context.Context, deps Dependencies) (*Service, error) {
	if deps.Store == nil {
		return nil, errors.New("subscriptions: Store is required")
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &Service{
		deps:       deps,
		ctx:        ctx,
		cancel:     cancel,
		activeJobs: make(map[string]*activeDatasetCheck),
		sites:      make(map[string]*siteChecks),
		workers:    make(chan struct{}, MaxCrossSiteWorkers),
	}, nil
}

// Start cleans up interrupted runs and reconciles any queued inbox items whose
// crawl batches already reached a terminal state.
func (s *Service) Start() error {
	if err := s.failRunningRunsOnStartup(s.ctx); err != nil {
		return err
	}
	if err := s.ReconcileAllQueued(s.ctx); err != nil {
		return err
	}
	return s.checkOverdueOnStartup()
}

// Stop cancels all in-flight checks and waits for them to drain.
func (s *Service) Stop() error {
	s.mu.Lock()
	s.stopping = true
	s.cancel()
	for _, job := range s.activeJobs {
		job.discardPending = true
		job.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

// CancelForDeletion cancels and drains any active check job belonging to a
// dataset transitioning to deletion before CASCADE deletes its subscription rows.
func (s *Service) CancelForDeletion(ctx context.Context, datasetID string) error {
	s.mu.Lock()
	job := s.activeJobs[datasetID]
	if job != nil {
		job.discardPending = true
		job.cancel()
	}
	s.mu.Unlock()
	if job == nil {
		return nil
	}
	select {
	case <-job.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) activeSource(datasetID, subID string) (activeSourceCheck, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.activeJobs[datasetID]; job != nil {
		check, ok := job.sources[subID]
		return check, ok
	}
	return activeSourceCheck{}, false
}

func (s *Service) activeJobIDFor(datasetID string) *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.activeJobs[datasetID]; job != nil {
		id := job.jobID
		return &id
	}
	return nil
}

func (s *Service) publishSubscriptionsUpdated(datasetID, subID, reason string) {
	if s.deps.Events == nil {
		return
	}
	payload := map[string]any{
		"dataset_id": datasetID,
		"reason":     reason,
	}
	if subID != "" {
		payload["subscription_id"] = subID
	}
	_, _ = s.deps.Events.Publish("dataset.subscriptions.updated", payload)
}

func (s *Service) requireDataset(ctx context.Context, datasetID string) error {
	if s.deps.RequireDataset != nil {
		return s.deps.RequireDataset(ctx, datasetID)
	}
	row, err := s.deps.Store.QueryRow(ctx, `SELECT id FROM datasets WHERE id=? AND lifecycle_state='active'`, datasetID)
	if err != nil {
		return err
	}
	if row == nil {
		return problem(404, "dataset_not_found", "数据集不存在")
	}
	return nil
}

// --- Adapter dispatch helpers (production defaults + test hook overrides) ---

func (s *Service) requestFor(ctx context.Context, site string) (discovery.Request, error) {
	if s.deps.RequestFor != nil {
		return s.deps.RequestFor(ctx, site)
	}
	return discovery.Request{Site: site, TimeoutSeconds: 60}, nil
}

func (s *Service) danbooruBrowse(ctx context.Context, req discovery.Request, opt discovery.DanbooruBrowseOptions) (*discovery.DanbooruBrowsePage, error) {
	if s.deps.DanbooruBrowse == nil {
		return nil, problem(503, "danbooru_unavailable", "Danbooru 服务尚未就绪")
	}
	return s.deps.DanbooruBrowse(ctx, req, opt)
}

func (s *Service) danbooruCollection(ctx context.Context, req discovery.Request, kind, ref string) (DanbooruCollectionMeta, error) {
	if s.deps.DanbooruCollection != nil {
		return s.deps.DanbooruCollection(ctx, req, kind, ref)
	}
	return s.defaultDanbooruCollection(ctx, req, kind, ref)
}

func (s *Service) walkNative(ctx context.Context, req discovery.Request, targetURL string, limit int, yield func(nativesites.Item) error) error {
	if s.deps.WalkNative != nil {
		return s.deps.WalkNative(ctx, req, targetURL, limit, yield)
	}
	return s.defaultWalkNative(ctx, req, targetURL, limit, yield)
}

func (s *Service) signMedia(site, raw string, crop *[4]int) string {
	if raw == "" {
		return ""
	}
	if s.deps.SignMedia != nil {
		return s.deps.SignMedia(site, raw, crop)
	}
	if s.deps.Collect != nil {
		return s.deps.Collect.SignMedia(site, raw, crop)
	}
	return ""
}

func (s *Service) danbooruLocalAssets(ctx context.Context, datasetID string, postIDs []string) (map[string]string, map[string]bool, error) {
	if len(postIDs) == 0 {
		return map[string]string{}, map[string]bool{}, nil
	}
	if s.deps.DanbooruLocal != nil {
		return s.deps.DanbooruLocal(ctx, datasetID, postIDs)
	}
	if s.deps.Collect != nil {
		return s.deps.Collect.DanbooruLocalAssets(ctx, datasetID, postIDs)
	}
	return map[string]string{}, map[string]bool{}, nil
}

func (s *Service) datasetSourceKeys(ctx context.Context, datasetID string) (map[string]bool, error) {
	if s.deps.DatasetSourceKeys != nil {
		return s.deps.DatasetSourceKeys(ctx, datasetID)
	}
	if s.deps.Collect != nil {
		return s.deps.Collect.DatasetSourceKeys(ctx, datasetID)
	}
	return map[string]bool{}, nil
}

func (s *Service) nativeImageAssets(ctx context.Context, datasetID, site string, workIDs []string) (map[gallerycatalog.NativeImageKey]string, error) {
	if len(workIDs) == 0 {
		return map[gallerycatalog.NativeImageKey]string{}, nil
	}
	if s.deps.NativeImageAssets != nil {
		return s.deps.NativeImageAssets(ctx, datasetID, site, workIDs)
	}
	return datasets.NativeImageAssets(ctx, s.deps.Store, datasetID, site, workIDs)
}

func (s *Service) submitCollect(ctx context.Context, datasetID string, req collect.SubmitRequest, key string) (*collect.SubmitResponse, error) {
	if s.deps.SubmitCollect != nil {
		return s.deps.SubmitCollect(ctx, datasetID, req, key)
	}
	if s.deps.Collect == nil {
		return nil, problem(503, "collect_unavailable", "采集服务尚未就绪")
	}
	return s.deps.Collect.SubmitInbox(ctx, datasetID, req, key)
}

// --- CRUD API ---

// List returns all subscriptions for a dataset together with summary counts.
func (s *Service) List(ctx context.Context, datasetID string) (ListSubscriptionsResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return ListSubscriptionsResponse{}, err
	}
	items, err := s.listSubscriptions(ctx, datasetID)
	if err != nil {
		return ListSubscriptionsResponse{}, err
	}
	startup, err := s.deps.Store.QueryRow(ctx, `SELECT dataset_id FROM dataset_subscription_startup WHERE dataset_id=?`, datasetID)
	if err != nil {
		return ListSubscriptionsResponse{}, err
	}
	summary := SubscriptionSummary{
		Total:       len(items),
		ActiveJobID: s.activeJobIDFor(datasetID),
		AutoCheck:   startup != nil,
	}
	for _, it := range items {
		if it.Enabled {
			summary.Enabled++
		}
		summary.PendingItems += it.PendingCount
		summary.QueuedItems += it.QueuedCount
	}
	return ListSubscriptionsResponse{
		Items:   items,
		Summary: summary,
	}, nil
}

// Create subscribes one or more living sources to a dataset with silent baseline setup.
func (s *Service) Create(ctx context.Context, datasetID string, req CreateSubscriptionsRequest) (CreateSubscriptionsResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return CreateSubscriptionsResponse{}, err
	}
	if len(req.Sources) < 1 || len(req.Sources) > MaxCreateSources {
		return CreateSubscriptionsResponse{}, problem(422, "validation_error", fmt.Sprintf("sources 必须包含 1 到 %d 项", MaxCreateSources))
	}

	type prepared struct {
		norm         NormalizedSource
		entityTag    string
		checkLimit   int
		initBaseline string
		seedHeads    []string
		seedUpdated  string
		seedMembers  []string
	}

	seenKeys := map[string]bool{}
	plan := make([]prepared, 0, len(req.Sources))
	skippedKeys := []string{}

	for _, entry := range req.Sources {
		norm, err := NormalizeSource(entry.Source, entry.Label)
		if err != nil {
			return CreateSubscriptionsResponse{}, err
		}
		limit, err := normalizeCheckLimit(entry.CheckLimit)
		if err != nil {
			return CreateSubscriptionsResponse{}, err
		}
		entityTag := strings.TrimSpace(entry.EntityTag)
		if utf8.RuneCountInString(entityTag) > 120 {
			return CreateSubscriptionsResponse{}, problem(422, "validation_error", "entity_tag 长度不能超过 120 个字符")
		}

		initMode := strings.TrimSpace(entry.InitBaseline)
		hasSeeds := len(entry.SeedHeadIDs) > 0 || strings.TrimSpace(entry.SeedUpdatedAt) != "" || len(entry.SeedMemberIDs) > 0
		if initMode == "" {
			if hasSeeds {
				initMode = "from_head"
			} else {
				initMode = "fetch_now"
			}
		}
		switch initMode {
		case "from_head", "fetch_now", "defer":
		default:
			return CreateSubscriptionsResponse{}, problem(422, "validation_error", "init_baseline 必须为 from_head、fetch_now 或 defer")
		}

		// A ranked preview does not describe the head of an ID-ordered feed.
		if initMode == "from_head" && norm.Site == "danbooru" && norm.Kind == "search" {
			for _, term := range strings.Fields(norm.Spec.Query) {
				term = strings.ToLower(term)
				if strings.HasPrefix(term, "order:") && term != "order:id_desc" {
					initMode = "fetch_now"
					break
				}
			}
		}
		if seenKeys[norm.CanonicalKey] {
			if req.SkipExisting {
				if !slices.Contains(skippedKeys, norm.CanonicalKey) {
					skippedKeys = append(skippedKeys, norm.CanonicalKey)
				}
				continue
			}
			return CreateSubscriptionsResponse{}, problem(409, "subscription_conflict", "请求中包含重复的订阅图源: "+norm.Label)
		}
		existing, err := s.getSubscriptionByKey(ctx, datasetID, norm.CanonicalKey)
		if err != nil {
			return CreateSubscriptionsResponse{}, err
		}
		if existing != nil {
			if req.SkipExisting {
				skippedKeys = append(skippedKeys, norm.CanonicalKey)
				continue
			}
			return CreateSubscriptionsResponse{}, problem(409, "subscription_conflict", "该数据集已订阅相同图源: "+norm.Label)
		}
		seenKeys[norm.CanonicalKey] = true
		plan = append(plan, prepared{
			norm:         norm,
			entityTag:    entityTag,
			checkLimit:   limit,
			initBaseline: initMode,
			seedHeads:    cleanIDList(entry.SeedHeadIDs, MaxHeadAnchors),
			seedUpdated:  strings.TrimSpace(entry.SeedUpdatedAt),
			seedMembers:  cleanIDList(entry.SeedMemberIDs, 0),
		})
	}

	created := make([]Subscription, 0, len(plan))
	var baselines []Subscription
	defer func() {
		// Even if a later insert fails or the request disconnects, every
		// committed fetch_now source still gets its baseline.
		if len(baselines) > 0 {
			s.mu.Lock()
			if active := s.activeJobs[datasetID]; active != nil {
				active.pending = append(active.pending, baselines...)
			} else if !s.stopping {
				s.startCheckLocked(datasetID, baselines, "baseline")
			}
			s.mu.Unlock()
		}
		if len(created) > 0 {
			s.publishSubscriptionsUpdated(datasetID, "", "updated")
		}
	}()
	now := nowTS()
	for _, p := range plan {
		sub := Subscription{
			ID:              uuid.NewString(),
			DatasetID:       datasetID,
			CanonicalKey:    p.norm.CanonicalKey,
			Site:            p.norm.Site,
			Kind:            p.norm.Kind,
			Label:           p.norm.Label,
			Badge:           p.norm.Spec.Badge,
			Source:          p.norm.Spec,
			EntityTag:       p.entityTag,
			Enabled:         true,
			BaselineState:   "uninitialized",
			LastCheckStatus: "never",
			CheckLimit:      p.checkLimit,
			CreatedAt:       now,
			UpdatedAt:       now,
			headAnchors:     []string{},
			memberIDs:       []string{},
		}

		if p.initBaseline == "from_head" {
			applySeedBaseline(&sub, p.seedHeads, p.seedUpdated, p.seedMembers, now)
		}

		if err := s.insertSubscription(ctx, sub); err != nil {
			var own *Error
			if errors.As(err, &own) && own.Code == "subscription_conflict" && req.SkipExisting {
				skippedKeys = append(skippedKeys, sub.CanonicalKey)
				continue
			}
			return CreateSubscriptionsResponse{}, err
		}

		if p.initBaseline == "fetch_now" {
			baselines = append(baselines, sub)
		}
		created = append(created, sub)
	}

	return CreateSubscriptionsResponse{
		Created:     created,
		SkippedKeys: skippedKeys,
	}, nil
}

func applySeedBaseline(sub *Subscription, seedHeads []string, seedUpdated string, seedMembers []string, now float64) {
	if sub.Site == "danbooru" && (sub.Kind == "pool" || sub.Kind == "favorite_group") {
		if len(seedMembers) > 0 || seedUpdated != "" {
			sub.collectionUpdatedAt = seedUpdated
			sub.memberIDs = seedMembers
			sub.BaselineState = "ready"
			sub.LastCheckStatus = "ok"
			sub.LastCheckedAt = &now
			sub.LastSuccessAt = &now
		}
		return
	}
	if len(seedHeads) == 0 {
		return
	}
	sub.headAnchors = seedHeads
	if usesNumericWatermark(sub.Site, sub.Kind) {
		var maxID string
		for _, id := range seedHeads {
			maxID = maxUint64Str(maxID, id)
		}
		sub.watermarkID = maxID
	}
	sub.BaselineState = "ready"
	sub.LastCheckStatus = "ok"
	sub.LastCheckedAt = &now
	sub.LastSuccessAt = &now
}

func usesNumericWatermark(site, kind string) bool {
	switch site {
	case "danbooru":
		return kind == "search"
	case "pixiv":
		return kind == "timeline" || kind == "search"
	case "twitter":
		return kind == "timeline"
	case "exhentai":
		return kind == "eh_search"
	default:
		return false
	}
}

// Update modifies subscription metadata or source parameters. Changing query/URL
// recomputes canonical_key and resets the baseline to needs_rebaseline.
func (s *Service) Update(ctx context.Context, datasetID, subID string, req UpdateSubscriptionRequest) (Subscription, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return Subscription{}, err
	}
	if req.Label != nil {
		trimmed := strings.TrimSpace(*req.Label)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > 120 {
			return Subscription{}, problem(422, "validation_error", "订阅名称不能为空且不能超过 120 个字符")
		}
	}
	if req.CheckLimit != nil {
		limit, err := normalizeCheckLimit(*req.CheckLimit)
		if err != nil {
			return Subscription{}, err
		}
		req.CheckLimit = &limit
	}
	var renormalized *NormalizedSource
	if req.Source != nil {
		labelOverride := ""
		if req.Label != nil {
			labelOverride = *req.Label
		}
		norm, err := NormalizeSource(*req.Source, labelOverride)
		if err != nil {
			return Subscription{}, err
		}
		renormalized = &norm
	}
	updated, err := s.updateSubscriptionRow(ctx, datasetID, subID, req, renormalized)
	if err != nil {
		return Subscription{}, err
	}
	if renormalized != nil {
		if check, ok := s.activeSource(datasetID, subID); ok && check.revision < updated.checkRevision {
			check.cancel()
		}
	}
	s.publishSubscriptionsUpdated(datasetID, subID, "updated")
	return *updated, nil
}

// Delete removes a subscription after stopping any active check for it.
// Never deletes any dataset roots or disk files.
func (s *Service) Delete(ctx context.Context, datasetID, subID string) error {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return err
	}
	if check, ok := s.activeSource(datasetID, subID); ok {
		check.cancel()
		select {
		case <-check.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := s.deleteSubscriptionRow(ctx, datasetID, subID); err != nil {
		return err
	}
	s.publishSubscriptionsUpdated(datasetID, subID, "updated")
	return nil
}

// ListRuns returns recent check run records for a subscription.
func (s *Service) ListRuns(ctx context.Context, datasetID, subID string, limit int) (ListRunsResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return ListRunsResponse{}, err
	}
	if _, err := s.getSubscription(ctx, datasetID, subID); err != nil {
		return ListRunsResponse{}, err
	}
	if limit == 0 {
		limit = DefaultRunsLimit
	}
	if limit < 1 || limit > MaxRunsLimit {
		return ListRunsResponse{}, problem(422, "validation_error", fmt.Sprintf("limit 必须在 1 到 %d 之间", MaxRunsLimit))
	}
	items, err := s.listRuns(ctx, datasetID, subID, limit)
	if err != nil {
		return ListRunsResponse{}, err
	}
	return ListRunsResponse{Items: items}, nil
}

// --- Async Incremental Checks ---

// StartCheck starts an asynchronous check job for selected or all enabled
// subscriptions in a dataset. Same-site subscriptions run serially; distinct
// sites run concurrently up to MaxCrossSiteWorkers.
func (s *Service) StartCheck(ctx context.Context, datasetID string, req StartCheckRequest) (StartCheckResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return StartCheckResponse{}, err
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "incremental"
	}
	switch mode {
	case "incremental", "resume", "rebaseline":
	default:
		return StartCheckResponse{}, problem(422, "validation_error", "mode 必须为 incremental、resume 或 rebaseline")
	}

	var targets []Subscription
	if len(req.SubscriptionIDs) > 0 {
		seen := map[string]bool{}
		for _, rawID := range req.SubscriptionIDs {
			id := strings.TrimSpace(rawID)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			sub, err := s.getSubscription(ctx, datasetID, id)
			if err != nil {
				return StartCheckResponse{}, err
			}
			targets = append(targets, *sub)
		}
	} else {
		all, err := s.listSubscriptions(ctx, datasetID)
		if err != nil {
			return StartCheckResponse{}, err
		}
		for _, sub := range all {
			if sub.Enabled {
				targets = append(targets, sub)
			}
		}
	}
	if len(targets) == 0 {
		return StartCheckResponse{}, problem(422, "validation_error", "没有可检查的订阅源")
	}

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return StartCheckResponse{}, problem(409, "service_stopping", "后端正在关闭")
	}
	if existing := s.activeJobs[datasetID]; existing != nil {
		activeID := existing.jobID
		s.mu.Unlock()
		return StartCheckResponse{}, problem(409, "subscription_check_active", "该数据集已有正在进行的订阅检查任务", map[string]any{"job_id": activeID})
	}

	defer s.mu.Unlock()
	return s.startCheckLocked(datasetID, targets, mode), nil
}

func (s *Service) startCheckLocked(datasetID string, targets []Subscription, mode string) StartCheckResponse {
	jobID := "subscription.check:" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	jobCtx, jobCancel := context.WithCancel(s.ctx)
	active := &activeDatasetCheck{
		jobID:   jobID,
		cancel:  jobCancel,
		done:    make(chan struct{}),
		sources: make(map[string]activeSourceCheck),
	}
	s.activeJobs[datasetID] = active
	s.wg.Add(1)

	subIDs := make([]string, len(targets))
	for i, t := range targets {
		subIDs[i] = t.ID
	}

	total := len(targets)
	zero := 0
	if s.deps.Jobs != nil {
		_, _ = s.deps.Jobs.Start("subscription.check", fmt.Sprintf("检查 %d 个订阅源更新", total), activity.StartOptions{
			ID:      jobID,
			Status:  activity.StatusRunning,
			Current: &zero,
			Total:   &total,
			Message: "正在检查订阅更新…",
			Ref: map[string]string{
				"dataset_id": datasetID,
				"route":      "/datasets/" + datasetID + "/collect/subscriptions",
			},
		})
	}

	go s.executeCheckJob(jobCtx, datasetID, active, targets, mode)
	return StartCheckResponse{
		JobID:           jobID,
		SubscriptionIDs: subIDs,
	}
}

func (s *Service) executeCheckJob(jobCtx context.Context, datasetID string, active *activeDatasetCheck, targets []Subscription, mode string) {
	defer func() {
		s.mu.Lock()
		delete(s.activeJobs, datasetID)
		if len(active.pending) > 0 && !s.stopping && s.ctx.Err() == nil && !active.discardPending {
			s.startCheckLocked(datasetID, active.pending, "baseline")
		}
		s.mu.Unlock()
		s.publishSubscriptionsUpdated(datasetID, "", "checked")
		active.cancel()
		close(active.done)
		s.wg.Done()
	}()

	// Group by site: same-site serial, cross-site max MaxCrossSiteWorkers concurrent.
	bySite := map[string][]Subscription{}
	siteOrder := []string{}
	for _, sub := range targets {
		if _, exists := bySite[sub.Site]; !exists {
			siteOrder = append(siteOrder, sub.Site)
		}
		bySite[sub.Site] = append(bySite[sub.Site], sub)
	}

	var doneCount atomic.Int64
	var newCount atomic.Int64
	var failCount atomic.Int64
	var skippedCount atomic.Int64
	var limitedCount atomic.Int64
	total := len(targets)

	var wg sync.WaitGroup

	for _, site := range siteOrder {
		subs := bySite[site]
		s.mu.Lock()
		gate := s.sites[site]
		if gate == nil {
			gate = &siteChecks{busy: make(chan struct{}, 1)}
			s.sites[site] = gate
		}
		s.mu.Unlock()
		wg.Add(1)
		go func(siteSubs []Subscription) {
			defer wg.Done()
			select {
			case gate.busy <- struct{}{}:
				defer func() { <-gate.busy }()
			case <-jobCtx.Done():
				return
			}
			select {
			case s.workers <- struct{}{}:
				defer func() { <-s.workers }()
			case <-jobCtx.Done():
				return
			}
			for _, sub := range siteSubs {
				if jobCtx.Err() != nil {
					return
				}
				if mode == "startup" {
					if gate.blocked {
						done := int(doneCount.Add(1))
						skipped := int(skippedCount.Add(1))
						added := int(newCount.Load())
						if s.deps.Jobs != nil {
							msg := fmt.Sprintf("已完成 %d/%d 个订阅源，发现 %d 项新内容（%d 个因站点冷却或需鉴权跳过）", done, total, added, skipped)
							_, _ = s.deps.Jobs.Update(active.jobID, activity.UpdateOptions{
								Current: &done,
								Total:   &total,
								Message: &msg,
							})
						}
						continue
					}
					if wait := time.Until(gate.next); wait > 0 {
						select {
						case <-time.After(wait):
						case <-jobCtx.Done():
							return
						}
					}
				}
				subCtx, subCancel := context.WithCancel(jobCtx)
				subDone := make(chan struct{})
				s.mu.Lock()
				active.sources[sub.ID] = activeSourceCheck{revision: sub.checkRevision, cancel: subCancel, done: subDone}
				s.mu.Unlock()

				out := s.runSubscriptionCheck(subCtx, sub, mode)
				gate.next = time.Now().Add(time.Second)
				gate.blocked = out.Status == "rate_limited" || out.Status == "auth_required"

				subCancel()
				close(subDone)
				s.mu.Lock()
				delete(active.sources, sub.ID)
				s.mu.Unlock()

				done := int(doneCount.Add(1))
				added := int(newCount.Add(int64(out.NewPending)))
				if out.Run.ErrorCode == "check_limit_reached" {
					limitedCount.Add(1)
				} else if out.Status != "ok" {
					failCount.Add(1)
				}
				if s.deps.Jobs != nil {
					msg := fmt.Sprintf("已完成 %d/%d 个订阅源，发现 %d 项新内容", done, total, added)
					if skipped := int(skippedCount.Load()); skipped > 0 {
						msg += fmt.Sprintf("（%d 个因站点冷却或需鉴权跳过）", skipped)
					}
					_, _ = s.deps.Jobs.Update(active.jobID, activity.UpdateOptions{
						Current: &done,
						Total:   &total,
						Message: &msg,
					})
				}
				s.publishSubscriptionsUpdated(datasetID, sub.ID, "checked")
			}
		}(subs)
	}
	wg.Wait()

	finalDone := int(doneCount.Load())
	finalNew := int(newCount.Load())
	finalFailed := int(failCount.Load())
	finalSkipped := int(skippedCount.Load())
	if s.deps.Jobs != nil {
		status := activity.StatusSucceeded
		msg := fmt.Sprintf("检查完成：发现 %d 项新内容", finalNew)
		if jobCtx.Err() != nil {
			status = activity.StatusCancelled
			msg = fmt.Sprintf("检查已取消：已完成 %d/%d 个源，发现 %d 项新内容", finalDone, total, finalNew)
			if finalSkipped > 0 {
				msg += fmt.Sprintf("（%d 个因站点冷却或需鉴权跳过）", finalSkipped)
			}
		} else if finalFailed == total {
			status = activity.StatusFailed
			msg = fmt.Sprintf("检查失败：%d 个源出现错误", finalFailed)
		} else if finalSkipped == total {
			status = activity.StatusSucceeded
			msg = fmt.Sprintf("检查已跳过：%d 个源因站点冷却或需鉴权跳过", finalSkipped)
		} else if finalFailed > 0 && finalFailed+finalSkipped == total && finalNew == 0 {
			status = activity.StatusFailed
			msg = fmt.Sprintf("检查失败：%d 个源出现错误，%d 个源因站点冷却或需鉴权跳过", finalFailed, finalSkipped)
		} else if finalFailed > 0 && finalSkipped > 0 {
			msg = fmt.Sprintf("检查完成（%d 个源出错，%d 个源因站点冷却或需鉴权跳过）：发现 %d 项新内容", finalFailed, finalSkipped, finalNew)
		} else if finalFailed > 0 {
			msg = fmt.Sprintf("检查完成（%d 个源部分失败或需处理）：发现 %d 项新内容", finalFailed, finalNew)
		} else if finalSkipped > 0 {
			msg = fmt.Sprintf("检查完成（%d 个源因站点冷却或需鉴权跳过）：发现 %d 项新内容", finalSkipped, finalNew)
		}
		if n := limitedCount.Load(); n > 0 && jobCtx.Err() == nil {
			msg = fmt.Sprintf("本轮发现 %d 项新内容，%d 个源达到上限，需继续检查", finalNew, n)
			if finalFailed > 0 {
				msg += fmt.Sprintf("，%d 个源检查失败", finalFailed)
			}
			if finalSkipped > 0 {
				msg += fmt.Sprintf("，%d 个源因站点冷却或需鉴权跳过", finalSkipped)
			}
		}
		_, _ = s.deps.Jobs.Finish(active.jobID, activity.FinishOptions{
			Status:  status,
			Current: &finalDone,
			Total:   &total,
			Message: &msg,
		})
	}
}

// CancelCheck cancels the active subscription check job matching jobID.
func (s *Service) CancelCheck(ctx context.Context, datasetID, jobID string) (CancelCheckResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return CancelCheckResponse{}, err
	}
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return CancelCheckResponse{}, problem(422, "validation_error", "job_id 不能为空")
	}
	s.mu.Lock()
	job := s.activeJobs[datasetID]
	if job == nil || job.jobID != jobID {
		s.mu.Unlock()
		return CancelCheckResponse{}, problem(404, "subscription_check_not_found", "未找到对应的在途订阅检查任务")
	}
	job.cancel()
	s.mu.Unlock()
	return CancelCheckResponse{Cancelled: true, JobID: jobID}, nil
}

// --- Inbox Query, Local State Overlay & Dynamic Signing ---

// ListInbox returns paginated inbox items with live local_state and dynamically
// signed preview URLs.
func (s *Service) ListInbox(ctx context.Context, datasetID string, q InboxQuery) (ListInboxResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return ListInboxResponse{}, err
	}
	if q.Status != "" {
		switch q.Status {
		case "pending", "queued", "collected", "ignored":
		default:
			return ListInboxResponse{}, problem(422, "validation_error", "status 必须为 pending、queued、collected 或 ignored")
		}
	}
	items, nextCursor, total, counts, err := s.listInboxRows(ctx, datasetID, q)
	if err != nil {
		return ListInboxResponse{}, err
	}
	if err := s.overlayLocalState(ctx, datasetID, items); err != nil {
		return ListInboxResponse{}, err
	}
	for i := range items {
		items[i].PreviewURL = s.signMedia(items[i].Site, items[i].rawPreviewURL, items[i].previewCrop)
	}
	return ListInboxResponse{
		Items:      items,
		NextCursor: nextCursor,
		Total:      total,
		Counts:     counts,
	}, nil
}

type localResolution struct {
	state         string // none | in_library | in_dataset
	primaryAsset  string
	libraryAssets []string // all reusable library asset IDs for AttachAssets
}

func (s *Service) overlayLocalState(ctx context.Context, datasetID string, items []InboxItem) error {
	if len(items) == 0 {
		return nil
	}
	resolved, err := s.resolveLocalStates(ctx, datasetID, items, true)
	if err != nil {
		return err
	}
	for i := range items {
		if res, ok := resolved[items[i].ID]; ok {
			items[i].LocalState = res.state
			if res.primaryAsset != "" {
				assetCopy := res.primaryAsset
				items[i].LocalAssetID = &assetCopy
			}
		}
	}
	return nil
}

// Resolve each row against its own page requirements, even when multiple
// subscriptions discovered the same work at different times.
func (s *Service) resolveLocalStates(ctx context.Context, datasetID string, items []InboxItem, includeLibrary bool) (map[string]localResolution, error) {
	out := make(map[string]localResolution, len(items))
	if len(items) == 0 {
		return out, nil
	}
	bySite := map[string][]InboxItem{}
	for _, it := range items {
		bySite[it.Site] = append(bySite[it.Site], it)
	}
	sourceKeys, err := s.datasetSourceKeys(ctx, datasetID)
	if err != nil {
		return nil, err
	}

	if danItems := bySite["danbooru"]; len(danItems) > 0 {
		ids := make([]string, 0, len(danItems))
		seen := map[string]bool{}
		for _, it := range danItems {
			if !seen[it.WorkID] {
				seen[it.WorkID] = true
				ids = append(ids, it.WorkID)
			}
		}
		local, members, err := s.danbooruLocalAssets(ctx, datasetID, ids)
		if err != nil {
			return nil, err
		}
		for _, it := range danItems {
			if asset := local[it.WorkID]; asset != "" {
				if members[asset] {
					out[it.ID] = localResolution{state: "in_dataset", primaryAsset: asset}
				} else {
					out[it.ID] = localResolution{state: "in_library", primaryAsset: asset, libraryAssets: []string{asset}}
				}
			} else if key := crawls.SourceKeyFromURL(it.SourceURL); key != nil && sourceKeys[*key] {
				out[it.ID] = localResolution{state: "in_dataset"}
			}
		}
	}

	for _, site := range []string{"pixiv", "twitter", "pawchive", "exhentai"} {
		siteItems := bySite[site]
		if len(siteItems) == 0 {
			continue
		}
		ids := make([]string, 0, len(siteItems))
		seen := map[string]bool{}
		for _, it := range siteItems {
			if !seen[it.WorkID] {
				seen[it.WorkID] = true
				ids = append(ids, it.WorkID)
			}
		}
		nativeAssets, err := s.nativeImageAssets(ctx, datasetID, site, ids)
		if err != nil {
			return nil, err
		}
		pagesByWork := collect.NativeAssetsByWork(site, nativeAssets)
		var missingForLib []string
		for _, it := range siteItems {
			pages := pagesByWork[it.WorkID]
			if nativePagesComplete(it.MediaCount, it.imagePages, pages) {
				out[it.ID] = localResolution{state: "in_dataset", primaryAsset: pages[firstImagePage(it)]}
				continue
			}
			if it.MediaCount == 1 && (it.imagePages == nil || slices.Equal(it.imagePages, []int{1})) {
				if key := crawls.CandidateSourceKey(site, it.WorkID, it.CanonicalURL); key != nil && sourceKeys[*key] {
					out[it.ID] = localResolution{state: "in_dataset"}
					continue
				}
			}
			missingForLib = append(missingForLib, it.WorkID)
		}
		if !includeLibrary || len(missingForLib) == 0 {
			continue
		}
		libAssets, err := s.libraryProvenanceAssets(ctx, site, missingForLib)
		if err != nil {
			return nil, err
		}
		for _, it := range siteItems {
			if _, exists := out[it.ID]; exists {
				continue
			}
			if res, ok := resolveLibraryPages(it, pagesByWork[it.WorkID], libAssets[it.WorkID]); ok {
				out[it.ID] = res
			}
		}
	}
	return out, nil
}

func firstImagePage(it InboxItem) int {
	if len(it.imagePages) > 0 {
		return it.imagePages[0]
	}
	return 1
}

// A partially collected work can be completed from the library. Do not pin
// unrelated pages, duplicates of existing pages, or non-image media.
func resolveLibraryPages(it InboxItem, present, library map[int]string) (localResolution, bool) {
	if len(library) == 0 {
		return localResolution{}, false
	}
	available := make(map[int]string, len(library)+len(present))
	for page, asset := range library {
		available[page] = asset
	}
	for page, asset := range present {
		available[page] = asset
	}
	if !nativePagesComplete(it.MediaCount, it.imagePages, available) {
		return localResolution{}, false
	}
	var assets []string
	if it.imagePages == nil {
		for page := 1; page <= it.MediaCount; page++ {
			if present[page] == "" {
				assets = append(assets, library[page])
			}
		}
	} else {
		for _, page := range it.imagePages {
			if present[page] == "" {
				assets = append(assets, library[page])
			}
		}
	}
	if len(assets) == 0 {
		return localResolution{}, false
	}
	return localResolution{state: "in_library", primaryAsset: assets[0], libraryAssets: assets}, true
}

func (s *Service) libraryProvenanceAssets(ctx context.Context, site string, workIDs []string) (map[string]map[int]string, error) {
	out := map[string]map[int]string{}
	if len(workIDs) == 0 || s.deps.Store == nil {
		return out, nil
	}
	uniq := cleanIDList(workIDs, 0)
	args := make([]any, 0, len(uniq)+1)
	args = append(args, site)
	for _, id := range uniq {
		args = append(args, id)
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(uniq)), ",")
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT p.work_id, p.page, a.id AS asset_id
		FROM gallery_asset_provenance p
		JOIN gallery_assets a ON a.id=p.asset_id
		JOIN gallery_sources s ON s.id=a.source_id
		WHERE p.site=? AND p.work_id IN (`+placeholders+`)
		  AND a.lifecycle_state='active' AND a.read_state='ok' AND a.dedup_visibility!='excluded'
		  AND s.availability='available'
		ORDER BY p.work_id, p.page, a.id`, args...)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	assetIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		assetIDs = append(assetIDs, rowStr(r, "asset_id"))
	}
	live := map[string]bool{}
	for chunk := range slices.Chunk(assetIDs, 1000) {
		valid, err := datasets.LiveCollectionAssets(ctx, s.deps.Store, chunk)
		if err != nil {
			return nil, err
		}
		for id, ok := range valid {
			live[id] = ok
		}
	}
	for _, r := range rows {
		aid := rowStr(r, "asset_id")
		if !live[aid] {
			continue
		}
		wid := rowStr(r, "work_id")
		page := rowInt(r, "page")
		if page < 1 {
			continue
		}
		if out[wid] == nil {
			out[wid] = map[int]string{}
		}
		if out[wid][page] == "" {
			out[wid][page] = aid
		}
	}
	return out, nil
}

// --- Inbox Actions: Collect & Decision ---

// CollectInbox durably reserves pending works before any downstream mutation.
// Replaying a request resumes its original plan rather than reclassifying assets.
func (s *Service) CollectInbox(ctx context.Context, datasetID string, req CollectInboxRequest, idempotencyKey string) (CollectInboxResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return CollectInboxResponse{}, err
	}
	key := strings.TrimSpace(idempotencyKey)
	if key == "" || utf8.RuneCountInString(key) > 200 {
		return CollectInboxResponse{}, problem(422, "invalid_idempotency_key", "请提供有效的 Idempotency-Key")
	}
	itemIDs := cleanIDList(req.ItemIDs, MaxCollectInboxItems+1)
	if len(itemIDs) < 1 || len(itemIDs) > MaxCollectInboxItems {
		return CollectInboxResponse{}, problem(422, "validation_error", fmt.Sprintf("item_ids 必须包含 1 到 %d 项", MaxCollectInboxItems))
	}

	s.collectMu.Lock()
	defer s.collectMu.Unlock()

	dbKey := inboxKeyPrefix + key
	encodedReq, err := json.Marshal(CollectInboxRequest{ItemIDs: itemIDs})
	if err != nil {
		return CollectInboxResponse{}, err
	}
	saved, err := s.deps.Store.QueryRow(ctx, `SELECT tokens_json,plan_json,result_json FROM danbooru_collect_requests WHERE dataset_id=? AND request_key=?`, datasetID, dbKey)
	if err != nil {
		return CollectInboxResponse{}, err
	}
	if saved != nil {
		if rowStr(saved, "tokens_json") != string(encodedReq) {
			return CollectInboxResponse{}, problem(409, "idempotency_conflict", "此 Idempotency-Key 已用于其他待审项集合")
		}
		if raw := rowStr(saved, "result_json"); raw != "" {
			var cached CollectInboxResponse
			if err := json.Unmarshal([]byte(raw), &cached); err != nil {
				return CollectInboxResponse{}, err
			}
			return cached, s.reconcileSubmittedBatch(ctx, cached.BatchID)
		}
		if raw := rowStr(saved, "plan_json"); raw != "{}" {
			return s.resumeInboxPlan(ctx, datasetID, dbKey, raw)
		}
	}
	// A restarted client may have lost its request key. Finish any previous
	// receipt before deciding which of its works are still pending.
	if err := s.recoverInboxPlans(ctx, datasetID); err != nil {
		return CollectInboxResponse{}, err
	}
	plan, err := s.prepareInboxPlan(ctx, datasetID, itemIDs)
	if err != nil {
		return CollectInboxResponse{}, err
	}
	err = s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		return claimInboxPlan(ctx, tx, datasetID, dbKey, string(encodedReq), plan)
	})
	if err != nil {
		return CollectInboxResponse{}, err
	}
	return s.executeInboxPlan(ctx, datasetID, dbKey, plan)
}

func buildCollectSubmitRequest(items []InboxItem) collect.SubmitRequest {
	bySite := map[string][]InboxItem{}
	for _, it := range items {
		bySite[it.Site] = append(bySite[it.Site], it)
	}
	sources := make([]collect.SubmitSource, 0, len(bySite))
	for _, site := range []string{"danbooru", "pixiv", "twitter", "pawchive"} {
		list := bySite[site]
		if len(list) == 0 {
			continue
		}
		subItems := make([]collect.SubmitItem, 0, len(list))
		for _, it := range list {
			subItems = append(subItems, collect.SubmitItem{
				ID:         it.WorkID,
				URL:        it.CanonicalURL,
				Title:      it.Title,
				SourceURL:  it.SourceURL,
				FileExt:    it.FileExt,
				MediaCount: max(1, it.MediaCount),
			})
		}
		kind := "timeline"
		if site == "danbooru" {
			kind = "search"
		}
		sources = append(sources, collect.SubmitSource{
			Source: collect.SourceSpec{
				Site:  site,
				Kind:  kind,
				Label: "订阅待审箱",
			},
			Range: collect.SubmitRange{
				Mode:  "explicit",
				Items: subItems,
			},
		})
	}
	for _, it := range bySite["exhentai"] {
		total := max(1, it.MediaCount)
		sources = append(sources, collect.SubmitSource{
			Source: collect.SourceSpec{
				Site:     "exhentai",
				Kind:     "eh_gallery",
				Label:    it.Title,
				URL:      it.CanonicalURL,
				Total:    &total,
				UnitKind: "page",
			},
			Range: collect.SubmitRange{
				Mode: "all",
			},
		})
	}
	return collect.SubmitRequest{Sources: sources}
}

// DecideInbox ignores or restores selected inbox items.
func (s *Service) DecideInbox(ctx context.Context, datasetID string, req InboxDecisionRequest) (InboxDecisionResponse, error) {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return InboxDecisionResponse{}, err
	}
	if req.Action != "ignore" && req.Action != "restore" {
		return InboxDecisionResponse{}, problem(422, "validation_error", "action 必须为 ignore 或 restore")
	}
	itemIDs := cleanIDList(req.ItemIDs, MaxDecisionItems+1)
	if len(itemIDs) < 1 || len(itemIDs) > MaxDecisionItems {
		return InboxDecisionResponse{}, problem(422, "validation_error", fmt.Sprintf("item_ids 必须包含 1 到 %d 项", MaxDecisionItems))
	}
	changed, ids, err := s.applyInboxDecision(ctx, datasetID, itemIDs, req.Action)
	if err != nil {
		return InboxDecisionResponse{}, err
	}
	if changed > 0 {
		s.publishSubscriptionsUpdated(datasetID, "", "inbox_changed")
	}
	return InboxDecisionResponse{ChangedCount: changed, ItemIDs: ids}, nil
}

// --- Crawl Batch Settlement & Scan Reconciliation ---

// Completion can race ahead of the queue linkage. Recheck after committing it;
// never hold a transaction or acquire collectMu in a batch/scan callback.
func (s *Service) reconcileSubmittedBatch(ctx context.Context, batchID *string) error {
	if batchID == nil {
		return nil
	}
	return s.OnBatchSettled(ctx, *batchID)
}

// OnBatchSettled waits for both terminal crawl state and a covering scan.
func (s *Service) OnBatchSettled(ctx context.Context, batchID string) error {
	if strings.TrimSpace(batchID) == "" {
		return nil
	}
	items, err := s.listQueuedItemsForBatch(ctx, batchID)
	if err != nil || len(items) == 0 {
		return err
	}
	byDataset := map[string][]InboxItem{}
	for _, it := range items {
		byDataset[it.DatasetID] = append(byDataset[it.DatasetID], it)
	}
	for datasetID, group := range byDataset {
		batch, err := s.deps.Store.QueryRow(ctx, `SELECT b.status,b.finished_at,dc.state,
			s.id AS source_id,s.last_scanned_at
			FROM crawl_batches b
			LEFT JOIN dataset_crawls dc ON dc.batch_id=b.id AND dc.dataset_id=?
			LEFT JOIN dataset_roots r ON r.id=dc.root_id AND r.dataset_id=dc.dataset_id
			LEFT JOIN gallery_sources dedicated ON dedicated.batch_id=b.id
			LEFT JOIN gallery_sources s ON s.id=COALESCE(r.source_id,dedicated.id)
			WHERE b.id=?`, datasetID, batchID)
		if err != nil {
			return err
		}
		if batch != nil {
			switch rowStr(batch, "status") {
			case "succeeded", "completed_with_errors", "cancelled":
			default:
				continue
			}
			// Pending means the output root has not been resolved yet. The scan
			// timestamp denotes the filesystem snapshot, not commit time.
			if rowStr(batch, "state") == "pending" {
				continue
			}
			if rowStr(batch, "state") != "failed" && rowStr(batch, "source_id") != "" {
				last := rowOptFloat(batch, "last_scanned_at")
				if last == nil || *last < rowFloat(batch, "finished_at") {
					continue
				}
			}
		}
		resolved, err := s.resolveLocalStates(ctx, datasetID, group, false)
		if err != nil {
			return err
		}
		var collected, reverted []string
		for _, it := range group {
			if resolved[it.ID].state == "in_dataset" {
				collected = append(collected, it.ID)
			} else {
				reverted = append(reverted, it.ID)
			}
		}
		if err := s.reconcileQueuedItems(ctx, batchID, batch, collected, reverted); err != nil {
			return err
		}
		s.publishSubscriptionsUpdated(datasetID, "", "inbox_changed")
	}
	return nil
}

// OnScanCommitted checks both dedicated batch galleries and nested crawl roots.
func (s *Service) OnScanCommitted(ctx context.Context, sourceID string) error {
	if strings.TrimSpace(sourceID) == "" {
		return nil
	}
	rows, err := s.deps.Store.QueryRows(ctx, `SELECT DISTINCT i.crawl_batch_id
		FROM dataset_subscription_items i
		LEFT JOIN dataset_crawls c ON c.dataset_id=i.dataset_id AND c.batch_id=i.crawl_batch_id
		LEFT JOIN dataset_roots r ON r.id=c.root_id AND r.dataset_id=c.dataset_id
		WHERE i.status='queued' AND (r.source_id=?
		 OR i.crawl_batch_id IN (SELECT batch_id FROM gallery_sources WHERE id=?))`, sourceID, sourceID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := s.OnBatchSettled(ctx, rowStr(r, "crawl_batch_id")); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileAllQueued recovers interrupted submissions before settling batches.
func (s *Service) ReconcileAllQueued(ctx context.Context) error {
	s.collectMu.Lock()
	err := s.recoverInboxPlans(ctx, "")
	s.collectMu.Unlock()
	if err != nil {
		return err
	}
	batches, err := s.listAllQueuedBatches(ctx)
	if err != nil {
		return err
	}
	for _, bid := range batches {
		if err := s.OnBatchSettled(ctx, bid); err != nil {
			return err
		}
	}
	return nil
}
