import { createServer } from "node:http";
import { existsSync, mkdirSync, readFileSync, writeFileSync, renameSync, statSync } from "node:fs";
import { join } from "node:path";
import type { Page } from "@playwright/test";
import { expect, test } from "../fixtures/test";
import { capture } from "./capture";
import { goldenEnv } from "./setup";
import type { components } from "../../src/lib/api/schema";

test.use({ healthyBackend: false });
type Schema = components["schemas"];

// Render the bundled sample art into deterministic local fixtures. Only this
// isolated test page has the clean reference needed by the fake image service.
async function sample(
  page: Page,
  scene: string,
  mode: "marked" | "clean" | "external",
  patch?: { w: number; h: number },
) {
  const data = readFileSync(join(process.cwd(), "static", scene + ".webp")).toString("base64");
  const base64 = await page.evaluate(
    async ({ data, mode, patch }) => {
      const img = new Image();
      img.src = "data:image/webp;base64," + data;
      await img.decode();
      const canvas = document.createElement("canvas");
      const w = 1280,
        h = 1024;
      canvas.width = patch?.w ?? w;
      canvas.height = patch?.h ?? h;
      const ctx = canvas.getContext("2d")!;
      if (mode === "external") ctx.filter = "saturate(62%) hue-rotate(22deg)";
      ctx.drawImage(img, canvas.width - w, canvas.height - h, w, h);
      if (mode === "marked") {
        ctx.font = "bold 42px sans-serif";
        ctx.fillStyle = "#fff";
        ctx.shadowColor = "#191327";
        ctx.shadowBlur = 7;
        ctx.shadowOffsetY = 2;
        ctx.fillText("LDOS   /   TEST", 910, 957);
      }
      return canvas.toDataURL("image/png").split(",")[1]!;
    },
    { data, mode, patch },
  );
  return Buffer.from(base64, "base64");
}
async function rgba(page: Page, png: Buffer) {
  const result = await page.evaluate(async (data) => {
    const img = new Image();
    img.src = "data:image/png;base64," + data;
    await img.decode();
    const cv = document.createElement("canvas");
    cv.width = img.naturalWidth;
    cv.height = img.naturalHeight;
    const ctx = cv.getContext("2d")!;
    ctx.drawImage(img, 0, 0);
    const pixels = ctx.getImageData(0, 0, cv.width, cv.height).data;
    const pieces: string[] = [];
    for (let i = 0; i < pixels.length; i += 16384) pieces.push(String.fromCharCode(...pixels.subarray(i, i + 16384)));
    return btoa(pieces.join(""));
  }, png.toString("base64"));
  return Buffer.from(result, "base64");
}

async function connect(page: Page, apiOrigin: string) {
  await page.addInitScript((origin) => {
    Object.assign(window, {
      mygo: {
        call: async (method: string, key: string) => {
          if (method === "Host.BackendStatus") return { state: "ready" };
          if (method === "Host.RuntimeMetadata") return { apiOrigin: origin, backendVersion: null };
          if ("fakeHost" in window && typeof window.fakeHost === "function") return window.fakeHost(method, key);
          return null;
        },
      },
    });
  }, apiOrigin);
}

async function rotatedJPEG(page: Page, width: number, height: number, orientation: 6 | 8) {
  const base64 = await page.evaluate(
    ({ width, height }) => {
      const canvas = document.createElement("canvas");
      canvas.width = width;
      canvas.height = height;
      const ctx = canvas.getContext("2d")!;
      ctx.fillStyle = "#226688";
      ctx.fillRect(0, 0, width / 2, height);
      return canvas.toDataURL("image/jpeg", 0.95).split(",")[1]!;
    },
    { width, height },
  );
  const jpeg = Buffer.from(base64, "base64");
  // APP1 Exif segment with a single big-endian TIFF orientation tag.
  const exif = Buffer.from("ffe100224578696600004d4d002a00000008000101120003000000010000000000000000", "hex");
  exif.writeUInt16BE(orientation, 28);
  return Buffer.concat([jpeg.subarray(0, 2), exif, jpeg.subarray(2)]);
}

test("暗房按 JPEG 视觉方向裁切，切图后重算预设，拖动与方向键使用同一像素坐标", async ({ page, request }) => {
  const { apiOrigin, source } = goldenEnv();
  const root = join(source, "..", "oriented_crops");
  mkdirSync(root, { recursive: true });
  writeFileSync(join(root, "01-clockwise.jpg"), await rotatedJPEG(page, 400, 300, 6));
  writeFileSync(join(root, "02-counterclockwise.jpg"), await rotatedJPEG(page, 320, 160, 8));
  const api = apiOrigin + "/api/v1/datasets";
  const create = await request.post(api, { data: { name: "方向裁切", kind: "style" } });
  expect(create.ok(), await create.text()).toBeTruthy();
  const { dataset_id } = await create.json();
  const ds = api + "/" + dataset_id;
  try {
    const attach = await request.post(ds + "/roots", { data: { path: root } });
    expect(attach.ok(), await attach.text()).toBeTruthy();
    const ui = (id: string) => page.getByTestId(id);
    const members = async () =>
      (await (await request.get(ds + "/darkroom")).json()).items as Schema["DarkroomMember"][];
    await expect.poll(async () => (await members()).length).toBe(2);
    const [first, second] = await members();
    const save = async (id: string, expected: Schema["ImageCropBox"]) => {
      await ui("crop-save").click();
      await expect(ui("dark-review")).toBeVisible();
      const versions = await request.get(ds + "/image-versions?asset_id=" + id);
      const [result] = (await versions.json()).items as Schema["AIImageVersion"][];
      expect(result?.detail.crop).toEqual(expected);
      const png = await (await request.get(ds + "/assets/" + id + "/content")).body();
      expect([png.readUInt32BE(16), png.readUInt32BE(20)]).toEqual([expected.width, expected.height]);
    };
    await connect(page, apiOrigin);
    await page.goto("/#/datasets/" + dataset_id + "/collect");
    await ui("dataset-editor").click();
    await ui("dark-scope").selectOption("all");
    await expect(ui("dark-image")).toHaveCount(2);
    await expect(ui("crop-size")).toContainText("252 × 336");
    await ui("crop-3:4").click();
    await expect(ui("crop-size")).toContainText("300 × 400");
    await expect(ui("crop-save")).toBeDisabled();
    await ui("crop-1:1").click();
    await expect(ui("crop-size")).toContainText("300 × 300");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Shift+ArrowDown");
    await save(first!.asset_id, { x: 0, y: 61, width: 300, height: 300 });

    await ui("dark-image").nth(1).click();
    await expect(ui("crop-size")).toContainText("160 × 160");
    await ui("crop-free").click();
    await expect(ui("crop-size")).toContainText("134 × 269");
    const canvas = (await ui("ai-canvas").boundingBox())!;
    await page.mouse.move(canvas.x + canvas.width / 2, canvas.y + canvas.height / 2);
    await page.mouse.down();
    await page.mouse.move(canvas.x + canvas.width, canvas.y + canvas.height, { steps: 6 });
    await page.mouse.up();
    await page.keyboard.press("ArrowLeft");
    await page.keyboard.press("Shift+ArrowUp");
    await page.setViewportSize({ width: 880, height: 600 });
    await save(second!.asset_id, { x: 25, y: 41, width: 134, height: 269 });
    await ui("editor-close").click();
  } finally {
    await request.delete(ds);
  }
});

test("全屏暗房 · 拖框裁切、外部副本、自动定位与两轮复核、版本恢复和原盘隔离", async ({ page, request, context }) => {
  const { apiOrigin, source } = goldenEnv();
  const api = apiOrigin + "/api/v1";
  const root = join(source, "..", "private_edits");
  const scratch = join(source, "..", "..", "darkroom-copies");
  mkdirSync(root, { recursive: true });
  const renderer = await context.newPage();
  const files = ["01-coast.png", "02-moon.png", "03-shore.png"];
  const scenes = ["sunset", "moonrise", "sunset"];
  const originals = await Promise.all(scenes.map((scene) => sample(renderer, scene, "marked")));
  files.forEach((name, i) => writeFileSync(join(root, name), originals[i]!));
  const external = await sample(renderer, scenes[0]!, "external");
  const clean = await sample(renderer, scenes[0]!, "clean");
  const created: string[] = [],
    services: Schema["AIService"][] = [];
  const route: string[] = [];
  const edits: { size: number; prompt: string; mask: boolean }[] = [];
  const defects: string[] = [];
  let opened = "",
    editor = "",
    target = -1,
    round = 0;
  const relay = createServer(async (req, res) => {
    try {
      const chunks: Buffer[] = [];
      for await (const chunk of req) chunks.push(chunk);
      const raw = Buffer.concat(chunks);
      for (const text of [root, "01-coast.png", "私有修图练习", ...created])
        if (raw.includes(text)) defects.push("leaked " + text);
      res.setHeader("Content-Type", "application/json");
      if (req.url === "/v1/chat/completions") {
        const locating = raw.includes("Locate the specific");
        route.push(locating ? "locate" : "observe");
        if (locating) {
          target++;
          round = 0;
        }
        const body = JSON.parse(raw.toString());
        if (
          body.messages.at(-1).content.filter((p: { type: string }) => p.type === "image_url").length !==
          (locating ? 1 : 2)
        )
          defects.push("wrong observation context");
        const reply = locating
          ? { boxes: [{ x: 0.6875, y: 0.859375, width: 0.296875, height: 0.109375 }] }
          : { residual: round === 1, seam: false, subject_changed: target === 1 };
        res.end(JSON.stringify({ choices: [{ message: { content: JSON.stringify(reply) } }] }));
        return;
      }
      if (req.url !== "/v1/images/edits") throw Error("Unexpected request " + req.url);
      route.push("edit");
      round++;
      const form = await new Response(new Uint8Array(raw), {
        headers: { "Content-Type": req.headers["content-type"]! },
      }).formData();
      const file = form.get("image") ?? form.get("image[]");
      if (!file || typeof file === "string") throw Error("Missing input patch");
      const patch = Buffer.from(await file.arrayBuffer());
      const w = patch.readUInt32BE(16),
        h = patch.readUInt32BE(20);
      edits.push({ size: w * h, prompt: String(form.get("prompt")), mask: form.has("mask") });
      // A no-op first result and a visually clean second patch exercise both
      // deterministic checks and the observer. This fake cannot call a real API.
      const restored = round === 1 ? patch : await sample(renderer, scenes[target]!, "clean", { w, h });
      res.end(JSON.stringify({ data: [{ b64_json: restored.toString("base64") }] }));
    } catch (e) {
      defects.push(String(e));
      res.statusCode = 400;
      res.end("{}");
    }
  });
  await new Promise<void>((resolve) => relay.listen(0, "127.0.0.1", resolve));
  const addr = relay.address();
  if (!addr || typeof addr !== "object") throw Error("Missing port");
  const base_url = "http://127.0.0.1:" + addr.port + "/v1";
  const ui = (id: string) => page.getByTestId(id);
  try {
    for (const name of ["私有修图练习", "共享图集"]) {
      const create = await request.post(api + "/datasets", { data: { name, kind: "style" } });
      expect(create.ok(), await create.text()).toBeTruthy();
      const { dataset_id } = await create.json();
      created.push(dataset_id);
      const attach = await request.post(api + "/datasets/" + dataset_id + "/roots", { data: { path: root } });
      expect(attach.ok(), await attach.text()).toBeTruthy();
    }
    const ds = api + "/datasets/" + created[0];
    const members = async () =>
      (await (await request.get(ds + "/darkroom")).json()).items as Schema["DarkroomMember"][];
    await expect.poll(async () => (await members()).length).toBe(files.length);
    const first = (await members())[0]!;
    expect(first.name).toBe(files[0]);
    const content = async (index = 0) =>
      (await request.get(api + "/datasets/" + created[index] + "/assets/" + first.asset_id + "/content")).body();
    const versions = async () =>
      (await (await request.get(ds + "/image-versions?asset_id=" + first.asset_id)).json())
        .items as Schema["AIImageVersion"][];
    await page.exposeFunction("fakeHost", async (method: string, key: string) => {
      if (method === "Host.ImageEditor") {
        if (key === "choose") editor = "Krita";
        if (key === "default") editor = "";
        return editor;
      }
      if (method === "Host.OpenImageCopy") {
        if (!/^[a-f0-9-]{36}$/.test(key)) throw Error("Expected ticket id");
        opened = join(scratch, key, "edit.png");
        if (!existsSync(opened)) throw Error("Missing edit.png");
      }
      return null;
    });
    await connect(page, apiOrigin);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/#/datasets/" + created[0] + "/collect");
    const cells = ui("virtual-grid").locator("[data-index]");
    await cells.first().click();
    await page.keyboard.press("Space");
    await ui("viewer-edit").click();
    await expect(ui("ai-editor")).toBeVisible();
    await expect(ui("dark-image")).toHaveCount(1);
    await ui("dark-scope").selectOption("all");
    await expect(ui("dark-image")).toHaveCount(3);
    await ui("crop-3:4").click();
    await expect(ui("crop-size")).toContainText("768 × 1024");
    const frame = ui("crop-frame");
    const r = (await frame.boundingBox())!;
    await page.mouse.move(r.x + r.width / 2, r.y + r.height / 2);
    await page.mouse.down();
    await page.mouse.move(r.x + r.width / 2 - 74, r.y + r.height / 2, { steps: 5 });
    await page.mouse.up();
    expect((await frame.boundingBox())!.x).toBeLessThan(r.x - 65);
    await capture(page, "crop");
    const corner = frame.locator('[data-corner="se"]');
    const c = (await corner.boundingBox())!;
    await page.mouse.move(c.x + 3, c.y + 3);
    await page.mouse.down();
    await page.mouse.move(c.x - 72, c.y - 96, { steps: 8 });
    await page.mouse.up();
    await expect(ui("crop-small")).toBeVisible();
    await ui("crop-save").click();
    await expect(ui("dark-review")).toBeVisible();
    const cropped = (await versions())[0]!;
    expect(cropped.detail.method).toBe("crop");
    const box = cropped.detail.crop!;
    expect(box.width * 4).toBe(box.height * 3);
    const currentPNG = await content();
    expect(currentPNG.readUInt32BE(16)).toBe(box.width);
    expect(currentPNG.readUInt32BE(20)).toBe(box.height);
    const before = await rgba(renderer, originals[0]!);
    const after = await rgba(renderer, currentPNG);
    const expected = Buffer.concat(
      Array.from({ length: box.height }, (_, y) => {
        const off = ((box.y + y) * 1280 + box.x) * 4;
        return before.subarray(off, off + box.width * 4);
      }),
    );
    expect(after.equals(expected)).toBe(true);
    await expect(ui("ai-candidate-image").locator("img")).toBeVisible();
    const world = (await ui("ai-candidate-image").boundingBox())!;
    const child = (await ui("ai-candidate-image").locator("img").boundingBox())!;
    expect(Math.abs(child.x - world.x - (box.x / 1280) * world.width)).toBeLessThan(1);
    expect(Math.abs(child.width - (world.width * box.width) / 1280)).toBeLessThan(1);
    await ui("review-slider").click();
    await page.keyboard.down("Space");
    await expect(ui("review-hold")).toHaveAttribute("aria-pressed", "true");
    await page.keyboard.up("Space");
    await ui("review-difference").click();
    await ui("review-compare").click();
    await capture(page, "crop-compare");
    expect((await content(1)).equals(originals[0]!)).toBe(true);
    await ui("editor-close").click();
    if (await ui("viewer").isVisible()) await page.keyboard.press("Escape");
    await expect(ui("image-edited").first()).toBeVisible();
    await page.goto("/#/datasets/" + created[0] + "/tag");
    await ui("tag-view-mode").locator('[data-value="studio"]').click();
    await expect(ui("studio").getByTestId("image-edited")).toBeVisible();
    await cells.first().click({ button: "right" });
    await ui("studio-context-edit").click();
    await ui("review-original").click();
    await expect(ui("crop-size")).toBeVisible();
    await expect.poll(async () => (await members())[0]?.version_id).toBe("");
    expect((await content()).equals(originals[0]!)).toBe(true);
    await ui("ai-tab-external").click();
    await ui("copy-choose").click();
    await expect(ui("copy-software")).toHaveText("Krita");
    await ui("copy-open").click();
    await expect(ui("copy-status")).toContainText("等待");
    expect(statSync(opened).mode & 0o777).toBe(0o600);
    expect((await rgba(renderer, readFileSync(opened))).equals(before)).toBe(true);
    await capture(page, "external-waiting");
    writeFileSync(opened, external.subarray(0, 1200));
    await ui("copy-read").click();
    await expect(ui("copy-status")).toContainText("不完整");
    await expect(ui("review-adopt")).toHaveCount(0);
    const save = (bytes: Buffer) => {
      writeFileSync(opened + ".new", bytes);
      renameSync(opened + ".new", opened);
    };
    save(clean);
    await expect(ui("copy-status")).toContainText("最新保存");
    await expect(ui("review-adopt")).toBeEnabled();
    const old = (await versions()).find((v) => v.state === "candidate")!;
    const second = await sample(renderer, scenes[1]!, "external");
    // Save again while the rejection is in flight, before the next copy poll.
    await page.route(
      ds + "/image-versions",
      (route) => {
        save(second);
        return route.continue();
      },
      { times: 1 },
    );
    await ui("review-reject").click();
    await expect.poll(async () => (await versions()).find((v) => v.id === old.id)?.state).toBe("rejected");
    await expect.poll(async () => (await versions()).some((v) => v.state === "candidate" && v.id !== old.id)).toBe(true);
    expect(readFileSync(opened).equals(second)).toBe(true);
    await expect(ui("review-adopt")).toBeEnabled();
    await capture(page, "external");
    expect((await content()).equals(originals[0]!)).toBe(true);
    // The adoption check must see a newer save and require another review.
    let replaceOnRead = true;
    await page.route(ds + "/external-edits/*/read", (route) => {
      if (replaceOnRead && route.request().method() === "POST" && route.request().postDataJSON().force) {
        replaceOnRead = false;
        save(external);
      }
      return route.continue();
    });
    await ui("review-adopt").click();
    await expect(ui("dark-notice")).toContainText("请复核最新保存");
    expect((await content()).equals(originals[0]!)).toBe(true);
    await expect(ui("review-adopt")).toBeEnabled();
    await ui("review-adopt").click();
    await expect(ui("review-original")).toBeVisible();
    await expect.poll(() => existsSync(opened)).toBe(false);
    expect((await rgba(renderer, await content())).equals(await rgba(renderer, external))).toBe(true);
    await ui("review-original").click();
    await expect(ui("review-restore")).toBeVisible();
    await ui("editor-close").click();
    for (const config of [
      { capability: "image_edit", template: "compatible", name: "局部精修", model: "studio-edit", unit_price: 0.25 },
      { capability: "text", template: "ollama", name: "本机观察", model: "studio-vision", unit_price: 0.01 },
    ]) {
      const response = await request.post(api + "/ai/services", { data: { ...config, base_url, default: true } });
      expect(response.ok(), await response.text()).toBeTruthy();
      services.push(await response.json());
    }
    await cells.first().click();
    await cells.nth(1).click({ modifiers: ["Control"] });
    await ui("studio-edit").click();
    await expect(ui("dark-image")).toHaveCount(2);
    await ui("ai-tab-ai").click();
    await expect(ui("edit-observer")).toHaveValue("");
    await expect(ui("edit-generate")).toBeDisabled();
    await ui("edit-observer").selectOption(services[1]!.id);
    await expect(ui("edit-disclosure")).toContainText("2 张图片");
    await expect(ui("edit-disclosure")).toContainText("studio-vision");
    await expect(ui("edit-disclosure")).toContainText("10 次请求");
    await expect(ui("edit-disclosure")).toContainText("1.06");
    await ui("edit-rounds-3").click();
    await expect(ui("edit-disclosure")).toContainText("14 次请求");
    await ui("edit-rounds-2").click();
    await expect(ui("edit-generate")).toBeEnabled();
    await capture(page, "autonomous-plan");
    expect(route).toEqual([]);
    await ui("edit-generate").click();
    await expect(ui("edit-progress")).toBeVisible();
    await expect(ui("edit-summary")).toContainText("10 / 10");
    expect(defects).toEqual([]);
    expect(route).toEqual([
      "locate",
      "edit",
      "observe",
      "edit",
      "observe",
      "locate",
      "edit",
      "observe",
      "edit",
      "observe",
    ]);
    expect(edits.every((row) => !row.mask && row.size < 1280 * 1024)).toBe(true);
    expect(edits[1]!.size).toBeGreaterThan(edits[0]!.size);
    expect(edits[1]!.prompt).not.toBe(edits[0]!.prompt);
    await expect(ui("review-verified")).toBeVisible();
    await expect(ui("dark-review")).toContainText("自动定位");
    await expect(ui("review-adopt")).toBeEnabled();
    await expect(ui("dark-pending")).toContainText("2");
    await capture(page, "autonomous-review");
    await ui("review-mark").check();
    await expect(ui("review-bulk")).toContainText("1");
    await capture(page, "autonomous-marked");
    await ui("review-mark").uncheck();
    await expect(ui("review-bulk")).toHaveCount(0);
    await ui("review-slider").click();
    await capture(page, "autonomous-slider");
    await ui("review-difference").click();
    await capture(page, "autonomous-difference");
    await ui("review-compare").click();
    await ui("review-skip").click();
    await expect(ui("dark-review")).toContainText("主体可能");
    await expect(ui("review-adopt")).toBeDisabled();
    await capture(page, "autonomous-risk");
    await ui("review-ack").check();
    await ui("review-adopt").click();
    await expect(ui("dark-pending")).toContainText("1");
    await ui("dark-pending").click();
    await expect(ui("review-adopt")).toBeEnabled();
    await ui("review-adopt").click();
    await expect(ui("dark-pending")).toHaveCount(0);
    expect((await rgba(renderer, await content())).equals(await rgba(renderer, clean))).toBe(true);
    await ui("review-undo").click();
    await expect(ui("review-restore")).toBeVisible();
    expect((await content()).equals(originals[0]!)).toBeTruthy();
    await ui("review-restore").click();
    await expect(ui("review-original")).toBeVisible();
    await ui("dark-history").getByTestId("dark-version").filter({ hasText: "无损裁切" }).click();
    await ui("review-restore").click();
    await expect.poll(async () => (await members())[0]?.version_id).toBe(cropped.id);
    await ui("review-original").click();
    await expect.poll(async () => (await members())[0]?.version_id).toBe("");
    await ui("editor-close").click();
    expect((await content(1)).equals(originals[0]!)).toBe(true);
    for (const [i, file] of files.entries()) expect(readFileSync(join(root, file)).equals(originals[i]!)).toBe(true);
    expect(route.length).toBe(10);
  } finally {
    for (const d of created) await request.delete(api + "/datasets/" + d);
    for (const p of services) await request.delete(api + "/ai/services/" + p.id + "?revision=" + p.revision);
    relay.closeAllConnections();
    relay.close();
    await renderer.close();
  }
});
