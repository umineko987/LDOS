package subscriptions

import (
	"context"
	"errors"

	"ldos/backend/internal/discovery"
	"ldos/backend/internal/nativesites"
)

func (s *Service) scanNativeFeed(ctx context.Context, req discovery.Request, c *checkScan) error {
	sub := c.sub
	target := sub.Source.URL
	if sub.Site == "twitter" {
		req.Policy.RetryLimit = 0
		target = TwitterPhotoCheckURL(target)
	}

	// Pawchive's offset is positional, not a stable cursor. Re-read the
	// last committed ID; a deletion or insertion can move the next work
	// before the saved offset. On mismatch replay the verified prefix.
	var witness string
	if p := c.saved; sub.Site == "pawchive" && p != nil && p.Offset > 0 {
		target = pawchiveOffsetURL(target, p.Offset-1)
		witness = p.LastID
	}
	buf := make([]nativesites.Item, 0, 25)
	flush := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(buf) > 0 {
			if sub.Site == "exhentai" && s.deps.EnrichEH != nil {
				buf = s.enrichEHGalleries(ctx, req, sub.Source.URL, buf)
			}
			if err := s.persistNativeItems(ctx, sub, c.run, buf, c.known, c.sourceKeys); err != nil {
				return err
			}
			for _, item := range buf {
				c.persisted(item.ID)
			}
			buf = buf[:0]
		}
		c.checkpoint()
		return nil
	}

	// Native Walk returns nil both at EOF and at its input limit. Only a
	// shorter walk or a confirmed old boundary proves the interval closed.
	for {
		walkLimit := c.limit + c.replay
		if witness != "" {
			walkLimit = c.limit + 1
		}
		var writeErr error
		err := s.walkNative(ctx, req, target, walkLimit, func(item nativesites.Item) error {
			if sub.Site == "pawchive" {
				item.ID = normalizePawchiveWorkID(item)
			}
			if witness != "" {
				if item.ID != witness {
					return errStopWalk
				}
				c.next = *c.saved
				c.replay = 0
				witness = ""
				return nil
			}
			if item.ID == "" {
				return errors.New("订阅源返回了缺少作品标识的记录")
			}
			if c.visit(item.ID) {
				buf = append(buf, item)
				if len(buf) == cap(buf) {
					if writeErr = flush(); writeErr != nil {
						return errStopWalk
					}
				}
			}
			if c.closed || c.atLimit() {
				return errStopWalk
			}
			return nil
		})
		if writeErr != nil {
			return writeErr
		}
		// Persist the received prefix even if transport failed. A failed
		// flush, however, leaves the checkpoint at the preceding batch.
		if flushErr := flush(); flushErr != nil {
			return flushErr
		}
		if err != nil && !errors.Is(err, errStopWalk) {
			return err
		}
		if witness != "" {
			witness = ""
			target = sub.Source.URL
			continue
		}
		if !c.baselineOnly && !c.closed && c.atLimit() {
			return errCheckLimit
		}
		return nil
	}
}
