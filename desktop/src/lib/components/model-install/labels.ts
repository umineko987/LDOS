import type { ModelStatus, ModelUse } from "#lib/domain/models.ts";
import { m } from "#lib/paraglide/messages.js";

export const STATUS_LABELS: Record<ModelStatus, () => string> = {
  installed: m.models_status_installed,
  missing: m.models_status_missing,
  installing: m.models_status_installing,
  failed: m.models_status_failed,
  needs_license: m.models_status_needs_license,
  disabled: m.models_status_disabled,
};

export const USE_LABELS: Record<ModelUse, () => string> = {
  dedup: m.models_use_dedup,
  atlas: m.models_use_atlas,
  clean: m.models_use_clean,
  tag: m.models_use_tag,
};

/** 面向创作者的模型用途说明（按模型 key 索引，供设置页与模型门共用）。 */
export const MODEL_GUIDANCE_LABELS: Partial<Record<string, () => string>> = {
  sscd: m.models_guide_sscd,
  dino: m.models_guide_dino,
  "kaloscope-style": m.model_guide_kaloscope_style,
  completeness: m.models_guide_completeness,
  monochrome: m.models_guide_monochrome,
  ccip: m.models_guide_ccip,
  "wd-vit-v3": m.models_guide_wd_vit_v3,
  "wd-convnext-v3": m.models_guide_wd_convnext_v3,
  "wd-swinv2-v3": m.models_guide_wd_swinv2_v3,
  "wd-vit-large-v3": m.models_guide_wd_vit_large_v3,
  "wd-eva02-large-v3": m.models_guide_wd_eva02_large_v3,
  "wd-eva02-2026-canary": m.models_guide_wd_eva02_canary,
  "pixai-tagger-v1": m.models_guide_pixai_v1,
  "cl-tagger-v2": m.models_guide_cl_tagger_v2,
};
