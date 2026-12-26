export type ThumbnailSize = 256 | 512 | 768 | 1024;
export type ThumbnailFit = "contain" | "cover";

function tier(edge: number): ThumbnailSize {
  if (edge <= 256) return 256;
  if (edge <= 512) return 512;
  if (edge <= 768) return 768;
  return 1024;
}

export interface ThumbnailBounds {
  width: number;
  height: number;
  imageWidth?: number | null;
  imageHeight?: number | null;
  fit?: ThumbnailFit;
  dpr?: number;
  zoom?: number;
}

/** 以整张图实际绘制的长边选档。cover 要计入被裁掉的部分，contain 不计留白。 */
export function thumbnailSize({
  width, height, imageWidth, imageHeight, fit = "contain", dpr = 1, zoom = 1,
}: ThumbnailBounds): ThumbnailSize {
  let edge = Math.max(width, height);
  if (imageWidth && imageWidth > 0 && imageHeight && imageHeight > 0) {
    const scale = fit === "cover" ? Math.max(width / imageWidth, height / imageHeight) : Math.min(width / imageWidth, height / imageHeight);
    edge = scale * Math.max(imageWidth, imageHeight);
  }
  // 普通屏也为线稿保留缩小采样余量，HiDPI 则按物理像素，不再叠乘。
  return tier(edge * zoom * Math.max(1.5, dpr));
}

export function assetThumbnailPath(assetId: string, size: ThumbnailSize = 256): string {
  return `/api/v1/gallery/assets/${encodeURIComponent(assetId)}/thumbnail?size=${tier(size)}`;
}

export function assetContentPath(assetId: string): string {
  return `/api/v1/gallery/assets/${encodeURIComponent(assetId)}/content`;
}

export function isThumbnailUrl(src: string): boolean {
  return /^(?:[^?#]*\/)?api\/v1\/(?:gallery|datasets\/[^/?#]+)\/assets\/[^/?#]+\/thumbnail(?:[?#]|$)/.test(src);
}

/** 只替换 size，保留地址形式、版本、签名的编码和顺序；原图和随包样图不参与选档。 */
export function thumbnailUrl(src: string, size: ThumbnailSize): string {
  if (!isThumbnailUrl(src)) return src;
  const hash = src.indexOf("#");
  const end = hash === -1 ? src.length : hash;
  const query = src.indexOf("?");
  const value = tier(size);
  if (query === -1 || query > end) return `${src.slice(0, end)}?size=${value}${src.slice(end)}`;
  const params = src.slice(query + 1, end);
  const field = /(^|&)size(?:=[^&]*)?(?=&|$)/;
  if (field.test(params)) {
    return src.slice(0, query + 1) + params.replace(field, `$1size=${value}`) + src.slice(end);
  }
  return `${src.slice(0, end)}${params ? "&" : ""}size=${value}${src.slice(end)}`;
}
