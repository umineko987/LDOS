import { createServer } from "node:http";
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "../fixtures/test";
import { capture } from "./capture";
import { goldenEnv } from "./setup";

test.use({ healthyBackend: false });

test("工作室文本工具只发送确认的词频或单条描述，保留选区、跳过冲突并整批撤销", async ({ page, request }) => {
  const { apiOrigin, source } = goldenEnv();
  const api = apiOrigin + "/api/v1";
  const root = join(source, "..", "text_workspace");
  mkdirSync(root, { recursive: true });
  const input = [
    "A train passes beneath a pink sky by the sea.",
    "A full moon rises above quiet rooftops.",
    "A coastal railway curves toward the setting sun.",
    "Power lines cross the dark blue sky.",
    "A seaside path catches the evening light.",
    "The clouds reflect the moonlight.",
    "A single figure stands by the crossing.",
    "",
    "Do not send this excluded text.",
  ];
  const originals = input.map((text) => (text ? "This image shows " + text[0]!.toLowerCase() + text.slice(1) : ""));
  const names = input.map(
    (_, i) => ["coast", "moonrise", "railway", "wires", "seaside", "clouds", "crossing", "quiet", "excluded"][i]!,
  );
  const metadata = new Map<string, string>();
  for (const [i, name] of names.entries()) {
    const tags =
      i === 8
        ? "excluded_only"
        : "dusk_style, painterly, soft_light, sky, " +
          (i % 2 ? "moon, night" : "sunset, ocean, train") +
          (i < 2 ? ", watermark" : "") +
          (i === 2 ? ", lowres" : "") +
          (i < 5 ? ", railway" : "");
    copyFileSync(join(process.cwd(), "static", i % 2 ? "moonrise.webp" : "sunset.webp"), join(root, name + ".webp"));
    metadata.set(name + ".txt", tags);
    metadata.set(name + ".caption", originals[i]!);
  }
  for (const [name, text] of metadata) writeFileSync(join(root, name), text);
  const sent: string[] = [];
  let release!: () => void;
  const proceed = new Promise<void>((done) => (release = done));
  const relay = createServer(async (req, res) => {
    const parts: Buffer[] = [];
    for await (const buf of req) parts.push(buf);
    const raw = Buffer.concat(parts).toString();
    sent.push(raw);
    const body = JSON.parse(raw);
    const prompt = JSON.parse(body.messages.at(-1).content);
    const content = prompt.frequencies
      ? JSON.stringify({
          items: [
            { tag: "painterly", decision: "bind", reason: "笔触贯穿整组，可由画风触发词吸收。", count: 999 },
            { tag: "soft_light", decision: "bind", reason: "柔光是这组画面稳定的风格特征。" },
            { tag: "ocean", decision: "keep", reason: "环境随场景变化，保留以便换景。" },
            { tag: "night", decision: "keep", reason: "保留时间信息，避免把夜色绑定到画风。" },
            { tag: "watermark", decision: "inspect", reason: "核对角落是否有署名或水印。" },
            { tag: "lowres", decision: "remove", reason: "这是质量标记，不描述可控的画面内容。" },
            { tag: "railway", decision: "check", reason: "铁路出现次数多于列车，可查看是否漏标。" },
            { tag: "hallucinated", decision: "bind", reason: "Not present in the provided frequencies" },
          ],
        })
      : prompt.caption
          .replace(/^This image shows (.)/, (_: string, start: string) => start.toUpperCase())
          .replace("pink sky", "coral sky")
          .replace("dark blue", "deep blue")
          .replace("quiet rooftops", "the rooftops");
    if (prompt.frequencies && body.stream) {
      res.setHeader("Content-Type", "text/event-stream");
      const part = (value: string, more: boolean) =>
        "data: " +
        JSON.stringify({ choices: [{ delta: { content: value }, finish_reason: more ? null : "stop" }] }) +
        "\n\n";
      res.write(part(content.slice(0, 24), true));
      await proceed;
      res.end(part(content.slice(24), false) + "data: [DONE]\n\n");
      return;
    }
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ choices: [{ message: { content }, finish_reason: "stop" }] }));
  });
  await new Promise<void>((resolve) => relay.listen(0, "127.0.0.1", resolve));
  const addr = relay.address();
  if (!addr || typeof addr !== "object") throw Error("no fake relay port");
  const created: string[] = [];
  let provider: { id: string; revision: number } | undefined;
  let preference: { id: string } | undefined;
  try {
    for (const name of ["海岸暮色 · 画风", "海岸暮色 · 共享图"]) {
      const ds = await request.post(api + "/datasets", {
        data: {
          name,
          kind: "style",
          trigger_word: "dusk_style",
          config: { brief: { styleMode: "absorb_medium" }, unrelated: "private_value" },
        },
      });
      expect(ds.ok(), await ds.text()).toBeTruthy();
      const { dataset_id } = await ds.json();
      created.push(dataset_id);
      const attach = await request.post(api + "/datasets/" + dataset_id + "/roots", { data: { path: root } });
      expect(attach.ok(), await attach.text()).toBeTruthy();
    }
    const base = api + "/datasets/" + created[0];
    const captions = async (track = "tags", other = false) =>
      (await (await request.get(api + "/datasets/" + created[Number(other)] + "/captions?track=" + track)).json())
        .items as { name: string; version: string; overlay: boolean; asset_id: string; text: string }[];
    await expect.poll(async () => (await captions()).length).toBe(9);
    const removed = (await captions()).find((i) => i.name === "excluded.webp")!;
    const decision = await request.post(base + "/decisions", {
      data: { stage: "clean", asset_ids: [removed.asset_id], decision: "exclude" },
    });
    expect(decision.ok()).toBeTruthy();
    const service = await request.post(api + "/ai/services", {
      data: {
        name: "写作练习",
        capability: "text",
        template: "ollama",
        base_url: "http://127.0.0.1:" + addr.port + "/v1",
        model: "studio-writer",
        default: true,
      },
    });
    expect(service.ok(), await service.text()).toBeTruthy();
    provider = await service.json();
    const saved = await request.post(api + "/ai/preferences", {
      data: { instruction: "Keep descriptions concise and objective." },
    });
    expect(saved.ok()).toBeTruthy();
    preference = await saved.json();
    await page.addInitScript((origin) => {
      Object.assign(window, {
        mygo: {
          call: async (method: string) =>
            method === "Host.BackendStatus"
              ? { state: "ready" }
              : method === "Host.RuntimeMetadata"
                ? { apiOrigin: origin, backendVersion: null }
                : null,
        },
      });
    }, apiOrigin);
    await page.setViewportSize({ width: 1440, height: 900 });
    const ui = (id: string) => page.getByTestId(id);
    await page.goto("/#/datasets/" + created[0] + "/tag");
    await ui("tag-view-mode").locator('[data-value="studio"]').click();
    await ui("audit-open").click();
    await expect(ui("audit-count")).toContainText("8 张图");
    await expect(ui("tag-audit")).toContainText("不发送图片");
    await ui("audit-instruction").fill("保留海岸与天空的场景控制。");
    expect(sent).toHaveLength(0);
    await ui("audit-start").click();
    await expect(ui("tag-audit")).toContainText("已接收 24 个字符");
    release();
    const audit = ui("audit-results");
    await expect(audit).toBeVisible();
    await expect(audit).not.toContainText("hallucinated");
    await expect(audit.locator('[data-tag="painterly"]')).toContainText("8 张图");
    await expect(audit.locator('[data-tag="watermark"]')).toContainText("2 张图");
    expect(sent).toHaveLength(1);
    expect(sent[0]).toContain("Keep descriptions concise");
    expect(sent[0]).toContain("保留海岸");
    expect((await (await request.get(base)).json()).config.tag_blacklist).toBeUndefined();
    await audit.locator('[data-group="bind"] h3 input').check();
    await capture(page, "tag-audit");
    await audit.locator('[data-tag="watermark"] [data-action="focus"]').click();
    await expect(ui("studio-count")).toHaveAttribute("data-count", "2");
    await ui("evidence-filter-back").click();
    await ui("audit-open").click();
    await expect(audit.locator('[data-tag="painterly"] input')).toBeChecked();
    await ui("audit-remember").click();
    const overrides = api + "/knowledge/personal/overrides";
    await expect
      .poll(async () =>
        (await (await request.get(overrides)).json()).items
          .filter((item: { lora_slot: string }) => item.lora_slot === "style_medium")
          .map((item: { tag: string }) => item.tag)
          .sort(),
      )
      .toEqual(["painterly", "soft_light"]);
    await ui("audit-blacklist").click();
    await expect(audit.locator('[data-tag="painterly"]')).toContainText("已在黑名单");
    await page.keyboard.press("Escape");
    const history = ui("studio-history");
    await history.locator('[data-kind="blacklist"] [data-action="undo"]').click();
    await expect.poll(async () => (await (await request.get(base)).json()).config.tag_blacklist).toBeUndefined();
    await ui("audit-open").click();
    await audit.locator('[data-tag="lowres"] input').check();
    await ui("audit-delete").click();
    await expect(ui("studio-op-stats")).toHaveAttribute("data-changes", "1");
    await ui("studio-op-apply").click();
    await expect.poll(async () => (await captions()).some((item) => item.text.includes("lowres"))).toBeFalsy();
    await history.locator('[data-kind="ops"] [data-action="undo"]').first().click();
    await expect.poll(async () => (await captions()).some((item) => item.text.includes("lowres"))).toBeTruthy();
    expect(sent).toHaveLength(1);
    await ui("tag-view-mode").locator('[data-value="prose"]').click();
    await ui("rewrite-open").click();
    await ui("rewrite-scope").selectOption("all");
    await expect(ui("rewrite-count")).toHaveText("7");
    await ui("rewrite-preset").selectOption("cleanup");
    await expect(ui("rewrite-instruction")).toHaveValue(/This image shows/);
    await ui("rewrite-trial").click();
    await expect(ui("rewrite-summary")).toContainText("改动 3");
    expect(sent).toHaveLength(4);
    await ui("rewrite-run").click();
    await expect(ui("rewrite-summary")).toContainText("改动 7");
    expect(sent).toHaveLength(8);
    const rows = ui("rewrite-row");
    await expect(rows.first().locator("del").first()).toBeVisible();
    await expect(rows.first().locator("ins").first()).toBeVisible();
    await rows.nth(1).locator('input[type="checkbox"]').uncheck();
    await capture(page, "rewrite-diff");
    await rows.first().locator('[data-action="edit"]').click();
    await rows.first().locator("textarea").fill("Reviewed by hand.");
    const originalRows = await captions("prose");
    const id = await rows.nth(2).getAttribute("data-asset");
    const conflicting = originalRows.find((item) => item.asset_id === id)!;
    const manual = await request.put(base + "/captions/" + id + "?track=prose", {
      data: { text: "Manual concurrent edit", expected_version: conflicting.version },
    });
    expect(manual.ok()).toBeTruthy();
    await ui("rewrite-apply").click();
    await expect(ui("rewrite-notice")).toContainText("跳过 1 条版本冲突");
    const after = await captions("prose");
    expect(after.filter((item) => item.overlay)).toHaveLength(6);
    expect(after.some((item) => item.text === "Reviewed by hand.")).toBeTruthy();
    expect(after.some((item) => item.text === "Manual concurrent edit")).toBeTruthy();
    await page.keyboard.press("Escape");
    await history.locator('[data-kind="ops"] [data-action="undo"]').first().click();
    await expect.poll(async () => (await captions("prose")).filter((i) => i.overlay).length).toBe(1);
    expect((await captions("prose", true)).every((item) => !item.overlay)).toBeTruthy();
    for (const [name, text] of metadata) expect(readFileSync(join(root, name), "utf8")).toBe(text);
    for (const raw of sent) {
      for (const key of [
        "excluded_only",
        "excluded text",
        ".webp",
        "private_value",
        root,
        "asset_id",
        "data:image",
        "image_url",
        "input_image",
        ".caption",
        created[0]!,
      ])
        expect(raw).not.toContain(key);
      expect(raw).toContain("Keep descriptions concise");
    }
  } finally {
    for (const id of created) await request.delete(api + "/datasets/" + id);
    if (provider) await request.delete(api + "/ai/services/" + provider.id + "?revision=" + provider.revision);
    if (preference) await request.delete(api + "/ai/preferences/" + preference.id);
    for (const tag of ["painterly", "soft_light"])
      await request.delete(api + "/knowledge/personal/overrides?scope=global&tag=" + tag);
    release();
    relay.closeAllConnections();
    relay.close();
  }
});
