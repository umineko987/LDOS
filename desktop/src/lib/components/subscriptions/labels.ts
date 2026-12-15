import type { SubscriptionStatusKind, SubscriptionStatusTone } from "#lib/domain/subscriptions.ts";
import { m } from "#lib/paraglide/messages.js";

export function siteLabel(site: string): string {
  switch (site) {
    case "danbooru":
      return m.collect_v2_site_danbooru();
    case "pixiv":
      return m.collect_v2_site_pixiv();
    case "twitter":
      return m.collect_v2_site_twitter();
    case "exhentai":
      return m.collect_v2_site_exhentai();
    case "pawchive":
      return m.collect_v2_site_pawchive();
    default:
      return site;
  }
}

export function sourceKindLabel(kind: string, badge?: string | null, site?: string): string {
  switch (badge || kind) {
    case "account":
    case "timeline":
      return m.collect_v2_source_type_account();
    case "artist":
      return m.collect_v2_source_type_artist();
    case "search":
    case "eh_search":
      return m.collect_v2_source_type_search();
    case "pool":
      return m.collect_v2_source_type_pool();
    case "group":
    case "favorite_group":
      return m.collect_v2_source_type_group();
    case "favorites":
      return m.collect_v2_source_type_favorites();
    case "tag":
      return m.collect_v2_source_type_tag();
    case "gallery":
    case "eh_gallery":
      return m.collect_v2_source_type_gallery();
    default:
      return site ? siteLabel(site) : kind;
  }
}

export function subscriptionStatusLabel(kind: SubscriptionStatusKind): string {
  switch (kind) {
    case "ok":
      return m.subs_status_ok();
    case "partial":
      return m.subs_status_partial();
    case "rate_limited":
      return m.subs_status_rate_limited();
    case "auth_required":
      return m.subs_status_auth_required();
    case "error":
      return m.subs_status_error();
    case "needs_rebaseline":
      return m.subs_status_needs_rebaseline();
    case "uninitialized":
      return m.subs_status_uninitialized();
    case "disabled":
      return m.subs_status_disabled();
    case "never":
      return m.subs_status_never();
  }
}

export const STATUS_DOT_CLASS: Readonly<Record<SubscriptionStatusTone, string>> = {
  ok: "bg-ok",
  warn: "bg-warn",
  danger: "bg-danger",
  muted: "bg-fg3/60",
};

export const STATUS_TEXT_CLASS: Readonly<Record<SubscriptionStatusTone, string>> = {
  ok: "text-ok",
  warn: "text-warn",
  danger: "text-danger",
  muted: "text-fg3",
};

export function checkMessage(code: string, message: string): string {
  return code === "check_limit_reached" ? m.subs_check_limit_reached() : message || code;
}

export function runStatusLabel(status: string): string {
  switch (status) {
    case "ok":
      return m.subs_runs_status_ok();
    case "partial":
      return m.subs_runs_status_partial();
    case "rate_limited":
      return m.subs_runs_status_rate_limited();
    case "auth_required":
      return m.subs_runs_status_auth_required();
    case "cancelled":
      return m.subs_runs_status_cancelled();
    case "running":
      return m.subs_runs_status_running();
    case "error":
      return m.subs_runs_status_error();
    default:
      return status;
  }
}

export function runStatusTone(status: string): SubscriptionStatusTone {
  switch (status) {
    case "ok":
      return "ok";
    case "partial":
    case "rate_limited":
      return "warn";
    case "auth_required":
    case "error":
      return "danger";
    default:
      return "muted";
  }
}

export function runTriggerLabel(trigger: string): string {
  switch (trigger) {
    case "startup":
      return m.subs_runs_trigger_startup();
    case "baseline":
      return m.subs_runs_trigger_baseline();
    case "resume":
      return m.subs_runs_trigger_resume();
    case "rebaseline":
      return m.subs_runs_trigger_rebaseline();
    case "manual":
    default:
      return m.subs_runs_trigger_manual();
  }
}
