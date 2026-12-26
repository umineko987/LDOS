import { createServer } from "node:http";
import { copyFileSync, existsSync, mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "../fixtures/test";
import { goldenEnv } from "./setup";

test.use({ healthyBackend: false });

test("双卡设置、离线图片检查、单张修图、审片及撤销只影响当前数据集", async ({ page, request }) => {
  const { apiOrigin, source } = goldenEnv();
  const api = apiOrigin + "/api/v1";
  const root = join(source, "..", "image_editor");
  mkdirSync(root, { recursive: true });
  const original = readFileSync(join(source, "a.png"));
  copyFileSync(join(source, "a.png"), join(root, "test.png"));
  const returned = readFileSync(join(source, "e.png"));
  const edits: Buffer[] = [];
  const textRequests: string[] = [];
  const relay = createServer(async (req, res) => {
    const parts: Buffer[] = [];
    for await (const buf of req) parts.push(buf);
    const raw = Buffer.concat(parts);
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/models") {
      res.end(JSON.stringify({ data: [{ id: "vision-alias" }] }));
    } else if (req.url === "/v1/chat/completions") {
      textRequests.push(raw.toString());
      res.end(JSON.stringify({ choices: [{ message: { content: "unused" } }] }));
    } else if (req.url === "/v1/images/edits") {
      edits.push(raw);
      res.end(JSON.stringify({ data: [{ b64_json: returned.toString("base64") }] }));
    } else {
      res.statusCode = 404;
      res.end("{}");
    }
  });
  await new Promise<void>((resolve) => relay.listen(0, "127.0.0.1", resolve));
  const addr = relay.address();
  if (!addr || typeof addr !== "object") throw Error("missing relay port");
  const url = "http://127.0.0.1:" + addr.port;
  const created: string[] = [];
  const screenshot = async (name: string) => {
    const destination = process.env.LDOS_GOLDEN_SCREENSHOTS;
    if (destination) await page.screenshot({ path: join(destination, name + ".png") });
  };
  try {
    for (const name of ["修图练习", "共享原图"]) {
      const result = await request.post(api + "/datasets", { data: { name, kind: "concept" } });
      expect(result.ok(), await result.text()).toBeTruthy();
      const { dataset_id } = await result.json();
      created.push(dataset_id);
      const attach = await request.post(api + "/datasets/" + dataset_id + "/roots", { data: { path: root } });
      expect(attach.ok(), await attach.text()).toBeTruthy();
    }
    const [first, other] = created;
    const memberList = async () => (await (await request.get(api + "/datasets/" + first + "/members")).json()).items;
    await expect.poll(async () => (await memberList()).length).toBe(1);
    const asset = (await memberList())[0].asset_id;
    const content = async (id: string) =>
      (await request.get(api + "/datasets/" + id + "/assets/" + asset + "/content")).body();
    await page.addInitScript((origin) => {
      Object.assign(window, {
        mygo: {
          call: async (method: string) => {
            if (method === "Host.BackendStatus") return { state: "ready" };
            if (method === "Host.RuntimeMetadata") return { apiOrigin: origin, backendVersion: null };
            return null;
          },
        },
      });
    }, apiOrigin);
    const ui = (name: string) => page.getByTestId(name);
    const auth = api + "/ai/chatgpt/authorizations";
    const start = await request.post(auth, { data: { language: "zh-CN" } });
    expect(start.ok(), await start.text()).toBeTruthy();
    const login = await start.json();
    expect(login.status).toBe("pending");
    expect(new URL(login.url).hostname).toBe("127.0.0.1");
    expect((await (await request.delete(auth + "/" + login.id)).json()).status).toBe("cancelled");
    for (const path of ["/agent/sessions", "/agent/runs", "/ai/providers"])
      expect((await request.get(api + path)).status()).toBe(404);
    await page.goto("/#/datasets/" + first + "/collect");
    await ui("dataset-editor").waitFor();
    await page.keyboard.press("Control+i");
    await expect(ui("inspection-summary")).toContainText("1 / 1");
    await expect(ui("inspection-untagged")).toContainText("1");
    await expect(ui("inspection-low_resolution")).toContainText("1");
    await expect(ui("ai-diagnostics").locator("input, textarea")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(ui("ai-diagnostics")).toBeHidden();
    await page.keyboard.press("Control+k");
    await ui("command-palette").getByRole("combobox").fill("AI 服务");
    await page.locator('[data-command-id="nav.settings.ai"]').click();
    await expect(ui("ai-chatgpt-login")).toBeVisible();
    await ui("add-text-service").click();
    await ui("service-template").selectOption("ollama");
    await ui("service-address").fill(url);
    await ui("service-discover").click();
    await ui("service-model-list").selectOption("vision-alias");
    await expect(ui("service-model")).toHaveValue("vision-alias");
    expect((await (await request.get(api + "/ai/services")).json()).items).toHaveLength(0);
    await ui("service-primary").check();
    await ui("service-save").click();
    await expect(ui("ai-text-card")).toContainText("vision-alias");
    await expect(ui("ai-chatgpt-login")).toBeVisible();
    await ui("ai-preferences-toggle").click();
    await ui("ai-preference-input").fill("Use concise English");
    await page.getByRole("button", { name: "保存偏好" }).click();
    await expect(ui("ai-preferences").locator("li")).toContainText("Use concise English");
    await ui("ai-preferences-toggle").click();
    await page.goto("/#/datasets/" + first + "/collect");
    await ui("dataset-editor").click();
    await ui("ai-tab-ai").click();
    await expect(ui("edit-no-service")).toContainText("文本账号不用于修图");
    await ui("edit-no-service").locator("..").getByRole("link").click();
    await ui("add-image-service").click();
    await ui("service-template").selectOption("compatible");
    await ui("service-address").fill(url);
    await ui("service-model").fill("gpt-image-1");
    await ui("service-editor").locator("summary").click();
    await ui("service-price").fill("0.25");
    await ui("service-primary").check();
    await screenshot("image-settings");
    await ui("service-save").click();
    await expect(ui("ai-image-card")).toContainText("gpt-image-1");
    await expect(ui("ai-chatgpt-login")).toBeVisible();
    await screenshot("settings");
    await page.goto("/#/datasets/" + first + "/collect");
    await ui("dataset-editor").click();
    await ui("ai-tab-ai").click();
    await expect(ui("edit-observer")).toHaveValue("");
    await expect(ui("edit-observer").locator("option")).toContainText(["仅本机像素检查", "vision-alias"]);
    const canvas = ui("ai-canvas");
    await expect(canvas).toBeVisible();
    await expect
      .poll(() =>
        canvas
          .locator("img")
          .first()
          .evaluate((el) => (el as HTMLImageElement).naturalWidth),
      )
      .toBe(512);
    const box = (await canvas.boundingBox())!;
    await page.mouse.move(box.x + box.width * 0.25, box.y + box.height * 0.3);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width * 0.6, box.y + box.height * 0.5, { steps: 8 });
    await page.mouse.up();
    await ui("edit-prompt").fill("repair the selected region");
    await expect(ui("edit-disclosure")).toContainText("1 张图片");
    await expect(ui("edit-disclosure")).toContainText("1 次生成请求");
    await expect(ui("edit-disclosure")).not.toContainText("vision-alias");
    await expect(ui("edit-disclosure")).toContainText("每张最多 1 轮");
    await expect(ui("edit-disclosure")).toContainText("gpt-image-1");
    await expect(ui("edit-disclosure")).toContainText("0.25");
    await screenshot("mask");
    expect(edits).toHaveLength(0);
    await ui("edit-generate").click();
    await expect(ui("review-verified")).toBeVisible();
    expect(edits).toHaveLength(1);
    expect(edits[0].includes('name="mask"')).toBeTruthy();
    for (const sensitive of [first, "test.png", "修图练习", "Use concise English"])
      expect(edits[0].includes(sensitive)).toBeFalsy();
    await ui("review-slider").click();
    await ui("review-difference").click();
    await ui("review-compare").click();
    await page.keyboard.down("Space");
    await page.keyboard.up("Space");
    await screenshot("review");
    expect((await content(first)).equals(original)).toBeTruthy();
    if (await ui("review-ack").count()) {
      await expect(ui("review-adopt")).toBeDisabled();
      await ui("review-ack").check();
    }
    await ui("review-adopt").click();
    await expect(ui("review-undo")).toBeVisible();
    expect((await content(first)).equals(original)).toBeFalsy();
    expect((await content(other)).equals(original)).toBeTruthy();
    expect(readFileSync(join(root, "test.png")).equals(original)).toBeTruthy();
    await ui("review-undo").click();
    await expect(ui("review-restore")).toBeVisible();
    expect((await content(first)).equals(original)).toBeTruthy();
    await ui("editor-close").click();
    await expect(ui("ai-editor")).toBeHidden();
    // A private annotation changes local evidence for this dataset only.
    const base = api + "/datasets/" + first;
    const inspect = async (id: string) => {
      const response = await request.get(api + "/datasets/" + id + "/inspection");
      expect(response.ok(), await response.text()).toBeTruthy();
      const raw = await response.text();
      for (const value of ["test.png", root, "private_sample", "Use concise English", "image_editor"])
        expect(raw).not.toContain(value);
      return response.json();
    };
    const items = (await (await request.get(base + "/captions")).json()).items;
    const edit = await request.put(base + "/captions/" + asset, {
      data: { text: "private_sample", expected_version: items[0].version },
    });
    expect(edit.ok(), await edit.text()).toBeTruthy();
    const typed = await inspect(first);
    expect(typed.tags_read).toBe(1);
    expect(typed.groups).not.toContainEqual(expect.objectContaining({ kind: "untagged" }));
    expect((await inspect(other)).groups).toContainEqual(expect.objectContaining({ kind: "untagged", count: 1 }));
    expect(existsSync(join(root, "test.txt"))).toBeFalsy();
    const decision = await request.post(base + "/decisions", {
      data: { stage: "clean", asset_ids: [asset], decision: "exclude" },
    });
    expect(decision.ok(), await decision.text()).toBeTruthy();
    const excluded = await inspect(first);
    expect(excluded.output_count).toBe(0);
    expect(excluded.groups).toEqual([{ kind: "user", stage: "clean", count: 1, asset_ids: [asset] }]);
    expect((await inspect(other)).output_count).toBe(1);
    expect(textRequests).toEqual([]);
    expect(edits).toHaveLength(1);
  } finally {
    for (const id of created) await request.delete(api + "/datasets/" + id);
    relay.closeAllConnections();
    relay.close();
  }
});
