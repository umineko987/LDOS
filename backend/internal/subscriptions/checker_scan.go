package subscriptions

import (
	"context"
	"errors"
	"slices"
)

var errCheckLimit = errors.New("subscriptions: scan budget exhausted")

// Version 1 offsets included records still in the write buffer. Never seek
// with one: replay from the unchanged baseline and deduplicate by work ID.
const checkCursorVersion = 2

// A scan spans one or more runs. next includes buffered work; saved is the
// last position whose entire prefix has been persisted or explicitly skipped.
// A crash between the two writes can cause a replay, never a gap.
type checkScan struct {
	sub          Subscription
	run          *SubscriptionRun
	baselineOnly bool
	limit        int
	known        map[string]bool
	sourceKeys   map[string]bool

	numeric bool
	oldID   uint64
	stopK   int
	closed  bool

	saved   *ResumeCursor
	next    ResumeCursor
	replay  int
	skipped map[string]bool
}

func newCheckScan(sub Subscription, run *SubscriptionRun, baselineOnly bool) *checkScan {
	c := &checkScan{
		sub:          sub,
		run:          run,
		baselineOnly: baselineOnly,
		limit:        max(1, sub.CheckLimit),
		numeric:      usesNumericWatermark(sub.Site, sub.Kind),
		stopK:        1,
	}
	switch sub.Site {
	case "danbooru":
		if sub.Kind == "favorites" {
			c.stopK = danbooruFavoritesStopK
		}
	case "pixiv":
		if sub.Kind == "search" {
			c.stopK = pixivSearchStopK
		}
	case "twitter":
		c.stopK = twitterTimelineStopK
	case "pawchive":
		c.stopK = pawchiveStopK
	case "exhentai":
		c.stopK = ehSearchStopK
		c.limit = min(c.limit, 75)
	}
	if baselineOnly {
		c.limit = min(c.limit, MaxHeadAnchors)
		if sub.Site == "exhentai" {
			c.limit = min(c.limit, 25)
		}
	} else {
		c.oldID, _ = parseUint64ID(sub.watermarkID)
		if !c.numeric && len(sub.headAnchors) > 0 {
			c.stopK = min(c.stopK, len(sub.headAnchors))
		}
		// Both manual incremental checks and explicit resumes must finish
		// the open interval before replacing its baseline.
		if saved := sub.resumeCursor; saved != nil && saved.Version == checkCursorVersion {
			c.saved = saved
			c.skipped = make(map[string]bool, len(saved.SkippedIDs))
			for _, id := range saved.SkippedIDs {
				c.skipped[id] = true
			}
		}
	}
	c.fromHead()
	return c
}

// Position-only lists may shift between requests. Rebuild the head and the
// boundary streak in current order. A replay credit is usable only for a
// verified ID, never an instruction to discard the first N records.
func (c *checkScan) fromHead() {
	c.next = ResumeCursor{Version: checkCursorVersion}
	if c.saved != nil {
		c.replay = c.saved.ScannedCount
	}
}

func (c *checkScan) atLimit() bool { return c.run.ScannedCount >= c.limit }

// visit consumes one feed record and returns whether it needs local lookup.
func (c *checkScan) visit(id string) bool {
	old := false
	if c.numeric {
		c.next.RunHeadID = maxUint64Str(c.next.RunHeadID, id)
		n, valid := parseUint64ID(id)
		old = valid && n <= c.oldID
	} else if !c.baselineOnly {
		old = slices.Contains(c.sub.headAnchors, id)
	}
	if len(c.next.RunHeads) < MaxHeadAnchors && !slices.Contains(c.next.RunHeads, id) {
		c.next.RunHeads = append(c.next.RunHeads, id)
	}
	if old {
		c.next.OldStreak++
		c.closed = c.next.OldStreak >= c.stopK
	} else {
		c.next.OldStreak = 0
	}
	c.next.LastID = id
	c.next.ScannedCount++
	c.next.Offset++
	if c.replay > 0 && (old || c.known[id] || c.skipped[id]) {
		c.replay--
		if !old && !c.known[id] {
			c.next.SkippedIDs = append(c.next.SkippedIDs, id)
		}
		return false
	}
	c.run.ScannedCount++
	if old || c.known[id] {
		c.run.AlreadyKnownCount++
		return false
	}
	return !c.baselineOnly
}

// Only records that did not get an inbox row (e.g. already in this dataset)
// need explicit IDs for replay. The other IDs are durable in the inbox.
func (c *checkScan) persisted(id string) {
	if !c.known[id] {
		c.next.SkippedIDs = append(c.next.SkippedIDs, id)
	}
}

func (c *checkScan) checkpoint() {
	if c.baselineOnly || c.run.ScannedCount == 0 || c.closed {
		return
	}
	// The ID lists are append-only. A value copy fixes their visible lengths
	// even if the next buffer later fails to commit.
	committed := c.next
	committed.CreatedAt = nowTS()
	c.saved = &committed
}

func (s *Service) scanSubscription(ctx context.Context, c *checkScan) (baselineUpdate, error) {
	sub := c.sub
	req, err := s.requestFor(ctx, sub.Site)
	if err != nil {
		return baselineUpdate{}, err
	}
	if sub.Site == "danbooru" && (sub.Kind == "pool" || sub.Kind == "favorite_group") {
		return s.scanDanbooruCollection(ctx, req, c)
	}
	if !c.baselineOnly {
		if err := s.loadCheckLookups(ctx, c); err != nil {
			return baselineUpdate{}, err
		}
	}
	switch sub.Site {
	case "danbooru":
		err = s.scanDanbooruFeed(ctx, req, c)
	case "pixiv", "twitter", "pawchive", "exhentai":
		err = s.scanNativeFeed(ctx, req, c)
	default:
		err = problem(422, "subscription_unsupported_source", "不支持的订阅站点")
	}
	if err != nil {
		return baselineUpdate{}, err
	}
	up := baselineUpdate{WatermarkID: c.next.RunHeadID, HeadAnchors: c.next.RunHeads}
	if !c.baselineOnly {
		up.WatermarkID = maxUint64Str(sub.watermarkID, up.WatermarkID)
		up.HeadAnchors = mergeHeadAnchors(up.HeadAnchors, sub.headAnchors)
	}
	return up, nil
}

func (s *Service) loadCheckLookups(ctx context.Context, c *checkScan) error {
	var err error
	c.known, err = s.loadKnownWorkIDs(ctx, c.sub.ID, c.sub.Site)
	if err == nil && c.sub.Site != "exhentai" {
		c.sourceKeys, err = s.datasetSourceKeys(ctx, c.sub.DatasetID)
	}
	return err
}
