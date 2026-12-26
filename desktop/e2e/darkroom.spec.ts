import type { Page } from "@playwright/test";
import type { components } from "../src/lib/api/schema";
import { mockApi } from "./fixtures/api";
import { FakeDatasets } from "./fixtures/datasets";
import { FakeCaptions } from "./fixtures/captions";
import { FakeTagger } from "./fixtures/tagger";
import { expect, test } from "./fixtures/test";

type Schema = components["schemas"];
type Status = Schema["AIImageEditResult"];
const image: Schema["AIService"] = {
  id: "edit",
  revision: 8,
  name: "Studio",
  model: "local-test",
  capabilities: ["image_edit"],
  defaults: ["image_edit"],
  template: "compatible",
  base_url: "http://127.0.0.1:1234",
  local: true,
  needs_key: false,
  has_key: false,
  stream: false,
  can_choose_stream: false,
  system_proxy: false,
  unit_price: 0.02,
  currency: "USD",
};
const vision: Schema["AIService"] = {
  ...image,
  id: "vision",
  revision: 7,
  name: "Inspector",
  model: "cloud-vision",
  base_url: "https://observe.example.com/v1",
  local: false,
  can_observe: true,
  capabilities: ["text"],
  defaults: ["text"],
  unit_price: 0.03,
};
const waiting: Status = { request_id: "", state: "idle", items: [], requests: 0, max_requests: 0, max_rounds: 0 };
function version(asset_id: string, blocked = false): Schema["AIImageVersion"] {
  return {
    id: "v-" + asset_id,
    asset_id,
    dataset_id: "d",
    parent_id: "",
    current_id: "",
    revision: 0,
    base_content_version: 1,
    base_revision: 0,
    current: false,
    created_at: 1_680_000_000,
    state: blocked ? "risk" : "candidate",
    width: 800,
    height: 640,
    detail: {
      method: "ai",
      prompt: "edit",
      selection: { feather: 2, strokes: [{ kind: "invert" }] },
      quality: { outside_verified: !blocked, warnings: blocked ? ["visible_watermark"] : [] },
      adoption_blocked: blocked ? "unverified_mask" : undefined,
    },
  };
}
async function start(page: Page, services: Schema["AIService"][] = [image], versions: Schema["AIImageVersion"][] = []) {
  const datasets = new FakeDatasets();
  const id = datasets.add({ name: "Darkroom", members: 3, trigger_word: "sks" });
  await datasets.install(page);
  const captions = new FakeCaptions(datasets),
    tagger = new FakeTagger();
  const rows = [1, 2, 3].map((i) => ({
    asset_id: "a2-00" + i,
    name: "sample-" + i + ".png",
    width: 800,
    height: 640,
    version_id: "",
    revision: 0,
    content_version: 1,
    conflict: false,
    pending: 0,
  }));
  for (const item of rows) {
    captions.set(item.asset_id, "sks, blue");
    tagger.score(item.asset_id, { blue: 0.75 });
  }
  await tagger.install(page, datasets);
  await captions.install(page, tagger);
  await page.route(
    (url) => /^\/api\/v1\/datasets\/[^/]+\/assets\/[^/]+\/(?:thumbnail|content)$/.test(url.pathname),
    (route) => route.fulfill({ path: "static/sunset.webp", contentType: "image/webp" }),
  );
  await mockApi(page, "get", "/api/v1/ai/services", { items: services });
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/darkroom", () => ({
    body: {
      items: rows.map((row) => ({ ...row, pending: versions.filter((v) => v.asset_id === row.asset_id).length })),
    },
  }));
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/image-versions", (req) => ({
    body: {
      items: versions.filter((v) => v.asset_id === new URL(req.url()).searchParams.get("asset_id")),
      history: [],
    },
  }));
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/image-edits", waiting);
  const ui = (key: string) => page.getByTestId(key);
  await page.goto("/#/datasets/" + id + "/tag");
  await ui("tag-view-mode").waitFor({ timeout: 20_000 });
  await ui("tag-view-mode").locator('[data-value="studio"]').click();
  const cells = ui("virtual-grid").locator("[data-index]");
  await expect(cells).toHaveCount(3);
  return { ui, cells, rows };
}
async function mask(page: Page) {
  const canvas = page.getByTestId("ai-canvas");
  await expect(canvas.locator("img").first()).toBeVisible();
  const box = (await canvas.boundingBox())!;
  await page.mouse.move(box.x + box.width * 0.24, box.y + box.height * 0.68);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width * 0.6, box.y + box.height * 0.76, { steps: 7 });
  await page.mouse.up();
}

test("单图校对直达、无服务说明、窄窗口原地裁切和退出后返回校对", async ({ page }) => {
  const { ui, cells } = await start(page, []);
  await cells.first().click();
  await page.keyboard.press("Enter");
  await ui("studio-triage-edit").click();
  await page.setViewportSize({ width: 880, height: 600 });
  await expect(ui("dark-image")).toHaveCount(1);
  await expect(ui("crop-save")).toBeEnabled();
  await expect(ui("ai-editor")).toHaveCSS("width", "880px");
  await ui("ai-tab-ai").click();
  await expect(ui("edit-no-service")).toContainText("文本账号不用于修图");
  await expect(ui("edit-prompt")).toHaveCount(0);
  await ui("ai-tab-crop").click();
  await ui("crop-1:1").click();
  await expect(ui("crop-size")).toContainText("640 × 640");
  await ui("editor-close").click();
  await expect(ui("studio-triage")).toBeVisible();
});
test("本机修图不默认分享给云端文字服务，单轮拒答保留原指令与蒙版，可切外部软件", async ({ page }) => {
  const { ui, cells } = await start(page, [image, vision]);
  const sent: Schema["AIImageEdit"][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/image-edits", (req) => {
    const payload: Schema["AIImageEdit"] = req.postDataJSON();
    sent.push(payload);
    return {
      body: {
        request_id: payload.request_id,
        state: "complete" as const,
        requests: 2,
        max_requests: 2,
        max_rounds: 1,
        items: payload.items.map((row) => ({
          asset_id: row.asset_id,
          state: "failed" as const,
          round: 1,
          requests: 1,
          issue: "refused",
        })),
      },
    };
  });
  await cells.first().click();
  await cells.nth(1).click({ modifiers: ["Control"] });
  await cells.nth(1).click({ button: "right" });
  await ui("studio-context-edit-many").click();
  await ui("ai-tab-ai").click();
  await expect(ui("edit-no-vision")).toContainText("单轮");
  await expect(ui("edit-observer")).toHaveValue("");
  await expect(ui("edit-generate")).toBeDisabled();
  await expect(ui("edit-need-mask")).toContainText("2 张");
  await mask(page);
  await expect(ui("edit-need-mask")).toContainText("1 张");
  await ui("dark-image").nth(1).click();
  await ui("ai-tool-brush").click();
  await mask(page);
  await ui("edit-prompt").fill("clean corner");
  await expect(ui("edit-disclosure")).toContainText("本机");
  await expect(ui("edit-disclosure")).toContainText("0.04");
  await expect(ui("edit-disclosure")).not.toContainText("Inspector");
  await expect(ui("edit-generate")).toBeEnabled();
  await ui("edit-generate").click();
  await expect(ui("edit-issue")).toContainText("拒绝");
  await expect(ui("edit-prompt")).toHaveValue("clean corner");
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({ max_rounds: 1, max_requests: 2 });
  expect(sent[0]?.items.map((item) => item.selection?.strokes[0]?.kind)).toEqual(["rect", "brush"]);
  expect(sent[0]?.observer_id).toBeUndefined();
  expect(sent[0]?.observer_revision).toBeUndefined();
  await ui("edit-switch-external").click();
  await expect(ui("dark-external")).toBeVisible();
  await ui("ai-tab-ai").click();
  await expect(ui("edit-prompt")).toHaveValue("clean corner");
  await expect(ui("edit-generate")).toBeEnabled();
  expect(sent).toHaveLength(1);
});
test("主动选择云端观察，区分当前图和隐藏勾选，停批后风险候选仍提示可能计费", async ({ page }) => {
  const versions: Schema["AIImageVersion"][] = [];
  const { ui, cells, rows } = await start(page, [image, vision], versions);
  const sent: Schema["AIImageEdit"][] = [];
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/image-edits", (request) => {
    const body: Schema["AIImageEdit"] = request.postDataJSON();
    sent.push(body);
    const candidate = version(rows[0]!.asset_id);
    candidate.state = "risk";
    candidate.detail.quality!.warnings = ["observation_failed"];
    versions.push(candidate);
    const status: Status = {
      request_id: body.request_id,
      state: "stopped",
      max_requests: body.max_requests,
      max_rounds: body.max_rounds,
      requests: 3,
      items: [
        {
          asset_id: candidate.asset_id,
          state: "risk",
          requests: 3,
          round: 1,
          issue: "timeout",
          uncertain: true,
          version_id: candidate.id,
        },
        { asset_id: rows[1]!.asset_id, state: "stopped", requests: 0, round: 0 },
      ],
    };
    return { body: status };
  });
  await cells.first().click();
  await ui("studio-edit").click();
  await ui("ai-tab-ai").click();
  await expect(ui("edit-generate")).toBeDisabled();
  await ui("edit-observer").selectOption("vision");
  await expect(ui("edit-disclosure")).toContainText("5 次请求");
  await ui("edit-observer").selectOption("");
  await expect(ui("edit-generate")).toBeDisabled();
  await ui("edit-observer").selectOption("vision");
  await ui("dark-scope").selectOption("all");
  await ui("dark-image").nth(1).click();
  await expect(ui("edit-current-excluded")).toBeVisible();
  await ui("edit-whole").check();
  await ui("dark-scope").selectOption("incoming");
  await expect(ui("dark-image")).toHaveCount(1);
  await expect(ui("edit-hidden")).toContainText("1 张");
  await expect(ui("edit-disclosure")).toContainText("2 张图片");
  await expect(ui("edit-disclosure")).toContainText("9 次请求");
  await expect(ui("edit-disclosure")).toContainText("云端 · Inspector · cloud-vision · observe.example.com");
  await expect(ui("edit-disclosure")).toContainText("1 张另发整图预览");
  await expect(ui("edit-disclosure")).toContainText("0.23");
  await ui("dark-show-selected").click();
  await expect(ui("dark-image")).toHaveCount(2);
  await expect(ui("edit-hidden")).toHaveCount(0);
  expect(sent).toHaveLength(0);
  await ui("edit-generate").click();
  await expect(ui("review-issue")).toContainText("可能已送达并计费");
  await expect(ui("edit-summary")).toContainText("已停止");
  await expect(ui("dark-pending")).toContainText("待审版本 · 1");
  await expect(ui("dark-scope")).toHaveValue("queue");
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({
    provider_id: image.id,
    provider_revision: image.revision,
    observer_id: vision.id,
    observer_revision: vision.revision,
    max_rounds: 2,
    max_requests: 9,
    items: [
      { asset_id: rows[0]!.asset_id, mode: "auto" },
      { asset_id: rows[1]!.asset_id, mode: "whole" },
    ],
  });
  await ui("review-back").click();
  await expect(ui("edit-issue")).toContainText("可能已送达并计费");
  await ui("dark-scope").selectOption("selected");
  await expect(ui("dark-image")).toHaveCount(1);
  await expect(ui("dark-image")).toContainText("sample-2");
  await ui("edit-observer").selectOption("");
  await expect(ui("edit-disclosure")).toContainText("每张最多 1 轮");
  await expect(ui("edit-disclosure")).toContainText("1 次请求");
  await expect(ui("edit-disclosure")).toContainText("1 张发送整图");
  await expect(ui("edit-disclosure")).not.toContainText("Inspector");
  expect(sent).toHaveLength(1);
});

test("托管中途停止只取消当前任务，已完成图进入原地审片，未完成图仍勾选", async ({ page }) => {
  const versions: Schema["AIImageVersion"][] = [];
  const { ui, cells, rows } = await start(page, [{ ...image, can_observe: true }], versions);
  const posts: Schema["AIImageEdit"][] = [];
  const stops: string[] = [];
  let status: Status = waiting;
  await mockApi(page, "get", "/api/v1/datasets/{dataset_id}/image-edits", () => ({ body: status }));
  await mockApi(page, "post", "/api/v1/datasets/{dataset_id}/image-edits", (req) => {
    const body: Schema["AIImageEdit"] = req.postDataJSON();
    posts.push(body);
    versions.push(version(rows[0]!.asset_id));
    status = {
      state: "running",
      request_id: body.request_id,
      max_rounds: 2,
      max_requests: 15,
      requests: 4,
      items: rows.map((row, i) => ({
        asset_id: row.asset_id,
        state: i === 0 ? "ready" : i === 1 ? "locating" : "waiting",
        version_id: i === 0 ? versions[0]!.id : undefined,
        requests: i === 0 ? 3 : i === 1 ? 1 : 0,
        round: i === 0 ? 1 : 0,
      })),
    };
    return { body: status };
  });
  await mockApi(page, "delete", "/api/v1/datasets/{dataset_id}/image-edits/{request_id}", (req) => {
    stops.push(req.url().split("/").at(-1)!);
    status = {
      ...status,
      state: "stopped",
      items: status.items.map((row) => (row.version_id ? row : { ...row, state: "stopped" })),
    };
    return { body: status };
  });
  await cells.first().click();
  await page.keyboard.press("Control+a");
  await ui("studio-edit").click();
  await ui("ai-tab-ai").click();
  await expect(ui("edit-disclosure")).toContainText("15 次请求");
  await expect(ui("edit-observer")).toHaveValue(image.id);
  await ui("edit-observer").selectOption("");
  await expect(ui("edit-generate")).toBeDisabled();
  await expect(ui("edit-need-mask")).toContainText("3 张");
  await ui("edit-observer").selectOption(image.id);
  await ui("edit-generate").click();
  await expect(ui("edit-progress")).toContainText("1/3");
  await expect(ui("editor-close")).toBeDisabled();
  await ui("edit-stop").click();
  await expect(ui("review-verified")).toBeVisible();
  await expect(ui("edit-summary")).toContainText("已停止");
  expect(stops).toEqual([posts[0]!.request_id]);
  await ui("review-back").click();
  await expect(ui("dark-pick").first()).not.toBeChecked();
  await expect(ui("dark-pick").nth(1)).toBeChecked();
  await expect(ui("edit-disclosure")).toContainText("2 张图片");
  expect(posts).toHaveLength(1);
});
test("蒙版外未通过硬校验的候选没有确认或批量采用通道", async ({ page }) => {
  const { ui, cells } = await start(page, [image], [version("a2-001", true), version("a2-002")]);
  await cells.first().click();
  await ui("studio-edit").click();
  await expect(ui("review-blocked")).toContainText("阻止采用");
  await expect(ui("review-adopt")).toBeDisabled();
  await expect(ui("review-ack")).toHaveCount(0);
  await expect(ui("review-mark")).toHaveCount(0);
  await ui("review-skip").click();
  await expect(ui("review-verified")).toBeVisible();
  await expect(ui("review-adopt")).toBeEnabled();
});
