package collect

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"ldos/backend/internal/discovery"
)

func TestResolveIndependentSearchPrefersCanonicalName(t *testing.T) {
	const input = "Alias & Art"
	artist := discovery.ArtistIdentity{ID: 7, Name: "alice", OtherNames: []string{input, "not submitted"}}
	type lookup struct{ site, term string }
	var mu sync.Mutex
	calls := map[lookup]int{}
	lookupCalls := 0
	svc := New(Dependencies{
		RequireDataset: func(context.Context, string) error { return nil },
		DanbooruReq:    func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
		CollectArtists: func(_ context.Context, _ discovery.Request, term string) ([]discovery.ArtistIdentity, error) {
			lookupCalls++
			if term != input {
				t.Fatalf("directory lookup term = %q, want %q", term, input)
			}
			return []discovery.ArtistIdentity{artist}, nil
		},
		SearchSite: func(ctx context.Context, site, term string, limit int) (map[string]any, error) {
			key := lookup{site, term}
			mu.Lock()
			if term == input && calls[lookup{site, artist.Name}] != 1 {
				t.Errorf("%s: alias lookup started before the canonical lookup", site)
			}
			calls[key]++
			mu.Unlock()
			if limit != 20 {
				t.Errorf("%+v limit = %d, want 20", key, limit)
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 45*time.Second {
				t.Errorf("%+v has no bounded search deadline: %v", key, deadline)
			}
			var rows []map[string]any
			switch key {
			case lookup{"exhentai", "alice"}:
				rows = []map[string]any{
					{"title": "Canonical gallery", "url": "https://e-hentai.org/g/12/abcdef0123/", "media_count": 16},
					{"title": "Second canonical gallery", "url": "https://exhentai.org/g/11/abcdef0123/"},
				}
			case lookup{"exhentai", input}:
				rows = []map[string]any{
					{"title": "Alias gallery", "url": "https://exhentai.org/g/14/abcdef0123/"},
					{"title": "Duplicate gallery", "url": "https://exhentai.org/g/12/0123abcdef/", "media_count": 8},
				}
			case lookup{"pawchive", "alice"}:
				rows = []map[string]any{{"kind": "account", "title": "Canonical account", "url": "https://pawchive.pw/patreon/user/42"}}
			case lookup{"pawchive", input}:
				rows = []map[string]any{
					{"kind": "account", "title": "Duplicate account", "url": "https://pawchive.st/PATREON/user/42"},
					{"kind": "account", "title": "Alias account", "url": "https://pawchive.st/patreon/user/43"},
				}
			default:
				return nil, fmt.Errorf("unexpected search: %+v", key)
			}
			return map[string]any{"candidates": rows}, nil
		},
	})
	res, err := svc.Resolve(t.Context(), "ds", ResolveRequest{Input: input, Sites: []string{"exhentai", "pawchive"}})
	if err != nil || !reflect.DeepEqual(res.Artist, &artist) || len(res.Warnings) != 0 || lookupCalls != 1 {
		t.Fatalf("resolve: %+v (%v); directory lookups=%d", res, err, lookupCalls)
	}
	wantCalls := map[lookup]int{{"exhentai", "alice"}: 1, {"exhentai", input}: 1, {"pawchive", "alice"}: 1, {"pawchive", input}: 1}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("lookups = %v, want %v", calls, wantCalls)
	}
	want := []struct{ id, label, alias string }{
		{"exhentai:gallery:12", "Canonical gallery", ""},
		{"exhentai:gallery:11", "Second canonical gallery", ""},
		{"pawchive:timeline:patreon:42", "Canonical account", ""},
		{"exhentai:gallery:14", "Alias gallery", input},
		{"pawchive:timeline:patreon:43", "Alias account", input},
	}
	if len(res.Sources) != len(want) {
		t.Fatalf("sources = %+v, want %+v", res.Sources, want)
	}
	for i, src := range res.Sources {
		if src.ID != want[i].id || src.Label != want[i].label || src.AliasKeyword != want[i].alias {
			t.Errorf("source %d = %+v, want %+v", i, src, want[i])
		}
	}
	primary := res.Sources[0]
	if primary.Total == nil || *primary.Total != 16 || primary.URL != "https://e-hentai.org/g/12/abcdef0123/" {
		t.Errorf("canonical source metadata lost: %+v", primary)
	}
	if want := []SiteStatus{{Site: "exhentai", Authorized: true, State: "ready"}, {Site: "pawchive", Authorized: true, State: "ready"}}; !reflect.DeepEqual(res.SiteStatuses, want) {
		t.Errorf("statuses = %+v, want %+v", res.SiteStatuses, want)
	}
}

func TestResolveIndependentSearchArtistSelection(t *testing.T) {
	artists := []discovery.ArtistIdentity{{ID: 7, Name: "alice"}, {ID: 9, Name: "bob"}}
	for _, tc := range []struct {
		name, input string
		sites       []string
		artistID    *int
		directory   []discovery.ArtistIdentity
		wantArtist  *discovery.ArtistIdentity
		wantTerms   []string
		invalid     bool
	}{
		{name: "ambiguous mixed sites", input: "alias", sites: []string{"danbooru", "exhentai", "pawchive"}, directory: artists},
		{name: "ambiguous Pawchive only", input: "alias", sites: []string{"pawchive"}, directory: artists},
		{name: "ambiguous EH only", input: "alias", sites: []string{"exhentai"}, directory: artists},
		{name: "selected", input: "alias", sites: []string{"exhentai", "pawchive"}, artistID: intPtr(9), directory: artists, wantArtist: &artists[1], wantTerms: []string{"bob", "alias"}},
		{name: "single site canonical input", input: "alice", sites: []string{"pawchive"}, directory: artists[:1], wantArtist: &artists[0], wantTerms: []string{"alice"}},
		{name: "single site case equivalent", input: "ALICE", sites: []string{"exhentai"}, directory: artists[:1], wantArtist: &artists[0], wantTerms: []string{"alice"}},
		{name: "mismatched ID", input: "alias", sites: []string{"pawchive"}, artistID: intPtr(10), directory: artists, invalid: true},
		{name: "nonpositive ID", input: "alias", sites: []string{"exhentai"}, artistID: intPtr(0), directory: artists, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			calls := map[[2]string]int{}
			lookupCalls := 0
			svc := New(Dependencies{
				RequireDataset: func(context.Context, string) error { return nil },
				DanbooruReq:    func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
				CollectArtists: func(context.Context, discovery.Request, string) ([]discovery.ArtistIdentity, error) {
					lookupCalls++
					return tc.directory, nil
				},
				SearchSite: func(_ context.Context, site, term string, _ int) (map[string]any, error) {
					mu.Lock()
					calls[[2]string{site, term}]++
					mu.Unlock()
					return nil, nil
				},
			})
			res, err := svc.Resolve(t.Context(), "ds", ResolveRequest{Input: tc.input, ArtistID: tc.artistID, Sites: tc.sites})
			wantLookups := 1
			if tc.artistID != nil && *tc.artistID < 1 {
				wantLookups = 0
			}
			if lookupCalls != wantLookups {
				t.Errorf("directory lookups = %d, want %d", lookupCalls, wantLookups)
			}
			wantCalls := map[[2]string]int{}
			for _, site := range tc.sites {
				for _, term := range tc.wantTerms {
					wantCalls[[2]string{site, term}] = 1
				}
			}
			if !reflect.DeepEqual(calls, wantCalls) {
				t.Errorf("lookups = %v, want %v", calls, wantCalls)
			}
			if tc.invalid {
				if own, ok := err.(*Error); !ok || own.Status != 422 || own.Code != "invalid_collect_artist" {
					t.Fatalf("invalid selection returned %+v, %v", res, err)
				}
				return
			}
			var wantCandidates []discovery.ArtistIdentity
			if tc.wantArtist == nil {
				wantCandidates = tc.directory
			}
			if err != nil || !reflect.DeepEqual(res.Artist, tc.wantArtist) || !reflect.DeepEqual(res.ArtistCandidates, wantCandidates) || len(res.Warnings) != 0 {
				t.Fatalf("resolve: %+v (%v)", res, err)
			}
			if len(wantCandidates) > 0 {
				if len(res.Sources) != 0 || len(res.SiteStatuses) != 0 {
					t.Errorf("unexpected site results before artist selection: %+v", res)
				}
				return
			}
			for _, site := range tc.sites {
				if site == "pawchive" && (len(res.Sources) != 1 || res.Sources[0].Kind != "search" || res.Sources[0].Query != tc.input || res.Sources[0].AliasKeyword != "") {
					t.Errorf("want one unmarked Pawchive fallback for %q, got %+v", tc.input, res.Sources)
				}
			}
		})
	}
}

func TestResolveIndependentSearchRetainsPartialResults(t *testing.T) {
	artist := discovery.ArtistIdentity{ID: 7, Name: "alice"}
	svc := New(Dependencies{
		RequireDataset: func(context.Context, string) error { return nil },
		DanbooruReq:    func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
		CollectArtists: func(context.Context, discovery.Request, string) ([]discovery.ArtistIdentity, error) {
			return []discovery.ArtistIdentity{artist}, nil
		},
		ActiveArtistURLs: func(context.Context, discovery.Request, int) ([]string, error) {
			return nil, errors.New("artist URLs unavailable")
		},
		SearchSite: func(_ context.Context, site, term string, _ int) (map[string]any, error) {
			switch {
			case site == "exhentai" && term == "alice":
				return nil, errors.New("canonical search timed out")
			case site == "exhentai" && term == "alias":
				return map[string]any{"candidates": []map[string]any{{"url": "https://exhentai.org/g/12/abcdef0123/"}}}, nil
			case site == "pawchive" && term == "alice":
				return nil, nil
			case site == "pawchive" && term == "alias":
				return nil, errors.New("alias search unavailable")
			default:
				return nil, fmt.Errorf("unexpected search: %s %q", site, term)
			}
		},
	})
	res, err := svc.Resolve(t.Context(), "ds", ResolveRequest{Input: "alias", ArtistID: intPtr(7), Sites: []string{"danbooru", "pixiv", "exhentai", "pawchive"}})
	if err != nil || !reflect.DeepEqual(res.Artist, &artist) || len(res.Sources) != 2 || res.Sources[0].ID != "danbooru:artist:7" || res.Sources[1].ID != "exhentai:gallery:12" || res.Sources[1].AliasKeyword != "alias" {
		t.Fatalf("partial resolve: %+v (%v)", res, err)
	}
	wantWarnings := []string{"Danbooru: artist URLs unavailable", "exhentai: canonical search timed out", "pawchive: alias search unavailable"}
	if !reflect.DeepEqual(res.Warnings, wantWarnings) {
		t.Errorf("warnings = %v, want %v", res.Warnings, wantWarnings)
	}
	wantStatus := []SiteStatus{{Site: "danbooru", Authorized: true, State: "ready"}, {Site: "exhentai", Authorized: true, State: "ready"}, {Site: "pawchive", Authorized: true, State: "ready"}}
	if !reflect.DeepEqual(res.SiteStatuses, wantStatus) {
		t.Errorf("statuses = %+v, want %+v", res.SiteStatuses, wantStatus)
	}
}

func TestResolveIndependentSearchSitesParallelAndCancellable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan string, 2)
	svc := New(Dependencies{
		RequireDataset: func(context.Context, string) error { return nil },
		DanbooruReq:    func(context.Context) (discovery.Request, error) { return discovery.Request{}, nil },
		CollectArtists: func(context.Context, discovery.Request, string) ([]discovery.ArtistIdentity, error) { return nil, nil },
		SearchSite: func(ctx context.Context, site, _ string, _ int) (map[string]any, error) {
			started <- site
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	done := make(chan error, 1)
	go func() {
		_, err := svc.Resolve(ctx, "ds", ResolveRequest{Input: "alias", Sites: []string{"exhentai", "pawchive"}})
		done <- err
	}()
	seen := map[string]bool{}
	for range 2 {
		select {
		case site := <-started:
			seen[site] = true
		case <-ctx.Done():
			t.Fatalf("only %v started before the parent deadline", seen)
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || !seen["exhentai"] || !seen["pawchive"] {
		t.Fatalf("canceled parallel search: sites=%v, err=%v", seen, err)
	}
}
