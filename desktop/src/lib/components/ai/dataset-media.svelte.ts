import { useApi } from "#lib/api/context.ts";
import { useEvent } from "#lib/events/context.svelte.ts";
import { assetContentPath, assetThumbnailPath } from "#lib/api/queries/captions.ts";

/** Dataset surfaces opt in explicitly. Shared gallery components keep using originals. */
export function useDatasetMedia(dataset: () => string | undefined | null) {
  const api = useApi();
  let revision = $state(0);
  useEvent("dataset.updated", event => {
    if (event.dataset_id === dataset() && ["image_adopt","image_restore","image_undo"].includes(event.reason ?? "")) revision++;
  });
  useEvent("resync", () => revision++);
  return (asset: string, thumb?: 256 | 512, original = false) => {
    const id = dataset();
    if (!id) return api.resourceUrl(thumb ? assetThumbnailPath(asset,thumb) : assetContentPath(asset));
    const base = `/api/v1/datasets/${encodeURIComponent(id)}/assets/${encodeURIComponent(asset)}`;
    const params = new URLSearchParams();
    if (thumb) params.set("size", String(thumb));
    if (original) params.set("version", "original");
    if (revision) params.set("v", String(revision));
    return api.resourceUrl(base + (thumb ? "/thumbnail" : "/content") + (params.size ? "?" + params : ""));
  };
}
