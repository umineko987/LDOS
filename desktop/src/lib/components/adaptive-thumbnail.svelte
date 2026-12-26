<script lang="ts">
  import type { HTMLImgAttributes } from "svelte/elements";

  import { isThumbnailUrl, type ThumbnailFit } from "#lib/domain/thumbnail.ts";

  import { thumbnailView } from "./thumbnail-view.ts";

  let {
    src,
    alt,
    ref = $bindable(null),
    fit = "contain",
    imageWidth,
    imageHeight,
    zoom = 1,
    ...attrs
  }: Omit<HTMLImgAttributes, "srcset" | "sizes"> & {
    src: string;
    alt: string;
    ref?: HTMLImageElement | null;
    fit?: ThumbnailFit;
    imageWidth?: number | null;
    imageHeight?: number | null;
    /** CSS transform 的缩放倍数；ResizeObserver 只报告变换前尺寸。 */
    zoom?: number;
  } = $props();

  // 自适应图片的 src 只由 thumbnailView 管理。即使传 undefined，Svelte
  // 在虚拟网格更新展开属性时也会清掉节点上已经加载的地址。
  const source = $derived(isThumbnailUrl(src) ? {} : { src });
</script>

{#key src}
  <img
    bind:this={ref}
    crossorigin="anonymous"
    loading="lazy"
    decoding="async"
    draggable="false"
    {...attrs}
    {alt}
    {...source}
    style:object-fit={fit}
    use:thumbnailView={{ src, fit, imageWidth, imageHeight, zoom }}
  />
{/key}

<style>
  img:not([src]) {
    visibility: hidden;
  }
</style>
