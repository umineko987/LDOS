import { isThumbnailUrl, thumbnailSize, thumbnailUrl, type ThumbnailBounds, type ThumbnailSize } from "#lib/domain/thumbnail.ts";

interface View {
  width: number;
  height: number;
  visible: boolean;
  refresh: () => void;
}

// 所有网格和封面共用一组观察器。只消费浏览器批量交付的尺寸，不在滚动中读布局。
const views = new Map<Element, View>();
let bounds: ResizeObserver;
let visibility: IntersectionObserver;
let resolution: MediaQueryList | undefined;
let density = 1;
let pixelRatio = 1;
let visibleCount = 0;
let densityTimer: number | undefined;

function refreshDensity() {
  if (!resolution || pixelRatio !== window.devicePixelRatio) {
    resolution?.removeEventListener("change", refreshDensity);
    pixelRatio = window.devicePixelRatio;
    resolution = window.matchMedia(`(resolution: ${pixelRatio}dppx)`);
    resolution.addEventListener("change", refreshDensity);
  }
  const next = pixelRatio * (window.visualViewport?.scale ?? 1);
  if (next === density) return;
  density = next;
  for (const view of views.values()) if (view.visible) view.refresh();
}

function syncDensityWatch() {
  if (visibleCount && !document.hidden) {
    window.visualViewport?.addEventListener("resize", refreshDensity);
    refreshDensity();
    // Chromium 只改变 DPR 时可能连分辨率媒体查询和物理像素观察器都不通知。
    // 仅可见期间共用这一次数值比较，不读元素布局。
    densityTimer ??= window.setInterval(() => {
      if (pixelRatio !== window.devicePixelRatio) refreshDensity();
    }, 500);
  } else {
    window.clearInterval(densityTimer);
    densityTimer = undefined;
    window.visualViewport?.removeEventListener("resize", refreshDensity);
    resolution?.removeEventListener("change", refreshDensity);
    resolution = undefined;
  }
}

function setVisible(view: View, visible: boolean) {
  if (view.visible === visible) return;
  const wasEmpty = visibleCount === 0;
  visibleCount += visible ? 1 : -1;
  if (wasEmpty || !visibleCount) syncDensityWatch();
  view.visible = visible;
}

function observe(node: HTMLImageElement, view: View) {
  if (!views.size) {
    bounds = new ResizeObserver((entries) => {
      for (const { target, contentRect } of entries) {
        const item = views.get(target);
        if (!item) continue;
        item.width = contentRect.width;
        item.height = contentRect.height;
        if (item.visible) item.refresh();
      }
    });
    visibility = new IntersectionObserver((entries) => {
      for (const { target, isIntersecting } of entries) {
        const item = views.get(target);
        if (!item) continue;
        setVisible(item, isIntersecting);
        item.refresh();
      }
    });
    document.addEventListener("visibilitychange", syncDensityWatch);
  }
  views.set(node, view);
  bounds.observe(node);
  visibility.observe(node);
}

function unobserve(node: HTMLImageElement, view: View) {
  setVisible(view, false);
  bounds.unobserve(node);
  visibility.unobserve(node);
  views.delete(node);
  if (!views.size) {
    document.removeEventListener("visibilitychange", syncDensityWatch);
  }
}

// 只记录最近成功显示的档位，不持有图片像素；实际资源仍由浏览器的图片缓存管理。
const warm = new Map<string, ThumbnailSize>();
const MAX_WARM = 384;

type Options = Pick<ThumbnailBounds, "imageWidth" | "imageHeight" | "fit" | "zoom"> & { src: string };

/** 调用方用 src 作 key。版本变更时同步卸载旧节点，不让旧请求接管新图。 */
export function thumbnailView(node: HTMLImageElement, options: Options) {
  if (!isThumbnailUrl(options.src)) return;
  const key = thumbnailUrl(options.src, 256);
  const view: View = { width: 0, height: 0, visible: false, refresh };
  let requested: ThumbnailSize | undefined;
  let loaded: ThumbnailSize | undefined;
  let pending: HTMLImageElement | undefined;
  let failed: ThumbnailSize | undefined;
  let naturalWidth = 0;
  let naturalHeight = 0;

  function onload() {
    if (!requested) return;
    loaded = requested;
    if (!naturalWidth) {
      naturalWidth = node.naturalWidth;
      naturalHeight = node.naturalHeight;
    }
    const previous = warm.get(key);
    warm.delete(key);
    warm.set(key, previous && previous > loaded ? previous : loaded);
    if (warm.size > MAX_WARM) warm.delete(warm.keys().next().value!);
    refresh();
  }

  function cancel() {
    if (!pending) return;
    pending.removeAttribute("src");
    pending = undefined;
  }

  function refresh() {
    if (!view.visible || !view.width || !view.height) {
      cancel();
      return;
    }
    if (requested !== loaded) return;
    const known = options.imageWidth && options.imageHeight;
    const size = thumbnailSize({
      width: view.width, height: view.height, fit: options.fit, zoom: options.zoom, dpr: density,
      imageWidth: known ? options.imageWidth : naturalWidth,
      imageHeight: known ? options.imageHeight : naturalHeight,
    });
    if (!loaded) {
      // 冷启动直取所需档位；只有同一版本已有缓存时才先显示缓存图。
      const cached = warm.get(key);
      requested = cached && cached < size ? cached : size;
      node.src = thumbnailUrl(key, requested);
      return;
    }
    if (size <= loaded || size === failed) {
      cancel();
      return;
    }
    const url = thumbnailUrl(key, size);
    if (pending?.getAttribute("src") === url) return;
    cancel();
    const image = new Image();
    pending = image;
    image.crossOrigin = node.crossOrigin;
    image.decoding = "async";
    image.src = url;
    void image.decode().then(() => {
      if (pending !== image) return;
      pending = undefined;
      requested = size;
      node.src = url;
    }, () => {
      if (pending !== image) return;
      pending = undefined;
      failed = size; // 升档失败仍保留已显示的同版本缩略图。
    });
  }

  node.addEventListener("load", onload);
  observe(node, view);
  return {
    update(next: Options) {
      options = next;
      refresh();
    },
    destroy() {
      node.removeEventListener("load", onload);
      unobserve(node, view);
      cancel();
    },
  };
}
