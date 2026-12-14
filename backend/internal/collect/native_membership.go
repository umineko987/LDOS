package collect

import (
	"context"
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
	byWork := NativeAssetsByWork(site, assets)
	for i := range items {
		p := &items[i]
		if p.nativePages == nil && p.nativePageCount == 0 {
			continue
		}
		id := nativeWorkID(site, *p)
		var complete bool
		p.ExistingImageCount, complete = NativeImageCoverage(p.nativePageCount, p.nativePages, byWork[id])
		if complete {
			p.LocalState = "in_dataset"
		} else if site != "danbooru" && p.LocalState == "in_dataset" {
			p.LocalState = "none"
		}
	}
}

// NativeAssetsByWork groups verified dataset files by work and original page.
func NativeAssetsByWork(site string, assets map[gallerycatalog.NativeImageKey]string) map[string]map[int]string {
	byWork := make(map[string]map[int]string)
	for k, asset := range assets {
		if k.Site != site {
			continue
		}
		if byWork[k.WorkID] == nil {
			byWork[k.WorkID] = make(map[int]string)
		}
		byWork[k.WorkID][k.Page] = asset
	}
	return byWork
}

// NativeImageCoverage counts only required pages. A nil list denotes pages
// 1..count, while an explicit empty list means no collectible images.
func NativeImageCoverage(count int, pages []int, present map[int]string) (int, bool) {
	found := 0
	if pages == nil {
		for page := range present {
			if page > 0 && page <= count {
				found++
			}
		}
	} else {
		count = len(pages)
		for _, page := range pages {
			if _, ok := present[page]; ok {
				found++
			}
		}
	}
	return found, count > 0 && found == count
}
