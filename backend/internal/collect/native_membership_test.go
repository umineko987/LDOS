package collect

import (
	"ldos/backend/internal/gallerycatalog"
	"testing"
)

func TestNativePartialWorkRemainsSelectable(t *testing.T) {
	items := []BrowseItem{{ID: "81", MediaCount: 8, nativePageCount: 8, Downloadable: true, LocalState: "in_dataset"}}
	assets := map[gallerycatalog.NativeImageKey]string{}
	for i := 1; i <= 6; i++ {
		assets[gallerycatalog.NativeImageKey{Site: "pixiv", WorkID: "81", Page: i}] = "asset"
	}
	assets[gallerycatalog.NativeImageKey{Site: "danbooru", WorkID: "81", Page: 7}] = "other source"
	markNativeMembership("pixiv", items, assets)
	if items[0].ExistingImageCount != 6 || items[0].LocalState != "none" || !items[0].Downloadable {
		t.Fatalf("partial must allow re-submission: %+v", items[0])
	}
}
