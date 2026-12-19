import { errorEnvelope, mockApi, type ResponseBody } from "./fixtures/api";
import { ATLAS_DATASET, forceRenderer, mockAtlasImages, readyAtlas } from "./fixtures/atlas";
import { mockModelsBackend } from "./fixtures/settings";
import { FakeDatasets } from "./fixtures/datasets";
import { expect, test } from "./fixtures/test";

const status: ResponseBody<"/api/v1/knowledge/status", "get"> = {
  installed: false, installing: false, official_pack_configured: true,
  pack_path: "/models/knowledge.sqlite3", pack_size_bytes: 0, meta: null,
  cache_entries: 0, cache_path: "/runtime/cache", personal_path: "/settings/personal",
  personal_cards: 1, personal_overrides: 1,
  counts: { tags: 0, characters: 0, artists: 0, tag_aliases: 0, tag_implications: 0, tag_near_synonyms: 0 },
};

test("离线词库检查失败后可重试，查看和删除个人预设需二次确认", async ({ page }) => {
  await mockModelsBackend(page);
  let checked = false;
  let deleted = false;
  await mockApi(page, "get", "/api/v1/knowledge/status", () => ({ body: { ...status, personal_cards: deleted ? 0 : 1 } }));
  await mockApi(page, "post", "/api/v1/knowledge/pack/check", () => {
    if (checked) return { body: { ...status, official_pack_version: "2026.12.15" } };
    checked = true;
    return { status: 502, body: errorEnvelope("knowledge_manifest_failed", "清单暂不可用") };
  });
  await mockApi(page, "get", "/api/v1/knowledge/personal/cards", () => ({
    body: { items: deleted ? [] : [{ id: "card1", kind: "character" as const, name: "银羽", looks: ["silver_hair"], notes: "夏装" }] },
  }));
  await mockApi(page, "delete", "/api/v1/knowledge/personal/cards/{id}", (request) => {
    deleted = request.url().endsWith("/card1");
    return { body: { id: "card1", deleted } };
  });
  await page.goto("/#/settings/models");
  const check = page.getByTestId("knowledge-pack-check");
  const sources = page.getByTestId("knowledge-advanced-sources");
  await expect(sources).toBeVisible();
  await expect(page.getByTestId("knowledge-pack-local-path")).toBeHidden();
  await expect(page.getByTestId("knowledge-pack-url")).toBeHidden();
  await sources.locator("summary").click();
  await expect(page.getByTestId("knowledge-pack-local-path")).toBeVisible();
  await expect(page.getByTestId("knowledge-pack-url")).toBeVisible();
  await sources.locator("summary").click();
  await check.click();
  await expect(page.getByText(/清单暂不可用/)).toBeVisible();
  await check.click();
  await expect(page.getByRole("status").filter({ hasText: "官方版本 2026.12.15" }).first()).toBeVisible();
  const presets = page.getByTestId("knowledge-presets");
  await presets.locator("summary").click();
  await expect(presets).toContainText("silver_hair");
  await expect(presets).toContainText("夏装");
  const remove = presets.getByRole("button", { name: "删除预设" });
  await remove.click();
  await presets.getByRole("button", { name: "取消" }).click();
  expect(deleted).toBe(false);
  await remove.click();
  await remove.click();
  await expect(presets).toContainText("个人预设（0）");
  await expect(presets).not.toContainText("银羽");
  expect(deleted).toBe(true);
});

test("图谱未安装词库仍按数据集请求个人标签覆盖", async ({ page }) => {
  const datasets = new FakeDatasets();
  datasets.add({ name: "atlas", members: 23 });
  await datasets.install(page);
  await forceRenderer(page, "canvas2d");
  await mockAtlasImages(page);
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/atlas", readyAtlas({ removed: [] }));
  await mockApi(page, "get", "/api/v1/knowledge/status", status);
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/captions", {
    dataset_id: ATLAS_DATASET, trigger_word: "", etag: "v1",
    items: [{ asset_id: "a1", name: "a.png", text: "oc_ears", tags: ["oc_ears"], state: "normal", version: "v1" }],
  });
  let resolved: unknown;
  await mockApi(page, "post", "/api/v1/knowledge/tags/resolve", (request) => {
    resolved = request.postDataJSON();
    return { body: { installed: false, by_tag: {}, items: [{
      query: "oc_ears", canonical_tag: "oc_ears", found: false, source: "personal_override", override_applied: true,
      danbooru_category: "general", lora_slot: "identity_permanent", post_count: 0, image_action_hint: "" as const,
      aliases: [], implies: [], implied_by: [], other_names: [], near_synonyms: [], deprecated: false,
    }] } };
  });
  await page.goto(`/#/datasets/${ATLAS_DATASET}/atlas`);
  await expect.poll(() => resolved).toMatchObject({ dataset_id: ATLAS_DATASET, tags: ["oc_ears"] });
});
