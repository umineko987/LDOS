package subscriptions

import "ldos/backend/internal/collect"

func (e *testEnv) seedInbox(s *Service, query string, items ...discoveredItem) []string {
	e.t.Helper()
	ctx := e.t.Context()
	spec := collect.SourceSpec{Site: "danbooru", Kind: "search", Query: query}
	switch items[0].Site {
	case "exhentai":
		spec = collect.SourceSpec{Site: "exhentai", Kind: "eh_search", URL: "https://e-hentai.org/?f_search=" + query}
	case "twitter":
		spec = collect.SourceSpec{Site: "twitter", Kind: "timeline", URL: "https://x.com/artist/media"}
	}
	created, err := s.Create(ctx, e.datasetID, CreateSubscriptionsRequest{Sources: []CreateSubscriptionSource{{Source: spec, InitBaseline: "defer"}}})
	if err != nil {
		e.t.Fatal(err)
	}
	sub := created.Created[0]
	for i := range items {
		items[i].DatasetID = e.datasetID
		items[i].SubscriptionID = sub.ID
		items[i].Downloadable = true
		items[i].DiscoveredAt = float64(len(items) - i)
	}
	if n, err := s.insertCheckedItems(ctx, sub, items); err != nil || n != len(items) {
		e.t.Fatalf("seeded %d: %v", n, err)
	}
	rows, err := e.db.QueryRows(ctx, `SELECT id FROM dataset_subscription_items WHERE subscription_id=? ORDER BY discovered_at DESC`, sub.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, rowStr(r, "id"))
	}
	return ids
}

func (e *testEnv) assertInbox(s *Service, status string, count int) []InboxItem {
	e.t.Helper()
	inbox, err := s.ListInbox(e.t.Context(), e.datasetID, InboxQuery{Status: status})
	if err != nil || inbox.Total != count {
		e.t.Fatalf("expected %d %s items, got %d: %v", count, status, inbox.Total, err)
	}
	return inbox.Items
}
