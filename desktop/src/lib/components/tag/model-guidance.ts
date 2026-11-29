import { taggerModelProfile, type TaggerProfileCode } from "#lib/domain/distill.ts";
import { m } from "#lib/paraglide/messages.js";

const TITLE_FOR: Readonly<Record<Exclude<TaggerProfileCode, "custom">, () => string>> = {
  wd_vit_v3: m.tag_model_title_wd_vit_v3,
  wd_convnext_v3: m.tag_model_title_wd_convnext_v3,
  wd_swinv2_v3: m.tag_model_title_wd_swinv2_v3,
  wd_vit_large_v3: m.tag_model_title_wd_vit_large_v3,
  wd_eva02_large_v3: m.tag_model_title_wd_eva02_large_v3,
  wd_eva02_2026: m.tag_model_title_wd_eva02_2026,
  pixai_v1: m.tag_model_title_pixai_v1,
  cl_v2: m.tag_model_title_cl_v2,
};

const DESC_FOR: Readonly<Record<TaggerProfileCode, () => string>> = {
  wd_vit_v3: m.tag_model_desc_wd_vit_v3,
  wd_convnext_v3: m.tag_model_desc_wd_convnext_v3,
  wd_swinv2_v3: m.tag_model_desc_wd_swinv2_v3,
  wd_vit_large_v3: m.tag_model_desc_wd_vit_large_v3,
  wd_eva02_large_v3: m.tag_model_desc_wd_eva02_large_v3,
  wd_eva02_2026: m.tag_model_desc_wd_eva02_2026,
  pixai_v1: m.tag_model_desc_pixai_v1,
  cl_v2: m.tag_model_desc_cl_v2,
  custom: m.tag_model_desc_custom,
};

export function taggerModelGuide(key: string): { readonly title: string; readonly description: string } {
  const profile = taggerModelProfile(key);
  const title = profile.code === "custom" ? profile.title : TITLE_FOR[profile.code]();
  const description = DESC_FOR[profile.code]();
  return { title, description };
}
