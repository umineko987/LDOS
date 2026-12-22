import { describe, expect, it } from "vitest";
import { createApi } from "#lib/api/client.ts";
import { batchEnd, live, media, newProvider, parseParameters, supports, type Run, type Schema } from "./model.ts";
import { autoMasks, bulkSelection, point } from "./mask.ts";
import { localScope, mergeRuns } from "./state.svelte.ts";

function run(id: string, revision: number, created_at = 1): Run {
  return {id, revision, created_at, status:"waiting_approval", index:0, scope:{}, steps:["clean_run","dedup_run","tag_run","image_edit"].map(tool => ({tool}))} as Run;
}

describe("Assistant scopes and approvals", () => {
  it("separates visible context labels from the server scope, without sharing selection arrays", () => {
    const ctx = {dataset_id:"d",asset_ids:["a"],name:"local name",selectionLabel:"filtered",viewing_id:"b"};
    const scope = localScope(ctx);
    ctx.asset_ids.push("c");
    expect(scope).toEqual({dataset_id:"d",asset_ids:["a"],viewing_id:"b"});
    expect(localScope({asset_ids:["a"],stage:"tag"})).toEqual({});
  });
  it("never replaces an approved revision with a stale poll and bounds local approvals", () => {
    const a = run("a",3), b = run("b",2,2);
    expect(mergeRuns([b,a],[run("a",1)])).toEqual([a,b]);
    expect(batchEnd(a)).toBe(3);
    a.scope = {asset_ids:["a"]};
    expect(batchEnd(a)).toBe(1);
    expect(live(a)).toBe(false);
  });
  it("preserves user aliases, false and zero and rejects non-objects", () => {
    const local = newProvider("local");
    const relay = newProvider("New API");
    expect(local).toMatchObject({auth:"none",concurrency:2,roles:["agent"]});
    expect(supports(local,"vision")).toBe(true);
    expect(supports(relay,"agent")).toBe(false);
    expect(newProvider("GPT Image", [relay]).roles).toEqual([]);
    expect(parseParameters('{"watermark":false,"seed":0}')).toEqual({watermark:false,seed:0});
    for (const x of ["[]","false","null","1","{"]) expect(() => parseParameters(x)).toThrow();
  });
  it("builds scoped, versioned image resources on the backend origin", () => {
    const api = createApi("http://127.0.0.1:8787");
    expect(media(api,"a/b","c?d",true,"original",0)).toBe(api.origin+"/api/v1/datasets/a%2Fb/assets/c%3Fd/thumbnail?version=original&rev=0");
  });
});

describe("Review safeguards", () => {
  it("only selects certain watermarks and clamps drawing at the edge", () => {
    const region = {x:0.2,y:0.1,w:0.3,h:0.4,kind:"watermark",confidence:.85,reason:"mark"} as const;
    expect(autoMasks({a:[region,{...region,kind:"signature"}],b:[{...region,confidence:.849}]})).toEqual({
      a:{feather:2,strokes:[{kind:"rect",points:[{x:.2,y:.1},{x:.5,y:.5}]}]},
    });
    expect(point(-4,70,{top:1,left:1,width:300,height:30})).toEqual({x:0,y:1});
  });
  it("never bulk-selects stale, risky, uninspected or ambiguous candidates", () => {
    const a = {id:"1",asset_id:"a",state:"candidate",detail:{},revision:0,base_revision:0,parent_id:"",current_id:""} as Schema["AIImageVersion"];
    expect(bulkSelection([a,{...a,state:"risk",id:"2"},{...a,id:"3",revision:1},{...a,id:"4",detail:{...a.detail,vision_pending:true}}],["1","2","3","4"])).toEqual([a]);
    expect(bulkSelection([a,{...a,id:"2"}],["1","2"])).toEqual([]);
  });
});
