import { describe, expect, it } from "vitest";

import { assetContentPath, assetThumbnailPath, thumbnailSize, thumbnailUrl } from "./thumbnail.ts";

describe("缩略图选档", () => {
  it("小图和普通网格不共用模糊的 256 档；双倍屏按实际像素选档", () => {
    const portrait = { imageWidth: 832, imageHeight: 1216 };
    expect(thumbnailSize({ ...portrait, width: 96, height: 128, dpr: 2 })).toBe(256);
    expect(thumbnailSize({ ...portrait, width: 138, height: 185 })).toBe(512);
    expect(thumbnailSize({ ...portrait, width: 138, height: 185, dpr: 2 })).toBe(512);
    expect(thumbnailSize({ ...portrait, width: 224, height: 300, dpr: 2 })).toBe(768);
    expect(thumbnailSize({ ...portrait, width: 224, height: 300, zoom: 4 })).toBe(1024);
  });

  it("横图裁切作封面要覆盖格高，完整浏览只看扣除留白后的长边", () => {
    const landscape = { imageWidth: 1600, imageHeight: 1000 };
    const hero = { width: 210, height: 300, ...landscape };
    expect(thumbnailSize({ ...hero, fit: "contain" })).toBe(512);
    expect(thumbnailSize({ ...hero, fit: "cover" })).toBe(768);
    expect(thumbnailSize({ ...hero, fit: "cover", dpr: 2 })).toBe(1024);
    const gallery = { width: 99, height: 132, fit: "cover" as const };
    expect(thumbnailSize(gallery)).toBe(256);
    expect(thumbnailSize({ ...gallery, ...landscape })).toBe(512);
    expect(thumbnailSize({ ...landscape, width: 138, height: 185, fit: "contain" })).toBe(256);
  });
});

describe("缩略图地址", () => {
  it("编码素材 ID，只发后端支持的四个档位", () => {
    expect(assetContentPath("a/b")).toBe("/api/v1/gallery/assets/a%2Fb/content");
    expect(assetThumbnailPath("a/1")).toBe("/api/v1/gallery/assets/a%2F1/thumbnail?size=256");
    for (const size of [256, 512, 768, 1024] as const) {
      expect(assetThumbnailPath("a/1", size)).toBe(`/api/v1/gallery/assets/a%2F1/thumbnail?size=${size}`);
    }
    expect(assetThumbnailPath("a1", 128 as 256)).toBe("/api/v1/gallery/assets/a1/thumbnail?size=256");
    expect(assetThumbnailPath("a1", 4096 as 1024)).toBe("/api/v1/gallery/assets/a1/thumbnail?size=1024");
  });

  it("升档不丢采用版、原版选择或签名，不重编码查询串", () => {
    const path = "http://127.0.0.1:3111/api/v1/datasets/d%2F1/assets/a%20b/thumbnail";
    expect(thumbnailUrl(`${path}?rev=3&size=256&v=8&sig=a%2fb+z%20j#size=256`, 768)).toBe(
      `${path}?rev=3&size=768&v=8&sig=a%2fb+z%20j#size=256`,
    );
    expect(thumbnailUrl("/api/v1/datasets/d/assets/a/thumbnail?version=original", 512)).toBe(
      "/api/v1/datasets/d/assets/a/thumbnail?version=original&size=512",
    );
    expect(thumbnailUrl("api/v1/gallery/assets/a/thumbnail#rev=4", 1024)).toBe("api/v1/gallery/assets/a/thumbnail?size=1024#rev=4");
  });

  it("不改随包图、原图或查询串里带缩略图地址的普通资源", () => {
    for (const src of ["/moonrise.webp", "/api/v1/datasets/d/assets/a/content?v=2", "/sample?url=/api/v1/gallery/assets/a/thumbnail?size=256"]) {
      expect(thumbnailUrl(src, 768)).toBe(src);
    }
  });
});
