import { m } from "#lib/paraglide/messages.js";
import { isApiError } from "#lib/api/errors.ts";
import { apiErrorMessage } from "#lib/api/messages.ts";

const notes = new Map<string, () => string>([
  ["invalid_parameter", m.ai_note_invalid_parameter],
  ["reenter_key", m.ai_note_reenter_key],
  ["provider_missing", m.ai_note_provider_missing],
  ["key_missing", m.ai_note_key_missing],
  ["revision_changed", m.ai_note_revision_changed],
  ["approval_expired", m.ai_note_approval_expired],
  ["request_budget_exhausted", m.ai_note_request_budget_exhausted],
  ["time_budget_exhausted", m.ai_note_time_budget_exhausted],
  ["cost_budget_exhausted", m.ai_note_cost_budget_exhausted],
  ["unknown_price", m.ai_note_unknown_price],
  ["invalid_tool_call", m.ai_note_invalid_tool_call],
  ["invalid_vision_result", m.ai_note_invalid_vision_result],
  ["no_watermark_tags", m.ai_note_no_watermark_tags],
  ["selection_required", m.ai_note_selection_required],
  ["review_required", m.ai_note_review_required],
  ["invalid_selection", m.ai_note_invalid_selection],
  ["empty_selection", m.ai_note_empty_selection],
  ["invalid_image", m.ai_note_invalid_image],
  ["image_limit", m.ai_note_image_limit],
  ["image_version_changed", m.ai_note_image_version_changed],
  ["image_original_changed", m.ai_note_image_original_changed],
  ["image_version_missing", m.ai_note_image_version_missing],
  ["image_individual_review_required", m.ai_note_image_individual_review_required],
  ["image_stage_running", m.ai_note_image_stage_running],
  ["dataset_required", m.ai_note_dataset_required],
  ["dataset_scope_required", m.ai_note_dataset_scope_required],
  ["scope_changed", m.ai_note_scope_changed],
  ["scope_empty", m.ai_note_scope_empty],
  ["unsafe_target", m.ai_note_unsafe_target],
  ["redirect_blocked", m.ai_note_redirect_blocked],
  ["authentication", m.ai_note_authentication],
  ["quota", m.ai_note_quota],
  ["rate_limited", m.ai_note_rate_limited],
  ["timeout", m.ai_note_timeout],
  ["disconnected", m.ai_note_disconnected],
  ["refused", m.ai_note_refused],
  ["encoding_rejected", m.ai_note_encoding_rejected],
  ["parameter_rejected", m.ai_note_parameter_rejected],
  ["empty_response", m.ai_note_empty_response],
  ["text_only", m.ai_note_text_only],
  ["invalid_response", m.ai_note_invalid_response],
  ["upstream_error", m.ai_note_upstream_error],
  ["request_rejected", m.ai_note_request_rejected],
  ["incomplete_response", m.ai_note_incomplete_response],
  ["network_error", m.ai_note_network_error],
  ["whole_image", m.ai_note_whole_image],
  ["local_mask", m.ai_note_local_mask],
  ["synthid", m.ai_note_synthid],
  ["rejected", m.ai_note_rejected],
  ["suspected_ignored", m.ai_note_suspected_ignored],
  ["aspect_changed", m.ai_note_aspect_changed],
  ["low_resolution", m.ai_note_low_resolution],
  ["blank_result", m.ai_note_blank_result],
  ["unchanged", m.ai_note_unchanged],
  ["context_redrawn", m.ai_note_context_redrawn],
  ["edge_seam", m.ai_note_edge_seam],
  ["large_selection", m.ai_note_large_selection],
  ["partial_response", m.ai_note_partial_response],
  ["unexpected_count", m.ai_note_unexpected_count],
  ["duplicate", m.ai_note_duplicate],
  ["provider_default", m.ai_note_provider_default],
  ["local_validation", m.ai_note_local_validation],
  ["encoding_change", m.ai_note_encoding_change],
  ["mask_local", m.ai_note_mask_local],
  ["visible_watermark", m.ai_note_visible_watermark],
  ["resolution_change", m.ai_note_resolution_change],
  ["transparency_loss", m.ai_note_transparency_loss],
  ["quality_change", m.ai_note_quality_change],
  ["remote_storage", m.ai_note_remote_storage],
]);
export function note(code: string, field?: string) {
  const [name, parameter] = code.split(":", 2);
  return [notes.get(name)?.() ?? name, field ?? parameter].filter(Boolean).join(" · ");
}
export function errorMessage(error: unknown) {
  if (error instanceof SyntaxError) return m.ai_json_invalid();
  if (isApiError(error) && notes.has(error.code)) {
    const details = error.details as { parameter?: string } | null;
    return note(error.code, details?.parameter);
  }
  return apiErrorMessage(error);
}
