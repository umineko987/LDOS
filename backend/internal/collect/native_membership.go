package collect

import (
	"context"
	"slices"
	"strings"

	"ldos/backend/internal/datasets"
	"ldos/backend/internal/gallerycatalog"
)

func rowString(row map[string]any, key string) string { s, _ := row[key].(string); return s }
func rowImagePages(row map[string]any) []int          { p, _ := row["native_image_pages"].([]int); return p }
func rowDownloadable(row map[string]any, work string) bool {
	ok, known := row["downloadable"].(bool)
	return work != "" && (!known || ok)
}

// Whole-work source keys cannot establish completion of a multi-image work.
// Keep incomplete native works selectable; report only verified dataset files.
func (s *Service) applyNativeMembership(ctx context.Context, dataset, site string, items []BrowseItem) error {
	if len(items) == 0 || !s.nativeCollection() {
		return nil
	}
	for i := range items {
		p := &items[i]
		if site == "exhentai" && p.Page != nil {
			p.nativePages = []int{*p.Page}
		}
		if site == "danbooru" && p.LocalState == "in_dataset" {
			p.ExistingImageCount = 1
		}
		if p.nativePages != nil {
			p.SkippedMediaCount = max(0, p.MediaCount-len(p.nativePages))
		}
	}
	if site == "danbooru" || s.deps.Store == nil {
		return nil
	}
	workIDs := make([]string, 0, len(items))
	for _, item := range items {
		if id := nativeWorkID(site, item); id != "" {
			workIDs = append(workIDs, id)
		}
	}
	assets, err := datasets.NativeImageAssets(ctx, s.deps.Store, dataset, site, workIDs)
	if err != nil {
		return err
	}
	markNativeMembership(site, items, assets)
	return nil
}
func nativeWorkID(site string, item BrowseItem) string {
	if site != "exhentai" {
		return item.ID
	}
	parts := strings.Split(strings.Trim(urlPath(item.URL), "/"), "/")
	if len(parts) != 3 || parts[0] != "g" {
		return ""
	}
	return parts[1]
}
func markNativeMembership(site string, items []BrowseItem, assets map[gallerycatalog.NativeImageKey]string) {
	byWork := map[string][]int{}
	for k := range assets {
		if k.Site == site {
			byWork[k.WorkID] = append(byWork[k.WorkID], k.Page)
		}
	}
	for i := range items {
		p := &items[i]
		if p.nativePages == nil && p.nativePageCount == 0 {
			continue
		}
		id := nativeWorkID(site, *p)
		wanted := p.nativePageCount
		if p.nativePages != nil {
			wanted = len(p.nativePages)
		}
		for _, n := range byWork[id] {
			if (p.nativePages == nil && n > 0 && n <= wanted) || (p.nativePages != nil && slices.Contains(p.nativePages, n)) {
				p.ExistingImageCount++
			}
		}
		if wanted > 0 && wanted == p.ExistingImageCount {
			p.LocalState = "in_dataset"
		} else if site != "danbooru" && p.LocalState == "in_dataset" {
			p.LocalState = "none"
		}
	}
}
