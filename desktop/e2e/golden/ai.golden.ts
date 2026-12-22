// Exercise the UI and the actual SQLite/Go pipeline. The only model endpoints
// are a private, in-process HTTP server and inputs are synthetic fixtures.
import { createServer } from "node:http";
import { copyFileSync, mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "../fixtures/test";
import { goldenEnv } from "./setup";

test.use({healthyBackend:false});

test("助手、局部修图、降级、审片及撤销只影响当前数据集", async ({ page, request }) => {
  const {apiOrigin,source} = goldenEnv();
  const api = apiOrigin + "/api/v1";
  const root = join(source,"..","image_editor");
  mkdirSync(root, {recursive:true});
  const original = readFileSync(join(source,"a.png"));
  copyFileSync(join(source,"a.png"), join(root,"test.png"));
  const returned = readFileSync(join(source,"e.png"));
  const edits:Buffer[] = [];
  const plans:string[] = [];
  const relay = createServer(async (req,res) => {
    const parts: Buffer[] = [];
    for await (const buf of req) parts.push(buf);
    const raw = Buffer.concat(parts);
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/models") {
      res.end(JSON.stringify({ data: [{ id:"chat-alias" }] }));
    } else if (req.url === "/v1/chat/completions") {
      plans.push(raw.toString());
      res.end(JSON.stringify({choices:[{message:{tool_calls:[{id:"call_a",type:"function",function:{ name:"dataset_stats",arguments:"{}" }}]}}]}));
    } else if (req.url === "/v1/images/edits") {
      edits.push(raw);
      if (edits.length === 1) {
        res.statusCode = 400;
        res.end(JSON.stringify({error:{param:"quality",message:"unsupported quality"}}));
      } else res.end(JSON.stringify({ data: [{b64_json:returned.toString("base64")}] }));
    } else {res.statusCode = 404;res.end("{}");}
  });
  await new Promise<void>(resolve => relay.listen(0,"127.0.0.1",resolve));
  const addr = relay.address();
  if (!addr || typeof addr !== "object") throw Error("missing relay port");
  const url = "http://127.0.0.1:"+addr.port;
  const created:string[] = [];
  const screenshot = async (name:string) => {
    const destination = process.env.LDOS_GOLDEN_SCREENSHOTS;
    if (destination) await page.screenshot({path:join(destination,name+".png")});
  };
  try {
    for (const name of ["修图练习","共享原图"]) {
      const result = await request.post(api+"/datasets", {data:{name,kind:"concept"}});
      expect(result.ok(),await result.text()).toBeTruthy();
      const {dataset_id} = await result.json();
      created.push(dataset_id);
      const attach = await request.post(api+"/datasets/"+dataset_id+"/roots", {data:{path:root}});
      expect(attach.ok(),await attach.text()).toBeTruthy();
    }
    const [first,other] = created;
    const memberList = async () => (await (await request.get(api+"/datasets/"+first+"/members")).json()).items;
    await expect.poll(async () => (await memberList()).length).toBe(1);
    const asset = (await memberList())[0].asset_id;
    const content = async (id:string) => (await request.get(api+"/datasets/"+id+"/assets/"+asset+"/content")).body();
    await page.addInitScript(origin => {
      Object.assign(window, {mygo:{call:async (method:string) => {
        if (method === "Host.BackendStatus") return {state:"ready"};
        if (method === "Host.RuntimeMetadata") return {apiOrigin:origin,backendVersion:null};
        return null;
      }}});
    },apiOrigin);
    const ui = (name:string) => page.getByTestId(name);
    await page.goto("/#/settings/ai");
    await expect(ui("ai-template")).toBeVisible();
    await ui("ai-template").selectOption("relay");
    await ui("ai-name").fill("本机对话");
    await ui("ai-url").fill(url);
    await ui("ai-model").fill("chat-alias");
    await ui("ai-auth").selectOption("none");
    await ui("ai-role-vision").check();
    await ui("ai-save").click();
    await ui("ai-discover").click();
    await expect(ui("ai-profile")).toContainText("发现 1 个模型");
    await ui("ai-add").click();
    await ui("ai-template").selectOption("GPT Image");
    await ui("ai-name").fill("本机修图");
    await ui("ai-url").fill(url+"/v1");
    await ui("ai-model").fill("edit-alias");
    await ui("ai-auth").selectOption("none");
    await ui("ai-save").click();
    await ui("ai-preview").click();
    await expect(ui("ai-request-preview")).toContainText('"store": false');
    await screenshot("settings");
    expect(edits).toHaveLength(0);
    await page.goto("/#/datasets/"+first+"/collect");
    await expect(ui("dataset-editor")).toBeVisible();
    await page.keyboard.press("Control+Shift+A");
    await expect(ui("ai-drawer")).toBeVisible();
    await ui("ai-prompt").fill("检查本地数据集统计");
    await ui("ai-send").click();
    await expect(ui("ai-run").last()).toHaveAttribute("data-status","succeeded");
    await expect(ui("ai-run").last()).toContainText("修图练习");
    expect(plans).toHaveLength(1);
    expect(plans[0]).not.toContain(first);
    expect(plans[0]).not.toContain("test.png");
    expect(plans[0]).not.toContain("修图练习");
    await screenshot("assistant");
    await page.keyboard.press("Escape");
    await ui("dataset-editor").click();
    const canvas = ui("ai-canvas");
    await expect(canvas).toBeVisible();
    await expect.poll(() => canvas.locator("img").first().evaluate(el => (el as HTMLImageElement).naturalWidth)).toBe(512);
    const box = (await canvas.boundingBox())!;
    await page.mouse.move(box.x+box.width*.25,box.y+box.height*.3);
    await page.mouse.down();
    await page.mouse.move(box.x+box.width*.6,box.y+box.height*.5,{steps:8});
    await page.mouse.up();
    await ui("edit-preview").click();
    await expect(ui("edit-preview-record")).toContainText("geometry");
    await screenshot("mask");
    expect(edits).toHaveLength(0);
    await ui("edit-plan").click();
    await expect(ui("ai-approve")).toBeVisible();
    expect(edits).toHaveLength(0);
    await ui("ai-approve").click();
    await expect(ui("ai-proposal")).toContainText("quality");
    await screenshot("proposal");
    expect(edits).toHaveLength(1);
    await ui("ai-fallback").click();
    await expect(ui("ai-approve")).toBeVisible();
    expect(edits).toHaveLength(1);
    await ui("ai-approve").click();
    await ui("ai-review").click();
    await expect(ui("review-verified")).toBeVisible();
    expect(edits).toHaveLength(2);
    expect(edits[0].includes('name="quality"')).toBeTruthy();
    expect(edits[1].includes('name="quality"')).toBeFalsy();
    for(const edit of edits) expect(edit.includes('name="mask"')).toBeTruthy();
    await expect(ui("review-adopt")).toBeDisabled();
    await ui("review-slider").click();
    await ui("review-difference").click();
    await ui("review-compare").click();
    await screenshot("review");
    expect((await content(first)).equals(original)).toBeTruthy();
    await ui("review-ack").check();
    await ui("review-adopt").click();
    await expect(ui("review-undo")).toBeVisible();
    expect((await content(first)).equals(original)).toBeFalsy();
    expect((await content(other)).equals(original)).toBeTruthy();
    expect(readFileSync(join(root,"test.png")).equals(original)).toBeTruthy();
    await ui("review-undo").click();
    await expect(ui("review-restore")).toBeVisible();
    expect((await content(first)).equals(original)).toBeTruthy();
    await ui("review-return").click();
    await ui("ai-continue").click();
    await expect(ui("ai-run").last()).toHaveAttribute("data-status","succeeded");
    await ui("ai-history").click();
    await expect(ui("ai-assistant")).toContainText("检查本地数据集统计");
    await page.keyboard.press("Escape");
    await page.setViewportSize({width:1600,height:900});
    await page.keyboard.press("Control+Shift+A");
    await expect(ui("ai-assistant")).toBeVisible();
    await expect(ui("ai-drawer")).toHaveCount(0);
    await screenshot("pinned");
  } finally {
    for (const id of created) await request.delete(api+"/datasets/"+id);
    relay.closeAllConnections();
    relay.close();
  }
});
