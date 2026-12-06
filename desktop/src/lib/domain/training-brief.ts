// 训练简报（TrainingBrief）的纯解析/序列化：存在 dataset.config.brief 下，
// 声明底模先验、目标角色/画师/概念（含 OC/私有画师一等公民开关）、服装与画风/概念解耦模式。

import { normalizeTag } from "./captions.ts";
import { inferBasePriorTier, isBasePriorTier, type BasePriorTier } from "./knowledge-types.ts";

export type { EraWindow } from "./era-drift.ts";

/** 训练简报在 dataset.config 中的键名。 */
export const TRAINING_BRIEF_KEY = "brief";

export const BASE_PRIORS = ["illustrious_noob", "sdxl_animagine", "generic"] as const;
export type BasePrior = (typeof BASE_PRIORS)[number];

export const CHARACTER_MODES = ["body_only", "lock_signature_outfit", "multi_form"] as const;
export type CharacterMode = (typeof CHARACTER_MODES)[number];

export const STYLE_MODES = ["absorb_medium", "keep_medium", "era_scoped"] as const;
export type StyleMode = (typeof STYLE_MODES)[number];

export const CONCEPT_MODES = ["pose_action", "outfit_item", "composition", "effect_other"] as const;
export type ConceptMode = (typeof CONCEPT_MODES)[number];

export const TARGET_ENTITY_KINDS = ["character", "artist", "concept"] as const;
export type TargetEntityKind = (typeof TARGET_ENTITY_KINDS)[number];

export interface TargetEntity {
  readonly kind: TargetEntityKind;
  readonly canonicalTag: string;
  readonly displayName: string;
  readonly baseCharacter?: string;
  readonly priorTier?: BasePriorTier;
  readonly danbooruCount?: number;
  readonly soloCount?: number;
  readonly isBanned?: boolean;
}

export interface TrainingBrief {
  readonly basePrior: BasePrior;
  readonly targetEntities: readonly TargetEntity[];
  readonly unlistedOc: boolean;
  readonly characterMode: CharacterMode;
  readonly styleMode: StyleMode;
  readonly conceptMode: ConceptMode;
  readonly conceptCoreTags: readonly string[];
  readonly formTriggers?: Readonly<Record<string, string>>;
}

export const DEFAULT_TRAINING_BRIEF: TrainingBrief = {
  basePrior: "illustrious_noob",
  targetEntities: [],
  unlistedOc: false,
  characterMode: "body_only",
  styleMode: "absorb_medium",
  conceptMode: "pose_action",
  conceptCoreTags: [],
};

const BASE_PRIOR_SET: ReadonlySet<string> = new Set(BASE_PRIORS);
const CHARACTER_MODE_SET: ReadonlySet<string> = new Set(CHARACTER_MODES);
const STYLE_MODE_SET: ReadonlySet<string> = new Set(STYLE_MODES);
const CONCEPT_MODE_SET: ReadonlySet<string> = new Set(CONCEPT_MODES);
const ENTITY_KIND_SET: ReadonlySet<string> = new Set(TARGET_ENTITY_KINDS);

function isPlainRecord(value: unknown): value is Readonly<Record<string, unknown>> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function nonNegativeInt(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? Math.round(value) : undefined;
}

function cleanString(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined;
  const trimmed = value.trim();
  return trimmed ? trimmed : undefined;
}

function parseTargetEntity(raw: unknown): TargetEntity | null {
  if (!isPlainRecord(raw)) return null;
  const kindRaw = typeof raw.kind === "string" ? raw.kind : "";
  if (!ENTITY_KIND_SET.has(kindRaw)) return null;
  const canonicalTag = cleanString(raw.canonicalTag);
  if (!canonicalTag) return null;
  const displayName = cleanString(raw.displayName) ?? canonicalTag;
  const baseCharacter = cleanString(raw.baseCharacter);
  const priorTier = typeof raw.priorTier === "string" && isBasePriorTier(raw.priorTier) ? raw.priorTier : undefined;
  const danbooruCount = nonNegativeInt(raw.danbooruCount);
  const soloCount = nonNegativeInt(raw.soloCount);
  const isBanned = typeof raw.isBanned === "boolean" ? raw.isBanned : undefined;

  return {
    kind: kindRaw as TargetEntityKind,
    canonicalTag,
    displayName,
    ...(baseCharacter !== undefined ? { baseCharacter } : {}),
    ...(priorTier !== undefined ? { priorTier } : {}),
    ...(danbooruCount !== undefined ? { danbooruCount } : {}),
    ...(soloCount !== undefined ? { soloCount } : {}),
    ...(isBanned !== undefined ? { isBanned } : {}),
  };
}

function parseTargetEntities(raw: unknown): TargetEntity[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const entities: TargetEntity[] = [];
  for (const item of raw) {
    const parsed = parseTargetEntity(item);
    if (!parsed) continue;
    const dedupeKey = `${parsed.kind}:${normalizeTag(parsed.canonicalTag)}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);
    entities.push(parsed);
  }
  return entities;
}

function parseConceptCoreTags(raw: unknown): string[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const tags: string[] = [];
  for (const item of raw) {
    const clean = cleanString(item);
    if (!clean) continue;
    const key = normalizeTag(clean);
    if (!key || seen.has(key)) continue;
    seen.add(key);
    tags.push(clean);
  }
  return tags;
}

function parseFormTriggers(raw: unknown): Record<string, string> | undefined {
  if (!isPlainRecord(raw)) return undefined;
  const result: Record<string, string> = {};
  for (const [label, trigger] of Object.entries(raw)) {
    const cleanLabel = label.trim();
    const cleanTrigger = cleanString(trigger);
    if (cleanLabel && cleanTrigger) result[cleanLabel] = cleanTrigger;
  }
  return Object.keys(result).length > 0 ? result : undefined;
}

/** 构造带默认值的 TrainingBrief（传入局部字段覆盖并做规范化）。 */
export function createTrainingBrief(overrides: Partial<TrainingBrief> = {}): TrainingBrief {
  return parseTrainingBrief({ ...DEFAULT_TRAINING_BRIEF, ...overrides });
}

/** 将任意反序列化对象解析为合法、不可变的 TrainingBrief；坏字段安全回退到默认值，静默忽略已废弃的 eraWindow。 */
export function parseTrainingBrief(raw: unknown): TrainingBrief {
  if (!isPlainRecord(raw)) return { ...DEFAULT_TRAINING_BRIEF, targetEntities: [], conceptCoreTags: [] };

  const basePrior =
    typeof raw.basePrior === "string" && BASE_PRIOR_SET.has(raw.basePrior)
      ? (raw.basePrior as BasePrior)
      : DEFAULT_TRAINING_BRIEF.basePrior;
  const characterMode =
    typeof raw.characterMode === "string" && CHARACTER_MODE_SET.has(raw.characterMode)
      ? (raw.characterMode as CharacterMode)
      : DEFAULT_TRAINING_BRIEF.characterMode;
  const styleMode =
    typeof raw.styleMode === "string" && STYLE_MODE_SET.has(raw.styleMode)
      ? (raw.styleMode as StyleMode)
      : DEFAULT_TRAINING_BRIEF.styleMode;
  const conceptMode =
    typeof raw.conceptMode === "string" && CONCEPT_MODE_SET.has(raw.conceptMode)
      ? (raw.conceptMode as ConceptMode)
      : DEFAULT_TRAINING_BRIEF.conceptMode;
  const unlistedOc = raw.unlistedOc === true;
  const targetEntities = parseTargetEntities(raw.targetEntities);
  const conceptCoreTags = parseConceptCoreTags(raw.conceptCoreTags);
  const formTriggers = parseFormTriggers(raw.formTriggers);

  return {
    basePrior,
    targetEntities,
    unlistedOc,
    characterMode,
    styleMode,
    conceptMode,
    conceptCoreTags,
    ...(formTriggers ? { formTriggers } : {}),
  };
}

/** 读取 dataset.config.brief；未存过或格式非法时返回 null（用于区分“从未配置”与“已存默认值”）。 */
export function storedTrainingBrief(config: Readonly<Record<string, unknown>> | null | undefined): TrainingBrief | null {
  const raw = config?.[TRAINING_BRIEF_KEY];
  if (!isPlainRecord(raw)) return null;
  return parseTrainingBrief(raw);
}

/** 读取 dataset.config.brief；未存过时回退到 DEFAULT_TRAINING_BRIEF。 */
export function readTrainingBrief(config: Readonly<Record<string, unknown>> | null | undefined): TrainingBrief {
  return storedTrainingBrief(config) ?? createTrainingBrief();
}

/** 将 TrainingBrief 规范化为可落盘的纯 JSON 对象（不含 undefined 键与已移除的 eraWindow）。 */
export function serializeTrainingBrief(brief: TrainingBrief): Record<string, unknown> {
  const clean = parseTrainingBrief(brief);
  const serialized: Record<string, unknown> = {
    basePrior: clean.basePrior,
    targetEntities: clean.targetEntities.map((entity) => ({
      kind: entity.kind,
      canonicalTag: entity.canonicalTag,
      displayName: entity.displayName,
      ...(entity.baseCharacter !== undefined ? { baseCharacter: entity.baseCharacter } : {}),
      ...(entity.priorTier !== undefined ? { priorTier: entity.priorTier } : {}),
      ...(entity.danbooruCount !== undefined ? { danbooruCount: entity.danbooruCount } : {}),
      ...(entity.soloCount !== undefined ? { soloCount: entity.soloCount } : {}),
      ...(entity.isBanned !== undefined ? { isBanned: entity.isBanned } : {}),
    })),
    unlistedOc: clean.unlistedOc,
    characterMode: clean.characterMode,
    styleMode: clean.styleMode,
    conceptMode: clean.conceptMode,
    conceptCoreTags: [...clean.conceptCoreTags],
  };
  if (clean.formTriggers && Object.keys(clean.formTriggers).length > 0) {
    serialized.formTriggers = { ...clean.formTriggers };
  }
  return serialized;
}

/**
 * 返回写入 `brief` 后的完整 dataset.config（浅拷贝，原样保留 tag_blacklist 及其他所有配置键）。
 */
export function withTrainingBrief(
  config: Readonly<Record<string, unknown>> | null | undefined,
  brief: TrainingBrief,
): Record<string, unknown> {
  return {
    ...config,
    [TRAINING_BRIEF_KEY]: serializeTrainingBrief(brief),
  };
}

export interface BindableEntityInput {
  readonly canonical_tag: string;
  readonly kind?: string;
  readonly display_name?: string;
  readonly base_prior_tier?: string;
  readonly core_tags?: readonly string[];
  readonly copyright?: string;
  readonly danbooru_count?: number;
  readonly solo_count?: number;
  readonly is_banned?: boolean;
}

/**
 * 将知识库检索到的实体（角色 / 画师 / 概念）绑定到 TrainingBrief：
 * 自动填充对应 kind 的 targetEntities、priorTier，以及 concept 模式下的 conceptCoreTags（若用户尚未自定义），
 * 不覆盖用户已自定义的底模先验、解耦模式或形态触发词。
 */
export function bindEntityToTrainingBrief(
  brief: TrainingBrief | null | undefined,
  kind: "character" | "style" | "concept",
  entity: BindableEntityInput,
): TrainingBrief {
  const base = brief ? parseTrainingBrief(brief) : createTrainingBrief();
  const canonicalTag = cleanString(entity.canonical_tag);
  if (!canonicalTag) return base;

  const targetKind: TargetEntityKind =
    kind === "style" ? "artist" : kind === "concept" ? "concept" : "character";
  const normalizedCanonical = normalizeTag(canonicalTag);
  const existingSame = base.targetEntities.find(
    (item) => item.kind === targetKind && normalizeTag(item.canonicalTag) === normalizedCanonical,
  );

  const priorTier =
    typeof entity.base_prior_tier === "string" && isBasePriorTier(entity.base_prior_tier)
      ? entity.base_prior_tier
      : existingSame?.priorTier;
  const danbooruCount = nonNegativeInt(entity.danbooru_count) ?? existingSame?.danbooruCount;
  const soloCount = nonNegativeInt(entity.solo_count) ?? existingSame?.soloCount;
  const isBanned = typeof entity.is_banned === "boolean" ? entity.is_banned : existingSame?.isBanned;

  const nextEntity: TargetEntity = {
    kind: targetKind,
    canonicalTag,
    displayName: cleanString(entity.display_name) ?? existingSame?.displayName ?? canonicalTag,
    ...(existingSame?.baseCharacter !== undefined ? { baseCharacter: existingSame.baseCharacter } : {}),
    ...(priorTier !== undefined ? { priorTier } : {}),
    ...(danbooruCount !== undefined ? { danbooruCount } : {}),
    ...(soloCount !== undefined ? { soloCount } : {}),
    ...(isBanned !== undefined ? { isBanned } : {}),
  };

  const nextEntities = [
    nextEntity,
    ...base.targetEntities.filter((item) => item.kind !== targetKind),
  ];

  let nextConceptCoreTags: readonly string[] = base.conceptCoreTags;
  if (kind === "concept" && base.conceptCoreTags.length === 0) {
    const incomingCore = parseConceptCoreTags(entity.core_tags);
    nextConceptCoreTags = incomingCore.length > 0 ? incomingCore : [canonicalTag];
  }

  return parseTrainingBrief({
    ...base,
    targetEntities: nextEntities,
    conceptCoreTags: nextConceptCoreTags,
  });
}

/** 设置或清除某个形态簇的独立触发词（trigger 为空白时移除该键）。 */
export function withFormTrigger(brief: TrainingBrief, formKey: string, trigger: string): TrainingBrief {
  const clean = parseTrainingBrief(brief);
  const key = formKey.trim();
  if (!key) return clean;
  const nextTrigger = trigger.trim();
  const nextTriggers: Record<string, string> = { ...(clean.formTriggers ?? {}) };
  if (nextTrigger) {
    nextTriggers[key] = nextTrigger;
  } else {
    delete nextTriggers[key];
  }
  return parseTrainingBrief({
    ...clean,
    formTriggers: Object.keys(nextTriggers).length > 0 ? nextTriggers : undefined,
  });
}

/** 取训练简报里的主目标实体（可按 character / artist / concept 过滤）。 */
export function primaryTargetEntity(brief: TrainingBrief, kind?: TargetEntityKind): TargetEntity | null {
  if (!kind) return brief.targetEntities[0] ?? null;
  return brief.targetEntities.find((entity) => entity.kind === kind) ?? null;
}

const TIER_RANK: Readonly<Record<BasePriorTier, number>> = {
  unlisted: 0,
  sparse: 1,
  moderate: 2,
  strong: 3,
};

/** 推导训练简报的有效底模先验档位；OC / 私有画师始终为 unlisted。 */
export function effectivePriorTier(brief: TrainingBrief, kind?: TargetEntityKind): BasePriorTier {
  if (brief.unlistedOc) return "unlisted";
  const candidates = kind
    ? brief.targetEntities.filter((entity) => entity.kind === kind)
    : brief.targetEntities;
  if (!candidates.length) return "unlisted";

  let best: BasePriorTier = "unlisted";
  for (const entity of candidates) {
    const tier = entity.priorTier ?? inferBasePriorTier(entity.danbooruCount, entity.soloCount);
    if (TIER_RANK[tier] > TIER_RANK[best]) best = tier;
  }
  return best;
}
