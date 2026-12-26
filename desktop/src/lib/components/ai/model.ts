import type { components } from "#lib/api/schema.d.ts";
import type { Api } from "#lib/api/client.ts";
import { m } from "#lib/paraglide/messages.js";
export type Schema = components["schemas"];
export type ServiceConfig = Schema["AIServiceConfig"];
export type Provider = Schema["AIService"];
export type Capability = Schema["AIServiceConfig"]["capability"];
export type Version = Schema["AIImageVersion"];
export type Mask = Schema["AIMask"];
export function usable(p: Provider) {
  return !!p.model && (!p.needs_key || p.has_key) && (!p.chatgpt || p.chatgpt.enabled);
}
export function money(v?: number | null, c = "USD") {
  return v == null
    ? m.ai_unknown_cost()
    : new Intl.NumberFormat(undefined, { style: "currency", currency: c, maximumFractionDigits: 6 }).format(v);
}
export function media(api: Api, d: string, a: string, t = false, v = "", r?: number) {
  const p =
      "/api/v1/datasets/" +
      encodeURIComponent(d) +
      "/assets/" +
      encodeURIComponent(a) +
      (t ? "/thumbnail" : "/content"),
    q = new URLSearchParams();
  if (v) q.set("version", v);
  if (r != null) q.set("rev", String(r));
  return api.resourceUrl(p + (q.size ? "?" + q : ""));
}
