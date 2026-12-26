import { m } from "#lib/paraglide/messages.js";
import { money, usable, type Mask, type Provider, type Schema, type Version } from "./model.ts";
import type { Size } from "#lib/components/viewer/viewer-model.ts";

export type Member = Schema["DarkroomMember"];
export type Box = Schema["ImageCropBox"];
export type Status = Schema["AIImageEditResult"];
export type Progress = Schema["AIEditProgress"];
export type Target = Schema["AIEditTarget"];
export type Tab = "crop" | "external" | "ai";
export type Scope = "incoming" | "selected" | "queue" | "all" | "edited" | "pending";
export type Draft = { mask: Mask; whole: boolean };
export const ratios = ["free", "1:1", "3:4", "4:3", "2:3", "3:2", "9:16", "16:9"] as const;
export type Ratio = (typeof ratios)[number];
export type Corner = "nw" | "ne" | "sw" | "se";
const clamp = (v: number, a: number, b: number) => Math.min(b, Math.max(a, Math.round(v)));
function units(ratio: Ratio) {
  const [w, h] = ratio.split(":").map(Number);
  return [w!, h!] as const;
}
function fitBox(size: Size, ratio: Ratio, w: number, h: number): Size {
  if (ratio !== "free") {
    const [a, b] = units(ratio);
    const max = Math.floor(Math.min(size.width / a, size.height / b));
    if (max > 0) {
      const n = clamp(Math.min(w / a, h / b), 1, max);
      return { width: n * a, height: n * b };
    }
  }
  return { width: clamp(w, 1, size.width), height: clamp(h, 1, size.height) };
}
export function centerCrop(size: Size, ratio: Ratio): Box {
  const pad = ratio === "free" ? 0.84 : 1;
  const rect = fitBox(size, ratio, size.width * pad, size.height * pad);
  return { ...rect, x: Math.floor((size.width - rect.width) / 2), y: Math.floor((size.height - rect.height) / 2) };
}
export function moveCrop(box: Box, size: Size, dx: number, dy: number): Box {
  return { ...box, x: clamp(box.x + dx, 0, size.width - box.width), y: clamp(box.y + dy, 0, size.height - box.height) };
}
// Coordinates are integers in the oriented parent. A corner drags against
// its opposite corner, preserving a locked training ratio exactly.
export function dragCrop(
  start: { x: number; y: number },
  end: { x: number; y: number },
  size: Size,
  ratio: Ratio,
  corner?: Corner,
): Box {
  const left = corner ? corner.includes("w") : end.x < start.x,
    up = corner ? corner.includes("n") : end.y < start.y;
  const bounds = { width: left ? start.x : size.width - start.x, height: up ? start.y : size.height - start.y };
  const factor = ratio === "free" ? ([1, 1] as const) : units(ratio);
  if (bounds.width < factor[0] || bounds.height < factor[1]) return centerCrop(size, ratio);
  const rect = fitBox(bounds, ratio, (end.x - start.x) * (left ? -1 : 1), (end.y - start.y) * (up ? -1 : 1));
  return { ...rect, x: left ? start.x - rect.width : start.x, y: up ? start.y - rect.height : start.y };
}
export function placement(before: Size, after: Size, crop?: Box) {
  const width = Math.max(before.width, after.width),
    height = Math.max(before.height, after.height);
  const parent = { x: Math.floor((width - before.width) / 2), y: Math.floor((height - before.height) / 2), ...before };
  const child = crop ?? {
    x: Math.floor((width - after.width) / 2),
    y: Math.floor((height - after.height) / 2),
    ...after,
  };
  return { width, height, parent, child };
}
export const pending = (v: Version) => v.state === "candidate" || v.state === "risk";
export function target(member: Member) {
  const { asset_id, revision, content_version } = member;
  return { asset_id, revision, content_version };
}
export function editTarget(member: Member, draft?: Draft): Target {
  const selection = draft?.mask;
  const mode = draft?.whole ? "whole" : selection?.strokes.length ? "local" : "auto";
  return { ...target(member), mode, selection: mode === "local" ? selection : undefined };
}
export function canObserve(p: Provider, editor?: Provider) {
  return !!editor && !!p.can_observe && usable(p) && (p.id === editor.id || p.capabilities.includes("text"));
}
// Only the image service can be implicit. A different recipient must still
// match the exact revision chosen by the user, even after settings refresh.
export function observerFor(services: Provider[], editor?: Provider, choice: Provider | null | undefined = editor) {
  if (!choice) return;
  return services.find((p) => p.id === choice.id && p.revision === choice.revision && canObserve(p, editor));
}
export function budget(items: Target[], rounds: number, editor: Provider, observer?: Provider) {
  const automatic = items.filter((t) => t.mode === "auto").length;
  const whole = items.filter((t) => t.mode === "whole").length;
  const maxRounds = observer ? Math.max(1, Math.min(3, Math.trunc(rounds))) : 1;
  const edits = items.length * maxRounds,
    checks = observer ? edits + automatic : 0;
  const price = (p: Provider, n: number) =>
    p.unit_price == null ? m.ai_unknown_cost() : money(p.unit_price * n, p.currency || "USD");
  let total = price(editor, edits);
  if (observer) {
    if (observer.id === editor.id) total = price(editor, edits + checks);
    else if (
      observer.unit_price != null &&
      editor.unit_price != null &&
      (editor.currency || "USD") === (observer.currency || "USD")
    )
      total = money(editor.unit_price * edits + observer.unit_price * checks, editor.currency || "USD");
    else if (editor.unit_price != null || observer.unit_price != null) total += " + " + price(observer, checks);
  }
  return { maxRounds, edits, checks, automatic, whole, maxRequests: edits + checks, total };
}
export function stageLabel(item: Progress) {
  const state = {
    waiting: m.dark_waiting,
    checking: m.dark_checking,
    locating: m.dark_locating,
    preparing: m.dark_preparing,
    editing: m.dark_editing,
    validating: m.dark_validating,
    observing: m.dark_observing,
    ready: m.ai_review_queue,
    risk: m.dark_risk,
    failed: m.dark_failed,
    stopped: m.dark_stopped,
  }[item.state];
  return (
    (item.round > 0 && ["editing", "preparing", "observing", "validating"].includes(item.state)
      ? m.dark_round({ n: item.round }) + " · "
      : "") + state()
  );
}
export function method(v: Version) {
  return v.detail.method === "crop" ? m.dark_crop() : v.detail.method === "external" ? m.dark_external() : m.dark_ai();
}
