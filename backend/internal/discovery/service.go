package discovery

import (
	"context"

	"ldos/backend/internal/discoverydata"
	"ldos/backend/internal/scheduler"
)

type Service struct {
	Transport *Transport
	Gallery   *GalleryAdapter
	Danbooru  *DanbooruAdapter
	Exhentai  *ExhentaiAdapter
}

func New(transport *Transport) *Service {
	gallery := &GalleryAdapter{Transport: transport}
	return &Service{Transport: transport, Gallery: gallery, Danbooru: &DanbooruAdapter{Transport: transport, GalleryDiscover: gallery.Discover}, Exhentai: &ExhentaiAdapter{Transport: transport, GalleryDiscover: gallery.Discover}}
}
func (s *Service) Search(ctx context.Context, request Request) (map[string]any, error) {
	spec, err := discoverydata.SearchSite(request.Site)
	if err != nil {
		return nil, err
	}
	request.Site = spec.Site
	switch spec.Site {
	case "danbooru":
		return s.Danbooru.Search(ctx, request)
	case "exhentai":
		return s.Exhentai.Search(ctx, request)
	default:
		request.URL, err = spec.SearchURL(*request.Keyword)
		if err != nil {
			return nil, err
		}
		return s.Gallery.Discover(ctx, request)
	}
}
func (s *Service) Discover(ctx context.Context, request Request) (map[string]any, error) {
	spec, err := discoverydata.SearchSite(request.Site)
	if err != nil {
		return nil, err
	}
	request.Site = spec.Site
	switch spec.Site {
	case "danbooru":
		return s.Danbooru.Discover(ctx, request)
	case "exhentai":
		return s.Exhentai.Discover(ctx, request)
	}
	return s.Gallery.Discover(ctx, request)
}
func (s *Service) SearchArtists(ctx context.Context, request Request) (map[string]any, error) {
	return s.Danbooru.SearchArtists(ctx, request)
}
func (s *Service) Autocomplete(ctx context.Context, query string, limit int, policy scheduler.Policy, mode string) (map[string]any, error) {
	return s.Danbooru.Autocomplete(ctx, query, limit, policy, mode)
}
func (s *Service) ArtistProfiles(ctx context.Context, names []string, policy scheduler.Policy, mode string, limit int) ([]map[string]any, []map[string]string, error) {
	return s.Danbooru.ArtistProfiles(ctx, names, policy, mode, limit)
}
func (s *Service) EnrichPreviews(ctx context.Context, result map[string]any, policy scheduler.Policy, mode string, timeoutSeconds float64) (map[string]any, error) {
	return s.Exhentai.EnrichPreviews(ctx, result, policy, mode, timeoutSeconds)
}
