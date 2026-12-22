import type { components } from "#lib/api/schema.d.ts";
import { data, type Api } from "#lib/api/client.ts";
import { m } from "#lib/paraglide/messages.js";

export type Schema = components["schemas"];
export type Provider = Schema["AIProvider"];
export type ProfileRole = Provider["roles"][number];
export type Protocol = Provider["protocol"];
export type Run = Schema["AIRun"];
export type Scope = Schema["AIScope"];
export type Step = Schema["AIStep"];
export type Action = Schema["AIRunAction"];
export type Edit = Schema["AIEdit"];
export type Mask = Schema["AIMask"];
export type Version = Schema["AIImageVersion"];
export type Budget = Schema["AIBudget"];
export const roles = ["agent", "vision", "edit"] as const;
export const roleNames = { agent: m.ai_agent, vision: m.ai_vision, edit: m.ai_edit };
export const maskNames: Record<string, () => string> = {
  binary: m.ai_mask_binary, local: m.ai_mask_local, alpha: m.ai_mask_alpha, markup: m.ai_mask_markup,
};
export const capabilities = {
  verified: m.ai_cap_verified, rejected: m.ai_cap_rejected, suspected_ignored: m.ai_cap_suspected_ignored,
  official: m.ai_cap_official, unknown: m.ai_cap_unknown,
};
export const protocols: Record<Protocol, [string, string]> = {
  responses: ["OpenAI Responses", "/v1/responses"],
  chat: ["Chat Completions", "/v1/chat/completions"],
  images_edits: ["OpenAI Images Edit", "/v1/images/edits"],
  images_generations: ["Images Generations · relay", "/v1/images/generations"],
  gemini_interactions: ["Gemini Interactions", "/v1beta/interactions"],
  gemini_content: ["Gemini GenerateContent", "/v1beta/models/{model}:generateContent"],
  ark: ["Volcengine Ark", "/api/v3/images/generations"],
  byteplus: ["BytePlus", "/api/v3/images/generations"],
  openrouter: ["OpenRouter Images", "/api/v1/images"],
  async: ["Async", "/tasks"],
};
export const templates: Record<string, [string, Protocol, string, string, ProfileRole, Provider["auth"]]> = {
  OpenAI: ["https://api.openai.com", "responses", "", "", "agent", "bearer"],
  "GPT Image": ["https://api.openai.com", "images_edits", "gpt-image-2.6-sunburst", "gpt-image-2.6-sunburst", "edit", "bearer"],
  "Nano Banana": ["https://generativelanguage.googleapis.com", "gemini_interactions", "gemini-nano-banana-3", "gemini-nano-banana-3", "edit", "google"],
  "Seedream · Ark": ["https://ark.cn-beijing.volces.com", "ark", "", "seedream-5.5", "edit", "bearer"],
  "Seedream · BytePlus": ["https://ark.ap-southeast.bytepluses.com", "byteplus", "", "seedream-5.0-lite", "edit", "bearer"],
  OpenRouter: ["https://openrouter.ai", "openrouter", "", "", "edit", "bearer"],
  "New API": ["", "images_edits", "", "", "edit", "bearer"],
  relay: ["", "chat", "", "", "agent", "bearer"],
  local: ["http://127.0.0.1:11434", "chat", "", "", "agent", "none"],
  async: ["", "async", "", "", "edit", "bearer"],
};
export function defaultPoll(): Schema["AIPoll"] {
  return { path: "/tasks/{id}", id: "id", status: "status", success: "succeeded", failed: "failed", result: "data", interval: 3 };
}
export function newProvider(template: string, list: Provider[] = []): Provider {
  const [base_url, protocol, model, preset, role, auth] = templates[template];
  const name = template === "relay" ? m.ai_relay() : template === "local" ? m.ai_local() : template === "async" ? m.ai_async() : template;
  return {
    id: "", revision: 0, name, base_url, protocol, model, preset, auth, has_key: false, proxy: "direct",
    encoding: protocol === "images_edits" ? "multipart" : "json", concurrency: 2, timeout: 180,
    unit_price: null, currency: protocol === "ark" ? "CNY" : "USD", parameters: {}, strict: true,
    roles: list.some(p => p.roles.includes(role)) ? [] : [role],
    ...(protocol === "async" ? { path: "/tasks", poll: defaultPoll() } : {}),
  };
}
export function supports(p: Provider, role: ProfileRole) {
  return role === "edit" || p.protocol === "chat" || p.protocol === "responses" ||
    (role === "vision" && (p.protocol === "gemini_content" || p.protocol === "gemini_interactions"));
}
export function parseParameters(raw: string): Record<string, unknown> {
  const v = JSON.parse(raw.trim() || "{}");
  if (v === null || Array.isArray(v) || typeof v !== "object") throw new SyntaxError();
  return v;
}
export function budget(): Budget { return { max_requests: 100, seconds: 1800 }; }
export function money(value?: number | null, currency = "USD") {
  return value == null ? m.ai_unknown_cost() : `${currency} ${Number(value.toFixed(6))}`;
}
export function act(api: Api, run: Run, action: Action["action"], extra: Pick<Action, "budget"|"edit"|"remember"|"only_one"> = {}) {
  return data(api.client.POST("/api/v1/agent/runs/{run_id}/actions", {
    params: { path: { run_id: run.id } }, body: { ...extra, action, revision: run.revision, fingerprint: run.fingerprint },
  }));
}
export function live(run: Run) { return run.status === "running" || run.status === "planning"; }
export function complete(run: Run) { return run.status === "succeeded" || run.status === "cancelled"; }
export function batchEnd(run: Run) {
  const batchable = ["clean_run", "dedup_run", "atlas_run", "tag_run"];
  let end = run.index + 1;
  if (batchable.includes(run.steps[run.index]?.tool) && !run.scope.viewing_id && !run.scope.filter && !run.scope.asset_ids?.length) {
    while (batchable.includes(run.steps[end]?.tool)) end++;
  }
  return end;
}
export function media(api: Api, dataset: string, asset: string, thumb = false, version = "", revision?: number) {
  const path = `/api/v1/datasets/${encodeURIComponent(dataset)}/assets/${encodeURIComponent(asset)}/${thumb ? "thumbnail" : "content"}`;
  const query = new URLSearchParams();
  if (version) query.set("version", version);
  if (revision != null) query.set("rev", String(revision));
  return api.resourceUrl(path + (query.size ? "?" + query : ""));
}
