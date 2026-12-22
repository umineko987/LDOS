import type { Mask, Schema, Version } from "./model.ts";
export type Point = Schema["AIMaskPoint"];
export type Stroke = Schema["AIMaskStroke"];
export type Region = Schema["AIRegion"];
export type Tool = "rect" | "brush" | "erase" | "pan";
export type View = "compare" | "slider" | "difference" | "edit";
const clamp = (n: number) => Math.round(Math.min(1, Math.max(0, n)) * 1e6) / 1e6;
export function point(x: number, y: number, box: Pick<DOMRect, "left"|"top"|"width"|"height">): Point {
  return {x: clamp((x-box.left)/box.width), y: clamp((y-box.top)/box.height)};
}
export function regionStroke(r: Region): Stroke {
  return { kind: "rect", points: [{ x:r.x,y:r.y }, { x:Math.min(1,r.x+r.w), y:Math.min(1,r.y+r.h) }] };
}
export function autoMasks(regions?: Record<string, Region[]>): Record<string, Mask> {
  const result: Record<string, Mask> = {};
  for (const [id,items] of Object.entries(regions ?? {})) {
    const strokes = items.filter(r => r.kind === "watermark" && r.confidence >= .85).map(regionStroke);
    if (strokes.length) result[id] = {strokes,feather:2};
  }
  return result;
}
export function eligible(v: Version) {
  return v.base_revision === v.revision && v.parent_id === v.current_id && !v.detail.vision_pending;
}
/** Retain one explicit, safe choice per asset. Never infer a best candidate from its position. */
export function bulkSelection(versions: Version[], selected: string[]) {
  const ids = new Set(selected);
  const safe = versions.filter(v => ids.has(v.id) && v.state === "candidate" && eligible(v));
  const assets = new Set(safe.map(v => v.asset_id));
  return assets.size === safe.length ? safe : [];
}
export function paint(canvas: HTMLCanvasElement, strokes: Stroke[]) {
  const ctx = canvas.getContext("2d");
  if (!ctx) return;
  const {width:w,height:h} = canvas;
  ctx.clearRect(0,0,w,h);
  ctx.fillStyle = ctx.strokeStyle = "#ffbb4e";
  ctx.lineCap = ctx.lineJoin = "round";
  for (const line of strokes) {
    ctx.globalCompositeOperation = line.kind === "invert" ? "xor" : line.kind === "erase" ? "destination-out" : "source-over";
    if (line.kind === "invert") {ctx.fillRect(0,0,w,h); continue;}
    const pts = line.points;
    if (!pts?.length) continue;
    const a = pts[0];
    if (line.kind === "rect") {
      if (pts[1]) ctx.fillRect(a.x*w,a.y*h,(pts[1].x-a.x)*w,(pts[1].y-a.y)*h);
    } else {
      const radius = Math.max(.75,(line.radius ?? 0)*Math.min(w,h));
      ctx.lineWidth = radius*2;
      ctx.beginPath();
      if (pts.length === 1) {
        ctx.arc(a.x*w,a.y*h,radius,0,Math.PI*2);
        ctx.fill();
      } else {
        ctx.moveTo(a.x*w,a.y*h);
        for (const p of pts.slice(1)) ctx.lineTo(p.x*w,p.y*h);
        ctx.stroke();
      }
    }
  }
  ctx.globalCompositeOperation = "source-over";
}
