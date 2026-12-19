package subscriptions

import (
	"context"
	"errors"
	"strings"

	"ldos/backend/internal/discovery"
)

func (s *Service) scanDanbooruFeed(ctx context.Context, req discovery.Request, c *checkScan) error {
	sub := c.sub
	opt := discovery.DanbooruBrowseOptions{Kind: sub.Kind, Limit: min(100, c.limit)}
	if sub.Kind == "favorites" {
		opt.Reference = sub.Source.Reference
	} else {
		opt.Query = DanbooruCheckQuery(sub.Source.Query)
		if opt.Query == "" {
			return problem(422, "subscription_unsupported_source", "Danbooru 查询无效")
		}
	}
	// Numbered pages (favorites and some search operators) can shift.
	// Only keyset cursors can seek directly; replay all other feeds by ID.
	keyset := opt.UsesIDCursor()
	if saved := c.saved; keyset && saved != nil && saved.NextCursor != "" {
		// Keep the bound page size and re-read any partial page.
		opt.Cursor, opt.Limit = saved.NextCursor, saved.PageSize
		c.next = *saved
		c.replay = saved.Offset
		c.next.ScannedCount -= saved.Offset
		c.next.Offset = 0
		c.next.SkippedIDs = nil
	}
	resuming := opt.Cursor != ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := s.danbooruBrowse(ctx, req, opt)
		if err != nil {
			if resuming && isInvalidDanbooruCursorErr(err) {
				resuming = false
				opt.Cursor, opt.Limit = "", min(100, c.limit)
				c.fromHead()
				continue
			}
			return err
		}
		resuming = false
		if page.NextCursor != "" && (len(page.Items) == 0 || page.NextCursor == opt.Cursor) {
			return errors.New("Danbooru 分页未前进")
		}
		posts := make([]discovery.DanbooruPost, 0, len(page.Items))
		consumed := 0
		for _, post := range page.Items {
			if c.visit(post.ID) {
				posts = append(posts, post)
			}
			consumed++
			if c.closed || c.atLimit() {
				break
			}
		}
		if err := s.persistCheckedPosts(ctx, c, posts); err != nil {
			return err
		}
		if c.baselineOnly || c.closed || (consumed == len(page.Items) && page.NextCursor == "") {
			return nil
		}
		if consumed == len(page.Items) {
			opt.Cursor = page.NextCursor
			if keyset {
				c.next.Offset = 0
				c.next.SkippedIDs = nil
			}
		}
		if keyset {
			c.next.NextCursor, c.next.PageSize = opt.Cursor, opt.Limit
		}
		c.checkpoint()
		if c.atLimit() {
			return errCheckLimit
		}
	}
}

func (s *Service) persistCheckedPosts(ctx context.Context, c *checkScan, posts []discovery.DanbooruPost) error {
	if err := s.persistDanbooruPosts(ctx, c.sub, c.run, posts, c.known, c.sourceKeys); err != nil {
		return err
	}
	for _, p := range posts {
		c.persisted(p.ID)
	}
	return nil
}

func (s *Service) scanDanbooruCollection(ctx context.Context, req discovery.Request, c *checkScan) (baselineUpdate, error) {
	sub := c.sub
	meta, err := s.danbooruCollection(ctx, req, sub.Kind, sub.Source.Reference)
	if err != nil {
		return baselineUpdate{}, err
	}
	up := baselineUpdate{CollectionUpdatedAt: meta.UpdatedAt, MemberIDs: meta.PostIDs}
	if c.baselineOnly {
		c.run.ScannedCount = len(meta.PostIDs)
		return up, nil
	}
	if sub.resumeCursor == nil && meta.UpdatedAt != "" && meta.UpdatedAt == sub.collectionUpdatedAt {
		up.MemberIDs = sub.memberIDs
		return up, nil
	}
	if err := s.loadCheckLookups(ctx, c); err != nil {
		return baselineUpdate{}, err
	}

	// Collections are sets with editable ordering. Diff the live membership
	// each time; never apply an index from one revision to another.
	members := make(map[string]bool, len(sub.memberIDs))
	for _, id := range sub.memberIDs {
		members[id] = true
	}
	batch := make([]string, 0, 50)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		page, err := s.danbooruBrowse(ctx, req, discovery.DanbooruBrowseOptions{
			Kind: "search", Query: "id:" + strings.Join(batch, ","), Limit: len(batch),
		})
		if err != nil {
			return err
		}
		byID := make(map[string]discovery.DanbooruPost, len(page.Items))
		for _, post := range page.Items {
			byID[post.ID] = post
		}
		posts := make([]discovery.DanbooruPost, 0, len(batch))
		for _, id := range batch {
			if post, ok := byID[id]; ok {
				posts = append(posts, post)
			} else {
				// The posts endpoint omits deleted or inaccessible members.
				c.persisted(id)
			}
		}
		if err := s.persistCheckedPosts(ctx, c, posts); err != nil {
			return err
		}
		batch = batch[:0]
		c.checkpoint()
		return nil
	}
	for _, id := range meta.PostIDs {
		if members[id] {
			continue
		}
		if c.atLimit() {
			if err := flush(); err != nil {
				return baselineUpdate{}, err
			}
			c.checkpoint()
			return baselineUpdate{}, errCheckLimit
		}
		if c.visit(id) {
			batch = append(batch, id)
		}
		if len(batch) == cap(batch) {
			if err := flush(); err != nil {
				return baselineUpdate{}, err
			}
		}
	}
	return up, flush()
}
