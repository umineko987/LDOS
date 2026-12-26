package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"ldos/backend/internal/collect"
	"ldos/backend/internal/crawls"
	"ldos/backend/internal/danboorurate"
	"ldos/backend/internal/discovery"
	"ldos/backend/internal/gallerycatalog"
	"ldos/backend/internal/nativesites"
	"ldos/backend/internal/proxytransport"
	"ldos/backend/internal/redaction"
)

var errStopWalk = errors.New("subscriptions: stop walk")

// DanbooruCollectionMeta captures the lightweight metadata for a Danbooru pool
// or favorite group without fetching any individual post details.
type DanbooruCollectionMeta struct {
	ID        string
	Name      string
	UpdatedAt string
	PostIDs   []string
}

type checkOutcome struct {
	Run            SubscriptionRun
	Status         string // ok | partial | auth_required | rate_limited | error
	NewPending     int
	SkippedDataset int
	SkippedKnown   int
	Scanned        int
}

func (s *Service) runSubscriptionCheck(ctx context.Context, sub Subscription, mode string) checkOutcome {
	started := nowTS()
	subID := sub.ID
	trigger := "manual"
	baselineOnly := false

	switch mode {
	case "rebaseline":
		trigger = "rebaseline"
		baselineOnly = true
	case "baseline":
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		trigger = "baseline"
		baselineOnly = true
	case "startup":
		trigger = "startup"
	case "resume":
		trigger = "resume"
		if sub.BaselineState != "ready" {
			baselineOnly = true
		}
	default: // incremental
		if sub.BaselineState != "ready" {
			trigger = "baseline"
			baselineOnly = true
		}
	}

	run := SubscriptionRun{
		ID:             uuid.NewString(),
		DatasetID:      sub.DatasetID,
		SubscriptionID: &subID,
		Trigger:        trigger,
		Status:         "running",
		StartedAt:      started,
	}
	if err := s.createRun(ctx, sub, run); err != nil {
		finished := nowTS()
		run.FinishedAt = &finished
		status, runStatus, code, message := classifyCheckError(err, false)
		run.Status, run.ErrorCode, run.ErrorMessage = runStatus, code, message
		return checkOutcome{Run: run, Status: status}
	}

	scan := newCheckScan(sub, &run, baselineOnly)
	up, err := s.scanSubscription(ctx, scan)
	if err == nil {
		up.CheckedAt = nowTS()
		up.SuccessAt = up.CheckedAt
		err = s.commitCheckSuccess(ctx, sub, up)
	}

	// A cancelled walk still owns an open run. Give both durable writes a
	// bounded lifetime independent of the worker's cancelled context.
	status := "ok"
	run.Status = "ok"
	if err != nil {
		status, run.Status, run.ErrorCode, run.ErrorMessage = classifyCheckError(err, scan.saved != nil)
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		saveErr := s.commitCheckIncomplete(saveCtx, sub, status, run.ErrorCode, run.ErrorMessage, scan.saved, nowTS())
		cancel()
		if saveErr != nil {
			status, run.Status, run.ErrorCode, run.ErrorMessage = classifyCheckError(saveErr, false)
		}
	}
	finished := nowTS()
	run.FinishedAt = &finished
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.finishRun(finishCtx, run); err != nil {
		status, run.Status, run.ErrorCode, run.ErrorMessage = classifyCheckError(err, false)
	}
	return checkOutcome{
		Run:            run,
		Status:         status,
		NewPending:     run.NewPendingCount,
		SkippedDataset: run.AlreadyInDataset,
		SkippedKnown:   run.AlreadyKnownCount,
		Scanned:        run.ScannedCount,
	}
}

func (s *Service) persistDanbooruPosts(
	ctx context.Context,
	sub Subscription,
	run *SubscriptionRun,
	posts []discovery.DanbooruPost,
	known map[string]bool,
	sourceKeys map[string]bool,
) error {
	if len(posts) == 0 {
		return nil
	}
	unseen := make([]discovery.DanbooruPost, 0, len(posts))
	unseenIDs := make([]string, 0, len(posts))
	for _, p := range posts {
		if known[p.ID] {
			run.AlreadyKnownCount++
			continue
		}
		unseen = append(unseen, p)
		unseenIDs = append(unseenIDs, p.ID)
	}
	if len(unseen) == 0 {
		return nil
	}

	local, members, err := s.danbooruLocalAssets(ctx, sub.DatasetID, unseenIDs)
	if err != nil {
		return err
	}

	toInsert := make([]discoveredItem, 0, len(unseen))
	now := nowTS()
	for i, post := range unseen {
		if asset := local[post.ID]; asset != "" && members[asset] {
			run.AlreadyInDataset++
			continue
		}
		if key := crawls.SourceKeyFromURL(post.SourceURL); key != nil && sourceKeys[*key] {
			run.AlreadyInDataset++
			continue
		}
		dl := post.Downloadable
		unavail := post.UnavailableReason
		if post.FileExt != "" && !gallerycatalog.SupportedImage("image."+post.FileExt) {
			dl = false
			unavail = "no_collectible_images"
		}
		author := strings.Join(post.Tags["artist"], " · ")
		toInsert = append(toInsert, discoveredItem{
			DatasetID:         sub.DatasetID,
			SubscriptionID:    sub.ID,
			Site:              "danbooru",
			WorkID:            post.ID,
			CanonicalURL:      post.URL,
			Title:             post.Title,
			Author:            author,
			PreviewURL:        post.PreviewURL,
			Width:             post.Width,
			Height:            post.Height,
			FileExt:           post.FileExt,
			FileSize:          post.FileSize,
			Rating:            post.Rating,
			Score:             post.Score,
			MediaCount:        1,
			Downloadable:      dl,
			UnavailableReason: unavail,
			SourceURL:         post.SourceURL,
			Tags:              post.Tags,
			RunID:             run.ID,
			// Preserve upstream newest-first order within a page.
			DiscoveredAt: now - float64(i)*1e-6,
		})
	}
	inserted, err := s.insertCheckedItems(ctx, sub, toInsert)
	if err != nil {
		return err
	}
	for _, it := range toInsert {
		known[it.WorkID] = true
	}
	run.NewPendingCount += inserted
	return nil
}

// TwitterPhotoCheckURL appends ?filter=photo so nativesites/twitter.go walks
// only UserPhotoTimeline and skips UserVideoTimeline.
func TwitterPhotoCheckURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set("filter", "photo")
	u.RawQuery = q.Encode()
	return u.String()
}

// --- Pawchive: timeline & search (non-monotonic composite work_id) ---

var pawPostPathExtractRe = regexp.MustCompile(`^/([^/]+)/user/([^/]+)/post/([^/]+)/?$`)

func normalizePawchiveWorkID(item nativesites.Item) string {
	id := strings.TrimSpace(item.ID)
	if strings.Count(id, ":") >= 2 {
		return id
	}
	if u, err := url.Parse(strings.TrimSpace(item.URL)); err == nil {
		if m := pawPostPathExtractRe.FindStringSubmatch(u.Path); m != nil {
			return strings.ToLower(m[1]) + ":" + m[2] + ":" + m[3]
		}
	}
	return id
}

func pawchiveOffsetURL(raw string, offset int) string {
	if offset <= 0 {
		return raw
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set("o", strconv.Itoa(offset))
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Service) enrichEHGalleries(ctx context.Context, req discovery.Request, searchURL string, items []nativesites.Item) []nativesites.Item {
	candidates := make([]map[string]any, 0, len(items))
	for _, item := range items {
		token := ""
		if item.Meta != nil {
			token, _ = item.Meta["gallery_token"].(string)
		}
		candidates = append(candidates, map[string]any{
			"id":            item.ID,
			"site":          "exhentai",
			"kind":          "gallery",
			"title":         item.Title,
			"url":           item.URL,
			"thumbnail_url": item.PreviewURL,
			"media_count":   item.MediaCount,
			"metadata":      map[string]any{"gallery_token": token},
		})
	}
	enrichCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	enriched, err := s.deps.EnrichEH(enrichCtx, map[string]any{
		"site":       "exhentai",
		"search_url": searchURL,
		"candidates": candidates,
		"authors":    []map[string]any{},
	}, req.Policy, req.ProxyMode, 5)
	if err != nil || enriched == nil {
		return items
	}
	rawCands, _ := enriched["candidates"].([]map[string]any)
	if len(rawCands) == 0 {
		return items
	}
	byID := make(map[string]map[string]any, len(rawCands))
	for _, c := range rawCands {
		if id, _ := c["id"].(string); id != "" {
			byID[id] = c
		}
	}
	out := make([]nativesites.Item, len(items))
	for i, item := range items {
		out[i] = item
		row := byID[item.ID]
		if row == nil {
			continue
		}
		if t, _ := row["title"].(string); t != "" {
			out[i].Title = t
		}
		if thumb, _ := row["thumbnail_url"].(string); thumb != "" {
			out[i].PreviewURL = thumb
		}
		if mc := rowInt(row, "media_count"); mc > 0 {
			out[i].MediaCount = mc
		}
		if a, ok := row["author"].(map[string]any); ok {
			if name, _ := a["name"].(string); name != "" {
				out[i].Author = name
			}
		}
		if meta, ok := row["metadata"].(map[string]any); ok {
			if rawTags, ok := meta["tags"].([]string); ok && len(rawTags) > 0 {
				out[i].Tags = rawTags
			} else if anyTags, ok := meta["tags"].([]any); ok && len(anyTags) > 0 {
				tags := make([]string, 0, len(anyTags))
				for _, t := range anyTags {
					if s, ok := t.(string); ok && s != "" {
						tags = append(tags, s)
					}
				}
				if len(tags) > 0 {
					out[i].Tags = tags
				}
			}
		}
	}
	return out
}

func (s *Service) persistNativeItems(
	ctx context.Context,
	sub Subscription,
	run *SubscriptionRun,
	items []nativesites.Item,
	known map[string]bool,
	sourceKeys map[string]bool,
) error {
	if len(items) == 0 {
		return nil
	}
	unseen := make([]nativesites.Item, 0, len(items))
	unseenIDs := make([]string, 0, len(items))
	for _, item := range items {
		if item.ID == "" {
			continue
		}
		if known[item.ID] {
			run.AlreadyKnownCount++
			continue
		}
		unseen = append(unseen, item)
		unseenIDs = append(unseenIDs, item.ID)
	}
	if len(unseen) == 0 {
		return nil
	}

	nativeAssets, err := s.nativeImageAssets(ctx, sub.DatasetID, sub.Site, unseenIDs)
	if err != nil {
		return err
	}
	pagesByWork := collect.NativeAssetsByWork(sub.Site, nativeAssets)

	now := nowTS()
	toInsert := make([]discoveredItem, 0, len(unseen))
	for i, item := range unseen {
		canonicalURL := item.URL
		if sub.Site == "exhentai" {
			if norm := collect.NormalizeEHGalleryURL(item.URL); norm != "" {
				canonicalURL = norm
			}
		}
		imagePages := nativeCollectiblePages(sub.Site, item)
		downloadable := imagePages == nil || len(imagePages) > 0
		unavailableReason := ""
		if !downloadable {
			unavailableReason = "no_collectible_images"
		}
		if nativePagesComplete(item.MediaCount, imagePages, pagesByWork[item.ID]) {
			run.AlreadyInDataset++
			continue
		}
		if downloadable && item.MediaCount == 1 && len(sourceKeys) > 0 {
			if key := crawls.CandidateSourceKey(sub.Site, item.ID, canonicalURL); key != nil && sourceKeys[*key] {
				run.AlreadyInDataset++
				continue
			}
		}

		title := strings.TrimSpace(item.Title)
		if title == "" {
			if sub.Site == "exhentai" {
				title = "Gallery " + item.ID
			} else {
				title = item.ID
			}
		}
		tags := map[string][]string{}
		if len(item.Tags) > 0 {
			tags["general"] = append([]string{}, item.Tags...)
		}
		pub := parsePublishedTimestamp(item.Date)

		toInsert = append(toInsert, discoveredItem{
			DatasetID:         sub.DatasetID,
			SubscriptionID:    sub.ID,
			Site:              sub.Site,
			WorkID:            item.ID,
			CanonicalURL:      canonicalURL,
			Title:             title,
			Author:            strings.TrimSpace(item.Author),
			PreviewURL:        item.PreviewURL,
			MediaCount:        item.MediaCount,
			ImagePages:        imagePages,
			Downloadable:      downloadable,
			UnavailableReason: unavailableReason,
			Tags:              tags,
			PublishedAt:       pub,
			RunID:             run.ID,
			DiscoveredAt:      now - float64(i)*1e-6,
		})
	}
	inserted, err := s.insertCheckedItems(ctx, sub, toInsert)
	if err != nil {
		return err
	}
	for _, it := range toInsert {
		known[it.WorkID] = true
	}
	run.NewPendingCount += inserted
	return nil
}

func nativeCollectiblePages(site string, item nativesites.Item) []int {
	// Pawchive lists attachments even for posts with previews only. An
	// empty list there is conclusive, not an unknown contiguous page set.
	if site == "pawchive" {
		return item.ImagePages()
	}
	// Gallery and profile summaries may carry only the total page count.
	if site == "exhentai" || (!item.Restricted && len(item.Media) == 0 && item.Meta["type"] != "ugoira") {
		return nil
	}
	return item.ImagePages()
}

func nativePagesComplete(mediaCount int, imagePages []int, present map[int]string) bool {
	_, complete := collect.NativeImageCoverage(mediaCount, imagePages, present)
	return complete
}

func parsePublishedTimestamp(raw string) *int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, raw); err == nil {
			sec := t.Unix()
			return &sec
		}
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		return &n
	}
	return nil
}

// --- Production defaults for native walking and Danbooru collection metadata ---

func (s *Service) defaultWalkNative(ctx context.Context, req discovery.Request, targetURL string, limit int, yield func(nativesites.Item) error) error {
	if s.deps.Transport == nil || s.deps.Transport.Native == nil {
		return problem(503, "native_transport_unavailable", "原生采集传输层尚未就绪")
	}
	n := s.deps.Transport.Native
	in := nativesites.Input{
		Site:           req.Site,
		URL:            targetURL,
		Limit:          limit,
		Mode:           "browse",
		CacheFile:      n.CacheFile,
		ConfigFile:     req.ConfigFile,
		CookiesFile:    req.CookiesFile,
		CredentialsRef: req.CredentialsRef,
	}
	mode := req.ProxyMode
	if mode == "" {
		mode = req.Policy.ProxyMode
	}
	if req.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutSeconds*float64(time.Second)))
		defer cancel()
	}
	_, err := s.deps.Transport.Execute(ctx, discovery.ExecuteOptions{
		URL:               targetURL,
		Mode:              mode,
		Prefix:            "sub-check-" + req.Site,
		Policy:            req.Policy,
		Secure:            true,
		AcquireErrorFatal: mode == "required",
		NodeTags:          req.Policy.NodeTags,
		Operation: func(ctx context.Context, attempt discovery.Attempt) (any, error) {
			validate := func(ctx context.Context, raw string) error {
				if attempt.Lease != nil {
					_, err := s.deps.Transport.Validator.ValidateProxy(ctx, raw, attempt.Endpoint())
					return err
				}
				_, err := s.deps.Transport.Validator.ValidateDirect(ctx, raw)
				return err
			}
			c, closeClient, err := nativesites.NewClient(ctx, in, attempt.Endpoint(), time.Duration(max(5.0, req.Policy.HTTPTimeout)*float64(time.Second)), validate)
			if err != nil {
				return nil, err
			}
			defer closeClient()
			yielded := false
			walkErr := n.Walk(ctx, c, in, func(item nativesites.Item) error {
				yielded = true
				return yield(item)
			})
			if errors.Is(walkErr, errStopWalk) {
				return nil, nil
			}
			if yielded && walkErr != nil {
				// An automatic retry would start at the head with the previous
				// attempt's counters and buffered records still in the callback.
				failure := classifyNativeWalkFailure(walkErr, attempt)
				failure.Retryable = false
				return nil, failure
			}
			return nil, walkErr
		},
		Classify: classifyNativeWalkFailure,
	})
	if err != nil {
		var ex *discovery.Exhausted
		if errors.As(err, &ex) {
			f := ex.Failure
			if f.ErrorClass == "authentication" {
				s.deps.Transport.NotifyAuthFailure(ctx, req.Site, req.CookiesFile, f.Message)
			}
			return &discovery.Error{Code: f.ErrorClass, Message: f.Message, Details: f.Details}
		}
		return err
	}
	return nil
}

func classifyNativeWalkFailure(err error, attempt discovery.Attempt) *discovery.Failure {
	message := redaction.Text(err.Error(), 300)
	var status *nativesites.StatusError
	if errors.As(err, &status) {
		switch status.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return &discovery.Failure{
				Message:    message,
				ErrorClass: "authentication",
				Retryable:  false,
				Details:    map[string]any{"status_code": status.Status},
			}
		case http.StatusTooManyRequests:
			return &discovery.Failure{
				Message:    message,
				ErrorClass: "rate_limited",
				Retryable:  false,
				Details:    map[string]any{"status_code": status.Status},
			}
		}
	}
	lower := strings.ToLower(message)
	if strings.Contains(lower, "authorizationerror") || strings.Contains(lower, "login required") {
		return &discovery.Failure{Message: message, ErrorClass: "authentication", Retryable: false}
	}
	var ne net.Error
	if errors.Is(err, proxytransport.ErrProxyConnect) {
		return &discovery.Failure{Message: message, ErrorClass: "proxy_failure", Retryable: true, ProxyFault: attempt.Lease != nil}
	}
	if errors.As(err, &ne) && ne.Timeout() {
		return &discovery.Failure{Message: message, ErrorClass: "network_timeout", Retryable: true}
	}
	return &discovery.Failure{Message: message, ErrorClass: "discovery_failed", Retryable: false}
}

func (s *Service) defaultDanbooruCollection(ctx context.Context, req discovery.Request, kind, ref string) (DanbooruCollectionMeta, error) {
	if s.deps.Transport == nil {
		return DanbooruCollectionMeta{}, problem(503, "danbooru_unavailable", "Danbooru 传输层尚未就绪")
	}
	id, err := parseDanbooruCollectionID(kind, ref, "")
	if err != nil {
		return DanbooruCollectionMeta{}, err
	}
	endpoint := "https://danbooru.donmai.us/pools/" + id + ".json"
	if kind == "favorite_group" {
		endpoint = "https://danbooru.donmai.us/favorite_groups/" + id + ".json"
	}
	headers, err := nativesites.DanbooruHeaders(nativesites.Input{
		Site:           "danbooru",
		URL:            endpoint,
		ConfigFile:     req.ConfigFile,
		CookiesFile:    req.CookiesFile,
		CredentialsRef: req.CredentialsRef,
	})
	if err != nil {
		return DanbooruCollectionMeta{}, &discovery.Error{Code: "danbooru_auth_required", Message: "无法解析 Danbooru 凭据"}
	}
	mode := req.ProxyMode
	if mode == "" {
		mode = req.Policy.ProxyMode
	}
	timeout := time.Duration(max(10.0, req.Policy.HTTPTimeout) * float64(time.Second))
	outcome, err := s.deps.Transport.Execute(ctx, discovery.ExecuteOptions{
		URL:               endpoint,
		Mode:              mode,
		Prefix:            "dan-sub-col",
		Policy:            req.Policy,
		Secure:            true,
		AcquireErrorFatal: true,
		NodeTags:          req.Policy.NodeTags,
		Operation: func(ctx context.Context, attempt discovery.Attempt) (any, error) {
			if ratePath := s.deps.Transport.DanbooruRatePath; ratePath != "" {
				if err := danboorurate.Wait(ctx, ratePath); err != nil {
					return nil, err
				}
			}
			if attempt.Mode == "prefer" && attempt.Lease == nil {
				if err := s.deps.Transport.ValidateDirect(ctx, endpoint); err != nil {
					return nil, err
				}
			}
			client, closeClient, err := proxytransport.NewHTTPClient(ctx, attempt.Endpoint(), timeout)
			if err != nil {
				return nil, err
			}
			defer closeClient()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return nil, err
			}
			httpReq.Header.Set("Accept", "application/json")
			httpReq.Header.Set("User-Agent", "LDOS/0.1")
			for k, vals := range headers {
				for _, v := range vals {
					httpReq.Header.Add(k, v)
				}
			}
			resp, err := client.Do(httpReq)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				if ratePath := s.deps.Transport.DanbooruRatePath; ratePath != "" {
					_ = danboorurate.Cooldown(ctx, ratePath, resp.Header.Get("Retry-After"))
				}
				return nil, nativesites.NewStatusError(http.StatusTooManyRequests)
			}
			if resp.StatusCode >= 400 {
				return nil, nativesites.NewStatusError(resp.StatusCode)
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			if err != nil {
				return nil, err
			}
			var raw map[string]any
			if err := json.Unmarshal(body, &raw); err != nil {
				return nil, fmt.Errorf("Danbooru 集合 JSON 无效: %w", err)
			}
			return raw, nil
		},
		Classify: classifyNativeWalkFailure,
	})
	if err != nil {
		var ex *discovery.Exhausted
		if errors.As(err, &ex) {
			return DanbooruCollectionMeta{}, &discovery.Error{Code: ex.Failure.ErrorClass, Message: ex.Failure.Message, Details: ex.Failure.Details}
		}
		return DanbooruCollectionMeta{}, err
	}
	raw, _ := outcome.Value.(map[string]any)
	meta := DanbooruCollectionMeta{
		ID:        id,
		Name:      rowStr(raw, "name"),
		UpdatedAt: rowStr(raw, "updated_at"),
		PostIDs:   extractDanbooruPostIDs(raw["post_ids"]),
	}
	return meta, nil
}

func extractDanbooruPostIDs(v any) []string {
	out := []string{}
	seen := map[string]bool{}
	appendID := func(raw string) {
		raw = strings.TrimSpace(raw)
		if positiveIDRe.MatchString(raw) && !seen[raw] {
			seen[raw] = true
			out = append(out, raw)
		}
	}
	switch list := v.(type) {
	case []any:
		for _, item := range list {
			switch x := item.(type) {
			case float64:
				appendID(strconv.FormatInt(int64(x), 10))
			case int64:
				appendID(strconv.FormatInt(x, 10))
			case int:
				appendID(strconv.Itoa(x))
			case json.Number:
				appendID(x.String())
			case string:
				appendID(x)
			}
		}
	case []int:
		for _, item := range list {
			appendID(strconv.Itoa(item))
		}
	case []string:
		for _, item := range list {
			appendID(item)
		}
	}
	return out
}

// --- Error classification & watermark helpers ---

func classifyCheckError(err error, madeProgress bool) (subStatus, runStatus, errCode, errMsg string) {
	if err == nil {
		return "ok", "ok", "", ""
	}
	if errors.Is(err, errCheckLimit) {
		return "partial", "partial", "check_limit_reached", "本轮已达检查上限，下一次检查将继续扫描"
	}
	if errors.Is(err, context.Canceled) {
		if madeProgress {
			return "partial", "cancelled", "cancelled", "检查已取消，已扫描进度已保留"
		}
		return "error", "cancelled", "cancelled", "检查已取消"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if madeProgress {
			return "partial", "partial", "timeout", "检查超时，已扫描进度已保留，可继续检查"
		}
		return "error", "error", "timeout", "检查超时，请稍后重试"
	}
	var statusErr *nativesites.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "auth_required", "auth_required", "auth_required", "站点授权已失效或需要重新登录"
		case http.StatusTooManyRequests:
			return "rate_limited", "rate_limited", "rate_limited", "站点触发频率限制，请稍后继续检查"
		}
	}
	var discErr *discovery.Error
	if errors.As(err, &discErr) {
		if discErr.Code == "authentication" || discErr.Code == "danbooru_auth_required" {
			return "auth_required", "auth_required", "auth_required", redaction.Text(discErr.Message, 300)
		}
		if discErr.Code == "rate_limited" || discErr.Code == "danbooru_rate_limit_failed" {
			return "rate_limited", "rate_limited", "rate_limited", redaction.Text(discErr.Message, 300)
		}
		if info, ok := discErr.Details.(map[string]any); ok {
			if code, ok := info["status_code"].(int); ok {
				if code == http.StatusUnauthorized || code == http.StatusForbidden {
					return "auth_required", "auth_required", "auth_required", redaction.Text(discErr.Message, 300)
				}
				if code == http.StatusTooManyRequests {
					return "rate_limited", "rate_limited", "rate_limited", redaction.Text(discErr.Message, 300)
				}
			}
		}
	}
	msg := redaction.Text(err.Error(), 300)
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "authorizationerror") || strings.Contains(lower, "login required") || strings.Contains(lower, "unauthorized") {
		return "auth_required", "auth_required", "auth_required", "站点授权已失效或需要重新登录"
	}
	if strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests") {
		return "rate_limited", "rate_limited", "rate_limited", "站点触发频率限制，请稍后继续检查"
	}
	if madeProgress {
		return "partial", "partial", "check_partial", msg
	}
	return "error", "error", "check_failed", msg
}

func isInvalidDanbooruCursorErr(err error) bool {
	var discErr *discovery.Error
	return errors.As(err, &discErr) && discErr.Code == "invalid_danbooru_browse"
}

func maxUint64Str(a, b string) string {
	an, aok := parseUint64ID(a)
	bn, bok := parseUint64ID(b)
	switch {
	case aok && bok:
		if bn > an {
			return strconv.FormatUint(bn, 10)
		}
		return strconv.FormatUint(an, 10)
	case bok:
		return strconv.FormatUint(bn, 10)
	case aok:
		return strconv.FormatUint(an, 10)
	case b != "":
		return b
	default:
		return a
	}
}

func mergeHeadAnchors(fresh, old []string) []string {
	out := make([]string, 0, MaxHeadAnchors)
	seen := make(map[string]bool, MaxHeadAnchors)
	for _, list := range [][]string{fresh, old} {
		for _, id := range list {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
			if len(out) >= MaxHeadAnchors {
				return out
			}
		}
	}
	return out
}
